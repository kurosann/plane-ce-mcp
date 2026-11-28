// Package richtext turns Plane's stored rich text (HTML) into compact read
// views and splices targeted edits back into the original bytes.
//
// The design constraint is that Plane replaces a page body wholesale and keeps
// the HTML it is given byte for byte. A full HTML->model->HTML round trip would
// therefore re-serialise every block and silently drop whatever the model does
// not represent (inline styles, cell spans, editor classes). Instead a document
// is split into top-level blocks that remember their byte offsets, edits are
// addressed by block index, and untouched blocks are copied verbatim.
package richtext

import (
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"html"
	"strconv"
	"strings"
)

// Block kinds. "raw" means the element is not modelled: it is counted for the
// reader but cannot be edited through an index.
const (
	KindParagraph = "p"
	KindList      = "ul"
	KindOrdered   = "ol"
	KindTable     = "table"
	KindQuote     = "quote"
	KindCode      = "code"
	KindRule      = "hr"
	KindRaw       = "raw"
	KindText      = "text"
)

var voidTags = map[string]bool{
	"area": true, "base": true, "br": true, "col": true, "embed": true,
	"hr": true, "img": true, "input": true, "link": true, "meta": true,
	"source": true, "track": true, "wbr": true,
}

// ---------------------------------------------------------------------------
// Tokenizer
// ---------------------------------------------------------------------------

type tokenKind int

const (
	tokOpen tokenKind = iota
	tokClose
	tokText
	tokOther
)

type token struct {
	kind      tokenKind
	name      string
	attrs     map[string]string
	selfClose bool
	start     int
	end       int
}

// tokenize scans HTML into tags and text. It never rejects input: malformed
// markup degrades into text so that a document can still be read.
func tokenize(src string) []token {
	var out []token
	i := 0
	for i < len(src) {
		if src[i] != '<' {
			j := strings.IndexByte(src[i:], '<')
			if j < 0 {
				j = len(src) - i
			}
			out = append(out, token{kind: tokText, start: i, end: i + j})
			i += j
			continue
		}
		if strings.HasPrefix(src[i:], "<!--") {
			j := strings.Index(src[i:], "-->")
			if j < 0 {
				out = append(out, token{kind: tokOther, start: i, end: len(src)})
				break
			}
			out = append(out, token{kind: tokOther, start: i, end: i + j + 3})
			i += j + 3
			continue
		}
		if strings.HasPrefix(src[i:], "<!") || strings.HasPrefix(src[i:], "<?") {
			j := strings.IndexByte(src[i:], '>')
			if j < 0 {
				out = append(out, token{kind: tokOther, start: i, end: len(src)})
				break
			}
			out = append(out, token{kind: tokOther, start: i, end: i + j + 1})
			i += j + 1
			continue
		}
		closing := strings.HasPrefix(src[i:], "</")
		j := i + 1
		if closing {
			j++
		}
		if j >= len(src) || !isNameStart(src[j]) {
			// A '<' that does not start a tag. Text such as "in <3 days" is
			// common in prose, and treating it as a tag would swallow the rest
			// of the document.
			out = append(out, token{kind: tokText, start: i, end: i + 1})
			i++
			continue
		}
		nameStart := j
		for j < len(src) && isNameByte(src[j]) {
			j++
		}
		name := strings.ToLower(src[nameStart:j])
		attrs := map[string]string{}
		selfClose := false
		// Scan attributes up to the closing '>'.
		for j < len(src) && src[j] != '>' {
			if src[j] == '"' || src[j] == '\'' {
				q := src[j]
				j++
				for j < len(src) && src[j] != q {
					j++
				}
				if j < len(src) {
					j++
				}
				continue
			}
			if src[j] == '/' {
				selfClose = true
				j++
				continue
			}
			if isSpace(src[j]) {
				j++
				continue
			}
			ks := j
			for j < len(src) && !isSpace(src[j]) && src[j] != '=' && src[j] != '>' && src[j] != '/' {
				j++
			}
			key := strings.ToLower(src[ks:j])
			for j < len(src) && isSpace(src[j]) {
				j++
			}
			val := ""
			if j < len(src) && src[j] == '=' {
				j++
				for j < len(src) && isSpace(src[j]) {
					j++
				}
				if j < len(src) && (src[j] == '"' || src[j] == '\'') {
					q := src[j]
					j++
					vs := j
					for j < len(src) && src[j] != q {
						j++
					}
					val = src[vs:j]
					if j < len(src) {
						j++
					}
				} else {
					vs := j
					for j < len(src) && !isSpace(src[j]) && src[j] != '>' {
						j++
					}
					val = src[vs:j]
				}
			}
			if key != "" {
				attrs[key] = val
			}
		}
		if j < len(src) {
			j++ // consume '>'
		}
		tk := token{name: name, attrs: attrs, selfClose: selfClose, start: i, end: j}
		if closing {
			tk.kind = tokClose
		} else {
			tk.kind = tokOpen
		}
		out = append(out, tk)
		i = j
	}
	return out
}

