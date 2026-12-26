package llamacpp

import (
	"context"
	"net/http"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/countingticks/openvatra/core/internal/engine"
	"github.com/countingticks/openvatra/core/internal/provider"
)

const (
	// minSavedTokens is the shortest prompt worth a file.
	minSavedTokens = 1024
	// minReadTime is how long reading the tokens no file covers must take at least for a save to pay for itself.
	minReadTime = 10 * time.Second
	// minSpeedSample is the fewest prompt tokens whose read speed counts; a short read is mostly start-up.
	minSpeedSample = 512
	// slotTimeout bounds one save or restore.
	slotTimeout = 30 * time.Second
)

// What a save writes: measured on b12994 (decision 117).
const (
	fileBase       = 300 << 20
	filePerToken   = 24 << 10
	firstSaveSpeed = 500 << 20 // bytes per second, until a save was timed
)

// closeSaveTime is how long saves may go on once Close was called: main kills core after 8 s. A var so a test can
// shorten it.
var closeSaveTime = 3 * time.Second

// slotCache is what core knows about the one slot of a load whose prompt cache is kept on disk. Whoever holds the turn
// may read and change it; nobody waits for the turn while holding a lock.
type slotCache struct {
	turn     chan struct{} // capacity 1: holds a value while a call has the turn
	folder   string
	ramBytes int64 // llama-server's own RAM cache; 0 when the user's arguments decide it

	owner  string // the key whose prompt the slot holds; "" = unknown or a one-off's
	last   string // the last key, kept through one-off calls
	tokens int    // of last: its prompt and answer
	saved  int    // of last: how many of tokens, from the start, its file covers; 0 = no file
	// private: the owner's last call was Private, so what the slot holds is never saved.
	private bool

	readSpeed  float64 // prompt tokens per second; 0 = unknown
	writeSpeed float64 // bytes per second
	lastFile   int64   // size of the last file this load saved
	off        bool    // a save failed: no more of them on this load
	// tooBig holds the keys whose file was removed as soon as it was saved.
	tooBig map[string]struct{}
}

// cacheLimit is Config.CacheLimit; 0 = off.
func (r *Provider) cacheLimit() int64 {
	if r.cfg.CacheLimit == nil {
		return 0
	}
	return r.cfg.CacheLimit()
}

// setSlotDir gives a chat spec the folder its server saves prompts in, when caches are kept.
func (r *Provider) setSlotDir(spec *engine.Spec) {
	// With more slots, slot 0 may not be the chat's.
	if r.disk == nil || r.cacheLimit() <= 0 || spec.Embedding || hasFlag(spec.Args, "-np", "--parallel") {
		return
	}
	name := ""
	if r.cfg.EngineName != nil {
		name = r.cfg.EngineName()
	}
	folder, err := r.disk.folder(*spec, name)
	if err != nil {
		r.cfg.Logger.Warn("prompt cache folder not available", "model", spec.Model, "err", err)
		return
	}
	spec.SlotDir = folder
}

// newSlotCache is the state of a load of spec; nil when it has no SlotDir.
func newSlotCache(spec engine.Spec) *slotCache {
	if spec.SlotDir == "" {
		return nil
	}
	c := &slotCache{turn: make(chan struct{}, 1), folder: spec.SlotDir, writeSpeed: firstSaveSpeed, tooBig: map[string]struct{}{}}
	if !hasFlag(spec.Args, "-cram", "--cache-ram") {
		c.ramBytes = int64(spec.CacheRAMMiB) << 20
	}
	return c
}

// hasFlag reports whether args set one of names, as "-np 2" or "-np=2".
func hasFlag(args []string, names ...string) bool {
	return slices.ContainsFunc(args, func(a string) bool {
		name, _, _ := strings.Cut(a, "=")
		return slices.Contains(names, name)
	})
}

