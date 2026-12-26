package prompts

import (
	"bytes"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"sync"
	"testing"
)

type fixture struct {
	t       *testing.T
	s       *Service
	dir     string // not made until something is written
	trashed []string
	trash   error // what Trash answers instead of removing
	log     bytes.Buffer
	renamed [][2]string // the from and to of each call
	heard   func()      // run at each call, after it is recorded
}

func newFixture(t *testing.T) *fixture {
	t.Helper()
	f := &fixture{t: t, dir: filepath.Join(t.TempDir(), "prompts")}
	renamed := func(from, to string) {
		f.renamed = append(f.renamed, [2]string{from, to})
		if f.heard != nil {
			f.heard()
		}
	}
	f.s = New(Config{Dir: f.dir, Logger: slog.New(slog.NewTextHandler(&f.log, nil)), Renamed: renamed, Trash: func(path string) error {
		if f.trash != nil {
			return f.trash
		}
		f.trashed = append(f.trashed, path)
		return os.Remove(path)
	}})
	return f
}

// put writes a file by hand, as another program would.
func (f *fixture) put(name, data string) string {
	f.t.Helper()
	path := filepath.Join(f.dir, name)
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		f.t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(data), 0o600); err != nil {
		f.t.Fatal(err)
	}
	return path
}

func (f *fixture) read(path string) string {
	f.t.Helper()
	data, err := os.ReadFile(path)
	if err != nil {
		f.t.Fatal(err)
	}
	return string(data)
}

func (f *fixture) list() []Prompt {
	f.t.Helper()
	list, err := f.s.List()
	if err != nil {
		f.t.Fatal(err)
	}
	return list
}

// names are the files in the folder, temp files and all.
func (f *fixture) names() []string {
	f.t.Helper()
	entries, err := os.ReadDir(f.dir)
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		f.t.Fatal(err)
	}
	out := []string{}
	for _, e := range entries {
		out = append(out, e.Name())
	}
	return out
}

func TestValidName(t *testing.T) {
	for _, name := range []string{"a", "7", "rezumă", "a-b-2", "日本", strings.Repeat("a", 40), strings.Repeat("ă", 40)} {
		if !ValidName(name) {
			t.Errorf("ValidName(%q) = false", name)
		}
	}
	for _, name := range []string{"", "Foo", "a b", "-a", "../a", "a.b", "a_b", `a\b`, strings.Repeat("a", 41)} {
		if ValidName(name) {
			t.Errorf("ValidName(%q) = true", name)
		}
	}
}

func TestListWithoutAFolderIsEmpty(t *testing.T) {
	f := newFixture(t)
	if list := f.list(); list == nil || len(list) != 0 {
		t.Errorf("List = %#v, want an empty list", list)
	}
}

func TestListReadsTheMarkdownFilesByName(t *testing.T) {
	f := newFixture(t)
	f.put("zeta.md", "Last")
	f.put("Beta.MD", "---\ndescription: Second\npersona: true\nname: other\n---\nYou are terse.\n")
	f.put("alpha.md", "---\npersona: false\n---\n\nFirst\n")
	f.put("notes.txt", "no")
	f.put(".prompt-1.tmp", "no")
	f.put(filepath.Join("sub.md", "inner.md"), "no")

	list := f.list()
	for i := range list {
		if list[i].UpdatedAt == 0 {
			t.Errorf("%s has no time", list[i].Name)
		}
		list[i].UpdatedAt = 0
	}
	want := []Prompt{
		{Name: "alpha", Body: "First"},
		{Name: "beta", Description: "Second", Body: "You are terse.", Persona: true},
		{Name: "zeta", Body: "Last"},
	}
	if !slices.Equal(list, want) {
		t.Errorf("List = %+v, want %+v", list, want)
	}
}

