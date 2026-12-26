// Package importer makes chats of the conversations in another app's export.
package importer

import (
	"archive/zip"
	"bufio"
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"time"

	"github.com/countingticks/openvatra/core/internal/datajob"
)

// Chat is one conversation of an export, ready to write.
type Chat struct {
	Source, ID, Title string // Source: "chatgpt" or "claude"
	Created, Updated  int64  // Unix ms
	Archived          bool
	Turns             []Turn // none = nothing of the conversation can be shown
}

// Turn is one user message and its answer; Answer "" = none.
type Turn struct {
	Text, Answer, Model string // Model "" = the export doesn't say
	Asked, Answered     int64  // Unix ms; Answered 0 = no answer
	Files               []File
}

// File is an attached file whose text the export holds. ChatGPT's has none.
type File struct{ Name, Text string }

// ErrDamaged is an export that breaks off: a file cut short, or a zip whose entry isn't what its directory says.
var ErrDamaged = errors.New("the export breaks off")

// maxConversation is the longest JSON of one conversation that is read, in bytes.
const maxConversation = 128 << 20

var conversationsName = regexp.MustCompile(`^conversations(-[0-9]+)?\.json$`)

func notAnExport(cause error) error {
	return &datajob.Error{Code: "not_an_export", Err: cause, Message: "This isn't an export from ChatGPT or Claude."}
}

func unreadableExport(cause error) error {
	return &datajob.Error{Code: "export_unreadable", Err: cause, Message: "The file couldn't be read."}
}

// Read calls each for every conversation of the export at path, a .zip or a .json, in the file's order; bad counts one
// that couldn't be read. It stops at each's error. progress gets the bytes read of the conversations' JSON.
//
// An export that breaks off is ErrDamaged, after each was called for what stands before the break. Any other failure
// the user can be told about is a *datajob.Error.
func Read(ctx context.Context, path string, progress func(done, total int64), each func(Chat) error, bad func()) error {
	file, err := os.Open(path)
	if err != nil {
		return unreadableExport(err)
	}
	defer file.Close()
	info, err := file.Stat()
	if err != nil {
		return unreadableExport(err)
	}
	from := &disk{file: file}
	e := &export{ctx: ctx, progress: progress, each: each, bad: bad, now: time.Now()}
	if strings.EqualFold(filepath.Ext(path), ".zip") {
		err = e.readZip(from, info.Size())
	} else {
		e.total = info.Size()
		err = e.readArray(from)
	}
	if err == nil {
		err = e.finish()
	}
	switch {
	case err == nil:
		return nil
	case ctx.Err() != nil:
		return ctx.Err()
	case from.err != nil: // the file's drive failed, whatever the zip or JSON reader made of it
		return unreadableExport(from.err)
	}
	return err
}

// disk remembers when the file itself can't be read: the zip reader's errors don't tell that from damage.
type disk struct {
	file *os.File
	err  error
}

func (d *disk) note(err error) {
	if err != nil && !errors.Is(err, io.EOF) {
		d.err = err
	}
}

func (d *disk) Read(p []byte) (int, error) {
	n, err := d.file.Read(p)
	d.note(err)
	return n, err
}

func (d *disk) ReadAt(p []byte, off int64) (int, error) {
	n, err := d.file.ReadAt(p, off)
	d.note(err)
	return n, err
}

// export is one Read.
type export struct {
	ctx         context.Context
	progress    func(done, total int64)
	each        func(Chat) error
	bad         func()
	now         time.Time
	done, total int64

	known   bool // a conversation of a format we know was there
	unknown int  // elements before that one that are neither format: bad ones, or this isn't an export at all
}

