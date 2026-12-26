package run

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"slices"
	"strings"
	"time"

	"github.com/countingticks/openvatra/core/internal/budget"
	"github.com/countingticks/openvatra/core/internal/event"
	"github.com/countingticks/openvatra/core/internal/profile"
	"github.com/countingticks/openvatra/core/internal/provider"
	"github.com/countingticks/openvatra/core/internal/sched"
	"github.com/countingticks/openvatra/core/internal/store"
)

// stepOutcome is how an AskModel step ended when it ends the run.
type stepOutcome struct {
	end     bool
	partial *partialAnswer // text written before the step ended, if any
	err     error          // why it failed; nil with end = cancelled
}

type partialAnswer struct {
	parts []event.MessagePart
	stats event.MessageStats
	files []string           // budget.Plan.Files of its prompt
	pages []budget.GivenPage // the page texts the prompt held
}

// prepared is what a model step starts from: its lease (held until the step releases it), the model and the planned
// input with the fixed part counted.
type prepared struct {
	lease       sched.Lease
	model       provider.Model
	contextSize int
	in          budget.Input
	win         budget.Window
}

// prepare takes the lease, starts a queued run, and reads the model, the chat's options and the conversation. When
// it ends the run, the lease is already released; otherwise the caller releases it.
func (e *Engine) prepare(w *worker, st State, p profile.Profile) (State, prepared, stepOutcome) {
	lease, err := e.c.Sched.Acquire(w.ctx, sched.Request{RunID: st.ID, Model: st.Model, Class: sched.Interactive, Why: waitWhy})
	if err != nil {
		return st, prepared{}, stepOutcome{end: true} // only a cancelled ctx ends Acquire
	}
	fail := func(err error) (State, prepared, stepOutcome) {
		lease.Release()
		return st, prepared{}, stepOutcome{end: true, err: w.ctxErr(err)}
	}

	if st.Status == Queued {
		if _, err := e.c.Log.Append(w.ctx, "run:"+st.ID, event.RunStarted{ChatID: st.ChatID}); err != nil {
			return fail(err)
		}
		e.log.Info("run started", "run", st.ID, "chat", st.ChatID)
		// Read rather than fold the appended event: an input may have landed before it.
		if st, err = e.catchUp(w.ctx, st, st.ID); err != nil {
			return fail(err)
		}
	}
	model, err := e.c.Model(w.ctx, st.Model)
	if err != nil {
		return fail(err)
	}
	if !w.optionsRead {
		chat, _, err := e.c.Views.Chat(w.ctx, st.ChatID)
		if err != nil {
			return fail(err)
		}
		if chat.ProjectID != "" {
			project, _, err := e.c.Views.Project(w.ctx, chat.ProjectID)
			if err != nil && !errors.Is(err, store.ErrNotFound) {
				return fail(err)
			}
			w.project = project
			if project.ID != "" && e.c.Files != nil {
				files, err := e.c.Files.ProjectFiles(w.ctx, project.ID)
				if err != nil {
					return fail(err)
				}
				w.projectFiles = projectNames(files)
			}
		}
		w.options, w.optionsRead = chat.Options, true
		if e.c.Instructions != nil {
			w.instructions = e.c.Instructions()
		}
		if name := w.options.Persona; name != "" && e.c.Persona != nil {
			var ok bool
			if w.persona, ok = e.c.Persona(name); !ok {
				e.log.Warn("run's persona can't be used", "run", st.ID) // the name is the user's text
			}
		}
	}
	system := fixedPrompt(p.SystemPrompt(e.now()), w.instructions, w.project.Instructions, w.persona, w.options.Instructions,
		w.projectFiles)
	if e.countFixed(w, lease, st, system) {
		// Counting loaded the model, and a load plans for the memory free at that moment: read the size again, so the
		// window is the one the server runs with.
		if model, err = e.c.Model(w.ctx, st.Model); err != nil {
			return fail(err)
		}
		// The chat's counter still shows the size from before the load.
		e.PublishContext(w.ctx, st.ChatID)
	}
	contextSize := model.Context
	if contextSize == 0 {
		contextSize = defaultContextSize
	}
	in, err := e.input(w.ctx, st, system)
	if err != nil {
		return fail(err)
	}
	in.FixedTokens = w.fixedTokens
	in.Vision = model.Vision
	return st, prepared{lease: lease, model: model, contextSize: contextSize, in: in, win: budget.NewWindow(contextSize)}, stepOutcome{}
}

