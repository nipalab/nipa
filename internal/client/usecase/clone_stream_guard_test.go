package usecase

import (
	"context"
	"encoding/binary"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"runtime/debug"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/nipalab/nipa/internal/chunker"
	"github.com/nipalab/nipa/internal/client/domain"
	"github.com/nipalab/nipa/internal/client/localrepo"
	serverDomain "github.com/nipalab/nipa/internal/domain"
	"github.com/nipalab/nipa/internal/snow"
	"github.com/nipalab/nipa/internal/treedelta"
)

// generatedManifest streams a synthetic tree without holding it: dirs
// directories of filesPerDir files, each listing chunksPerFile chunks drawn
// from a small pool, so the manifest is large while the test's own state is
// not. Every chunk is 16 bytes.
type generatedManifest struct {
	*stubRepoInterface
	dirs, filesPerDir, chunksPerFile int
	pool                             []serverDomain.Hash
	data                             map[serverDomain.Hash][]byte

	mu       sync.Mutex
	maxAsked int
}

func newGeneratedManifest(dirs, filesPerDir, chunksPerFile, poolSize int) *generatedManifest {
	head := snow.ID(5)
	g := &generatedManifest{
		stubRepoInterface: &stubRepoInterface{branch: &serverDomain.Branch{Name: "main", CommitID: &head}},
		dirs:              dirs, filesPerDir: filesPerDir, chunksPerFile: chunksPerFile,
		data: make(map[serverDomain.Hash][]byte, poolSize),
	}
	for i := 0; i < poolSize; i++ {
		b := make([]byte, 16)
		binary.LittleEndian.PutUint64(b, uint64(i))
		binary.LittleEndian.PutUint64(b[8:], uint64(i)*0x9e3779b97f4a7c15)
		h := chunker.Sum(b)
		g.pool = append(g.pool, h)
		g.data[h] = b
	}
	return g
}

func (g *generatedManifest) chunk(file, j int) serverDomain.Hash {
	return g.pool[(file*7919+j*104729)%len(g.pool)]
}

func (g *generatedManifest) StreamTreeManifestTo(_ context.Context, _, _ string, _ treedelta.Target, _ []string, sink domain.ManifestSink) ([]byte, error) {
	if err := sink.Restart(); err != nil {
		return nil, err
	}
	if err := sink.Dir("", serverDomain.Hash{1}); err != nil {
		return nil, err
	}
	hashes := make([]serverDomain.Hash, g.chunksPerFile)
	for d := 0; d < g.dirs; d++ {
		dir := fmt.Sprintf("d%04d", d)
		if err := sink.Dir(dir, serverDomain.Hash{2, byte(d)}); err != nil {
			return nil, err
		}
		for i := 0; i < g.filesPerDir; i++ {
			n := d*g.filesPerDir + i
			f := &serverDomain.File{Name: fmt.Sprintf("f%06d.bin", n), Mode: 2, IsBinary: true, Encoding: chunker.EncodingRaw}
			f.Chunks = make([]serverDomain.Chunk, g.chunksPerFile)
			for j := range f.Chunks {
				h := g.chunk(n, j)
				hashes[j] = h
				f.Chunks[j] = serverDomain.Chunk{Hash: h, SizeBytes: 16}
				f.SizeBytes += 16
			}
			f.Hash = chunker.FileHash(hashes)
			if err := sink.File(dir+"/"+f.Name, f); err != nil {
				return nil, err
			}
		}
	}
	return []byte("view"), nil
}

func (g *generatedManifest) DownloadChunks(_ context.Context, _ domain.ChunkScope, hashes []serverDomain.Hash, onChunk func(serverDomain.Hash, []byte) error) error {
	g.mu.Lock()
	g.maxAsked = max(g.maxAsked, len(hashes))
	g.mu.Unlock()
	for _, h := range hashes {
		if err := onChunk(h, g.data[h]); err != nil {
			return err
		}
	}
	return nil
}

// TestRepo_CloneStreamed_HeapDoesNotGrowWithTheManifest is the guard against
// a clone that holds the whole manifest again: half a million chunk
// references (20 MB of hashes alone, several times that as a tree, plans and
// download sets) must clone within a heap that only fits a few batches.
func TestRepo_CloneStreamed_HeapDoesNotGrowWithTheManifest(t *testing.T) {
	if testing.Short() {
		t.Skip("writes 10k files")
	}
	const (
		dirs, filesPerDir, chunksPerFile = 100, 100, 50
		heapLimit                        = 24 << 20
	)
	withCloneBatches(t, 2048, 8192)
	remote := newGeneratedManifest(dirs, filesPerDir, chunksPerFile, 4096)
	storage := &stubSecureStorage{loadResult: &domain.LoginResult{AccessToken: signTestToken(t, "secret")}}
	lr := localrepo.NewLocalRepo()
	t.Cleanup(func() { _ = lr.Close() })
	repo := NewRepo(NewAuth(nil, storage, nil), remote, lr)
	target := filepath.Join(t.TempDir(), "clone")

	// Little garbage, so the peak is about what the clone keeps.
	defer debug.SetGCPercent(debug.SetGCPercent(20))
	runtime.GC()
	var ms runtime.MemStats
	runtime.ReadMemStats(&ms)
	base, peak := ms.HeapInuse, ms.HeapInuse
	stop, done := make(chan struct{}), make(chan struct{})
	go func() {
		defer close(done)
		var ms runtime.MemStats
		for {
			select {
			case <-stop:
				return
			case <-time.After(2 * time.Millisecond):
			}
			runtime.ReadMemStats(&ms)
			peak = max(peak, ms.HeapInuse)
		}
	}()
	err := repo.Clone(context.Background(), "http://example.com/org/project", "example.com", "org", "project", "main", nil, target)
	close(stop)
	<-done
	require.NoError(t, err)

	grown := int64(peak) - int64(base)
	t.Logf("clone of %d files, %d chunk references: heap +%.1f MiB", dirs*filesPerDir, dirs*filesPerDir*chunksPerFile, float64(grown)/(1<<20))
	require.Less(t, grown, int64(heapLimit), "the clone holds more than a few batches: is the whole manifest kept again?")
	require.LessOrEqual(t, remote.maxAsked, 8192, "a download never asks for more than one batch's chunks")

	got, err := os.ReadFile(filepath.Join(target, "d0042", "f004217.bin"))
	require.NoError(t, err)
	require.Len(t, got, chunksPerFile*16)
	require.Equal(t, remote.data[remote.chunk(4217, 0)], got[:16])
	usage, err := lr.DiskUsage()
	require.NoError(t, err)
	require.Equal(t, int64(dirs*filesPerDir), usage.WorkingFiles)
}
