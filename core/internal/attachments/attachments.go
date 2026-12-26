package attachments

import (
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"log/slog"
	"maps"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"github.com/countingticks/openvatra/core/internal/budget"
	"github.com/countingticks/openvatra/core/internal/event"
	"github.com/countingticks/openvatra/core/internal/rag"
	"github.com/countingticks/openvatra/core/internal/store"
)

// ErrNotFound is an attachment id with no row, a malformed one, or one whose text is gone.
var ErrNotFound = errors.New("no attachment with that id")

// ErrInUse is a delete of an attachment a sent message uses.
var ErrInUse = errors.New("attachment is part of a sent message")

const (
	pending = "pending"
	// pendingAge is how long an upload that was never sent is kept.
	pendingAge = 24 * time.Hour
	// orphanAge is how old a file in pending/ with no row, or the newest file of a chat that doesn't exist, must be before
	// the cleanup removes it.
	orphanAge = time.Hour
	// maxNameRunes caps the stored file name.
	maxNameRunes = 255
	// indexAtOnce is the size, in tokens, over which a file is indexed when it is attached: about half the room of the
	// default 16k context (decision 157). A shorter one waits until it is searched.
	indexAtOnce = 6000
)

// uuidV4 is the form store.NewID makes. Every id is checked against it before it becomes part of a path.
var uuidV4 = regexp.MustCompile(`^[0-9a-f]{8}-[0-9a-f]{4}-4[0-9a-f]{3}-[89ab][0-9a-f]{3}-[0-9a-f]{12}$`)

func validID(id string) bool { return uuidV4.MatchString(id) }

// Index is told about files that come and go; *rag.Index implements it.
type Index interface {
	Ensure(doc rag.Doc)
	Remove(ids []string)
	Copy(ctx context.Context, ids map[string]string) error
}

// Config sets up a Service.
type Config struct {
	Dir    string // data/attachments
	Store  *store.Store
	Now    func() time.Time // nil = time.Now
	Logger *slog.Logger     // nil = discard
	Index  Index            // nil = files are not indexed
}

// Upload is one file the user attached.
type Upload struct {
	Name   string
	Data   []byte
	ChatID string // "" = pending (the message isn't sent yet)
	Source string // "pdf": Data is text the client extracted from the PDF called Name
	// ProjectID is the project the file is added to, not with ChatID; the caller has checked that the project exists.
	ProjectID string
	NoIndex   bool // don't index now; the first question about it does
}

// Service keeps uploaded files and their text: pending ones in Dir/pending, a chat's in Dir/<chatID>, a project's in
// Dir/<projectID>.
type Service struct {
	dir   string
	store *store.Store
	now   func() time.Time
	log   *slog.Logger
	index Index

	// projectMu covers a project file's checks and its insert, so two uploads can't pass a limit together, and keeps
	// deletes of project files out of that.
	projectMu sync.Mutex

	openedMu sync.Mutex
	opened   map[string]string // id → final path of the files opened from the panel
}

// New returns a Service over c.
func New(c Config) *Service {
	s := &Service{dir: c.Dir, store: c.Store, now: c.Now, log: c.Logger, index: c.Index,
		opened: map[string]string{}}
	if s.now == nil {
		s.now = time.Now
	}
	if s.log == nil {
		s.log = slog.New(slog.DiscardHandler)
	}
	return s
}

// TextUpload is the upload of a text that something else took from the file called name, not to be indexed at once. The
// text of a PDF keeps the name; a name whose type isn't read as text gets .txt added. The error is why Put would refuse
// it.
func TextUpload(name, text string) (Upload, error) {
	u := Upload{Name: cleanName(name), Data: []byte(text), NoIndex: true}
	switch {
	case isPDF(u.Name):
		u.Source = "pdf"
	case !acceptedTextName(strings.ToLower(u.Name)):
		if runes := []rune(u.Name); len(runes) > maxNameRunes-len(".txt") {
			u.Name = string(runes[:maxNameRunes-len(".txt")])
		}
		u.Name += ".txt"
	}
	_, err := Extract(u.Name, u.Data, u.Source)
	return u, err
}

