package backup

import (
	"archive/zip"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"strings"

	"github.com/countingticks/openvatra/core/internal/datajob"
	"github.com/countingticks/openvatra/core/internal/store"
)

// Staged is what a checked backup holds.
type Staged = datajob.Staged

const (
	stagedDir = "restore-new" // in the data folder: a backup being checked; removed at start
	newDir    = "new"         // in it, so that one rename of the folder around it confirms the restore

	maxEntries       = 500_000
	maxManifestBytes = 64 << 10
	spareBytes       = 1 << 30 // stays free on the drive: the database grows while it is brought up to date
)

// The config sections that come from a backup. Every other one is this PC's: a backup never decides which program core
// runs, where it searches or what listens.
const (
	chatSection     = "chat"
	providerSection = "provider.llamacpp"
	modelsDirField  = "modelsDir" // of provider.llamacpp; this PC's
)

func notABackup(cause error) error {
	return &datajob.Error{Code: "not_a_backup", Err: cause, Message: "This isn't an OpenVatra backup."}
}

func newerBackup(cause error) error {
	return &datajob.Error{Code: "backup_newer", Err: cause,
		Message: "This backup is from a newer OpenVatra. Update the app first."}
}

func damagedBackup(cause error) error {
	return &datajob.Error{Code: "backup_damaged", Err: cause, Message: "This backup is damaged."}
}

func unreadableBackup(cause error) error {
	return &datajob.Error{Code: "backup_unreadable", Err: cause, Message: "The file couldn't be read."}
}

func noRoomToRestore(need int64, cause error) error {
	return &datajob.Error{Code: "disk_full", Err: cause,
		Message: "Not enough space on the drive with OpenVatra's data: restoring needs about " + sizeText(need) + " there."}
}

// Stage checks the backup at path completely and unpacks it into restore-new/, beside the live data, which it doesn't
// touch. One that was staged before goes. On an error nothing stays.
func (s *Service) Stage(ctx context.Context, path string, report func(done, total int64)) (_ Staged, err error) {
	s.stageMu.Lock()
	defer s.stageMu.Unlock()
	if err := s.removeStaged(ctx); err != nil {
		return Staged{}, fmt.Errorf("remove an earlier restore: %w", err)
	}
	kept := false
	defer func() { // also after a panic
		if kept {
			return
		}
		if err := s.removeStaged(context.WithoutCancel(ctx)); err != nil {
			s.Logger.Warn("what an unfinished restore unpacked stays until core starts again")
		}
	}()

	file, err := os.Open(path)
	if err != nil {
		return Staged{}, unreadableBackup(err)
	}
	defer file.Close()
	info, err := file.Stat()
	if err != nil {
		return Staged{}, unreadableBackup(err)
	}
	from := &origin{r: file}
	staged, err := s.unpack(ctx, from, info.Size(), report)
	switch {
	case ctx.Err() != nil:
		return Staged{}, ctx.Err()
	case err != nil && from.err != nil: // the file's drive failed, whatever the zip reader made of it
		return Staged{}, unreadableBackup(from.err)
	case err != nil:
		return Staged{}, err
	}
	kept = true
	s.mu.Lock()
	s.staged = &staged
	s.mu.Unlock()
	s.Logger.Info("checked a backup", "bytes", staged.Bytes, "chats", staged.Chats, "files", staged.Files,
		"prompts", staged.Prompts)
	return staged, nil
}

// Drop removes a checked backup that isn't confirmed; without one it does nothing.
func (s *Service) Drop(ctx context.Context) error {
	s.mu.Lock()
	was := s.staged
	s.mu.Unlock()
	if was == nil {
		return nil // also while one is being checked: its job can be cancelled
	}
	s.stageMu.Lock()
	defer s.stageMu.Unlock()
	s.mu.Lock()
	same := s.staged == was
	s.mu.Unlock()
	if !same {
		return nil
	}
	return s.removeStaged(ctx)
}

// removeStaged is called with stageMu held.
func (s *Service) removeStaged(ctx context.Context) error {
	s.mu.Lock()
	s.staged = nil
	s.mu.Unlock()
	return s.patiently(ctx, func() error { return os.RemoveAll(filepath.Join(s.DataDir, stagedDir)) })
}