// isNameStart reports whether c can begin an HTML tag name. HTML requires an
// ASCII letter there, which is what keeps prose like "<3" and "<-" as text.
func isNameStart(c byte) bool {
	return c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z'
}

func isNameByte(c byte) bool {
	return c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' || c >= '0' && c <= '9' ||
		c == '-' || c == '_' || c == ':' || c == '.'
}

func isSpace(c byte) bool {
	return c == ' ' || c == '\t' || c == '\n' || c == '\r' || c == '\f'
}

// ---------------------------------------------------------------------------
// Block splitting
// ---------------------------------------------------------------------------

// Block is one top-level element of a document, addressed by byte offsets.
type Block struct {
	Kind       string
	Tag        string
	Attrs      map[string]string
	Start      int // first byte of the element
	OpenEnd    int // first byte after the opening tag
	CloseStart int // first byte of the closing tag (== End for void elements)
	End        int // first byte after the element
}

// Raw returns the element exactly as it appears in src.
func (b Block) Raw(src string) string { return src[b.Start:b.End] }

// Inner returns the element's content, excluding its own tags.
func (b Block) Inner(src string) string { return src[b.OpenEnd:b.CloseStart] }

// Split cuts a document into its top-level blocks. Whitespace between blocks is
// not part of any block, so an unchanged block keeps its exact bytes.
func Split(src string) []Block {
	var blocks []Block
	toks := tokenize(src)
	depth := 0
	var cur Block
	for _, tk := range toks {
		switch {
		case tk.kind == tokOpen:
			void := voidTags[tk.name] || tk.selfClose
			if depth == 0 {
				if void {
					blocks = append(blocks, Block{
						Kind: kindOf(tk.name, tk.attrs), Tag: tk.name, Attrs: tk.attrs,
						Start: tk.start, OpenEnd: tk.end, CloseStart: tk.end, End: tk.end,
					})
					continue
				}
				cur = Block{
					Kind: kindOf(tk.name, tk.attrs), Tag: tk.name, Attrs: tk.attrs,
					Start: tk.start, OpenEnd: tk.end,
				}
				depth = 1
				continue
			}
			if !void {
				depth++
			}
		case tk.kind == tokClose:
			if depth == 0 {
				continue
			}
			depth--
			if depth == 0 {
				cur.CloseStart = tk.start
				cur.End = tk.end
				blocks = append(blocks, cur)
			}
		case tk.kind == tokText && depth == 0:
			if strings.TrimSpace(src[tk.start:tk.end]) == "" {
				continue
			}
			blocks = append(blocks, Block{
				Kind: KindText, Tag: "#text",
				Start: tk.start, OpenEnd: tk.start, CloseStart: tk.end, End: tk.end,
			})
		}
	}
	return blocks
}

func kindOf(tag string, attrs map[string]string) string {
	switch tag {
	case "p":
		return KindParagraph
	case "h1", "h2", "h3", "h4", "h5", "h6":
		return tag
	case "ul":
		return KindList
	case "ol":
		return KindOrdered
	case "table":
		return KindTable
	case "blockquote":
		return KindQuote
	case "pre":
		return KindCode
	case "hr":
		return KindRule
	case "div":
		if attrs["data-type"] == "horizontalRule" {
			return KindRule
		}
	}
	return KindRaw
}

// Rev is the revision identifier for a document body: a short hash of the bytes
// that were read. It lets a write refuse to overwrite somebody else's edit.
func Rev(src string) string {
	sum := sha256.Sum256([]byte(src))
	return hex.EncodeToString(sum[:8])
}

// ---------------------------------------------------------------------------
// Fragment tree
// ---------------------------------------------------------------------------

type node struct {
	tag   string
	attrs map[string]string
	text  string
	kids  []*node
	isTxt bool
}

func parseFragment(src string) *node {
	root := &node{tag: "#root"}
	stack := []*node{root}
	for _, tk := range tokenize(src) {
		switch tk.kind {
		case tokText:
			if tk.start == tk.end {
				continue
			}
			stack[len(stack)-1].kids = append(stack[len(stack)-1].kids,
				&node{isTxt: true, text: src[tk.start:tk.end]})
		case tokOpen:
			n := &node{tag: tk.name, attrs: tk.attrs}
			stack[len(stack)-1].kids = append(stack[len(stack)-1].kids, n)
			if !voidTags[tk.name] && !tk.selfClose {
				stack = append(stack, n)
			}
		case tokClose:
			for i := len(stack) - 1; i > 0; i-- {
				if stack[i].tag == tk.name {
					stack = stack[:i]
					break
				}
			}
		}
	}
	return root
}

