package main

import (
	"context"
	"log/slog"
	"time"
)

type attachmentCleaner interface {
	CleanPending(ctx context.Context) error
}

// cleanAttachments removes abandoned uploads at once and then every `every` until ctx ends. A failed cleanup is
// logged and tried again next time.
func cleanAttachments(ctx context.Context, c attachmentCleaner, every time.Duration, logger *slog.Logger) {
	ticker := time.NewTicker(every)
	defer ticker.Stop()
	for {
		if err := c.CleanPending(ctx); err != nil {
			logger.Error("clean attachments", "err", err)
		}
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
		}
		if ctx.Err() != nil { // both were ready and select picked the tick
			return
		}
	}
}

type replacedCleaner interface {
	Clean(ctx context.Context) (changed bool, err error)
}

// cleanReplaced deletes the data that a restore replaced once its time is over, at once and then every `every` until
// ctx ends, and calls changed when that takes the Undo away. A failed cleanup is tried again next time.
func cleanReplaced(ctx context.Context, c replacedCleaner, changed func(), every time.Duration, logger *slog.Logger) {
	ticker := time.NewTicker(every)
	defer ticker.Stop()
	for {
		gone, err := c.Clean(ctx)
		if err != nil {
			logger.Warn("delete the data that a restore replaced", "err", err)
		}
		if gone {
			changed()
		}
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
		}
		if ctx.Err() != nil { // both were ready and select picked the tick
			return
		}
	}
}

// systemRetention is how long system events are kept; other streams are never trimmed.
const systemRetention = 30 * 24 * time.Hour

type systemTrimmer interface {
	TrimSystem(ctx context.Context, before time.Time) (int64, error)
}

// trimSystemEvents trims old system events at once and then every `every` until ctx ends. A failed trim is logged
// and tried again next time.
func trimSystemEvents(ctx context.Context, t systemTrimmer, every time.Duration, now func() time.Time, logger *slog.Logger) {
	ticker := time.NewTicker(every)
	defer ticker.Stop()
	for {
		n, err := t.TrimSystem(ctx, now().Add(-systemRetention))
		switch {
		case err != nil:
			logger.Error("trim system events", "err", err)
		case n > 0:
			logger.Info("trimmed old system events", "count", n)
		}
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
		}
		if ctx.Err() != nil { // both were ready and select picked the tick
			return
		}
	}
}
