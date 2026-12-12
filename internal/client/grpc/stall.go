package grpc

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptrace"
	"sync"
	"sync/atomic"
	"time"
)

var errTransferStalled = errors.New("chunk transfer stalled")

const (
	// defaultPeerStallTimeout is how long one download may wait for data
	// while other downloads of the same client keep receiving before it is
	// cancelled and restarted on a fresh connection. A live TCP connection is
	// silent that long only after several retransmission timeouts in a row
	// (1+2+4 s with a 1 s RTO), while every other connection still delivers;
	// a hung request or a dead connection is the likely cause, and restarting
	// it costs at most the bytes it received.
	defaultPeerStallTimeout = 8 * time.Second
	// maxPeerStallRestarts bounds the early restarts of one transfer. They
	// do not spend the transfer's failure budget, so a link whose
	// connections are starved unevenly cannot fail a transfer through them;
	// each restart doubles the threshold, and once the budget is spent only
	// the absolute stall timeout applies.
	maxPeerStallRestarts = 2
	// minStallCheck keeps the guard's re-armed timer from spinning.
	minStallCheck = time.Millisecond
	// progressResolution bounds how often a pool's progress stamp is
	// written, so many concurrent readers do not contend on it.
	progressResolution = time.Millisecond
)

// monoEpoch anchors monoNow: time.Since reads the monotonic clock, so stamps
// taken from it are immune to wall clock jumps and fit an atomic int64.
var monoEpoch = time.Now()

func monoNow() int64 {
	return int64(time.Since(monoEpoch))
}

// stallKind says which limit cancelled a transfer.
type stallKind int

const (
	// stallAbsolute: the absolute timeout ran out.
	stallAbsolute stallKind = iota
	// stallPeers: an early restart while other downloads were receiving.
	stallPeers
	// stallLone: an early restart while no other download was stalled
	// (the transfer was alone, or the tail of a batch).
	stallLone
	// stallProbed: an early restart while other downloads were silent too
	// but a probe showed the storage host answering (several requests hung
	// on a live link, not a paused link).
	stallProbed
)

// stallError is a transfer the stall guard cancelled.
type stallError struct {
	silent time.Duration
	kind   stallKind
}

func (e *stallError) Error() string {
	switch e.kind {
	case stallPeers:
		return fmt.Sprintf("%v: no data for %s while other downloads were receiving", errTransferStalled, e.silent)
	case stallLone:
		return fmt.Sprintf("%v: no data for %s while no other download was stalled", errTransferStalled, e.silent)
	case stallProbed:
		return fmt.Sprintf("%v: no data for %s while the storage host answered a probe", errTransferStalled, e.silent)
	}
	return fmt.Sprintf("%v: no data for %s", errTransferStalled, e.silent)
}

func (e *stallError) Unwrap() error { return errTransferStalled }

// earlyStall returns the kind of an early restart (stallPeers, stallLone or
// stallProbed) in err; ok is false for any other error, the absolute stall included.
func earlyStall(err error) (kind stallKind, ok bool) {
	var stall *stallError
	if errors.As(err, &stall) && stall.kind != stallAbsolute {
		return stall.kind, true
	}
	return stallAbsolute, false
}

type peerStallRestartsKey struct{}

// withPeerStallRestarts tells the attempt run under ctx how many early
// restarts its transfer already spent (retryTransfer sets it).
func withPeerStallRestarts(ctx context.Context, restarts int) context.Context {
	return context.WithValue(ctx, peerStallRestartsKey{}, restarts)
}

// peerStallFor is the early-restart threshold of the attempt run under ctx:
// the client's threshold doubled per restart already spent, or 0 (off) once
// maxPeerStallRestarts are spent or the client disabled it.
func (c *Client) peerStallFor(ctx context.Context) time.Duration {
	restarts, _ := ctx.Value(peerStallRestartsKey{}).(int)
	if c.peerStallTimeout <= 0 || restarts >= maxPeerStallRestarts {
		return 0
	}
	return c.peerStallTimeout << restarts
}

