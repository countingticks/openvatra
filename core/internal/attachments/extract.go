// Package attachments stores the files a user attaches to a message under data/attachments and extracts the text
// the model reads from them.
package attachments

import (
	"archive/zip"
	"bytes"
	"encoding/xml"
	"errors"
	"image"
	_ "image/jpeg" // registers the decoder image.Decode uses
	_ "image/png"  // registers the decoder image.Decode uses
	"io"
	"net/http"
	"strings"
	"unicode/utf8"
)

const (
	// MaxSize is the largest upload accepted, in bytes.
	MaxSize = 20 << 20
	// MaxTextRunes caps the extracted text, in characters.
	MaxTextRunes = 1_000_000
	// maxDocumentXML caps word/document.xml once uncompressed, so a small zip can't expand into gigabytes.
	maxDocumentXML = 50 << 20
	// MaxImageSide is the longest side, in pixels, an image may have.
	MaxImageSide = 4096

	mimePNG  = "image/png"
	mimeJPEG = "image/jpeg"

	mimeText = "text/plain; charset=utf-8"
	mimePDF  = "application/pdf"
	mimeDocx = "application/vnd.openxmlformats-officedocument.wordprocessingml.document"
)

var (
	ErrType        = errors.New("this file type can't be attached")
	ErrEmpty       = errors.New("no text found in this file")
	ErrUnreadable  = errors.New("this file couldn't be read")
	ErrTooMuchText = errors.New("too much text")
	ErrTooLarge    = errors.New("file too large")
	// ErrImageTooLarge is an image with a side over MaxImageSide.
	ErrImageTooLarge = errors.New("image too large")
)

// imageExtensions are the lowercased extensions of image candidates; the content decides the kind.
var imageExtensions = set(`png jpg jpeg webp`)

// Extracted is what an upload holds for the prompt.
type Extracted struct {
	Kind, Mime, Text string
}

// textExtensions are the lowercased extensions accepted as UTF-8 text.
var textExtensions = set(`txt md markdown rst csv tsv json jsonl yaml yml toml ini cfg conf log xml html htm css scss
	less js mjs cjs jsx ts tsx py rb go rs java kt kts scala c h cpp hpp cc cs php sh bash zsh ps1 psm1 bat cmd sql
	r lua swift dart vue svelte tex srt vtt gitignore`)

// textNames are the lowercased names without an extension accepted as UTF-8 text.
var textNames = set(`dockerfile makefile license readme`)

func set(words string) map[string]bool {
	m := map[string]bool{}
	for _, w := range strings.Fields(words) {
		m[w] = true
	}
	return m
}

// Extract checks an upload and returns its text. source "pdf" means data is text the client extracted from the PDF
// called name.
func Extract(name string, data []byte, source string) (Extracted, error) {
	if len(data) > MaxSize {
		return Extracted{}, ErrTooLarge
	}
	lower := strings.ToLower(name)
	var text, mime string
	var err error
	switch {
	case source == "pdf":
		if !strings.HasSuffix(lower, ".pdf") {
			return Extracted{}, ErrType
		}
		text, err = utf8Text(data)
		mime = mimePDF
	case source != "":
		return Extracted{}, ErrType
	case strings.HasSuffix(lower, ".docx"):
		text, err = docxText(data)
		mime = mimeDocx
	case isImageName(lower):
		return extractImage(data)
	case acceptedTextName(lower):
		text, err = utf8Text(data)
		mime = mimeText
	default:
		return Extracted{}, ErrType
	}
	if err != nil {
		return Extracted{}, err
	}
	if utf8.RuneCountInString(text) > MaxTextRunes {
		return Extracted{}, ErrTooMuchText
	}
	if strings.TrimSpace(text) == "" {
		return Extracted{}, ErrEmpty
	}
	return Extracted{Kind: "text", Mime: mime, Text: text}, nil
}

func isImageName(lower string) bool {
	i := strings.LastIndexByte(lower, '.')
	return i >= 0 && imageExtensions[lower[i+1:]]
}

// extractImage takes a PNG or JPEG by its content, whatever the extension says. The size is read from the header
// first so a huge image is refused before it is decoded.
func extractImage(data []byte) (Extracted, error) {
	mime := http.DetectContentType(data)
	if mime != mimePNG && mime != mimeJPEG {
		return Extracted{}, ErrType
	}
	cfg, _, err := image.DecodeConfig(bytes.NewReader(data))
	if err != nil {
		return Extracted{}, ErrUnreadable
	}
	if cfg.Width > MaxImageSide || cfg.Height > MaxImageSide {
		return Extracted{}, ErrImageTooLarge
	}
	if _, _, err := image.Decode(bytes.NewReader(data)); err != nil {
		return Extracted{}, ErrUnreadable
	}
	return Extracted{Kind: "image", Mime: mime}, nil
}

