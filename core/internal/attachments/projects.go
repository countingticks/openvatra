package attachments

import (
	"context"
	"errors"
	"fmt"
	"os"
	"strings"

	"github.com/countingticks/openvatra/core/internal/event"
	"github.com/countingticks/openvatra/core/internal/rag"
	"github.com/countingticks/openvatra/core/internal/store"
)

const (
	MaxProjectFiles  = 50
	MaxProjectTokens = 3_000_000 // about 10 million characters, 9,800 passages (decision 304)
)

var (
	// ErrProjectImage is an image: it has no text to search.
	ErrProjectImage = errors.New("images can't be added to a project")
	// ErrProjectFull is a file over MaxProjectFiles.
	ErrProjectFull = errors.New("the project has too many files")
	// ErrProjectTooMuch is a file whose text would take the project over MaxProjectTokens.
	ErrProjectTooMuch = errors.New("the project has too much text")
	// ErrProjectFileNamed is a second file with one name, whatever its case.
	ErrProjectFileNamed = errors.New("the project has a file with that name")
)

// putInProject is Put for a project's file. Its row is claimed from the start, so the clean-up of unsent uploads and
// Delete leave it alone.
func (s *Service) putInProject(ctx context.Context, u Upload) (event.Attachment, error) {
	if !validID(u.ProjectID) {
		return event.Attachment{}, ErrNotFound
	}
	row, text, err := s.extract(u)
	if err != nil {
		return event.Attachment{}, err
	}
	row.ProjectID, row.ClaimedAt = u.ProjectID, row.CreatedAt

	s.projectMu.Lock()
	defer s.projectMu.Unlock()
	if err := s.checkProjectRoom(ctx, row); err != nil {
		return event.Attachment{}, err
	}
	if row, err = s.save(ctx, row, u.Data, text); err != nil {
		return event.Attachment{}, err
	}
	if s.index != nil && !u.NoIndex {
		s.index.Ensure(rag.Doc{ID: row.ID, Name: row.Name, Text: text})
	}
	return toEvent(row), nil
}

// checkProjectRoom says why row can't join its project; nil = it can. The caller holds projectMu.
func (s *Service) checkProjectRoom(ctx context.Context, row store.AttachmentRow) error {
	if row.Kind == "image" {
		return ErrProjectImage
	}
	rows, err := s.store.ProjectAttachments(ctx, row.ProjectID)
	if err != nil {
		return err
	}
	name, tokens := strings.ToLower(row.Name), row.Tokens
	for _, r := range rows {
		if strings.ToLower(r.Name) == name {
			return ErrProjectFileNamed
		}
		tokens += r.Tokens
	}
	switch {
	case len(rows) >= MaxProjectFiles:
		return ErrProjectFull
	case tokens > MaxProjectTokens:
		return ErrProjectTooMuch
	}
	return nil
}

// ProjectFiles lists a project's files, newest first.
func (s *Service) ProjectFiles(ctx context.Context, projectID string) ([]event.Attachment, error) {
	rows, err := s.store.ProjectAttachments(ctx, projectID)
	if err != nil {
		return nil, err
	}
	out := make([]event.Attachment, len(rows))
	for i, r := range rows {
		out[i] = toEvent(r)
	}
	return out, nil
}

// OfProjects is which of ids are files of a project; an unknown id is not.
func (s *Service) OfProjects(ctx context.Context, ids []string) (map[string]bool, error) {
	out := map[string]bool{}
	for _, id := range ids {
		row, err := s.row(ctx, id)
		if errors.Is(err, ErrNotFound) {
			continue
		}
		if err != nil {
			return nil, err
		}
		if row.ProjectID != "" {
			out[id] = true
		}
	}
	return out, nil
}

// DeleteProjectFile removes one file of a project; an id that is unknown, or not this project's, is ErrNotFound. A file
// that can't be removed from disk is logged, the delete stands.
func (s *Service) DeleteProjectFile(ctx context.Context, projectID, id string) error {
	s.projectMu.Lock()
	defer s.projectMu.Unlock()
	row, err := s.row(ctx, id)
	if err != nil {
		return err
	}
	if row.ProjectID == "" || row.ProjectID != projectID {
		return ErrNotFound
	}
	if err := s.store.DeleteAttachments(ctx, []string{id}); err != nil {
		return err
	}
	s.unindex(id)
	s.removeFiles(row)
	return nil
}

// DeleteProject removes the files of a deleted project. The rows go last: while one is left, CleanPending finds the
// project again, so a folder that can't be removed now is not forgotten.
func (s *Service) DeleteProject(ctx context.Context, projectID string) error {
	if !validID(projectID) {
		return ErrNotFound
	}
	s.projectMu.Lock()
	defer s.projectMu.Unlock()
	rows, err := s.store.ProjectAttachments(ctx, projectID)
	if err != nil {
		return err
	}
	ids := make([]string, len(rows))
	for i, r := range rows {
		ids[i] = r.ID
	}
	s.unindex(ids...)
	if err := os.RemoveAll(s.path(projectID)); err != nil {
		return fmt.Errorf("delete project files: %w", err)
	}
	return s.store.DeleteAttachments(ctx, ids)
}

// cleanLostProjects deletes the files of projects that are gone: an upload ended just after its project was deleted, or
// core stopped or failed between the two deletes. Nothing shows such files, so nobody else would remove them.
func (s *Service) cleanLostProjects(ctx context.Context) error {
	lost, err := s.store.LostProjects(ctx)
	if err != nil {
		return err
	}
	for _, id := range lost {
		if err := s.DeleteProject(ctx, id); err != nil {
			s.log.Warn("remove the files of a deleted project", "project", id, "err", err)
			continue
		}
		s.log.Info("removed the files of a deleted project", "project", id)
	}
	return nil
}
