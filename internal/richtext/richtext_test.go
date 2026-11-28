package richtext

import (
	"strings"
	"testing"
	"time"
)

// fixtures mirror markup observed in a real Plane CE page: editor classes, emoji
// spans, cell spans and the horizontal-rule div.
const (
	docPara = `<p class="editor-paragraph-block">Welcome to your <strong>Project Pages</strong> — ` +
		`the docs hub.</p>`
	docRule = `<div class="py-4 border-strong-1" data-type="horizontalRule"><div></div></div>`
	docHead = `<h2 class="editor-heading-block"><span data-name="compass" data-type="emoji">🧭</span> Project Design</h2>`
	docTbl  = `<table><tbody>` +
		`<tr style=""><th colspan="1" rowspan="1" colwidth="150" background="none"><p class="editor-paragraph-block">Term</p></th>` +
		`<th colspan="1" rowspan="1" colwidth="150" background="none"><p class="editor-paragraph-block">Meaning</p></th></tr>` +
		`<tr style=""><td colspan="1" rowspan="1" colwidth="150" background="none"><p class="editor-paragraph-block">CE</p></td>` +
		`<td colspan="1" rowspan="1" colwidth="150" background="none"><p class="editor-paragraph-block">Community Edition</p></td></tr>` +
		`</tbody></table>`
	docQuote = `<blockquote><p class="editor-paragraph-block">quoted line</p></blockquote>`
	docList  = `<ul class="list-disc pl-7 space-y-(--list-spacing-y)"><li class="not-prose space-y-2">` +
		`<p class="editor-paragraph-block">one</p></li><li class="not-prose space-y-2">` +
		`<p class="editor-paragraph-block">two</p></li></ul>`
	docCode  = `<pre><code class="language-bash">Frontend → GraphQL → Backend` + "\n" + `PostgreSQL for cache</code></pre>`
	docEmpty = `<p class="editor-paragraph-block"></p>`
)

var doc = docPara + docRule + docHead + docTbl + docQuote + docList + docCode + docEmpty

func TestSplitKinds(t *testing.T) {
	want := []string{KindParagraph, KindRule, "h2", KindTable, KindQuote, KindList, KindCode, KindParagraph}
	blocks := Split(doc)
	if len(blocks) != len(want) {
		t.Fatalf("got %d blocks, want %d", len(blocks), len(want))
	}
	for i, b := range blocks {
		if b.Kind != want[i] {
			t.Errorf("block %d: kind %q, want %q", i, b.Kind, want[i])
		}
	}
}

func TestSplitPreservesBytes(t *testing.T) {
	// Every block's raw slice must be an exact substring, and concatenating the
	// gaps plus the raws must rebuild the document.
	blocks := Split(doc)
	var sb strings.Builder
	pos := 0
	for _, b := range blocks {
		sb.WriteString(doc[pos:b.Start])
		sb.WriteString(b.Raw(doc))
		pos = b.End
	}
	sb.WriteString(doc[pos:])
	if sb.String() != doc {
		t.Fatal("splitting did not preserve the document bytes")
	}
}

func TestMarkdown(t *testing.T) {
	md := ToMarkdown(doc)
	for _, want := range []string{
		"Welcome to your **Project Pages** — the docs hub.",
		"\n---\n",
		"## 🧭 Project Design",
		"| Term | Meaning |\n| --- | --- |\n| CE | Community Edition |",
		"> quoted line",
		"- one\n- two",
		"```bash\nFrontend → GraphQL → Backend\nPostgreSQL for cache\n```",
	} {
		if !strings.Contains(md, want) {
			t.Errorf("markdown is missing %q\n---\n%s", want, md)
		}
	}
	if strings.Contains(md, "editor-paragraph-block") {
		t.Error("markdown leaked an editor class")
	}
}

func TestText(t *testing.T) {
	txt := ToText(doc)
	if strings.Contains(txt, "<") {
		t.Errorf("text still contains markup: %q", txt)
	}
	if !strings.Contains(txt, "Community Edition") || !strings.Contains(txt, "quoted line") {
		t.Errorf("text dropped content: %q", txt)
	}
}