func acceptedTextName(lower string) bool {
	i := strings.LastIndexByte(lower, '.')
	if i < 0 {
		return textNames[lower]
	}
	return textExtensions[lower[i+1:]]
}

// utf8Text drops a leading BOM; anything that isn't valid UTF-8, or holds a NUL, is binary.
func utf8Text(data []byte) (string, error) {
	data = bytes.TrimPrefix(data, []byte("\xef\xbb\xbf"))
	if !utf8.Valid(data) || bytes.IndexByte(data, 0) >= 0 {
		return "", ErrType
	}
	return string(data), nil
}

func docxText(data []byte) (string, error) {
	zr, err := zip.NewReader(bytes.NewReader(data), int64(len(data)))
	if err != nil {
		return "", ErrUnreadable
	}
	var doc *zip.File
	for _, f := range zr.File {
		if f.Name == "word/document.xml" {
			doc = f
			break
		}
	}
	if doc == nil {
		return "", ErrUnreadable
	}
	rc, err := doc.Open()
	if err != nil {
		return "", ErrUnreadable
	}
	defer rc.Close()
	body, err := io.ReadAll(io.LimitReader(rc, maxDocumentXML+1))
	if err != nil {
		return "", ErrUnreadable
	}
	if len(body) > maxDocumentXML {
		return "", ErrTooLarge
	}
	return documentText(body)
}

// documentText walks word/document.xml by local names: paragraphs (headings as #), tables as tab-separated rows.
func documentText(body []byte) (string, error) {
	var w docWriter
	d := xml.NewDecoder(bytes.NewReader(body))
	for {
		tok, err := d.Token()
		if err == io.EOF {
			break
		}
		if err != nil {
			return "", ErrUnreadable
		}
		switch t := tok.(type) {
		case xml.StartElement:
			w.start(t)
		case xml.EndElement:
			w.end(t.Name.Local)
		case xml.CharData:
			if w.inT > 0 && w.para > 0 {
				w.text.Write(t)
			}
		}
	}
	return strings.Join(w.blocks, "\n\n"), nil
}

type docWriter struct {
	blocks []string
	// para counts open p elements (a text box can hold paragraphs inside one); the outermost one is written.
	para  int
	run   int
	inT   int
	level int
	text  strings.Builder
	// tbl counts open tables; only the outermost one makes rows and cells, nested ones are text of their cell.
	tbl   int
	rows  []string
	cells []string
	cell  []string
}

func (w *docWriter) start(t xml.StartElement) {
	switch t.Name.Local {
	case "p":
		if w.para == 0 {
			w.text.Reset()
			w.level = 0
		}
		w.para++
	case "pStyle":
		if w.para > 0 {
			for _, a := range t.Attr {
				if a.Name.Local == "val" {
					w.level = headingLevel(a.Value)
				}
			}
		}
	case "r":
		w.run++
	case "t":
		w.inT++
	case "tab":
		w.runText("\t")
	case "br", "cr":
		w.runText("\n")
	case "tbl":
		w.tbl++
		if w.tbl == 1 {
			w.rows = nil
		}
	case "tr":
		if w.tbl == 1 {
			w.cells = nil
		}
	case "tc":
		if w.tbl == 1 {
			w.cell = nil
		}
	}
}

// runText writes a tab or break; outside a run (tab stops in the paragraph's properties) they aren't text.
func (w *docWriter) runText(s string) {
	if w.run > 0 && w.para > 0 {
		w.text.WriteString(s)
	}
}

func (w *docWriter) end(local string) {
	switch local {
	case "p":
		if w.para == 0 {
			return
		}
		w.para--
		if w.para > 0 {
			return
		}
		text := w.text.String()
		if strings.TrimSpace(text) == "" {
			return
		}
		if w.level > 0 {
			text = strings.Repeat("#", w.level) + " " + text
		}
		if w.tbl > 0 {
			w.cell = append(w.cell, text)
		} else {
			w.blocks = append(w.blocks, text)
		}
	case "r":
		w.run = max(0, w.run-1)
	case "t":
		w.inT = max(0, w.inT-1)
	case "tc":
		if w.tbl == 1 {
			w.cells = append(w.cells, strings.Join(w.cell, " "))
		}
	case "tr":
		if w.tbl == 1 {
			w.rows = append(w.rows, strings.Join(w.cells, "\t"))
		}
	case "tbl":
		if w.tbl == 0 {
			return
		}
		w.tbl--
		if w.tbl == 0 {
			if table := strings.Join(w.rows, "\n"); strings.TrimSpace(table) != "" {
				w.blocks = append(w.blocks, table)
			}
		}
	}
}

// headingLevel is 1 for Title, n for Heading1…Heading6, else 0.
func headingLevel(style string) int {
	s := strings.ToLower(style)
	if s == "title" {
		return 1
	}
	if len(s) == len("heading1") && strings.HasPrefix(s, "heading") && s[7] >= '1' && s[7] <= '6' {
		return int(s[7] - '0')
	}
	return 0
}
