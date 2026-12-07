package localrepo

import (
	"context"
	"errors"

	"github.com/nipalab/nipa/internal/client/domain"
	sqlcLocalrepo "github.com/nipalab/nipa/internal/repository/sqlc/localrepo"
)

// walkPageRows is how many rows one page of a walk reads.
var walkPageRows = 4096

// WalkSnapshotHeads calls fn for every tracked file in path order without its
// chunk list (Chunks is nil), reading a page of rows at a time: the caller
// keeps what it needs instead of every row and chunk list Snapshot returns.
// The encoding labels are shared between rows.
func (l *LocalRepo) WalkSnapshotHeads(fn func(domain.SnapshotFile) error) error {
	if l.db == nil {
		return errors.New("local repo not initialized")
	}
	ctx := context.Background()
	q := sqlcLocalrepo.New(l.db)
	encodings := map[string]string{}
	after := ""
	for {
		rows, err := q.SnapshotHeadPage(ctx, sqlcLocalrepo.SnapshotHeadPageParams{After: after, PageSize: int64(walkPageRows)})
		if err != nil {
			return err
		}
		for _, r := range rows {
			encoding, ok := encodings[r.Encoding]
			if !ok {
				encoding = r.Encoding
				encodings[encoding] = encoding
			}
			if err := fn(domain.SnapshotFile{
				Path:      stripRoot(r.Path),
				Hash:      hashFromBytes(r.Hash),
				Mode:      int(r.Mode),
				IsBinary:  r.IsBinary,
				Encoding:  encoding,
				SizeBytes: r.SizeBytes,
			}); err != nil {
				return err
			}
		}
		if len(rows) < walkPageRows {
			return nil
		}
		after = rows[len(rows)-1].Path
	}
}

// WalkSnapshot calls fn for every tracked file in path order with its chunk
// list, like Snapshot, but a page of rows at a time.
func (l *LocalRepo) WalkSnapshot(fn func(domain.SnapshotFile) error) error {
	if l.db == nil {
		return errors.New("local repo not initialized")
	}
	ctx := context.Background()
	q := sqlcLocalrepo.New(l.db)
	after := ""
	for {
		rows, err := q.SnapshotFilePage(ctx, sqlcLocalrepo.SnapshotFilePageParams{After: after, PageSize: int64(walkPageRows)})
		if err != nil {
			return err
		}
		for _, r := range rows {
			f, err := snapshotFile(r.Path, r.Hash, r.SizeBytes, r.Mode, r.IsBinary, r.Encoding, r.Chunks)
			if err != nil {
				return err
			}
			if err := fn(f); err != nil {
				return err
			}
		}
		if len(rows) < walkPageRows {
			return nil
		}
		after = rows[len(rows)-1].Path
	}
}

// WalkStatCache calls fn for every stat cache fingerprint in path order, a
// page of rows at a time.
func (l *LocalRepo) WalkStatCache(fn func(path string, entry domain.StatEntry) error) error {
	if l.db == nil {
		return errors.New("local repo not initialized")
	}
	ctx := context.Background()
	q := sqlcLocalrepo.New(l.db)
	after := ""
	for {
		rows, err := q.StatCachePage(ctx, sqlcLocalrepo.StatCachePageParams{After: after, PageSize: int64(walkPageRows)})
		if err != nil {
			return err
		}
		for _, r := range rows {
			if err := fn(r.Path, domain.StatEntry{
				SizeBytes: r.SizeBytes,
				MtimeNS:   r.MtimeNs,
				Mode:      int(r.Mode),
				Hash:      hashFromBytes(r.Hash),
				CachedAt:  r.CachedAt,
			}); err != nil {
				return err
			}
		}
		if len(rows) < walkPageRows {
			return nil
		}
		after = rows[len(rows)-1].Path
	}
}
