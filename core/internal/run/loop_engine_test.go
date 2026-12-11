package run

import (
	"strings"
	"testing"

	"github.com/countingticks/openvatra/core/internal/event"
	"github.com/countingticks/openvatra/core/internal/provider/providertest"
)

// loopBlock is one copy of what a looping model repeats; 40 copies stream as 40 deltas.
const loopBlock = "The chassis is designed to be modular and meets the highest safety standards. "

func looping(prefix string) []string {
	out := []string{prefix}
	for range 40 {
		out = append(out, loopBlock)
	}
	return out
}

func TestAnswerLoop(t *testing.T) {
	// The cut keeps the rotation of the block that starts at the ". " before the first copy.
	kept := "Intro" + ". " + strings.TrimSuffix(loopBlock, ". ")

	t.Run("a text loop is cut, shown as a partial, and continued once with DRY from the cut text", func(t *testing.T) {
		f := newFixture(t,
			providertest.Turn{Reasoning: []string{"plan"}, Text: looping("Intro. ")},
			providertest.Turn{Text: []string{". The end."}})
		ref := f.send("write a lot", "req-1")
		if got := f.finished(ref.RunID).State; got != "done" {
			t.Fatalf("run %s", got)
		}

		partials := f.seenOf("message.partial", ref.RunID)
		if len(partials) != 1 {
			t.Fatalf("%d partials", len(partials))
		}
		if p := decodeAs[event.MessagePartial](t, partials[0]); p.Text != kept || p.Reasoning != "plan" {
			t.Fatalf("partial %+v", p)
		}

		reqs := f.model.Requests()
		if len(reqs) != 2 {
			t.Fatalf("%d requests", len(reqs))
		}
		if reqs[0].Sampling.DRY || reqs[0].NoThinking {
			t.Fatalf("first request %+v", reqs[0])
		}
		second := reqs[1]
		last := second.Messages[len(second.Messages)-1]
		if !second.Sampling.DRY || !second.NoThinking || last.Role != "assistant" || last.Parts[0].Text != kept ||
			len(second.Messages) != len(reqs[0].Messages)+1 {
			t.Fatalf("second request %+v", second)
		}

		c := completedOf(t, f, ref.RunID)
		if c.Partial || !c.Stats.Looped {
			t.Fatalf("completed partial=%t looped=%t", c.Partial, c.Stats.Looped)
		}
		if got := partText(c.Parts, "text"); got != kept+". The end." {
			t.Fatalf("text %q", got)
		}
		if got := partText(c.Parts, "reasoning"); got != "plan" {
			t.Fatalf("reasoning %q", got)
		}
	})

	t.Run("deltas after the partial carry a higher n", func(t *testing.T) {
		f := newFixture(t, providertest.Turn{Text: looping("Intro. ")}, providertest.Turn{Text: []string{" more"}})
		ref := f.send("write a lot", "req-1")
		f.finished(ref.RunID)
		p := decodeAs[event.MessagePartial](t, f.seenOf("message.partial", ref.RunID)[0])
		var after []int
		for _, e := range f.seen {
			if e.Stream != "run:"+ref.RunID {
				continue
			}
			if e.Type == "message.partial" {
				after = []int{}
			} else if e.Type == "message.delta" && after != nil {
				after = append(after, decodeAs[event.MessageDelta](t, e).N)
			}
		}
		if len(after) == 0 || after[0] <= p.N {
			t.Fatalf("partial n %d, deltas after it %v", p.N, after)
		}
	})

	t.Run("a second loop ends the answer at the cut, stored as partial", func(t *testing.T) {
		f := newFixture(t, providertest.Turn{Text: looping("Intro. ")}, providertest.Turn{Text: looping(" Again. ")})
		ref := f.send("write a lot", "req-1")
		if got := f.finished(ref.RunID).State; got != "done" {
			t.Fatalf("run %s", got)
		}
		if n := len(f.model.Requests()); n != 2 {
			t.Fatalf("%d requests", n)
		}
		c := completedOf(t, f, ref.RunID)
		text := partText(c.Parts, "text")
		if !c.Partial || !c.Stats.Looped || strings.Count(text, "modular") > 2 || !strings.HasPrefix(text, kept) {
			t.Fatalf("completed partial=%t looped=%t text %q", c.Partial, c.Stats.Looped, text)
		}
	})

	t.Run("a thinking loop is cut and answered without thinking, nothing prefilled", func(t *testing.T) {
		reasoning := looping("Let me think. ")
		f := newFixture(t, providertest.Turn{Reasoning: reasoning}, providertest.Turn{Text: []string{"Answer."}})
		ref := f.send("hard question", "req-1")
		f.finished(ref.RunID)
		reqs := f.model.Requests()
		if len(reqs) != 2 || !reqs[1].NoThinking || !reqs[1].Sampling.DRY || len(reqs[1].Messages) != len(reqs[0].Messages) {
			t.Fatalf("requests %+v", reqs)
		}
		c := completedOf(t, f, ref.RunID)
		if got := partText(c.Parts, "text"); got != "Answer." || !c.Stats.Looped ||
			strings.Count(partText(c.Parts, "reasoning"), "modular") != 1 {
			t.Fatalf("completed %+v", c)
		}
	})

	t.Run("an answer that does not loop is asked once, without DRY", func(t *testing.T) {
		f := newFixture(t, providertest.Turn{Text: []string{"Just ", "an ", "answer."}})
		ref := f.send("hi", "req-1")
		f.finished(ref.RunID)
		reqs := f.model.Requests()
		if len(reqs) != 1 || reqs[0].Sampling.DRY {
			t.Fatalf("requests %+v", reqs)
		}
		if c := completedOf(t, f, ref.RunID); c.Stats.Looped {
			t.Fatal("looped set")
		}
	})
}

func partText(parts []event.MessagePart, kind string) string {
	var b strings.Builder
	for _, p := range parts {
		if p.Kind == kind {
			b.WriteString(p.Text)
		}
	}
	return b.String()
}

// completedOf is the run's message.completed, read after run.finished.
func completedOf(t *testing.T, f *fixture, runID string) event.MessageCompleted {
	t.Helper()
	seen := f.seenOf("message.completed", runID)
	if len(seen) != 1 {
		t.Fatalf("%d message.completed", len(seen))
	}
	return decodeAs[event.MessageCompleted](t, seen[0])
}