// Put checks and stores an upload, and returns its metadata. Nothing is written when the file is refused.
func (s *Service) Put(ctx context.Context, u Upload) (event.Attachment, error) {
	if u.ProjectID != "" {
		return s.putInProject(ctx, u)
	}
	if u.ChatID != "" {
		if !validID(u.ChatID) {
			return event.Attachment{}, store.ErrNotFound
		}
		if _, _, err := s.store.Chat(ctx, u.ChatID); err != nil {
			return event.Attachment{}, err
		}
	}
	row, text, err := s.extract(u)
	if err != nil {
		return event.Attachment{}, err
	}
	row.ChatID = u.ChatID
	if row, err = s.save(ctx, row, u.Data, text); err != nil {
		return event.Attachment{}, err
	}
	if s.index != nil && !u.NoIndex && row.Kind == "text" && row.Tokens > indexAtOnce {
		s.index.Ensure(rag.Doc{ID: row.ID, Name: row.Name, Text: text})
	}
	return toEvent(row), nil
}

// extract is the row of an upload, for its caller to place in a chat or a project, and its text.
func (s *Service) extract(u Upload) (row store.AttachmentRow, text string, err error) {
	name := cleanName(u.Name)
	ex, err := Extract(name, u.Data, u.Source)
	if err != nil {
		return store.AttachmentRow{}, "", err
	}
	row = store.AttachmentRow{ID: store.NewID(), Kind: ex.Kind, Name: name, Mime: ex.Mime,
		Size: int64(len(u.Data)), CreatedAt: s.now().UnixMilli(), Tokens: budget.ImageTokens}
	if ex.Kind != "image" {
		row.Tokens = budget.EstimateTokens(budget.FileBlock(name, ex.Text))
	}
	return row, ex.Text, nil
}

// save writes the files of a row from extract into its folder, then the row, and returns it with its text path.
// Nothing is left on an error.
func (s *Service) save(ctx context.Context, row store.AttachmentRow, data []byte, text string) (store.AttachmentRow, error) {
	folder := dataFolder(row)
	files := map[string][]byte{s.path(folder, row.ID): data}
	if row.Kind != "image" {
		row.TextPath = folder + "/" + row.ID + ".txt"
		files[s.path(row.TextPath)] = []byte(text)
	}
	if err := os.MkdirAll(s.path(folder), 0o700); err != nil {
		return store.AttachmentRow{}, fmt.Errorf("put attachment: %w", err)
	}
	if err := writeFiles(files); err != nil {
		return store.AttachmentRow{}, fmt.Errorf("put attachment: %w", err)
	}
	if err := s.store.InsertAttachment(ctx, row); err != nil {
		removeQuietly(slices.Collect(maps.Keys(files))...)
		return store.AttachmentRow{}, err
	}
	return row, nil
}

// unindex stops the indexing of files whose rows are gone.
func (s *Service) unindex(ids ...string) {
	if s.index != nil && len(ids) > 0 {
		s.index.Remove(ids)
	}
}

// writeFiles writes every file, or none: on an error the ones written are removed.
func writeFiles(files map[string][]byte) error {
	var written []string
	for p, b := range files {
		if err := os.WriteFile(p, b, 0o600); err != nil {
			removeQuietly(append(written, p)...)
			return err
		}
		written = append(written, p)
	}
	return nil
}

func removeQuietly(paths ...string) {
	for _, p := range paths {
		_ = os.Remove(p)
	}
}

