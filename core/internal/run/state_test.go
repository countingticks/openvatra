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
	with := func(s Status, inbox []string, seq int64) State {
		st := base
		st.Status, st.Inbox, st.LastSeq = s, inbox, seq
		return st
	}
	answered := func(st State) State {
		st.Answers = 1
		return st
	}
	compactQueued := event.RunQueued{ChatID: "c1", Profile: "chat", Model: "m1", Origin: "user", Action: "compact",
		RequestID: "compact:r1"}
	compactCompleted := event.CompactionCompleted{ChatID: "c1", Summary: "s", FirstKeptSeq: 1}
	compact := func(st State, compacted bool) State {
		st.Compact, st.Compacted = true, compacted
		return st
	}

	cases := []struct {
		name   string
		events []event.Payload
		want   State
		action Action
	}{
		{"a queued run with one input asks the model",
			[]event.Payload{queued(), input("hi")}, with(Queued, []string{"hi"}, 2), AskModel},
		{"after its answer it finishes",
			[]event.Payload{queued(), input("hi"), started, completed()}, answered(with(Running, []string{}, 4)), Finish},
		{"an input queued mid-answer is asked after the first answer",
			[]event.Payload{queued(), input("one"), started, input("two"), completed()},
			answered(with(Running, []string{"two"}, 5)), AskModel},
		{"interrupted, stopped, failed and done runs are idle: interrupted",
			[]event.Payload{queued(), input("hi"), started, paused}, with(Interrupted, []string{"hi"}, 4), Idle},
		{"interrupted, stopped, failed and done runs are idle: stopped",
			[]event.Payload{queued(), input("hi"), started, finished("stopped")},
			with(Stopped, []string{"hi"}, 4), Idle},
		{"interrupted, stopped, failed and done runs are idle: failed",
			[]event.Payload{queued(), input("hi"), started, finished("failed")}, with(Failed, []string{"hi"}, 4), Idle},
		{"interrupted, stopped, failed and done runs are idle: done",
			[]event.Payload{queued(), input("hi"), started, completed(), finished("done")},
			answered(with(Done, []string{}, 5)), Idle},
		{"resumed after interrupted asks again for the unanswered input",
			[]event.Payload{queued(), input("hi"), started, paused, resumed}, with(Queued, []string{"hi"}, 5), AskModel},
		{"unknown event types only move LastSeq",
			[]event.Payload{queued(), input("hi"), unknownType{}}, with(Queued, []string{"hi"}, 3), AskModel},
		{"a compact run summarises",
			[]event.Payload{compactQueued}, compact(with(Queued, nil, 1), false), Summarise},
		{"a compact run with an input received too still summarises first",
			[]event.Payload{compactQueued, input("hi")}, compact(with(Queued, []string{"hi"}, 2), false), Summarise},
		{"after its summary a compact run answers the input",
			[]event.Payload{compactQueued, started, input("hi"), compactCompleted},
			compact(with(Running, []string{"hi"}, 4), true), AskModel},
		{"after its summary a compact run with no input finishes",
			[]event.Payload{compactQueued, started, compactCompleted}, compact(with(Running, nil, 3), true), Finish},
		{"a paused compact run is idle",
			[]event.Payload{compactQueued, started, paused}, compact(with(Interrupted, nil, 3), false), Idle},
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
		return State{ID: "r1", ChatID: "c1", Status: Running, Inbox: inbox, Answers: answers, WantTitle: want}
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