// stallGuard cancels a transfer that waits for the network without progress.
// It only counts time the transfer actually waits: from the request until the
// response arrives, while a read of the response body is blocked (download),
// or while the transport writes the request body (upload). Time the consumer
// spends elsewhere (writing a chunk to disk) is not a stall.
//
// Two limits apply to one wait:
//   - timeout: no progress for that long cancels the transfer whatever else
//     happens (60 s by default);
//   - peer (downloads only): no progress for that long cancels the transfer
//     early unless the pool shows a pause of the whole link. It restarts
//     (stallProbed) when a probe of its host, sent at least peer/2 after this
//     wait began, was answered (checked first: peers that progressed since
//     are then the restarts that probe released); otherwise when other downloads of the pool received bytes at least peer/2 after
//     this wait began (stallPeers: the link is alive, this request is not),
//     or else when no other in-flight download of the pool has been waiting
//     for at least peer/2 itself (stallLone: alone, or the tail of a batch
//     whose other transfers finished). Only when other downloads are silent
//     too, and none received anything meanwhile, is the link in doubt: a
//     VPN pause or a dropped Wi-Fi (a restart would not help), or several
//     requests hung at once on a live link (the tail of a batch). The guard
//     then asks the pool's prober to probe its storage host on a fresh
//     connection (linkProber): when the host answers a probe sent at least
//     peer/2 after this wait began, the transfer restarts (stallProbed);
//     until then it keeps waiting, up to the full timeout. The condition is
//     re-evaluated every peer/4 after the threshold (and right away when a
//     probe is answered), so a wait that began among peers and became the
//     last one in flight is restarted at the next check.
type stallGuard struct {
	body    io.ReadCloser
	timeout time.Duration
	peer    time.Duration
	pool    *transferPool
	cancel  context.CancelFunc
	// url is the request's URL and host its probe key (probeHost), used to
	// probe the storage host; empty for guards without a probe.
	url, host string

	// since is the monoNow stamp of the latest progress or of the start of
	// the current wait; waiting is set while the transfer waits.
	since   atomic.Int64
	waiting atomic.Bool
	fired   atomic.Pointer[stallError]

	mu    sync.Mutex
	timer *time.Timer
	done  bool
}

// newStallGuard guards a transfer with the absolute timeout only.
func newStallGuard(timeout time.Duration, cancel context.CancelFunc) *stallGuard {
	return newPeerStallGuard(timeout, 0, nil, cancel)
}

// newPeerStallGuard guards a transfer with the absolute timeout and, when
// pool is set and peer is below the timeout, the early restart against the
// pool's progress. The guard starts waiting right away.
func newPeerStallGuard(timeout, peer time.Duration, pool *transferPool, cancel context.CancelFunc) *stallGuard {
	return newDownloadStallGuard(timeout, peer, pool, "", cancel)
}

// newDownloadStallGuard is newPeerStallGuard for a download of url: when the
// early restart is on, a silent link in doubt is probed at url's host.
func newDownloadStallGuard(timeout, peer time.Duration, pool *transferPool, url string, cancel context.CancelFunc) *stallGuard {
	if pool == nil || peer <= 0 || (timeout > 0 && peer >= timeout) {
		peer = 0
	}
	g := &stallGuard{timeout: timeout, peer: peer, pool: pool, cancel: cancel}
	if peer > 0 && pool.prober != nil {
		g.url, g.host = url, probeHost(url)
	}
	g.since.Store(monoNow())
	g.waiting.Store(true)
	if g.peer > 0 {
		pool.track(g)
	}
	if first := g.firstCheck(); first > 0 {
		g.mu.Lock()
		g.timer = time.AfterFunc(first, g.check)
		g.mu.Unlock()
	}
	return g
}

// firstCheck is the shorter enabled limit, 0 when the guard is off.
func (g *stallGuard) firstCheck() time.Duration {
	switch {
	case g.peer > 0:
		return g.peer
	case g.timeout > 0:
		return g.timeout
	}
	return 0
}

func (g *stallGuard) armed() bool {
	return g.timeout > 0 || g.peer > 0
}

// check runs on the guard's timer: it cancels a stalled transfer or re-arms
// the timer for the next limit that could be reached.
func (g *stallGuard) check() {
	g.mu.Lock()
	defer g.mu.Unlock()
	if g.done {
		return
	}
	next := g.firstCheck()
	if g.waiting.Load() {
		// Load the pool stamp before the guard's own: progress stores them
		// in the reverse order (since, then pool), so a pool stamp that
		// already holds this guard's latest bytes implies since holds them
		// too. Loading since first would let bytes landing in between pass
		// the guard's own progress off as other downloads receiving.
		var poolProgress int64
		if g.peer > 0 {
			poolProgress = g.pool.progress.Load()
		}
		since := g.since.Load()
		silent := time.Duration(monoNow() - since)
		if g.timeout > 0 && silent >= g.timeout {
			g.fire(&stallError{silent: g.timeout})
			return
		}
		next = g.timeout - silent
		if g.peer > 0 {
			if silent >= g.peer {
				switch {
				case g.hostAnswered(since):
					// Checked before peersProgressed: a probe the host
					// answered after this wait began means every download
					// was silent and the host alive, so these requests hung.
					// The "peers" that progressed since are then the
					// restarts of the siblings this very probe released,
					// not contention to relieve with a lower limit.
					g.fire(&stallError{silent: g.peer, kind: stallProbed})
					return
				case g.peersProgressed(since, poolProgress):
					g.fire(&stallError{silent: g.peer, kind: stallPeers})
					return
				case !g.pool.othersSilent(g, int64(g.peer/2)):
					g.fire(&stallError{silent: g.peer, kind: stallLone})
					return
				}
				// Other downloads are silent too: the link may be paused for
				// everyone. Probe the host, and poll for either to change
				// while this one waits.
				g.requestProbe()
				next = g.peer / 4
			} else {
				next = g.peer - silent
			}
			if g.timeout > 0 {
				next = min(next, g.timeout-silent)
			}
		}
	}
	g.timer.Reset(max(next, minStallCheck))
}

