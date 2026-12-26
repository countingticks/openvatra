package backup

import (
	"errors"
	"io/fs"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/countingticks/openvatra/core/internal/event"
	"github.com/countingticks/openvatra/core/internal/store"
)

// swapFixture is a data folder whose files hold the name of the data they belong to.
type swapFixture struct {
	t   *testing.T
	dir string
}

func newSwapFixture(t *testing.T) *swapFixture {
	t.Helper()
	f := &swapFixture{t: t, dir: t.TempDir()}
	f.write("secrets/api.key", "mine")
	f.write("core.lock", "mine")
	return f
}

func (f *swapFixture) write(name, data string) {
	f.t.Helper()
	path := filepath.Join(f.dir, filepath.FromSlash(name))
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		f.t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(data), 0o600); err != nil {
		f.t.Fatal(err)
	}
}

// data puts a set of the user's data into folder, with a write-ahead log or without.
func (f *swapFixture) data(folder, of string, wal bool) {
	f.t.Helper()
	for name := range set(of, wal) {
		f.write(folder+"/"+name, of)
	}
}

func set(of string, wal bool) map[string]string {
	out := map[string]string{"openvatra.db": of, "attachments/" + of + "/file": of, "prompts/" + of + ".md": of}
	if wal {
		out["openvatra.db-wal"], out["openvatra.db-shm"] = of, of
	}
	return out
}

func (f *swapFixture) marked(folder string, r restored) {
	f.t.Helper()
	if err := writeRestored(filepath.Join(f.dir, folder), r); err != nil {
		f.t.Fatal(err)
	}
}

// in is the files of the items in folder ("" = the data folder), by name.
func (f *swapFixture) in(folder string) map[string]string {
	f.t.Helper()
	out := map[string]string{}
	root := filepath.Join(f.dir, folder)
	err := filepath.WalkDir(root, func(path string, d fs.DirEntry, err error) error {
		if errors.Is(err, fs.ErrNotExist) && path == root {
			return fs.SkipAll
		}
		if err != nil || d.IsDir() {
			return err
		}
		rel, _ := filepath.Rel(root, path)
		name := filepath.ToSlash(rel)
		if strings.HasPrefix(name, "openvatra.db") || strings.HasPrefix(name, "attachments/") || strings.HasPrefix(name, "prompts/") {
			data, err := os.ReadFile(path)
			if err != nil {
				return err
			}
			out[name] = string(data)
		}
		return nil
	})
	if err != nil {
		f.t.Fatal(err)
	}
	return out
}

func (f *swapFixture) swap() *swap {
	w := newSwap(f.dir, createdAt, nil)
	w.patience = 100 * time.Millisecond
	return w
}

// where names the set that is whole in folder; "" = none is, or more than one's files are there.
func (f *swapFixture) where(folder string, sets map[string]map[string]string) string {
	got := f.in(folder)
	for name, want := range sets {
		if maps.Equal(got, want) {
			return name
		}
	}
	return ""
}

var errCut = errors.New("the process was killed")

// swapCases are the ways data is exchanged: start puts "in" in place of "out", which are the names of the sets.
var swapCases = map[string]struct {
	prepare func(f *swapFixture)
	start   func(w *swap) error
	in, out string
	sets    map[string]map[string]string
	earlier bool // what an earlier restore replaced is there
	outcome Outcome
}{
	"a restore": {
		prepare: func(f *swapFixture) {
			f.data("", "old", true)
			f.data("restore-ready/new", "new", false)
		},
		start: runOnly, in: "new", out: "old", outcome: Done,
		sets: map[string]map[string]string{"old": set("old", true), "new": set("new", false)},
	},
	"a restore after another": {
		prepare: func(f *swapFixture) {
			f.data("", "old", true)
			f.data("restore-ready/new", "new", false)
			f.data("before-restore", "earlier", true)
			f.marked("before-restore", restored{RestoredAt: 1})
		},
		start: runOnly, in: "new", out: "old", outcome: Done, earlier: true,
		sets: map[string]map[string]string{"old": set("old", true), "new": set("new", false), "earlier": set("earlier", true)},
	},
	"an undo": {
		prepare: func(f *swapFixture) {
			f.data("", "restored", true)
			f.data("before-restore", "first", true)
			f.marked("before-restore", restored{RestoredAt: 1})
		},
		start: func(w *swap) error { return errors.Join(w.putPreviousBack(false), runOnly(w)) },
		in:    "first", out: "restored", outcome: Done,
		sets: map[string]map[string]string{"restored": set("restored", true), "first": set("first", true)},
	},
	"a revert": {
		prepare: func(f *swapFixture) {
			f.data("", "broken", true)
			f.data("before-restore", "old", true)
			f.marked("before-restore", restored{RestoredAt: 1})
		},
		start: (*swap).revert, in: "old", out: "broken", outcome: Failed,
		sets: map[string]map[string]string{"broken": set("broken", true), "old": set("old", true)},
	},
}