// unpack checks the zip and unpacks it: first what its directory says, then the database, then the files its rows name.
func (s *Service) unpack(ctx context.Context, from *origin, size int64, report func(done, total int64)) (Staged, error) {
	z, err := zip.NewReader(from, size)
	if err != nil && !errors.Is(err, zip.ErrInsecurePath) { // the names are checked below
		return Staged{}, notABackup(err)
	}
	m, err := readManifest(z)
	if err != nil {
		return Staged{}, err
	}
	entries, total, err := checkEntries(z)
	if err != nil {
		return Staged{}, err
	}
	free, err := s.DiskFree(s.DataDir)
	if err == nil && free < uint64(total)+spareBytes {
		return Staged{}, noRoomToRestore(total+spareBytes, nil)
	}

	dir := filepath.Join(s.DataDir, stagedDir, newDir)
	for _, sub := range []string{attachmentsDir, promptsDir} { // both are always there, if empty
		if err := os.MkdirAll(filepath.Join(dir, sub), 0o700); err != nil {
			return Staged{}, fmt.Errorf("make the folder of a restore: %w", err)
		}
	}
	root, err := os.OpenRoot(dir)
	if err != nil {
		return Staged{}, fmt.Errorf("open the folder of a restore: %w", err)
	}
	defer root.Close()

	out := Staged{CreatedAt: m.CreatedAt}
	var done int64
	report(0, total)
	extract := func(e *zip.File) error {
		out.Bytes += int64(e.UncompressedSize64)
		return extractTo(ctx, root, e, total, func(n int) {
			done += int64(n)
			report(min(done, total), total)
		})
	}
	if err := extract(entries[store.FileName]); err != nil {
		return Staged{}, err
	}
	db := filepath.Join(dir, store.FileName)
	counts, err := s.Store.Adopt(ctx, db, s.choose)
	if err != nil {
		switch {
		case errors.Is(err, store.ErrNewer):
			return Staged{}, newerBackup(err)
		case errors.Is(err, store.ErrDamaged):
			return Staged{}, damagedBackup(err)
		case errors.Is(err, store.ErrFull):
			return Staged{}, noRoomToRestore(total+spareBytes, err)
		}
		return Staged{}, err
	}
	out.Chats, out.Projects = counts.Chats, counts.Projects

	// A file without a row stays in the zip. A row without a file is allowed: the app shows such a file as missing.
	files, err := store.CopiedAttachments(ctx, db)
	if err != nil {
		return Staged{}, err
	}
	for _, f := range files {
		file, text := entries[path.Join(attachmentsDir, f.Folder, f.ID)], entries[path.Join(attachmentsDir, f.TextPath)]
		for _, e := range []*zip.File{file, text} {
			if e == nil {
				continue
			}
			if err := root.MkdirAll(path.Dir(e.Name), 0o700); err != nil {
				return Staged{}, notUnpacked(err, total)
			}
			if err := extract(e); err != nil {
				return Staged{}, err
			}
		}
		if file != nil {
			out.Files++
		}
	}
	for name, e := range entries {
		if strings.HasPrefix(name, promptsDir+"/") {
			if err := extract(e); err != nil {
				return Staged{}, err
			}
			out.Prompts++
		}
	}
	report(total, total)
	return out, nil
}

// readManifest is the backup's manifest, of a version this core can read.
func readManifest(z *zip.Reader) (Manifest, error) {
	var entry *zip.File
	for _, e := range z.File {
		if e.Name == manifestName {
			entry = e
			break
		}
	}
	if entry == nil {
		return Manifest{}, notABackup(errors.New("no manifest"))
	}
	r, err := entry.Open()
	if err != nil {
		return Manifest{}, notABackup(err)
	}
	defer r.Close()
	data, err := io.ReadAll(io.LimitReader(r, maxManifestBytes+1))
	if err != nil {
		return Manifest{}, damagedBackup(err)
	}
	var m Manifest
	if len(data) > maxManifestBytes || json.Unmarshal(data, &m) != nil || m.App != appName {
		return Manifest{}, notABackup(errors.New("another manifest"))
	}
	known, err := store.SchemaVersion()
	if err != nil {
		return Manifest{}, err
	}
	switch {
	case m.Format > formatVersion || m.Schema > known:
		return Manifest{}, newerBackup(fmt.Errorf("format %d, schema %d", m.Format, m.Schema))
	case m.Format < 1 || m.Schema < 1:
		return Manifest{}, damagedBackup(fmt.Errorf("format %d, schema %d", m.Format, m.Schema))
	}
	return m, nil
}

