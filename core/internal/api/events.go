package api

import (
	"encoding/json"
	"fmt"
	"net/http"
	"reflect"
	"strconv"
	"strings"
	"time"
	"unicode"

	"github.com/countingticks/openvatra/core/internal/api/openapi"
	"github.com/countingticks/openvatra/core/internal/datajob"
	"github.com/countingticks/openvatra/core/internal/event"
	"github.com/countingticks/openvatra/core/internal/feed"
)

// Hello is the first frame of the event stream.
type Hello struct {
	Log   string `json:"log"`
	Head  int64  `json:"head"`
	Reset bool   `json:"reset"`
}

// EventsQuery documents the stream's query; eventsHandler parses the query itself.
type EventsQuery struct {
	After  *int64 `query:"after"`
	Stream string `query:"stream"`
	Log    string `query:"log"`
}

type eventDoc struct {
	Type event.Type
	Data reflect.Type // the schema of the envelope's data
}

var eventDocs = []eventDoc{
	{event.ConfigChanged{}.EventType(), reflect.TypeFor[event.ConfigChanged]()},
	{event.ModelState{}.EventType(), reflect.TypeFor[feed.StateBody]()},
	{event.DownloadProgress{}.EventType(), reflect.TypeFor[feed.DownloadsBody]()},
	{event.ChatCreated{}.EventType(), reflect.TypeFor[event.ChatCreated]()},
	{event.ChatTitled{}.EventType(), reflect.TypeFor[event.ChatTitled]()},
	{event.ChatModel{}.EventType(), reflect.TypeFor[event.ChatModel]()},
	{event.ChatOptions{}.EventType(), reflect.TypeFor[event.ChatOptions]()},
	{event.ChatBranched{}.EventType(), reflect.TypeFor[event.ChatBranched]()},
	{event.TurnRetracted{}.EventType(), reflect.TypeFor[event.TurnRetracted]()},
	{event.ChatDeleted{}.EventType(), reflect.TypeFor[event.ChatDeleted]()},
	{event.ChatPinned{}.EventType(), reflect.TypeFor[event.ChatPinned]()},
	{event.ChatArchived{}.EventType(), reflect.TypeFor[event.ChatArchived]()},
	{event.ChatProject{}.EventType(), reflect.TypeFor[event.ChatProject]()},
	{event.ChatTemporary{}.EventType(), reflect.TypeFor[event.ChatTemporary]()},
	{event.ChatsImported{}.EventType(), reflect.TypeFor[event.ChatsImported]()},
	{event.ProjectCreated{}.EventType(), reflect.TypeFor[event.ProjectCreated]()},
	{event.ProjectUpdated{}.EventType(), reflect.TypeFor[event.ProjectUpdated]()},
	{event.ProjectDeleted{}.EventType(), reflect.TypeFor[event.ProjectDeleted]()},
	{event.ChatContext{}.EventType(), reflect.TypeFor[ChatContextBody]()},
	{event.RunQueued{}.EventType(), reflect.TypeFor[event.RunQueued]()},
	{event.InputReceived{}.EventType(), reflect.TypeFor[event.InputReceived]()},
	{event.RunStarted{}.EventType(), reflect.TypeFor[event.RunStarted]()},
	{event.RunPaused{}.EventType(), reflect.TypeFor[event.RunPaused]()},
	{event.RunResumed{}.EventType(), reflect.TypeFor[event.RunResumed]()},
	{event.RunFinished{}.EventType(), reflect.TypeFor[event.RunFinished]()},
	{event.MessageDelta{}.EventType(), reflect.TypeFor[event.MessageDelta]()},
	{event.ReasoningDelta{}.EventType(), reflect.TypeFor[event.ReasoningDelta]()},
	{event.PromptProgress{}.EventType(), reflect.TypeFor[event.PromptProgress]()},
	{event.MessagePartial{}.EventType(), reflect.TypeFor[event.MessagePartial]()},
	{event.MessageCompleted{}.EventType(), reflect.TypeFor[event.MessageCompleted]()},
	{event.AnswerLinked{}.EventType(), reflect.TypeFor[event.AnswerLinked]()},
	{event.CompactionCompleted{}.EventType(), reflect.TypeFor[event.CompactionCompleted]()},
	{event.CompactionStarted{}.EventType(), reflect.TypeFor[event.CompactionStarted]()},
	{event.CompactRequested{}.EventType(), reflect.TypeFor[event.CompactRequested]()},
	{event.CompactionFailed{}.EventType(), reflect.TypeFor[event.CompactionFailed]()},
	{event.CompactionSkipped{}.EventType(), reflect.TypeFor[event.CompactionSkipped]()},
	{event.SearchCompleted{}.EventType(), reflect.TypeFor[event.SearchCompleted]()},
	{event.SearchFailed{}.EventType(), reflect.TypeFor[event.SearchFailed]()},
	{event.SearchProgress{}.EventType(), reflect.TypeFor[event.SearchProgress]()},
	{event.SchedState{}.EventType(), reflect.TypeFor[event.SchedState]()},
	{event.CatalogUpdated{}.EventType(), reflect.TypeFor[event.CatalogUpdated]()},
	{event.AttachmentIndexing{}.EventType(), reflect.TypeFor[event.AttachmentIndexing]()},
	{event.DataChanged{}.EventType(), reflect.TypeFor[datajob.DataBody]()},
}

