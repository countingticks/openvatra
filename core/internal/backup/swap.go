package backup

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"log/slog"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/countingticks/openvatra/core/internal/datajob"
	"github.com/countingticks/openvatra/core/internal/store"
)

// The folders of a restore, all in the data folder, so that every move is a rename on one drive.
//
//	restore-ready/new/   the data that goes in at the next start; the folder's name is the only marker
//	restore-ready/old/   what was moved out for it so far
//	before-restore/      what the last restore replaced, for keepReplaced
//	before-restore-gone/ an earlier one of those, which is deleted once core runs
const (
	readyDir    = "restore-ready"
	oldDir      = "old"
	previousDir = "before-restore"
	goneDir     = "before-restore-gone"

	// restoredFile, in previousDir, says when. With it in restore-ready/new/, that is an Undo.
	restoredFile = "restored.json"
	// revertFile, in readyDir, says that what goes in is the old data again, because the restored database doesn't open.
	revertFile = "revert"
)

// keepReplaced is how long the data that a restore replaced is kept.
const keepReplaced = 7 * 24 * time.Hour

var (
	ErrNothingStaged = errors.New("there is no checked backup")
	ErrNothingToUndo = errors.New("there is no restore to undo")
)

// items is what a restore replaces, in order, each with the file or folder that stands for it first. A new item goes in
// in this order and an old one goes out in the reverse one, so while new/ has the first file, none of the new item is in,
// and everything that is in the data folder is the old one's. That is how a run knows where the last one stopped.
var items = [][]string{
	{store.FileName, store.FileName + "-wal", store.FileName + "-shm"},
	{attachmentsDir},
	{promptsDir},
}

// Outcome is what a start of core did about a restore.
type Outcome string

const (
	None   Outcome = ""       // nothing was waiting
	Done   Outcome = "done"   // it is in place
	Failed Outcome = "failed" // the data from before is in place
)

// Previous is what the last restore replaced.
type Previous = datajob.Previous

// restored is the content of restoredFile.
type restored struct {
	RestoredAt int64 `json:"restoredAt"`       // Unix ms
	Failed     bool  `json:"failed,omitempty"` // it is a restored database that didn't open: not offered to the user
}

// Confirm marks the staged backup for the next start. Nothing may write to the data folder after it.
func (s *Service) Confirm() error {
	s.stageMu.Lock()
	defer s.stageMu.Unlock()
	s.mu.Lock()
	staged := s.staged
	s.mu.Unlock()
	if staged == nil {
		return ErrNothingStaged
	}
	ctx := context.Background()
	from := filepath.Join(s.DataDir, stagedDir)
	// The settings may have changed since the check.
	if err := s.Store.LendTo(ctx, filepath.Join(from, newDir, store.FileName), s.choose); err != nil {
		return err
	}
	w := s.swap()
	if err := w.clear(); err != nil {
		return err
	}
	if err := w.move(from, w.ready); err != nil {
		return err
	}
	s.mu.Lock()
	s.staged = nil
	s.mu.Unlock()
	return nil
}

// Undo marks what the last restore replaced for the next start. Nothing may write to the data folder after it.
func (s *Service) Undo() error {
	s.previousMu.Lock()
	defer s.previousMu.Unlock()
	w := s.swap()
	if w.replaced() == nil {
		return ErrNothingToUndo
	}
	if err := w.putPreviousBack(false); err != nil {
		return err
	}
	s.mu.Lock()
	s.previous = nil
	s.mu.Unlock()
	return nil
}

// State is what GET /api/data says about restores; nil = none.
func (s *Service) State() (*Staged, *Previous) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.staged, s.previous
}

// Clean deletes what a restore replaced once it is keepReplaced old, and at once what an earlier one did. changed
// reports whether State answers something else now.
func (s *Service) Clean(context.Context) (changed bool, err error) {
	s.previousMu.Lock()
	defer s.previousMu.Unlock()
	w := s.swap()
	if info, err := os.Stat(w.previous); err == nil {
		at := info.ModTime()
		if r, ok := readRestored(w.previous); ok {
			at = time.UnixMilli(r.RestoredAt)
		}
		if s.Now().Sub(at) >= keepReplaced {
			if err := w.move(w.previous, free(w.gone)); err != nil {
				return false, err
			}
			s.mu.Lock()
			changed = s.previous != nil
			s.previous = nil
			s.mu.Unlock()
			s.Logger.Info("deleting the data that a restore replaced")
		}
	}
	return changed, w.removeGone()
}