// checkEntries goes through the zip's directory before anything is written: the entries by name without the manifest,
// and the sum of the sizes they declare.
func checkEntries(z *zip.Reader) (map[string]*zip.File, int64, error) {
	if len(z.File) > maxEntries {
		return nil, 0, damagedBackup(fmt.Errorf("%d entries", len(z.File)))
	}
	const encrypted = 1 << 0
	names := entryNames{}
	entries := make(map[string]*zip.File, len(z.File))
	var total int64
	prompts := 0
	for i, e := range z.File {
		// The name is somebody's text: the cause says only which entry it is.
		bad := func(what string) error { return damagedBackup(fmt.Errorf("entry %d: %s", i, what)) }
		if !names.take(e.Name) {
			return nil, 0, bad("a name that isn't allowed or is there twice")
		}
		if e.Flags&encrypted != 0 || !e.Mode().IsRegular() || (e.Method != zip.Store && e.Method != zip.Deflate) {
			return nil, 0, bad("not a plain file")
		}
		if e.Name == manifestName {
			continue
		}
		if e.UncompressedSize64 > 1<<43 { // 8 TB; the sum of 500,000 of them can't overflow
			return nil, 0, bad("an impossible size")
		}
		if strings.HasPrefix(e.Name, promptsDir+"/") {
			if prompts++; prompts > maxPrompts || e.UncompressedSize64 > maxPromptBytes {
				return nil, 0, bad("too many prompts, or too large a one")
			}
		}
		total += int64(e.UncompressedSize64)
		entries[e.Name] = e
	}
	if entries[store.FileName] == nil {
		return nil, 0, damagedBackup(errors.New("no database"))
	}
	return entries, total, nil
}

// extractTo unpacks one entry to its place below root. It never writes more than the entry declares, plus one byte.
func extractTo(ctx context.Context, root *os.Root, e *zip.File, total int64, wrote func(n int)) error {
	r, err := e.Open()
	if err != nil {
		return damagedBackup(err)
	}
	defer r.Close()
	file, err := root.OpenFile(filepath.FromSlash(e.Name), os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
	if errors.Is(err, fs.ErrExist) {
		return damagedBackup(err) // Windows takes two of its names for one
	}
	if err != nil {
		return notUnpacked(err, total)
	}
	defer file.Close()
	in := &counted{ctx: ctx, r: r, read: wrote}
	size := int64(e.UncompressedSize64)
	n, err := io.Copy(file, io.LimitReader(in, size+1)) // up to the end, where the reader compares the CRC
	switch {
	case ctx.Err() != nil:
		return ctx.Err()
	case in.err != nil:
		return damagedBackup(in.err)
	case err != nil:
		return notUnpacked(err, total)
	case n != size:
		return damagedBackup(errors.New("an entry isn't as large as it says"))
	}
	// The rename that puts it in place is on the disk at once; what the file holds must be there before it.
	if err := file.Sync(); err != nil {
		return notUnpacked(err, total)
	}
	if err := file.Close(); err != nil {
		return notUnpacked(err, total)
	}
	return nil
}

func notUnpacked(cause error, total int64) error {
	if diskFull(cause) {
		return noRoomToRestore(total+spareBytes, cause)
	}
	return fmt.Errorf("unpack a backup: %w", cause)
}

// choose is a config section's value after a restore: the backup's for the chat and the models' settings, when a change
// through the API could have made it, and this PC's (nil) for every other.
func (s *Service) choose(section string, theirs, ours []byte) []byte {
	if theirs == nil || s.Check == nil || (section != chatSection && section != providerSection) {
		return nil
	}
	if section == providerSection {
		theirs = withModelsDirOf(ours, theirs)
	}
	value, err := s.Check(section, theirs)
	if err != nil {
		s.Logger.Warn("a backup's settings are not valid; this PC's stay", "section", section) // the reason may quote them
		return nil
	}
	return value
}

// withModelsDirOf is the section theirs with the models folder of ours. A value that isn't an object stays as it is,
// for Check to refuse.
func withModelsDirOf(ours, theirs []byte) []byte {
	var mine, fields map[string]json.RawMessage
	_ = json.Unmarshal(ours, &mine) // none = no folder chosen
	if json.Unmarshal(theirs, &fields) != nil || fields == nil {
		return theirs
	}
	for name := range fields {
		if strings.EqualFold(name, modelsDirField) { // as encoding/json reads it into the section
			delete(fields, name)
		}
	}
	if dir := mine[modelsDirField]; len(bytes.TrimSpace(dir)) > 0 {
		fields[modelsDirField] = dir
	}
	out, err := json.Marshal(fields)
	if err != nil {
		return theirs
	}
	return out
}

// origin remembers when the backup's own file can't be read: the zip reader's errors don't tell that from damage.
type origin struct {
	r   io.ReaderAt
	err error
}

func (o *origin) ReadAt(p []byte, off int64) (int, error) {
	n, err := o.r.ReadAt(p, off)
	if err != nil && !errors.Is(err, io.EOF) {
		o.err = err
	}
	return n, err
}