// summarise serves the compact request at the head of the inbox under a lease: it summarises everything before the
// last two turns as they stood when the request came. A failure, or nothing to summarise, ends the request, not the
// run: the loop goes on to what follows, and settle decides whether a failure fails the run (decision 49).
func (e *Engine) summarise(w *worker, st State, p profile.Profile) (State, stepOutcome) {
	st, prep, out := e.prepare(w, st, p)
	if out.end {
		return st, out
	}
	defer prep.lease.Release()

	h := st.Inbox[0]
	in := prep.in
	// Inputs received after the request are neither summarised nor turns for the cut; answers to earlier inputs are,
	// even when written after it (decision 38, generalised). Conversation puts each answer after its own input.
	for i, m := range in.Messages {
		if m.Role == "user" && m.Seq > h.Seq {
			in.Messages = in.Messages[:i]
			break
		}
	}
	var ending event.Payload
	cut, ok := budget.NowCut(in.Messages)
	if ok {
		before := budget.Assemble(in, prep.win)
		_, err := e.compact(w, prep.lease, st, in, budget.Plan{CutAt: cut, Tokens: before.Tokens - before.Parts.Recall}, prep.win, &h)
		if err != nil {
			if w.ctx.Err() != nil {
				return st, stepOutcome{end: true}
			}
			e.log.Warn("run compaction failed", "run", st.ID, "chat", st.ChatID, "err", err)
			ending = event.CompactionFailed{ChatID: st.ChatID, RequestSeq: h.Seq,
				Error: *failure(fmt.Errorf("%w: %w", errSummaryFailed, err))}
		}
	} else { // the chat changed under a resumed run, or the request came before enough turns
		e.log.Info("run had nothing to compact", "run", st.ID, "chat", st.ChatID)
		ending = event.CompactionSkipped{ChatID: st.ChatID, RequestSeq: h.Seq}
	}
	if ending != nil {
		if _, err := e.c.Log.Append(w.ctx, "run:"+st.ID, ending); err != nil {
			return st, stepOutcome{end: true, err: w.ctxErr(err)}
		}
	}
	next, err := e.catchUp(w.ctx, st, st.ID)
	if err != nil {
		return st, stepOutcome{end: true, err: w.ctxErr(err)}
	}
	return next, stepOutcome{}
}

