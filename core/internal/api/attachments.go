package api

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"reflect"

	"github.com/countingticks/openvatra/core/internal/attachments"
	"github.com/countingticks/openvatra/core/internal/event"
)

// UploadForm documents the multipart body of an upload.
type UploadForm struct {
	File   string `json:"file" format:"binary" doc:"the file, at most 20 MB"`
	ChatID string `json:"chatId,omitempty" doc:"the chat it is for; left out = a message not sent yet. Either way it is removed after 24 h unless a sent message uses it"`
	Source string `json:"source,omitempty" enum:"pdf" doc:"pdf: the file is text the client extracted from a PDF, named as the PDF"`
}

type AttachmentPath struct {
	ID string `path:"id"`
}

// AttachmentContent is the input of GET /api/attachments/{id}/content.
type AttachmentContent struct {
	ID    string `path:"id"`
	Thumb string `query:"thumb" doc:"1: an image's thumbnail, at most 512 px on its long side; ignored for text"`
}

// uploadCap is the largest upload body: the file plus room for the multipart framing and the other fields.
const uploadCap = attachments.MaxSize + 1<<20

var (
	errOneFile   = &Error{Status: http.StatusBadRequest, Code: "bad_request", Message: "The upload needs one file in the field file."}
	errBadSource = &Error{Status: http.StatusBadRequest, Code: "bad_request", Message: "source: pdf or nothing"}
)

// attachmentRoutes upload files and read them back. Without a database each one answers 503, instead of not existing.
func attachmentRoutes(files *attachments.Service) []Route {
	ready := func() error {
		if files == nil {
			return event.ErrUnavailable
		}
		return nil
	}
	return []Route{
		Raw(http.MethodPost, "/api/attachments", UI, "uploadAttachment",
			"Upload a file to attach to a message; answers its metadata",
			func(w http.ResponseWriter, r *http.Request) {
				if err := ready(); err != nil {
					writeError(w, r, err)
					return
				}
				a, err := upload(w, r, files)
				if err != nil {
					writeError(w, r, err)
					return
				}
				w.Header().Set("Content-Type", "application/json")
				w.WriteHeader(http.StatusCreated)
				_ = json.NewEncoder(w).Encode(a)
			}).
			WithDoc(reflect.TypeFor[UploadForm](), reflect.TypeFor[event.Attachment](), "").
			WithBody("multipart/form-data").
			WithStatus(http.StatusCreated).
			WithErrors("bad_request", "chat_not_found", "attachment_too_large", "attachment_type", "attachment_empty",
				"attachment_unreadable", "chat_unavailable"),
		JSON(http.MethodGet, "/api/attachments/{id}", UI, "getAttachment", "An attachment's metadata",
			func(ctx context.Context, in AttachmentPath) (event.Attachment, error) {
				if err := ready(); err != nil {
					return event.Attachment{}, err
				}
				return files.Get(ctx, in.ID)
			}).
			WithErrors("attachment_not_found", "chat_unavailable"),
		JSON(http.MethodDelete, "/api/attachments/{id}", UI, "deleteAttachment", "Delete an upload no sent message uses",
			func(ctx context.Context, in AttachmentPath) (NoContent, error) {
				if err := ready(); err != nil {
					return NoContent{}, err
				}
				return NoContent{}, files.Delete(ctx, in.ID)
			}).
			WithErrors("attachment_not_found", "attachment_in_use", "chat_unavailable"),
		Raw(http.MethodGet, "/api/attachments/{id}/content", UI, "getAttachmentContent",
			"An attachment's text as the model reads it, or an image's bytes (thumb=1: its thumbnail)",
			func(w http.ResponseWriter, r *http.Request) {
				if err := ready(); err != nil {
					writeError(w, r, err)
					return
				}
				id := r.PathValue("id")
				a, err := files.Get(r.Context(), id)
				if err != nil {
					writeError(w, r, err)
					return
				}
				w.Header().Set("X-Content-Type-Options", "nosniff")
				if a.Kind == "image" {
					read := files.Image
					if r.URL.Query().Get("thumb") == "1" {
						read = files.Thumbnail
					}
					mime, data, err := read(r.Context(), id)
					if err != nil {
						writeError(w, r, err)
						return
					}
					w.Header().Set("Content-Type", mime)
					_, _ = w.Write(data)
					return
				}
				text, err := files.Text(r.Context(), id)
				if err != nil {
					writeError(w, r, err)
					return
				}
				w.Header().Set("Content-Type", "text/plain; charset=utf-8")
				_, _ = io.WriteString(w, text)
			}).
			WithDoc(reflect.TypeFor[AttachmentContent](), reflect.TypeFor[string](), "text/plain").
			WithErrors("attachment_not_found", "chat_unavailable"),
	}
}

// upload reads one multipart upload, held in memory, and stores it. The body is never logged.
func upload(w http.ResponseWriter, r *http.Request, files *attachments.Service) (event.Attachment, error) {
	r.Body = http.MaxBytesReader(w, r.Body, uploadCap)
	if err := r.ParseMultipartForm(uploadCap); err != nil {
		if r.MultipartForm != nil {
			defer r.MultipartForm.RemoveAll()
		}
		var tooBig *http.MaxBytesError
		if errors.As(err, &tooBig) {
			return event.Attachment{}, attachments.ErrTooLarge
		}
		return event.Attachment{}, errOneFile
	}
	defer r.MultipartForm.RemoveAll()

	parts := r.MultipartForm.File["file"]
	if len(parts) != 1 {
		return event.Attachment{}, errOneFile
	}
	source := r.MultipartForm.Value["source"]
	if len(source) > 1 || (len(source) == 1 && source[0] != "" && source[0] != "pdf") {
		return event.Attachment{}, errBadSource
	}
	chatID := r.MultipartForm.Value["chatId"]
	part := parts[0]
	if part.Size > attachments.MaxSize {
		return event.Attachment{}, attachments.ErrTooLarge
	}
	f, err := part.Open()
	if err != nil {
		return event.Attachment{}, err
	}
	defer f.Close()
	data, err := io.ReadAll(f)
	if err != nil {
		return event.Attachment{}, err
	}
	u := attachments.Upload{Name: part.Filename, Data: data}
	if len(chatID) > 0 {
		u.ChatID = chatID[0]
	}
	if len(source) == 1 {
		u.Source = source[0]
	}
	return files.Put(r.Context(), u)
}