func (n *node) childTags(tag string) []*node {
	var out []*node
	for _, k := range n.kids {
		if !k.isTxt && k.tag == tag {
			out = append(out, k)
		}
	}
	return out
}

// textContent flattens a subtree to plain text.
func (n *node) textContent() string {
	if n.isTxt {
		return html.UnescapeString(n.text)
	}
	if n.tag == "br" {
		return " "
	}
	var sb strings.Builder
	for _, k := range n.kids {
		sb.WriteString(k.textContent())
	}
	return sb.String()
}

// ---------------------------------------------------------------------------
// Read views
// ---------------------------------------------------------------------------

// ToMarkdown renders a document as GitHub-flavoured Markdown. Unmodelled
// elements are skipped rather than guessed at.
func ToMarkdown(src string) string {
	blocks := Split(src)
	parts := make([]string, 0, len(blocks))
	for _, b := range blocks {
		if s := blockMarkdown(b, src); s != "" {
			parts = append(parts, s)
		}
	}
	return strings.TrimSpace(strings.Join(parts, "\n\n")) + "\n"
}

// ToText renders a document as plain text. Block structure is expressed with
// line breaks only: neighbouring table cells and list items are separated, since
// gluing their text would turn two cells into one invented word and make the
// reader misquote the page.
func ToText(src string) string {
	blocks := Split(src)
	parts := make([]string, 0, len(blocks))
	for _, b := range blocks {
		var s string
		switch b.Kind {
		case KindText:
			s = html.UnescapeString(src[b.Start:b.End])
		case KindRule:
			continue
		case KindTable:
			n := parseFragment(b.Inner(src))
			lines := make([]string, 0, 4)
			for _, row := range tableRows(n) {
				lines = append(lines, strings.Join(row, "  "))
			}
			s = strings.Join(lines, "\n")
		case KindList, KindOrdered:
			s = strings.Join(plainItems(parseFragment(b.Inner(src))), "\n")
		case KindCode:
			s = strings.TrimRight(parseFragment(b.Inner(src)).textContent(), "\n")
		default:
			s = inlineText(parseFragment(b.Inner(src)))
		}
		s = strings.TrimSpace(collapseBlank(s))
		if s != "" {
			parts = append(parts, s)
		}
	}
	return strings.TrimSpace(strings.Join(parts, "\n\n")) + "\n"
}

// inlineText flattens inline HTML to text, keeping <br> as a line break and
// separating nested block elements, without inserting spaces inside words.
func inlineText(n *node) string {
	var sb strings.Builder
	for _, k := range n.kids {
		if k.isTxt {
			sb.WriteString(html.UnescapeString(k.text))
			continue
		}
		switch k.tag {
		case "br":
			sb.WriteString("\n")
		case "p", "div", "li", "blockquote":
			sb.WriteString("\n" + inlineText(k) + "\n")
		default:
			sb.WriteString(inlineText(k))
		}
	}
	return sb.String()
}

// plainItems returns one line per list item, recursing into nested lists.
func plainItems(n *node) []string {
	items := n.childTags("li")
	out := make([]string, 0, len(items))
	for _, li := range items {
		var nested []string
		body := &node{tag: "#li"}
		for _, k := range li.kids {
			if !k.isTxt && (k.tag == "ul" || k.tag == "ol") {
				nested = append(nested, plainItems(k)...)
				continue
			}
			body.kids = append(body.kids, k)
		}
		text := strings.TrimSpace(inlineText(body))
		if text != "" {
			out = append(out, text)
		}
		for _, n2 := range nested {
			out = append(out, "  "+n2)
		}
	}
	return out
}

// collapseBlank squeezes runs of blank lines into one.
func collapseBlank(s string) string {
	for strings.Contains(s, "\n\n\n") {
		s = strings.ReplaceAll(s, "\n\n\n", "\n\n")
	}
	return s
}

func blockMarkdown(b Block, src string) string {
	if b.Kind == KindText {
		return strings.TrimSpace(src[b.Start:b.End])
	}
	if b.Kind == KindRule {
		return "---"
	}
	n := parseFragment(b.Inner(src))
	switch b.Kind {
	case KindParagraph:
		return strings.TrimSpace(inlineMD(n, true))
	case "h1", "h2", "h3", "h4", "h5", "h6":
		lvl, _ := strconv.Atoi(b.Kind[1:])
		return strings.Repeat("#", lvl) + " " + strings.TrimSpace(inlineMD(n, true))
	case KindList, KindOrdered:
		return listMarkdown(n, b.Kind == KindOrdered, 0)
	case KindQuote:
		body := strings.TrimSpace(blocksMarkdown(n))
		if body == "" {
			return ""
		}
		lines := strings.Split(body, "\n")
		for i, l := range lines {
			lines[i] = "> " + l
		}
		return strings.Join(lines, "\n")
	case KindCode:
		lang := ""
		if cs := n.childTags("code"); len(cs) > 0 {
			if cls := cs[0].attrs["class"]; cls != "" {
				for _, f := range strings.Fields(cls) {
					if strings.HasPrefix(f, "language-") {
						lang = strings.TrimPrefix(f, "language-")
					}
				}
			}
		}
		body := strings.TrimRight(n.textContent(), "\n")
		return "```" + lang + "\n" + body + "\n```"
	case KindTable:
		return tableMarkdown(n)
	}
	return ""
}

