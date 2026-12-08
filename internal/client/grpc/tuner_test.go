package grpc

import (
	"context"
	"errors"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/nipalab/nipa/internal/chunkbundle"
	"github.com/nipalab/nipa/internal/client/domain"
	serverDomain "github.com/nipalab/nipa/internal/domain"
)

const mib = float64(1 << 20)

// simObjectSize is the object size of the plain throughput models: one chunk
// of 1 MiB, so bytes/s and objects/s move together.
const simObjectSize = mib

// tunerSim drives a tuner with one observation per 2 s window, the bytes and
// objects of which come from a throughput model of the current limit.
type tunerSim struct {
	tun   *concurrencyTuner
	now   time.Time
	limit int
}

func newTunerSim(minLimit, maxLimit, start int) *tunerSim {
	return &tunerSim{tun: newConcurrencyTuner(minLimit, maxLimit), now: time.Unix(1000, 0), limit: start}
}

// observe feeds one observation and returns the next limit.
func (s *tunerSim) observe(bytes, objects int64, err error) int {
	s.limit, _ = s.tun.observe(s.limit, bytes, objects, s.now, err)
	return s.limit
}

// window closes one measurement window at bps in objects of simObjectSize and
// returns the next limit.
func (s *tunerSim) window(bps float64) int {
	return s.windowOf(bps, bps/simObjectSize)
}

// windowOf closes one measurement window at bps and ops objects per second
// and returns the next limit.
func (s *tunerSim) windowOf(bps, ops float64) int {
	if s.tun.windowStart.IsZero() {
		s.observe(0, 0, nil)
	}
	s.now = s.now.Add(tuneWindowDuration)
	secs := tuneWindowDuration.Seconds()
	return s.observe(int64(bps*secs), int64(ops*secs), nil)
}

// run closes n windows with the throughput model and returns the limits.
func (s *tunerSim) run(n int, model func(limit int) float64) []int {
	limits := make([]int, n)
	for i := range limits {
		limits[i] = s.window(model(s.limit))
	}
	return limits
}

func (s *tunerSim) fail() int {
	return s.observe(0, 0, errors.New("503"))
}

// capped is a store that serves perSlot per request in flight up to capacity
// requests: latency-bound below it, saturated above it.
func capped(capacity int, perSlot float64) func(int) float64 {
	return func(limit int) float64 { return float64(min(limit, capacity)) * perSlot }
}

// TestConcurrencyTuner_FlatThroughputHolds is the regression for the walk to
// the minimum: a saturated link whose throughput never changes used to lose
// a quarter of the limit at every window until it sat at 4.
func TestConcurrencyTuner_FlatThroughputHolds(t *testing.T) {
	sim := newTunerSim(minUploadWorkers, maxUploadWorkers, defaultUploadWorkers)
	limits := sim.run(100, func(int) float64 { return 100 * mib })
	for _, limit := range limits {
		require.GreaterOrEqual(t, limit, defaultUploadWorkers, "flat throughput must never lower the limit")
		require.LessOrEqual(t, limit, defaultUploadWorkers+tuneMinStep, "a probe that brings nothing is undone")
	}
	held := 0
	for _, limit := range limits {
		if limit == defaultUploadWorkers {
			held++
		}
	}
	require.Greater(t, held, len(limits)*8/10, "the limit holds between probes")
}

func TestConcurrencyTuner_ReachesAndHoldsPlateau(t *testing.T) {
	sim := newTunerSim(minUploadWorkers, maxUploadWorkers, defaultUploadWorkers)
	limits := sim.run(60, capped(40, 4*mib))
	for _, limit := range limits[20:] {
		require.GreaterOrEqual(t, limit, 40, "the limit settles at the store's capacity")
		require.LessOrEqual(t, limit, 51, "and only probes one step beyond it")
	}
}

func TestConcurrencyTuner_ClimbsWhileThroughputImproves(t *testing.T) {
	sim := newTunerSim(minUploadWorkers, maxUploadWorkers, defaultUploadWorkers)
	limits := sim.run(20, capped(1000, 4*mib))
	require.Equal(t, 20, limits[0], "the first window probes one step up (tuneMinStep)")
	require.Equal(t, maxUploadWorkers, limits[len(limits)-1])
	for i := 1; i < len(limits); i++ {
		require.GreaterOrEqual(t, limits[i], limits[i-1])
	}
}