func TestAFileThatCantBeUsedHasAProblem(t *testing.T) {
	long := strings.Repeat("ă", 4001)
	cases := map[string]struct {
		file, data, message string
		line                int
	}{
		"a bad name":            {"My Prompt.md", "x", "Use only small letters, digits and hyphens in the file's name.", 0},
		"too large":             {"a.md", strings.Repeat("x", 128<<10+1), "The file is too large.", 0},
		"a line it can't read":  {"a.md", "---\nb: c\nnope\n---\nx", `This line isn't "key: value".`, 3},
		"not text":              {"a.md", "a\x00", "The file isn't UTF-8 text.", 1},
		"persona neither way":   {"a.md", "---\npersona: yes\n---\nx", "persona must be true or false.", 0},
		"persona empty":         {"a.md", "---\npersona:\n---\nx", "persona must be true or false.", 0},
		"no text":               {"a.md", "---\ndescription: d\n---\n \n", "There is no text under the frontmatter.", 0},
		"an empty file":         {"a.md", "", "There is no text under the frontmatter.", 0},
		"a prompt over 20,000":  {"a.md", strings.Repeat("x", 20001), "The text is too long: at most 20,000 characters.", 0},
		"a persona over 4,000":  {"a.md", "---\npersona: true\n---\n" + long, "The text is too long: at most 4,000 characters.", 0},
		"a persona over 20,000": {"a.md", "---\npersona: true\n---\n" + strings.Repeat("x", 20001), "The text is too long: at most 4,000 characters.", 0},
	}
	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			f := newFixture(t)
			f.put(tc.file, tc.data)
			list := f.list()
			if len(list) != 1 || list[0].Problem == nil || *list[0].Problem != (Problem{tc.message, tc.line}) || list[0].Body != "" {
				t.Fatalf("List = %+v, problem %+v, want %q at line %d and no body", list, list[0].Problem, tc.message, tc.line)
			}
		})
	}
}

func TestTheLimitsThemselvesAreFine(t *testing.T) {
	f := newFixture(t)
	f.put("a.md", strings.Repeat("ă", 20000))
	f.put("b.md", strings.Repeat("ă", 4001))
	f.put("c.md", "---\npersona: true\n---\n"+strings.Repeat("ă", 4000))
	f.put("d.md", "---\ndescription: "+strings.Repeat("ă", 121)+"\n---\nx")
	f.put("e.md", "---\ndescription: "+strings.Repeat("ă", 120)+"\n---\nx")
	list := f.list()
	for _, p := range list {
		if p.Problem != nil {
			t.Errorf("%s: %+v", p.Name, p.Problem)
		}
	}
	if got, want := list[3].Description, strings.Repeat("ă", 119)+"…"; got != want {
		t.Errorf("a long description = %q, want it cut", got)
	}
	if got := list[4].Description; got != strings.Repeat("ă", 120) {
		t.Errorf("a description of 120 = %q", got)
	}
}

func TestAFileThatCantBeReadHasAProblem(t *testing.T) {
	f := newFixture(t)
	f.put("a.md", "x")
	files, err := f.s.files()
	if err != nil {
		t.Fatal(err)
	}
	info, err := files[0].entry.Info()
	if err != nil {
		t.Fatal(err)
	}
	if err := os.Remove(filepath.Join(f.dir, "a.md")); err != nil {
		t.Fatal(err)
	}
	if p, _ := f.s.load(files[0], info); p.Problem == nil || p.Problem.Message != "The file couldn't be read." {
		t.Errorf("load = %+v", p)
	}
}

func TestAChangeOnDiskShowsInTheNextList(t *testing.T) {
	f := newFixture(t)
	f.put("a.md", "one")
	if list := f.list(); list[0].Body != "one" {
		t.Fatalf("List = %+v", list)
	}
	f.put("a.md", "two")
	if list := f.list(); list[0].Body != "two" {
		t.Errorf("List = %+v after the change", list)
	}
}

func TestListStopsAt500Files(t *testing.T) {
	f := newFixture(t)
	for i := range 501 {
		f.put(fmt.Sprintf("p%03d.md", i), "x")
	}
	list := f.list()
	if len(list) != 500 || list[499].Name != "p499" {
		t.Errorf("List has %d, last %q", len(list), list[len(list)-1].Name)
	}
	if got := f.log.String(); strings.Count(got, "\n") != 1 || !strings.Contains(got, "leftOut=1") || strings.Contains(got, "p500") {
		t.Errorf("log = %q, want one line with the count alone", got)
	}
}