// blocksMarkdown renders an element's block children so nested structures
// (list items, blockquotes) keep their inner paragraphs.
func blocksMarkdown(n *node) string {
	var parts []string
	var loose []*node
	for _, k := range n.kids {
		if k.isTxt {
			if strings.TrimSpace(k.text) != "" {
				loose = append(loose, k)
			}
			continue
		}
		if len(loose) > 0 {
			var sb strings.Builder
			for _, l := range loose {
				sb.WriteString(l.textContent())
			}
			parts = append(parts, strings.TrimSpace(sb.String()))
			loose = nil
		}
		switch k.tag {
		case "p", "li", "h1", "h2", "h3", "h4", "h5", "h6":
			parts = append(parts, strings.TrimSpace(inlineMD(k, true)))
		case "ul":
			parts = append(parts, listMarkdown(k, false, 0))
		case "ol":
			parts = append(parts, listMarkdown(k, true, 0))
		case "table":
			parts = append(parts, tableMarkdown(k))
		case "blockquote":
			parts = append(parts, blockquoteInner(k))
		case "pre":
			body := strings.TrimRight(k.textContent(), "\n")
			parts = append(parts, "```"+codeLang(k)+"\n"+body+"\n```")
		case "br":
			// no-op
		default:
			if s := strings.TrimSpace(inlineMD(k, true)); s != "" {
				parts = append(parts, s)
			}
		}
	}
	if len(loose) > 0 {
		var sb strings.Builder
		for _, l := range loose {
			sb.WriteString(l.textContent())
		}
		parts = append(parts, strings.TrimSpace(sb.String()))
	}
	return strings.Join(parts, "\n\n")
}

func blockquoteInner(n *node) string {
	body := strings.TrimSpace(blocksMarkdown(n))
	lines := strings.Split(body, "\n")
	for i, l := range lines {
		lines[i] = "> " + l
	}
	return strings.Join(lines, "\n")
}

func listMarkdown(n *node, ordered bool, depth int) string {
	items := n.childTags("li")
	lines := make([]string, 0, len(items))
	for i, li := range items {
		marker := "- "
		if ordered {
			marker = strconv.Itoa(i+1) + ". "
		}
		pad := strings.Repeat("  ", depth)
		var nested []string
		body := &node{tag: "#li"}
		for _, k := range li.kids {
			if !k.isTxt && (k.tag == "ul" || k.tag == "ol") {
				nested = append(nested, listMarkdown(k, k.tag == "ol", depth+1))
				continue
			}
			body.kids = append(body.kids, k)
		}
		text := strings.TrimSpace(blocksMarkdown(body))
		if text == "" {
			text = strings.TrimSpace(inlineMD(body, false))
		}
		if text == "" && len(nested) == 0 {
			continue
		}
		lines = append(lines, pad+marker+text)
		for _, n2 := range nested {
			lines = append(lines, n2)
		}
	}
	return strings.Join(lines, "\n")
}

func tableMarkdown(n *node) string {
	rows := tableRows(n)
	if len(rows) == 0 {
		return ""
	}
	width := 0
	for _, r := range rows {
		if len(r) > width {
			width = len(r)
		}
	}
	var sb strings.Builder
	for i, r := range rows {
		cells := make([]string, width)
		for j := range cells {
			if j < len(r) {
				// cellText already escaped literal metacharacters; escaping the
				// whole cell again would turn the emphasis it emits into
				// literal "\*\*bold\*\*". Only newlines need collapsing.
				cells[j] = strings.ReplaceAll(r[j], "\n", " ")
			}
		}
		sb.WriteString("| " + strings.Join(cells, " | ") + " |\n")
		if i == 0 {
			sep := make([]string, width)
			for j := range sep {
				sep[j] = "---"
			}
			sb.WriteString("| " + strings.Join(sep, " | ") + " |\n")
		}
	}
	return strings.TrimRight(sb.String(), "\n")
}

// tableRows returns one slice of cell text per row.
func tableRows(n *node) [][]string {
	var rows [][]string
	var walk func(*node)
	walk = func(cur *node) {
		for _, k := range cur.kids {
			if k.isTxt {
				continue
			}
			switch k.tag {
			case "tr":
				var cells []string
				for _, c := range k.kids {
					if c.isTxt {
						continue
					}
					if c.tag == "td" || c.tag == "th" {
						cells = append(cells, cellText(c))
					}
				}
				rows = append(rows, cells)
			case "thead", "tbody", "tfoot":
				walk(k)
			}
		}
	}
	walk(n)
	return rows
}