func TestBlocksJSON(t *testing.T) {
	blocks, unsupported := ToBlocks(doc)
	if unsupported != 0 {
		t.Errorf("unsupported = %d, want 0: every block in this fixture is modelled", unsupported)
	}
	if len(blocks) != 8 {
		t.Fatalf("got %d blocks, want 8", len(blocks))
	}
	if blocks[2]["t"] != "h2" || !strings.Contains(blocks[2]["c"].(string), "Project Design") {
		t.Errorf("heading block wrong: %v", blocks[2])
	}
	rows, ok := blocks[3]["rows"].([][]string)
	if !ok || len(rows) != 2 || rows[1][1] != "Community Edition" {
		t.Errorf("table block wrong: %v", blocks[3])
	}
	if blocks[6]["lang"] != "bash" {
		t.Errorf("code language lost: %v", blocks[6])
	}
	if blocks[1]["t"] != KindRule {
		t.Errorf("rule block wrong: %v", blocks[1])
	}
}

func TestRev(t *testing.T) {
	a := Rev(doc)
	if len(a) != 16 {
		t.Fatalf("rev length %d, want 16", len(a))
	}
	if a != Rev(doc) {
		t.Fatal("rev is not stable")
	}
	if a == Rev(doc+" ") {
		t.Fatal("rev ignores changes")
	}
}

func TestEditParagraphKeepsEnvelope(t *testing.T) {
	out, err := ApplyEdits(doc, []Edit{{Index: 0, Content: "rewritten **body**"}})
	if err != nil {
		t.Fatal(err)
	}
	if !strings.HasPrefix(out, `<p class="editor-paragraph-block">rewritten <strong>body</strong></p>`) {
		t.Errorf("paragraph edit lost its envelope: %q", out[:120])
	}
	ok, exact, problems := Compare(doc, out, map[int]bool{0: true})
	if !ok || !exact {
		t.Fatalf("compare failed: ok=%v exact=%v %v", ok, exact, problems)
	}
	if !strings.Contains(out, docTbl) {
		t.Error("the table should be byte-identical after editing another block")
	}
}

func TestEditCellKeepsSpans(t *testing.T) {
	out, err := ApplyEdits(doc, []Edit{{Index: 3, Cell: true, Row: 1, Col: 1, Content: "Community Edition (CE)"}})
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(out, `colspan="1" rowspan="1" colwidth="150" background="none"><p class="editor-paragraph-block">Community Edition (CE)`) {
		t.Errorf("cell edit did not keep the cell attributes: %s", out)
	}
	if strings.Contains(out, ">Community Edition<") {
		t.Error("cell edit did not replace the old text")
	}
	ok, exact, problems := Compare(doc, out, map[int]bool{3: true})
	if !ok || !exact {
		t.Fatalf("compare failed: ok=%v exact=%v %v", ok, exact, problems)
	}
}

func TestEditRejections(t *testing.T) {
	cases := []struct {
		name string
		edit Edit
		want string
	}{
		{"table without cell", Edit{Index: 3, Content: "x"}, "cell:[row,col]"},
		{"rule has no content", Edit{Index: 1, Content: "x"}, "horizontal rule"},
		{"index out of range", Edit{Index: 99, Content: "x"}, "out of range"},
		{"cell row out of range", Edit{Index: 3, Cell: true, Row: 9, Col: 0, Content: "x"}, "row 9 is out of range"},
		{"cell col out of range", Edit{Index: 3, Cell: true, Row: 0, Col: 9, Content: "x"}, "out of range"},
		{"duplicate edit", Edit{Index: 0, Content: "a"}, ""},
	}
	for _, tc := range cases {
		edits := []Edit{tc.edit}
		if tc.name == "duplicate edit" {
			edits = []Edit{{Index: 0, Content: "a"}, {Index: 0, Content: "b"}}
		}
		_, err := ApplyEdits(doc, edits)
		if err == nil {
			t.Errorf("%s: expected an error", tc.name)
			continue
		}
		if tc.want != "" && !strings.Contains(err.Error(), tc.want) {
			t.Errorf("%s: error %q does not mention %q", tc.name, err, tc.want)
		}
	}
}

func TestInsertBlock(t *testing.T) {
	out, err := ApplyEdits(doc, []Edit{{Index: 0, InsertType: KindParagraph, Content: "inserted"}})
	if err != nil {
		t.Fatal(err)
	}
	blocks := Split(out)
	if len(blocks) != len(Split(doc))+1 {
		t.Fatalf("got %d blocks after insert, want %d", len(blocks), len(Split(doc))+1)
	}
	if !strings.Contains(out, `<p class="editor-paragraph-block">inserted</p>`) {
		t.Errorf("insert produced no canonical paragraph: %s", out)
	}
	ok, _, problems := Compare(doc, out, map[int]bool{0: true})
	if !ok {
		t.Fatalf("insert broke untouched blocks: %v", problems)
	}
}

