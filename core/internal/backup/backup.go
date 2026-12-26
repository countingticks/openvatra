// Package backup writes the user's chats, projects, files, prompts and settings to one zip file, and puts such a file in
// their place again.
package backup

import (
	"archive/zip"
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"log/slog"
	"os"
	"path"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"syscall"
	"time"

	"github.com/countingticks/openvatra/core/internal/datajob"
	"github.com/countingticks/openvatra/core/internal/store"
)

const (
	attachmentsDir = "attachments" // in the data folder and in the zip
	promptsDir     = "prompts"     // the same
	pendingDir     = "pending"     // of attachments: files whose move into their chat's folder isn't done
	tmpDir         = "backup-tmp"  // in the data folder: the database's copy while a backup is written
)

// Config is what a Service needs.
type Config struct {
	DataDir, Version string
	Store            *store.Store
	DiskFree         func(dir string) (uint64, error) // hw.DiskFree in production
	// Check is what a change of a config section through the API passes: the value as it is stored, or why it is refused.
	// nil = every section stays this PC's.
	Check  func(section string, value json.RawMessage) (json.RawMessage, error)
	Now    func() time.Time // nil = time.Now
	Logger *slog.Logger     // nil = discard
}

// Service writes backups and restores them. One Write or Stage at a time, and no Confirm or Undo meanwhile: datajob
// sees to that.
type Service struct {
	Config
	create   func(path string) (output, error) // the file at the target; tests give one that fails
	patience time.Duration                     // how long a file that another program holds is waited for

	stageMu    sync.Mutex // held while restore-new/ changes
	previousMu sync.Mutex // held while before-restore/ changes
	mu         sync.Mutex // guards what follows
	staged     *Staged    // the checked backup in restore-new/; nil = none
	previous   *Previous  // what the last restore replaced; nil = nothing that can be put back
}

// output is what Write needs of the file it makes.
type output interface {
	io.WriteCloser
	Sync() error
}

// New is a Service over c.
func New(c Config) *Service {
	if c.Now == nil {
		c.Now = time.Now
	}
	if c.Logger == nil {
		c.Logger = slog.New(slog.DiscardHandler)
	}
	return &Service{Config: c, patience: 5 * time.Second, previous: newSwap(c.DataDir, c.Now(), c.Logger).replaced(),
		create: func(path string) (output, error) {
			return os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_TRUNC, 0o600)
		}}
}

// RemoveLeftovers deletes what a backup or a restore that core didn't survive left in the data folder. Only at start,
// after Finish.
func RemoveLeftovers(dataDir string) error {
	return errors.Join(removeAll(filepath.Join(dataDir, tmpDir)), removeAll(filepath.Join(dataDir, stagedDir)))
}

// removeAll is os.RemoveAll whose error doesn't name the file: a prompt's name is the user's own text.
func removeAll(path string) error {
	err := os.RemoveAll(path)
	if file, ok := errors.AsType[*fs.PathError](err); ok {
		return file.Err
	}
	return err
}

// Manifest is the zip's first entry. The counts are for the user to read: a chat deleted while the zip is written can
// still take a file away.
type Manifest struct {
	App       string `json:"app"`
	Format    int    `json:"format"`
	Schema    int    `json:"schema"` // the database's
	Version   string `json:"version"`
	CreatedAt int64  `json:"createdAt"` // Unix ms
	Chats     int    `json:"chats"`
	Projects  int    `json:"projects"`
	Files     int    `json:"files"`
	Prompts   int    `json:"prompts"`
}

const (
	appName       = "OpenVatra"
	formatVersion = 1
)

// source is a file that goes into the zip.
type source struct {
	name   string                                      // the entry's
	stored bool                                        // not deflated: it is compressed already
	limit  int64                                       // the most bytes it may have; 0 = any
	open   func(ctx context.Context) (*os.File, error) // fs.ErrNotExist = it is gone, and is left out
}

// Write makes the backup at path. The file is there complete or not at all; an older one stays until then.
func (s *Service) Write(ctx context.Context, path string, report func(done, total int64)) (err error) {
	size, err := s.Store.Size(ctx)
	if err != nil {
		return err
	}
	if s.full(s.DataDir, size) {
		return noRoomForCopy(size, nil)
	}
	tmp := filepath.Join(s.DataDir, tmpDir)
	if err := os.RemoveAll(tmp); err != nil {
		return fmt.Errorf("remove an earlier copy: %w", err)
	}
	if err := os.Mkdir(tmp, 0o700); err != nil {
		return fmt.Errorf("make the folder of the copy: %w", err)
	}
	defer func() {
		if err := s.patiently(context.WithoutCancel(ctx), func() error { return os.RemoveAll(tmp) }); err != nil {
			s.Logger.Warn("a backup's copy of the database stays until core starts again")
		}
	}()
	db := filepath.Join(tmp, store.FileName)
	if err := s.Store.CopyTo(ctx, db); err != nil {
		if errors.Is(err, store.ErrFull) {
			return noRoomForCopy(size, err)
		}
		return err
	}
	return s.writeCopy(ctx, db, path, report)
}