func runOnly(w *swap) error { _, err := w.run(); return err }

// count is how many steps a swap that nothing stops makes.
func count(t *testing.T, name string) int {
	t.Helper()
	f := newSwapFixture(t)
	swapCases[name].prepare(f)
	n := 0
	w := f.swap()
	w.step = func(do func() error) error { n++; return do() }
	if err := swapCases[name].start(w); err != nil {
		t.Fatal(err)
	}
	return n
}

// noForeignLog fails when a database stands next to another one's write-ahead log.
func (f *swapFixture) noForeignLog(when any) {
	f.t.Helper()
	db, err := os.ReadFile(filepath.Join(f.dir, "openvatra.db"))
	if err != nil {
		return
	}
	for _, suffix := range []string{"-wal", "-shm"} {
		if log, err := os.ReadFile(filepath.Join(f.dir, "openvatra.db"+suffix)); err == nil && string(log) != string(db) {
			f.t.Errorf("%v: the database %q stands next to %s of %q", when, db, suffix, log)
		}
	}
}

func TestASwapThatIsCutOffAnywhereIsFinishedByTheNextStart(t *testing.T) {
	for name, tc := range swapCases {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			steps := count(t, name)
			if steps < 10 {
				t.Fatalf("only %d steps", steps)
			}
			for cut := range steps + 1 {
				f := newSwapFixture(t)
				tc.prepare(f)
				w := f.swap()
				n := 0
				w.step = func(do func() error) error {
					if n == cut {
						return errCut
					}
					n++
					err := do()
					f.noForeignLog(cut)
					return err
				}
				_ = tc.start(w)
				w.step = nil // the process is gone

				outcome, err := f.swap().run()
				if err != nil {
					t.Fatalf("cut %d: the next start: %v", cut, err)
				}
				live, kept := f.where("", tc.sets), f.where("before-restore", tc.sets)
				unmarked := live == tc.out && kept == tc.in && outcome == None // cut before the swap was marked
				if (live != tc.in || kept != tc.out || (outcome != tc.outcome && outcome != None && outcome != Done)) &&
					!(unmarked && name != "a restore" && name != "a restore after another") {
					t.Errorf("cut %d: %v, live %v, before-restore %v", cut, outcome, f.in(""), f.in("before-restore"))
				}
				if has(filepath.Join(f.dir, readyDir)) {
					t.Errorf("cut %d: restore-ready is still there", cut)
				}
				if r, ok := readRestored(filepath.Join(f.dir, previousDir)); !ok || !unmarked && (r.RestoredAt != createdAt.UnixMilli() ||
					r.Failed != (tc.outcome == Failed)) {
					t.Errorf("cut %d: restored.json = %+v, %v", cut, r, ok)
				}
				if again, err := f.swap().run(); again != None || err != nil || f.where("", tc.sets) != live {
					t.Errorf("cut %d: the start after it = %q, %v", cut, again, err)
				}
				if got := tree(t, filepath.Join(f.dir, "secrets")); got["api.key"] != "mine" {
					t.Errorf("cut %d: another file changed: %v", cut, got)
				}
			}
		})
	}
}