func TestConcurrencyTuner_ErrorsHalveOncePerCooldown(t *testing.T) {
	sim := newTunerSim(minDownloadWorkers, maxDownloadWorkers, 32)
	require.Equal(t, 16, sim.fail())
	require.Equal(t, 16, sim.fail(), "failures of requests that were in flight together cut once")
	sim.now = sim.now.Add(tuneErrorCooldown)
	require.Equal(t, 8, sim.fail())
	sim.now = sim.now.Add(tuneErrorCooldown)
	require.Equal(t, 4, sim.fail())
	sim.now = sim.now.Add(tuneErrorCooldown)
	require.Equal(t, minDownloadWorkers, sim.fail(), "never below the minimum")
}

func TestConcurrencyTuner_UploadFloors(t *testing.T) {
	direct := newTunerSim(minUploadWorkers, maxUploadWorkers, defaultUploadWorkers)
	require.Equal(t, 8, direct.fail(), "a direct upload backs off to half the start")
	direct.now = direct.now.Add(tuneErrorCooldown)
	require.Equal(t, minUploadWorkers, direct.fail(), "and no further")

	bundles := newTunerSim(minBundleWorkers, maxBundleWorkers, defaultBundleWorkers)
	require.Equal(t, defaultBundleWorkers, bundles.fail(), "bundle uploads never go below the start")
	bundles.run(10, capped(40, 4*mib))
	require.GreaterOrEqual(t, bundles.limit, 40, "but still climb")
}

func TestConcurrencyTuner_RecoversAfterErrors(t *testing.T) {
	sim := newTunerSim(minUploadWorkers, maxUploadWorkers, 64)
	model := capped(1000, 4*mib)
	sim.run(3, model)
	require.Equal(t, 32, sim.fail())
	sim.run(12, model)
	require.Equal(t, maxUploadWorkers, sim.limit, "a latency-bound store climbs back after the cut")
}

func TestConcurrencyTuner_RealDropCutsThenRecovers(t *testing.T) {
	sim := newTunerSim(minUploadWorkers, maxUploadWorkers, defaultUploadWorkers)
	sim.run(30, capped(40, 4*mib))
	before := sim.limit
	require.GreaterOrEqual(t, before, 40)

	// The store slows down to half its per-request speed: below 70%.
	after := sim.window(capped(40, 2*mib)(sim.limit))
	require.Equal(t, before-before/4, after, "a real drop cuts a quarter")

	// It recovers: the tuner climbs back to the capacity.
	limits := sim.run(20, capped(40, 4*mib))
	require.GreaterOrEqual(t, limits[len(limits)-1], 40)
}

func TestConcurrencyTuner_ModestDipHolds(t *testing.T) {
	sim := newTunerSim(minUploadWorkers, maxUploadWorkers, defaultUploadWorkers)
	sim.run(30, capped(40, 4*mib))
	before := sim.limit
	require.Equal(t, before, sim.window(0.8*capped(40, 4*mib)(sim.limit)), "a 20% dip is noise, not a drop")
}

// requestBound is a store that completes perSlot requests per second per
// request in flight, whatever their size, up to capacity requests: the
// latency-bound regime of a push of small objects, where the object size
// sets bytes/s and the request rate stays the same.
func requestBound(capacity int, perSlot float64) func(limit int) float64 {
	return func(limit int) float64 { return float64(min(limit, capacity)) * perSlot }
}

