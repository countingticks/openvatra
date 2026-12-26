package llamacpp

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"math"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/countingticks/openvatra/core/internal/engine"
	"github.com/countingticks/openvatra/core/internal/provider"
)

// answerTokens is how many tokens every answer of the slot server has.
const answerTokens = 10

// slotServer is a llama-server that saves its slot. It logs "chat <key>" or "chat one-off", "save <key>" and
// "restore <key>".
type slotServer struct {
	ev *eventLog

	mu          sync.Mutex
	prompt      int     // prompt tokens of the next answers
	cached      int     // how many of them it reused
	speed       float64 // prompt tokens read per second; 0 = it sends no timings
	written     int64   // n_written of a save
	fail        bool    // chats answer 500
	stall       bool    // a chat sends its progress and then nothing
	saveCode    int     // a save's status; 0 = it works
	restoreCode int     // a restore's status; 0 = it works
	tokens      int     // in the slot
	folder      string  // the latest load's SlotDir
	// hold: an action ("chat", "save" or "restore") logs its line, then waits until its channel is closed.
	hold map[string]chan struct{}
}

func (s *slotServer) set(change func(*slotServer)) {
	s.mu.Lock()
	defer s.mu.Unlock()
	change(s)
}

// wait blocks while action is held; false when the client left.
func (s *slotServer) wait(r *http.Request, action string) bool {
	s.mu.Lock()
	hold := s.hold[action]
	s.mu.Unlock()
	if hold == nil {
		return true
	}
	select {
	case <-hold:
		return true
	case <-r.Context().Done():
		return false
	}
}

// keyOf names the chat a file belongs to.
func keyOf(file string) string {
	name := strings.TrimSuffix(file, filepath.Ext(file))
	for _, key := range []string{"A", "B"} {
		if cacheName(key) == name {
			return key
		}
	}
	return file
}

func (s *slotServer) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	if r.URL.Path == "/slots/0" {
		s.serveSlot(w, r)
		return
	}
	var body struct {
		CachePrompt *bool `json:"cache_prompt"`
		Messages    []struct {
			Content string `json:"content"`
		} `json:"messages"`
	}
	json.NewDecoder(r.Body).Decode(&body)
	key := "one-off"
	if body.CachePrompt == nil {
		key = body.Messages[0].Content
	}
	s.ev.add("chat " + key)
	s.mu.Lock()
	prompt, cached, speed, fail, stall, held := s.prompt, s.cached, s.speed, s.fail, s.stall, s.hold["chat"] != nil
	s.tokens = prompt + answerTokens
	s.mu.Unlock()
	if fail {
		w.WriteHeader(http.StatusInternalServerError)
		return
	}
	if !s.wait(r, "chat") {
		return
	}
	sse(w, fmt.Sprintf(`{"choices":[],"prompt_progress":{"total":%d,"cache":%d,"processed":%d}}`, prompt, cached, prompt))
	if stall {
		<-r.Context().Done()
		return
	}
	timings := ""
	if speed > 0 {
		// Rounded up, so a speed at a limit doesn't come out a hair faster.
		ms := math.Ceil(float64(prompt-cached)/speed*1e9) / 1e6
		timings = fmt.Sprintf(`,"timings":{"prompt_n":%d,"prompt_ms":%f,"cache_n":%d}`, prompt-cached, ms, cached)
	}
	if held {
		s.ev.add("end " + key)
	}
	sse(w, `{"choices":[{"delta":{"content":"ok"}}]}`,
		fmt.Sprintf(`{"choices":[],"usage":{"prompt_tokens":%d,"completion_tokens":%d}%s}`, prompt, answerTokens, timings),
		`[DONE]`)
}

