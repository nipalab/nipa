package grpc

import (
	"bytes"
	"context"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"runtime"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/nipalab/nipa/internal/client/domain"
	serverDomain "github.com/nipalab/nipa/internal/domain"
)

// hangMode is where a hangServer stops answering.
type hangMode int

const (
	hangBeforeHeaders hangMode = iota
	hangAfterHeaders
	hangMidBody
)

func (m hangMode) String() string {
	return [...]string{"before headers", "after headers", "mid body"}[m]
}

// hangServer serves data (honouring a Range header) and hangs its first
// hangFor requests at mode (a liveness probe before its headers). It logs each request's remote address, Range
// header and arrival time.
type hangServer struct {
	*httptest.Server
	requests atomic.Int32

	mu      sync.Mutex
	remotes []string
	ranges  []string
	arrived []time.Time
}

func newHangServer(t *testing.T, data []byte, mode hangMode, hangFor int32) *hangServer {
	t.Helper()
	s := &hangServer{}
	release := make(chan struct{})
	s.Server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		n := s.requests.Add(1)
		s.mu.Lock()
		s.remotes = append(s.remotes, r.RemoteAddr)
		s.ranges = append(s.ranges, r.Header.Get("Range"))
		s.arrived = append(s.arrived, time.Now())
		s.mu.Unlock()

		body, status := data, http.StatusOK
		if spec, ok := strings.CutPrefix(r.Header.Get("Range"), "bytes="); ok {
			from, to, _ := strings.Cut(spec, "-")
			start, _ := strconv.Atoi(from)
			end, _ := strconv.Atoi(to)
			body, status = data[start:end+1], http.StatusPartialContent
		}
		hang := func() {
			select {
			case <-release:
			case <-r.Context().Done():
			}
		}
		// A hung probe never answers: a paused link sends no headers on a
		// fresh connection, whatever the transfers already in flight got.
		if n <= hangFor && (mode == hangBeforeHeaders || r.Header.Get("Range") == probeRange) {
			hang()
			return
		}
		w.Header().Set("Content-Length", strconv.Itoa(len(body)))
		w.WriteHeader(status)
		if n > hangFor {
			_, _ = w.Write(body)
			return
		}
		if mode == hangMidBody {
			_, _ = w.Write(body[:len(body)*6/10])
		}
		w.(http.Flusher).Flush()
		hang()
	}))
	t.Cleanup(func() {
		close(release)
		s.Close()
	})
	return s
}

func (s *hangServer) log() (remotes, ranges []string, arrived []time.Time) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return slicesClone(s.remotes), slicesClone(s.ranges), slicesClone(s.arrived)
}

func slicesClone[T any](s []T) []T {
	return append([]T(nil), s...)
}

// peerClient is a client whose absolute stall timeout is far beyond what a
// test waits, so only the early restart can rescue a hung download in time.
func peerClient(absolute, peer time.Duration, attempts int) *Client {
	c := stallClient(absolute, attempts)
	c.peerStallTimeout = peer
	return c
}

// keepPeersReceiving stands in for other downloads of the pool that keep
// receiving bytes for the whole test.
func keepPeersReceiving(t *testing.T, pool *transferPool) {
	t.Helper()
	stop, done := make(chan struct{}), make(chan struct{})
	go func() {
		defer close(done)
		tick := time.NewTicker(2 * time.Millisecond)
		defer tick.Stop()
		for {
			select {
			case <-stop:
				return
			case <-tick.C:
				pool.noteProgress(monoNow())
			}
		}
	}()
	t.Cleanup(func() {
		close(stop)
		<-done
	})
}

// downloadKind runs one download job of a kind against url and returns what
// was delivered per hash.
type downloadKind struct {
	name string
	run  func(t *testing.T, c *Client, url string) (map[serverDomain.Hash][]byte, error)
}

var (
	stallPack  = bytes.Repeat([]byte("0123456789"), 40) // 400 bytes
	stallPartA = rangePart{hash: testChunkHash(0xa1), offset: 50, length: 100}
	stallPartB = rangePart{hash: testChunkHash(0xa2), offset: 150, length: 100}
)