func (s *Service) swap() *swap {
	w := newSwap(s.DataDir, s.Now(), s.Logger)
	w.patience = s.patience
	return w
}

// Finish puts a confirmed backup in place. main calls it holding data/core.lock and before anything opens a file of the
// data folder. One that was cut off is gone on with. When a file can't be moved, everything goes back and the outcome is
// Failed. With an error the data folder may hold a mixture: core must not start on it, and the next start goes on.
func Finish(dataDir string, now time.Time, log *slog.Logger) (Outcome, error) {
	return newSwap(dataDir, now, log).run()
}

// Revert puts back what Finish replaced, when the restored database doesn't open; the database must be closed. The
// errors are as Finish's, and so is what the next start does.
func Revert(dataDir string, now time.Time, log *slog.Logger) error {
	return newSwap(dataDir, now, log).revert()
}

// swap exchanges the items of the data folder with those of restore-ready/new.
type swap struct {
	dir                         string // the data folder
	ready, next, previous, gone string // next is restore-ready/new
	now                         time.Time
	log                         *slog.Logger
	patience                    time.Duration
	step                        func(do func() error) error // makes every change of the disk; tests cut it off
}

func newSwap(dataDir string, now time.Time, log *slog.Logger) *swap {
	if log == nil {
		log = slog.New(slog.DiscardHandler)
	}
	ready := filepath.Join(dataDir, readyDir)
	return &swap{dir: dataDir, ready: ready, next: filepath.Join(ready, newDir), previous: filepath.Join(dataDir, previousDir),
		gone: filepath.Join(dataDir, goneDir), now: now, log: log, patience: 5 * time.Second,
		step: func(do func() error) error { return do() }}
}

func (w *swap) live(name string) string { return filepath.Join(w.dir, name) }
func (w *swap) new(name string) string  { return filepath.Join(w.next, name) }
func (w *swap) old(name string) string  { return filepath.Join(w.ready, oldDir, name) }

func (w *swap) run() (Outcome, error) {
	if !has(w.ready) {
		return None, nil
	}
	reverting := has(filepath.Join(w.ready, revertFile))
	if !has(w.next) {
		switch {
		case reverting && has(w.previous): // cut off just before it
			if err := w.move(w.previous, w.next); err != nil {
				return None, err
			}
		case slices.ContainsFunc(items, func(item []string) bool { return has(w.old(item[0])) }):
			return w.backWithoutNew()
		default: // cut off before anything was confirmed, or after everything was done
			_ = w.clear() // it logs
			return None, nil
		}
	}
	undoing := reverting || has(w.new(restoredFile))
	outcome := Done
	if reverting {
		outcome = Failed
	}

	if !has(filepath.Join(w.ready, oldDir)) { // nothing was moved out yet, or all is done
		waiting := 0
		for _, item := range items {
			if has(w.new(item[0])) {
				waiting++
			}
		}
		switch {
		case waiting == 0:
			w.finished(reverting)
			return outcome, nil
		case waiting < len(items):
			w.log.Error("a confirmed restore isn't complete; it is given up")
			return w.giveUp(undoing)
		}
		if !reverting { // a revert may need it
			if err := w.removeGone(); err != nil {
				w.log.Warn("could not delete what an earlier restore replaced", "err", err)
			}
		}
		err := w.prepare()
		if err != nil {
			w.log.Error("a restore could not start", "err", err)
			return w.giveUp(undoing)
		}
	}

	err := w.forward(reverting)
	if err == nil {
		w.finished(reverting)
		w.log.Info("put restored data in place", "outcome", outcome, "undo", undoing)
		return outcome, nil
	}
	if reverting {
		return None, fmt.Errorf("put the data from before a restore back: %w", err) // nothing here is worth going back to
	}
	w.log.Error("a restore failed; putting the data back", "err", err)
	for _, item := range slices.Backward(items) {
		if backErr := w.back(item); backErr != nil {
			return None, fmt.Errorf("put the data back after a failed restore: %w", errors.Join(backErr, err))
		}
	}
	return w.giveUp(undoing)
}

