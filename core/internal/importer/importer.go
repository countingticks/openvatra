package importer

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"log/slog"

	"github.com/countingticks/openvatra/core/internal/attachments"
	"github.com/countingticks/openvatra/core/internal/chats"
	"github.com/countingticks/openvatra/core/internal/datajob"
	"github.com/countingticks/openvatra/core/internal/event"
	"github.com/countingticks/openvatra/core/internal/run"
	"github.com/countingticks/openvatra/core/internal/store"
)

// Files keeps the texts of the files a chat had attached; *attachments.Service implements it.
type Files interface {
	Put(ctx context.Context, u attachments.Upload) (event.Attachment, error)
	Claim(ctx context.Context, chatID string, ids []string) error
	Delete(ctx context.Context, id string) error
}

// Config is what a Service needs.
type Config struct {
	Store  *store.Store
	Files  Files
	Logger *slog.Logger // nil = discard
}

// Service writes the conversations of an export as chats.
type Service struct {
	store *store.Store
	files Files
	log   *slog.Logger
}

// New is a Service over c.Store, which must be writable, and c.Files.
func New(c Config) *Service {
	if c.Logger == nil {
		c.Logger = slog.New(slog.DiscardHandler)
	}
	return &Service{store: c.Store, files: c.Files, log: c.Logger}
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
		if err := s.write(ctx, c); err != nil {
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

// write stores the chat's files, then the chat in one transaction, then moves the files into its folder. A cancel or a
// failure before the transaction leaves nothing of the chat; files of a core that stopped there are pending uploads,
// which the cleanup removes.
func (s *Service) write(ctx context.Context, c Chat) error {
	var ids []string
	written := false
	defer func() {
		if written {
			return
		}
		for _, id := range ids {
			if err := s.files.Delete(context.WithoutCancel(ctx), id); err != nil {
				s.log.Warn("delete a file of a chat that wasn't imported", "err", err)
			}
		}
	}()
	sent := make([][]event.Attachment, len(c.Turns))
	for i, t := range c.Turns {
		for _, f := range t.Files {
			upload, err := attachments.TextUpload(f.Name, f.Text)
			if err != nil {
				return err
			}
			a, err := s.files.Put(ctx, upload)
			if err != nil {
				return err
			}
			ids, sent[i] = append(ids, a.ID), append(sent[i], a)
		}
	}
	chatID := store.NewID()
	if err := s.store.AppendQuiet(ctx, chatEvents(chatID, c, sent)); err != nil {
		return err
	}
	written = true
	if len(ids) > 0 {
		// The chat is there, so a cancel must not stop the move. A file that can't be moved is still read where it is.
		if err := s.files.Claim(context.WithoutCancel(ctx), chatID, ids); err != nil {
			s.log.Warn("claim the files of an imported chat", "chat", chatID, "err", err)
		}
	}
	return nil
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

// chatEvents is a new chat with the turns of c, as if they had been asked and answered here at their times; files are
// those of each turn.
func chatEvents(chatID string, c Chat, files [][]event.Attachment) []store.TimedPayload {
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
			event.InputReceived{ChatID: chatID, Text: t.Text, Attachments: files[i], RequestID: request})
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