var downloadKinds = []downloadKind{
	{name: "loose chunk", run: func(t *testing.T, c *Client, url string) (map[serverDomain.Hash][]byte, error) {
		got := newDeliveries()
		_, err := c.downloadChunk(context.Background(), &chunkSink{fn: got.sink}, chunkTransfer{hash: testChunkHash(0xa0), url: url})
		return got.data, err
	}},
	{name: "streamed chunk", run: func(t *testing.T, c *Client, url string) (map[serverDomain.Hash][]byte, error) {
		h := testChunkHash(0xa0)
		rec := newStreamRecorder(h)
		_, err := c.streamChunk(context.Background(), rec.stream(), chunkTransfer{hash: h, url: url})
		return rec.data, err
	}},
	{name: "pack range", run: func(t *testing.T, c *Client, url string) (map[serverDomain.Hash][]byte, error) {
		got := newDeliveries()
		_, err := c.downloadRange(context.Background(), nil, &chunkSink{fn: got.sink}, chunkTransfer{url: url, ranges: []rangePart{stallPartA, stallPartB}})
		for h, n := range got.seen {
			require.Equal(t, 1, n, "chunk %s delivered once", h)
		}
		return got.data, err
	}},
}

func wantDownload(kind string) map[serverDomain.Hash][]byte {
	if kind == "pack range" {
		return map[serverDomain.Hash][]byte{
			stallPartA.hash: stallPack[stallPartA.offset:stallPartA.end()],
			stallPartB.hash: stallPack[stallPartB.offset:stallPartB.end()],
		}
	}
	return map[serverDomain.Hash][]byte{testChunkHash(0xa0): stallPack}
}

func TestPeerStall_RestartsAHungDownloadInSeconds(t *testing.T) {
	for _, kind := range downloadKinds {
		for _, mode := range []hangMode{hangBeforeHeaders, hangAfterHeaders, hangMidBody} {
			t.Run(kind.name+"/"+mode.String(), func(t *testing.T) {
				srv := newHangServer(t, stallPack, mode, 1)
				// One attempt: the restart must not spend the failure budget.
				c := peerClient(time.Minute, 60*time.Millisecond, 1)
				keepPeersReceiving(t, c.downloads)

				started := time.Now()
				got, err := kind.run(t, c, srv.URL)
				elapsed := time.Since(started)
				require.NoError(t, err)
				require.Equal(t, wantDownload(kind.name), got)
				require.Less(t, elapsed, 5*time.Second, "cut after the peer threshold, not the minute")

				remotes, ranges, _ := srv.log()
				require.Len(t, remotes, 2, "the hung attempt and its restart")
				require.NotEqual(t, remotes[0], remotes[1], "the restart opens a fresh connection")
				if kind.name == "pack range" {
					first := fmt.Sprintf("bytes=%d-%d", stallPartA.offset, stallPartB.end()-1)
					require.Equal(t, first, ranges[0])
					if mode == hangMidBody {
						// 60% of 200 bytes arrived: part A is delivered, the
						// restart asks for part B only.
						require.Equal(t, fmt.Sprintf("bytes=%d-%d", stallPartB.offset, stallPartB.end()-1), ranges[1])
					} else {
						require.Equal(t, first, ranges[1])
					}
				}
				require.Equal(t, defaultDownloadWorkers/2, c.downloads.limiter.currentLimit(), "a restart reaches the tuner like any stall")
			})
		}
	}
}

// runConcurrently runs n downloads of kind against url at once and returns
// their errors, checking the content of every one that succeeded.
func runConcurrently(t *testing.T, kind downloadKind, c *Client, url string, n int) []error {
	t.Helper()
	var wg sync.WaitGroup
	errs := make([]error, n)
	for i := range errs {
		wg.Add(1)
		go func() {
			defer wg.Done()
			got, err := kind.run(t, c, url)
			if err == nil && !bytes.Equal(got[firstHash(got)], wantDownload(kind.name)[firstHash(got)]) {
				err = fmt.Errorf("wrong content")
			}
			errs[i] = err
		}()
	}
	wg.Wait()
	return errs
}

// splitProbes separates a hangServer's log into probes (Range bytes=0-0)
// and download requests.
func splitProbes(s *hangServer) (probes, downloads []string) {
	remotes, ranges, _ := s.log()
	for i, r := range ranges {
		if r == probeRange {
			probes = append(probes, remotes[i])
		} else {
			downloads = append(downloads, remotes[i])
		}
	}
	return probes, downloads
}