// prepare makes old/, after which the swap has begun.
func (w *swap) prepare() error {
	if !has(w.live(store.FileName)) {
		// An old chats.db that never got its new name is the live database.
		if err := w.step(func() error { return store.RenameLegacy(w.dir) }); err != nil {
			return err
		}
	}
	return w.step(func() error { return os.Mkdir(filepath.Join(w.ready, oldDir), 0o700) })
}

// forward moves every item in that isn't yet, and then the old ones to before-restore/.
func (w *swap) forward(reverting bool) error {
	for _, item := range items {
		if err := w.in(item); err != nil {
			return err
		}
	}
	for _, item := range items {
		if !has(w.live(item[0])) {
			return fmt.Errorf("%s isn't there", item[0])
		}
	}
	if err := w.step(func() error {
		return writeRestored(filepath.Join(w.ready, oldDir), restored{RestoredAt: w.now.UnixMilli(), Failed: reverting})
	}); err != nil {
		return err
	}
	if has(w.previous) {
		if err := w.move(w.previous, free(w.gone)); err != nil {
			return err
		}
	}
	return w.move(filepath.Join(w.ready, oldDir), w.previous)
}

// in moves one item out and the new one in.
func (w *swap) in(item []string) error {
	main := item[0]
	if has(w.new(main)) {
		for _, name := range slices.Backward(item) {
			if !has(w.live(name)) {
				continue
			}
			// old/ has it already only when something else made a new one meanwhile. That one is kept too.
			if err := w.move(w.live(name), free(w.old(name))); err != nil {
				return err
			}
		}
		if main != store.FileName && !has(w.old(main)) { // so that an Undo finds every folder
			if err := w.step(func() error { return os.Mkdir(w.old(main), 0o700) }); err != nil {
				return err
			}
		}
	}
	for _, name := range item {
		if !has(w.new(name)) {
			continue
		}
		if err := w.move(w.new(name), w.live(name)); err != nil {
			return err
		}
	}
	return nil
}

// back undoes in. Cut off in between, in goes on from there.
func (w *swap) back(item []string) error {
	if !has(w.new(item[0])) { // the new one is in
		for _, name := range slices.Backward(item) {
			if !has(w.live(name)) {
				continue
			}
			if err := w.move(w.live(name), w.new(name)); err != nil {
				return err
			}
		}
	}
	for _, name := range item {
		if !has(w.old(name)) || has(w.live(name)) {
			continue
		}
		if err := w.move(w.old(name), w.live(name)); err != nil {
			return err
		}
	}
	return nil
}

// backWithoutNew puts the old items back when somebody deleted new/ in the middle of a swap. What was in already goes
// to a folder of another name, so a run after this one still sees that new/ is missing.
func (w *swap) backWithoutNew() (Outcome, error) {
	w.log.Error("the data of a restore is gone; putting the data back")
	w.next = filepath.Join(w.ready, "aside")
	if err := w.step(func() error { return os.MkdirAll(w.next, 0o700) }); err != nil {
		return None, err
	}
	for _, item := range slices.Backward(items) {
		if !has(w.old(item[0])) {
			continue // it was never moved out, or is back
		}
		if err := w.back(item); err != nil {
			return None, fmt.Errorf("put the data back: %w", err)
		}
	}
	_ = w.clear()
	return Failed, nil
}

// giveUp ends a restore whose data is all back: what was to go in is thrown away, or with an Undo kept.
func (w *swap) giveUp(undoing bool) (Outcome, error) {
	if undoing {
		if err := w.move(w.next, w.previous); err != nil {
			return None, err
		}
		_ = w.clear()
		return Failed, nil
	}
	w.promoteGone()
	staged := w.live(stagedDir) // removed at every start
	if err := w.remove(staged); err != nil {
		return None, err
	}
	if err := w.move(w.ready, staged); err != nil {
		return None, err
	}
	return Failed, nil
}

// finished tidies up after a swap.
func (w *swap) finished(reverting bool) {
	if reverting {
		// The restored data that doesn't open makes room for what an earlier restore replaced.
		if r, ok := readRestored(w.previous); ok && r.Failed && complete(w.gone) {
			if err := w.move(w.previous, free(w.gone)); err != nil {
				w.log.Warn("could not put away the data that didn't open", "err", err)
			}
		}
		w.promoteGone()
	}
	_ = w.clear()
}