func TestCompareDetectsStructuralLoss(t *testing.T) {
	// Simulate a naive round trip that flattens the table into paragraphs.
	lossy := strings.Replace(doc, docTbl, `<p class="editor-paragraph-block">| Term | Meaning |</p>`, 1)
	ok, _, problems := Compare(doc, lossy, map[int]bool{0: true})
	if ok {
		t.Fatal("compare accepted a document whose table was flattened")
	}
	if len(problems) != 1 || !strings.Contains(problems[0], "block 3") {
		t.Fatalf("unexpected problems: %v", problems)
	}
}

func TestInlineRoundTrip(t *testing.T) {
	cases := []struct{ md, html string }{
		{"plain", "plain"},
		{"**bold**", "<strong>bold</strong>"},
		{"*italic*", "<em>italic</em>"},
		{"`x=1`", "<code>x=1</code>"},
		{"[link](https://example.com/a?b=1&c=2)", `<a href="https://example.com/a?b=1&amp;c=2">link</a>`},
		{"a < b", "a &lt; b"},
	}
	for _, tc := range cases {
		if got := inlineToHTML(tc.md); got != tc.html {
			t.Errorf("inlineToHTML(%q) = %q, want %q", tc.md, got, tc.html)
		}
	}
}

// Prose such as "in <3 days" must stay text: reading it as a tag name made the
// tokenizer swallow the rest of the document, so the page read as empty.
func TestAngleBracketInProseStaysText(t *testing.T) {
	src := `<p class="editor-paragraph-block">finish in <3 days</p>` +
		`<p class="editor-paragraph-block">a <5 and a <3</p>` +
		`<p class="editor-paragraph-block">next</p>`
	if n := len(Split(src)); n != 3 {
		t.Fatalf("blocks = %d, want 3", n)
	}
	md := ToMarkdown(src)
	for _, want := range []string{"<3 days", "<5 and a <3", "next"} {
		if !strings.Contains(md, want) {
			t.Errorf("markdown lost %q: %q", want, md)
		}
	}
	txt := ToText(src)
	if !strings.Contains(txt, "<3 days") || !strings.Contains(txt, "next") {
		t.Errorf("text view lost prose: %q", txt)
	}
}

// A backslash that does not start one of the escapes this package emits is
// literal: dropping it silently corrupted Windows paths and regexes.
func TestInlineKeepsUnknownBackslashes(t *testing.T) {
	got := inlineToHTML(`C:\Users\x and \d+ or \*literal\*`)
	if !strings.Contains(got, `C:\Users\x`) {
		t.Errorf("backslash path lost: %q", got)
	}
	if !strings.Contains(got, `\d+`) {
		t.Errorf("regex backslash lost: %q", got)
	}
	if !strings.Contains(got, `*literal*`) || strings.Contains(got, "<em>") {
		t.Errorf("escaped asterisks should stay literal: %q", got)
	}
}

// A table nested inside a cell used to shift the row and cell indexes, so an
// edit addressed at the outer table landed in the inner one without an error.
func TestNestedTableEditTargetsOuterCell(t *testing.T) {
	src := `<table><tbody><tr><td><p>outer</p><table><tbody>` +
		`<tr><td><p>inner</p></td><td><p>inner2</p></td></tr>` +
		`</tbody></table></td><td><p>b</p></td></tr></tbody></table>`

	blocks, _ := ToBlocks(src)
	rows, _ := blocks[0]["rows"].([][]string)
	if len(rows) != 1 || len(rows[0]) != 2 {
		t.Fatalf("rows = %v, want one row with two cells", rows)
	}

	out, err := ApplyEdits(src, []Edit{{Index: 0, Cell: true, Row: 0, Col: 1, Content: "B!"}})
	if err != nil {
		t.Fatalf("editing the outer cell failed: %v", err)
	}
	if !strings.Contains(out, `<p class="editor-paragraph-block">B!</p>`) {
		t.Errorf("the named cell was not the one edited: %s", out)
	}
	if !strings.Contains(out, "inner2") || !strings.Contains(out, "outer") {
		t.Errorf("the nested table was disturbed: %s", out)
	}

	if _, err := ApplyEdits(src, []Edit{{Index: 0, Cell: true, Row: 1, Col: 0, Content: "x"}}); err == nil ||
		!strings.Contains(err.Error(), "row 1") {
		t.Errorf("row 1 must be out of range, got %v", err)
	}
}