// peersProgressed reports whether other transfers of the pool received bytes
// at least peer/2 after this wait began: the link is alive, this transfer is
// not. A pause of the whole link stops every transfer within moments, so it
// never satisfies this. poolProgress is the pool's stamp, loaded before since
// (see check).
func (g *stallGuard) peersProgressed(since, poolProgress int64) bool {
	return poolProgress-since >= int64(g.peer/2)
}

// hostAnswered reports whether the guard's storage host answered a probe
// sent at least peer/2 after this wait began (since): the path to the host
// works while this transfer is silent, so its request hung.
func (g *stallGuard) hostAnswered(since int64) bool {
	return g.host != "" && g.pool.prober.answeredSince(g.host, since+int64(g.peer/2))
}

// requestProbe asks the pool's prober to probe the guard's host; the prober
// drops the request while a probe is in flight or one started recently.
func (g *stallGuard) requestProbe() {
	if g.host != "" {
		g.pool.prober.request(g.url, g.host, g.peer)
	}
}

// wake makes a guard that is still armed check right away.
func (g *stallGuard) wake() {
	g.mu.Lock()
	defer g.mu.Unlock()
	if !g.done && g.timer != nil {
		g.timer.Reset(minStallCheck)
	}
}

// fire cancels the transfer; the caller holds mu.
func (g *stallGuard) fire(stall *stallError) {
	g.done = true
	g.fired.Store(stall)
	if g.peer > 0 {
		g.pool.untrack(g)
	}
	g.cancel()
}

// silentFor reports whether the guard has been waiting for the network for
// at least d at now.
func (g *stallGuard) silentFor(now, d int64) bool {
	return g.waiting.Load() && now-g.since.Load() >= d
}

// startWait marks the transfer as waiting for the network from now on.
func (g *stallGuard) startWait() {
	g.since.Store(monoNow())
	g.waiting.Store(true)
}

// progress records bytes moved, for this transfer and its pool. It stores
// since before the pool stamp; check loads them in the reverse order to get
// a consistent pair without a lock, so keep this order.
func (g *stallGuard) progress() {
	now := monoNow()
	g.since.Store(now)
	if g.pool != nil {
		g.pool.noteProgress(now)
	}
}

// idle marks the transfer as not waiting for the network.
func (g *stallGuard) idle() {
	g.waiting.Store(false)
}

func (g *stallGuard) explain(err error) error {
	if err != nil {
		if stall := g.fired.Load(); stall != nil {
			return stall
		}
	}
	return err
}

func (g *stallGuard) stop() {
	g.mu.Lock()
	g.done = true
	if g.timer != nil {
		g.timer.Stop()
	}
	g.mu.Unlock()
	if g.peer > 0 {
		g.pool.untrack(g)
	}
	g.cancel()
}

func (g *stallGuard) Read(p []byte) (int, error) {
	g.startWait()
	n, err := g.body.Read(p)
	if n > 0 {
		g.progress()
	}
	g.idle()
	if err != nil && !errors.Is(err, io.EOF) {
		err = g.explain(err)
	}
	return n, err
}

func (g *stallGuard) Close() error {
	g.stop()
	return g.body.Close()
}

// traceUpload ends the guard's wait once the transport wrote the whole
// request, body included and flushed: from then on the response-header
// timeout bounds the wait for the answer.
func (g *stallGuard) traceUpload(ctx context.Context) context.Context {
	return httptrace.WithClientTrace(ctx, &httptrace.ClientTrace{
		WroteRequest: func(info httptrace.WroteRequestInfo) {
			if info.Err == nil {
				g.idle()
			}
		},
	})
}

// setUploadBody gives the request a body of exactly size bytes from open,
// which must return a fresh reader each time (a redirect or retried
// connection replays the body). When the guard is armed it also watches the
// transport read the body: the transport asks for more only after it wrote
// what it had, so no read for the timeout means the connection stopped taking
// bytes, and a replayed body starts a new wait.
func (g *stallGuard) setUploadBody(request *http.Request, size int64, open func() io.Reader) {
	request.ContentLength = size
	if size == 0 {
		request.Body = http.NoBody
		request.GetBody = func() (io.ReadCloser, error) { return http.NoBody, nil }
		return
	}
	body := func() io.ReadCloser {
		if !g.armed() {
			return io.NopCloser(open())
		}
		return &uploadBody{guard: g, r: open()}
	}
	request.Body = body()
	request.GetBody = func() (io.ReadCloser, error) {
		g.startWait()
		return body(), nil
	}
}

// uploadBody is a request body whose reads count as upload progress.
type uploadBody struct {
	guard *stallGuard
	r     io.Reader
}

func (b *uploadBody) Read(p []byte) (int, error) {
	n, err := b.r.Read(p)
	if n > 0 {
		b.guard.progress()
	}
	return n, err
}

func (b *uploadBody) Close() error { return nil }