// promoteGone gives what an earlier restore replaced its place again, when this one leaves it free.
func (w *swap) promoteGone() {
	if has(w.previous) || !complete(w.gone) {
		return
	}
	if err := w.move(w.gone, w.previous); err != nil {
		w.log.Warn("could not keep what an earlier restore replaced", "err", err)
	}
}

func (w *swap) revert() error {
	if !has(filepath.Join(w.previous, store.FileName)) {
		w.log.Error("there is no database from before the restore")
		return nil
	}
	if err := w.putPreviousBack(true); err != nil {
		return fmt.Errorf("put the data from before a restore back: %w", err)
	}
	_, err := w.run()
	return err
}

// putPreviousBack marks before-restore/ as the data that goes in next.
func (w *swap) putPreviousBack(reverting bool) error {
	if err := w.clear(); err != nil {
		return err
	}
	for _, item := range items[1:] { // new/ always has every folder
		if err := w.step(func() error { return os.MkdirAll(filepath.Join(w.previous, item[0]), 0o700) }); err != nil {
			return err
		}
	}
	if err := w.step(func() error { return os.Mkdir(w.ready, 0o700) }); err != nil {
		return err
	}
	if reverting {
		if err := w.step(func() error { return os.WriteFile(filepath.Join(w.ready, revertFile), nil, 0o600) }); err != nil {
			return err
		}
	}
	return w.move(w.previous, w.next)
}

// clear removes restore-ready/, which must hold nothing of value. The mark of a revert goes first: alone with
// before-restore/ it would start one.
func (w *swap) clear() error {
	err := w.remove(filepath.Join(w.ready, revertFile))
	if err == nil {
		err = w.remove(w.ready)
	}
	if err != nil {
		w.log.Warn("could not remove the folder of a restore", "err", err)
	}
	return err
}

// removeGone deletes what earlier restores replaced. Their mark goes first, so half of one is never taken for a whole.
func (w *swap) removeGone() error {
	entries, err := os.ReadDir(w.dir)
	for _, entry := range entries {
		if !strings.HasPrefix(entry.Name(), goneDir) {
			continue
		}
		dir := filepath.Join(w.dir, entry.Name())
		if e := w.remove(filepath.Join(dir, restoredFile)); e != nil {
			err = errors.Join(err, e)
			continue
		}
		err = errors.Join(err, w.remove(dir))
	}
	return err
}

func (w *swap) move(from, to string) error {
	return w.step(func() error {
		return patiently(context.Background(), w.patience, func() error { return os.Rename(from, to) })
	})
}

func (w *swap) remove(path string) error {
	return w.step(func() error {
		return patiently(context.Background(), w.patience, func() error { return removeAll(path) })
	})
}

// replaced is what the last restore replaced, when it can be put back; nil = nothing.
func (w *swap) replaced() *Previous {
	r, ok := readRestored(w.previous)
	if !ok || r.Failed || !complete(w.previous) {
		return nil
	}
	return &Previous{RestoredAt: r.RestoredAt, Until: r.RestoredAt + keepReplaced.Milliseconds()}
}

// complete reports whether dir holds a whole set of replaced data.
func complete(dir string) bool {
	_, ok := readRestored(dir)
	return ok && has(filepath.Join(dir, store.FileName))
}

func readRestored(dir string) (r restored, ok bool) {
	data, err := os.ReadFile(filepath.Join(dir, restoredFile))
	ok = err == nil && json.Unmarshal(data, &r) == nil
	return r, ok
}

func writeRestored(dir string, r restored) error {
	data, err := json.Marshal(r)
	if err != nil {
		return err
	}
	return os.WriteFile(filepath.Join(dir, restoredFile), data, 0o600)
}

// has reports whether something is at path. When that can't be told, it is: no data is taken for missing then.
func has(path string) bool {
	_, err := os.Lstat(path)
	return !errors.Is(err, fs.ErrNotExist)
}

// free is path, or path with a number when that is taken.
func free(path string) string {
	out := path
	for n := 2; has(out); n++ {
		out = path + "." + strconv.Itoa(n)
	}
	return out
}
