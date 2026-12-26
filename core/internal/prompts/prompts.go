// Package prompts keeps the user's saved prompts and personas: one Markdown file each. The files are the truth,
// so an edit made in another program counts from the next read.
package prompts

import (
	"errors"
	"fmt"
	"io"
	"io/fs"
	"log/slog"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"sync"
	"unicode/utf8"

	"github.com/countingticks/openvatra/core/internal/mdfile"
)

// MaxPersonaRunes is the most text a persona has, as other instructions of a chat.
const MaxPersonaRunes = 4000

const (
	maxPromptRunes      = 20000
	maxDescriptionRunes = 120
	maxFileBytes        = 128 << 10
	maxFiles            = 500
	ext                 = ".md"
)

// Prompt is one file.
type Prompt struct {
	Name, Description, Body string
	Persona                 bool     // instructions for a chat, not a text for the message box
	UpdatedAt               int64    // Unix ms, the file's
	Problem                 *Problem // nil = usable
}

// Problem is why a file can't be used; Line 0 = no one line.
type Problem struct {
	Message string
	Line    int
}

// Input is a prompt as the user saves it.
type Input struct {
	Name, Description, Body string
	Persona                 bool
}

var (
	ErrNotFound  = errors.New("no prompt with that name")
	ErrExists    = errors.New("a prompt with that name exists")
	ErrBadPrompt = errors.New("bad prompt") // what a refused save is; its own text is for the user
	ErrTrash     = errors.New("the prompt couldn't be moved to the Recycle Bin")
)

// badPrompt is why a prompt can't be saved, as a sentence for the user.
type badPrompt string

func (e badPrompt) Error() string        { return string(e) }
func (e badPrompt) Is(target error) bool { return target == ErrBadPrompt }

// Config is what a Service needs.
type Config struct {
	Dir    string
	Trash  func(path string) error // trash.Move in production
	Logger *slog.Logger            // nil = discard
	// Renamed is called after a persona got another name; nil = nobody to tell.
	Renamed func(from, to string)
}

// Service lists and changes the files of one folder.
type Service struct {
	dir     string
	trash   func(string) error
	log     *slog.Logger
	renamed func(from, to string)
	mu      sync.Mutex // covers every check and write, and reading: Windows won't replace a file that is open
}

// New is a Service over c.Dir; it is safe for concurrent use.
func New(c Config) *Service {
	log := c.Logger
	if log == nil {
		log = slog.New(slog.DiscardHandler)
	}
	return &Service{dir: c.Dir, trash: c.Trash, log: log, renamed: c.Renamed}
}

var validName = regexp.MustCompile(`^[\p{Ll}\p{Lo}\p{Nd}][\p{Ll}\p{Lo}\p{M}\p{Nd}-]{0,39}$`)

// ValidName reports whether name can be a prompt's.
func ValidName(name string) bool {
	return validName.MatchString(name) && filepath.IsLocal(name+ext)
}

// List is every prompt, by name.
func (s *Service) List() ([]Prompt, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	files, err := s.files()
	if err != nil {
		return nil, err
	}
	if left := len(files) - maxFiles; left > 0 {
		s.log.Warn("too many prompt files", "leftOut", left)
		files = files[:maxFiles]
	}
	out := make([]Prompt, 0, len(files))
	for _, f := range files {
		// One that is gone since the folder was read is left out.
		if info, err := f.entry.Info(); err == nil {
			p, _ := s.load(f, info)
			out = append(out, p)
		}
	}
	return out, nil
}

// PersonaText is the text of the persona called name; ok is false when there is none that can be used.
func (s *Service) PersonaText(name string) (text string, ok bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	p, err := s.read(name)
	if err != nil || !p.Persona || p.Problem != nil {
		return "", false
	}
	return p.Body, true
}