func cellText(c *node) string {
	// Cells usually wrap their content in a paragraph; render the first
	// paragraph and append anything else.
	var parts []string
	for _, k := range c.kids {
		if k.isTxt {
			if s := strings.TrimSpace(k.text); s != "" {
				parts = append(parts, mdEscape(html.UnescapeString(s)))
			}
			continue
		}
		parts = append(parts, strings.TrimSpace(inlineMD(k, true)))
	}
	return strings.TrimSpace(strings.Join(parts, " "))
}

// isMDEscape reports whether c may follow a backslash as an escape. It mirrors
// mdEscape and mdUnescape so that all three agree on one set.
func isMDEscape(c byte) bool {
	switch c {
	case '\\', '*', '`', '[', ']', '|':
		return true
	}
	return false
}

func mdEscape(s string) string {
	var sb strings.Builder
	for _, r := range s {
		switch r {
		case '\\', '*', '`', '[', ']', '|':
			sb.WriteByte('\\')
		}
		sb.WriteRune(r)
	}
	return sb.String()
}

func mdUnescape(s string) string {
	var sb strings.Builder
	for i := 0; i < len(s); i++ {
		if s[i] == '\\' && i+1 < len(s) {
			switch s[i+1] {
			case '\\', '*', '`', '[', ']', '|':
				sb.WriteByte(s[i+1])
				i++
				continue
			}
		}
		sb.WriteByte(s[i])
	}
	return sb.String()
}

// inlineMD renders inline HTML as Markdown. When escapeText is true, literal
// Markdown metacharacters in text nodes are backslash-escaped so the output can
// be parsed back without change of meaning.
func inlineMD(n *node, escapeText bool) string {
	if n.isTxt {
		t := html.UnescapeString(n.text)
		if escapeText {
			return mdEscape(t)
		}
		return t
	}
	switch n.tag {
	case "br":
		return "\n"
	case "strong", "b":
		if inner := strings.TrimSpace(kidsMD(n, escapeText)); inner != "" {
			return "**" + inner + "**"
		}
		return ""
	case "em", "i":
		if inner := strings.TrimSpace(kidsMD(n, escapeText)); inner != "" {
			return "*" + inner + "*"
		}
		return ""
	case "code":
		return "`" + n.textContent() + "`"
	case "s", "del", "strike":
		return "~~" + strings.TrimSpace(kidsMD(n, escapeText)) + "~~"
	case "a":
		return "[" + strings.TrimSpace(kidsMD(n, escapeText)) + "](" + n.attrs["href"] + ")"
	case "img":
		alt := n.attrs["alt"]
		return "![" + alt + "](" + n.attrs["src"] + ")"
	}
	return kidsMD(n, escapeText)
}

func kidsMD(n *node, escapeText bool) string {
	var sb strings.Builder
	for _, k := range n.kids {
		sb.WriteString(inlineMD(k, escapeText))
	}
	return sb.String()
}

// ToBlocks returns the JSON view: one compact object per block, carrying the
// index the write side expects.
func ToBlocks(src string) ([]map[string]any, int) {
	blocks := Split(src)
	out := make([]map[string]any, 0, len(blocks))
	unsupported := 0
	for i, b := range blocks {
		switch b.Kind {
		case KindRule:
			out = append(out, map[string]any{"i": i, "t": KindRule})
		case KindText:
			out = append(out, map[string]any{"i": i, "t": KindText, "c": strings.TrimSpace(src[b.Start:b.End])})
		case KindParagraph, "h1", "h2", "h3", "h4", "h5", "h6":
			n := parseFragment(b.Inner(src))
			c := strings.TrimSpace(inlineMD(n, true))
			if c == "" && b.Kind == KindParagraph {
				out = append(out, map[string]any{"i": i, "t": KindParagraph, "c": ""})
				continue
			}
			out = append(out, map[string]any{"i": i, "t": b.Kind, "c": c})
		case KindList, KindOrdered:
			n := parseFragment(b.Inner(src))
			out = append(out, map[string]any{"i": i, "t": b.Kind, "items": listItems(n)})
		case KindTable:
			n := parseFragment(b.Inner(src))
			rows := tableRows(n)
			out = append(out, map[string]any{"i": i, "t": KindTable, "rows": rows})
		case KindQuote:
			n := parseFragment(b.Inner(src))
			out = append(out, map[string]any{"i": i, "t": KindQuote, "c": strings.TrimSpace(blocksMarkdown(n))})
		case KindCode:
			n := parseFragment(b.Inner(src))
			m := map[string]any{"i": i, "t": KindCode, "c": strings.TrimRight(n.textContent(), "\n")}
			if lang := codeLang(n); lang != "" {
				m["lang"] = lang
			}
			out = append(out, m)
		default:
			unsupported++
			out = append(out, map[string]any{"i": i, "t": KindRaw, "bytes": b.End - b.Start})
		}
	}
	return out, unsupported
}

