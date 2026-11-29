package daemon

import (
	"encoding/binary"
	"image"
	"math/rand/v2"
	"os"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/nipalab/nipa/internal/client/grpc/daemonpb"
	"github.com/nipalab/nipa/internal/client/usecase"
	"github.com/nipalab/nipa/internal/diff"
	serverDomain "github.com/nipalab/nipa/internal/domain"
)

// Benchmarks for a two-sided image compare (finding 4 in
// docs/DESKTOP_LARGE_ASSETS.md). The 8192² variants allocate more than a
// gigabyte per cold run and only run with NIPA_BENCH_8K=1.
//
//	go test ./internal/client/daemon -run '^$' -bench PreviewPair -benchmem -benchtime 5x

func benchSides(b *testing.B) []int {
	sides := []int{4096}
	if os.Getenv("NIPA_BENCH_8K") != "" {
		sides = append(sides, 8192)
	}
	return sides
}

// benchNoise is an RGBA image of random pixels in the given rectangle.
func benchNoise(side int, seed uint64) *image.NRGBA {
	img := image.NewNRGBA(image.Rect(0, 0, side, side))
	r := rand.New(rand.NewPCG(seed, 7))
	for i := 0; i+8 <= len(img.Pix); i += 8 {
		binary.LittleEndian.PutUint64(img.Pix[i:], r.Uint64())
	}
	return img
}

// benchDDS is a DXT1 texture with a full mip chain and random blocks.
func benchDDS(side int, seed uint64) []byte {
	levels := 0
	size := 0
	for s := side; ; s /= 2 {
		size += max((s+3)/4, 1) * max((s+3)/4, 1) * 8
		levels++
		if s == 1 {
			break
		}
	}
	data := make([]byte, 128+size)
	copy(data, "DDS ")
	le := binary.LittleEndian
	le.PutUint32(data[4:], 124)
	le.PutUint32(data[8:], 0x1|0x2|0x4|0x1000|0x20000)
	le.PutUint32(data[12:], uint32(side))
	le.PutUint32(data[16:], uint32(side))
	le.PutUint32(data[28:], uint32(levels))
	le.PutUint32(data[76:], 32)
	le.PutUint32(data[80:], 0x4)
	copy(data[84:], "DXT1")
	r := rand.New(rand.NewPCG(seed, 9))
	for i := 128; i+8 <= len(data); i += 8 {
		le.PutUint64(data[i:], r.Uint64())
	}
	return data
}

func benchPairServer(b *testing.B, ext string, oldData, newData []byte) (*Server, string, *thumbRunner) {
	b.Helper()
	runner := &thumbRunner{files: map[string]*thumbFile{
		"old" + ext: {stat: storedStat("old"+ext, int64(len(oldData)), 1), data: oldData},
		"new" + ext: {stat: storedStat("new"+ext, int64(len(newData)), 2), data: newData},
	}}
	root := newTestClone(b)
	srv := newOpServer(b, RepoOps{Diff: SerialDiff(runner)})
	_, err := srv.repos.watch(root)
	require.NoError(b, err)
	return srv, root, runner
}

func runBenchPreview(b *testing.B, srv *Server, req *daemonpb.PreviewRequest) {
	stream := previewStream()
	if err := srv.Preview(req, stream); err != nil {
		b.Fatal(err)
	}
	// Only the last event is checked, so the benchmark does not count the
	// cost of reassembling the PNGs.
	events := stream.all()
	if len(events) == 0 || events[len(events)-1].GetDiff() == nil {
		b.Fatal("preview did not end with a diff")
	}
}

// rehash gives both sides a new content hash, so a cache keyed by it misses.
func rehash(r *thumbRunner, ext string, i int) {
	for n, name := range []string{"old" + ext, "new" + ext} {
		f, _ := r.file(name)
		f.stat.Entry = diff.Entry{Path: name, SizeBytes: f.stat.Entry.SizeBytes, IsBinary: true, Hash: serverDomain.Hash{byte(n), byte(i), byte(i >> 8), byte(i >> 16)}}
		r.set(name, *f)
	}
}

func pairRequest(root, ext string, level, face int32) *daemonpb.PreviewRequest {
	return &daemonpb.PreviewRequest{
		Root:  root,
		Old:   &daemonpb.BlobRef{Source: string(usecase.BlobSnapshot), Path: "old" + ext},
		New:   &daemonpb.BlobRef{Source: string(usecase.BlobSnapshot), Path: "new" + ext},
		Level: level,
		Face:  face,
	}
}

func BenchmarkPreviewPairPNG(b *testing.B) {
	for _, side := range benchSides(b) {
		oldPNG := pngBytes(b, benchNoise(side, 1))
		newPNG := pngBytes(b, benchNoise(side, 2))
		b.Run(sizeName(side)+"/cold", func(b *testing.B) {
			srv, root, runner := benchPairServer(b, ".png", oldPNG, newPNG)
			b.ReportAllocs()
			b.ResetTimer()
			for i := range b.N {
				b.StopTimer()
				rehash(runner, ".png", i+1)
				b.StartTimer()
				runBenchPreview(b, srv, pairRequest(root, ".png", 0, 0))
			}
		})
		b.Run(sizeName(side)+"/warm", func(b *testing.B) {
			srv, root, _ := benchPairServer(b, ".png", oldPNG, newPNG)
			runBenchPreview(b, srv, pairRequest(root, ".png", 0, 0))
			b.ReportAllocs()
			b.ResetTimer()
			for range b.N {
				runBenchPreview(b, srv, pairRequest(root, ".png", 0, 0))
			}
		})
	}
}

// BenchmarkPreviewPairDDSLevelSwitch alternates between mip levels 0 and 1
// of the same DXT1 pair, as the level picker in ImageDiff does.
func BenchmarkPreviewPairDDSLevelSwitch(b *testing.B) {
	for _, side := range benchSides(b) {
		oldDDS, newDDS := benchDDS(side, 1), benchDDS(side, 2)
		b.Run(sizeName(side)+"/first-visit", func(b *testing.B) {
			srv, root, runner := benchPairServer(b, ".dds", oldDDS, newDDS)
			runBenchPreview(b, srv, pairRequest(root, ".dds", 0, 0))
			b.ReportAllocs()
			b.ResetTimer()
			for i := range b.N {
				b.StopTimer()
				rehash(runner, ".dds", i+1)
				runBenchPreview(b, srv, pairRequest(root, ".dds", 0, 0))
				b.StartTimer()
				runBenchPreview(b, srv, pairRequest(root, ".dds", 1, 0))
			}
		})
		b.Run(sizeName(side)+"/revisit", func(b *testing.B) {
			srv, root, _ := benchPairServer(b, ".dds", oldDDS, newDDS)
			runBenchPreview(b, srv, pairRequest(root, ".dds", 0, 0))
			runBenchPreview(b, srv, pairRequest(root, ".dds", 1, 0))
			b.ReportAllocs()
			b.ResetTimer()
			for i := range b.N {
				runBenchPreview(b, srv, pairRequest(root, ".dds", int32(i%2), 0))
			}
		})
	}
}

func sizeName(side int) string {
	if side == 8192 {
		return "8192"
	}
	return "4096"
}