func TestPeerStall_SeveralHungOnALiveHostRestartEarly(t *testing.T) {
	for _, hung := range []int{2, 3} {
		for _, kind := range downloadKinds {
			for _, mode := range []hangMode{hangBeforeHeaders, hangAfterHeaders, hangMidBody} {
				t.Run(fmt.Sprintf("%d hung/%s/%s", hung, kind.name, mode), func(t *testing.T) {
					// The first requests all hang and nothing else is in
					// flight: every download sees the others silent and no
					// progress, as on a paused link. The host still answers
					// a fresh request, so it is not one.
					srv := newHangServer(t, stallPack, mode, int32(hung))
					// One attempt: the restarts must not spend the failure budget.
					c := peerClient(time.Minute, 250*time.Millisecond, 1)

					started := time.Now()
					errs := runConcurrently(t, kind, c, srv.URL, hung)
					for _, err := range errs {
						require.NoError(t, err)
					}
					require.Less(t, time.Since(started), 5*time.Second, "restarted after the threshold, not the minute")
					probes, downloads := splitProbes(srv)
					require.Len(t, downloads, 2*hung, "each hung request and its restart")
					require.NotEmpty(t, probes)
					require.LessOrEqual(t, len(probes), 2, "one probe answers for all of them")
					hungConns := uniq(downloads[:hung])
					require.Len(t, hungConns, hung)
					for _, remote := range downloads[hung:] {
						require.NotContains(t, hungConns, remote, "no restart rides a hung connection")
					}
					require.Equal(t, defaultDownloadWorkers, c.downloads.limiter.currentLimit(), "a probed restart does not cut concurrency")
				})
			}
		}
	}
}

func uniq(s []string) map[string]struct{} {
	m := make(map[string]struct{}, len(s))
	for _, v := range s {
		m[v] = struct{}{}
	}
	return m
}

func TestPeerStall_PausedLinkWaitsForTheAbsoluteTimeout(t *testing.T) {
	for _, kind := range downloadKinds {
		for _, mode := range []hangMode{hangBeforeHeaders, hangMidBody} {
			t.Run(kind.name+"/"+mode.String(), func(t *testing.T) {
				// Every request to the host hangs, the probes too: two
				// downloads in flight, both silent, nobody receiving. A VPN
				// pause looks like this.
				srv := newHangServer(t, stallPack, mode, 1000)
				// peer/2 is the jitter two downloads' first bytes may arrive
				// apart before one counts as progress after the other's wait;
				// keep it well above what a loaded runner schedules.
				const peer, absolute = 100 * time.Millisecond, 500 * time.Millisecond
				c := peerClient(absolute, peer, 1)
				// Count the probes the guards asked for: a probe's timeout
				// is peer/2, short enough that on a starved runner the
				// request may never reach the server before it is dropped.
				var attempts atomic.Int32
				send := c.downloads.prober.send
				c.downloads.prober.send = func(ctx context.Context, url string) bool {
					attempts.Add(1)
					return send(ctx, url)
				}
				// The others received a moment ago, then the link went quiet.
				c.downloads.noteProgress(monoNow())

				started := time.Now()
				errs := runConcurrently(t, kind, c, srv.URL, 2)
				elapsed := time.Since(started)
				for _, err := range errs {
					require.ErrorIs(t, err, errTransferStalled)
					require.ErrorContains(t, err, "no data for 500ms", "no early restart on a paused link")
				}
				require.GreaterOrEqual(t, elapsed, absolute)
				probes, downloads := splitProbes(srv)
				require.Len(t, downloads, 2, "no restart before the absolute timeout")
				require.NotZero(t, attempts.Load(), "the silent link was probed")
				// At most one probe per threshold, plus slack for the timers.
				require.LessOrEqual(t, int(attempts.Load()), int(elapsed/peer)+1)
				require.LessOrEqual(t, len(probes), int(attempts.Load()))
				require.Equal(t, defaultDownloadWorkers/2, c.downloads.limiter.currentLimit(), "the absolute stall reaches the tuner as before")
			})
		}
	}
}

func TestPeerStall_HungOnALiveHostRestartsAreBounded(t *testing.T) {
	// Downloads of the object always hang, probes always answer.
	var downloads atomic.Int32
	var mu sync.Mutex
	var arrived []time.Time
	release := make(chan struct{})
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Range") == probeRange {
			w.WriteHeader(http.StatusPartialContent)
			return
		}
		downloads.Add(1)
		mu.Lock()
		arrived = append(arrived, time.Now())
		mu.Unlock()
		select {
		case <-release:
		case <-r.Context().Done():
		}
	}))
	t.Cleanup(func() {
		close(release)
		srv.Close()
	})
	const peer, absolute = 30 * time.Millisecond, 400 * time.Millisecond
	c := peerClient(absolute, peer, 1)

	started := time.Now()
	errs := runConcurrently(t, downloadKinds[0], c, srv.URL, 2)
	for _, err := range errs {
		require.ErrorIs(t, err, errTransferStalled)
		require.ErrorContains(t, err, "no data for 400ms", "after two early restarts only the absolute limit applies")
	}
	require.GreaterOrEqual(t, time.Since(started), peer+2*peer+absolute)
	require.Equal(t, int32(2*(maxPeerStallRestarts+1)), downloads.Load(), "two early restarts per download, then the failure budget of one")
	require.Equal(t, defaultDownloadWorkers/2, c.downloads.limiter.currentLimit(), "only the absolute stalls reach the tuner")
}

