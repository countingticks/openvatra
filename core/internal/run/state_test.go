package run

import (
	"reflect"
	"testing"
	"time"

	"github.com/countingticks/openvatra/core/internal/event"
	"github.com/countingticks/openvatra/core/internal/profile"
)

const stream = "run:r1"

func queued() event.Payload {
	return event.RunQueued{ChatID: "c1", Profile: "chat", Model: "m1", Origin: "user", RequestID: "q1"}
}
func input(text string) event.Payload {
	return event.InputReceived{ChatID: "c1", Text: text, RequestID: text}
}
func completed() event.Payload {
	return event.MessageCompleted{ChatID: "c1", Parts: []event.MessagePart{{Kind: "text", Text: "a"}}, Model: "m1"}
}
func finished(state string) event.Payload { return event.RunFinished{ChatID: "c1", State: state} }

type unknownType struct{}

func (unknownType) EventType() event.Type {
	return event.Type{Name: "tool.call", V: 1, Class: event.Durable}
}

func TestFoldAndNext(t *testing.T) {
	chat, _ := profile.Builtin().Get("chat")
	started := event.RunStarted{ChatID: "c1"}
	paused := event.RunPaused{ChatID: "c1", Reason: "interrupted"}
	resumed := event.RunResumed{ChatID: "c1"}
	base := State{ID: "r1", ChatID: "c1", Profile: "chat", Model: "m1"}
	with := func(s Status, inbox []InboxItem, seq int64) State {
		st := base
		st.Status, st.Inbox, st.LastSeq = s, inbox, seq
		return st
	}
	answered := func(st State) State {
		st.Answers = 1
		return st
	}
	failedWith := func(st State, err *event.RunError) State {
		st.Failure = err
		return st
	}
	in := func(seq int64) InboxItem { return InboxItem{Kind: InputItem, Seq: seq} }
	cm := func(seq int64) InboxItem { return InboxItem{Kind: CompactItem, Seq: seq} }
	items := func(it ...InboxItem) []InboxItem { return it }
	compactQueued := event.RunQueued{ChatID: "c1", Profile: "chat", Model: "m1", Origin: "user", Action: "compact",
		RequestID: "compact:r1"}
	requested := event.CompactRequested{ChatID: "c1"}
	compacted := func(requestSeq int64) event.Payload {
		return event.CompactionCompleted{ChatID: "c1", Summary: "s", FirstKeptSeq: 1, RequestSeq: requestSeq}
	}
	boom := event.RunError{Code: "summary_failed", Message: "The earlier messages couldn't be summarised."}
	compactFailed := func(requestSeq int64) event.Payload {
		return event.CompactionFailed{ChatID: "c1", RequestSeq: requestSeq, Error: boom}
	}
	skipped := func(requestSeq int64) event.Payload {
		return event.CompactionSkipped{ChatID: "c1", RequestSeq: requestSeq}
	}

	cases := []struct {
		name   string
		events []event.Payload
		want   State
		action Action
	}{
		{"a queued run with one input asks the model",
			[]event.Payload{queued(), input("hi")}, with(Queued, items(in(2)), 2), AskModel},
		{"after its answer it finishes",
			[]event.Payload{queued(), input("hi"), started, completed()}, answered(with(Running, nil, 4)), Finish},
		{"an input queued mid-answer is asked after the first answer",
			[]event.Payload{queued(), input("one"), started, input("two"), completed()},
			answered(with(Running, items(in(4)), 5)), AskModel},
		{"interrupted, stopped, failed and done runs are idle: interrupted",
			[]event.Payload{queued(), input("hi"), started, paused}, with(Interrupted, items(in(2)), 4), Idle},
		{"interrupted, stopped, failed and done runs are idle: stopped",
			[]event.Payload{queued(), input("hi"), started, finished("stopped")},
			with(Stopped, items(in(2)), 4), Idle},
		{"interrupted, stopped, failed and done runs are idle: failed",
			[]event.Payload{queued(), input("hi"), started, finished("failed")}, with(Failed, items(in(2)), 4), Idle},
		{"interrupted, stopped, failed and done runs are idle: done",
			[]event.Payload{queued(), input("hi"), started, completed(), finished("done")},
			answered(with(Done, nil, 5)), Idle},
		{"resumed after interrupted asks again for the unanswered input",
			[]event.Payload{queued(), input("hi"), started, paused, resumed}, with(Queued, items(in(2)), 5), AskModel},
		{"unknown event types only move LastSeq",
			[]event.Payload{queued(), input("hi"), unknownType{}}, with(Queued, items(in(2)), 3), AskModel},
		{"a compact run summarises",
			[]event.Payload{compactQueued, requested}, with(Queued, items(cm(2)), 2), Summarise},
		{"a compact run with an input received too still summarises first",
			[]event.Payload{compactQueued, requested, input("hi")}, with(Queued, items(cm(2), in(3)), 3), Summarise},
		{"after its summary a compact run answers the input",
			[]event.Payload{compactQueued, requested, started, input("hi"), compacted(2)},
			with(Running, items(in(4)), 5), AskModel},
		{"an old compact run without a request finishes",
			[]event.Payload{compactQueued, started}, with(Running, nil, 2), Finish},
		{"a compact request behind an input: the input is asked first",
			[]event.Payload{queued(), input("hi"), started, requested},
			with(Running, items(in(2), cm(4)), 4), AskModel},
		{"a compact request behind an input: after the answer it summarises",
			[]event.Payload{queued(), input("hi"), started, requested, completed()},
			answered(with(Running, items(cm(4)), 5)), Summarise},
		{"compaction.completed with the head's requestSeq pops it and the run finishes",
			[]event.Payload{compactQueued, requested, started, compacted(2)}, with(Running, nil, 4), Finish},
		{"compaction.completed with requestSeq 0 while an input is at the head pops nothing",
			[]event.Payload{queued(), input("hi"), started, compacted(0)}, with(Running, items(in(2)), 4), AskModel},
		{"compaction.completed with another request's seq pops nothing",
			[]event.Payload{compactQueued, requested, started, compacted(9)}, with(Running, items(cm(2)), 4), Summarise},
		{"compaction.failed pops the head and sets Failure",
			[]event.Payload{compactQueued, requested, started, input("hi"), compactFailed(2)},
			failedWith(with(Running, items(in(4)), 5), &boom), AskModel},
		{"a later message.completed clears the failure",
			[]event.Payload{compactQueued, requested, started, input("hi"), compactFailed(2), completed()},
			answered(with(Running, nil, 6)), Finish},
		{"compaction.skipped pops the head and leaves Failure nil",
			[]event.Payload{compactQueued, requested, started, skipped(2)}, with(Running, nil, 4), Finish},
		{"an interrupted run with a compact head is idle",
			[]event.Payload{compactQueued, requested, started, paused}, with(Interrupted, items(cm(2)), 4), Idle},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			var s State
			for i, p := range tc.events {
				e := event.New(stream, p, time.Unix(0, 0))
				e.Seq = int64(i + 1)
				s = Fold(s, e)
			}
			if len(s.Inbox) == 0 && len(tc.want.Inbox) == 0 {
				s.Inbox, tc.want.Inbox = nil, nil
			}
			if !reflect.DeepEqual(s, tc.want) {
				t.Fatalf("state = %+v, want %+v", s, tc.want)
			}
			if got := Next(s, chat); got != tc.action {
				t.Fatalf("Next = %d, want %d", got, tc.action)
			}
		})
	}
}