func TestCreateWritesTheFile(t *testing.T) {
	f := newFixture(t)
	p, err := f.s.Create(Input{Name: " rezumă ", Description: " Short: and clear ", Body: "\r\n one\r\ntwo \r\n", Persona: true})
	if err != nil {
		t.Fatal(err)
	}
	if p.Name != "rezumă" || p.Description != "Short: and clear" || p.Body != "one\ntwo" || !p.Persona || p.UpdatedAt == 0 || p.Problem != nil {
		t.Errorf("Create = %+v", p)
	}
	want := "---\ndescription: \"Short: and clear\"\npersona: true\n---\none\ntwo\n"
	if got := f.read(filepath.Join(f.dir, "rezumă.md")); got != want {
		t.Errorf("file = %q, want %q", got, want)
	}
	if _, err := f.s.Create(Input{Name: "plain", Body: "---\nnot a frontmatter"}); err != nil {
		t.Fatal(err)
	}
	if list := f.list(); list[0].Body != "---\nnot a frontmatter" || list[0].Persona || list[0].Problem != nil {
		t.Errorf("a body that starts with --- = %+v", list[0])
	}
	if got := f.names(); !slices.Equal(got, []string{"plain.md", "rezumă.md"}) {
		t.Errorf("folder = %q", got)
	}
}

func TestCreateAndUpdateRefuseWhatTheyCantSave(t *testing.T) {
	cases := map[string]struct {
		in    Input
		field string
	}{
		"a bad name":               {Input{Name: "Foo", Body: "x"}, "name"},
		"a path":                   {Input{Name: "../a", Body: "x"}, "name"},
		"no name":                  {Input{Body: "x"}, "name"},
		"a long description":       {Input{Name: "a", Description: strings.Repeat("x", 121), Body: "x"}, "description"},
		"a line break":             {Input{Name: "a", Description: "x\ny", Body: "x"}, "description"},
		"a carriage return":        {Input{Name: "a", Description: "x\ry", Body: "x"}, "description"},
		"no body":                  {Input{Name: "a", Body: " \r\n "}, "text"},
		"a NUL":                    {Input{Name: "a", Body: "x\x00y"}, "text"},
		"a prompt over the limit":  {Input{Name: "a", Body: strings.Repeat("x", 20001)}, "text"},
		"a persona over the limit": {Input{Name: "a", Body: strings.Repeat("x", 4001), Persona: true}, "text"},
	}
	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			f := newFixture(t)
			_, err := f.s.Create(tc.in)
			if !errors.Is(err, ErrBadPrompt) || !strings.Contains(err.Error(), tc.field) {
				t.Errorf("Create = %v, want ErrBadPrompt about the %s", err, tc.field)
			}
			path := f.put("old.md", "kept")
			if _, err := f.s.Update("old", tc.in); !errors.Is(err, ErrBadPrompt) {
				t.Errorf("Update = %v", err)
			}
			if f.read(path) != "kept" || !slices.Equal(f.names(), []string{"old.md"}) {
				t.Errorf("folder = %q", f.names())
			}
		})
	}
}

func TestANameInUseIsRefused(t *testing.T) {
	f := newFixture(t)
	path := f.put("Foo.md", "by hand")
	broken := f.put("bad.md", "---\n")
	if list := f.list(); len(list) != 2 || list[1].Name != "foo" {
		t.Fatalf("List = %+v", list)
	}
	for _, name := range []string{"foo", "bad"} {
		if _, err := f.s.Create(Input{Name: name, Body: "x"}); !errors.Is(err, ErrExists) {
			t.Errorf("Create(%q) = %v, want ErrExists", name, err)
		}
	}
	if f.read(path) != "by hand" || f.read(broken) != "---\n" {
		t.Error("a file changed")
	}
}

func TestTwoCreatesOfOneNameMakeOneFile(t *testing.T) {
	f := newFixture(t)
	errs := make([]error, 2)
	var wg sync.WaitGroup
	for i := range errs {
		wg.Go(func() { _, errs[i] = f.s.Create(Input{Name: "a", Body: "x"}) })
	}
	wg.Wait()
	if errs[0] == nil {
		errs[0], errs[1] = errs[1], errs[0]
	}
	if !errors.Is(errs[0], ErrExists) || errs[1] != nil || !slices.Equal(f.names(), []string{"a.md"}) {
		t.Errorf("errors = %v, folder = %q", errs, f.names())
	}
}

func TestUpdateKeepsUnknownFieldsAndDropsName(t *testing.T) {
	f := newFixture(t)
	path := f.put("Foo.md", "---\nname: else\nallowed-tools: Bash(git add:*)\ndescription: old\npersona: true\n---\nold\n")
	p, err := f.s.Update("foo", Input{Name: "foo", Body: "new"})
	if err != nil {
		t.Fatal(err)
	}
	if p.Name != "foo" || p.Body != "new" || p.Description != "" || p.Persona {
		t.Errorf("Update = %+v", p)
	}
	if got, want := f.read(path), "---\nallowed-tools: Bash(git add:*)\n---\nnew\n"; got != want {
		t.Errorf("file = %q, want %q", got, want)
	}
	if got := f.names(); len(got) != 1 {
		t.Errorf("folder = %q", got)
	}
}