// ask answers the oldest input in the inbox under a lease.
func (e *Engine) ask(w *worker, st State, p profile.Profile) (State, stepOutcome) {
	st, prep, out := e.prepare(w, st, p)
	if out.end {
		return st, out
	}
	lease, model, contextSize, in, win := prep.lease, prep.model, prep.contextSize, prep.in, prep.win
	// The web search and the wait for the file index swap the lease for a new one: release whichever the run holds at return.
	defer func() { lease.Release() }()
	var err error

	// The search runs once per input answered, before the plan; its block stays on in through a compaction.
	var found searched
	if input, ok := answering(st, in); ok && e.c.Search != nil && (w.options.Search || st.Inbox[0].Search) {
		var held sched.Lease
		if found, held, err = e.webSearch(w, lease, st, in, input.Seq, textOf(input.Parts), win); err != nil {
			return st, stepOutcome{end: true, err: w.ctxErr(err)}
		}
		lease = held
		in.Search = found.block
	}
	withSearch := func(parts []event.MessagePart) []event.MessagePart {
		if found.part == nil {
			return parts
		}
		return append([]event.MessagePart{*found.part}, parts...)
	}

	// After the web search, whose block leaves less room for whole files.
	indexWait := e.c.IndexWait // what is left of it for this step
	if indexWait == 0 {
		indexWait = defaultIndexWait
	}
	var searchedFiles []string
	if searchedFiles, lease, err = e.searchFiles(w, lease, st, &in, win, &indexWait); err != nil {
		return st, stepOutcome{end: true, err: w.ctxErr(err)}
	}

	if err = e.searchProject(w, &in); err != nil {
		return st, stepOutcome{end: true, err: w.ctxErr(err)}
	}

	// Plan, compact when the plan says so, and send. After the provider says the prompt is too long, plan once more
	// as if over the trigger: that compacts if anything older is left, and otherwise the run fails.
	var (
		plan       budget.Plan
		res        provider.Result
		started    time.Time
		overflowed bool // the provider refused this step's prompt once
		compacted  bool // compacted since the last plan that was sent
	)
	for {
		plan = budget.Assemble(in, win)
		switch plan.Verdict {
		case budget.Refuse:
			return st, stepOutcome{end: true, err: plan.Err}
		case budget.Prune:
			e.log.Error("unexpected prune", "run", st.ID, "chat", st.ChatID)
			return st, stepOutcome{end: true, err: errUnexpectedPrune}
		case budget.Compact:
			if compacted { // Assemble keeps the compacted part whole, so this is a bug, not a long chat
				return st, stepOutcome{end: true, err: errContextExceeded}
			}
			if in, err = e.compact(w, lease, st, in, plan, win, nil); err != nil {
				if w.ctx.Err() != nil {
					return st, stepOutcome{end: true}
				}
				e.log.Warn("run compaction failed", "run", st.ID, "chat", st.ChatID, "err", err)
				return st, stepOutcome{end: true, err: errContextExceeded}
			}
			// A file may have left the prompt with the messages summarised.
			if searchedFiles, lease, err = e.searchFiles(w, lease, st, &in, win, &indexWait); err != nil {
				return st, stepOutcome{end: true, err: w.ctxErr(err)}
			}
			compacted = true
			continue
		}
		if overflowed && !compacted { // nothing older left to summarise
			return st, stepOutcome{end: true, err: errContextExceeded}
		}

		applyOptions(&plan.Request, w.options, model.Thinking, model.Sampling)
		started = time.Now()
		res, err = e.complete(w, lease.Context(), plan.Request, st.ChatID)
		if !errors.Is(err, provider.ErrContextExceeded) || w.live.hasText() || w.ctx.Err() != nil {
			break
		}
		if overflowed {
			err = errContextExceeded
			break
		}
		overflowed, compacted, in.Force = true, false, true
	}
	// A loop is cut and asked for once more (see continueAfterLoop); a second loop ends the answer where it is cut.
	looped, cutShort := false, false
	if err == nil && w.ctx.Err() == nil && w.live.loop() != "" {
		looped = true
		e.log.Warn("answer looped", "run", st.ID, "chat", st.ChatID, "in", w.live.loop())
		res, err = e.complete(w, lease.Context(), continueAfterLoop(plan.Request, w.live.loop(), w.live.answer()), st.ChatID)
		if err == nil && w.ctx.Err() == nil && w.live.loop() != "" {
			e.log.Warn("answer looped again", "run", st.ID, "chat", st.ChatID, "in", w.live.loop())
			cutShort = true
		}
	}
	elapsed := time.Since(started)

	if w.ctx.Err() != nil || err != nil {
		// Waiting text goes out before the partial answer and run.finished, also when no partial is stored.
		w.live.flush()
		var partial *partialAnswer
		if parts := w.live.parts(); textOf(parts) != "" {
			stats := statsOf(res.Usage, plan.Tokens, parts, elapsed, contextSize, w.live.reasoningMs())
			stats.SearchTokens, stats.RecallTokens, stats.Looped = plan.Parts.Search, plan.Parts.Recall, looped
			stats.FileTokens, stats.SearchedFiles, stats.ProjectTokens = plan.Parts.Passages, searchedFiles, plan.Parts.Project
			partial = &partialAnswer{parts: withSearch(parts), stats: stats, files: plan.Files, pages: found.pages}
		}
		if w.ctx.Err() != nil {
			err = nil
		}
		return st, stepOutcome{end: true, partial: partial, err: err}
	}

	parts, usage := messageParts(res.Parts), res.Usage
	if looped {
		// The answer is the cut text plus what the second call added; its counts cover the second call only.
		parts, usage = w.live.parts(), provider.Usage{FirstTokenMs: usage.FirstTokenMs}
	}
	stats := statsOf(usage, plan.Tokens, parts, elapsed, contextSize, w.live.reasoningMs())
	stats.SearchTokens, stats.RecallTokens, stats.Looped = plan.Parts.Search, plan.Parts.Recall, looped
	stats.FileTokens, stats.SearchedFiles, stats.ProjectTokens = plan.Parts.Passages, searchedFiles, plan.Parts.Project
	if res.Stop == provider.StopLength {
		// Without a limit of the chat's own (MaxOut), only the end of the context stops an answer this way.
		if plan.Request.MaxOut > 0 {
			stats.Truncated, cutShort = true, true
		} else {
			stats.ContextFull = true
		}
	}
	stored, err := e.appendCompleted(w.ctx, st, withSearch(parts), cutShort, stats)
	if err != nil {
		return st, stepOutcome{end: true, err: w.ctxErr(err)}
	}
	e.queueLinks(st, stored[0].Seq, textOf(parts), plan.Files, found.pages)
	e.PublishContext(w.ctx, st.ChatID)
	e.log.Info("run answered", "run", st.ID, "chat", st.ChatID, "promptTokens", stats.PromptTokens,
		"answerTokens", stats.AnswerTokens, "exact", stats.Exact, "durationMs", stats.DurationMs, "cachedPromptTokens", res.Usage.CachedPromptTokens)

	next, err := e.catchUp(w.ctx, st, st.ID)
	if err != nil {
		return st, stepOutcome{end: true, err: w.ctxErr(err)}
	}
	// The title is asked under this answer's lease, before any input queued behind it (decision 27).
	if Next(next, p) == Title {
		e.title(w, lease, next)
		next.WantTitle = false
	}
	return e.compactAfter(w, lease, next, in, win)
}

