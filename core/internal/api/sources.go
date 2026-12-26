package api

import (
	"context"
	"net/http"
	"reflect"
	"regexp"
	"unicode/utf8"

	"github.com/countingticks/openvatra/core/internal/attachments"
	"github.com/countingticks/openvatra/core/internal/event"
)

// maxPath is the longest path Windows takes, in characters.
const maxPath = 32_767

var (
	errBadPath = &Error{Status: http.StatusBadRequest, Code: "bad_request", Message: "path: 1 to 32,767 characters"}
	errBadHash = &Error{Status: http.StatusBadRequest, Code: "bad_request", Message: "sha256: 64 lower-case hex digits"}

	sha256Hex = regexp.MustCompile(`^[0-9a-f]{64}$`)
)

// SourcePath names an attachment, or a file opened with POST /api/sources.
type SourcePath struct {
	ID string `path:"id"`
}

// LinkSourceInput is the body of PUT /api/sources/{id}.
type LinkSourceInput struct {
	ID     string `path:"id"`
	Path   string `json:"path" doc:"where the attached file is, 1 to 32,767 characters"`
	SHA256 string `json:"sha256" doc:"of the file as the window read it, 64 lower-case hex digits"`
}

func (in LinkSourceInput) Validate() error {
	if !validPath(in.Path) {
		return errBadPath
	}
	if !sha256Hex.MatchString(in.SHA256) {
		return errBadHash
	}
	return nil
}

// OpenSourceInput is the body of POST /api/sources.
type OpenSourceInput struct {
	Path string `json:"path" doc:"the file the user picked, 1 to 32,767 characters"`
}

func (in OpenSourceInput) Validate() error {
	if !validPath(in.Path) {
		return errBadPath
	}
	return nil
}

// VerifiedSource is the answer of GET /api/sources/{id}/verified.
type VerifiedSource struct {
	Path string `json:"path"`
}

func validPath(path string) bool { return path != "" && utf8.RuneCountInString(path) <= maxPath }

// sourceRoutes tell where a file of the user's is and read it again. Only the shell names a path; the window names an
// id. Without a database each one answers 503, instead of not existing.
func sourceRoutes(files *attachments.Service) []Route {
	ready := func() error {
		if files == nil {
			return event.ErrUnavailable
		}
		return nil
	}
	return []Route{
		JSON(http.MethodPut, "/api/sources/{id}", Shell, "linkSource", "Remember where an attached file is on disk",
			func(ctx context.Context, in LinkSourceInput) (NoContent, error) {
				if err := ready(); err != nil {
					return NoContent{}, err
				}
				return NoContent{}, files.LinkSource(ctx, in.ID, in.Path, in.SHA256)
			}).
			WithErrors("invalid_request", "bad_request", "attachment_not_found", "source_missing", "source_changed",
				"attachment_too_large", "chat_unavailable"),
		JSON(http.MethodPost, "/api/sources", Shell, "openSource",
			"Register a file the user picked; its id lasts until core stops",
			func(ctx context.Context, in OpenSourceInput) (attachments.Source, error) {
				if err := ready(); err != nil {
					return attachments.Source{}, err
				}
				return files.OpenSource(ctx, in.Path)
			}).
			WithErrors("invalid_request", "bad_request", "attachment_type", "source_missing", "attachment_too_large",
				"chat_unavailable"),
		JSON(http.MethodGet, "/api/sources/{id}", UI, "getSource", "Where a file is and whether it is still the same",
			func(ctx context.Context, in SourcePath) (attachments.Source, error) {
				if err := ready(); err != nil {
					return attachments.Source{}, err
				}
				return files.Source(ctx, in.ID)
			}).
			WithErrors("attachment_not_found", "chat_unavailable"),
		Raw(http.MethodGet, "/api/sources/{id}/content", UI, "getSourceContent",
			"A PDF's bytes, or any other file's text, read from disk; an attached file only while it is the same",
			func(w http.ResponseWriter, r *http.Request) {
				if err := ready(); err != nil {
					writeError(w, r, err)
					return
				}
				mime, data, err := files.SourceContent(r.Context(), r.PathValue("id"))
				if err != nil {
					writeError(w, r, err)
					return
				}
				w.Header().Set("Content-Type", mime)
				w.Header().Set("X-Content-Type-Options", "nosniff")
				_, _ = w.Write(data)
			}).
			WithDoc(reflect.TypeFor[SourcePath](), reflect.TypeFor[string](), "text/plain").
			WithErrors("attachment_not_found", "source_missing", "source_changed", "attachment_too_large",
				"attachment_type", "attachment_empty", "attachment_unreadable", "chat_unavailable"),
		JSON(http.MethodGet, "/api/sources/{id}/verified", Shell, "getVerifiedSource",
			"A file's path, after the checks of its content",
			func(ctx context.Context, in SourcePath) (VerifiedSource, error) {
				if err := ready(); err != nil {
					return VerifiedSource{}, err
				}
				path, err := files.VerifiedSource(ctx, in.ID)
				return VerifiedSource{Path: path}, err
			}).
			WithErrors("attachment_not_found", "source_missing", "source_changed", "attachment_too_large",
				"chat_unavailable"),
	}
}
