package generate

import (
	"context"
	"crypto/tls"
	"errors"
	"fmt"
	"html"
	"io"
	"net"
	"net/http"
	"net/netip"
	"net/url"
	"regexp"
	"strings"
	"time"
)

const (
	fetchTimeout  = 15 * time.Second
	fetchMaxBytes = 2 << 20
	// refTextCap bounds how much of a fetched page the checker reads per
	// citation. Vendor pages are mostly navigation; the cap keeps the parts
	// that mention the claim (see relevantText).
	refTextCap   = 12000
	maxRedirects = 3
)

// Fetcher resolves web citations. This server sits on a LAN and a tailnet, so
// a model-written URL is an SSRF vector: every address a host resolves to is
// checked before any request, and again at dial time so a DNS answer cannot
// change between the check and the connection.
type Fetcher struct {
	// Allow reports whether an address may be contacted. Nil is PublicAddr;
	// tests replace it to reach an httptest server on 127.0.0.1.
	Allow func(netip.Addr) bool
	// Lookup resolves a host. Nil is the system resolver.
	Lookup func(ctx context.Context, host string) ([]netip.Addr, error)
	// TLS, when set, is the client TLS config (tests trust their own CA).
	TLS *tls.Config
	// Timeout bounds one fetch, redirects included. Zero is 15 s.
	Timeout time.Duration
}

var cgnat = netip.MustParsePrefix("100.64.0.0/10")

// PublicAddr is false for loopback, private (RFC 1918 and ULA, which covers a
// tailnet's IPv6), link-local, CGNAT (a tailnet's IPv4), unspecified and
// multicast addresses.
func PublicAddr(a netip.Addr) bool {
	a = a.Unmap()
	return a.IsValid() && !a.IsLoopback() && !a.IsPrivate() && !a.IsLinkLocalUnicast() &&
		!a.IsLinkLocalMulticast() && !a.IsInterfaceLocalMulticast() && !a.IsMulticast() &&
		!a.IsUnspecified() && !cgnat.Contains(a)
}

// fetchResult is the outcome of fetching one URL. fail means the citation is
// wrong (refused, not https, not 2xx, no such host); a transient error leaves
// fail false so the item is not blocked for a network blip, but the citation
// is still unresolved and supports nothing.
type fetchResult struct {
	ok     bool
	fail   bool
	detail string
	text   string
}

// errRefused marks an address the guard refused.
var errRefused = errors.New("refused: the host resolves to a non-public address")

func (f *Fetcher) allow(a netip.Addr) bool {
	if f.Allow != nil {
		return f.Allow(a)
	}
	return PublicAddr(a)
}

func (f *Fetcher) lookup(ctx context.Context, host string) ([]netip.Addr, error) {
	if a, err := netip.ParseAddr(host); err == nil {
		return []netip.Addr{a}, nil
	}
	if f.Lookup != nil {
		return f.Lookup(ctx, host)
	}
	return net.DefaultResolver.LookupNetIP(ctx, "ip", host)
}

// resolveAllowed returns the host's addresses, or errRefused if any of them is
// not allowed: one private answer among public ones is still a way in.
func (f *Fetcher) resolveAllowed(ctx context.Context, host string) ([]netip.Addr, error) {
	addrs, err := f.lookup(ctx, host)
	if err != nil {
		return nil, err
	}
	if len(addrs) == 0 {
		return nil, fmt.Errorf("no address for %s", host)
	}
	for _, a := range addrs {
		if !f.allow(a) {
			return nil, errRefused
		}
	}
	return addrs, nil
}

func (f *Fetcher) client() *http.Client {
	dialer := &net.Dialer{Timeout: 10 * time.Second}
	tr := &http.Transport{
		Proxy:               nil, // a proxy would make the address check meaningless
		TLSClientConfig:     f.TLS,
		TLSHandshakeTimeout: 10 * time.Second,
		DialContext: func(ctx context.Context, network, addr string) (net.Conn, error) {
			host, port, err := net.SplitHostPort(addr)
			if err != nil {
				return nil, err
			}
			addrs, err := f.resolveAllowed(ctx, host)
			if err != nil {
				return nil, err
			}
			return dialer.DialContext(ctx, network, net.JoinHostPort(addrs[0].String(), port))
		},
	}
	timeout := f.Timeout
	if timeout == 0 {
		timeout = fetchTimeout
	}
	return &http.Client{
		Transport: tr,
		Timeout:   timeout,
		CheckRedirect: func(req *http.Request, via []*http.Request) error {
			if len(via) >= maxRedirects {
				return errors.New("too many redirects")
			}
			if req.URL.Scheme != "https" {
				return errors.New("redirected off https")
			}
			return nil
		},
	}
}

