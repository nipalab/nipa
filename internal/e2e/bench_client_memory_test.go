package e2e

import (
	"bufio"
	"bytes"
	"context"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"runtime/debug"
	"runtime/pprof"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/nipalab/nipa/internal/chunker"
	clientgrpc "github.com/nipalab/nipa/internal/client/grpc"
	"github.com/nipalab/nipa/internal/client/localrepo"
	clientusecase "github.com/nipalab/nipa/internal/client/usecase"
)

// clientMemoryServeEnv makes TestClientMemoryServer run: the harness starts
// the server in a child process so the client's heap is measured alone.
const clientMemoryServeEnv = "NIPA_BENCH_CLIENT_MEMORY_SERVE"

// TestClientMemoryServer is the server half of TestClientMemory, run in a
// child process of it: it serves an in-process nipad (sqlite, local chunks),
// prints its address and stops when its stdin closes.
func TestClientMemoryServer(t *testing.T) {
	if os.Getenv(clientMemoryServeEnv) != "1" {
		t.Skip("the server half of TestClientMemory")
	}
	host := startTestServer(t, openTestDB(t))
	fmt.Printf("NIPA_SERVER_ADDR=%s\n", host)
	_, _ = io.Copy(io.Discard, os.Stdin)
}

// startClientMemoryServer runs TestClientMemoryServer in a child process
// and returns its address.
func startClientMemoryServer(t *testing.T) string {
	t.Helper()
	cmd := exec.Command(os.Args[0], "-test.run=^TestClientMemoryServer$", "-test.timeout=0", "-test.count=1")
	cmd.Env = append(os.Environ(), clientMemoryServeEnv+"=1")
	cmd.Stderr = os.Stderr
	stdin, err := cmd.StdinPipe()
	require.NoError(t, err)
	stdout, err := cmd.StdoutPipe()
	require.NoError(t, err)
	require.NoError(t, cmd.Start())
	t.Cleanup(func() {
		_ = stdin.Close()
		_ = cmd.Wait()
	})
	scanner := bufio.NewScanner(stdout)
	for scanner.Scan() {
		if addr, ok := strings.CutPrefix(scanner.Text(), "NIPA_SERVER_ADDR="); ok {
			go func() { _, _ = io.Copy(io.Discard, stdout) }()
			return addr
		}
	}
	t.Fatalf("the server process ended before it printed its address: %v", scanner.Err())
	return ""
}

// clientMemRepo describes the synthetic working tree: memRepoPath's layout (60
// files per leaf directory, so 1M files make the load test's ~16.7k
// directories), 38% small text files (one compressed chunk each) and binary
// files of 100..1500 bytes cut by a 32/64/256-byte chunker profile into ~1..20
// chunks (~10 on average), so the repository has the load test's ~7 chunks per
// file without its terabyte.
func clientMemRepoFile(i int) (path string, data []byte) {
	path = memRepoPath(i)
	x := uint32(i)*2654435761 + 1
	next := func() byte {
		x = x*1664525 + 1013904223
		return byte(x >> 24)
	}
	if i%100 < 38 {
		path = strings.TrimSuffix(path, ".bin") + ".lua"
		n := 200 + i%1800
		var b bytes.Buffer
		for b.Len() < n {
			fmt.Fprintf(&b, "local v%d = %d -- script %d\n", b.Len(), next(), i)
		}
		return path, b.Bytes()[:n]
	}
	n := 100 + (i*7919)%1400
	data = make([]byte, n)
	for j := range data {
		data[j] = next()
	}
	data[0] = 0 // always binary
	return path, data
}

func writeClientMemRepo(t *testing.T, root string, total int) {
	t.Helper()
	made := map[string]bool{}
	for i := 0; i < total; i++ {
		path, data := clientMemRepoFile(i)
		fp := filepath.Join(root, filepath.FromSlash(path))
		if dir := filepath.Dir(fp); !made[dir] {
			require.NoError(t, os.MkdirAll(dir, 0o755))
			made[dir] = true
		}
		require.NoError(t, os.WriteFile(fp, data, 0o644))
	}
}

type clientMemResult struct {
	name  string
	peak  float64
	wall  time.Duration
	notes string
}

