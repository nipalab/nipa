package grpc

import (
	"context"
	"net/http"
	"net/http/httptest"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
)

// fakeProbe is a probe sender whose answer and blocking the test controls.
type fakeProbe struct {
	calls   atomic.Int32
	answer  atomic.Bool
	release chan struct{}
	urls    chan string
}

func newFakeProbe(answer bool) *fakeProbe {
	f := &fakeProbe{release: make(chan struct{}), urls: make(chan string, 16)}
	f.answer.Store(answer)
	return f
}

func (f *fakeProbe) send(ctx context.Context, url string) bool {
	f.calls.Add(1)
	f.urls <- url
	select {
	case <-f.release:
	case <-ctx.Done():
		return false
	}
	return f.answer.Load()
}

func waitProbeIdle(t *testing.T, p *linkProber) {
	t.Helper()
	require.Eventually(t, func() bool {
		p.mu.Lock()
		defer p.mu.Unlock()
		return !p.running
	}, 5*time.Second, time.Millisecond)
}

func TestLinkProber_OneInFlightAndOnePerInterval(t *testing.T) {
	f := newFakeProbe(true)
	p := newLinkProber(f.send)
	var woken atomic.Int32
	p.onAlive = func() { woken.Add(1) }
	const peer = time.Hour // the interval: no second probe in this test

	p.request("http://h/a", "http://h", peer)
	require.Equal(t, "http://h/a", <-f.urls)
	p.request("http://h/b", "http://h", peer)
	require.Equal(t, int32(1), f.calls.Load(), "one probe in flight per pool")
	require.False(t, p.answeredSince("http://h", 0), "not answered yet")

	close(f.release)
	waitProbeIdle(t, p)
	require.True(t, p.answeredSince("http://h", 0))
	require.Equal(t, int32(1), woken.Load(), "an answer wakes the guards")
	p.request("http://h/c", "http://h", peer)
	require.Equal(t, int32(1), f.calls.Load(), "no second probe within the interval")
}

func TestLinkProber_NextProbeAfterTheInterval(t *testing.T) {
	f := newFakeProbe(false)
	close(f.release)
	p := newLinkProber(f.send)
	const peer = 20 * time.Millisecond
	p.request("http://h/a", "http://h", peer)
	waitProbeIdle(t, p)
	require.False(t, p.answeredSince("http://h", 0), "an unanswered probe proves nothing")
	time.Sleep(peer)
	p.request("http://h/a", "http://h", peer)
	waitProbeIdle(t, p)
	require.Equal(t, int32(2), f.calls.Load())
}

func TestLinkProber_TimesOutAtHalfTheThreshold(t *testing.T) {
	f := newFakeProbe(true) // never released: the host does not answer
	p := newLinkProber(f.send)
	started := time.Now()
	p.request("http://h/a", "http://h", 40*time.Millisecond)
	waitProbeIdle(t, p)
	require.GreaterOrEqual(t, time.Since(started), 20*time.Millisecond)
	require.False(t, p.answeredSince("http://h", 0))
	close(f.release)
}

func TestLinkProber_AnswersAreKeyedByHostAndTime(t *testing.T) {
	f := newFakeProbe(true)
	close(f.release)
	p := newLinkProber(f.send)
	before := monoNow()
	p.request("https://r2.example/x", "https://r2.example", time.Hour)
	waitProbeIdle(t, p)
	require.True(t, p.answeredSince("https://r2.example", before))
	require.False(t, p.answeredSince("https://r2.example", monoNow()+1), "a probe sent before the wait proves nothing about it")
	require.False(t, p.answeredSince("https://server.example", 0), "another host was not probed")
	require.False(t, p.answeredSince("", 0))

	p.request("", "", time.Nanosecond)
	p.request("http://h/a", "", time.Nanosecond)
	require.Equal(t, int32(1), f.calls.Load(), "nothing to probe without a URL and host")
}

func TestProbeHost(t *testing.T) {
	require.Equal(t, "https://acct.r2.cloudflarestorage.com", probeHost("https://acct.r2.cloudflarestorage.com/bucket/p/1/ab/cd?X-Amz-Signature=x"))
	require.Equal(t, "http://127.0.0.1:8080", probeHost("http://127.0.0.1:8080/api/chunks/o/p/ab?sig=x"))
	require.Empty(t, probeHost("/relative"))
	require.Empty(t, probeHost("http://[::1"))
}