// Create writes a new prompt.
func (s *Service) Create(in Input) (Prompt, error) {
	in, err := check(in)
	if err != nil {
		return Prompt{}, err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	path, err := s.free(in.Name)
	if err != nil {
		return Prompt{}, err
	}
	if err := s.write(path, mdfile.File{}, in); err != nil {
		return Prompt{}, err
	}
	return s.read(in.Name)
}

// Update replaces the prompt called name; another in.Name renames it.
func (s *Service) Update(name string, in Input) (Prompt, error) {
	p, personaNow, err := s.update(name, in)
	// Told outside the mutex: whoever hears it may read the prompts.
	if personaNow != "" && s.renamed != nil {
		s.renamed(name, personaNow)
	}
	return p, err
}

// update is Update under the mutex; personaNow is the new name of a persona that got one, else "".
func (s *Service) update(name string, in Input) (p Prompt, personaNow string, err error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	f, err := s.find(name)
	if err != nil {
		return Prompt{}, "", err
	}
	info, err := f.entry.Info()
	if err != nil {
		return Prompt{}, "", fmt.Errorf("read prompt: %w", err)
	}
	old, md := s.load(f, info)
	if old.Problem != nil {
		// Writing over it would lose what the user wrote there.
		return Prompt{}, "", badPrompt("Fix the file first: " + old.Problem.Message)
	}
	if in, err = check(in); err != nil {
		return Prompt{}, "", err
	}
	oldPath := filepath.Join(s.dir, f.entry.Name())
	if in.Name == name {
		if err := s.write(oldPath, md, in); err != nil {
			return Prompt{}, "", err
		}
		p, err = s.read(name)
		return p, "", err
	}
	newPath, err := s.free(in.Name)
	if err != nil {
		return Prompt{}, "", err
	}
	if err := s.write(newPath, md, in); err != nil {
		return Prompt{}, "", err
	}
	if err := os.Remove(oldPath); err != nil {
		if undo := os.Remove(newPath); undo != nil {
			s.log.Error("remove the renamed prompt's new file", "err", undo)
		}
		return Prompt{}, "", fmt.Errorf("rename prompt: %w", err)
	}
	if old.Persona && in.Persona {
		personaNow = in.Name
	}
	p, err = s.read(in.Name)
	return p, personaNow, err
}

// Delete moves a prompt's file to the Recycle Bin, one with a problem too.
func (s *Service) Delete(name string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	f, err := s.find(name)
	if err != nil {
		return err
	}
	if err := s.trash(filepath.Join(s.dir, f.entry.Name())); err != nil {
		s.log.Error("move prompt to the Recycle Bin", "err", err)
		return ErrTrash
	}
	return nil
}

// file is a prompt's file in the folder.
type file struct {
	name  string // the prompt's: the file's without the extension, in small letters
	entry fs.DirEntry
}

func nameOf(fileName string) (string, bool) {
	e := filepath.Ext(fileName)
	name := strings.ToLower(strings.TrimSuffix(fileName, e))
	return name, name != "" && strings.EqualFold(e, ext)
}

// files are the folder's prompt files, by name; none without a folder.
func (s *Service) files() ([]file, error) {
	entries, err := os.ReadDir(s.dir)
	if errors.Is(err, fs.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, fmt.Errorf("read the prompts folder: %w", err)
	}
	var out []file
	for _, e := range entries {
		if name, ok := nameOf(e.Name()); ok && e.Type().IsRegular() {
			out = append(out, file{name, e})
		}
	}
	slices.SortStableFunc(out, func(a, b file) int { return strings.Compare(a.name, b.name) })
	return out, nil
}

// find looks name up among the folder's files, so a request's text is never made into a path.
func (s *Service) find(name string) (file, error) {
	files, err := s.files()
	if err != nil {
		return file{}, err
	}
	i := slices.IndexFunc(files, func(f file) bool { return f.name == name })
	if i < 0 {
		return file{}, ErrNotFound
	}
	return files[i], nil
}

// free is the path a new file called name takes, or ErrExists. A valid name only.
func (s *Service) free(name string) (string, error) {
	entries, err := os.ReadDir(s.dir)
	if err != nil && !errors.Is(err, fs.ErrNotExist) {
		return "", fmt.Errorf("read the prompts folder: %w", err)
	}
	for _, e := range entries {
		if other, ok := nameOf(e.Name()); ok && other == name {
			return "", ErrExists
		}
	}
	path := filepath.Join(s.dir, name+ext)
	// The disk may fold letters that ToLower keeps apart, and writing replaces what is there.
	if _, err := os.Lstat(path); err == nil {
		return "", ErrExists
	}
	return path, nil
}

// read is the prompt called name as the folder has it now.
func (s *Service) read(name string) (Prompt, error) {
	f, err := s.find(name)
	if err != nil {
		return Prompt{}, err
	}
	info, err := f.entry.Info()
	if err != nil {
		return Prompt{}, fmt.Errorf("read prompt: %w", err)
	}
	p, _ := s.load(f, info)
	return p, nil
}

// load reads one file; what can't be used of it is in the Prompt's Problem.
func (s *Service) load(f file, info fs.FileInfo) (Prompt, mdfile.File) {
	p := Prompt{Name: f.name, UpdatedAt: info.ModTime().UnixMilli()}
	bad := func(message string, line int) (Prompt, mdfile.File) {
		p.Body, p.Problem = "", &Problem{message, line}
		return p, mdfile.File{}
	}
	const tooLarge, unreadable = "The file is too large.", "The file couldn't be read."

	if !ValidName(f.name) {
		return bad("Use only small letters, digits and hyphens in the file's name.", 0)
	}
	if info.Size() > maxFileBytes {
		return bad(tooLarge, 0)
	}
	r, err := os.Open(filepath.Join(s.dir, f.entry.Name()))
	if err != nil {
		return bad(unreadable, 0)
	}
	defer r.Close()
	data, err := io.ReadAll(io.LimitReader(r, maxFileBytes+1))
	if err != nil {
		return bad(unreadable, 0)
	}
	if len(data) > maxFileBytes { // it grew since it was listed
		return bad(tooLarge, 0)
	}

	md, err := mdfile.Parse(data)
	var parse *mdfile.Error
	if errors.As(err, &parse) {
		return bad(parse.Message, parse.Line)
	}
	if err != nil {
		return bad(unreadable, 0)
	}
	p.Description, _ = md.Get("description")
	if r := []rune(p.Description); len(r) > maxDescriptionRunes {
		p.Description = string(r[:maxDescriptionRunes-1]) + "…"
	}
	if v, ok := md.Get("persona"); ok {
		if v != "true" && v != "false" {
			return bad("persona must be true or false.", 0)
		}
		p.Persona = v == "true"
	}
	if md.Body == "" {
		return bad("There is no text under the frontmatter.", 0)
	}
	if message := tooLong(md.Body, p.Persona); message != "" {
		return bad(message, 0)
	}
	p.Body = md.Body
	return p, md
}

func tooLong(body string, persona bool) string {
	n := utf8.RuneCountInString(body)
	switch {
	case persona && n > MaxPersonaRunes:
		return "The text is too long: at most 4,000 characters."
	case n > maxPromptRunes:
		return "The text is too long: at most 20,000 characters."
	}
	return ""
}

// check is in with its texts trimmed, or an error wrapping ErrBadPrompt.
func check(in Input) (Input, error) {
	tidy := func(s string) string { return strings.TrimSpace(strings.ReplaceAll(s, "\r\n", "\n")) }
	in.Name, in.Description, in.Body = tidy(in.Name), tidy(in.Description), tidy(in.Body)
	bad := func(message string) (Input, error) { return Input{}, badPrompt(message) }
	switch {
	case !validName.MatchString(in.Name):
		return bad("Use 1 to 40 small letters, digits and hyphens in the name, starting with a letter or digit.")
	case !ValidName(in.Name):
		return bad("Windows keeps this name for itself.")
	case utf8.RuneCountInString(in.Description) > maxDescriptionRunes || strings.ContainsAny(in.Description, "\r\n"):
		return bad("The description is too long: at most 120 characters on one line.")
	case in.Body == "":
		return bad("The text is empty.")
	case strings.ContainsRune(in.Body, 0): // the file would not be read back as text
		return bad("The text has a character that can't be saved (NUL).")
	}
	if message := tooLong(in.Body, in.Persona); message != "" {
		return bad(message)
	}
	return in, nil
}

// write puts in at path, keeping the fields of md that aren't ours. The file is made beside it and renamed over it,
// so a failed write changes nothing.
func (s *Service) write(path string, md mdfile.File, in Input) error {
	md.Fields = slices.Clone(md.Fields)
	md.Drop("name") // the file's name is the one name
	if in.Description != "" {
		md.Set("description", in.Description)
	} else {
		md.Drop("description")
	}
	if in.Persona {
		md.Set("persona", "true")
	} else {
		md.Drop("persona")
	}
	md.Body = in.Body
	data := md.Format()
	if len(data) > maxFileBytes {
		return badPrompt("With the file's other fields it would be too large.")
	}

	if err := os.MkdirAll(s.dir, 0o700); err != nil {
		return fmt.Errorf("make the prompts folder: %w", err)
	}
	tmp, err := os.CreateTemp(s.dir, ".prompt-*.tmp")
	if err != nil {
		return fmt.Errorf("write prompt: %w", err)
	}
	defer os.Remove(tmp.Name()) // nothing left to remove once renamed
	_, err = tmp.Write(data)
	if err == nil {
		err = tmp.Sync()
	}
	if closed := tmp.Close(); err == nil {
		err = closed
	}
	if err == nil {
		err = os.Rename(tmp.Name(), path)
	}
	if err != nil {
		return fmt.Errorf("write prompt: %w", err)
	}
	return nil
}