// compactAfter summarises the chat's earlier messages when the answer just stored leaves the next prompt over
// Trigger and no input waits. It runs under the answer's lease. last is the input the answer was planned from.
func (e *Engine) compactAfter(w *worker, lease sched.Lease, st State, last budget.Input, win budget.Window) (State, stepOutcome) {
	st, err := e.catchUp(w.ctx, st, st.ID) // something may have come during the title
	if err != nil {
		return st, stepOutcome{end: true, err: w.ctxErr(err)}
	}
	if len(st.Inbox) > 0 {
		return st, stepOutcome{}
	}
	// The next send compacts if this can't, so a failure costs only the time saved.
	failed := func(err error) (State, stepOutcome) {
		if w.ctx.Err() != nil {
			return st, stepOutcome{end: true}
		}
		e.log.Warn("run compaction after the answer failed", "run", st.ID, "chat", st.ChatID, "err", err)
		return st, stepOutcome{}
	}
	in, err := e.input(w.ctx, st, last.Fixed)
	if err != nil {
		return failed(err)
	}
	in.FixedTokens, in.Vision = last.FixedTokens, last.Vision
	// An input sent since the read above is not in st: left in, it would move the cut.
	for i, m := range in.Messages {
		if m.Role == "user" && m.Seq > st.LastSeq {
			in.Messages = in.Messages[:i]
			break
		}
	}
	plan := budget.Assemble(in, win)
	if plan.Verdict != budget.Compact {
		return st, stepOutcome{}
	}
	e.c.Log.Publish("run:"+st.ID, event.CompactionStarted{ChatID: st.ChatID})
	if _, err := e.compact(w, lease, st, in, plan, win, nil); err != nil {
		return failed(err)
	}
	return st, stepOutcome{}
}