func TestPeerStall_NoProbeWhenEarlyRestartsAreOff(t *testing.T) {
	srv := newHangServer(t, stallPack, hangBeforeHeaders, 2)
	const absolute = 200 * time.Millisecond
	// A threshold at the absolute timeout turns the early restart off.
	c := peerClient(absolute, absolute, 1)

	errs := runConcurrently(t, downloadKinds[0], c, srv.URL, 2)
	for _, err := range errs {
		require.ErrorContains(t, err, "no data for 200ms")
	}
	probes, downloads := splitProbes(srv)
	require.Empty(t, probes)
	require.Len(t, downloads, 2)
}

func TestPeerStall_SeveralHungAtTheTailOfABatchRestartEarly(t *testing.T) {
	var hungRequests atomic.Int32
	release := make(chan struct{})
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Range") == probeRange {
			// A probe: the host is alive.
			w.Header().Set("Content-Range", fmt.Sprintf("bytes 0-0/%d", len(stallPack)))
			w.WriteHeader(http.StatusPartialContent)
			_, _ = w.Write(stallPack[:1])
			return
		}
		if !strings.Contains(r.URL.Path, "/hung") || hungRequests.Add(1) > 3 {
			_, _ = w.Write(stallPack)
			return
		}
		// Three requests hang at once while every other one finishes.
		select {
		case <-release:
		case <-r.Context().Done():
		}
	}))
	t.Cleanup(func() {
		close(release)
		srv.Close()
	})
	// peer/2 must outlast the batch's other downloads finishing on a loaded
	// runner: bytes arriving later than that after a hung wait began are
	// progress by peers, which cuts concurrency.
	c := peerClient(time.Minute, 400*time.Millisecond, 1)
	var jobs []chunkTransfer
	for i := range 3 {
		jobs = append(jobs, chunkTransfer{hash: testChunkHash(byte(0xb4 + i)), url: fmt.Sprintf("%s/hung/%d", srv.URL, i)})
	}
	for i := range 16 {
		jobs = append(jobs, chunkTransfer{hash: testChunkHash(byte(0xd0 + i)), url: srv.URL + "/ok"})
	}

	got := newDeliveries()
	started := time.Now()
	require.NoError(t, c.getChunks(context.Background(), jobs, got.sink))
	require.Less(t, time.Since(started), 5*time.Second, "the hung tail is not left to the absolute timeout")
	require.Equal(t, int32(6), hungRequests.Load(), "each hung request restarted once")
	for _, job := range jobs {
		require.Equal(t, 1, got.seen[job.hash], "chunk %s delivered once", job.hash)
		require.Equal(t, stallPack, got.data[job.hash])
	}
	require.Equal(t, defaultDownloadWorkers, c.downloads.limiter.currentLimit())
}

func firstHash(m map[serverDomain.Hash][]byte) serverDomain.Hash {
	for h := range m {
		return h
	}
	return serverDomain.Hash{}
}

func TestPeerStall_LoneHungDownloadRestartsEarly(t *testing.T) {
	for _, kind := range downloadKinds {
		for _, mode := range []hangMode{hangBeforeHeaders, hangAfterHeaders, hangMidBody} {
			t.Run(kind.name+"/"+mode.String(), func(t *testing.T) {
				srv := newHangServer(t, stallPack, mode, 1)
				c := peerClient(time.Minute, 60*time.Millisecond, 1)
				// No other download at all: a single-file fetch.

				started := time.Now()
				got, err := kind.run(t, c, srv.URL)
				require.NoError(t, err)
				require.Equal(t, wantDownload(kind.name), got)
				require.Less(t, time.Since(started), 5*time.Second)
				remotes, _, _ := srv.log()
				require.Len(t, remotes, 2)
				require.NotEqual(t, remotes[0], remotes[1], "the restart opens a fresh connection")
				require.Equal(t, defaultDownloadWorkers, c.downloads.limiter.currentLimit(), "a lone restart does not cut concurrency")
			})
		}
	}
}

