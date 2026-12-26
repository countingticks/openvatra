package importer

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"log/slog"

	"github.com/countingticks/openvatra/core/internal/chats"
	"github.com/countingticks/openvatra/core/internal/datajob"
	"github.com/countingticks/openvatra/core/internal/event"
	"github.com/countingticks/openvatra/core/internal/run"
	"github.com/countingticks/openvatra/core/internal/store"
)

// Config is what a Service needs.
type Config struct {
	Store  *store.Store
	Logger *slog.Logger // nil = discard
}

// Service writes the conversations of an export as chats.
type Service struct {
	store *store.Store
	log   *slog.Logger
}

// New is a Service over c.Store, which must be writable.
func New(c Config) *Service {
	if c.Logger == nil {
		c.Logger = slog.New(slog.DiscardHandler)
	}
	return &Service{store: c.Store, log: c.Logger}
}

// Import makes a chat of every conversation of the export at path that isn't here yet, each in a transaction of its
// own, so a cancel or a break keeps the ones before it. The result counts them also with an error.
func (s *Service) Import(ctx context.Context, path string, report func(done, total int64)) (datajob.ImportResult, error) {
	var result datajob.ImportResult
	defer func() { // also after a panic: the chats written so far are there
		if result.Imported > 0 {
			_, err := s.store.Log().Append(context.WithoutCancel(ctx), "system", event.ChatsImported{Count: result.Imported})
			if err != nil {
				s.log.Error("tell the window of the imported chats", "err", err)
			}
		}
		s.log.Info("import ended", "imported", result.Imported, "existing", result.Existing,
			"unreadable", result.Unreadable, "empty", result.Empty)
	}()
	err := Read(ctx, path, report, func(c Chat) error {
		if len(c.Turns) == 0 {
			result.Empty++
			return nil
		}
		_, here, err := s.store.Request(ctx, requestID(c, 0))
		if err != nil {
			return err
		}
		if here {
			result.Existing++
			return nil
		}
		if err := s.store.AppendQuiet(ctx, chatEvents(c)); err != nil {
			return err
		}
		result.Imported++
		return nil
	}, func() { result.Unreadable++ })
	if errors.Is(err, ErrDamaged) {
		err = &datajob.Error{Code: "export_damaged", Err: err, Message: "The file breaks off. " + before(result.Imported)}
	}
	return result, err
}

// before says how many chats an import that broke off had written.
func before(imported int) string {
	switch imported {
	case 0:
		return "No chats were imported before that."
	case 1:
		return "1 chat was imported before that."
	}
	return fmt.Sprintf("%d chats were imported before that.", imported)
}

// requestID is the request id of the chat's run of that turn. The first one's is how a later import knows the
// conversation.
func requestID(c Chat, turn int) string {
	id := "import:" + c.Source + ":" + c.ID
	if turn > 0 {
		id = fmt.Sprintf("%s:%d", id, turn+1)
	}
	return id
}

// chatEvents is a new chat with the turns of c, as if they had been asked and answered here at their times.
func chatEvents(c Chat) []store.TimedPayload {
	chatID := store.NewID()
	model := c.Source
	for _, t := range c.Turns {
		if t.Answer != "" {
			model = cmp.Or(t.Model, model)
			break
		}
	}
	var events []store.TimedPayload
	add := func(stream string, at int64, payloads ...event.Payload) {
		for _, p := range payloads {
			events = append(events, store.TimedPayload{Stream: stream, Time: at, Payload: p})
		}
	}

	chat := "chat:" + chatID
	add(chat, c.Created, event.ChatCreated{Model: model, Profile: run.DefaultProfile})
	if title := cutTitle(c.Title); title != "" { // without one the cut first message stands
		add(chat, c.Created, event.ChatTitled{Title: title, Source: "user"})
	}
	add(chat, c.Created, event.DefaultChatOptions())
	last := c.Created
	for i, t := range c.Turns {
		stream, request, answered := "run:"+store.NewID(), requestID(c, i), cmp.Or(t.Model, model)
		add(stream, t.Asked,
			event.RunQueued{ChatID: chatID, Profile: run.DefaultProfile, Model: answered, Origin: "import", RequestID: request},
			event.InputReceived{ChatID: chatID, Text: t.Text, RequestID: request})
		if t.Answer == "" {
			add(stream, t.Asked, event.RunFinished{ChatID: chatID, State: string(run.Stopped)})
			last = t.Asked
			continue
		}
		add(stream, t.Answered,
			event.MessageCompleted{ChatID: chatID, Parts: []event.MessagePart{{Kind: "text", Text: t.Answer}}, Model: answered},
			event.RunFinished{ChatID: chatID, State: string(run.Done)})
		last = t.Answered
	}
	if c.Archived {
		add(chat, max(last, c.Updated), event.ChatArchived{Archived: true})
	}
	return events
}

// cutTitle is title in one line, cut to the longest one a user can type.
func cutTitle(title string) string {
	title = oneLine(title)
	if runes := []rune(title); len(runes) > chats.MaxTitleRunes {
		return oneLine(string(runes[:chats.MaxTitleRunes]))
	}
	return title
}