// writeCopy makes the zip of the database's copy at db and of the files its rows name.
func (s *Service) writeCopy(ctx context.Context, db, path string, report func(done, total int64)) error {
	files, closeFiles, err := openRoot(filepath.Join(s.DataDir, attachmentsDir))
	if err != nil {
		return fmt.Errorf("open the attachments folder: %w", err)
	}
	defer closeFiles()
	prompts, closePrompts, err := openRoot(filepath.Join(s.DataDir, promptsDir))
	if err != nil {
		return fmt.Errorf("open the prompts folder: %w", err)
	}
	defer closePrompts()

	m := Manifest{App: appName, Format: formatVersion, Version: s.Version, CreatedAt: s.Now().UnixMilli()}
	if m.Schema, err = s.Store.Version(); err != nil {
		return err
	}
	if m.Chats, m.Projects, err = store.CopiedCounts(ctx, db); err != nil {
		return err
	}
	sources := []source{{name: store.FileName, open: func(context.Context) (*os.File, error) { return os.Open(db) }}}
	total, err := sizeOf(ctx, sources[0])
	if err != nil {
		return err
	}
	attached, err := store.CopiedAttachments(ctx, db)
	if err != nil {
		return err
	}
	names := entryNames{}
	missing := 0
	add := func(src source) (bool, error) {
		if !names.free(src.name) {
			return false, nil
		}
		n, err := sizeOf(ctx, src)
		if errors.Is(err, fs.ErrNotExist) {
			return false, nil
		}
		if err != nil || (src.limit > 0 && n > src.limit) {
			return false, err
		}
		names.take(src.name)
		total += n
		sources = append(sources, src)
		return true, nil
	}
	for _, f := range attached {
		for _, src := range s.sourcesOf(files, f) {
			added, err := add(src)
			switch {
			case err != nil:
				return s.unreadable(ctx, src, err)
			case !added:
				missing++
			case !strings.HasSuffix(src.name, textExt):
				m.Files++
			}
		}
	}
	saved, err := promptNames(prompts)
	if err != nil {
		return fmt.Errorf("read the prompts folder: %w", err)
	}
	for _, name := range saved {
		if m.Prompts == maxPrompts {
			break
		}
		added, err := add(source{name: promptsDir + "/" + name, limit: maxPromptBytes,
			open: func(context.Context) (*os.File, error) { return prompts.Open(name) }})
		if err != nil {
			return s.unreadable(ctx, source{name: promptsDir + "/" + name}, err)
		}
		if added {
			m.Prompts++
		}
	}
	promptsLeftOut := len(saved) - m.Prompts

	if s.full(filepath.Dir(path), total) {
		return noRoomThere(total, nil)
	}
	report(0, total)
	gone, err := s.writeZip(ctx, path, m, sources, total, report)
	if err != nil {
		return err
	}
	report(total, total)
	s.Logger.Info("wrote a backup", "bytes", total, "chats", m.Chats, "files", m.Files, "prompts", m.Prompts,
		"missingFiles", missing+gone, "promptsLeftOut", promptsLeftOut)
	return nil
}

// sourcesOf is an attachment's file and its text.
func (s *Service) sourcesOf(root *os.Root, f store.CopiedFile) []source {
	out := []source{{name: path.Join(attachmentsDir, f.Folder, f.ID), stored: f.Kind == "image",
		open: func(ctx context.Context) (*os.File, error) { return s.openAttached(ctx, root, f, f.ID) }}}
	if f.TextPath != "" {
		out = append(out, source{name: path.Join(attachmentsDir, f.TextPath),
			open: func(ctx context.Context) (*os.File, error) { return s.openAttached(ctx, root, f, f.ID+textExt) }})
	}
	return out
}

// openAttached opens an attachment's file in its folder, or in pending/ while its move isn't done. One that moves
// between the two looks is found by asking the live store where it is now.
func (s *Service) openAttached(ctx context.Context, root *os.Root, f store.CopiedFile, name string) (*os.File, error) {
	var file *os.File
	open := func(folder string) error {
		return s.patiently(ctx, func() (err error) {
			file, err = root.Open(folder + "/" + name)
			return err
		})
	}
	err := open(f.Folder)
	if errors.Is(err, fs.ErrNotExist) {
		err = open(pendingDir)
	}
	if errors.Is(err, fs.ErrNotExist) {
		row, rowErr := s.Store.Attachment(ctx, f.ID)
		switch {
		case errors.Is(rowErr, store.ErrNotFound):
			return nil, err // deleted meanwhile
		case rowErr != nil:
			return nil, rowErr
		}
		folder := row.ProjectID
		if folder == "" {
			folder = row.ChatID
		}
		if folder == f.Folder {
			err = open(folder)
		}
	}
	return file, err
}

