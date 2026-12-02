package sqlite

import (
	"context"
	"database/sql"

	"github.com/nipalab/nipa/internal/domain"
	"github.com/nipalab/nipa/internal/treehash"
	"github.com/nipalab/nipa/internal/usecase"
)

// TreeHashRepository implements usecase.TreeHashRepository for a database on
// the immutable tree tables, where the tree hash backfill has nothing to do:
// the tree conversion (internal/treeconvert) recomputed every tree hash from its
// listing in the current format, and pushes store only current-format hashes.
// A backfill pass therefore sees an empty id range and stops without touching
// any table (tree_nodes and the tree_hash_* tables are frozen); the write
// methods are never reached and refuse.
//
// LegacyTreeHash always reports none: the pre-backfill root hashes were keyed
// by tree_nodes ids, which no commit references any more. A client that
// still sends such a base tree hash is refused like any outdated base (the
// branch moved; update and push again).
type TreeHashRepository struct{}

var _ usecase.TreeHashRepository = (*TreeHashRepository)(nil)

func NewTreeHashRepository(*sql.DB) *TreeHashRepository {
	return &TreeHashRepository{}
}

func retiredTreeHashWrite() error {
	return domain.NewErrorInternalServer("the tree hash backfill is retired on sqlite (trees are converted)")
}

// WithTreeHashBackfillLock runs fn without a transaction on an empty state:
// with MaxTreeNodeID 0 the pass covers nothing. Nothing is stored.
func (r *TreeHashRepository) WithTreeHashBackfillLock(ctx context.Context, fn func(ctx context.Context, state usecase.TreeHashBackfillState) (int64, error)) error {
	_, err := fn(ctx, usecase.TreeHashBackfillState{})
	return err
}

func (r *TreeHashRepository) MaxTreeNodeID(context.Context) (int64, error) { return 0, nil }

func (r *TreeHashRepository) TreeHashSeeds(context.Context, int64, int64) ([]int64, error) {
	return nil, nil
}

func (r *TreeHashRepository) TreeHashNode(context.Context, int64) (*usecase.TreeHashNode, error) {
	return nil, domain.NewErrorRecordNotFound()
}

func (r *TreeHashRepository) TreeHashFiles(context.Context, int64) ([]treehash.FileEntry, error) {
	return nil, nil
}

func (r *TreeHashRepository) TreeHashChildren(context.Context, int64) ([]usecase.TreeHashNode, error) {
	return nil, nil
}

func (r *TreeHashRepository) TreeHashNodesByHash(context.Context, domain.Hash) ([]usecase.TreeHashNode, error) {
	return nil, nil
}

func (r *TreeHashRepository) TreeHashDanglingReferences(context.Context, int64, int64) ([]usecase.TreeHashDanglingReference, error) {
	return nil, nil
}

func (r *TreeHashRepository) SaveTreeHashRewrite(context.Context, domain.Hash, domain.Hash) error {
	return retiredTreeHashWrite()
}

func (r *TreeHashRepository) SetTreeNodeHash(context.Context, int64, domain.Hash) error {
	return retiredTreeHashWrite()
}

func (r *TreeHashRepository) SaveLegacyTreeHash(context.Context, int64, domain.Hash) error {
	return retiredTreeHashWrite()
}

func (r *TreeHashRepository) LegacyTreeHash(context.Context, int64) (*domain.Hash, error) {
	return nil, nil
}