// Every step fails once, and the process is killed at every step of putting the data back.
func TestASwapThatFailsPutsEverythingBack(t *testing.T) {
	for name, tc := range swapCases {
		if name == "a revert" {
			continue // it never goes back to the broken data
		}
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			steps := count(t, name)
			sawFailed := false
			for fail := range steps {
				for cut := fail + 1; ; cut++ {
					f := newSwapFixture(t)
					tc.prepare(f)
					w := f.swap()
					n := 0
					w.step = func(do func() error) error {
						n++
						switch {
						case n-1 == fail:
							return errors.New("held")
						case n-1 >= cut:
							return errCut
						}
						err := do()
						f.noForeignLog([]int{fail, cut})
						return err
					}
					err := tc.start(w)
					wasCut := n > cut
					w.step = nil
					if err == nil && !wasCut {
						live, kept := f.where("", tc.sets), f.where("before-restore", tc.sets)
						back := live == tc.out && (tc.earlier && kept == "earlier" || kept == tc.in || len(f.in("before-restore")) == 0)
						sawFailed = sawFailed || back
						if !back && (live != tc.in || kept != tc.out) {
							t.Errorf("step %d failed: live %v, before-restore %v", fail, f.in(""), f.in("before-restore"))
						}
					}

					if _, err := f.swap().run(); err != nil {
						t.Fatalf("step %d failed, cut %d: the next start: %v", fail, cut, err)
					}
					live, kept := f.where("", tc.sets), f.where("before-restore", tc.sets)
					if !(live == tc.in && kept == tc.out) && live != tc.out {
						t.Errorf("step %d failed, cut %d: live %v, before-restore %v", fail, cut, f.in(""), f.in("before-restore"))
					}
					if live == tc.out && tc.earlier && kept != "earlier" {
						t.Errorf("step %d failed, cut %d: what the earlier restore replaced is lost: %v", fail, cut, f.in("before-restore"))
					}
					if live == tc.out && name == "an undo" && kept != tc.in {
						t.Errorf("step %d failed, cut %d: the undo is lost: %v", fail, cut, f.in("before-restore"))
					}
					if !wasCut {
						break
					}
				}
			}
			if !sawFailed {
				t.Error("no failure put the data back")
			}
		})
	}
}

func TestAHeldFile(t *testing.T) {
	hold := func(f *swapFixture, name string) *os.File {
		t.Helper()
		file, err := os.Open(filepath.Join(f.dir, filepath.FromSlash(name)))
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { file.Close() })
		return file
	}
	restore := swapCases["a restore"]

	t.Run("for a second", func(t *testing.T) {
		f := newSwapFixture(t)
		restore.prepare(f)
		file := hold(f, "attachments/old/file")
		time.AfterFunc(time.Second, func() { file.Close() })
		if outcome, err := Finish(f.dir, createdAt, nil); outcome != Done || err != nil || f.where("", restore.sets) != "new" {
			t.Errorf("Finish = %q, %v, live %v", outcome, err, f.in(""))
		}
	})
	for _, name := range []string{"attachments/old/file", "prompts/old.md", "restore-ready/new/prompts/new.md"} {
		t.Run("for good: "+name, func(t *testing.T) {
			f := newSwapFixture(t)
			restore.prepare(f)
			file := hold(f, name)
			outcome, err := f.swap().run()
			if strings.HasPrefix(name, readyDir) && err != nil {
				// The folder around it can't be put away either. Nothing is mixed, and the next start goes on.
				if f.where("", restore.sets) != "old" {
					t.Errorf("live %v, want the old data", f.in(""))
				}
				file.Close()
				if outcome, err := f.swap().run(); outcome != Done || err != nil || f.where("", restore.sets) != "new" {
					t.Errorf("the next start = %q, %v, live %v", outcome, err, f.in(""))
				}
				return
			}
			if outcome != Failed || err != nil || f.where("", restore.sets) != "old" {
				t.Errorf("run = %q, %v, live %v", outcome, err, f.in(""))
			}
			file.Close()
			if err := RemoveLeftovers(f.dir); err != nil {
				t.Fatal(err)
			}
			if outcome, err := f.swap().run(); outcome != None || err != nil || f.where("", restore.sets) != "old" {
				t.Errorf("the next start = %q, %v, live %v", outcome, err, f.in(""))
			}
		})
	}
}

