package grpc

import (
	"context"
	"net/http"
	neturl "net/url"
	"sync"
	"time"
)

// probeRange is the Range header of a probe: the first byte of the object.
const probeRange = "bytes=0-0"

// linkProber tells "several downloads hung on a live link" from "the link
// paused". When every in-flight download of the pool has been silent past
// the early-restart threshold and nobody received anything, the stall guard
// asks it to probe the storage host of one stalled download: a GET of that
// download's URL for its first byte (Range: bytes=0-0) on a fresh
// connection. Any HTTP answer, whatever its status (206, 200, 403 for an
// expired signature, 429), proves the path to the host works; the guards of
// that host then restart early. No answer within the probe timeout means the
// link itself is silent, and the guards keep the absolute timeout as before.
//
// Probes are rate-limited per pool: one in flight at a time and at most one
// started per threshold of the guard asking (8 s by default). A probe is not a
// transfer: it moves no chunk bytes, never stamps the pool's progress and
// never reaches the tuner.
type linkProber struct {
	// send issues one probe of url and reports whether the host answered
	// within timeout.
	send func(ctx context.Context, url string) bool

	mu      sync.Mutex
	running bool
	// lastStart is the monoNow stamp of the latest probe start; started
	// says whether one ever started.
	lastStart int64
	started   bool
	// alive maps a host (scheme://host:port) to the monoNow stamp at which
	// the latest probe that host answered was sent.
	alive map[string]int64
	// onAlive runs after a probe was answered, without locks held.
	onAlive func()
}

func newLinkProber(send func(ctx context.Context, url string) bool) *linkProber {
	return &linkProber{send: send, alive: make(map[string]int64)}
}

// probeTimeout is how long a probe asked for by a guard with threshold peer
// may wait for the host to answer: half the threshold (4 s by default), far
// above what a live host needs for a connect, a TLS handshake and a header.
func probeTimeout(peer time.Duration) time.Duration {
	return peer / 2
}

// request starts a probe of url (whose host is host) for a guard with
// threshold peer, unless a probe is in flight or one started less than peer
// ago.
func (p *linkProber) request(url, host string, peer time.Duration) {
	if url == "" || host == "" {
		return
	}
	now := monoNow()
	p.mu.Lock()
	if p.running || (p.started && now-p.lastStart < int64(peer)) {
		p.mu.Unlock()
		return
	}
	p.running, p.started, p.lastStart = true, true, now
	p.mu.Unlock()

	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), probeTimeout(peer))
		answered := p.send(ctx, url)
		cancel()
		p.mu.Lock()
		p.running = false
		if answered && now > p.alive[host] {
			p.alive[host] = now
		}
		onAlive := p.onAlive
		p.mu.Unlock()
		if answered && onAlive != nil {
			onAlive()
		}
	}()
}

// answeredSince reports whether host answered a probe sent at or after the
// monoNow stamp at.
func (p *linkProber) answeredSince(host string, at int64) bool {
	if host == "" {
		return false
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	stamp, ok := p.alive[host]
	return ok && stamp >= at
}

// probeHost is the key a probe answer is recorded under: scheme and host of
// url, or "" when url cannot be parsed (no probe then).
func probeHost(url string) string {
	u, err := neturl.Parse(url)
	if err != nil || u.Host == "" {
		return ""
	}
	return u.Scheme + "://" + u.Host
}

// sendProbe asks url for its first byte on a fresh connection and reports
// whether any HTTP response arrived before ctx ended. The body is not read:
// closing it drops the connection, which keep-alives are off for.
func (c *Client) sendProbe(ctx context.Context, url string) bool {
	request, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		return false
	}
	request.Header.Set("Range", probeRange)
	res, err := c.probeClient().Do(request)
	if err != nil {
		return false
	}
	_ = res.Body.Close()
	return true
}

// probeClient is the HTTP client of liveness probes: the transfer client's
// transport without keep-alives, so a probe always dials a fresh connection
// instead of riding an idle one that may be as dead as the hung downloads,
// and without following redirects (any answer is enough).
func (c *Client) probeClient() *http.Client {
	c.probeOnce.Do(func() {
		rt := c.http.Transport
		if rt == nil {
			rt = http.DefaultTransport
		}
		if t, ok := rt.(*http.Transport); ok {
			t = t.Clone()
			t.DisableKeepAlives = true
			rt = t
		}
		c.probeHTTP = &http.Client{
			Transport: rt,
			CheckRedirect: func(*http.Request, []*http.Request) error {
				return http.ErrUseLastResponse
			},
		}
	})
	return c.probeHTTP
}
