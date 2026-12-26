package api

import (
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"net/http"

	"github.com/countingticks/openvatra/core/internal/attachments"
	"github.com/countingticks/openvatra/core/internal/backup"
	"github.com/countingticks/openvatra/core/internal/catalog"
	"github.com/countingticks/openvatra/core/internal/chats"
	"github.com/countingticks/openvatra/core/internal/config"
	"github.com/countingticks/openvatra/core/internal/datajob"
	"github.com/countingticks/openvatra/core/internal/downloads"
	"github.com/countingticks/openvatra/core/internal/event"
	"github.com/countingticks/openvatra/core/internal/hf"
	"github.com/countingticks/openvatra/core/internal/ocr"
	"github.com/countingticks/openvatra/core/internal/projects"
	"github.com/countingticks/openvatra/core/internal/prompts"
	"github.com/countingticks/openvatra/core/internal/provider"
	"github.com/countingticks/openvatra/core/internal/removal"
	"github.com/countingticks/openvatra/core/internal/run"
	"github.com/countingticks/openvatra/core/internal/search"
	"github.com/countingticks/openvatra/core/internal/store"
)

// Error is an answer other than success. Code is stable (the UI branches on it); Message is one sentence a person
// can read; Extra is added to the body, e.g. {"current": …} on a config conflict.
type Error struct {
	Status  int
	Code    string
	Message string
	Extra   map[string]any
}

func (e *Error) Error() string { return e.Code + ": " + e.Message }

// ErrorBody is the shape of every error on the wire.
type ErrorBody struct {
	Error   string `json:"error"`
	Message string `json:"message"`
	Current any    `json:"current,omitempty" doc:"409 config_conflict only: the section as it is now"`
}

// mapped is one row of the table that turns package errors into answers.
type mapped struct {
	err     error
	status  int
	code    string
	message string // "" = the error's own text
}

