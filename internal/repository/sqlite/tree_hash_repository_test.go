package sqlite

import (
	"context"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/nipalab/nipa/internal/domain"
	"github.com/nipalab/nipa/internal/usecase"
)

// TestTreeHashRepository_NothingPending: on the immutable tree tables the
// tree hash backfill has nothing to do. A pass covers an empty range, writes
// nothing and touches no table (the repository holds no database at all), and
// no root has a legacy hash.
func TestTreeHashRepositorySQLite_NothingPending(t *testing.T) {
	ctx := context.Background()
	repo := NewTreeHashRepository(nil)

	result, err := usecase.BackfillTreeHashes(ctx, repo)
	require.NoError(t, err)
	require.Equal(t, usecase.TreeHashBackfillResult{}, result)

	legacy, err := repo.LegacyTreeHash(ctx, 1)
	require.NoError(t, err)
	require.Nil(t, legacy)

	maxID, err := repo.MaxTreeNodeID(ctx)
	require.NoError(t, err)
	require.Zero(t, maxID)
	seeds, err := repo.TreeHashSeeds(ctx, 0, 10)
	require.NoError(t, err)
	require.Empty(t, seeds)
	files, err := repo.TreeHashFiles(ctx, 1)
	require.NoError(t, err)
	require.Empty(t, files)
	children, err := repo.TreeHashChildren(ctx, 1)
	require.NoError(t, err)
	require.Empty(t, children)
	byHash, err := repo.TreeHashNodesByHash(ctx, domain.Hash{})
	require.NoError(t, err)
	require.Empty(t, byHash)
	dangling, err := repo.TreeHashDanglingReferences(ctx, 0, 10)
	require.NoError(t, err)
	require.Empty(t, dangling)
	_, err = repo.TreeHashNode(ctx, 1)
	require.True(t, domain.IsErrorNotFound(err))

	for _, write := range []error{
		repo.SetTreeNodeHash(ctx, 1, domain.Hash{}),
		repo.SaveTreeHashRewrite(ctx, domain.Hash{}, domain.Hash{1}),
		repo.SaveLegacyTreeHash(ctx, 1, domain.Hash{}),
	} {
		requireInternal(t, write, "retired")
	}
}