// Every byte that stops the scanner must advance it. An unhandled "!" used to
// loop forever, so a body containing "Hello!" hung the whole tool call.
func TestInlineToHTMLTerminatesOnMetacharacters(t *testing.T) {
	done := make(chan string, 1)
	go func() { done <- inlineToHTML("Hello! \\ * ` [ ! \\d") }()
	select {
	case got := <-done:
		for _, want := range []string{"Hello!", "[", "\\d"} {
			if !strings.Contains(got, want) {
				t.Errorf("inlineToHTML lost %q: %q", want, got)
			}
		}
	case <-time.After(2 * time.Second):
		t.Fatal("inlineToHTML did not terminate")
	}
}

func TestMarkdownEscaping(t *testing.T) {
	src := `<p class="editor-paragraph-block">a * b | c [d]</p>`
	blocks, _ := ToBlocks(src)
	content := blocks[0]["c"].(string)
	out, err := ApplyEdits(src, []Edit{{Index: 0, Content: content}})
	if err != nil {
		t.Fatal(err)
	}
	txt := ToText(out)
	if !strings.Contains(txt, "a * b | c [d]") {
		t.Errorf("escaping changed the text: %q", txt)
	}
}

func TestMarkdownKeepsEmphasisInsideCells(t *testing.T) {
	src := `<table><tbody><tr><th><p>Field</p></th><th><p>Details</p></th></tr>` +
		`<tr><td><p><strong>Project Name</strong></p></td>` +
		`<td><p>an a * b literal</p></td></tr></tbody></table>`
	md := ToMarkdown(src)
	if !strings.Contains(md, "**Project Name**") {
		t.Errorf("bold inside a cell lost its markers: %q", md)
	}
	if strings.Contains(md, `\*\*`) {
		t.Errorf("bold markers escaped as literal text: %q", md)
	}
	if !strings.Contains(md, `a \* b`) {
		t.Errorf("literal asterisk in a cell was not escaped: %q", md)
	}
}

func TestStrayText(t *testing.T) {
	src := "loose words<p>inside</p>"
	blocks := Split(src)
	if len(blocks) != 2 || blocks[0].Kind != KindText {
		t.Fatalf("stray text not split out: %+v", blocks)
	}
	out, err := ApplyEdits(src, []Edit{{Index: 0, Content: "replaced"}})
	if err != nil {
		t.Fatal(err)
	}
	if out != "replaced<p>inside</p>" {
		t.Errorf("stray text edit = %q", out)
	}
}

func TestUnmodelledBlockIsRefused(t *testing.T) {
	src := `<div class="custom">x</div><p>y</p>`
	if Split(src)[0].Kind != KindRaw {
		t.Fatal("expected a raw block")
	}
	if _, err := ApplyEdits(src, []Edit{{Index: 0, Content: "z"}}); err == nil ||
		!strings.Contains(err.Error(), "description_html") {
		t.Fatalf("expected a redirect to description_html, got %v", err)
	}
}

func TestTextSeparatesCellsAndItems(t *testing.T) {
	// Gluing neighbours would turn two cells into one invented word, which is a
	// silent misreading of the page rather than a cosmetic loss.
	txt := ToText(docTbl + docList)
	if strings.Contains(txt, "TermMeaning") || strings.Contains(txt, "CECommunity") {
		t.Errorf("table cells were glued together: %q", txt)
	}
	if strings.Contains(txt, "onetwo") {
		t.Errorf("list items were glued together: %q", txt)
	}
	if !strings.Contains(txt, "Term") || !strings.Contains(txt, "one\ntwo") {
		t.Errorf("expected separated cells and items, got %q", txt)
	}
}

func TestTextKeepsLineBreaksInCode(t *testing.T) {
	src := `<pre><code class="language-bash">line one` + "\n" + `line two</code></pre>`
	if got := ToText(src); !strings.Contains(got, "line one\nline two") {
		t.Errorf("code block lost its line break: %q", got)
	}
}