// Fetch GETs a web citation and returns its visible text.
func (f *Fetcher) Fetch(ctx context.Context, raw string) fetchResult {
	u, err := url.Parse(raw)
	if err != nil || u.Host == "" {
		return fetchResult{fail: true, detail: "not a URL"}
	}
	if u.Scheme != "https" {
		return fetchResult{fail: true, detail: "not https"}
	}
	if u.User != nil {
		return fetchResult{fail: true, detail: "URL carries credentials"}
	}
	// Check before the request so a refused host is never contacted at all.
	if _, err := f.resolveAllowed(ctx, u.Hostname()); err != nil {
		var dnsErr *net.DNSError
		if errors.As(err, &dnsErr) && dnsErr.IsNotFound {
			return fetchResult{fail: true, detail: "no such host"}
		}
		if errors.Is(err, errRefused) {
			return fetchResult{fail: true, detail: errRefused.Error()}
		}
		return fetchResult{detail: "lookup failed: " + err.Error()}
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, u.String(), nil)
	if err != nil {
		return fetchResult{fail: true, detail: "bad request: " + err.Error()}
	}
	req.Header.Set("User-Agent", "codedrip-citation-check/1")
	req.Header.Set("Accept", "text/html,text/plain;q=0.9,*/*;q=0.5")
	resp, err := f.client().Do(req)
	if err != nil {
		if errors.Is(err, errRefused) {
			return fetchResult{fail: true, detail: errRefused.Error()}
		}
		return fetchResult{detail: "fetch failed: " + err.Error()}
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode < 200 || resp.StatusCode > 299 {
		return fetchResult{fail: true, detail: fmt.Sprintf("status %d", resp.StatusCode)}
	}
	body, err := io.ReadAll(io.LimitReader(resp.Body, fetchMaxBytes))
	if err != nil {
		return fetchResult{detail: "read failed: " + err.Error()}
	}
	text := string(body)
	if ct := resp.Header.Get("Content-Type"); strings.Contains(ct, "html") || strings.Contains(text[:min(len(text), 512)], "<html") {
		text = visibleText(text)
	} else {
		text = collapse(text)
	}
	return fetchResult{ok: true, detail: fmt.Sprintf("status %d", resp.StatusCode), text: text}
}

var (
	dropBlocks = regexp.MustCompile(`(?is)<(script|style|noscript|svg|head|nav|footer)\b.*?</(script|style|noscript|svg|head|nav|footer)>`)
	tags       = regexp.MustCompile(`(?s)<[^>]*>`)
	spaces     = regexp.MustCompile(`[ \t\r\f\v]+`)
	blankLines = regexp.MustCompile(`\n\s*\n+`)
)

// visibleText is a page's text without markup, scripts or navigation. It does
// not need to be a faithful rendering, only the words a reader would see.
func visibleText(s string) string {
	s = dropBlocks.ReplaceAllString(s, " ")
	s = tags.ReplaceAllString(s, "\n")
	return collapse(html.UnescapeString(s))
}

func collapse(s string) string {
	s = spaces.ReplaceAllString(s, " ")
	s = blankLines.ReplaceAllString(s, "\n")
	return strings.TrimSpace(s)
}

// relevantText cuts a long reference down to the chunks that share the most
// words with the item, kept in page order. A vendor page is long and the
// checker needs the paragraph that states the claim, not the sidebar.
func relevantText(text string, about string, limit int) string {
	if len(text) <= limit {
		return text
	}
	const chunk = 1500
	want := wordSet(about)
	type part struct {
		at, score int
	}
	var parts []part
	for at := 0; at < len(text); at += chunk {
		end := min(len(text), at+chunk)
		score := 0
		for w := range wordSet(text[at:end]) {
			if want[w] {
				score++
			}
		}
		parts = append(parts, part{at, score})
	}
	keep := map[int]bool{}
	for budget := limit / chunk; budget > 0; budget-- {
		best := -1
		for i, p := range parts {
			if !keep[i] && (best < 0 || p.score > parts[best].score) {
				best = i
			}
		}
		if best < 0 {
			break
		}
		keep[best] = true
	}
	var b strings.Builder
	for i, p := range parts {
		if keep[i] {
			if b.Len() > 0 {
				b.WriteString("\n[...]\n")
			}
			b.WriteString(text[p.at:min(len(text), p.at+chunk)])
		}
	}
	return b.String()
}