// TestClientMemory measures the client's peak heap for the operations whose
// memory grew with the repository: the first push of a whole tree (add, then
// push), a fresh full clone, and status right after the clone, warm, and with
// --no-cache. The server runs in a child process, so the heap measured is the
// client's. It is skipped unless NIPA_BENCH_CLIENT_MEMORY_FILES is set (e.g.
// 200000). NIPA_BENCH_MEMORY_PROFILE=<dir> writes a heap profile taken near
// each peak (<op>.heap). The peak is HeapInuse sampled every 5 ms minus the
// heap before the operation, so it includes garbage not collected yet, like
// RSS does. Upload and download workers are the load test's (16 and 64);
// the upload window is 1 MiB (see below).
// TMPDIR decides where the trees go (two copies, ~1.1 KiB per file plus the
// local databases); keep it off tmpfs for big runs.
//
//	NIPA_BENCH_CLIENT_MEMORY_FILES=200000 go test ./internal/e2e -run '^TestClientMemory$' -count=1 -v -timeout 60m
func TestClientMemory(t *testing.T) {
	total, err := strconv.Atoi(os.Getenv("NIPA_BENCH_CLIENT_MEMORY_FILES"))
	if err != nil || total <= 0 {
		t.Skip("set NIPA_BENCH_CLIENT_MEMORY_FILES=<count> to run the client memory harness")
	}
	profileDir := os.Getenv("NIPA_BENCH_MEMORY_PROFILE")
	t.Cleanup(chunker.SetHarnessConfig(chunker.Config{Min: 32, Avg: 64, Max: 256}))
	ctx := context.Background()
	host := startClientMemoryServer(t)

	transport := clientgrpc.NewTransport()
	store := newMemoryStore()
	session := clientusecase.NewSession(store, transport, failPrompt{})
	// The upload window is 1 MiB instead of 32: windows are sized in bytes,
	// and 32 MiB of the harness's 64-byte chunks would be half a million
	// chunk structs per window where real 64 KiB..16 MiB chunks make a few
	// hundred. A real push buffers up to 6 windows of data on top of what
	// this measures (~192 MiB with the default window).
	grpcClient := clientgrpc.NewClient(transport, session,
		clientgrpc.WithUploadWorkers(16), clientgrpc.WithDownloadWorkers(64), clientgrpc.WithUploadWindowMiB(1))
	require.NoError(t, grpcClient.Connect(ctx, host))
	login, err := grpcClient.LoginWithUsernamePassword(ctx, host, e2eSuperAdminEmail, e2eSuperAdminPass)
	require.NoError(t, err)
	require.NoError(t, store.SaveToken(login))
	auth := clientusecase.NewAuth(grpcClient, store, failPrompt{})
	url := "http://" + host + "/" + e2eOrgSlug + "/" + e2eProjectSlug

	var results []clientMemResult
	measure := func(name string, fn func() string) {
		runtime.GC()
		debug.FreeOSMemory()
		sampler := startHeapSampler(profileDir != "")
		start := time.Now()
		notes := fn()
		wall := time.Since(start)
		peak, base := sampler.finish()
		if profileDir != "" {
			require.NoError(t, os.WriteFile(filepath.Join(profileDir, name+".heap"), sampler.profile.Bytes(), 0o644))
		}
		results = append(results, clientMemResult{name: name, peak: peak - base, wall: wall, notes: notes})
		t.Logf("%-18s peak heap +%7.1f MiB (base %.1f MiB) in %s %s", name, peak-base, base, wall.Round(time.Millisecond), notes)
	}

	runtime.MemProfileRate = 256 << 10
	source := filepath.Join(t.TempDir(), "source")
	require.NoError(t, clientusecase.NewRepo(auth, grpcClient, localrepo.NewLocalRepo()).Clone(ctx, url, host, e2eOrgSlug, e2eProjectSlug, "", nil, source))
	start := time.Now()
	writeClientMemRepo(t, source, total)
	t.Logf("repo: %d files, %d leaf directories (written in %s)", total, (total+memRepoFilesPerDir-1)/memRepoFilesPerDir, time.Since(start).Round(time.Millisecond))

	measure("add", func() string {
		wc, err := clientusecase.NewWorkingCopy(localrepo.NewLocalRepo(), source)
		require.NoError(t, err)
		require.NoError(t, wc.Add(ctx, []string{"."}, clientusecase.AddOptions{NoProvenance: true}))
		return ""
	})
	measure("push", func() string {
		require.NoError(t, clientusecase.NewPush(auth, grpcClient, localrepo.NewLocalRepo()).Run(ctx, source, "first push"))
		return ""
	})
	checkout := filepath.Join(t.TempDir(), "checkout")
	measure("clone", func() string {
		require.NoError(t, clientusecase.NewRepo(auth, grpcClient, localrepo.NewLocalRepo()).Clone(ctx, url, host, e2eOrgSlug, e2eProjectSlug, "", nil, checkout))
		return ""
	})
	status := func(name string, opts clientusecase.StatusOptions) {
		measure(name, func() string {
			wc, err := clientusecase.NewWorkingCopy(localrepo.NewLocalRepo(), checkout)
			require.NoError(t, err)
			st, err := wc.Status(ctx, opts)
			require.NoError(t, err)
			require.Empty(t, st.Modified, "a fresh clone has no modified file")
			require.Empty(t, st.Untracked)
			require.Empty(t, st.Missing)
			return ""
		})
	}
	status("status-after-clone", clientusecase.StatusOptions{})
	status("status-warm", clientusecase.StatusOptions{})
	status("status-no-cache", clientusecase.StatusOptions{NoCache: true})

	snap := snapshotOf(t, checkout)
	require.Len(t, snap.Files, total)
	chunks := 0
	for _, f := range snap.Files {
		chunks += len(f.Chunks)
	}
	t.Logf("summary for %d files, %d chunks:", total, chunks)
	for _, r := range results {
		t.Logf("  %-18s %8.1f MiB %10s", r.name, r.peak, r.wall.Round(time.Millisecond))
	}
	if profileDir != "" {
		var b bytes.Buffer
		require.NoError(t, pprof.Lookup("allocs").WriteTo(&b, 0))
		require.NoError(t, os.WriteFile(filepath.Join(profileDir, "all.allocs"), b.Bytes(), 0o644))
	}
}
