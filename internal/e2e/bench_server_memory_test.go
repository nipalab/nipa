package e2e

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/binary"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"runtime"
	"runtime/pprof"
	"strconv"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
	"google.golang.org/grpc"
	"google.golang.org/grpc/credentials/insecure"
	"google.golang.org/grpc/metadata"

	clientgrpc "github.com/nipalab/nipa/internal/client/grpc"
	clientusecase "github.com/nipalab/nipa/internal/client/usecase"
	serverDomain "github.com/nipalab/nipa/internal/domain"
	"github.com/nipalab/nipa/internal/grpc/pb"
	"github.com/nipalab/nipa/internal/repository/sqlite"
	"github.com/nipalab/nipa/internal/repository/treecache"
	"github.com/nipalab/nipa/internal/treehash"
	serverusecase "github.com/nipalab/nipa/internal/usecase"
)

// memRepo describes the synthetic repository of the server memory harness:
// leaf directories of memRepoFilesPerDir files under two levels of parents,
// every file 1 to 13 chunks (7 on average, the load test's 7.1).
const (
	memRepoFilesPerDir  = 60
	memRepoLeavesPerMid = 20
	memRepoMidsPerTop   = 14
)

func memRepoPath(i int) string {
	leaf := i / memRepoFilesPerDir
	mid := leaf / memRepoLeavesPerMid
	top := mid / memRepoMidsPerTop
	return fmt.Sprintf("t%03d/m%03d/l%04d/f%07d.bin", top, mid, leaf, i)
}

func memRepoChunks(i int) int { return 1 + (i*7919)%13 }

func memRepoChunkHash(i, j int) serverDomain.Hash {
	var seed [16]byte
	binary.LittleEndian.PutUint64(seed[:8], uint64(i))
	binary.LittleEndian.PutUint64(seed[8:], uint64(j))
	return sha256.Sum256(seed[:])
}

const memRepoChunkSize = 1 << 20

// heapSampler records the peak of HeapInuse while it runs and, when asked,
// a heap profile taken at (about) that peak.
type heapSampler struct {
	stop    chan struct{}
	done    chan struct{}
	base    uint64
	peak    uint64
	profile bytes.Buffer
}

func startHeapSampler(withProfile bool) *heapSampler {
	runtime.GC()
	var ms runtime.MemStats
	runtime.ReadMemStats(&ms)
	s := &heapSampler{stop: make(chan struct{}), done: make(chan struct{}), base: ms.HeapInuse, peak: ms.HeapInuse}
	go func() {
		defer close(s.done)
		ticker := time.NewTicker(5 * time.Millisecond)
		defer ticker.Stop()
		lastProfile := uint64(0)
		for {
			select {
			case <-s.stop:
				return
			case <-ticker.C:
			}
			runtime.ReadMemStats(&ms)
			if ms.HeapInuse <= s.peak {
				continue
			}
			s.peak = ms.HeapInuse
			// A heap profile reflects the last completed GC; refresh it
			// whenever the peak grew by a tenth.
			if withProfile && s.peak > lastProfile+lastProfile/10 {
				s.profile.Reset()
				_ = pprof.Lookup("heap").WriteTo(&s.profile, 0)
				lastProfile = s.peak
			}
		}
	}()
	return s
}

func (s *heapSampler) finish() (peakMiB, baseMiB float64) {
	close(s.stop)
	<-s.done
	return float64(s.peak) / (1 << 20), float64(s.base) / (1 << 20)
}