func TestNextTitle(t *testing.T) {
	chat, _ := profile.Builtin().Get("chat")
	noTitle := chat
	noTitle.Title = false
	running := func(answers int, want bool, inbox ...string) State {
		var items []InboxItem
		for i := range inbox {
			items = append(items, InboxItem{Kind: InputItem, Seq: int64(i + 1)})
		}
		return State{ID: "r1", ChatID: "c1", Status: Running, Inbox: items, Answers: answers, WantTitle: want}
	}
	cases := []struct {
		name string
		s    State
		p    profile.Profile
		want Action
	}{
		{"a wanted title after one answer comes first", running(1, true), chat, Title},
		{"a wanted title comes before an input waiting", running(1, true, "two"), chat, Title},
		{"no title before the first answer", running(0, true, "one"), chat, AskModel},
		{"not wanted: the input waiting is asked", running(1, false, "two"), chat, AskModel},
		{"not wanted: the run finishes", running(1, false), chat, Finish},
		{"a profile without Title finishes", running(1, true), noTitle, Finish},
		{"a stopped run is idle", State{Status: Stopped, Answers: 1, WantTitle: true}, chat, Idle},
		{"an interrupted run is idle", State{Status: Interrupted, Answers: 1, WantTitle: true}, chat, Idle},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := Next(tc.s, tc.p); got != tc.want {
				t.Fatalf("Next = %d, want %d", got, tc.want)
			}
		})
	}
}