// complete asks the model for the run's answer, adding to its live text; a loop found in that text ends the call.
func (e *Engine) complete(w *worker, ctx context.Context, req provider.Request, chatID string) (provider.Result, error) {
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	w.live.watch(cancel)
	return e.c.Chat.Complete(ctx, req, w.live.add(e.c.Log, e.now, chatID))
}

// continueAfterLoop is req asked again after the answer's text of kind looped and was cut, with DRY to keep the model
// from repeating itself: a text loop continues from the cut text; a thinking loop answers without thinking more.
func continueAfterLoop(req provider.Request, kind, text string) provider.Request {
	req.Sampling.DRY, req.NoThinking, req.Effort = true, true, ""
	if kind == "text" {
		// llama-server continues an assistant message that ends the conversation instead of starting a new one.
		req.Messages = append(slices.Clone(req.Messages), provider.TextMessage("assistant", text))
	}
	return req
}

// fixedPrompt is the profile's system prompt followed by the user's instructions: global, then the project's, then
// the persona's, then this chat's. files, projectNames of the project's files, ends it.
func fixedPrompt(system, global, project, persona, chat, files string) string {
	var given []string
	for _, s := range []string{global, project, persona, chat} {
		if s = strings.TrimSpace(s); s != "" {
			given = append(given, s)
		}
	}
	if len(given) > 0 {
		system += "\n\n# Instructions from the user\n" + strings.Join(given, "\n\n")
	}
	if files != "" {
		system += "\n\n" + files
	}
	return system
}

// presetSampling is the sampling a preset stands for over the model's base: the default (and any unknown value)
// sends the base, precise and creative change only their own values.
func presetSampling(preset string, base provider.Sampling) provider.Sampling {
	temp := func(v float64) *float64 { return &v }
	switch preset {
	case "precise":
		base.Temperature = temp(0.3)
	case "creative":
		base.Temperature, base.TopP = temp(1.0), temp(0.95)
	}
	return base
}

// applyOptions sets what the chat's options decide on an answer request: whether the model thinks (only a model that
// can switch it off is asked to), how hard (only a model that takes an effort, only while it thinks, and at a level
// the model takes) and how it samples: the model's own defaults for thinking or not, the preset's values over them.
func applyOptions(req *provider.Request, o event.ChatOptions, t provider.Thinking, defaults provider.ModelSampling) {
	req.NoThinking = !o.Thinking && t.Mode == provider.ThinkingToggle
	req.Effort = ""
	if !req.NoThinking {
		req.Effort = t.EffortFor(o.Effort)
	}
	base := defaults.Thinking
	if t.Mode == provider.ThinkingNone || t.Mode == "" || req.NoThinking {
		base = defaults.NoThinking
	}
	req.Sampling, req.MaxOut = presetSampling(o.Preset, base), 0
	if o.Preset == "custom" && o.Sampling != nil {
		s := o.Sampling
		for _, f := range []struct{ dst, src **float64 }{
			{&req.Sampling.Temperature, &s.Temperature}, {&req.Sampling.TopP, &s.TopP},
			{&req.Sampling.MinP, &s.MinP}, {&req.Sampling.RepeatPenalty, &s.RepeatPenalty},
		} {
			if *f.src != nil {
				*f.dst = *f.src
			}
		}
		if s.TopK != nil {
			req.Sampling.TopK = s.TopK
		}
		req.Sampling.Seed = s.Seed
		if s.MaxTokens != nil {
			req.MaxOut = *s.MaxTokens
		}
	}
}

// decideTitle sets st.WantTitle once, when the worker starts: a run titles its chat when its profile asks for
// titles, it is the chat's first run, it has no answer yet and the user has not named the chat. A run resumed after
// its answer gets no title, nor does a chat that started temporary.
func (e *Engine) decideTitle(w *worker, st *State) {
	p, ok := e.c.Profiles.Get(st.Profile)
	if !ok || !p.Title || st.Answers > 0 {
		return
	}
	want, err := e.firstUntitledRun(w.ctx, *st)
	if err == nil && want {
		var temporary bool
		temporary, err = e.startedTemporary(w.ctx, st.ChatID)
		want = !temporary
	}
	if err != nil {
		if w.ctx.Err() == nil {
			e.log.Warn("run title check failed", "run", st.ID, "chat", st.ChatID, "err", err)
		}
		return
	}
	st.WantTitle = want
}