func codeLang(n *node) string {
	if cs := n.childTags("code"); len(cs) > 0 {
		for _, f := range strings.Fields(cs[0].attrs["class"]) {
			if strings.HasPrefix(f, "language-") {
				return strings.TrimPrefix(f, "language-")
			}
		}
	}
	return ""
}

func listItems(n *node) []string {
	items := n.childTags("li")
	out := make([]string, 0, len(items))
	for _, li := range items {
		var nested []string
		body := &node{tag: "#li"}
		for _, k := range li.kids {
			if !k.isTxt && (k.tag == "ul" || k.tag == "ol") {
				nested = append(nested, listItems(k)...)
				continue
			}
			body.kids = append(body.kids, k)
		}
		text := strings.TrimSpace(blocksMarkdown(body))
		for _, n2 := range nested {
			text += "\n  " + n2
		}
		out = append(out, text)
	}
	return out
}

// ---------------------------------------------------------------------------
// Write side
// ---------------------------------------------------------------------------

// Edit addresses one block of the revision it was read from.
type Edit struct {
	Index      int
	Content    string
	Cell       bool
	Row, Col   int
	InsertType string // non-empty: insert a new block after Index
}

// ApplyEdits returns a new document with the edits spliced in. Untouched blocks
// keep their exact bytes, because the document is rebuilt block by block rather
// than patched by offsets that would shift as content changes length.
func ApplyEdits(src string, edits []Edit) (string, error) {
	blocks := Split(src)
	if len(edits) == 0 {
		return src, nil
	}
	replacements := map[int]Edit{}
	inserts := map[int][]string{}
	for _, e := range edits {
		if e.Index < 0 || e.Index >= len(blocks) {
			return "", fmt.Errorf("block index %d is out of range: this revision has %d blocks (0-%d)",
				e.Index, len(blocks), len(blocks)-1)
		}
		if _, dup := replacements[e.Index]; dup && e.InsertType == "" {
			return "", fmt.Errorf("block %d was edited twice; combine the changes into one edit", e.Index)
		}
		if e.InsertType != "" {
			frag := renderBlock(e.InsertType, e.Content)
			if frag == "" {
				return "", fmt.Errorf("cannot insert a block of type %q", e.InsertType)
			}
			inserts[e.Index] = append(inserts[e.Index], frag)
			continue
		}
		replacements[e.Index] = e
	}

	var sb strings.Builder
	pos := 0
	for i, b := range blocks {
		sb.WriteString(src[pos:b.Start])
		edited, ok := replacements[i]
		if ok {
			raw, err := renderEdited(src, b, edited)
			if err != nil {
				return "", err
			}
			sb.WriteString(raw)
		} else {
			sb.WriteString(b.Raw(src))
		}
		for _, frag := range inserts[i] {
			sb.WriteString(frag)
		}
		pos = b.End
	}
	sb.WriteString(src[pos:])
	return sb.String(), nil
}

// renderEdited rebuilds one block with new content, keeping the block's own
// opening and closing tags so editor classes and attributes survive.
func renderEdited(src string, b Block, e Edit) (string, error) {
	switch b.Kind {
	case KindText:
		return html.EscapeString(mdUnescape(e.Content)), nil
	case KindParagraph, "h1", "h2", "h3", "h4", "h5", "h6":
		return src[b.Start:b.OpenEnd] + inlineToHTML(e.Content) + src[b.CloseStart:b.End], nil
	case KindQuote:
		return src[b.Start:b.OpenEnd] + quoteInner(e.Content) + src[b.CloseStart:b.End], nil
	case KindCode:
		return src[b.Start:b.OpenEnd] + html.EscapeString(mdUnescape(e.Content)) + src[b.CloseStart:b.End], nil
	case KindList, KindOrdered:
		inner, err := listInner(strings.Split(e.Content, "\n"))
		if err != nil {
			return "", err
		}
		return src[b.Start:b.OpenEnd] + inner + src[b.CloseStart:b.End], nil
	case KindTable:
		if !e.Cell {
			return "", fmt.Errorf("block %d is a table: pass cell:[row,col] to edit one cell, or use "+
				"description_html to restructure it", e.Index)
		}
		raw := b.Raw(src)
		return replaceCellIn(raw, b.OpenEnd-b.Start, e.Row, e.Col, e.Content)
	case KindRule:
		return "", fmt.Errorf("block %d is a horizontal rule and has no content to replace", e.Index)
	}
	return "", fmt.Errorf("block %d is an unmodelled %q element; edit it through description_html",
		e.Index, b.Tag)
}