// TestConcurrencyTuner_SmallerObjectsAtSameRequestRateHold replays the load
// test that walked the push to the minimum: a phase of big objects, then the
// small-file part of the dataset at the same request rate. bytes/s falls to a
// tenth and then keeps falling as the objects shrink further, but the store
// completes as many objects per second as before, so nothing is congested
// and the limit must hold. The tuner's own minimum is 4 here, the old upload
// floor, so the test shows the drop rule holds the limit, not a floor.
func TestConcurrencyTuner_SmallerObjectsAtSameRequestRateHold(t *testing.T) {
	sim := newTunerSim(4, maxUploadWorkers, defaultUploadWorkers)
	ops := requestBound(40, 2)

	// Big objects (32 MiB bundles): climbs to the store's capacity.
	for range 30 {
		rate := ops(sim.limit)
		sim.windowOf(rate*32*mib, rate)
	}
	plateau := sim.limit
	require.GreaterOrEqual(t, plateau, 40)

	// Small objects, shrinking every few windows: bytes/s falls far below
	// 70% of the best window again and again, objects/s does not.
	var limits []int
	for _, size := range []float64{3 * mib, 1 * mib, 256 << 10, 64 << 10} {
		for range 10 {
			rate := ops(sim.limit)
			limits = append(limits, sim.windowOf(rate*size, rate))
		}
	}
	for _, limit := range limits {
		require.GreaterOrEqual(t, limit, 40, "a shift to smaller objects is no congestion: %v", limits)
	}
}

// TestConcurrencyTuner_SmallerObjectsAndFewerCut keeps real congestion
// cutting while the objects shrink: when objects/s falls as well, the store
// or the link got slower, whatever the object size.
func TestConcurrencyTuner_SmallerObjectsAndFewerCut(t *testing.T) {
	sim := newTunerSim(minUploadWorkers, maxUploadWorkers, defaultUploadWorkers)
	ops := requestBound(40, 2)
	for range 30 {
		rate := ops(sim.limit)
		sim.windowOf(rate*32*mib, rate)
	}
	before := sim.limit
	rate := ops(sim.limit) / 2 // half the requests complete
	require.Equal(t, before-before/4, sim.windowOf(rate*mib, rate), "both rates fell: a real drop cuts a quarter")
}

// TestConcurrencyTuner_CongestionCuts covers the plain congestion cases:
// both rates falling at the same object size, and failures, keep cutting.
func TestConcurrencyTuner_CongestionCuts(t *testing.T) {
	sim := newTunerSim(minUploadWorkers, maxUploadWorkers, defaultUploadWorkers)
	sim.run(30, capped(40, 4*mib))
	before := sim.limit
	require.Equal(t, before-before/4, sim.window(0.5*capped(40, 4*mib)(sim.limit)), "bytes and objects halved")

	// Objects/s falling alone, at a bigger object size, is no drop: bytes/s
	// held.
	sim = newTunerSim(minUploadWorkers, maxUploadWorkers, defaultUploadWorkers)
	sim.run(30, capped(40, 4*mib))
	before = sim.limit
	bps := capped(40, 4*mib)(sim.limit)
	require.Equal(t, before, sim.windowOf(bps, bps/simObjectSize/8), "bigger objects at the same bytes/s hold")

	require.Equal(t, before/2, sim.fail(), "a failed transfer halves")
}

// TestConcurrencyTuner_RecoversFromLowLimit starts a latency-bound store at
// the lowest floor: steps of at least tuneMinStep bring it back to the
// default within a few windows instead of one worker per window.
func TestConcurrencyTuner_RecoversFromLowLimit(t *testing.T) {
	sim := newTunerSim(minDownloadWorkers, maxUploadWorkers, minDownloadWorkers)
	limits := sim.run(4, capped(1000, 16*mib))
	require.Equal(t, []int{8, 12, 16, 20}, limits, "+4 per window while throughput grows")
	sim.run(16, capped(1000, 16*mib))
	require.Equal(t, maxUploadWorkers, sim.limit)

	// Recovery by the periodic probe: a store that stays flat at a low limit
	// (its capacity was 4) gets faster again; the next probe finds it.
	sim = newTunerSim(minDownloadWorkers, maxUploadWorkers, minDownloadWorkers)
	sim.run(20, capped(4, 16*mib))
	require.LessOrEqual(t, sim.limit, 8)
	sim.run(tuneProbeEvery+10, capped(1000, 16*mib))
	require.Greater(t, sim.limit, 16, "a probe out of a low limit pays off and climbing resumes")
}