// firstUntitledRun reports whether st is its chat's first run and the chat's title is not the user's.
func (e *Engine) firstUntitledRun(ctx context.Context, st State) (bool, error) {
	chat, _, err := e.c.Views.Chat(ctx, st.ChatID)
	if err != nil || chat.TitleSource == "user" {
		return false, err
	}
	_, runs, _, err := e.c.Views.Transcript(ctx, st.ChatID)
	if err != nil {
		return false, err
	}
	return len(runs) > 0 && runs[0].ID == st.ID, nil
}

// startedTemporary reports whether the chat was temporary when it was made, kept since or not: its first event says so.
func (e *Engine) startedTemporary(ctx context.Context, chatID string) (bool, error) {
	events, err := e.c.Log.Read(ctx, 0, event.Filter{Streams: []string{"chat:" + chatID}}, 1)
	if err != nil || len(events) == 0 {
		return false, err
	}
	var created event.ChatCreated
	if err := json.Unmarshal(events[0].Data, &created); err != nil {
		return false, err
	}
	return created.Temporary, nil
}

// titleStep asks for the title under a lease of its own.
func (e *Engine) titleStep(w *worker, st State) (State, stepOutcome) {
	lease, err := e.c.Sched.Acquire(w.ctx, sched.Request{RunID: st.ID, Model: st.Model, Class: sched.Interactive, Why: waitWhy})
	if err != nil {
		return st, stepOutcome{end: true} // only a cancelled ctx ends Acquire
	}
	defer lease.Release()
	e.title(w, lease, st)
	st.WantTitle = false
	return st, stepOutcome{}
}

var (
	errEmptyTitle = errors.New("empty title")
	errUserTitled = errors.New("the user named the chat")
)

// title asks the model for a short title from the run's first input and stores it as the chat's auto title.
// Nothing streams. On any failure nothing is written and the title cut from the first message stays.
func (e *Engine) title(w *worker, lease sched.Lease, st State) {
	title, err := e.askTitle(w, lease, st)
	if err == nil && title == "" {
		err = errEmptyTitle
	}
	if err == nil {
		_, err = e.c.Log.Append(w.ctx, "chat:"+st.ChatID, event.ChatTitled{Title: title, Source: "auto"})
	}
	switch {
	case errors.Is(err, errUserTitled):
	case err != nil:
		e.log.Warn("chat title not made", "run", st.ID, "chat", st.ChatID, "err", err)
	default:
		e.log.Info("chat titled", "run", st.ID, "chat", st.ChatID)
	}
}

func (e *Engine) askTitle(w *worker, lease sched.Lease, st State) (string, error) {
	// Checked again here: the user may have renamed the chat while its first answer was being written.
	chat, _, err := e.c.Views.Chat(w.ctx, st.ChatID)
	if err != nil {
		return "", err
	}
	if chat.TitleSource == "user" {
		return "", errUserTitled
	}
	msgs, _, _, err := e.c.Views.Transcript(w.ctx, st.ChatID)
	if err != nil {
		return "", err
	}
	first := ""
	for _, m := range msgs { // by seq: the run's first user row is its first input
		if m.RunID == st.ID && m.Role == "user" {
			var parts []event.MessagePart
			if err := json.Unmarshal(m.Parts, &parts); err != nil {
				return "", fmt.Errorf("message %d: %w", m.Seq, err)
			}
			first = textOf(parts)
			for _, q := range event.QuotesOf(parts) {
				if first == "" {
					first = q.Reply // a message of only replied quotes is titled from its first reply
				}
			}
			if files := event.AttachmentsOf(parts); first == "" && len(files) > 0 {
				first = files[0].Name // a message of only files is titled from its first file
			}
			break
		}
	}
	if first == "" {
		return "", errors.New("no first input")
	}
	ctx, cancel := context.WithTimeout(lease.Context(), titleTimeout)
	defer cancel()
	res, err := e.c.Chat.Complete(ctx, provider.Request{
		Model: st.Model,
		Messages: []provider.Message{
			provider.TextMessage("system", titlePrompt),
			provider.TextMessage("user", firstRunes(first, titleInputRunes)),
		},
		MaxOut:     titleMaxOut,
		NoThinking: true,
	}, func(provider.Delta) {})
	if err == nil {
		err = ctx.Err() // a cancelled or timed-out call returns what it had without an error
	}
	if err != nil {
		return "", err
	}
	return cleanTitle(textOf(messageParts(res.Parts))), nil
}