// replaceCellIn rewrites one table cell inside a block's raw markup, keeping the
// row and cell attributes (colspan, rowspan, width) untouched.
func replaceCellIn(raw string, openEnd int, row, col int, content string) (string, error) {
	type span struct{ start, end int }
	var cells [][]span
	var cellStart = -1
	curRow := -1
	// A table nested inside a cell must not contribute rows or cells: only the
	// outermost table's own tr/td are addressable. Counting the inner ones made
	// an edit land in the nested table instead of the cell that was named.
	depth := 0
	for _, tk := range tokenize(raw) {
		if tk.kind == tokOpen && tk.name == "table" {
			depth++
			continue
		}
		if tk.kind == tokClose && tk.name == "table" {
			if depth > 0 {
				depth--
			}
			continue
		}
		if depth > 1 {
			continue
		}
		switch tk.kind {
		case tokOpen:
			switch tk.name {
			case "tr":
				cells = append(cells, nil)
				curRow = len(cells) - 1
			case "td", "th":
				if curRow >= 0 {
					cellStart = tk.end
				}
			}
		case tokClose:
			if (tk.name == "td" || tk.name == "th") && curRow >= 0 && cellStart >= 0 {
				cells[curRow] = append(cells[curRow], span{cellStart, tk.start})
				cellStart = -1
			}
		}
	}
	if row < 0 || row >= len(cells) {
		return "", fmt.Errorf("table row %d is out of range: this table has %d rows", row, len(cells))
	}
	if col < 0 || col >= len(cells[row]) {
		return "", fmt.Errorf("table cell [%d,%d] is out of range: row %d has %d cells", row, col, row, len(cells[row]))
	}
	sp := cells[row][col]
	return raw[:sp.start] + cellHTML(content) + raw[sp.end:], nil
}

// renderBlock builds a canonical block of the given type. Used only for blocks
// this tool creates, never for rewriting existing ones.
func renderBlock(kind, content string) string {
	switch kind {
	case KindParagraph:
		return `<p class="editor-paragraph-block">` + inlineToHTML(content) + `</p>`
	case "h1", "h2", "h3", "h4", "h5", "h6":
		return `<` + kind + ` class="editor-heading-block">` + inlineToHTML(content) + `</` + kind + `>`
	case KindList, KindOrdered:
		inner, err := listInner(strings.Split(content, "\n"))
		if err != nil || strings.TrimSpace(inner) == "" {
			return ""
		}
		cls := "list-disc pl-7 space-y-(--list-spacing-y)"
		if kind == KindOrdered {
			cls = "list-decimal pl-7 space-y-(--list-spacing-y)"
		}
		return `<` + kind + ` class="` + cls + `">` + inner + `</` + kind + `>`
	case KindQuote:
		return "<blockquote>" + quoteInner(content) + "</blockquote>"
	case KindCode:
		return "<pre><code>" + html.EscapeString(mdUnescape(content)) + "</code></pre>"
	case KindRule:
		return `<div class="py-4 border-strong-1" data-type="horizontalRule"><div></div></div>`
	}
	return ""
}

func listInner(lines []string) (string, error) {
	var sb strings.Builder
	for _, l := range lines {
		t := strings.TrimSpace(l)
		if t == "" {
			continue
		}
		t = strings.TrimPrefix(t, "-")
		t = strings.TrimPrefix(t, "*")
		t = strings.TrimSpace(t)
		if strings.HasPrefix(t, "1.") {
			t = strings.TrimSpace(strings.TrimPrefix(t, "1."))
		}
		sb.WriteString(`<li class="not-prose space-y-2"><p class="editor-paragraph-block">` +
			inlineToHTML(t) + `</p></li>`)
	}
	return sb.String(), nil
}

func quoteInner(content string) string {
	var sb strings.Builder
	for _, l := range strings.Split(strings.TrimSpace(content), "\n") {
		l = strings.TrimSpace(l)
		if l == "" {
			continue
		}
		sb.WriteString(`<p class="editor-paragraph-block">` + inlineToHTML(l) + `</p>`)
	}
	return sb.String()
}

func cellHTML(content string) string {
	return `<p class="editor-paragraph-block">` + inlineToHTML(content) + `</p>`
}