func TestPeerStall_HungTailOfABatchRestartsEarly(t *testing.T) {
	for _, mode := range []hangMode{hangBeforeHeaders, hangAfterHeaders, hangMidBody} {
		t.Run(mode.String(), func(t *testing.T) {
			var hungRequests atomic.Int32
			release := make(chan struct{})
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if !strings.HasSuffix(r.URL.Path, "/hung") || hungRequests.Add(1) > 1 {
					_, _ = w.Write(stallPack)
					return
				}
				// The tail: every other download finishes while this waits.
				if mode != hangBeforeHeaders {
					w.Header().Set("Content-Length", strconv.Itoa(len(stallPack)))
					w.WriteHeader(http.StatusOK)
					if mode == hangMidBody {
						_, _ = w.Write(stallPack[:100])
					}
					w.(http.Flusher).Flush()
				}
				select {
				case <-release:
				case <-r.Context().Done():
				}
			}))
			t.Cleanup(func() {
				close(release)
				srv.Close()
			})
			c := peerClient(time.Minute, 60*time.Millisecond, 1)
			hung := testChunkHash(0xb2)
			jobs := []chunkTransfer{{hash: hung, url: srv.URL + "/hung"}}
			for i := range 16 {
				jobs = append(jobs, chunkTransfer{hash: testChunkHash(byte(0xd0 + i)), url: srv.URL + "/ok"})
			}

			got := newDeliveries()
			started := time.Now()
			require.NoError(t, c.getChunks(context.Background(), jobs, got.sink))
			require.Less(t, time.Since(started), 5*time.Second, "the tail is not left to the absolute timeout")
			require.Equal(t, int32(2), hungRequests.Load())
			for _, job := range jobs {
				require.Equal(t, 1, got.seen[job.hash], "chunk %s delivered once", job.hash)
			}
			require.Equal(t, stallPack, got.data[hung])
		})
	}
}

func TestPeerStall_LoneDownloadOnASilentLinkIsBounded(t *testing.T) {
	for _, kind := range downloadKinds {
		t.Run(kind.name, func(t *testing.T) {
			srv := newHangServer(t, stallPack, hangBeforeHeaders, 1000)
			const peer, absolute = 30 * time.Millisecond, 150 * time.Millisecond
			c := peerClient(absolute, peer, 2)

			_, err := kind.run(t, c, srv.URL)
			require.ErrorIs(t, err, errTransferStalled)
			require.ErrorContains(t, err, "no data for 150ms", "after two early restarts only the absolute limit applies")
			_, _, arrived := srv.log()
			require.Len(t, arrived, maxPeerStallRestarts+2)
			// Arrivals are stamped server-side, so per-request latency jitter can
			// shave a little off the client-side threshold; the tiers (30/60/150ms)
			// stay distinguishable well beyond this tolerance.
			const jitter = 20 * time.Millisecond
			for i, least := range []time.Duration{peer, 2 * peer, absolute} {
				require.GreaterOrEqual(t, arrived[i+1].Sub(arrived[i]), least-jitter, "attempt %d", i+1)
			}
		})
	}
}

func TestPeerStall_LoneSlowFirstByteBelowTheThresholdIsNotCut(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		time.Sleep(60 * time.Millisecond)
		_, _ = w.Write(stallPack)
	}))
	t.Cleanup(srv.Close)
	c := peerClient(time.Minute, 150*time.Millisecond, 1)
	h := testChunkHash(0xb3)

	got := newDeliveries()
	_, err := c.downloadChunk(context.Background(), &chunkSink{fn: got.sink}, chunkTransfer{hash: h, url: srv.URL})
	require.NoError(t, err)
	require.Equal(t, stallPack, got.data[h])
}

func TestStallGuard_PausedLinkTurnsLoneWhenTheOthersLeave(t *testing.T) {
	pool := newTransferPool(4, 1, 8)
	var otherCancelled atomic.Bool
	other := newPeerStallGuard(time.Minute, time.Minute/2, pool, func() { otherCancelled.Store(true) })
	other.since.Store(monoNow() - int64(time.Second)) // silent for a while already
	fired := make(chan struct{})
	var once sync.Once
	g := newPeerStallGuard(time.Minute, 20*time.Millisecond, pool, func() { once.Do(func() { close(fired) }) })
	defer g.stop()

	select {
	case <-fired:
		t.Fatal("another download silent too means a paused link")
	case <-time.After(100 * time.Millisecond):
	}
	other.stop() // it finished or failed: this one is alone now
	select {
	case <-fired:
	case <-time.After(5 * time.Second):
		t.Fatal("alone, the silent download is restarted at the next check")
	}
	kind, early := earlyStall(g.explain(context.Canceled))
	require.True(t, early)
	require.Equal(t, stallLone, kind)
	require.True(t, otherCancelled.Load())
}