func TestTransferPool_RecordCountsObjectsAndTraces(t *testing.T) {
	pool := newTransferPool(16, 4, 64)
	pool.name = "test"
	tun := pool.tuner.Load()
	tun.windowMinBytes, tun.windowMinDur = 0, time.Nanosecond
	ctx := context.Background()
	pool.record(ctx, 0, 0, nil)
	time.Sleep(time.Millisecond)
	pool.record(ctx, 1<<20, 3, nil)
	require.Equal(t, 20, pool.limiter.currentLimit(), "the first window probes up")

	require.Equal(t, int64(1), chunkTransfer{}.objects())
	require.Equal(t, int64(3), chunkTransfer{bundle: &chunkBundle{entries: make([]chunkbundle.Entry, 3)}}.objects())
	require.Equal(t, int64(2), chunkTransfer{ranges: make([]rangePart, 2)}.objects())
}

func TestConcurrencyTuner_BestDecays(t *testing.T) {
	sim := newTunerSim(minUploadWorkers, maxUploadWorkers, 32)
	sim.window(100 * mib) // first window: probe to 36
	sim.window(100 * mib) // flat: probe undone
	require.Equal(t, 32, sim.limit)
	sim.tun.bestBps = 100 * mib // a burst

	for range 3 {
		require.Equal(t, 32, sim.window(75*mib), "75% of the burst is flat: hold")
	}
	require.InDelta(t, 75*mib, sim.tun.bestBps, 1, "the burst decayed away (0.9^3 = 0.73)")
	require.Equal(t, 36, sim.window(80*mib), "a gain over the recent level climbs again, though below the old burst")
}

func TestConcurrencyTuner_Windows(t *testing.T) {
	base := time.Unix(1000, 0)
	sim := &tunerSim{tun: newConcurrencyTuner(minUploadWorkers, maxUploadWorkers), now: base, limit: 16}
	require.Equal(t, 16, sim.observe(0, 0, nil))
	sim.now = base.Add(time.Second)
	require.Equal(t, 16, sim.observe(100<<20, 1, nil), "64 MiB in under 2 s keeps measuring")
	sim.now = base.Add(tuneWindowDuration)
	require.Equal(t, 20, sim.observe(0, 0, nil), "both bounds reached: the window closes")

	sim = &tunerSim{tun: newConcurrencyTuner(minUploadWorkers, maxUploadWorkers), now: base, limit: 16}
	require.Equal(t, 16, sim.observe(0, 0, nil))
	sim.now = base.Add(10 * time.Second)
	require.Equal(t, 16, sim.observe(10<<20, 1, nil), "2 s without 64 MiB keeps measuring")
	sim.now = base.Add(tuneWindowMaxDuration)
	require.Equal(t, 20, sim.observe(1<<20, 1, nil), "a slow link still closes a window")
}

func TestConcurrencyTuner_Reasons(t *testing.T) {
	tun := newConcurrencyTuner(minDownloadWorkers, maxDownloadWorkers)
	tun.windowMinBytes = 0
	base := time.Unix(1000, 0)
	at := func(s int) time.Time { return base.Add(time.Duration(s) * tuneWindowDuration) }

	next, reason := tun.observe(16, 0, 0, at(0), nil)
	require.Equal(t, 16, next)
	require.Empty(t, reason, "no window closed")
	next, reason = tun.observe(16, 100<<20, 100, at(1), nil)
	require.Equal(t, 20, next)
	require.Equal(t, tuneReasonBaseline, reason)
	next, reason = tun.observe(20, 200<<20, 200, at(2), nil)
	require.Equal(t, 24, next)
	require.Equal(t, tuneReasonImproved, reason)
	next, reason = tun.observe(24, 200<<20, 200, at(3), nil)
	require.Equal(t, 24, next)
	require.Empty(t, reason, "flat holds")
	next, reason = tun.observe(24, 50<<20, 50, at(4), nil)
	require.Equal(t, 18, next)
	require.Equal(t, tuneReasonDrop, reason)
	next, reason = tun.observe(18, 0, 0, at(4), errors.New("503"))
	require.Equal(t, 18, next, "within the cooldown")
	require.Empty(t, reason)
	next, reason = tun.observe(18, 0, 0, at(5), errors.New("503"))
	require.Equal(t, 9, next)
	require.Equal(t, tuneReasonTransferErr, reason)

	// A baseline probe that brings nothing is undone.
	tun.observe(9, 0, 0, at(6), nil)
	next, _ = tun.observe(9, 50<<20, 50, at(7), nil)
	require.Equal(t, 13, next)
	next, reason = tun.observe(13, 50<<20, 50, at(8), nil)
	require.Equal(t, 9, next)
	require.Equal(t, tuneReasonProbeUndo, reason)
	for i := 1; i < tuneProbeEvery; i++ {
		next, _ = tun.observe(9, 50<<20, 50, at(8+i), nil)
		require.Equal(t, 9, next)
	}
	next, reason = tun.observe(9, 50<<20, 50, at(8+tuneProbeEvery), nil)
	require.Equal(t, 13, next)
	require.Equal(t, tuneReasonProbe, reason)
}