// inlineToHTML converts inline Markdown to HTML. It understands **bold**,
// *italic*, `code`, [text](url) and ![alt](src); everything else is literal text.
func inlineToHTML(md string) string {
	var sb strings.Builder
	for i := 0; i < len(md); {
		switch {
		case md[i] == '\\':
			// Only the characters mdEscape produces are escapes. Anything else
			// is literal: "C:\Users\x" and "\d+" must keep their backslash.
			if i+1 < len(md) && isMDEscape(md[i+1]) {
				sb.WriteString(html.EscapeString(string(md[i+1])))
				i += 2
				continue
			}
			sb.WriteByte('\\')
			i++
		case strings.HasPrefix(md[i:], "**"):
			if j := strings.Index(md[i+2:], "**"); j > 0 {
				sb.WriteString("<strong>" + inlineToHTML(md[i+2:i+2+j]) + "</strong>")
				i += 2 + j + 2
				continue
			}
			sb.WriteString("**")
			i += 2
		case md[i] == '*':
			if j := strings.IndexByte(md[i+1:], '*'); j > 0 {
				sb.WriteString("<em>" + inlineToHTML(md[i+1:i+1+j]) + "</em>")
				i += 1 + j + 1
				continue
			}
			sb.WriteByte('*')
			i++
		case md[i] == '`':
			if j := strings.IndexByte(md[i+1:], '`'); j >= 0 {
				sb.WriteString("<code>" + html.EscapeString(md[i+1:i+1+j]) + "</code>")
				i += 1 + j + 1
				continue
			}
			sb.WriteByte('`')
			i++
		case strings.HasPrefix(md[i:], "!["):
			alt, src, next, ok := parseLink(md, i+1)
			if ok {
				sb.WriteString(`<img alt="` + html.EscapeString(alt) + `" src="` + html.EscapeString(src) + `">`)
				i = next
				continue
			}
			sb.WriteByte('!')
			i++
		case md[i] == '!':
			// "!" only starts an image when the next byte is "["; on its own it
			// is text. Without this case the default branch matched nothing and
			// the loop never advanced.
			sb.WriteByte('!')
			i++
		case md[i] == '[':
			text, href, next, ok := parseLink(md, i)
			if ok {
				sb.WriteString(`<a href="` + html.EscapeString(href) + `">` + inlineToHTML(text) + `</a>`)
				i = next
				continue
			}
			sb.WriteString("[")
			i++
		default:
			j := i
			for j < len(md) && !strings.ContainsRune("\\*`[!", rune(md[j])) {
				j++
			}
			sb.WriteString(html.EscapeString(md[i:j]))
			i = j
		}
	}
	return sb.String()
}

// parseLink reads "[text](href)" starting at the '[' at pos.
func parseLink(s string, pos int) (text, href string, next int, ok bool) {
	if pos >= len(s) || s[pos] != '[' {
		return "", "", 0, false
	}
	depth := 0
	end := -1
	for i := pos; i < len(s); i++ {
		switch s[i] {
		case '[':
			depth++
		case ']':
			depth--
			if depth == 0 {
				end = i
			}
		}
		if end >= 0 {
			break
		}
	}
	if end < 0 || end+1 >= len(s) || s[end+1] != '(' {
		return "", "", 0, false
	}
	close := strings.IndexByte(s[end+2:], ')')
	if close < 0 {
		return "", "", 0, false
	}
	return s[pos+1 : end], s[end+2 : end+2+close], end + 2 + close + 1, true
}

// ---------------------------------------------------------------------------
// Write verification
// ---------------------------------------------------------------------------

// Compare reports whether every block that was not edited still appears, in
// order and byte for byte, in the stored document. byteExact is false when only
// a whitespace-normalised match held, which still proves that no structure or
// attribute was lost.
func Compare(before, after string, edited map[int]bool) (ok bool, byteExact bool, problems []string) {
	oldBlocks := Split(before)
	newBlocks := Split(after)
	j := 0
	byteExact = true
	for i, b := range oldBlocks {
		if edited[i] {
			continue
		}
		want := b.Raw(before)
		found := -1
		for k := j; k < len(newBlocks); k++ {
			if newBlocks[k].Raw(after) == want {
				found = k
				break
			}
		}
		if found < 0 {
			norm := normalize(want)
			for k := j; k < len(newBlocks); k++ {
				if normalize(newBlocks[k].Raw(after)) == norm {
					found = k
					byteExact = false
					break
				}
			}
		}
		if found < 0 {
			problems = append(problems, fmt.Sprintf("block %d (%s) is missing or was rewritten", i, b.Kind))
			continue
		}
		j = found + 1
	}
	return len(problems) == 0, byteExact, problems
}

func normalize(s string) string {
	s = strings.ReplaceAll(s, "\r\n", "\n")
	s = strings.ReplaceAll(s, "/>", ">")
	s = strings.Join(strings.Fields(s), " ")
	for strings.Contains(s, "> <") {
		s = strings.ReplaceAll(s, "> <", "><")
	}
	return strings.TrimSpace(s)
}

// EditedIndexes is a convenience helper for Compare.
func EditedIndexes(edits []Edit) map[int]bool {
	m := make(map[int]bool, len(edits))
	for _, e := range edits {
		m[e.Index] = true
	}
	return m
}