func TestPeerStall_SlowButSteadyTrickleIsNotCancelled(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		for range 10 {
			_, _ = io.WriteString(w, "ab")
			w.(http.Flusher).Flush()
			time.Sleep(20 * time.Millisecond)
		}
	}))
	t.Cleanup(srv.Close)
	for _, peers := range []bool{true, false} {
		c := peerClient(time.Minute, 80*time.Millisecond, 1)
		if peers {
			keepPeersReceiving(t, c.downloads)
		}
		h := testChunkHash(0xa4)

		got := newDeliveries()
		_, err := c.downloadChunk(context.Background(), &chunkSink{fn: got.sink}, chunkTransfer{hash: h, url: srv.URL})
		require.NoError(t, err, "each gap is below the threshold, however slow the whole (peers: %v)", peers)
		require.Equal(t, strings.Repeat("ab", 10), string(got.data[h]))
		require.Equal(t, defaultDownloadWorkers, c.downloads.limiter.currentLimit())
	}
}

func TestPeerStall_SlowConsumerIsNotAStall(t *testing.T) {
	srv := newHangServer(t, stallPack, hangMidBody, 0)
	c := peerClient(time.Minute, 30*time.Millisecond, 1)
	keepPeersReceiving(t, c.downloads)
	h := testChunkHash(0xa5)
	var got []byte
	stream := &domain.ChunkStream{
		Wants: func(serverDomain.Hash) bool { return true },
		Write: func(_ serverDomain.Hash, body io.Reader) error {
			first := make([]byte, 10)
			if _, err := io.ReadFull(body, first); err != nil {
				return err
			}
			time.Sleep(150 * time.Millisecond) // a slow disk, not the network
			rest, err := io.ReadAll(body)
			got = append(first, rest...)
			return err
		},
	}

	_, err := c.streamChunk(context.Background(), stream, chunkTransfer{hash: h, url: srv.URL})
	require.NoError(t, err)
	require.Equal(t, stallPack, got)
	require.Equal(t, int32(1), srv.requests.Load(), "time spent outside the read is not silence")
}

func TestPeerStall_AlwaysHangingIsBoundedWithAClearError(t *testing.T) {
	for _, kind := range downloadKinds {
		t.Run(kind.name, func(t *testing.T) {
			srv := newHangServer(t, stallPack, hangAfterHeaders, 1000)
			const peer, absolute = 30 * time.Millisecond, 150 * time.Millisecond
			c := peerClient(absolute, peer, 2)
			keepPeersReceiving(t, c.downloads)

			started := time.Now()
			_, err := kind.run(t, c, srv.URL)
			require.ErrorIs(t, err, errTransferStalled)
			require.ErrorContains(t, err, "no data for 150ms", "the last attempts end on the absolute timeout")
			require.Less(t, time.Since(started), 5*time.Second)

			_, _, arrived := srv.log()
			require.Len(t, arrived, maxPeerStallRestarts+2, "two early restarts, then the failure budget of two")
			// Each restart doubles the threshold, then only the absolute
			// timeout applies. Arrivals are stamped server-side, so per-request
			// latency jitter can shave a little off the client-side threshold;
			// the tiers (30/60/150ms) stay distinguishable well beyond it.
			const jitter = 20 * time.Millisecond
			for i, least := range []time.Duration{peer, 2 * peer, absolute} {
				require.GreaterOrEqual(t, arrived[i+1].Sub(arrived[i]), least-jitter, "attempt %d", i+1)
			}
		})
	}
}

