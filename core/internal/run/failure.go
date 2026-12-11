package run

import (
	"context"
	"errors"

	"github.com/countingticks/openvatra/core/internal/budget"
	"github.com/countingticks/openvatra/core/internal/event"
	"github.com/countingticks/openvatra/core/internal/provider"
)

// exit ends the worker after a step that ended the run: Close writes nothing, Stop finishes stopped, an error
// finishes failed. Partial text is stored first in the last two cases.
func (e *Engine) exit(w *worker, st State, partial *partialAnswer, err error) {
	e.mu.Lock()
	wrote := e.endLocked(w, st, partial, err)
	e.mu.Unlock()
	if wrote {
		e.PublishContext(context.Background(), st.ChatID)
	}
}

// endLocked finishes the run stopped or failed and forgets the worker; it reports whether it wrote any of the end.
func (e *Engine) endLocked(w *worker, st State, partial *partialAnswer, err error) bool {
	defer e.removeLocked(w)
	if st.ChatID == "" {
		e.log.Error("run could not be read", "run", w.runID, "err", err)
		return false
	}
	switch {
	case w.stopped:
		return e.writeEnd(st, event.RunFinished{ChatID: st.ChatID, State: string(Stopped)}, partial)
	case err != nil:
		runErr := failure(err)
		e.log.Warn("run step failed", "run", st.ID, "chat", st.ChatID, "code", runErr.Code, "err", err)
		return e.writeEnd(st, event.RunFinished{ChatID: st.ChatID, State: string(Failed), Error: runErr}, partial)
	default:
		// Close: the run stays open for Recover.
		return false
	}
}

// writeEnd appends the partial answer, if any, then run.finished, and reports whether either landed. The caller
// holds mu.
func (e *Engine) writeEnd(st State, fin event.RunFinished, partial *partialAnswer) bool {
	ctx := context.Background() // the step context is cancelled by now; these writes must still land
	wrote := false
	if partial != nil {
		if _, err := e.appendCompleted(ctx, st, partial.parts, true, partial.stats); err != nil {
			e.log.Error("run partial answer not stored", "run", st.ID, "err", err)
		} else {
			wrote = true
		}
	}
	if _, err := e.c.Log.Append(ctx, "run:"+st.ID, fin); err != nil {
		e.log.Error("run finish not stored", "run", st.ID, "err", err)
		return wrote
	}
	code := ""
	if fin.Error != nil {
		code = fin.Error.Code
	}
	e.log.Info("run finished", "run", st.ID, "chat", st.ChatID, "state", fin.State, "code", code)
	return true
}

func failure(err error) *event.RunError {
	var load *provider.LoadError
	var refused *provider.RefusedError
	switch {
	case errors.As(err, &refused):
		return &event.RunError{Code: "model_load_failed", Message: refused.Reason}
	case errors.Is(err, provider.ErrUnknownModel):
		return &event.RunError{Code: "model_not_found", Message: "This model is no longer in the models folder."}
	case errors.As(err, &load):
		return &event.RunError{Code: "model_load_failed", Message: "The model failed to load. Check its settings."}
	case errors.Is(err, budget.ErrContextTooSmall):
		return &event.RunError{Code: "context_too_small",
			Message: "This model's context is too small to chat. Pick a larger context in model settings."}
	case errors.Is(err, budget.ErrMessageTooLong):
		return &event.RunError{Code: "message_too_long", Message: "This message is too long for this model."}
	case errors.Is(err, errContextExceeded):
		return &event.RunError{Code: "context_exceeded",
			Message: "This chat is too long for this model, even after summarising."}
	case errors.Is(err, errSummaryFailed):
		return &event.RunError{Code: "summary_failed", Message: "The earlier messages couldn't be summarised."}
	}
	return &event.RunError{Code: "backend_failed", Message: "The model stopped answering."}
}