func TestConcurrencyTuner_ClampsAtMaximum(t *testing.T) {
	tun := newConcurrencyTuner(minUploadWorkers, maxUploadWorkers)
	require.Equal(t, maxUploadWorkers, tun.increase(maxUploadWorkers))
	require.Equal(t, 8, tun.increase(4), "the step is at least tuneMinStep")
	require.Equal(t, 36, tun.increase(32), "above that an eighth")

	sim := newTunerSim(minUploadWorkers, maxUploadWorkers, maxUploadWorkers)
	limits := sim.run(30, func(int) float64 { return 100 * mib })
	for _, limit := range limits {
		require.Equal(t, maxUploadWorkers, limit)
	}
}

// TestUploadChunks_AutoTunedPushHoldsOnSlowStore pushes through a fake store
// that answers every PUT after a fixed latency and serves at most 48 at once,
// like an object store with a per-request latency and a throughput ceiling.
// Four uploads run at once, like the push uploader's windows. The auto-tuned
// upload limit must climb to 32 or more and stay there once the store
// saturates; the old tuner walked it down to the minimum on this store.
//
// The windows are short (three latencies), so the test also depends on the
// limiter admitting exactly the limit: a limiter that let every waiting worker
// through on a step up made each raise flood the store up to its capacity and
// the next window look like a 30% drop, so the limit oscillated below 32
// (TestTransferLimiter_RaiseAdmitsOnlyTheNewSlots pins that down directly).
func TestUploadChunks_AutoTunedPushHoldsOnSlowStore(t *testing.T) {
	const (
		latency  = 100 * time.Millisecond
		capacity = 48
		uploads  = 4
		perCall  = 1500
	)
	srv := newChunkTestServer()
	slots := make(chan struct{}, capacity)
	srv.hookBeforePut = func() {
		slots <- struct{}{}
		time.Sleep(latency)
		<-slots
	}
	c := newDownloadClient(t, srv, fastRetry(3))
	tun := c.uploads.tuner.Load()
	tun.windowMinBytes, tun.windowMinDur = 0, 3*latency

	var (
		mu      sync.Mutex
		samples []int
		done    atomic.Bool
	)
	sampled := make(chan struct{})
	go func() {
		defer close(sampled)
		for !done.Load() {
			mu.Lock()
			samples = append(samples, c.uploads.limiter.currentLimit())
			mu.Unlock()
			time.Sleep(10 * time.Millisecond)
		}
	}()
	var wg sync.WaitGroup
	errs := make([]error, uploads)
	for u := range uploads {
		data := make([]*serverDomain.ChunkData, perCall)
		for i := range data {
			var h serverDomain.Hash
			h[0], h[1], h[2] = byte(u), byte(i>>8), byte(i)
			data[i] = &serverDomain.ChunkData{Hash: h, Data: []byte("chunk payload")}
		}
		wg.Add(1)
		go func() {
			defer wg.Done()
			_, _, errs[u] = c.UploadChunks(context.Background(), domain.ChunkScope{Org: "org", Project: "proj"}, data)
		}()
	}
	wg.Wait()
	done.Store(true)
	<-sampled
	for _, err := range errs {
		require.NoError(t, err)
	}

	mu.Lock()
	defer mu.Unlock()
	reached := -1
	for i, limit := range samples {
		if limit >= 32 {
			reached = i
			break
		}
	}
	require.GreaterOrEqual(t, reached, 0, "the limit climbs to 32 or more: %v", samples)
	for _, limit := range samples[reached:] {
		require.GreaterOrEqual(t, limit, 32, "and stays there for the rest of the push: %v", samples)
	}
}
