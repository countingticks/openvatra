package web

import (
	"context"
	"errors"
	"fmt"
	"io"
	"mime"
	"net"
	"net/http"
	"net/netip"
	"net/url"
	"strings"
	"syscall"
	"time"
	"unicode/utf8"
)

var (
	ErrBlocked   = errors.New("address not allowed") // scheme, port, or a non-public address
	ErrNotPage   = errors.New("not a web page")      // status not 2xx, or a content type other than HTML or text
	ErrRedirects = errors.New("too many redirects")
)

// MaxPageBytes is how much of a body is read; the rest is left out.
const MaxPageBytes = 2 << 20

const (
	defaultFetchTimeout = 5 * time.Second
	maxRedirects        = 5
)

// FetchConfig configures a Fetcher.
type FetchConfig struct {
	UserAgent string                 // sent on every request, e.g. "OpenVatra/1.2.3"
	Allow     func(host string) bool // hosts exempt from the address and port rules; nil = none (--search-base)
	Timeout   time.Duration          // whole request incl. redirects and body; 0 = 5 s
}

// Page is a fetched page as the model reads it.
type Page struct{ Title, Text string }

// Fetcher GETs web pages from public addresses only: a page named by a search result must not reach the user's
// own machine or network (SSRF).
type Fetcher struct {
	cfg     FetchConfig
	client  *http.Client
	anyPort bool // tests only: lets the dial guard be reached on httptest's random port
}

// NewFetcher builds a Fetcher with its own transport: no proxy, no cookie jar.
func NewFetcher(c FetchConfig) *Fetcher {
	if c.Timeout <= 0 {
		c.Timeout = defaultFetchTimeout
	}
	f := &Fetcher{cfg: c}
	f.client = &http.Client{
		Transport: &http.Transport{
			Proxy:               nil, // a proxy would dial for us and skip the guard
			DialContext:         f.dial,
			ForceAttemptHTTP2:   true,
			TLSHandshakeTimeout: c.Timeout,
			MaxIdleConns:        10,
			IdleConnTimeout:     30 * time.Second,
		},
		CheckRedirect: func(req *http.Request, via []*http.Request) error {
			if len(via) > maxRedirects {
				return ErrRedirects
			}
			return f.checkURL(req.URL)
		},
	}
	return f
}

// Raw is a response as received. Body is read only for a 2xx HTML or text page, and is at most MaxPageBytes.
type Raw struct {
	Status      int
	ContentType string // the header as sent
	Body        []byte
}

// Fetch GETs rawURL and returns its readable text.
func (f *Fetcher) Fetch(ctx context.Context, rawURL string) (Page, error) {
	raw, err := f.Get(ctx, rawURL)
	if err != nil {
		return Page{}, err
	}
	if raw.Status < 200 || raw.Status > 299 {
		return Page{}, fmt.Errorf("%w: status %d", ErrNotPage, raw.Status)
	}
	return PageFrom(raw.ContentType, raw.Body)
}

// Get GETs rawURL under the same address rules as Fetch and returns the response whatever its status. The body is
// read only for a 2xx HTML or text page: a PDF is not downloaded.
func (f *Fetcher) Get(ctx context.Context, rawURL string) (Raw, error) {
	u, err := url.Parse(rawURL)
	if err != nil {
		return Raw{}, ErrBlocked
	}
	if err := f.checkURL(u); err != nil {
		return Raw{}, err
	}
	tctx, cancel := context.WithTimeout(ctx, f.cfg.Timeout)
	defer cancel()
	req, err := http.NewRequestWithContext(tctx, http.MethodGet, u.String(), nil)
	if err != nil {
		return Raw{}, ErrBlocked
	}
	req.Header.Set("User-Agent", f.cfg.UserAgent)
	req.Header.Set("Accept", "text/html, text/plain;q=0.9")

	resp, err := f.client.Do(req)
	if err != nil {
		if ctx.Err() != nil {
			return Raw{}, ctx.Err()
		}
		return Raw{}, err
	}
	defer resp.Body.Close()
	raw := Raw{Status: resp.StatusCode, ContentType: resp.Header.Get("Content-Type")}
	if raw.Status < 200 || raw.Status > 299 || !readable(raw.ContentType) {
		return raw, nil
	}
	raw.Body, err = io.ReadAll(io.LimitReader(resp.Body, MaxPageBytes))
	if err != nil {
		if ctx.Err() != nil {
			return Raw{}, ctx.Err()
		}
		return Raw{}, err
	}
	return raw, nil
}

func readable(contentType string) bool {
	media, _, _ := mime.ParseMediaType(contentType)
	return media == "text/html" || media == "application/xhtml+xml" || media == "text/plain"
}

// PageFrom turns a body of the given content type into the text the model reads. Empty text is not an error.
func PageFrom(contentType string, body []byte) (Page, error) {
	media, _, _ := mime.ParseMediaType(contentType)
	switch media {
	case "text/plain":
		return Page{Text: strings.TrimSpace(strings.ToValidUTF8(string(body), string(utf8.RuneError)))}, nil
	case "text/html", "application/xhtml+xml":
		title, text := Extract(string(body))
		return Page{Title: title, Text: text}, nil
	}
	return Page{}, ErrNotPage
}

// checkURL applies the scheme and port rules to the first URL and every redirect target.
func (f *Fetcher) checkURL(u *url.URL) error {
	if u.Scheme != "http" && u.Scheme != "https" {
		return ErrBlocked
	}
	host := u.Hostname()
	if host == "" {
		return ErrBlocked
	}
	if f.allowed(host) || f.anyPort {
		return nil
	}
	switch u.Port() {
	case "", "80", "443":
		return nil
	}
	return ErrBlocked
}

func (f *Fetcher) allowed(host string) bool {
	return f.cfg.Allow != nil && f.cfg.Allow(host)
}

// dial connects to addr, the request URL's host and port. Unless the host is allowed, the guard checks each address
// actually dialled, after DNS, so a public name resolving to a private address is refused too.
func (f *Fetcher) dial(ctx context.Context, network, addr string) (net.Conn, error) {
	d := &net.Dialer{Timeout: f.cfg.Timeout}
	if host, _, err := net.SplitHostPort(addr); err != nil || !f.allowed(host) {
		d.Control = guard
	}
	return d.DialContext(ctx, network, addr)
}

func guard(_, address string, _ syscall.RawConn) error {
	ap, err := netip.ParseAddrPort(address)
	if err != nil || blocked(ap.Addr()) {
		return ErrBlocked
	}
	return nil
}

var nonPublic = []netip.Prefix{
	netip.MustParsePrefix("0.0.0.0/8"),
	netip.MustParsePrefix("100.64.0.0/10"), // CGNAT
	netip.MustParsePrefix("240.0.0.0/4"),   // reserved, and the broadcast address
}

// blocked reports whether a is an address the fetcher must not reach: anything not on the public internet.
func blocked(a netip.Addr) bool {
	if !a.IsValid() {
		return true
	}
	a = a.Unmap()
	if a.IsLoopback() || a.IsPrivate() || a.IsLinkLocalUnicast() || a.IsLinkLocalMulticast() ||
		a.IsInterfaceLocalMulticast() || a.IsMulticast() || a.IsUnspecified() {
		return true
	}
	for _, p := range nonPublic {
		if p.Contains(a) {
			return true
		}
	}
	return false
}
