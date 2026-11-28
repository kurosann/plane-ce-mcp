package tools

import (
	"encoding/json"
	"html"
	"sort"
	"strconv"
	"strings"
)

func boolStr(v bool) string { return strconv.FormatBool(v) }

func containsFold(haystack, needle string) bool {
	return strings.Contains(strings.ToLower(haystack), strings.ToLower(needle))
}

// plainTextToHTML wraps plain text so Plane's rich-text renderer shows it.
// Plane recomputes description_stripped from description_html server-side, so
// sending only stripped text would be silently dropped.
func plainTextToHTML(text string) string {
	t := html.EscapeString(text)
	t = strings.ReplaceAll(t, "\r\n", "\n")
	paragraphs := strings.Split(t, "\n\n")
	for i, p := range paragraphs {
		paragraphs[i] = "<p>" + strings.ReplaceAll(p, "\n", "<br/>") + "</p>"
	}
	return strings.Join(paragraphs, "")
}

// pickDescription resolves description_html from either argument.
func pickDescription(a interface {
	StringOpt(string) (string, bool)
}, htmlKey string, textKeys ...string) (string, bool) {
	if v, ok := a.StringOpt(htmlKey); ok {
		return v, true
	}
	for _, key := range textKeys {
		if v, ok := a.StringOpt(key); ok {
			return plainTextToHTML(v), true
		}
	}
	return "", false
}

// markdownToHTML converts the small subset of Markdown an LLM typically emits
// into Plane's rich-text HTML. Plane stores HTML natively and derives the plain
// text itself, so Markdown must be converted before it is sent.
func markdownToHTML(md string) string {
	md = strings.ReplaceAll(md, "\r\n", "\n")
	lines := strings.Split(md, "\n")
	var out strings.Builder
	inList := false
	closeList := func() {
		if inList {
			out.WriteString("</ul>")
			inList = false
		}
	}
	for _, line := range lines {
		trimmed := strings.TrimSpace(line)
		switch {
		case trimmed == "":
			closeList()
		case strings.HasPrefix(trimmed, "### "):
			closeList()
			out.WriteString("<h3>" + inlineHTML(trimmed[4:]) + "</h3>")
		case strings.HasPrefix(trimmed, "## "):
			closeList()
			out.WriteString("<h2>" + inlineHTML(trimmed[3:]) + "</h2>")
		case strings.HasPrefix(trimmed, "# "):
			closeList()
			out.WriteString("<h1>" + inlineHTML(trimmed[2:]) + "</h1>")
		case strings.HasPrefix(trimmed, "- ") || strings.HasPrefix(trimmed, "* "):
			if !inList {
				out.WriteString("<ul>")
				inList = true
			}
			out.WriteString("<li>" + inlineHTML(trimmed[2:]) + "</li>")
		default:
			closeList()
			out.WriteString("<p>" + inlineHTML(trimmed) + "</p>")
		}
	}
	closeList()
	return out.String()
}

// inlineHTML escapes text and converts inline Markdown emphasis, code and links.
func inlineHTML(s string) string {
	s = html.EscapeString(s)
	for _, rule := range [][3]string{
		{"**", "**", "strong"},
		{"`", "`", "code"},
	} {
		for {
			i := strings.Index(s, rule[0])
			if i < 0 {
				break
			}
			j := strings.Index(s[i+len(rule[0]):], rule[1])
			if j < 0 {
				break
			}
			inner := s[i+len(rule[0]) : i+len(rule[0])+j]
			s = s[:i] + "<" + rule[2] + ">" + inner + "</" + rule[2] + ">" +
				s[i+len(rule[0])+j+len(rule[1]):]
		}
	}
	return s
}

// contentToHTML normalizes tool input into Plane HTML.
func contentToHTML(content, format string) string {
	switch strings.ToLower(strings.TrimSpace(format)) {
	case "html":
		return content
	case "markdown", "md":
		return markdownToHTML(content)
	default:
		return plainTextToHTML(content)
	}
}

// normalizeHTML erases the rewrites Plane applies to stored rich text so that a
// write can be compared with what came back: self-closing tags lose their
// slash, whitespace between block elements collapses, and runs of spaces become
// one. It is only used for equality and suffix checks, never as output.
func normalizeHTML(s string) string {
	s = strings.ReplaceAll(s, "\r\n", "\n")
	s = strings.ReplaceAll(s, "/>", ">")
	s = strings.Join(strings.Fields(s), " ")
	for strings.Contains(s, "> <") {
		s = strings.ReplaceAll(s, "> <", "><")
	}
	return strings.TrimSpace(s)
}

// summarizeJSON renders a response for an error message without dumping an
// unbounded payload into the tool result.
func summarizeJSON(v any) string {
	data, err := json.Marshal(v)
	if err != nil {
		return "<unencodable response>"
	}
	const limit = 300
	if len(data) > limit {
		return string(data[:limit]) + "..."
	}
	return string(data)
}

// summarizeKeys lists an object's top-level keys. Error messages use it instead
// of the payload itself, because upload responses carry pre-signed URLs and
// form credentials that must not end up in a tool result.
func summarizeKeys(v map[string]any) string {
	keys := make([]string, 0, len(v))
	for k := range v {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	return strings.Join(keys, ", ")
}