var errorTable = []mapped{
	{config.ErrUnknownSection, http.StatusNotFound, "unknown_section", "no such config section"},
	{config.ErrConflict, http.StatusConflict, "config_conflict", "the section changed since it was read"},
	{config.ErrUnavailable, http.StatusServiceUnavailable, "config_unavailable", "config storage is not available"},
	{catalog.ErrUnknown, http.StatusNotFound, "unknown_model", "not a catalog model"},
	{downloads.ErrUnknown, http.StatusNotFound, "unknown_model", "not a catalog model"},
	{removal.ErrUnknownEntry, http.StatusNotFound, "unknown_catalog_entry", ""},
	{removal.ErrOutside, http.StatusConflict, "outside_models_folder", ""},
	{removal.ErrNotInstalled, http.StatusConflict, "not_installed", ""},
	{removal.ErrUnloadTimeout, http.StatusConflict, "unload_timeout", ""},
	{removal.ErrModelBusy, http.StatusConflict, "model_busy", ""},
	// The fixed sentence, not the shell's error it wraps.
	{removal.ErrTrashFailed, http.StatusInternalServerError, "trash_failed", removal.ErrTrashFailed.Error()},
	{catalog.ErrNoFolder, http.StatusConflict, "no_models_folder", "no models folder is set"},
	{downloads.ErrNoFolder, http.StatusConflict, "no_models_folder", "no models folder is set"},
	{downloads.ErrFolder, http.StatusConflict, "models_folder_unwritable", "The models folder can't be written to."},
	{downloads.ErrNoDownload, http.StatusNotFound, "no_download", "there is no such download"},
	{downloads.ErrInstalled, http.StatusConflict, "already_installed", "that model is already installed"},
	{downloads.ErrNoSpace, http.StatusConflict, "not_enough_space", "not enough disk space"},
	{downloads.ErrNotResumable, http.StatusConflict, "not_paused", "only a paused or failed download can be resumed"},
	{downloads.ErrNoPicks, http.StatusServiceUnavailable, "downloads_unavailable", ""},
	{downloads.ErrNotRunning, http.StatusConflict, "not_running", "only a queued or running download can be paused"},
	{provider.ErrUnknownModel, http.StatusNotFound, "model_not_found", "no model with that name in the models folder"},
	{provider.ErrNoEmbeddingModel, http.StatusConflict, "no_embedding_model", "no embedding model has been chosen"},
	{store.ErrNotFound, http.StatusNotFound, "chat_not_found", "no chat with that id"},
	{projects.ErrNotFound, http.StatusNotFound, "project_not_found", "No project with that id."},
	{store.ErrProjectExists, http.StatusConflict, "project_exists", "There is already a project with this name."},
	{projects.ErrBadProject, http.StatusBadRequest, "bad_request", ""},
	{prompts.ErrNotFound, http.StatusNotFound, "prompt_not_found", "No prompt with that name."},
	{prompts.ErrExists, http.StatusConflict, "prompt_exists", "There is already a prompt or persona with this name."},
	{prompts.ErrBadPrompt, http.StatusBadRequest, "bad_prompt", ""},
	{prompts.ErrTrash, http.StatusInternalServerError, "trash_failed", "The prompt couldn't be moved to the Recycle Bin."},
	{attachments.ErrNotFound, http.StatusNotFound, "attachment_not_found", "No attachment with that id."},
	{attachments.ErrInUse, http.StatusConflict, "attachment_in_use", "This file is part of a sent message."},
	{attachments.ErrTooLarge, http.StatusRequestEntityTooLarge, "attachment_too_large",
		"This file is too large to attach (at most 20 MB)."},
	{attachments.ErrTooMuchText, http.StatusRequestEntityTooLarge, "attachment_too_large",
		"This file has too much text to attach (at most 1,000,000 characters)."},
	{attachments.ErrImageTooLarge, http.StatusRequestEntityTooLarge, "attachment_too_large",
		"This image is too large to attach (at most 4,096 pixels on a side)."},
	{attachments.ErrType, http.StatusUnsupportedMediaType, "attachment_type", "This file type can't be attached."},
	{attachments.ErrEmpty, http.StatusUnprocessableEntity, "attachment_empty", "No text found in this file."},
	{attachments.ErrUnreadable, http.StatusUnprocessableEntity, "attachment_unreadable", "This file couldn't be read."},
	{attachments.ErrProjectImage, http.StatusUnsupportedMediaType, "attachment_type", "Images can't be added to a project."},
	{attachments.ErrProjectFull, http.StatusConflict, "project_full", "A project can have at most 50 files."},
	{attachments.ErrProjectTooMuch, http.StatusConflict, "project_full",
		"There isn't enough room left in this project for this file's text."},
	{attachments.ErrProjectFileNamed, http.StatusConflict, "project_file_exists",
		"This project already has a file with this name. Remove it first."},
	{attachments.ErrSourceMissing, http.StatusNotFound, "source_missing", "The file isn't where it was."},
	{attachments.ErrSourceChanged, http.StatusConflict, "source_changed", "The file was changed."},
	{attachments.ErrSourceTooLarge, http.StatusRequestEntityTooLarge, "attachment_too_large",
		"This file is too large to open."},
	{ocr.ErrUnavailable, http.StatusUnprocessableEntity, "ocr_unavailable",
		"Install a Windows language with text recognition."},
	{ocr.ErrFailed, http.StatusInternalServerError, "ocr_failed", "The text of this file couldn't be read."},
	{ocr.ErrImage, http.StatusUnprocessableEntity, "attachment_unreadable", "This file couldn't be read."},
	{run.ErrBadInput, http.StatusBadRequest, "bad_request",
		"the request id is required; the text 1 to 200,000 characters (optional with replace); quotes each 1 to 4,000 with a reply of at most 4,000; at most 10 attachments, each once; the text may be blank when a quote has a reply or there are attachments; replace and replaceFrom not together; a title 1 to 200; a chat not both pinned and archived"},
	{run.ErrBadTemporary, http.StatusBadRequest, "bad_request", "only a new chat outside a project can be temporary"},
	{run.ErrRunNotFound, http.StatusNotFound, "run_not_found", "no run with that id"},
	{run.ErrChatBusy, http.StatusConflict, "chat_busy", "the chat is answering; stop it first"},
	{run.ErrNotInterrupted, http.StatusConflict, "run_not_interrupted", "only a run a restart cut off can be resumed"},
	{run.ErrNothingToCompact, http.StatusConflict, "nothing_to_compact", "Nothing to summarise yet."},
	{run.ErrCompactPending, http.StatusConflict, "compact_pending", "Already summarising."},
	{run.ErrBadFocus, http.StatusBadRequest, "bad_request", "focus: at most 1,000 characters"},
	{run.ErrNoVision, http.StatusConflict, "model_no_vision", "This model can't see images."},
	{chats.ErrBadOptions, http.StatusBadRequest, "bad_request",
		""},
	{chats.ErrBadBranch, http.StatusBadRequest, "bad_request", "seq must be a finished answer of this chat"},
	{chats.ErrKeepFirst, http.StatusBadRequest, "bad_request", "keep the chat first"},
	{chats.ErrOnlyKeep, http.StatusBadRequest, "bad_request", "temporary can only be false: it keeps the chat"},
	{chats.ErrNoProject, http.StatusNotFound, "project_not_found", "No project with that id."},
	{chats.ErrNoChatModel, http.StatusConflict, "no_chat_model", "no chat model is installed"},
	{store.ErrReadOnly, http.StatusServiceUnavailable, "chat_unavailable", "chat storage is not available"},
	{event.ErrUnavailable, http.StatusServiceUnavailable, "chat_unavailable", "chat storage is not available"},
	{datajob.ErrBusy, http.StatusConflict, "data_busy", "Another backup, restore or import is running."},
	{datajob.ErrSealed, http.StatusConflict, "restore_pending", "Restarting to restore a backup."},
	{backup.ErrNothingStaged, http.StatusConflict, "nothing_staged", "There is no checked backup to restore."},
	{backup.ErrNothingToUndo, http.StatusConflict, "nothing_to_undo", "There is no restore to undo."},
	{hf.ErrBadQuery, http.StatusBadRequest, "bad_request", ""},
	{hf.ErrBadSort, http.StatusBadRequest, "bad_request", ""},
	{hf.ErrBadPage, http.StatusBadRequest, "bad_request", ""},
	{hf.ErrUnreachable, http.StatusBadGateway, "hf_unreachable", "Hugging Face couldn't be reached"},
	{hf.ErrBadAnswer, http.StatusBadGateway, "hf_bad_answer", ""},
	{hf.ErrRepoNotFound, http.StatusNotFound, "hf_repo_not_found", ""},
	{hf.ErrGated, http.StatusForbidden, "hf_gated", ""},
	{hf.ErrTokenRefused, http.StatusUnauthorized, "hf_token_refused", ""},
	{hf.ErrRateLimited, http.StatusTooManyRequests, "hf_rate_limited", ""},
	{hf.ErrBadToken, http.StatusBadRequest, "invalid_key", "The token must be 1 to 200 printable characters."},
	{search.ErrBadKey, http.StatusBadRequest, "invalid_key", "The key must be 1 to 200 printable characters."},
	{search.ErrKeyProvider, http.StatusBadRequest, "invalid_request", "This search provider takes no key."},
	{catalog.ErrUnreachable, http.StatusBadGateway, "catalog_unreachable",
		"Couldn't reach the suggestions list. Check the connection and try again."},
	{catalog.ErrBadSignature, http.StatusBadGateway, "catalog_bad_signature",
		"The new suggestions list isn't signed by OpenVatra, so it wasn't used."},
	{catalog.ErrBadFile, http.StatusBadGateway, "catalog_bad_file",
		"This version of OpenVatra can't read the new suggestions list."},
}