func (e *export) readZip(from io.ReaderAt, size int64) error {
	z, err := zip.NewReader(from, size)
	if err != nil && !errors.Is(err, zip.ErrInsecurePath) { // nothing is unpacked, so a name can't do harm
		return notAnExport(err)
	}
	var files []*zip.File
	for _, f := range z.File {
		if conversationsName.MatchString(path.Base(strings.ReplaceAll(f.Name, `\`, "/"))) {
			files = append(files, f)
			// Capped, so that sizes that lie can't overflow the sum.
			e.total = min(e.total+int64(min(f.UncompressedSize64, 1<<50)), 1<<60)
		}
	}
	if len(files) == 0 {
		return notAnExport(nil)
	}
	slices.SortStableFunc(files, func(a, b *zip.File) int { return cmp.Compare(a.Name, b.Name) })
	for _, f := range files {
		if err := e.readEntry(f); err != nil {
			return err
		}
	}
	return nil
}

func (e *export) readEntry(f *zip.File) error {
	r, err := f.Open()
	if err != nil {
		return fmt.Errorf("%w: %w", ErrDamaged, err)
	}
	defer r.Close()
	return e.readArray(r)
}

// counted reports the bytes read from r as e's progress and stops at a cancel.
type counted struct {
	r io.Reader
	e *export
}

func (c counted) Read(p []byte) (int, error) {
	if err := c.e.ctx.Err(); err != nil {
		return 0, err
	}
	n, err := c.r.Read(p)
	c.e.done += int64(n)
	c.e.progress(min(c.e.done, c.e.total), c.e.total)
	return n, err
}

// readArray reads one JSON text, an array of conversations.
func (e *export) readArray(r io.Reader) error {
	a := array{r: bufio.NewReaderSize(counted{r, e}, 64<<10)}
	if err := a.open(); err != nil {
		if e.known || !errors.Is(err, errNoArray) {
			return fmt.Errorf("%w: %w", ErrDamaged, err)
		}
		return notAnExport(err)
	}
	for {
		raw, whole, err := a.next(maxConversation)
		if err == io.EOF {
			return nil
		}
		if err != nil {
			return fmt.Errorf("%w: %w", ErrDamaged, err)
		}
		if !whole { // too long to look at, so it counts as one we know
			e.recognized()
			e.bad()
			continue
		}
		if err := e.conversation(raw); err != nil {
			return err
		}
	}
}

// conversation reads one element of the array and passes it on; the error is each's.
func (e *export) conversation(raw []byte) error {
	var format struct {
		Mapping      json.RawMessage `json:"mapping"`
		ChatMessages json.RawMessage `json:"chat_messages"`
	}
	err := json.Unmarshal(raw, &format)
	var read func([]byte, time.Time) (Chat, error)
	switch {
	case err == nil && format.Mapping != nil:
		read = readChatGPT
	case err == nil && format.ChatMessages != nil:
		read = readClaude
	case e.known:
		e.bad()
		return nil
	default:
		e.unknown++
		return nil
	}
	e.recognized()
	chat, err := read(raw, e.now)
	if err != nil {
		e.bad()
		return nil
	}
	return e.each(chat)
}

// recognized says the file is an export, so the elements before that weren't a conversation count as bad ones.
func (e *export) recognized() {
	e.known = true
	for ; e.unknown > 0; e.unknown-- {
		e.bad()
	}
}

func (e *export) finish() error {
	if e.unknown > 0 {
		return notAnExport(nil)
	}
	return nil
}

// errNoArray is a text that doesn't start as a JSON array.
var errNoArray = errors.New("not a JSON array")

// array reads a JSON array element by element. encoding/json's decoder can't do it: it keeps a value of any size in
// memory, and it can't go on after one that isn't valid JSON.
type array struct {
	r       *bufio.Reader
	kept    []byte // the element being read
	between bool   // an element was read, so a comma comes before the next one
	over    bool   // the closing bracket was read
}

// open reads up to the first element.
func (a *array) open() error {
	if mark, _ := a.r.Peek(3); string(mark) == "\uFEFF" {
		_, _ = a.r.Discard(3)
	}
	c, err := a.peek()
	switch {
	case err == io.EOF || err == nil && c != '[':
		return errNoArray
	case err != nil:
		return err
	}
	_, _ = a.r.Discard(1)
	return nil
}

// peek skips white space and returns the byte after it, which stays unread.
func (a *array) peek() (byte, error) {
	for {
		b, err := a.r.Peek(1)
		if err != nil {
			return 0, err
		}
		switch b[0] {
		case ' ', '\t', '\r', '\n':
			_, _ = a.r.Discard(1)
		default:
			return b[0], nil
		}
	}
}

// next is the next element as it stands in the text, valid JSON or not, until the call after it; io.EOF after the
// last. whole is false for one longer than limit, which is skipped.
func (a *array) next(limit int) (raw []byte, whole bool, err error) {
	if !a.over {
		c, err := a.peek()
		if err == nil && c == ',' && a.between {
			_, _ = a.r.Discard(1)
			c, err = a.peek()
		}
		if err != nil {
			return nil, false, brokenOff(err)
		}
		if c == ']' {
			_, _ = a.r.Discard(1)
			a.over = true
		}
	}
	if a.over {
		// Up to the end, since a zip entry's size and checksum are compared there.
		if _, err := a.peek(); err != nil && err != io.EOF {
			return nil, false, err
		}
		return nil, false, io.EOF
	}

	a.kept, whole, a.between = a.kept[:0], true, true
	depth, inString, escaped := 0, false, false
	for {
		if _, err := a.r.Peek(1); err != nil {
			return nil, false, brokenOff(err)
		}
		chunk, _ := a.r.Peek(a.r.Buffered())
		end := -1 // where the element ends in chunk
		for i, c := range chunk {
			if inString {
				switch {
				case escaped:
					escaped = false
				case c == '\\':
					escaped = true
				case c == '"':
					inString = false
				}
				continue
			}
			switch c {
			case '"':
				inString = true
			case '{', '[':
				depth++
			case '}', ']':
				if depth > 0 {
					if depth--; depth == 0 {
						end = i + 1 // whole, also when the text breaks off right after it
					}
				} else if c == ']' {
					end = i
				}
			case ',':
				if depth == 0 {
					end = i
				}
			}
			if end >= 0 {
				break
			}
		}
		part := chunk
		if end >= 0 {
			part = chunk[:end]
		}
		if whole && len(a.kept)+len(part) > limit {
			a.kept, whole = nil, false
		}
		if whole {
			a.kept = append(a.kept, part...)
		}
		if end >= 0 {
			_, _ = a.r.Discard(end)
			return a.kept, whole, nil
		}
		_, _ = a.r.Discard(len(chunk))
	}
}

// brokenOff is err with the end of the text as what it is there: too early.
func brokenOff(err error) error {
	if err == io.EOF {
		return io.ErrUnexpectedEOF
	}
	return err
}