func TestDownloadStallGuard_ProbesOnlyWithTheEarlyRestart(t *testing.T) {
	c := peerClient(time.Minute, time.Second, 1)
	on := newDownloadStallGuard(time.Minute, time.Second, c.downloads, "http://h:1/x", func() {})
	defer on.stop()
	require.Equal(t, "http://h:1", on.host)

	off := newDownloadStallGuard(time.Minute, 0, c.downloads, "http://h:1/x", func() {})
	defer off.stop()
	require.Empty(t, off.host, "early restart off: no probe")

	bare := newDownloadStallGuard(time.Minute, time.Second, newTransferPool(4, 1, 8), "http://h:1/x", func() {})
	defer bare.stop()
	require.Empty(t, bare.host, "a pool without a prober")
	bare.requestProbe() // no-op without a host
}

func TestSendProbe(t *testing.T) {
	var gotRange atomic.Value
	var remotes atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotRange.Store(r.Header.Get("Range"))
		remotes.Add(1)
		switch r.URL.Path {
		case "/redirect":
			http.Redirect(w, r, "/elsewhere", http.StatusFound)
		case "/expired":
			w.WriteHeader(http.StatusForbidden)
		default:
			w.WriteHeader(http.StatusPartialContent)
			_, _ = w.Write([]byte("x"))
		}
	}))
	t.Cleanup(srv.Close)
	c := NewClient(NewTransport(), nil)
	ctx := context.Background()

	require.True(t, c.sendProbe(ctx, srv.URL+"/obj"))
	require.Equal(t, probeRange, gotRange.Load())
	require.True(t, c.sendProbe(ctx, srv.URL+"/expired"), "any answer proves the host is alive")
	before := remotes.Load()
	require.True(t, c.sendProbe(ctx, srv.URL+"/redirect"))
	require.Equal(t, before+1, remotes.Load(), "a redirect is an answer, not followed")
	require.False(t, c.sendProbe(ctx, "://bad"))

	dead := httptest.NewServer(http.NotFoundHandler())
	deadURL := dead.URL
	dead.Close()
	require.False(t, c.sendProbe(ctx, deadURL), "a refused connection is no answer")

	transport := c.probeClient().Transport.(*http.Transport)
	require.True(t, transport.DisableKeepAlives, "every probe dials a fresh connection")
	require.False(t, c.http.Transport.(*http.Transport).DisableKeepAlives, "the transfer transport keeps its pool")
}

type countingRoundTripper struct{ calls atomic.Int32 }

func (r *countingRoundTripper) RoundTrip(req *http.Request) (*http.Response, error) {
	r.calls.Add(1)
	return &http.Response{StatusCode: http.StatusPartialContent, Body: http.NoBody, Request: req}, nil
}

func TestProbeClient_UsesTheTransferTransport(t *testing.T) {
	rt := &countingRoundTripper{}
	c := NewClient(NewTransport(), nil, WithHTTPClient(&http.Client{Transport: rt}))
	require.True(t, c.sendProbe(context.Background(), "http://storage.example/x"))
	require.Equal(t, int32(1), rt.calls.Load(), "a custom round tripper is used as is")

	c = NewClient(NewTransport(), nil, WithHTTPClient(&http.Client{}))
	require.NotSame(t, http.DefaultTransport, c.probeClient().Transport, "the default transport is cloned, not changed")
	require.True(t, c.probeClient().Transport.(*http.Transport).DisableKeepAlives)
}

func TestStallGuard_WakeChecksRightAway(t *testing.T) {
	pool := newTransferPool(4, 1, 8)
	keepPeersReceiving(t, pool)
	fired := make(chan struct{})
	var once sync.Once
	g := newPeerStallGuard(0, time.Hour, pool, func() { once.Do(func() { close(fired) }) })
	// Silent past the threshold while peers receive: the next check fires,
	// but the timer would only run in an hour.
	g.since.Store(monoNow() - int64(2*time.Hour))
	pool.wakeGuards()
	select {
	case <-fired:
	case <-time.After(5 * time.Second):
		t.Fatal("wake runs the check now")
	}
	g.stop()
	g.wake() // a stopped guard stays stopped
}