func TestOddStatesOfTheDataFolder(t *testing.T) {
	restore := swapCases["a restore"]
	sets := restore.sets
	run := func(t *testing.T, f *swapFixture, want Outcome, live string) {
		t.Helper()
		if outcome, err := f.swap().run(); outcome != want || err != nil || f.where("", sets) != live {
			t.Errorf("run = %q, %v, live %v, want %q and the %s data", outcome, err, f.in(""), want, live)
		}
	}
	t.Run("new/ was deleted in the middle", func(t *testing.T) {
		f := newSwapFixture(t)
		f.data("restore-ready/old", "old", true)
		f.write("openvatra.db", "new")
		run(t, f, Failed, "old")
	})
	t.Run("new/ isn't complete", func(t *testing.T) {
		f := newSwapFixture(t)
		f.data("", "old", true)
		f.write("restore-ready/new/openvatra.db", "new")
		run(t, f, Failed, "old")
	})
	t.Run("no attachments and no prompts here", func(t *testing.T) {
		f := newSwapFixture(t)
		f.write("openvatra.db", "old")
		f.data("restore-ready/new", "new", false)
		run(t, f, Done, "new")
		if w := f.swap(); w.replaced() == nil || w.putPreviousBack(false) != nil {
			t.Fatal("no undo")
		}
		run(t, f, Done, "")
		if got := f.in(""); !maps.Equal(got, map[string]string{"openvatra.db": "old"}) {
			t.Errorf("after the undo: %v", got)
		}
	})
	t.Run("a database that something made meanwhile", func(t *testing.T) {
		f := newSwapFixture(t)
		restore.prepare(f)
		w := f.swap()
		n := 0
		w.step = func(do func() error) error { // up to where the old database is out and the new one isn't in
			if n++; n > 4 {
				return errCut
			}
			return do()
		}
		_ = runOnly(w)
		f.write("openvatra.db", "stranger")
		f.write("openvatra.db-wal", "stranger")
		run(t, f, Done, "new")
		if got := f.in("before-restore"); got["openvatra.db"] != "old" || got["openvatra.db.2"] != "stranger" ||
			got["openvatra.db-wal"] != "old" || got["openvatra.db-wal.2"] != "stranger" {
			t.Errorf("before-restore = %v, want both kept", got)
		}
	})
	t.Run("a revert keeps what an earlier restore replaced", func(t *testing.T) {
		f := newSwapFixture(t)
		swapCases["a revert"].prepare(f)
		f.data("before-restore-gone", "earlier", true)
		f.marked("before-restore-gone", restored{RestoredAt: 7})
		if err := f.swap().revert(); err != nil {
			t.Fatal(err)
		}
		run(t, f, None, "old")
		if p := f.swap().replaced(); p == nil || p.RestoredAt != 7 || f.in("before-restore")["openvatra.db"] != "earlier" {
			t.Errorf("before-restore = %+v, %v, want the earlier one", p, f.in("before-restore"))
		}
	})
	t.Run("a revert's broken data is not offered", func(t *testing.T) {
		f := newSwapFixture(t)
		swapCases["a revert"].prepare(f)
		if err := f.swap().revert(); err != nil {
			t.Fatal(err)
		}
		if p := f.swap().replaced(); p != nil {
			t.Errorf("replaced = %+v, want nothing to undo", p)
		}
	})
}

// restart closes the store, runs Finish as main does, and opens everything again.
func (f *fixture) restart(want Outcome) {
	f.t.Helper()
	if err := f.Store.Close(); err != nil {
		f.t.Fatal(err)
	}
	if outcome, err := Finish(f.DataDir, f.Now(), f.Logger); outcome != want || err != nil {
		f.t.Fatalf("Finish = %q, %v, want %q", outcome, err, want)
	}
	if err := RemoveLeftovers(f.DataDir); err != nil {
		f.t.Fatal(err)
	}
	st, err := store.Open(f.DataDir, event.NewBus(4096))
	if err != nil {
		f.t.Fatal(err)
	}
	f.t.Cleanup(func() { st.Close() })
	config := f.Config
	config.Store = st
	f.Service = New(config)
}

func (f *fixture) chats() []string {
	f.t.Helper()
	rows, _, err := f.Store.Chats(f.t.Context())
	if err != nil {
		f.t.Fatal(err)
	}
	ids := []string{}
	for _, row := range rows {
		ids = append(ids, row.ID)
	}
	return ids
}