// promptNames is the .md files of the prompts folder in the order the app lists them, whether or not it can use them.
func promptNames(root *os.Root) ([]string, error) {
	entries, err := fs.ReadDir(root.FS(), ".")
	if err != nil {
		return nil, err
	}
	var names []string
	for _, e := range entries {
		if e.Type().IsRegular() && isPrompt(e.Name()) {
			names = append(names, e.Name())
		}
	}
	slices.SortStableFunc(names, func(a, b string) int { return strings.Compare(strings.ToLower(a), strings.ToLower(b)) })
	return names, nil
}

// openRoot opens a folder of the data folder, or an empty one in its place when it isn't there. Files opened through
// it can still be deleted and moved, so a backup never stops the user from deleting a chat.
func openRoot(dir string) (*os.Root, func(), error) {
	root, err := os.OpenRoot(dir)
	if errors.Is(err, fs.ErrNotExist) {
		if err = os.MkdirAll(dir, 0o700); err == nil {
			root, err = os.OpenRoot(dir)
		}
	}
	if err != nil {
		return nil, nil, err
	}
	return root, func() { _ = root.Close() }, nil
}

func sizeOf(ctx context.Context, src source) (int64, error) {
	if err := ctx.Err(); err != nil {
		return 0, err
	}
	f, err := src.open(ctx)
	if err != nil {
		return 0, err
	}
	defer f.Close()
	info, err := f.Stat()
	if err != nil {
		return 0, err
	}
	return info.Size(), nil
}

// writeZip writes the entries to path.part and renames it over path at the end. gone is how many sources had
// disappeared since they were counted.
func (s *Service) writeZip(ctx context.Context, path string, m Manifest, sources []source, total int64,
	report func(done, total int64)) (gone int, err error) {
	part := path + ".part"
	file, err := s.create(part)
	if err != nil {
		return 0, notWritten(err, total)
	}
	open := true
	defer func() {
		if open {
			_ = file.Close()
		}
		if err != nil {
			if rmErr := s.patiently(context.WithoutCancel(ctx), func() error { return os.Remove(part) }); rmErr != nil &&
				!errors.Is(rmErr, fs.ErrNotExist) {
				s.Logger.Warn("an unfinished backup could not be removed")
			}
		}
	}()

	// The zip writer's errors mix those of the files it reads with the target's; only the target knows its own.
	out := &target{w: file}
	fail := func(err error) (int, error) {
		if out.err != nil {
			return 0, notWritten(out.err, total)
		}
		return 0, err
	}
	buf := bufio.NewWriterSize(out, 1<<20) // the zip writer's own is 4 KB, too little for a network drive
	z := zip.NewWriter(buf)
	if err := writeManifest(z, m); err != nil {
		return fail(err)
	}
	var done int64
	for _, src := range sources {
		found, err := s.copySource(ctx, z, src, func(n int) {
			done += int64(n)
			report(min(done, total), total)
		})
		if err != nil {
			return fail(err)
		}
		if !found {
			gone++
		}
	}
	if err := z.Close(); err != nil {
		return fail(err)
	}
	if err := buf.Flush(); err != nil {
		return fail(err)
	}
	if err := file.Sync(); err != nil {
		return 0, notWritten(err, total)
	}
	open = false
	if err := file.Close(); err != nil {
		return 0, notWritten(err, total)
	}
	if err := ctx.Err(); err != nil {
		return 0, err
	}
	// A virus scanner may still hold the new file.
	if err := s.patiently(ctx, func() error { return os.Rename(part, path) }); err != nil {
		if ctx.Err() != nil {
			return 0, ctx.Err()
		}
		return 0, notWritten(err, total)
	}
	return gone, nil
}

func writeManifest(z *zip.Writer, m Manifest) error {
	w, err := z.CreateHeader(&zip.FileHeader{Name: manifestName, Method: zip.Deflate, Modified: time.UnixMilli(m.CreatedAt)})
	if err != nil {
		return err
	}
	return json.NewEncoder(w).Encode(m)
}