// eventStreamSchema is the schema of one stream frame's data: the hello, or an event of any type.
func eventStreamSchema(r *openapi.Reflector) *openapi.Schema {
	var envelopes []*openapi.Schema
	for _, d := range eventDocs {
		var name strings.Builder
		for _, part := range strings.Split(d.Type.Name, ".") {
			name.WriteString(string(unicode.ToUpper(rune(part[0]))) + part[1:])
		}
		name.WriteString("Event")
		envelopes = append(envelopes, r.Define(name.String(), &openapi.Schema{
			Type: "object",
			Properties: map[string]*openapi.Schema{
				"seq":    {Type: "integer", Description: "durable events only"},
				"time":   {Type: "integer"},
				"stream": {Type: "string"},
				"type":   {Type: "string", Enum: []string{d.Type.Name}},
				"v":      {Type: "integer"},
				"data":   r.Schema(d.Data),
			},
			Required: []string{"time", "stream", "type", "v", "data"},
		}))
	}
	ev := r.Define("Event", &openapi.Schema{OneOf: envelopes})
	return &openapi.Schema{OneOf: []*openapi.Schema{r.Schema(reflect.TypeFor[Hello]()), ev}}
}

// keepaliveInterval is how often an idle stream sends a comment line, so proxies and clients see it is alive.
const keepaliveInterval = 15 * time.Second

// catchUpPage is how many stored events one Read returns while a client catches up from its bookmark.
const catchUpPage = 500

// maxCatchUp is how far behind a bookmark may be. After an import a window would get every imported message as an event
// of its own; further behind than this it reads everything again instead, as for another log.
const maxCatchUp = 5000