func TestUpdateRenames(t *testing.T) {
	f := newFixture(t)
	f.put("a.md", "---\nmodel: m\n---\nold\n")
	p, err := f.s.Update("a", Input{Name: "b", Description: "d", Body: "new"})
	if err != nil {
		t.Fatal(err)
	}
	if p.Name != "b" || p.Body != "new" || !slices.Equal(f.names(), []string{"b.md"}) {
		t.Errorf("Update = %+v, folder = %q", p, f.names())
	}
	if got, want := f.read(filepath.Join(f.dir, "b.md")), "---\nmodel: m\ndescription: d\n---\nnew\n"; got != want {
		t.Errorf("file = %q, want %q", got, want)
	}
}

func TestARenameOntoANameInUseChangesNothing(t *testing.T) {
	f := newFixture(t)
	a, b := f.put("a.md", "one"), f.put("B.md", "two")
	if _, err := f.s.Update("a", Input{Name: "b", Body: "new"}); !errors.Is(err, ErrExists) {
		t.Errorf("Update = %v, want ErrExists", err)
	}
	if f.read(a) != "one" || f.read(b) != "two" || len(f.names()) != 2 {
		t.Errorf("folder = %q", f.names())
	}
}

func TestAFileWithAProblemIsntWrittenOver(t *testing.T) {
	f := newFixture(t)
	path := f.put("a.md", "---\npersona: maybe\n---\nx")
	_, err := f.s.Update("a", Input{Name: "a", Body: "new"})
	if !errors.Is(err, ErrBadPrompt) || !strings.Contains(err.Error(), "Fix the file first: persona must be true or false.") {
		t.Errorf("Update = %v", err)
	}
	if got := f.read(path); got != "---\npersona: maybe\n---\nx" {
		t.Errorf("file = %q", got)
	}
}

func TestOnlyAFileOfTheFolderIsChanged(t *testing.T) {
	f := newFixture(t)
	f.put("a.md", "x")
	outside := filepath.Join(filepath.Dir(f.dir), "x.md")
	if err := os.WriteFile(outside, []byte("mine"), 0o600); err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{`..\x`, "../x", "x", "A"} {
		if _, err := f.s.Update(name, Input{Name: "b", Body: "new"}); !errors.Is(err, ErrNotFound) {
			t.Errorf("Update(%q) = %v, want ErrNotFound", name, err)
		}
		if err := f.s.Delete(name); !errors.Is(err, ErrNotFound) {
			t.Errorf("Delete(%q) = %v, want ErrNotFound", name, err)
		}
	}
	if f.read(outside) != "mine" || len(f.trashed) != 0 {
		t.Errorf("outside changed, trashed %q", f.trashed)
	}
}

// Windows alone refuses to replace or remove a file another handle has open.
func TestAFailedWriteLeavesTheFolderAsItWas(t *testing.T) {
	if runtime.GOOS != "windows" {
		t.Skip("needs Windows' sharing rules")
	}
	for name, newName := range map[string]string{"the write": "a", "removing the old name": "b"} {
		t.Run(name, func(t *testing.T) {
			f := newFixture(t)
			path := f.put("a.md", "old")
			held, err := os.Open(path)
			if err != nil {
				t.Fatal(err)
			}
			defer held.Close()
			if _, err := f.s.Update("a", Input{Name: newName, Body: "new"}); err == nil {
				t.Fatal("Update worked")
			}
			if f.read(path) != "old" || !slices.Equal(f.names(), []string{"a.md"}) {
				t.Errorf("folder = %q", f.names())
			}
		})
	}
}

func TestPersonaTextIsAUsablePersonasText(t *testing.T) {
	f := newFixture(t)
	f.put("guide.md", "---\npersona: true\n---\nYou are a guide.")
	f.put("tidy.md", "Tidy this up.")
	f.put("broken.md", "---\npersona: true\n---\n")
	for name, tc := range map[string]struct {
		want string
		ok   bool
	}{
		"guide":    {"You are a guide.", true},
		"nobody":   {},
		"tidy":     {}, // a prompt, not a persona
		"broken":   {}, // no text under the frontmatter
		`..\guide`: {},
	} {
		if got, ok := f.s.PersonaText(name); got != tc.want || ok != tc.ok {
			t.Errorf("PersonaText(%q) = %q, %v; want %q, %v", name, got, ok, tc.want, tc.ok)
		}
	}
}