// TestServerMemory_FullManifestAndFirstPush measures the server's heap for
// the two requests of a big repository whose memory grew with its size: the
// first PushStream of the whole tree into an empty project and the recursive
// StreamTreeManifest of the whole commit. The client side is a raw gRPC
// client that generates the push on the fly and drops every manifest part, so
// what grows is the server's. It is skipped unless NIPA_BENCH_MEMORY_FILES is
// set (e.g. 200000); NIPA_BENCH_MEMORY_PROFILE=<dir> writes heap profiles
// taken near each peak (push.heap, manifest.heap) and allocation profiles
// (push.allocs and manifest.allocs, with *.allocs.base to diff against)
// there. The server reads through the default tree cache, whose budget is
// part of the heap; NIPA_TEST_TREE_CACHE_BYTES=0 measures the requests alone
// and NIPA_BENCH_MEMORY_COLD=1 empties the cache before the manifest. The
// cache's entries, bytes and counters are logged after each request.
// The peak is HeapInuse sampled every 5 ms, so it includes the garbage the
// collector has not reclaimed yet, like the process's RSS does.
//
//	NIPA_TEST_TREE_CACHE_BYTES=0 NIPA_BENCH_MEMORY_FILES=200000 go test ./internal/e2e -run TestServerMemory -count=1 -v -timeout 60m
func TestServerMemory_FullManifestAndFirstPush(t *testing.T) {
	total, err := strconv.Atoi(os.Getenv("NIPA_BENCH_MEMORY_FILES"))
	if err != nil || total <= 0 {
		t.Skip("set NIPA_BENCH_MEMORY_FILES=<count> to run the server memory harness")
	}
	profileDir := os.Getenv("NIPA_BENCH_MEMORY_PROFILE")
	ctx := context.Background()
	dbConn := openTestDB(t)
	// The server's tree cache, built here so its state can be logged.
	cache := treecache.New(e2eTreeCacheBytes())
	host, uc := startTestServerWithRepos(t, dbConn, func(r *serverusecase.Repositories) {
		r.Branch = sqlite.NewBranchRepository(dbConn).WithTreeCache(cache)
		r.Push = sqlite.NewPushRepository(dbConn).WithTreeCache(cache)
	})
	logCache := func(phase string) {
		st := cache.Stats()
		line := fmt.Sprintf("%s cache: %d entries, %.1f MiB of %.0f MiB", phase, st.Entries, float64(st.Bytes)/(1<<20), float64(st.Budget)/(1<<20))
		for _, k := range st.Kinds {
			line += fmt.Sprintf("; %s %d hits %d misses %d evictions", k.Kind, k.Hits, k.Misses, k.Evictions)
		}
		t.Log(line)
	}

	admin, err := uc.User.GetByEmail(ctx, e2eSuperAdminEmail)
	require.NoError(t, err)
	serverCtx := serverDomain.ContextWithClaim(ctx, serverDomain.Claims{UserID: admin.ID, IsSuperAdmin: true, IsAdmin: true})
	_, project, err := uc.Common.ResolveBySlug(serverCtx, e2eOrgSlug, e2eProjectSlug)
	require.NoError(t, err)

	// Every chunk is uploaded already: the harness writes the chunk rows a
	// confirm would have written.
	chunks := 0
	start := time.Now()
	pushRepo := sqlite.NewPushRepository(dbConn)
	rows := make([]serverusecase.ChunkRow, 0, 100000)
	for i := 0; i < total; i++ {
		for j := 0; j < memRepoChunks(i); j++ {
			rows = append(rows, serverusecase.ChunkRow{Hash: memRepoChunkHash(i, j), SizeBytes: memRepoChunkSize})
			chunks++
		}
		if len(rows) >= 100000 || i == total-1 {
			require.NoError(t, pushRepo.InsertChunkRows(ctx, project.ID, rows))
			rows = rows[:0]
		}
	}
	leaves := (total + memRepoFilesPerDir - 1) / memRepoFilesPerDir
	t.Logf("repo: %d files, %d chunks, %d leaf directories (seeded in %s)", total, chunks, leaves, time.Since(start).Round(time.Millisecond))

	conn, err := grpc.NewClient(host, grpc.WithTransportCredentials(insecure.NewCredentials()),
		grpc.WithDefaultCallOptions(grpc.MaxCallRecvMsgSize(64<<20)))
	require.NoError(t, err)
	t.Cleanup(func() { _ = conn.Close() })
	client := pb.NewNipaServiceClient(conn)
	authCtx := metadata.AppendToOutgoingContext(ctx, "authorization", "Bearer "+memHarnessToken(t, host))
	projectCtx := &pb.ProjectContext{Org: e2eOrgSlug, Project: e2eProjectSlug}

	runtime.MemProfileRate = 256 << 10
	writeProfile := func(name string, data []byte) {
		if profileDir == "" {
			return
		}
		require.NoError(t, os.WriteFile(filepath.Join(profileDir, name), data, 0o644))
	}
	allocProfile := func() []byte {
		var b bytes.Buffer
		require.NoError(t, pprof.Lookup("allocs").WriteTo(&b, 0))
		return b.Bytes()
	}

	// (a) The first push of the whole tree.
	sampler := startHeapSampler(profileDir != "")
	allocsBefore := allocProfile()
	var msBefore runtime.MemStats
	runtime.ReadMemStats(&msBefore)
	start = time.Now()
	commitID := memHarnessPush(t, authCtx, client, projectCtx, total)
	elapsed := time.Since(start)
	peak, base := sampler.finish()
	var msAfter runtime.MemStats
	runtime.ReadMemStats(&msAfter)
	t.Logf("push:     %s, heap in use %.0f MiB before, peak %.0f MiB (+%.0f MiB), allocated %.0f MiB",
		elapsed.Round(time.Millisecond), base, peak, peak-base, float64(msAfter.TotalAlloc-msBefore.TotalAlloc)/(1<<20))
	logCache("push")
	writeProfile("push.heap", sampler.profile.Bytes())
	writeProfile("push.allocs.base", allocsBefore)
	writeProfile("push.allocs", allocProfile())

	// (b) The recursive manifest of the whole commit, as a clone asks for it.
	// NIPA_BENCH_MEMORY_COLD=1 empties the tree cache first, as after a
	// restart or once everyday traffic evicted the push's listings.
	if os.Getenv("NIPA_BENCH_MEMORY_COLD") == "1" {
		cache.DropProject(project.ID.Int64())
		runtime.GC()
		logCache("cold")
	}
	sampler = startHeapSampler(profileDir != "")
	allocsBefore = allocProfile()
	runtime.ReadMemStats(&msBefore)
	start = time.Now()
	files, chunkRefs, parts := memHarnessManifest(t, authCtx, client, projectCtx, commitID)
	elapsed = time.Since(start)
	peak, base = sampler.finish()
	runtime.ReadMemStats(&msAfter)
	t.Logf("manifest: %s, %d parts, heap in use %.0f MiB before, peak %.0f MiB (+%.0f MiB), allocated %.0f MiB",
		elapsed.Round(time.Millisecond), parts, base, peak, peak-base, float64(msAfter.TotalAlloc-msBefore.TotalAlloc)/(1<<20))
	logCache("manifest")
	writeProfile("manifest.heap", sampler.profile.Bytes())
	writeProfile("manifest.allocs.base", allocsBefore)
	writeProfile("manifest.allocs", allocProfile())
	require.Equal(t, total, files)
	require.Equal(t, chunks, chunkRefs)
}