// copySource adds one entry; found is false when its file is gone, or has grown over its limit. The sizes are the zip
// writer's to fill in: with them it switches to zip64 by itself.
func (s *Service) copySource(ctx context.Context, z *zip.Writer, src source, read func(n int)) (found bool, err error) {
	f, err := src.open(ctx)
	if errors.Is(err, fs.ErrNotExist) {
		return false, nil
	}
	if err != nil {
		return false, s.unreadable(ctx, src, err)
	}
	defer f.Close()
	info, err := f.Stat()
	if err != nil {
		return false, s.unreadable(ctx, src, err)
	}
	from := io.Reader(f)
	if src.limit > 0 {
		if info.Size() > src.limit {
			return false, nil
		}
		from = io.LimitReader(f, src.limit)
	}
	h := &zip.FileHeader{Name: src.name, Method: zip.Deflate, Modified: info.ModTime()}
	if src.stored {
		h.Method = zip.Store
	}
	w, err := z.CreateHeader(h)
	if err != nil {
		return false, err
	}
	in := &counted{ctx: ctx, r: from, read: read}
	if _, err := io.Copy(w, in); err != nil {
		if in.err != nil {
			return false, s.unreadable(ctx, src, err)
		}
		return false, err // the target's
	}
	return true, nil
}

// counted says how much was read, ends when ctx does and remembers a failure to read.
type counted struct {
	ctx  context.Context
	r    io.Reader
	read func(n int)
	err  error
}

func (c *counted) Read(p []byte) (int, error) {
	if err := c.ctx.Err(); err != nil {
		return 0, err
	}
	n, err := c.r.Read(p)
	c.read(n)
	if err != nil && !errors.Is(err, io.EOF) {
		c.err = err
	}
	return n, err
}

// target remembers the first error of the file it writes to.
type target struct {
	w   io.Writer
	err error
}

func (t *target) Write(p []byte) (int, error) {
	n, err := t.w.Write(p)
	if err != nil && t.err == nil {
		t.err = err
	}
	return n, err
}

// patiently tries again for a while when another program, mostly a virus scanner, holds the file: Windows then says
// that access is denied or that the file is in use.
func (s *Service) patiently(ctx context.Context, try func() error) error {
	return patiently(ctx, s.patience, try)
}

func patiently(ctx context.Context, patience time.Duration, try func() error) error {
	const inUse = syscall.Errno(32) // ERROR_SHARING_VIOLATION
	for end := time.Now().Add(patience); ; {
		err := try()
		if err == nil || !(errors.Is(err, fs.ErrPermission) || errors.Is(err, inUse)) || !time.Now().Before(end) {
			return err
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(50 * time.Millisecond):
		}
	}
}

// full reports whether dir's drive has less room than need. One whose room can't be read isn't full.
func (s *Service) full(dir string, need int64) bool {
	free, err := s.DiskFree(dir)
	return err == nil && need > 0 && free < uint64(need)
}

func noRoomThere(need int64, cause error) error {
	return &datajob.Error{Code: "disk_full", Err: cause,
		Message: "Not enough space there: the backup needs about " + sizeText(need) + "."}
}

// noRoomForCopy names the other drive: "there" would send the user to the one they chose.
func noRoomForCopy(need int64, cause error) error {
	return &datajob.Error{Code: "disk_full", Err: cause,
		Message: "Not enough space on the drive with OpenVatra's data: making a backup needs about " + sizeText(need) +
			" there for a moment."}
}

// unreadable is a file of the user's data that is there but can't be read. A backup without it would hide the gap, so
// none is made. The log gets an attachment's ids; a prompt's name is the user's own text.
func (s *Service) unreadable(ctx context.Context, src source, cause error) error {
	if ctx.Err() != nil {
		return cause
	}
	what, name := "An attached file", src.name
	if strings.HasPrefix(name, promptsDir+"/") {
		what, name = "A prompt file", promptsDir
	}
	s.Logger.Warn("a file for the backup can't be read", "file", name)
	return &datajob.Error{Code: "backup_unreadable", Err: cause, Message: what + " couldn't be read, so no backup was made."}
}

// notWritten is a failure at the target.
func notWritten(cause error, need int64) error {
	if diskFull(cause) {
		return noRoomThere(need, cause)
	}
	return &datajob.Error{Code: "backup_not_written", Err: cause, Message: "The file couldn't be written there."}
}

func diskFull(err error) bool {
	// ERROR_HANDLE_DISK_FULL, ERROR_DISK_FULL, ERROR_DISK_QUOTA_EXCEEDED
	return slices.ContainsFunc([]syscall.Errno{39, 112, 1295}, func(full syscall.Errno) bool { return errors.Is(err, full) })
}

// sizeText is a size as the app shows it.
func sizeText(bytes int64) string {
	if gb := float64(bytes) / (1 << 30); gb >= 1 {
		return fmt.Sprintf("%.1f GB", gb)
	}
	return fmt.Sprintf("%d MB", max(1, (bytes+1<<19)>>20))
}