func (s *slotServer) serveSlot(w http.ResponseWriter, r *http.Request) {
	action := r.URL.Query().Get("action")
	var body struct {
		Filename string `json:"filename"`
	}
	json.NewDecoder(r.Body).Decode(&body)
	s.ev.add(action + " " + keyOf(body.Filename))
	if !s.wait(r, action) {
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	code := s.saveCode
	if action == "restore" {
		code = s.restoreCode
	}
	if code != 0 {
		w.WriteHeader(code)
		return
	}
	file := filepath.Join(s.folder, body.Filename)
	if action == "save" {
		if err := os.WriteFile(file, []byte(strconv.Itoa(s.tokens)), 0o600); err != nil {
			w.WriteHeader(http.StatusInternalServerError)
			return
		}
		fmt.Fprintf(w, `{"id_slot":0,"n_saved":%d,"n_written":%d}`, s.tokens, s.written)
		return
	}
	b, err := os.ReadFile(file)
	if err != nil {
		w.WriteHeader(http.StatusBadRequest)
		return
	}
	fmt.Fprintf(w, `{"id_slot":0,"n_restored":%s,"n_read":%d}`, b, s.written)
}

// slotFixture is a provider over a slotServer, its prompt caches in a temporary folder.
type slotFixture struct {
	*slotServer
	t     *testing.T
	p     *Provider
	url   string
	dir   string // Config.CacheDir
	model string // every model's file
	limit atomic.Int64
	clock *fakeClock
	idle  time.Duration // 0 = never unload
	ram   int
	args  []string
	log   bytes.Buffer // read only while no call runs

	specMu sync.Mutex
	specs  []engine.Spec // as started
}

// newSlotFixture starts with 2,000 prompt tokens an answer, read at 100 tokens/s, a limit of 1 GiB and no RAM cache;
// setup may change that before the provider is made.
func newSlotFixture(t *testing.T, setup func(*slotFixture)) *slotFixture {
	t.Helper()
	f := &slotFixture{t: t, dir: t.TempDir(), model: filepath.Join(t.TempDir(), "m.gguf"), clock: &fakeClock{},
		slotServer: &slotServer{ev: &eventLog{}, prompt: 2000, speed: 100, written: 100 << 20, hold: map[string]chan struct{}{}}}
	f.limit.Store(1 << 30)
	if err := os.WriteFile(f.model, []byte("gguf"), 0o600); err != nil {
		t.Fatal(err)
	}
	srv := httptest.NewServer(f.slotServer)
	t.Cleanup(srv.Close)
	f.url = srv.URL
	if setup != nil {
		setup(f)
	}
	f.open()
	return f
}

// open makes a new provider over the same folder, as a restarted core does.
func (f *slotFixture) open() {
	f.p = New(Config{
		Plan: func(id string, embedding bool) (engine.Spec, error) {
			return engine.Spec{Model: id, Path: f.model, Embedding: embedding, CacheRAMMiB: f.ram, Args: f.args}, nil
		},
		Start: func(_ context.Context, spec engine.Spec) (engine.Instance, error) {
			f.ev.add("start " + spec.Model)
			f.set(func(s *slotServer) { s.folder = spec.SlotDir })
			f.specMu.Lock()
			f.specs = append(f.specs, spec)
			f.specMu.Unlock()
			return &fakeInstance{id: spec.Model, url: f.url, events: f.ev, exited: make(chan struct{})}, nil
		},
		EmbeddingModel: func() string { return "embed" },
		IdleTimeout:    func(string) time.Duration { return f.idle },
		AfterFunc:      f.clock.AfterFunc,
		CacheDir:       f.dir,
		CacheLimit:     f.limit.Load,
		Logger:         slog.New(slog.NewTextHandler(&f.log, nil)),
	})
}

// request is a call for key's chat, "" = a one-off.
func request(key string) provider.Request {
	return provider.Request{Model: "m", CacheKey: key, Messages: []provider.Message{provider.TextMessage("user", key)}}
}

func (f *slotFixture) complete(req provider.Request) {
	f.t.Helper()
	if _, err := f.p.Complete(context.Background(), req, func(provider.Delta) {}); err != nil {
		f.t.Fatal(err)
	}
}

// chat answers once in key's chat with prompt tokens, cached of them reused.
func (f *slotFixture) chat(key string, prompt, cached int) {
	f.t.Helper()
	f.set(func(s *slotServer) { s.prompt, s.cached = prompt, cached })
	f.complete(request(key))
}

func (f *slotFixture) oneOff(follows bool) {
	f.t.Helper()
	f.set(func(s *slotServer) { s.prompt, s.cached = 100, 0 })
	req := request("")
	req.ChatFollows = follows
	f.complete(req)
}

// unload stops the model and waits until its server is gone.
func (f *slotFixture) unload() {
	f.t.Helper()
	n := len(f.ev.get())
	if !f.p.Unload("m") {
		f.t.Fatal("nothing was loaded")
	}
	f.waitEvent("stop m", n)
}

// waitEvent waits (with a deadline) for want after the first n events.
func (f *slotFixture) waitEvent(want string, n int) {
	f.t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for !slices.Contains(f.ev.get()[n:], want) {
		if time.Now().After(deadline) {
			f.t.Fatalf("events = %v, want %q after the first %d", f.ev.get(), want, n)
		}
		time.Sleep(5 * time.Millisecond)
	}
}

// want checks every event so far, with the first start left out.
func (f *slotFixture) want(events ...string) {
	f.t.Helper()
	if got := f.ev.get(); !equal(got, append([]string{"start m"}, events...)) {
		f.t.Fatalf("events = %v, want start m, then %v", got, events)
	}
}

// files lists the cache's chat files, unfinished ones included.
func (f *slotFixture) files() []string {
	f.t.Helper()
	var out []string
	for _, ext := range []string{cacheExt, partialExt} {
		found, err := filepath.Glob(filepath.Join(f.dir, "*", "*"+ext))
		if err != nil {
			f.t.Fatal(err)
		}
		out = append(out, found...)
	}
	return out
}

func (f *slotFixture) slotDirs() []string {
	f.specMu.Lock()
	defer f.specMu.Unlock()
	var out []string
	for _, s := range f.specs {
		out = append(out, s.SlotDir)
	}
	return out
}

func TestSlotCacheSavesBeforeTheSlotChanges(t *testing.T) {
	t.Run("an idle model saves its chat when it unloads, not before", func(t *testing.T) {
		f := newSlotFixture(t, func(f *slotFixture) { f.idle = 15 * time.Minute })
		f.chat("A", 2000, 0)
		f.clock.Advance(14 * time.Minute)
		f.want("chat A")
		f.clock.Advance(time.Minute)
		waitFor(t, f.ev, "start m", "chat A", "save A", "stop m")
	})

	t.Run("another chat, and back", func(t *testing.T) {
		f := newSlotFixture(t, nil)
		f.chat("A", 2000, 0)
		f.chat("B", 2000, 0)
		f.want("chat A", "save A", "chat B")
		f.chat("A", 2000, 0)
		f.want("chat A", "save A", "chat B", "save B", "restore A", "chat A")
	})

	t.Run("an unload right after an answer", func(t *testing.T) {
		f := newSlotFixture(t, nil)
		f.chat("A", 2000, 0)
		f.unload()
		f.want("chat A", "save A", "stop m")
	})

	t.Run("another model", func(t *testing.T) {
		f := newSlotFixture(t, nil)
		f.chat("A", 2000, 0)
		req := request("B")
		req.Model = "n"
		f.complete(req)
		f.want("chat A", "save A", "stop m", "start n", "chat B")
	})

	t.Run("a new provider over the same folder restores first", func(t *testing.T) {
		f := newSlotFixture(t, nil)
		f.chat("A", 2000, 0)
		f.unload()
		f.open()
		f.chat("A", 2000, 0)
		f.want("chat A", "save A", "stop m", "start m", "restore A", "chat A")
	})

	t.Run("two calls at once take turns", func(t *testing.T) {
		f := newSlotFixture(t, nil)
		held := make(chan struct{})
		f.set(func(s *slotServer) { s.hold["chat"] = held })
		var calls sync.WaitGroup
		calls.Go(func() { f.complete(request("A")) })
		f.waitEvent("chat A", 0)
		calls.Go(func() { f.complete(request("B")) })
		// The second call holds the model too before it waits for the turn.
		s := &f.p.slots[provider.KindChat]
		active := func() int {
			s.mu.Lock()
			defer s.mu.Unlock()
			return s.cur.active
		}
		for deadline := time.Now().Add(5 * time.Second); active() < 2; time.Sleep(5 * time.Millisecond) {
			if time.Now().After(deadline) {
				t.Fatal("the second call never came")
			}
		}
		holds(t, "only the first call at the server", func() bool { return len(f.ev.get()) == 2 })
		close(held)
		calls.Wait()
		f.want("chat A", "end A", "save A", "chat B", "end B")
	})
}

func TestSlotCacheSavesOnlyWhatPays(t *testing.T) {
	// One answer in A, then one in B: is A saved?
	for name, tc := range map[string]struct {
		prompt int
		speed  float64
		want   bool
	}{
		"1,023 tokens":                       {1013, 50, false},
		"1,024 tokens":                       {1014, 50, true},
		"10.0 s of reading":                  {2000, 201, true},
		"9.95 s of reading":                  {2000, 202, false},
		"15.0 s for a file worth 17.07 s":    {60000, 4000, false},
		"20.0 s for a file worth 17.07 s":    {60000, 3000, true},
		"2,010 tokens at an unknown speed":   {2000, 0, true},
		"1,023 tokens at an unknown speed":   {1013, 0, false},
		"a long prompt on a very fast model": {8000, 20000, false},
	} {
		t.Run(name, func(t *testing.T) {
			f := newSlotFixture(t, func(f *slotFixture) { f.speed = tc.speed })
			f.chat("A", tc.prompt, 0)
			f.chat("B", 100, 0)
			if tc.want {
				f.want("chat A", "save A", "chat B")
			} else {
				f.want("chat A", "chat B")
			}
		})
	}

	t.Run("at an unknown speed a restored file covers enough", func(t *testing.T) {
		f := newSlotFixture(t, func(f *slotFixture) { f.speed = 0 })
		f.chat("A", 1890, 0)
		f.chat("B", 100, 0)
		f.chat("A", 2000, 1900)
		f.chat("B", 100, 0)
		f.want("chat A", "save A", "chat B", "restore A", "chat A", "chat B")
	})

	for prompt, saved := range map[int]bool{511: true, 512: false} {
		t.Run(fmt.Sprintf("a read of %d tokens as a speed sample", prompt), func(t *testing.T) {
			f := newSlotFixture(t, func(f *slotFixture) { f.speed = 10000 })
			f.set(func(s *slotServer) { s.prompt = prompt })
			f.complete(request(""))
			f.set(func(s *slotServer) { s.speed = 0 })
			f.chat("A", 2000, 0)
			f.chat("B", 100, 0)
			// 2,010 tokens are worth a file at an unknown speed, not at 10,000 tokens/s.
			if saved {
				f.want("chat one-off", "chat A", "save A", "chat B")
			} else {
				f.want("chat one-off", "chat A", "chat B")
			}
		})
	}

	t.Run("a chat that grew a little keeps its older file", func(t *testing.T) {
		f := newSlotFixture(t, nil)
		f.chat("A", 2000, 0)
		f.chat("B", 100, 0)
		f.chat("A", 2100, 1900)
		f.chat("B", 100, 0)
		f.chat("A", 2100, 1900)
		f.want("chat A", "save A", "chat B", "restore A", "chat A", "chat B", "restore A", "chat A")
	})

	t.Run("a chat that grew a lot is saved again", func(t *testing.T) {
		f := newSlotFixture(t, nil)
		f.chat("A", 2000, 0)
		f.chat("B", 100, 0)
		f.chat("A", 2900, 1900)
		f.chat("B", 100, 0)
		f.want("chat A", "save A", "chat B", "restore A", "chat A", "save A", "chat B")
	})

	t.Run("a file that is gone covers nothing", func(t *testing.T) {
		f := newSlotFixture(t, func(f *slotFixture) { f.ram = 1024 })
		f.chat("A", 2000, 0)
		f.oneOff(false)
		files := f.files()
		if len(files) != 1 {
			t.Fatalf("files = %v, want one", files)
		}
		if err := os.Remove(files[0]); err != nil {
			t.Fatal(err)
		}
		f.chat("A", 2100, 2010)
		f.chat("B", 100, 0)
		f.want("chat A", "save A", "chat one-off", "chat A", "save A", "chat B")
	})
}

func TestSlotCacheAroundOneOffCalls(t *testing.T) {
	for name, tc := range map[string]struct {
		ram      int
		args     []string
		restores bool
	}{
		"no RAM cache":               {0, nil, true},
		"the RAM cache has room":     {1024, nil, false},
		"the user's -cram 0":         {1024, []string{"-cram", "0"}, true},
		"the user's --cache-ram=512": {1024, []string{"--cache-ram=512"}, true},
	} {
		t.Run("a one-off saves the chat first: "+name, func(t *testing.T) {
			f := newSlotFixture(t, func(f *slotFixture) { f.ram, f.args = tc.ram, tc.args })
			f.chat("A", 2000, 0)
			f.oneOff(false)
			f.chat("A", 2000, 0)
			if tc.restores {
				f.want("chat A", "save A", "chat one-off", "restore A", "chat A")
			} else {
				f.want("chat A", "save A", "chat one-off", "chat A")
			}
		})
	}

	for ram, saves := range map[int]bool{1024: false, 512: true, 0: true} {
		t.Run(fmt.Sprintf("a one-off its chat follows, with %d MiB of RAM cache", ram), func(t *testing.T) {
			f := newSlotFixture(t, func(f *slotFixture) { f.ram = ram })
			f.chat("A", 2000, 0)
			f.oneOff(true)
			if saves {
				f.want("chat A", "save A", "chat one-off")
			} else {
				f.want("chat A", "chat one-off")
			}
		})
	}

	t.Run("a large saved file says the RAM cache has no room", func(t *testing.T) {
		f := newSlotFixture(t, func(f *slotFixture) { f.ram, f.written = 1024, 900<<20 })
		f.chat("A", 2000, 0)
		f.chat("B", 2000, 0)
		f.oneOff(true)
		f.want("chat A", "save A", "chat B", "save B", "chat one-off")
	})

	t.Run("a summary drops the chat's file", func(t *testing.T) {
		f := newSlotFixture(t, func(f *slotFixture) { f.ram = 1024 })
		f.chat("A", 2000, 0)
		f.oneOff(false)
		if len(f.files()) != 1 {
			t.Fatalf("files = %v, want A's", f.files())
		}
		summary := request("A")
		summary.Summary = true
		f.set(func(s *slotServer) { s.prompt = 2000 })
		f.complete(summary)
		if len(f.files()) != 0 {
			t.Fatalf("files = %v after the summary", f.files())
		}
		f.unload()
		f.chat("A", 2000, 0)
		f.want("chat A", "save A", "chat one-off", "chat A", "stop m", "start m", "chat A")
	})

	t.Run("the proxy takes the slot from the chat", func(t *testing.T) {
		f := newSlotFixture(t, func(f *slotFixture) { f.ram = 1024 })
		f.chat("A", 2000, 0)
		_, release, err := f.p.Acquire(context.Background(), provider.KindChat, "m")
		if err != nil {
			t.Fatal(err)
		}
		f.want("chat A", "save A")
		release()
		release() // a second call does nothing
		f.chat("A", 2000, 0)
		f.want("chat A", "save A", "restore A", "chat A")
	})

	t.Run("loading the loaded model by hand keeps the chat", func(t *testing.T) {
		f := newSlotFixture(t, nil)
		f.chat("A", 2000, 0)
		if err := f.p.Load(context.Background(), "m"); err != nil {
			t.Fatal(err)
		}
		f.chat("A", 2000, 0)
		f.want("chat A", "chat A")
	})
}

func TestSlotCacheWhenSomethingFails(t *testing.T) {
	t.Run("a refused restore deletes the file", func(t *testing.T) {
		f := newSlotFixture(t, nil)
		f.chat("A", 2000, 0)
		f.chat("B", 100, 0)
		f.set(func(s *slotServer) { s.restoreCode = http.StatusBadRequest })
		f.chat("A", 2000, 0)
		f.want("chat A", "save A", "chat B", "restore A", "chat A")
		if len(f.files()) != 0 {
			t.Fatalf("files = %v, want none", f.files())
		}
	})

	t.Run("a refused save warns once and is the last", func(t *testing.T) {
		f := newSlotFixture(t, func(f *slotFixture) { f.saveCode = http.StatusInternalServerError })
		f.chat("A", 2000, 0)
		f.chat("B", 2000, 0)
		f.chat("A", 2000, 0)
		f.unload()
		f.want("chat A", "save A", "chat B", "chat A", "stop m")
		if n := strings.Count(f.log.String(), "level=WARN"); n != 1 {
			t.Fatalf("%d warnings, want 1:\n%s", n, f.log.String())
		}
	})

	t.Run("a stopped answer is saved", func(t *testing.T) {
		f := newSlotFixture(t, func(f *slotFixture) { f.stall = true })
		ctx, cancel := context.WithCancel(context.Background())
		defer cancel()
		res, err := f.p.Complete(ctx, request("A"), func(d provider.Delta) {
			if d.Progress != nil {
				cancel()
			}
		})
		if err != nil || res.Stop != provider.StopCancelled {
			t.Fatalf("Complete = %+v, %v, want a stopped answer", res, err)
		}
		f.unload()
		f.want("chat A", "save A", "stop m")
	})

	t.Run("a failed answer is not", func(t *testing.T) {
		f := newSlotFixture(t, nil)
		f.chat("A", 2000, 0)
		f.set(func(s *slotServer) { s.fail = true })
		if _, err := f.p.Complete(context.Background(), request("A"), func(provider.Delta) {}); err == nil {
			t.Fatal("no error from a server that answers 500")
		}
		f.unload()
		f.want("chat A", "chat A", "stop m")
	})

	t.Run("a call cancelled during its restore sends nothing", func(t *testing.T) {
		f := newSlotFixture(t, nil)
		f.chat("A", 2000, 0)
		f.chat("B", 100, 0)
		held := make(chan struct{})
		f.set(func(s *slotServer) { s.prompt, s.hold["restore"] = 2000, held })
		ctx, cancel := context.WithCancel(context.Background())
		defer cancel()
		done := make(chan error, 1)
		go func() {
			_, err := f.p.Complete(ctx, request("A"), func(provider.Delta) {})
			done <- err
		}()
		f.waitEvent("restore A", 0)
		cancel()
		close(held)
		if err := <-done; !errors.Is(err, context.Canceled) {
			t.Fatalf("err = %v, want context.Canceled", err)
		}
		f.want("chat A", "save A", "chat B", "restore A")
		f.chat("A", 2000, 0)
		f.want("chat A", "save A", "chat B", "restore A", "restore A", "chat A")
	})
}

func TestForgetChat(t *testing.T) {
	t.Run("while its prompt is being saved", func(t *testing.T) {
		f := newSlotFixture(t, nil)
		f.chat("A", 2000, 0)
		held := make(chan struct{})
		f.set(func(s *slotServer) { s.prompt, s.hold["save"] = 100, held })
		done := make(chan struct{})
		go func() {
			defer close(done)
			f.complete(request("B"))
		}()
		f.waitEvent("save A", 0)
		within(t, "ForgetChat", func() { f.p.ForgetChat("A") })
		close(held)
		<-done
		if len(f.files()) != 0 {
			t.Fatalf("files = %v, want none", f.files())
		}
		f.unload()
		f.want("chat A", "save A", "chat B", "stop m")
	})

	t.Run("while the slot still holds it", func(t *testing.T) {
		f := newSlotFixture(t, nil)
		f.chat("A", 2000, 0)
		f.p.ForgetChat("A")
		f.unload()
		f.want("chat A", "stop m")
	})
}

func TestAPrivatePromptIsNeverWritten(t *testing.T) {
	// The server logs "chat A" only for a request that leaves cache_prompt on, and "chat one-off" for any other.
	private := func(f *slotFixture, key string) {
		t.Helper()
		f.set(func(s *slotServer) { s.prompt, s.cached = 2000, 0 })
		req := request(key)
		req.Private = true
		f.complete(req)
	}

	t.Run("before another chat, after it and at an unload", func(t *testing.T) {
		f := newSlotFixture(t, nil)
		private(f, "A")
		private(f, "A")
		f.chat("B", 100, 0)
		private(f, "A")
		f.oneOff(true)
		private(f, "A")
		f.unload()
		f.want("chat A", "chat A", "chat B", "chat A", "chat one-off", "chat A", "stop m")
		if got := f.files(); len(got) != 0 {
			t.Fatalf("files = %v, want none", got)
		}
	})

	t.Run("at Close", func(t *testing.T) {
		f := newSlotFixture(t, nil)
		private(f, "A")
		f.p.Close()
		f.want("chat A", "stop m")
		if got := f.files(); len(got) != 0 {
			t.Fatalf("files = %v, want none", got)
		}
	})

	t.Run("until its chat is kept and answers again", func(t *testing.T) {
		f := newSlotFixture(t, nil)
		private(f, "A")
		f.chat("A", 2000, 0)
		f.unload()
		f.want("chat A", "chat A", "save A", "stop m")
		if got := f.files(); len(got) != 1 {
			t.Fatalf("files = %v, want the kept chat's", got)
		}
	})

	t.Run("and another chat's prompt still is", func(t *testing.T) {
		f := newSlotFixture(t, nil)
		private(f, "A")
		f.chat("B", 2000, 0)
		private(f, "A")
		f.unload()
		f.want("chat A", "chat B", "save B", "chat A", "stop m")
	})
}

func TestSlotCacheOnClose(t *testing.T) {
	t.Run("a save that can't finish is not started", func(t *testing.T) {
		f := newSlotFixture(t, nil)
		f.chat("A", 60000, 0)
		f.p.Close()
		f.want("chat A", "stop m")
	})

	t.Run("an unload has the time", func(t *testing.T) {
		f := newSlotFixture(t, nil)
		f.chat("A", 60000, 0)
		f.unload()
		f.want("chat A", "save A", "stop m")
	})

	t.Run("a running save doesn't hold Close up", func(t *testing.T) {
		before := closeSaveTime
		closeSaveTime = 50 * time.Millisecond
		defer func() { closeSaveTime = before }()
		f := newSlotFixture(t, func(f *slotFixture) { f.hold["save"] = make(chan struct{}) })
		f.chat("A", 2000, 0)
		f.p.Unload("m")
		f.waitEvent("save A", 0)
		started := time.Now()
		f.p.Close()
		if took := time.Since(started); took > 2*time.Second {
			t.Fatalf("Close took %v", took)
		}
		f.want("chat A", "save A", "stop m")
	})
}

func TestSlotCacheOff(t *testing.T) {
	for name, setup := range map[string]func(*slotFixture){
		"-np 2":        func(f *slotFixture) { f.args = []string{"-np", "2"} },
		"--parallel=2": func(f *slotFixture) { f.args = []string{"--parallel=2"} },
		"no CacheDir":  func(f *slotFixture) { f.dir = "" },
	} {
		t.Run(name, func(t *testing.T) {
			f := newSlotFixture(t, setup)
			f.chat("A", 2000, 0)
			f.chat("B", 2000, 0)
			f.chat("A", 2000, 0)
			f.unload()
			f.want("chat A", "chat B", "chat A", "stop m")
			if dirs := f.slotDirs(); !equal(dirs, []string{""}) {
				t.Fatalf("SlotDir = %q, want none", dirs)
			}
		})
	}

	t.Run("an embedding model", func(t *testing.T) {
		f := newSlotFixture(t, nil)
		if err := f.p.Load(context.Background(), "embed"); err != nil {
			t.Fatal(err)
		}
		f.p.Unload("embed")
		waitFor(t, f.ev, "start embed", "stop embed")
		if dirs := f.slotDirs(); !equal(dirs, []string{""}) {
			t.Fatalf("SlotDir = %q, want none", dirs)
		}
	})

	t.Run("switching it on counts from the next load", func(t *testing.T) {
		f := newSlotFixture(t, func(f *slotFixture) { f.limit.Store(0) })
		f.chat("A", 2000, 0)
		f.chat("B", 2000, 0)
		f.limit.Store(1 << 30)
		f.chat("A", 2000, 0)
		f.chat("B", 2000, 0)
		f.unload()
		f.want("chat A", "chat B", "chat A", "chat B", "stop m")
		f.chat("A", 2000, 0)
		if dirs := f.slotDirs(); len(dirs) != 2 || dirs[0] != "" || dirs[1] == "" {
			t.Fatalf("SlotDir = %q, want one from the second load on", dirs)
		}
	})

	t.Run("switching it off counts at once", func(t *testing.T) {
		f := newSlotFixture(t, nil)
		f.chat("A", 2000, 0)
		f.chat("B", 100, 0)
		f.want("chat A", "save A", "chat B") // so A has a file it could restore
		f.limit.Store(0)
		f.chat("A", 2000, 0)
		f.chat("B", 100, 0)
		f.chat("A", 2000, 0)
		f.want("chat A", "save A", "chat B", "chat A", "chat B", "chat A")
		f.limit.Store(1 << 30)
		f.chat("B", 100, 0)
		f.want("chat A", "save A", "chat B", "chat A", "chat B", "chat A", "save A", "chat B")
	})
}