func memHarnessToken(t *testing.T, host string) string {
	t.Helper()
	ctx := context.Background()
	store := newMemoryStore()
	transport := clientgrpc.NewTransport()
	client := clientgrpc.NewClient(transport, clientusecase.NewSession(store, transport, failPrompt{}))
	require.NoError(t, client.Connect(ctx, host))
	login, err := client.LoginWithUsernamePassword(ctx, host, e2eSuperAdminEmail, e2eSuperAdminPass)
	require.NoError(t, err)
	return login.AccessToken
}

// memHarnessPush streams the whole synthetic tree in parts of about 1 MiB,
// generating them as it goes, and returns the commit id.
func memHarnessPush(t *testing.T, ctx context.Context, client pb.NipaServiceClient, projectCtx *pb.ProjectContext, total int) string {
	t.Helper()
	stream, err := client.PushStream(ctx)
	require.NoError(t, err)
	require.NoError(t, stream.Send(&pb.PushStreamRequest{Part: &pb.PushStreamRequest_Header{Header: &pb.PushStreamHeader{
		Context: projectCtx, Branch: "main", Message: "seed the memory harness",
	}}}))
	part := &pb.PushStreamFiles{}
	size := 0
	flush := func() {
		if len(part.Files) == 0 {
			return
		}
		require.NoError(t, stream.Send(&pb.PushStreamRequest{Part: &pb.PushStreamRequest_Files{Files: part}}))
		part, size = &pb.PushStreamFiles{}, 0
	}
	for i := 0; i < total; i++ {
		n := memRepoChunks(i)
		hashes := make([]serverDomain.Hash, n)
		raw := make([][]byte, n)
		for j := range hashes {
			hashes[j] = memRepoChunkHash(i, j)
			raw[j] = hashes[j][:]
		}
		fileHash := treehash.FileHash(hashes)
		f := &pb.PushStreamFile{
			Path: memRepoPath(i), Mode: pb.FileMode_FILE_MODE_READ_WRITE, SizeBytes: int64(n) * memRepoChunkSize,
			IsBinary: true, FileHash: fileHash[:], ChunkHashes: raw, Encoding: "raw",
		}
		part.Files = append(part.Files, f)
		size += 80 + 34*n
		if size >= 1<<20 {
			flush()
		}
	}
	flush()
	resp, err := stream.CloseAndRecv()
	require.NoError(t, err)
	return resp.GetCommitId()
}

// memHarnessManifest reads the recursive manifest of a whole commit and
// counts its files and chunk references, dropping every part.
func memHarnessManifest(t *testing.T, ctx context.Context, client pb.NipaServiceClient, projectCtx *pb.ProjectContext, commitID string) (files, chunks, parts int) {
	t.Helper()
	stream, err := client.StreamTreeManifest(ctx, &pb.GetTreeManifestRequest{
		Context: projectCtx, Branch: "main", CommitId: &commitID, Recursive: true,
	})
	require.NoError(t, err)
	for {
		part, err := stream.Recv()
		if err == io.EOF {
			break
		}
		require.NoError(t, err)
		parts++
		for _, e := range part.GetEntries() {
			switch {
			case e.GetFile() != nil:
				files++
				chunks += len(e.GetFile().GetChunkHashes())
			case e.GetChunks() != nil:
				chunks += len(e.GetChunks().GetChunkHashes())
			}
		}
	}
	return files, chunks, parts
}
