package localrepo

import (
	"context"
	"errors"
	"sort"

	"github.com/nipalab/nipa/internal/client/domain"
	serverDomain "github.com/nipalab/nipa/internal/domain"
	sqlcLocalrepo "github.com/nipalab/nipa/internal/repository/sqlc/localrepo"
)

// chunkKeySize is the length of the file_chunks key: the first bytes of a
// chunk hash, enough to make shared keys rare while keeping an index row
// small. A shared key only costs a candidate row that the full-hash check
// drops.
const chunkKeySize = 8

// FilesWithChunk returns the tracked files whose chunk list holds hash,
// sorted by path (FilesWithAnyChunk of one hash).
func (l *LocalRepo) FilesWithChunk(hash serverDomain.Hash) ([]domain.SnapshotFile, error) {
	return l.FilesWithAnyChunk([]serverDomain.Hash{hash})
}

// FilesWithAnyChunk returns the tracked files whose chunk list holds at least
// one of hashes, each file once, sorted by path. The candidates come from the
// file_chunks index (one key seek per hash, pathBatch keys per query, never a
// scan of the files table) and are kept only when a hash of the set sits on a
// 32-byte boundary of their chunk list.
func (l *LocalRepo) FilesWithAnyChunk(hashes []serverDomain.Hash) ([]domain.SnapshotFile, error) {
	if l.db == nil {
		return nil, errors.New("local repo not initialized")
	}
	if len(hashes) == 0 {
		return nil, nil
	}
	want := make(map[serverDomain.Hash]struct{}, len(hashes))
	var keys [][]byte
	seenKey := map[string]bool{}
	for _, h := range hashes {
		want[h] = struct{}{}
		key := string(h[:chunkKeySize])
		if !seenKey[key] {
			seenKey[key] = true
			keys = append(keys, []byte(key))
		}
	}
	q := sqlcLocalrepo.New(l.db)
	var files []domain.SnapshotFile
	seenPath := map[string]bool{}
	for start := 0; start < len(keys); start += pathBatch {
		rows, err := q.FileListByChunkKeys(context.Background(), keys[start:min(start+pathBatch, len(keys))])
		if err != nil {
			return nil, err
		}
		for _, r := range rows {
			if seenPath[r.Path] || !listsAny(r.Chunks, want) {
				continue
			}
			f, err := snapshotFile(r.Path, r.Hash, r.SizeBytes, r.Mode, r.IsBinary, r.Encoding, r.Chunks)
			if err != nil {
				return nil, err
			}
			seenPath[r.Path] = true
			files = append(files, f)
		}
	}
	sort.Slice(files, func(i, j int) bool { return files[i].Path < files[j].Path })
	return files, nil
}

// listsAny reports whether the chunk list blob holds one of want at a hash
// boundary.
func listsAny(chunks []byte, want map[serverDomain.Hash]struct{}) bool {
	for off := 0; off+chunkHashSize <= len(chunks); off += chunkHashSize {
		if _, ok := want[serverDomain.Hash(chunks[off:off+chunkHashSize])]; ok {
			return true
		}
	}
	return false
}
