package attachments

import (
	"archive/zip"
	"bytes"
	"errors"
	"strings"
	"testing"
)

// docx builds a minimal Word file whose word/document.xml is the given body inside w:document/w:body.
func docx(t *testing.T, documentXML string) []byte {
	t.Helper()
	return zipWith(t, "word/document.xml", `<?xml version="1.0" encoding="UTF-8" standalone="yes"?>`+
		`<w:document xmlns:w="http://schemas.openxmlformats.org/wordprocessingml/2006/main"><w:body>`+
		documentXML+`</w:body></w:document>`)
}

func zipWith(t *testing.T, name, content string) []byte {
	t.Helper()
	var buf bytes.Buffer
	zw := zip.NewWriter(&buf)
	f, err := zw.Create(name)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := f.Write([]byte(content)); err != nil {
		t.Fatal(err)
	}
	if err := zw.Close(); err != nil {
		t.Fatal(err)
	}
	return buf.Bytes()
}

func para(style, runs string) string {
	if style != "" {
		style = `<w:pPr><w:pStyle w:val="` + style + `"/></w:pPr>`
	}
	return `<w:p>` + style + runs + `</w:p>`
}

func run(text string) string { return `<w:r><w:t xml:space="preserve">` + text + `</w:t></w:r>` }

func cell(text string) string { return `<w:tc>` + para("", run(text)) + `</w:tc>` }

func TestExtractAcceptsText(t *testing.T) {
	for name, tc := range map[string]struct {
		name, source string
		data         []byte
		want         Extracted
	}{
		"markdown as uploaded": {name: "notes.md", data: []byte("# Notes\n\nhello"),
			want: Extracted{Kind: "text", Mime: mimeText, Text: "# Notes\n\nhello"}},
		"a name without extension": {name: "Dockerfile", data: []byte("FROM scratch"),
			want: Extracted{Kind: "text", Mime: mimeText, Text: "FROM scratch"}},
		"a BOM is dropped": {name: "a.txt", data: []byte("\xef\xbb\xbfhi"),
			want: Extracted{Kind: "text", Mime: mimeText, Text: "hi"}},
		"pdf text": {name: "paper.PDF", source: "pdf", data: []byte("page one"),
			want: Extracted{Kind: "text", Mime: mimePDF, Text: "page one"}},
	} {
		t.Run(name, func(t *testing.T) {
			got, err := Extract(tc.name, tc.data, tc.source)
			if err != nil || got != tc.want {
				t.Fatalf("Extract = %+v, %v; want %+v", got, err, tc.want)
			}
		})
	}
}

func TestExtractRefuses(t *testing.T) {
	for name, tc := range map[string]struct {
		name, source string
		data         []byte
		want         error
	}{
		"invalid UTF-8":        {name: "a.txt", data: []byte{'a', 0xff, 'b'}, want: ErrType},
		"a NUL byte":           {name: "a.txt", data: []byte("a\x00b"), want: ErrType},
		"a PNG":                {name: "photo.png", data: []byte("\x89PNG\r\n\x1a\n"), want: ErrType},
		"a pdf without source": {name: "report.pdf", data: []byte("%PDF-1.7"), want: ErrType},
		"an exe":               {name: "a.exe", data: []byte("MZ"), want: ErrType},
		"pdf source on a txt":  {name: "paper.txt", source: "pdf", data: []byte("text"), want: ErrType},
		"another source":       {name: "a.txt", source: "x", data: []byte("text"), want: ErrType},
		"whitespace only":      {name: "a.txt", data: []byte(" \n\t "), want: ErrEmpty},
		"too much text":        {name: "a.txt", data: []byte(strings.Repeat("ă", MaxTextRunes+1)), want: ErrTooMuchText},
		"too large":            {name: "a.txt", data: bytes.Repeat([]byte("a"), MaxSize+1), want: ErrTooLarge},
	} {
		t.Run(name, func(t *testing.T) {
			if _, err := Extract(tc.name, tc.data, tc.source); !errors.Is(err, tc.want) {
				t.Fatalf("err = %v, want %v", err, tc.want)
			}
		})
	}
}

func TestExtractWord(t *testing.T) {
	for name, tc := range map[string]struct{ body, want string }{
		"paragraphs are joined by a blank line": {
			body: para("", run("one")) + para("", "") + para("", run("two")),
			want: "one\n\ntwo"},
		"Heading2 and Title": {
			body: para("Title", run("Report")) + para("heading2", run("Part")) + para("", run("text")),
			want: "# Report\n\n## Part\n\ntext"},
		"a 2x2 table is one block": {
			body: para("", run("before")) +
				`<w:tbl><w:tr>` + cell("a") + cell("b") + `</w:tr><w:tr>` + cell("c") + cell("d") + `</w:tr></w:tbl>` +
				para("", run("after")),
			want: "before\n\na\tb\nc\td\n\nafter"},
		"a tab and a break in a paragraph": {
			body: para("", `<w:pPr><w:tabs><w:tab w:val="left" w:pos="720"/></w:tabs></w:pPr>`+
				`<w:r><w:t>a</w:t><w:tab/><w:t>b</w:t><w:br/><w:t>c</w:t></w:r>`),
			want: "a\tb\nc"},
	} {
		t.Run(name, func(t *testing.T) {
			got, err := Extract("doc.DOCX", docx(t, tc.body), "")
			want := Extracted{Kind: "text", Mime: mimeDocx, Text: tc.want}
			if err != nil || got != want {
				t.Fatalf("Extract = %+v, %v; want %+v", got, err, want)
			}
		})
	}
}

func TestExtractWordRefuses(t *testing.T) {
	for name, tc := range map[string]struct {
		data func(t *testing.T) []byte
		want error
	}{
		"an empty document":    {data: func(t *testing.T) []byte { return docx(t, para("", "")) }, want: ErrEmpty},
		"not a zip":            {data: func(*testing.T) []byte { return []byte("plain text") }, want: ErrUnreadable},
		"no word/document.xml": {data: func(t *testing.T) []byte { return zipWith(t, "other.xml", "<a/>") }, want: ErrUnreadable},
		"broken XML":           {data: func(t *testing.T) []byte { return docx(t, `<w:p><w:r>`) }, want: ErrUnreadable},
	} {
		t.Run(name, func(t *testing.T) {
			if _, err := Extract("doc.docx", tc.data(t), ""); !errors.Is(err, tc.want) {
				t.Fatalf("err = %v, want %v", err, tc.want)
			}
		})
	}
}