// ctxErr hides an error caused by the step being cancelled: the run then ends as stopped or closed, not failed.
func (w *worker) ctxErr(err error) error {
	if w.ctx.Err() != nil {
		return nil
	}
	return err
}

var (
	errContextExceeded = errors.New("context exceeded after compaction")
	errUnexpectedPrune = errors.New("unexpected prune")
	errSummaryFailed   = errors.New("summary failed")
)

// compactionProfile is the profile whose prompt summarises a chat's older turns.
const compactionProfile = "compaction"

// perMessageTokens is budget's allowance for the role markers around one message; the compaction call's system
// message costs its estimate plus this.
const perMessageTokens = 8

// compact summarises the messages before plan.CutAt, oldest piece first, each piece's summary carried into the next,
// and records the result as compaction.completed. It streams nothing: the summary is not an answer. It returns the
// input with the new summary and only the kept messages; on any error nothing is written. req is the compact
// request it serves, nil for an automatic compaction.
func (e *Engine) compact(w *worker, lease sched.Lease, st State, in budget.Input, plan budget.Plan,
	win budget.Window, req *InboxItem) (budget.Input, error) {
	var requestSeq int64
	focus := ""
	if req != nil {
		requestSeq, focus = req.Seq, req.Focus
	}
	p, ok := e.c.Profiles.Get(compactionProfile)
	if !ok {
		return in, fmt.Errorf("no %q profile", compactionProfile)
	}
	// An unknown profile is the zero one, which gets the default headings.
	own, _ := e.c.Profiles.Get(st.Profile)
	system := p.CompactionPrompt(e.now(), own)
	cut := len(in.Messages)
	for i, m := range in.Messages {
		if m.Seq == plan.CutAt {
			cut = i
			break
		}
	}
	pieces := budget.Pieces(budget.MarkSearched(in, win)[:cut], win, budget.EstimateTokens(system)+perMessageTokens)
	if len(pieces) == 0 {
		return in, errors.New("nothing to summarise")
	}
	summary := ""
	if in.Summary != nil {
		summary = in.Summary.Text
	}
	for i, piece := range pieces {
		res, err := e.c.Chat.Complete(lease.Context(), budget.CompactRequest(st.Model, st.ChatID, in.Private, system, summary, focus, piece, win),
			func(provider.Delta) {})
		if err != nil {
			return in, fmt.Errorf("piece %d: %w", i+1, err)
		}
		if err := w.ctx.Err(); err != nil {
			return in, err
		}
		summary = strings.TrimSpace(textOf(messageParts(res.Parts)))
		if summary == "" {
			return in, fmt.Errorf("piece %d: empty summary", i+1)
		}
	}

	out := in
	out.Force = false
	out.Passages = nil // tokensAfter doesn't count them, and ask ranks them again for the shorter prompt
	out.Messages = in.Messages[cut:]
	out.Earlier = slices.Concat(in.Earlier, in.Messages[:cut]) // the answer after this can recall what was summarised
	out.Known = budget.Known{}                                 // in.Known is the last exact answer: it stays only if it was kept
	for _, m := range out.Messages {
		if m.Seq == in.Known.Seq {
			out.Known = in.Known
		}
	}
	// Until the event is appended its seq is unknown; any seq after the messages' plans the same.
	out.Summary = &budget.Summary{Text: summary, FirstKeptSeq: plan.CutAt, Seq: math.MaxInt64}
	next := budget.Assemble(out, win)
	after := next.Tokens - next.Parts.Recall - next.Parts.Project // like TokensBefore: the summary line shows what summarising saved
	events, err := e.c.Log.Append(w.ctx, "run:"+st.ID, event.CompactionCompleted{
		ChatID: st.ChatID, Summary: summary, FirstKeptSeq: plan.CutAt, TokensBefore: plan.Tokens, TokensAfter: after,
		RequestSeq: requestSeq, Focus: focus,
	})
	if err != nil {
		return in, err
	}
	out.Summary.Seq = events[0].Seq
	e.PublishContext(w.ctx, st.ChatID)
	e.log.Info("run compacted", "run", st.ID, "chat", st.ChatID, "tokensBefore", plan.Tokens, "tokensAfter", after,
		"pieces", len(pieces))
	return out, nil
}