func TestPeerStall_HungDownloadAmongRealPeers(t *testing.T) {
	hung := testChunkHash(0xb0)
	var hungRequests atomic.Int32
	release := make(chan struct{})
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if strings.HasSuffix(r.URL.Path, "/hung") && hungRequests.Add(1) == 1 {
			w.WriteHeader(http.StatusOK)
			w.(http.Flusher).Flush()
			select {
			case <-release:
			case <-r.Context().Done():
			}
			return
		}
		// The other downloads trickle for a while, so they are receiving
		// while the hung one waits.
		for range 30 {
			_, _ = io.WriteString(w, "x")
			w.(http.Flusher).Flush()
			time.Sleep(10 * time.Millisecond)
		}
	}))
	t.Cleanup(func() {
		close(release)
		srv.Close()
	})
	c := peerClient(time.Minute, 60*time.Millisecond, 1)
	jobs := []chunkTransfer{{hash: hung, url: srv.URL + "/hung"}}
	for i := range 8 {
		jobs = append(jobs, chunkTransfer{hash: testChunkHash(byte(0xc0 + i)), url: srv.URL + "/ok"})
	}

	got := newDeliveries()
	started := time.Now()
	require.NoError(t, c.getChunks(context.Background(), jobs, got.sink))
	require.Less(t, time.Since(started), 5*time.Second)
	require.Equal(t, int32(2), hungRequests.Load())
	for _, job := range jobs {
		require.Equal(t, 1, got.seen[job.hash], "chunk %s delivered once", job.hash)
	}
	require.Equal(t, strings.Repeat("x", 30), string(got.data[hung]))
}

func TestPeerStall_UploadsKeepTheAbsoluteTimeoutOnly(t *testing.T) {
	srv, requests, _ := stalledUploadServer(t, 1)
	c := peerClient(200*time.Millisecond, 10*time.Millisecond, 2)
	keepPeersReceiving(t, c.downloads)
	keepPeersReceiving(t, c.uploads)

	started := time.Now()
	_, err := c.putChunk(context.Background(), chunkTransfer{hash: testChunkHash(0xb1), url: srv.URL, data: make([]byte, stallUploadSize)})
	require.NoError(t, err)
	require.GreaterOrEqual(t, time.Since(started), 200*time.Millisecond, "a full send buffer is not cut early")
	require.Equal(t, int32(2), requests.Load())
}

func TestPeerStallFor(t *testing.T) {
	c := peerClient(time.Minute, 8*time.Second, 3)
	ctx := context.Background()
	require.Equal(t, 8*time.Second, c.peerStallFor(ctx), "a first attempt without the retry context")
	require.Equal(t, 8*time.Second, c.peerStallFor(withPeerStallRestarts(ctx, 0)))
	require.Equal(t, 16*time.Second, c.peerStallFor(withPeerStallRestarts(ctx, 1)))
	require.Zero(t, c.peerStallFor(withPeerStallRestarts(ctx, maxPeerStallRestarts)), "the restart budget is spent")

	c.peerStallTimeout = 0
	require.Zero(t, c.peerStallFor(ctx))
}

func TestWithDownloadStallSeconds(t *testing.T) {
	require.Equal(t, defaultPeerStallTimeout, NewClient(NewTransport(), nil).peerStallTimeout)
	require.Equal(t, 20*time.Second, NewClient(NewTransport(), nil, WithDownloadStallSeconds(20)).peerStallTimeout)
	require.Equal(t, defaultPeerStallTimeout, NewClient(NewTransport(), nil, WithDownloadStallSeconds(0)).peerStallTimeout)
}

func TestNewPeerStallGuard_PeerLimitNeedsAPoolBelowTheTimeout(t *testing.T) {
	pool := newTransferPool(4, 1, 8)
	for _, tc := range []struct {
		name          string
		timeout, peer time.Duration
		pool          *transferPool
		want          time.Duration
	}{
		{name: "enabled", timeout: time.Minute, peer: time.Second, pool: pool, want: time.Second},
		{name: "no pool", timeout: time.Minute, peer: time.Second},
		{name: "not below the timeout", timeout: time.Minute, peer: time.Minute, pool: pool},
		{name: "no absolute timeout", peer: time.Second, pool: pool, want: time.Second},
	} {
		t.Run(tc.name, func(t *testing.T) {
			g := newPeerStallGuard(tc.timeout, tc.peer, tc.pool, func() {})
			defer g.stop()
			require.Equal(t, tc.want, g.peer)
		})
	}
}

func TestStallGuard_PeerOnlyGuardFiresWithoutAbsoluteTimeout(t *testing.T) {
	pool := newTransferPool(4, 1, 8)
	keepPeersReceiving(t, pool)
	cancelled := make(chan struct{})
	var once sync.Once
	g := newPeerStallGuard(0, 20*time.Millisecond, pool, func() { once.Do(func() { close(cancelled) }) })
	select {
	case <-cancelled:
	case <-time.After(5 * time.Second):
		t.Fatal("the peer limit alone cancels a silent transfer")
	}
	kind, early := earlyStall(g.explain(context.Canceled))
	require.True(t, early)
	require.Equal(t, stallPeers, kind)
	g.stop()
}