// beginCall waits for l's turn and makes the slot ready for key's prompt ("" = a one-off): it saves the chat the slot
// holds and restores key's, unless key's is private: that has no file. chatFollows: the chat's own answer comes right
// after this one-off. Without an error the caller has the turn and gives it back with endCall or endProxyCall.
func (r *Provider) beginCall(ctx context.Context, l *loaded, key string, private, chatFollows bool) error {
	c := l.cache
	if c == nil {
		return nil
	}
	select {
	case c.turn <- struct{}{}:
	case <-ctx.Done():
		return ctx.Err()
	}
	if key != "" && c.owner == key {
		return nil
	}
	worked := false
	if !(key == "" && chatFollows && c.ramKeepsLast()) {
		worked = r.saveSlot(l)
	}
	if key != "" && (!worked || ctx.Err() == nil) && r.restoreSlot(l, key, private) {
		worked = true
	}
	if worked && ctx.Err() != nil {
		c.lose()
		<-c.turn
		return ctx.Err()
	}
	return nil
}

// endCall takes in what a Complete did to the slot and gives the turn back. ok: it returned no error.
func (r *Provider) endCall(l *loaded, req provider.Request, s *stream, ok bool) {
	c := l.cache
	if c == nil {
		return
	}
	defer func() { <-c.turn }()
	if s.promptN >= minSpeedSample && s.promptMs > 0 {
		c.readSpeed = float64(s.promptN) / (s.promptMs / 1000)
	}
	switch {
	case !ok:
		c.lose()
	case req.Summary:
		c.lose()
		if req.CacheKey != "" {
			r.disk.drop(c.folder, req.CacheKey)
		}
	case req.CacheKey == "":
		c.owner = ""
	default:
		c.owner, c.last, c.private = req.CacheKey, req.CacheKey, req.Private
		c.tokens = s.processed
		if s.usage != nil {
			c.tokens = s.usage.PromptTokens + s.usage.CompletionTokens
		}
		if s.progress || s.timed {
			// A prompt that differs earlier than the file ends makes the rest of the file useless.
			c.saved = min(c.saved, s.cachedTokens())
		}
	}
}

// endProxyCall gives the turn back after a call whose prompt core didn't see.
func (l *loaded) endProxyCall() {
	if l.cache == nil {
		return
	}
	l.cache.lose()
	<-l.cache.turn
}

// lose forgets what the slot holds.
func (c *slotCache) lose() { c.owner, c.last, c.tokens, c.saved = "", "", 0, 0 }

// expectedSize is about how large a file of tokens gets.
func (c *slotCache) expectedSize(tokens int) int64 {
	return max(fileBase+int64(tokens)*filePerToken, c.lastFile)
}

// ramKeepsLast reports whether llama-server's RAM cache has room to bring last's prompt back by itself after one-off
// calls (decision 122).
func (c *slotCache) ramKeepsLast() bool { return 2*c.expectedSize(c.tokens) <= c.ramBytes }

// worthSaving reports whether reading the tokens no file covers would take long enough to pay for the write
// (decision 124). hasFile: the owner's file still exists.
func (c *slotCache) worthSaving(hasFile bool) bool {
	if c.tokens < minSavedTokens {
		return false
	}
	uncovered := c.tokens
	if hasFile {
		uncovered -= c.saved
	}
	if c.readSpeed == 0 {
		return uncovered >= minSavedTokens
	}
	seconds := max(minReadTime.Seconds(), float64(c.expectedSize(c.tokens))/(100<<20))
	return float64(uncovered)/c.readSpeed >= seconds
}

// slotAnswer is llama-server's answer to a slot action.
type slotAnswer struct {
	Saved    int   `json:"n_saved"`
	Written  int64 `json:"n_written"`
	Restored int   `json:"n_restored"`
}

// slotAction runs a save or restore of file's name and returns how long it took. The caller's context doesn't end it,
// because the server would go on anyway; Close does.
func (r *Provider) slotAction(l *loaded, action, file string) (out slotAnswer, status int, took time.Duration, err error) {
	ctx, cancel := context.WithTimeout(r.slotCtx, slotTimeout)
	defer cancel()
	started := time.Now()
	status, err = r.post(ctx, l.inst.BaseURL()+"/slots/0?action="+action, map[string]string{"filename": filepath.Base(file)}, &out)
	return out, status, time.Since(started), err
}