func TestARenamedPersonaIsToldOnce(t *testing.T) {
	f := newFixture(t)
	f.put("guide.md", "---\npersona: true\n---\nYou are a guide.")
	var listed []Prompt
	f.heard = func() { listed = f.list() } // would deadlock under the mutex
	if _, err := f.s.Update("guide", Input{Name: "host", Body: "You are a host.", Persona: true}); err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(f.renamed, [][2]string{{"guide", "host"}}) {
		t.Errorf("renamed = %q", f.renamed)
	}
	if len(listed) != 1 || listed[0].Name != "host" {
		t.Errorf("List inside it = %+v", listed)
	}
}

func TestOnlyARenamedPersonaIsTold(t *testing.T) {
	const persona, prompt = "---\npersona: true\n---\nold", "old"
	for name, tc := range map[string]struct {
		file string
		in   Input
	}{
		"a changed text":                 {persona, Input{Name: "a", Body: "new", Persona: true}},
		"a prompt":                       {prompt, Input{Name: "b", Body: "new"}},
		"a persona turned into a prompt": {persona, Input{Name: "b", Body: "new"}},
		"a prompt turned into a persona": {prompt, Input{Name: "b", Body: "new", Persona: true}},
	} {
		t.Run(name, func(t *testing.T) {
			f := newFixture(t)
			f.put("a.md", tc.file)
			if _, err := f.s.Update("a", tc.in); err != nil {
				t.Fatal(err)
			}
			if len(f.renamed) != 0 {
				t.Errorf("renamed = %q", f.renamed)
			}
		})
	}

	// Windows alone refuses to remove a file another handle has open.
	t.Run("the old file can't be removed", func(t *testing.T) {
		if runtime.GOOS != "windows" {
			t.Skip("needs Windows' sharing rules")
		}
		f := newFixture(t)
		held, err := os.Open(f.put("a.md", persona))
		if err != nil {
			t.Fatal(err)
		}
		defer held.Close()
		if _, err := f.s.Update("a", Input{Name: "b", Body: "new", Persona: true}); err == nil {
			t.Fatal("Update worked")
		}
		if len(f.renamed) != 0 {
			t.Errorf("renamed = %q", f.renamed)
		}
	})
}

func TestDeleteTrashesTheFile(t *testing.T) {
	f := newFixture(t)
	f.put("a.md", "x")
	f.put("My Prompt.md", "x")
	for _, name := range []string{"a", "my prompt"} {
		if err := f.s.Delete(name); err != nil {
			t.Fatalf("Delete(%q) = %v", name, err)
		}
	}
	want := []string{filepath.Join(f.dir, "a.md"), filepath.Join(f.dir, "My Prompt.md")}
	if !slices.Equal(f.trashed, want) || len(f.names()) != 0 {
		t.Errorf("trashed %q, folder %q", f.trashed, f.names())
	}
}

func TestAFailedTrashIsLoggedWithItsCause(t *testing.T) {
	f := newFixture(t)
	f.put("a.md", "---\ndescription: hidden words\n---\nsecret text")
	f.trash = errors.New("no bin here")
	if err := f.s.Delete("a"); !errors.Is(err, ErrTrash) {
		t.Errorf("Delete = %v, want ErrTrash", err)
	}
	f.list()
	if got := f.log.String(); !strings.Contains(got, "no bin here") || strings.Contains(got, "secret") || strings.Contains(got, "hidden") {
		t.Errorf("log = %q", got)
	}
}

func TestASaveNeverMakesAFileTooLargeToRead(t *testing.T) {
	f := newFixture(t)
	data := "---\nkeep: " + strings.Repeat("k", 100<<10) + "\n---\nold\n"
	path := f.put("a.md", data)
	if _, err := f.s.Update("a", Input{Name: "a", Body: strings.Repeat("日", 20000)}); !errors.Is(err, ErrBadPrompt) {
		t.Errorf("Update = %v, want ErrBadPrompt", err)
	}
	if f.read(path) != data {
		t.Error("the file changed")
	}
}
