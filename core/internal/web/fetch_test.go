package web

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"net/url"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

// newTestFetcher returns a fetcher whose port rule is off, so httptest's random port reaches the dial guard;
// allow lists the hosts exempt from the guard.
func newTestFetcher(timeout time.Duration, allow ...string) *Fetcher {
	f := NewFetcher(FetchConfig{
		UserAgent: "OpenVatra/test",
		Timeout:   timeout,
		Allow: func(host string) bool {
			for _, a := range allow {
				if host == a {
					return true
				}
			}
			return false
		},
	})
	f.anyPort = true
	return f
}

// serve starts an httptest server and counts the requests it answers.
func serve(t *testing.T, h http.HandlerFunc) (*httptest.Server, *atomic.Int32) {
	t.Helper()
	var hits atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hits.Add(1)
		h(w, r)
	}))
	t.Cleanup(srv.Close)
	return srv, &hits
}

func port(t *testing.T, srv *httptest.Server) string {
	t.Helper()
	u, err := url.Parse(srv.URL)
	if err != nil {
		t.Fatal(err)
	}
	return u.Port()
}

func TestBlocked(t *testing.T) {
	cases := map[string]bool{
		"127.0.0.1": true, "10.1.2.3": true, "172.16.0.1": true, "192.168.1.1": true, "169.254.169.254": true,
		"100.64.0.1": true, "0.0.0.0": true, "224.0.0.1": true, "::1": true, "fe80::1": true, "fc00::1": true,
		"::ffff:127.0.0.1": true, "255.255.255.255": true,
		"1.1.1.1": false, "8.8.8.8": false, "100.128.0.1": false, "2606:4700::1111": false,
	}
	for ip, want := range cases {
		t.Run(ip, func(t *testing.T) {
			if got := blocked(netip.MustParseAddr(ip)); got != want {
				t.Errorf("blocked(%s) = %v, want %v", ip, got, want)
			}
		})
	}
}

func TestFetchGuard(t *testing.T) {
	srv, hits := serve(t, func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "text/html")
		fmt.Fprint(w, "<p>local</p>")
	})
	cases := map[string]string{
		"loopback address":           srv.URL,
		"name resolving to loopback": "http://localhost:" + port(t, srv) + "/",
	}
	for name, u := range cases {
		t.Run(name, func(t *testing.T) {
			_, err := newTestFetcher(time.Second).Fetch(context.Background(), u)
			if !errors.Is(err, ErrBlocked) {
				t.Fatalf("err = %v, want ErrBlocked", err)
			}
		})
	}
	if n := hits.Load(); n != 0 {
		t.Errorf("handler hit %d times", n)
	}
}

func TestFetchSchemeAndPort(t *testing.T) {
	f := NewFetcher(FetchConfig{UserAgent: "OpenVatra/test"})
	for _, u := range []string{"http://example.com:8080/", "ftp://example.com/", "file:///C:/Windows/win.ini", "http:///x"} {
		t.Run(u, func(t *testing.T) {
			if _, err := f.Fetch(context.Background(), u); !errors.Is(err, ErrBlocked) {
				t.Fatalf("err = %v, want ErrBlocked", err)
			}
		})
	}
}

func TestFetchRedirects(t *testing.T) {
	var srv *httptest.Server
	srv, _ = serve(t, func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.URL.Path == "/to-localhost":
			http.Redirect(w, r, "http://localhost:"+port(t, srv)+"/x", http.StatusFound)
		case strings.HasPrefix(r.URL.Path, "/chain/"):
			var left int
			fmt.Sscanf(r.URL.Path, "/chain/%d", &left)
			if left > 0 {
				http.Redirect(w, r, fmt.Sprintf("/chain/%d", left-1), http.StatusFound)
				return
			}
			w.Header().Set("Content-Type", "text/html")
			fmt.Fprint(w, "<p>end of chain</p>")
		}
	})
	f := newTestFetcher(time.Second, "127.0.0.1")

	if _, err := f.Fetch(context.Background(), srv.URL+"/to-localhost"); !errors.Is(err, ErrBlocked) {
		t.Errorf("redirect to localhost: err = %v, want ErrBlocked", err)
	}
	if _, err := f.Fetch(context.Background(), srv.URL+"/chain/6"); !errors.Is(err, ErrRedirects) {
		t.Errorf("6 redirects: err = %v, want ErrRedirects", err)
	}
	p, err := f.Fetch(context.Background(), srv.URL+"/chain/5")
	if err != nil || p.Text != "end of chain" {
		t.Errorf("5 redirects: %+v, %v", p, err)
	}
}

