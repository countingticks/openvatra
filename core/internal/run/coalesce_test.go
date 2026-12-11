package run

import (
	"fmt"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/countingticks/openvatra/core/internal/event"
	"github.com/countingticks/openvatra/core/internal/provider/providertest"
)

// streamed is what waitFor has read on runID's stream, as lines: each delta with its text and n, each completed
// message with its parts, and run.finished with its state.
func (f *fixture) streamed(runID string) []string {
	f.t.Helper()
	var out []string
	for _, e := range f.seen {
		if e.Stream != "run:"+runID {
			continue
		}
		switch e.Type {
		case "message.delta":
			d := decodeAs[event.MessageDelta](f.t, e)
			out = append(out, fmt.Sprintf("message %s %d", d.Text, d.N))
		case "reasoning.delta":
			d := decodeAs[event.ReasoningDelta](f.t, e)
			out = append(out, fmt.Sprintf("reasoning %s %d", d.Text, d.N))
		case "message.completed":
			c := decodeAs[event.MessageCompleted](f.t, e)
			var parts []string
			for _, p := range c.Parts {
				parts = append(parts, p.Kind+":"+p.Text)
			}
			out = append(out, fmt.Sprintf("completed partial=%t %s", c.Partial, strings.Join(parts, " ")))
		case "run.finished":
			out = append(out, "finished "+decodeAs[event.RunFinished](f.t, e).State)
		}
	}
	return out
}

// waitArmed reads one armed timer's duration, for at most 5 s.
func (m *manualTimers) waitArmed(t *testing.T) time.Duration {
	t.Helper()
	select {
	case d := <-m.armed:
		return d
	case <-time.After(5 * time.Second):
		t.Fatal("no delta timer was armed")
		return 0
	}
}

func TestDeltaCoalescing(t *testing.T) {
	t.Run("first reasoning and first text token go out at once, the rest of a burst waits for the end", func(t *testing.T) {
		f := newFixture(t)
		f.useManualTimers(providertest.Turn{Reasoning: []string{"r1", "r2"}, Text: []string{"a", "b", "c"}})
		ref := f.send("hi", "req-1")
		f.finished(ref.RunID)
		want := []string{"reasoning r1 1", "reasoning r2 2", "message a 3", "message bc 4",
			"completed partial=false reasoning:r1r2 text:abc", "finished done"}
		if got := f.streamed(ref.RunID); !slices.Equal(got, want) {
			t.Fatalf("streamed %q, want %q", got, want)
		}
	})

	t.Run("waiting text is published when the timer fires", func(t *testing.T) {
		f := newFixture(t)
		m := f.useManualTimers(providertest.Turn{Text: []string{"a", "b"}, Hang: true})
		ref := f.send("hi", "req-1")
		if d := decodeAs[event.MessageDelta](t, f.waitFor("message.delta", ref.RunID)); d.Text != "a" || d.N != 1 {
			t.Fatalf("first delta %+v", d)
		}
		if d := m.waitArmed(t); d != 30*time.Millisecond {
			t.Fatalf("armed for %v", d)
		}
		m.fire()
		if d := decodeAs[event.MessageDelta](t, f.waitFor("message.delta", ref.RunID)); d.Text != "b" || d.N != 2 {
			t.Fatalf("fired delta %+v", d)
		}
		if err := f.eng.Stop(bg, ref.RunID); err != nil {
			t.Fatal(err)
		}
	})

	t.Run("a burst while the timer is armed arms it once", func(t *testing.T) {
		f := newFixture(t)
		m := f.useManualTimers(providertest.Turn{Text: []string{"a", "b", "c", "d"}})
		ref := f.send("hi", "req-1")
		f.waitFor("message.completed", ref.RunID)
		if n := len(m.armed); n != 1 {
			t.Fatalf("armed %d times", n)
		}
	})

	t.Run("Partials publishes the waiting text at the partial's n", func(t *testing.T) {
		f := newFixture(t)
		m := f.useManualTimers(providertest.Turn{Reasoning: []string{"hm"}, Text: []string{"ab", "cd"}, Hang: true})
		ref := f.send("hi", "req-1")
		f.waitFor("message.delta", ref.RunID)
		m.waitArmed(t)
		parts := f.eng.Partials(event.Filter{})
		if len(parts) != 1 {
			t.Fatalf("partials %+v", parts)
		}
		if p := decodeAs[event.MessagePartial](t, parts[0]); p.Text != "abcd" || p.Reasoning != "hm" || p.N != 3 {
			t.Fatalf("partial %+v", p)
		}
		if d := decodeAs[event.MessageDelta](t, f.waitFor("message.delta", ref.RunID)); d.Text != "cd" || d.N != 3 {
			t.Fatalf("flushed delta %+v", d)
		}
		var included strings.Builder
		for _, e := range f.seenOf("message.delta", ref.RunID) {
			if d := decodeAs[event.MessageDelta](t, e); d.N <= 3 {
				included.WriteString(d.Text)
			}
		}
		if included.String() != "abcd" {
			t.Fatalf("deltas up to n 3 make %q", included.String())
		}
		if err := f.eng.Stop(bg, ref.RunID); err != nil {
			t.Fatal(err)
		}
	})

	t.Run("a stop publishes waiting reasoning before run.finished and stores no partial", func(t *testing.T) {
		f := newFixture(t)
		m := f.useManualTimers(providertest.Turn{Reasoning: []string{"r1", "r2"}, Hang: true})
		ref := f.send("hi", "req-1")
		m.waitArmed(t)
		if err := f.eng.Stop(bg, ref.RunID); err != nil {
			t.Fatal(err)
		}
		f.finished(ref.RunID)
		want := []string{"reasoning r1 1", "reasoning r2 2", "finished stopped"}
		if got := f.streamed(ref.RunID); !slices.Equal(got, want) {
			t.Fatalf("streamed %q, want %q", got, want)
		}
		if got := f.storedOf("message.completed"); len(got) != 0 {
			t.Fatalf("%d answers stored", len(got))
		}
	})

	t.Run("a stop keeps the partial and its last delta comes first", func(t *testing.T) {
		f := newFixture(t)
		m := f.useManualTimers(providertest.Turn{Text: []string{"par", "tial"}, Hang: true})
		ref := f.send("hi", "req-1")
		m.waitArmed(t)
		if err := f.eng.Stop(bg, ref.RunID); err != nil {
			t.Fatal(err)
		}
		f.finished(ref.RunID)
		want := []string{"message par 1", "message tial 2", "completed partial=true text:partial", "finished stopped"}
		if got := f.streamed(ref.RunID); !slices.Equal(got, want) {
			t.Fatalf("streamed %q, want %q", got, want)
		}
	})

	t.Run("nothing is published after the run ends", func(t *testing.T) {
		f := newFixture(t)
		m := f.useManualTimers(providertest.Turn{Text: []string{"par", "tial"}, Hang: true},
			providertest.Turn{Text: []string{"ok"}})
		ref := f.send("hi", "req-0") // say numbers its requests from req-1
		m.waitArmed(t)
		if err := f.eng.Stop(bg, ref.RunID); err != nil {
			t.Fatal(err)
		}
		f.finished(ref.RunID)
		m.fire()
		f.say(ref.ChatID, "next")
		var got []string
		for _, e := range f.seenOf("message.delta", ref.RunID) {
			d := decodeAs[event.MessageDelta](t, e)
			got = append(got, fmt.Sprintf("%s %d", d.Text, d.N))
		}
		if want := []string{"par 1", "tial 2"}; !slices.Equal(got, want) {
			t.Fatalf("deltas %q, want %q", got, want)
		}
	})
}