// countFixed counts the fixed part once per run. Without a counter, or when counting fails, it stays 0 and the
// budget estimates it. True means the counter answered in this call, so the model is loaded.
func (e *Engine) countFixed(w *worker, lease sched.Lease, st State, system string) bool {
	if w.counted {
		return false
	}
	w.counted = true
	if e.c.Counter == nil {
		return false
	}
	n, err := e.c.Counter.Count(lease.Context(), st.Model, system)
	if err != nil {
		if w.ctx.Err() == nil {
			e.log.Warn("fixed part not counted", "run", st.ID, "chat", st.ChatID, "err", err)
		}
		return false
	}
	w.fixedTokens = n
	return true
}

// appendCompleted stores the answer and empties the live buffer in one step under the live lock, so Partials never
// returns text that is also in a stored message.
func (e *Engine) appendCompleted(ctx context.Context, st State, parts []event.MessagePart, partial bool,
	stats event.MessageStats) ([]event.Event, error) {
	w := e.workerLive(st.ID)
	if w != nil {
		w.mu.Lock()
		defer w.mu.Unlock()
		w.flushLocked() // the last delta is published before the message that completes it
	}
	events, err := e.c.Log.Append(ctx, "run:"+st.ID, event.MessageCompleted{
		ChatID: st.ChatID, Parts: parts, Partial: partial, Model: st.Model, Stats: stats,
	})
	if err == nil && w != nil {
		w.text.Reset()
		w.reasoning.Reset()
		w.reasoningFrom, w.reasoningTo = time.Time{}, time.Time{}
	}
	return events, err
}

// messageParts keeps the text and reasoning of a provider's answer, in its order.
func messageParts(parts []provider.Part) []event.MessagePart {
	out := []event.MessagePart{}
	for _, p := range parts {
		switch p.Kind {
		case provider.PartText:
			out = append(out, event.MessagePart{Kind: "text", Text: p.Text})
		case provider.PartReasoning:
			out = append(out, event.MessagePart{Kind: "reasoning", Text: p.Text})
		}
	}
	return out
}

// statsOf is the provider's usage plus the step's timing; without exact counts both are estimated.
func statsOf(u provider.Usage, promptEstimate int, parts []event.MessagePart, elapsed time.Duration,
	contextSize int, reasoningMs int64) event.MessageStats {
	s := event.MessageStats{
		PromptTokens: u.PromptTokens, AnswerTokens: u.AnswerTokens, Exact: u.Exact,
		TokensPerSecond: u.TokensPerSecond, FirstTokenMs: u.FirstTokenMs, ReasoningMs: reasoningMs,
		DurationMs: elapsed.Milliseconds(), ContextSize: contextSize, CachedPromptTokens: u.CachedPromptTokens,
	}
	if !u.Exact {
		s.PromptTokens = promptEstimate
		s.AnswerTokens = 0
		for _, p := range parts {
			s.AnswerTokens += budget.EstimateTokens(p.Text)
		}
	}
	return s
}