// toError turns any error into the answer the client gets; an error with no mapping is 500 internal.
func toError(err error) *Error {
	var e *Error
	if errors.As(err, &e) {
		return e
	}
	var invalid *config.InvalidError
	if errors.As(err, &invalid) {
		return &Error{Status: http.StatusBadRequest, Code: "invalid_config", Message: invalid.Message}
	}
	for _, m := range errorTable {
		if errors.Is(err, m.err) {
			msg := m.message
			if msg == "" {
				msg = err.Error()
			}
			return &Error{Status: m.status, Code: m.code, Message: msg}
		}
	}
	return &Error{Status: http.StatusInternalServerError, Code: "internal", Message: "core hit an unexpected error"}
}

// writeError is the one error path. When the client has gone (its request's context is done) nobody is listening,
// so nothing is written.
func writeError(w http.ResponseWriter, r *http.Request, err error) {
	if r.Context().Err() != nil {
		return
	}
	e := toError(err)
	if e.Code == "internal" {
		info := requestInfoFrom(r)
		info.logger.Error("request failed", "op", info.op, "err", err)
	}
	body := make(map[string]any, 2+len(e.Extra))
	for k, v := range e.Extra {
		body[k] = v
	}
	body["error"], body["message"] = e.Code, e.Message
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(e.Status)
	_ = json.NewEncoder(w).Encode(body)
}

// requestInfo is what newMux puts in each request's context for the error path.
type requestInfo struct {
	logger *slog.Logger
	op     string
}

type requestInfoKey struct{}

var discard = slog.New(slog.NewTextHandler(io.Discard, nil))

func requestInfoFrom(r *http.Request) requestInfo {
	if info, ok := r.Context().Value(requestInfoKey{}).(requestInfo); ok {
		return info
	}
	return requestInfo{logger: discard}
}