func TestStallGuard_IdleGuardNeverFires(t *testing.T) {
	pool := newTransferPool(4, 1, 8)
	keepPeersReceiving(t, pool)
	var cancelled atomic.Bool
	g := newPeerStallGuard(40*time.Millisecond, 10*time.Millisecond, pool, func() { cancelled.Store(true) })
	g.idle()
	time.Sleep(120 * time.Millisecond)
	require.False(t, cancelled.Load(), "a transfer that is not waiting for the network is not stalled")
	g.stop()
	require.True(t, cancelled.Load(), "stop releases the request context")
	require.NoError(t, g.explain(nil))
}

func TestStallError(t *testing.T) {
	absolute := &stallError{silent: time.Minute}
	peer := &stallError{silent: 8 * time.Second, kind: stallPeers}
	lone := &stallError{silent: 8 * time.Second, kind: stallLone}
	probed := &stallError{silent: 8 * time.Second, kind: stallProbed}
	require.ErrorIs(t, probed, errTransferStalled)
	require.Equal(t, "chunk transfer stalled: no data for 8s while the storage host answered a probe", probed.Error())
	kind, early := earlyStall(probed)
	require.True(t, early)
	require.Equal(t, stallProbed, kind)
	require.ErrorIs(t, absolute, errTransferStalled)
	require.ErrorIs(t, peer, errTransferStalled)
	require.ErrorIs(t, lone, errTransferStalled)
	require.Equal(t, "chunk transfer stalled: no data for 1m0s", absolute.Error())
	require.Equal(t, "chunk transfer stalled: no data for 8s while other downloads were receiving", peer.Error())
	require.Equal(t, "chunk transfer stalled: no data for 8s while no other download was stalled", lone.Error())
	_, early = earlyStall(absolute)
	require.False(t, early)
	kind, early = earlyStall(fmt.Errorf("download: %w", peer))
	require.True(t, early)
	require.Equal(t, stallPeers, kind)
	kind, early = earlyStall(lone)
	require.True(t, early)
	require.Equal(t, stallLone, kind)
	_, early = earlyStall(io.ErrUnexpectedEOF)
	require.False(t, early)
}

func TestTransferPool_NoteProgressKeepsTheLatestStamp(t *testing.T) {
	pool := newTransferPool(4, 1, 8)
	pool.noteProgress(int64(time.Second))
	require.Equal(t, int64(time.Second), pool.progress.Load())
	pool.noteProgress(int64(time.Second) + int64(progressResolution)/2)
	require.Equal(t, int64(time.Second), pool.progress.Load(), "below the resolution the stamp is not rewritten")
	pool.noteProgress(int64(2 * time.Second))
	require.Equal(t, int64(2*time.Second), pool.progress.Load())
}

func TestDefaultHTTPClient_OneRequestPerConnection(t *testing.T) {
	transport := defaultHTTPClient().Transport.(*http.Transport)
	require.NotNil(t, transport.Protocols)
	require.True(t, transport.Protocols.HTTP1())
	require.False(t, transport.Protocols.HTTP2(), "a multiplexed connection would carry the retry of a hung request")
}

// TestStallGuard_OwnProgressDuringCheckIsNotPeerProgress races check against
// the guard's own progress: bytes landing between check's reads of the
// guard's and the pool's stamps must not look like other downloads
// receiving. A guard alone in its pool may restart as stallLone, or not at
// all, but never as stallPeers.
func TestStallGuard_OwnProgressDuringCheckIsNotPeerProgress(t *testing.T) {
	const peer = time.Hour
	for i := 0; i < 2000; i++ {
		pool := newTransferPool(4, 1, 8)
		g := newPeerStallGuard(0, peer, pool, func() {})
		// Silent past the threshold, and so is the pool: it last moved when
		// this wait began.
		waitStart := monoNow() - int64(2*peer)
		g.since.Store(waitStart)
		pool.progress.Store(waitStart)
		// Spin rather than block so both sides start within nanoseconds,
		// then sweep a short delay so the progress lands at varying points
		// of check.
		var ready, start atomic.Bool
		done := make(chan struct{})
		go func(delay int) {
			defer close(done)
			ready.Store(true)
			for !start.Load() {
			}
			var spin atomic.Int64
			for spin.Add(1) < int64(delay) {
			}
			g.progress()
		}(i % 64)
		for !ready.Load() {
			runtime.Gosched()
		}
		start.Store(true)
		g.check()
		<-done
		if stall := g.fired.Load(); stall != nil {
			require.NotEqual(t, stallPeers, stall.kind, "iteration %d: the guard's own bytes counted as peers receiving", i)
		}
		g.stop()
	}
}