func TestFetchContent(t *testing.T) {
	big := strings.Repeat("<p>a</p>", 3<<20/8)
	var ua atomic.Value
	srv, _ := serve(t, func(w http.ResponseWriter, r *http.Request) {
		ua.Store(r.Header.Get("User-Agent"))
		switch r.URL.Path {
		case "/html":
			w.Header().Set("Content-Type", "text/html; charset=utf-8")
			fmt.Fprint(w, "<title>Hi</title><h1>Head</h1><p>body text</p>")
		case "/text":
			w.Header().Set("Content-Type", "text/plain")
			fmt.Fprint(w, "  plain words \n")
		case "/png":
			w.Header().Set("Content-Type", "image/png")
			fmt.Fprint(w, "\x89PNG")
		case "/big":
			w.Header().Set("Content-Type", "text/html")
			fmt.Fprint(w, big)
		case "/slow":
			<-r.Context().Done()
		default:
			http.NotFound(w, r)
		}
	})
	f := newTestFetcher(time.Second, "127.0.0.1")
	ctx := context.Background()

	if p, err := f.Fetch(ctx, srv.URL+"/html"); err != nil || p != (Page{Title: "Hi", Text: "# Head\nbody text"}) {
		t.Errorf("html: %+v, %v", p, err)
	}
	if got := ua.Load(); got != "OpenVatra/test" {
		t.Errorf("User-Agent = %v", got)
	}
	if p, err := f.Fetch(ctx, srv.URL+"/text"); err != nil || p != (Page{Text: "plain words"}) {
		t.Errorf("text: %+v, %v", p, err)
	}
	for _, path := range []string{"/png", "/missing"} {
		if _, err := f.Fetch(ctx, srv.URL+path); !errors.Is(err, ErrNotPage) {
			t.Errorf("%s: err = %v, want ErrNotPage", path, err)
		}
	}

	p, err := f.Fetch(ctx, srv.URL+"/big")
	if err != nil {
		t.Fatalf("big: %v", err)
	}
	_, full := Extract(big)
	if lines := strings.Count(p.Text, "\n") + 1; len(p.Text) >= len(full) || lines != MaxPageBytes/len("<p>a</p>") {
		t.Errorf("big: %d lines of %d bytes, full page %d bytes", lines, len(p.Text), len(full))
	}

	start := time.Now()
	_, err = newTestFetcher(100*time.Millisecond, "127.0.0.1").Fetch(ctx, srv.URL+"/slow")
	if err == nil || time.Since(start) > time.Second {
		t.Errorf("slow: err = %v after %v", err, time.Since(start))
	}

	cancelled, cancel := context.WithCancel(ctx)
	cancel()
	if _, err := f.Fetch(cancelled, srv.URL+"/html"); !errors.Is(err, context.Canceled) {
		t.Errorf("cancelled: err = %v", err)
	}
}

func TestGet(t *testing.T) {
	srv, _ := serve(t, func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/missing":
			w.Header().Set("Content-Type", "text/html")
			w.WriteHeader(http.StatusNotFound)
			fmt.Fprint(w, "<p>gone</p>")
		case "/pdf":
			w.Header().Set("Content-Type", "application/pdf")
			fmt.Fprint(w, "%PDF-1.4")
		default:
			w.Header().Set("Content-Type", "text/html; charset=utf-8")
			fmt.Fprint(w, "<p>hello</p>")
		}
	})
	f := newTestFetcher(time.Second, "127.0.0.1")
	ctx := context.Background()

	raw, err := f.Get(ctx, srv.URL+"/missing")
	if err != nil || raw.Status != 404 || raw.ContentType != "text/html" || raw.Body != nil {
		t.Errorf("404: %+v, %v", raw, err)
	}
	raw, err = f.Get(ctx, srv.URL+"/pdf")
	if err != nil || raw.Status != 200 || raw.Body != nil {
		t.Errorf("pdf: %+v, %v", raw, err)
	}
	raw, err = f.Get(ctx, srv.URL+"/page")
	if err != nil || raw.Status != 200 || raw.ContentType != "text/html; charset=utf-8" || string(raw.Body) != "<p>hello</p>" {
		t.Errorf("html: %+v, %v", raw, err)
	}
}

func TestPageFrom(t *testing.T) {
	p, err := PageFrom("text/html; charset=utf-8", []byte("<html><head><title>Hi</title></head><body><p>text here</p></body></html>"))
	if err != nil || p.Title != "Hi" || !strings.Contains(p.Text, "text here") {
		t.Errorf("html: %+v, %v", p, err)
	}
	p, err = PageFrom("text/plain", []byte("  a\xffb \n"))
	if err != nil || p.Text != "a�b" {
		t.Errorf("plain: %q, %v", p.Text, err)
	}
	for _, ct := range []string{"application/json", ""} {
		if _, err := PageFrom(ct, []byte("{}")); !errors.Is(err, ErrNotPage) {
			t.Errorf("%q: err = %v", ct, err)
		}
	}
}