// eventsHandler streams the event log as Server-Sent Events: a hello frame, the stored events after the client's
// bookmark, the retained values, the answers streaming now (partials; nil = none), then everything published live.
// Only hello has an "event:" line; every log event is a default message whose data is the envelope, with
// "id: <seq>" when it is durable.
func eventsHandler(log event.Log, partials func(event.Filter) []event.Event, keepalive time.Duration) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		q := r.URL.Query()
		hasAfter := q.Has("after")
		var after int64
		if hasAfter {
			n, err := strconv.ParseInt(q.Get("after"), 10, 64)
			if err != nil || n < 0 {
				writeError(w, r, &Error{Status: http.StatusBadRequest, Code: "invalid_after", Message: "after must be an integer of 0 or more"})
				return
			}
			after = n
		}
		filter, err := event.ParseFilter(q.Get("stream"))
		if err != nil {
			writeError(w, r, &Error{Status: http.StatusBadRequest, Code: "invalid_filter", Message: err.Error()})
			return
		}
		logID := q.Get("log")

		flusher, ok := w.(http.Flusher)
		if !ok {
			writeError(w, r, &Error{Status: http.StatusInternalServerError, Code: "no_streaming", Message: "streaming is not supported"})
			return
		}
		// Subscribe before Info: an event appended in between is then both at or below head and in the channel,
		// and the dedupe below drops it, instead of being in neither.
		retained, events, cancel := log.Subscribe(filter)
		defer cancel()
		ctx := r.Context()
		info, err := log.Info(ctx)
		if err != nil {
			writeError(w, r, &Error{Status: http.StatusInternalServerError, Code: "event_log_failed", Message: "could not read the event log"})
			return
		}

		w.Header().Set("Content-Type", "text/event-stream")
		w.Header().Set("Cache-Control", "no-cache")
		w.WriteHeader(http.StatusOK)

		// writeFrame writes without flushing, so the live loop can send the events waiting in one flush.
		writeFrame := func(frame string, flush bool) bool {
			if _, err := fmt.Fprint(w, frame); err != nil {
				return false
			}
			if flush {
				flusher.Flush()
			}
			return true
		}
		write := func(frame string) bool { return writeFrame(frame, true) }
		writeEventFlush := func(e event.Event, flush bool) bool {
			data, err := json.Marshal(e) // one line: Data was marshalled by encoding/json and is compacted again
			if err != nil {
				return false
			}
			if e.Seq > 0 {
				return writeFrame(fmt.Sprintf("id: %d\ndata: %s\n\n", e.Seq, data), flush)
			}
			return writeFrame(fmt.Sprintf("data: %s\n\n", data), flush)
		}
		writeEvent := func(e event.Event) bool { return writeEventFlush(e, true) }

		reset := (logID != "" && logID != info.ID) || (hasAfter && (after > info.Head || info.Head-after > maxCatchUp))
		hello, _ := json.Marshal(Hello{info.ID, info.Head, reset})
		if !write(fmt.Sprintf("event: hello\ndata: %s\n\n", hello)) {
			return
		}

		// last is the dedupe mark: a durable event at or below it was already sent, or lies before the bookmark the
		// client starts from.
		last := info.Head
		if hasAfter && !reset {
			cursor := after
			for {
				page, err := log.Read(ctx, cursor, filter, catchUpPage)
				if err != nil {
					return // the client reconnects with its bookmark
				}
				for _, e := range page {
					if !writeEvent(e) {
						return
					}
					cursor = e.Seq
				}
				if len(page) < catchUpPage {
					break
				}
			}
			last = cursor
		}

		for _, e := range retained {
			if !writeEvent(e) {
				return
			}
		}
		// After the subscription: a delta the partial does not hold is in the channel with a higher n, and the
		// client drops the ones at or below the partial's.
		if partials != nil {
			for _, e := range partials(filter) {
				if !writeEvent(e) {
					return
				}
			}
		}

		// send writes e unflushed unless the dedupe drops it; wrote reports whether it wrote anything.
		send := func(e event.Event) (wrote, ok bool) {
			if e.Seq > 0 {
				if e.Seq <= last {
					return false, true
				}
				last = e.Seq
			}
			return true, writeEventFlush(e, false)
		}

		ticker := time.NewTicker(keepalive)
		defer ticker.Stop()
		for {
			select {
			case e, ok := <-events:
				if !ok {
					return // fell behind: the client reconnects with its bookmark
				}
				// The events already waiting go out with this one in a single flush: fewer, larger frames.
				pending := false
				for i, waiting := 0, len(events); ; i++ {
					wrote, ok := send(e)
					if !ok {
						return
					}
					pending = pending || wrote
					if i == waiting {
						break
					}
					if e, ok = <-events; !ok {
						return
					}
				}
				if pending {
					flusher.Flush()
				}
			case <-ticker.C:
				if !write(": keepalive\n\n") {
					return
				}
			case <-ctx.Done():
				return
			}
		}
	}
}
