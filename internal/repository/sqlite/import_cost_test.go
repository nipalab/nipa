package sqlite

import (
	"crypto/sha256"
	"fmt"
	"testing"

	"github.com/nipalab/nipa/internal/domain"
	"github.com/nipalab/nipa/internal/treehash"
	"github.com/nipalab/nipa/internal/usecase"
)

// BenchmarkImport_History times a git import of a linear history through the
// import usecase and the sqlite repository: a first commit of 4,000 files in
// 80 directories, then one commit per iteration changing 5 files in 5
// directories and removing one, each on the previous commit (ns/op is per
// imported commit).
func BenchmarkImport_History(b *testing.B) {
	f := newPathHistoryFixture(b)
	imp := usecase.NewImport(allowAllPermissions{}, NewBranchRepository(f.pushes.db), f.pushes, nil, nil, nil, nil, nil, nil, newTestNode(b))
	pushFile := func(path, content string) *domain.PushFile {
		chunk := domain.Hash(sha256.Sum256([]byte(content)))
		if err := f.pushes.InsertChunksIfNotExist(f.ctx, 1, []usecase.ChunkRef{{Hash: chunk, SizeBytes: int64(len(content))}}); err != nil {
			b.Fatal(err)
		}
		return &domain.PushFile{Path: path, Mode: 0o644, SizeBytes: int64(len(content)), Encoding: "raw",
			FileHash: treehash.FileHash([]domain.Hash{chunk}), ChunkHashes: []domain.Hash{chunk}}
	}
	path := func(i int) string { return fmt.Sprintf("d%02d/f%03d.txt", i%80, i/80) }
	var seed []*domain.PushFile
	for i := 0; i < 4000; i++ {
		seed = append(seed, pushFile(path(i), fmt.Sprintf("seed %d", i)))
	}
	origin := func(n int) string { return fmt.Sprintf("git:default:%040x", n) }
	if _, err := imp.Commit(f.ctx, 1, usecase.ImportCommit{Origin: origin(0), Message: "seed", Files: seed}); err != nil {
		b.Fatal(err)
	}
	b.ReportAllocs()
	b.ResetTimer()
	for n := 1; n <= b.N; n++ {
		var files []*domain.PushFile
		for k := 0; k < 5; k++ {
			files = append(files, pushFile(path((n*7+k*813)%4000), fmt.Sprintf("change %d %d", n, k)))
		}
		var removed []string
		if victim := path((n*131 + 3999) % 4000); n%2 == 0 {
			removed = []string{victim}
			for _, f := range files {
				if f.Path == victim {
					removed = nil
				}
			}
		}
		if _, err := imp.Commit(f.ctx, 1, usecase.ImportCommit{Origin: origin(n), ParentOrigins: []string{origin(n - 1)}, Message: "change", Files: files, Removed: removed}); err != nil {
			b.Fatal(err)
		}
	}
}