func TestRestoreUndoAndCleanUp(t *testing.T) {
	from := newFixture(t)
	theirs := from.chat(event.ChatCreated{})
	from.attach("text", store.AttachmentRow{ChatID: theirs}, theirs)
	from.put("prompts/theirs.md", "theirs")
	from.mustWrite()

	f := newFixture(t)
	mine := f.chat(event.ChatCreated{})
	file := f.attach("text", store.AttachmentRow{ChatID: mine}, mine)
	f.put("prompts/mine.md", "mine")
	f.path = from.path
	if err := f.Confirm(); !errors.Is(err, ErrNothingStaged) {
		t.Errorf("Confirm = %v, want ErrNothingStaged", err)
	}
	if err := f.Undo(); !errors.Is(err, ErrNothingToUndo) {
		t.Errorf("Undo = %v, want ErrNothingToUndo", err)
	}
	if _, err := f.stage(); err != nil {
		t.Fatal(err)
	}
	if staged, _ := f.State(); staged == nil || staged.Chats != 1 {
		t.Errorf("staged = %+v", staged)
	}
	// Changed between the check and the confirmation.
	if _, err := f.Store.ConfigPut(t.Context(), "api", 0, []byte(`{"enabled":false,"port":7}`)); err != nil {
		t.Fatal(err)
	}
	if err := f.Confirm(); err != nil {
		t.Fatal(err)
	}
	f.restart(Done)
	if got := f.chats(); !slices.Equal(got, []string{theirs}) {
		t.Errorf("chats = %v, want the backup's", got)
	}
	if _, api, err := f.Store.ConfigGet(t.Context(), "api"); err != nil || !strings.Contains(string(api), `"port":7`) {
		t.Errorf("api = %s, %v, want this PC's newest", api, err)
	}
	if _, err := os.Stat(filepath.Join(f.DataDir, "prompts", "theirs.md")); err != nil {
		t.Error(err)
	}
	staged, previous := f.State()
	if want := (Previous{RestoredAt: createdAt.UnixMilli(), Until: createdAt.Add(7 * 24 * time.Hour).UnixMilli()}); staged != nil ||
		previous == nil || *previous != want {
		t.Errorf("state = %+v, %+v, want %+v", staged, previous, want)
	}

	// Undo, and undo the undo.
	for _, want := range []string{mine, theirs, mine} {
		if err := f.Undo(); err != nil {
			t.Fatal(err)
		}
		if _, previous := f.State(); previous != nil {
			t.Errorf("after Undo there is still %+v", previous)
		}
		f.restart(Done)
		if got := f.chats(); !slices.Equal(got, []string{want}) {
			t.Errorf("chats after an undo = %v, want %s", got, want)
		}
	}
	if data, err := os.ReadFile(filepath.Join(f.DataDir, "attachments", mine, file)); err != nil || string(data) != "data of "+file {
		t.Errorf("my file = %q, %v", data, err)
	}

	// It goes after 7 days, and what an earlier restore replaced at once.
	f.put("before-restore-gone/openvatra.db", "earlier")
	now := createdAt.Add(7*24*time.Hour - time.Millisecond)
	f.Now = func() time.Time { return now }
	if changed, err := f.Clean(t.Context()); changed || err != nil {
		t.Errorf("Clean a moment before = %v, %v", changed, err)
	}
	if _, previous := f.State(); previous == nil || has(filepath.Join(f.DataDir, goneDir)) {
		t.Errorf("a moment before: %+v", previous)
	}
	now = now.Add(time.Millisecond)
	if changed, err := f.Clean(t.Context()); !changed || err != nil {
		t.Errorf("Clean = %v, %v", changed, err)
	}
	if _, previous := f.State(); previous != nil || has(filepath.Join(f.DataDir, previousDir)) || has(filepath.Join(f.DataDir, goneDir)) {
		t.Errorf("after 7 days: %+v", previous)
	}
	if err := f.Undo(); !errors.Is(err, ErrNothingToUndo) {
		t.Errorf("Undo after 7 days = %v", err)
	}
}