// saveSlot saves the owner's prompt when that is allowed and worth it, and reports whether it asked the server to.
func (r *Provider) saveSlot(l *loaded) bool {
	c := l.cache
	key := c.owner
	if key == "" || c.private || c.off || !c.worthSaving(r.disk.size(c.folder, key) > 0) {
		return false
	}
	size := c.expectedSize(c.tokens)
	if _, tooBig := c.tooBig[key]; tooBig || !r.disk.mayStore(key, size) {
		return false
	}
	// After Close a save that can't finish in time would only wear the disk.
	if r.slotCtx.Err() != nil || r.closing.Load() && float64(size) > c.writeSpeed*closeSaveTime.Seconds() {
		return false
	}
	out, status, took, err := r.slotAction(l, "save", r.disk.partial(c.folder, key))
	kept := false
	if err == nil && status == http.StatusOK {
		kept, err = r.disk.commit(c.folder, key)
	} else {
		r.disk.discard(c.folder, key)
	}
	if err != nil || status != http.StatusOK {
		c.off = true
		r.cfg.Logger.Warn("prompt cache not saved", "model", l.id, "chat", key, "status", status, "err", err)
		return true
	}
	c.saved = c.tokens
	if !kept {
		c.tooBig[key] = struct{}{}
	}
	c.lastFile = out.Written
	if out.Written > 0 && took > 0 { // Windows' clock can stand still during a fast answer
		c.writeSpeed = float64(out.Written) / took.Seconds()
	}
	r.cfg.Logger.Info("prompt cache saved", "model", l.id, "chat", key, "tokens", out.Saved, "bytes", out.Written,
		"ms", took.Milliseconds())
	return true
}

// restoreSlot gives the server key's saved prompt back, if there is one, and reports whether it asked the server to.
// Afterwards tokens and saved are key's.
func (r *Provider) restoreSlot(l *loaded, key string, private bool) bool {
	c := l.cache
	if c.last == key && c.ramKeepsLast() {
		return false // only one-off calls came in between: llama-server still has it
	}
	c.tokens, c.saved = 0, 0
	if private || r.cacheLimit() <= 0 || r.disk.size(c.folder, key) == 0 {
		return false
	}
	out, status, took, err := r.slotAction(l, "restore", r.disk.file(c.folder, key))
	switch {
	case err != nil:
		r.cfg.Logger.Warn("prompt cache not restored", "model", l.id, "chat", key, "err", err)
	case status != http.StatusOK:
		// Another KV type, a smaller context or a damaged file: it will not get better.
		r.disk.drop(c.folder, key)
		r.cfg.Logger.Info("prompt cache refused", "model", l.id, "chat", key, "status", status)
	default:
		r.disk.touch(c.folder, key)
		c.saved = out.Restored
		r.cfg.Logger.Info("prompt cache restored", "model", l.id, "chat", key, "tokens", out.Restored,
			"ms", took.Milliseconds())
	}
	return true
}

// stop saves the chat l's slot holds and stops its server. Called once l has loaded and no call holds it, so the turn
// is free.
func (r *Provider) stop(l *loaded) {
	if l.err != nil {
		return
	}
	if l.cache != nil && l.inst.State() != engine.StateStopped {
		r.saveSlot(l)
	}
	l.inst.Stop(stopGrace)
}

// ForgetChat deletes the prompt caches saved for a deleted chat; no later save brings them back.
func (r *Provider) ForgetChat(chatID string) {
	if r.disk != nil {
		r.disk.forget(chatID)
	}
}

// TrimCache applies a changed size limit to the saved prompt caches.
func (r *Provider) TrimCache() {
	if r.disk != nil {
		r.disk.trim()
	}
}
