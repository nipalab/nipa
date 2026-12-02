package serverapp

import (
	"context"
	"errors"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/nipalab/nipa/db/dbtest"
	"github.com/nipalab/nipa/internal/repository/sqlite"
	"github.com/nipalab/nipa/internal/usecase"
)

// stubTreeHashes is the sqlite repository with a pretend id range and lock
// error, for the paths a converted database never takes.
type stubTreeHashes struct {
	*sqlite.TreeHashRepository
	maxID   int64
	lockErr error
}

func (s stubTreeHashes) MaxTreeNodeID(context.Context) (int64, error) { return s.maxID, nil }

func (s stubTreeHashes) WithTreeHashBackfillLock(ctx context.Context, fn func(ctx context.Context, state usecase.TreeHashBackfillState) (int64, error)) error {
	if s.lockErr != nil {
		return s.lockErr
	}
	return s.TreeHashRepository.WithTreeHashBackfillLock(ctx, fn)
}

func TestBackfillTreeHashes(t *testing.T) {
	ctx := context.Background()
	conn := dbtest.SQLite(t)
	repo := sqlite.NewTreeHashRepository(conn)

	// The immutable tree tables leave nothing to backfill, and the pass
	// touches no table: a closed database does not matter to it.
	require.NoError(t, BackfillTreeHashes(ctx, repo))
	require.NoError(t, conn.Close())
	require.NoError(t, BackfillTreeHashes(ctx, repo))

	// A range with nothing in it is logged and done.
	require.NoError(t, BackfillTreeHashes(ctx, stubTreeHashes{TreeHashRepository: repo, maxID: 5}))
	require.ErrorContains(t, BackfillTreeHashes(ctx, stubTreeHashes{TreeHashRepository: repo, lockErr: errors.New("boom")}), "tree hash backfill")
}