// cleanName keeps the part after the last slash, trimmed and capped; "" becomes "file".
func cleanName(name string) string {
	if i := strings.LastIndexAny(name, `/\`); i >= 0 {
		name = name[i+1:]
	}
	name = strings.TrimSpace(name)
	if utf8.RuneCountInString(name) > maxNameRunes {
		name = strings.TrimSpace(string([]rune(name)[:maxNameRunes]))
	}
	if name == "" {
		return "file"
	}
	return name
}

// Get returns an attachment's metadata, or ErrNotFound.
func (s *Service) Get(ctx context.Context, id string) (event.Attachment, error) {
	row, err := s.row(ctx, id)
	if err != nil {
		return event.Attachment{}, err
	}
	return toEvent(row), nil
}

// Text returns an attachment's extracted text; ErrNotFound when the id, the text or its file is missing.
func (s *Service) Text(ctx context.Context, id string) (string, error) {
	row, err := s.row(ctx, id)
	if err != nil {
		return "", err
	}
	if row.TextPath == "" {
		return "", ErrNotFound
	}
	b, err := os.ReadFile(s.path(row.TextPath))
	if errors.Is(err, fs.ErrNotExist) {
		return "", ErrNotFound
	}
	if err != nil {
		return "", fmt.Errorf("attachment text: %w", err)
	}
	return string(b), nil
}

// Check returns the metadata of ids, in order, if each is pending or already in chatID; else ErrNotFound. It writes
// nothing, so a send can check before it appends anything.
func (s *Service) Check(ctx context.Context, chatID string, ids []string) ([]event.Attachment, error) {
	out := make([]event.Attachment, 0, len(ids))
	for _, id := range ids {
		row, err := s.row(ctx, id)
		if err != nil {
			return nil, err
		}
		if row.ProjectID != "" || (row.ChatID != "" && row.ChatID != chatID) {
			return nil, ErrNotFound
		}
		out = append(out, toEvent(row))
	}
	return out, nil
}

// Claim moves pending attachments under chatID. The claim itself is the send's input.received, which store marks in
// its own transaction, so the cleanup never takes a sent file; Claim only moves the files. A failed move leaves the
// text where Text finds it, and the first error is returned once the rest are done.
func (s *Service) Claim(ctx context.Context, chatID string, ids []string) error {
	if !validID(chatID) {
		return store.ErrNotFound
	}
	var first error
	keep := func(err error) {
		if first == nil {
			first = err
		}
	}
	for _, id := range ids {
		row, err := s.row(ctx, id)
		if err != nil {
			keep(err)
			continue
		}
		if row.ChatID == chatID {
			continue
		}
		if row.ChatID != "" || row.ProjectID != "" {
			keep(ErrNotFound)
			continue
		}
		if err := s.claim(ctx, chatID, row); err != nil {
			keep(err)
		}
	}
	return first
}

func (s *Service) claim(ctx context.Context, chatID string, row store.AttachmentRow) error {
	textPath := ""
	if row.TextPath != "" {
		textPath = chatID + "/" + row.ID + ".txt"
	}
	if err := s.store.SetAttachmentChat(ctx, row.ID, chatID, textPath); err != nil {
		return err
	}
	moveErr := os.MkdirAll(s.path(chatID), 0o700)
	if moveErr == nil && row.TextPath != "" {
		moveErr = os.Rename(s.path(row.TextPath), s.path(textPath))
	}
	if moveErr != nil {
		if row.TextPath != "" {
			if err := s.store.SetAttachmentTextPath(ctx, row.ID, row.TextPath); err != nil {
				return errors.Join(fmt.Errorf("claim attachment: %w", moveErr), err)
			}
		}
		return fmt.Errorf("claim attachment: %w", moveErr)
	}
	if err := os.Rename(s.path(pending, row.ID), s.path(chatID, row.ID)); err != nil {
		return fmt.Errorf("claim attachment: %w", err)
	}
	return nil
}

// CopyToChat copies attachments under chatID with new ids, for a branch, and returns old id → new id. Ids with no row
// are left out. On an error the copies made so far are removed.
func (s *Service) CopyToChat(ctx context.Context, ids []string, chatID string) (map[string]string, error) {
	if !validID(chatID) {
		return nil, store.ErrNotFound
	}
	var files, rows []string
	undo := func(err error) (map[string]string, error) {
		removeQuietly(files...)
		if derr := s.store.DeleteAttachments(ctx, rows); derr != nil {
			err = errors.Join(err, derr)
		} else {
			s.unindex(rows...)
		}
		return nil, err
	}
	if err := os.MkdirAll(s.path(chatID), 0o700); err != nil {
		return nil, fmt.Errorf("copy attachment: %w", err)
	}
	out := map[string]string{}
	for _, id := range ids {
		row, err := s.row(ctx, id)
		if errors.Is(err, ErrNotFound) {
			continue
		}
		if err != nil {
			return undo(err)
		}
		copied := row
		copied.ID, copied.ChatID, copied.TextPath, copied.CreatedAt = store.NewID(), chatID, "", s.now().UnixMilli()
		dst := s.path(chatID, copied.ID)
		if err := copyFile(s.path(dataFolder(row), row.ID), dst); err != nil {
			return undo(fmt.Errorf("copy attachment: %w", err))
		}
		files = append(files, dst)
		if row.TextPath != "" {
			dstText := s.path(chatID, copied.ID+".txt")
			err := copyFile(s.path(row.TextPath), dstText)
			switch {
			case err == nil:
				files = append(files, dstText)
				copied.TextPath = chatID + "/" + copied.ID + ".txt"
			case !errors.Is(err, fs.ErrNotExist):
				return undo(fmt.Errorf("copy attachment: %w", err))
			}
		}
		if err := s.store.InsertAttachment(ctx, copied); err != nil {
			return undo(err)
		}
		rows = append(rows, copied.ID)
		if err := s.copySource(ctx, id, copied.ID); err != nil {
			return undo(err)
		}
		out[id] = copied.ID
	}
	if s.index != nil && len(out) > 0 {
		// Not a reason to fail the branch: the copies are indexed when they are needed.
		if err := s.index.Copy(ctx, out); err != nil {
			s.log.Error("copy the index of attachments", "err", err)
		}
	}
	return out, nil
}

// dataFolder is where a row's uploaded bytes are: next to its text, else in its project's or chat's folder, or pending.
func dataFolder(row store.AttachmentRow) string {
	switch {
	case row.TextPath != "":
		return path.Dir(row.TextPath)
	case row.ProjectID != "":
		return row.ProjectID
	case row.ChatID != "":
		return row.ChatID
	default:
		return pending
	}
}

func copyFile(src, dst string) (err error) {
	in, err := os.Open(src)
	if err != nil {
		return err
	}
	defer in.Close()
	out, err := os.OpenFile(dst, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
	if err != nil {
		return err
	}
	if _, err := io.Copy(out, in); err != nil {
		out.Close()
		os.Remove(dst)
		return err
	}
	if err := out.Close(); err != nil {
		os.Remove(dst)
		return err
	}
	return nil
}

// DeleteChat removes a chat's attachments. The rows go last: while one is left, CleanPending finds the chat again, so a
// folder that can't be removed now is not forgotten.
func (s *Service) DeleteChat(ctx context.Context, chatID string) error {
	if !validID(chatID) {
		return store.ErrNotFound
	}
	rows, err := s.store.ChatAttachments(ctx, chatID)
	if err != nil {
		return err
	}
	ids := make([]string, len(rows))
	for i, r := range rows {
		ids[i] = r.ID
	}
	s.unindex(ids...)
	if err := os.RemoveAll(s.path(chatID)); err != nil {
		return fmt.Errorf("delete chat attachments: %w", err)
	}
	return s.store.DeleteAttachments(ctx, ids)
}

// CleanPending removes uploads no sent message uses within 24 h, pending and chat ones alike, files in pending/ that
// have no row and are over an hour old, and the files of projects and chats that don't exist any more.
func (s *Service) CleanPending(ctx context.Context) error {
	// The rows go first, in one statement that skips any row a send has claimed; a file left behind is only logged.
	stale, err := s.store.TakeUnclaimedAttachments(ctx, s.now().Add(-pendingAge).UnixMilli())
	if err != nil {
		return err
	}
	ids := make([]string, len(stale))
	for i, r := range stale {
		ids[i] = r.ID
	}
	s.unindex(ids...)
	for _, r := range stale {
		s.removeFiles(r)
	}
	removed := len(stale)
	if err := s.cleanLostProjects(ctx); err != nil {
		return err
	}
	if err := s.cleanLostChats(ctx); err != nil {
		return err
	}

	entries, err := os.ReadDir(s.path(pending))
	if err != nil && !errors.Is(err, fs.ErrNotExist) {
		s.log.Warn("read pending attachments", "err", err)
	}
	cutoff := s.now().Add(-orphanAge)
	orphans := map[string]bool{}
	for _, e := range entries {
		id := strings.TrimSuffix(e.Name(), ".txt")
		if validID(id) {
			if _, err := s.store.Attachment(ctx, id); !errors.Is(err, store.ErrNotFound) {
				if err != nil {
					return err
				}
				continue
			}
		}
		// An upload writes its files before its row, so a young file without a row may be one still arriving.
		info, err := e.Info()
		if err != nil || !info.ModTime().Before(cutoff) {
			continue
		}
		s.remove(s.path(pending, e.Name()))
		orphans[id] = true
	}
	removed += len(orphans)
	if removed > 0 {
		s.log.Info("removed stale attachments", "count", removed)
	}
	return nil
}

// cleanLostChats deletes the files of chats that are gone: core stopped or failed between the two deletes.
func (s *Service) cleanLostChats(ctx context.Context) error {
	lost, err := s.store.LostChats(ctx, s.now().Add(-orphanAge).UnixMilli())
	if err != nil {
		return err
	}
	for _, id := range lost {
		if err := s.DeleteChat(ctx, id); err != nil {
			s.log.Warn("remove the files of a deleted chat", "chat", id, "err", err)
			continue
		}
		s.log.Info("removed the files of a deleted chat", "chat", id)
	}
	return nil
}

// Delete removes an upload no sent message uses, pending or for a chat: its row, then its files (a file that can't be
// removed is logged, the delete stands). A malformed or unknown id is ErrNotFound; a sent one is ErrInUse and stays.
func (s *Service) Delete(ctx context.Context, id string) error {
	if !validID(id) {
		return ErrNotFound
	}
	row, err := s.store.DeleteUnclaimedAttachment(ctx, id)
	switch {
	case errors.Is(err, store.ErrNotFound):
		return ErrNotFound
	case errors.Is(err, store.ErrAttachmentClaimed):
		return ErrInUse
	case err != nil:
		return err
	}
	s.unindex(row.ID)
	s.removeFiles(row)
	return nil
}

// removeFiles deletes a row's data and text files, after its row is gone.
func (s *Service) removeFiles(r store.AttachmentRow) {
	s.remove(s.path(dataFolder(r), r.ID))
	if r.TextPath != "" {
		s.remove(s.path(r.TextPath))
	}
}

// remove deletes a file; a missing one is fine, any other failure is logged without the name and skipped.
func (s *Service) remove(p string) {
	if err := os.Remove(p); err != nil && !errors.Is(err, fs.ErrNotExist) {
		s.log.Warn("remove stale attachment", "err", errors.Unwrap(err))
	}
}

// row looks an id up after checking its form; a malformed or unknown id is ErrNotFound.
func (s *Service) row(ctx context.Context, id string) (store.AttachmentRow, error) {
	if !validID(id) {
		return store.AttachmentRow{}, ErrNotFound
	}
	row, err := s.store.Attachment(ctx, id)
	if errors.Is(err, store.ErrNotFound) {
		return store.AttachmentRow{}, ErrNotFound
	}
	return row, err
}

// path joins slash-separated parts below Dir. Callers pass only checked ids and the paths this package wrote.
func (s *Service) path(parts ...string) string {
	return filepath.Join(append([]string{s.dir}, parts...)...)
}

func toEvent(r store.AttachmentRow) event.Attachment {
	return event.Attachment{ID: r.ID, Kind: r.Kind, Name: r.Name, Size: r.Size, Mime: r.Mime, Tokens: r.Tokens}
}

// Image returns an image attachment's stored bytes and mime; ErrNotFound when the id is unknown, the attachment is
// not an image, or its file is gone.
func (s *Service) Image(ctx context.Context, id string) (mime string, data []byte, err error) {
	row, err := s.row(ctx, id)
	if err != nil {
		return "", nil, err
	}
	if row.Kind != "image" {
		return "", nil, ErrNotFound
	}
	data, err = os.ReadFile(s.path(dataFolder(row), row.ID))
	if errors.Is(err, fs.ErrNotExist) {
		return "", nil, ErrNotFound
	}
	if err != nil {
		return "", nil, fmt.Errorf("attachment image: %w", err)
	}
	return row.Mime, data, nil
}

// Thumbnail returns the image scaled to at most ThumbSide on its long side, or the stored bytes when they are that
// small already; errors as Image.
func (s *Service) Thumbnail(ctx context.Context, id string) (mime string, data []byte, err error) {
	mime, data, err = s.Image(ctx, id)
	if err != nil {
		return "", nil, err
	}
	return thumbnail(mime, data, ThumbSide)
}
