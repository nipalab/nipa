package e2e

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/require"

	eedb "github.com/nipalab/nipa/ee/db"
	"github.com/nipalab/nipa/internal/chunker"
	clientdomain "github.com/nipalab/nipa/internal/client/domain"
	"github.com/nipalab/nipa/internal/config"
)

// TestEnterpriseCorruptChunkReportRepairs is the repair path end to end in
// head mode: garbage planted at a chunk's key is accepted by the push's size
// check, a clone fails on the hash, reports the chunk, the server reads it
// back and deletes the object, a push of the same content (staged again)
// uploads it again, and a clone then succeeds.
func TestEnterpriseCorruptChunkReportRepairs(t *testing.T) {
	ctx := context.Background()
	dbConn, err := eedb.Open(testPGDSN, eedb.PoolConfig{})
	require.NoError(t, err)
	t.Cleanup(func() { _ = dbConn.Close() })
	require.NoError(t, eedb.MigrateUp(dbConn))

	store := newS3ChunkStore(t)
	host, _ := startEnterpriseServerWith(t, dbConn, store, mustSnowNode(t, 0), serverOptions{verifyMode: config.ChunkVerifyModeHead})
	repo, pusher := connectClient(t, host)
	url := "http://" + host + "/" + e2eOrgSlug + "/" + e2eProjectSlug
	work := filepath.Join(t.TempDir(), "work")
	require.NoError(t, repo.Clone(ctx, url, host, e2eOrgSlug, e2eProjectSlug, "", nil, work))

	nonce := make([]byte, 8)
	_, err = rand.Read(nonce)
	require.NoError(t, err)
	content := "content whose stored copy goes bad " + hex.EncodeToString(nonce) + "\n"
	_, chunks, err := chunker.EncodeBytes([]byte(content), "bad.txt", false, "")
	require.NoError(t, err)
	require.Len(t, chunks, 1)
	hash, data := chunks[0].Hash, chunks[0].Data
	project := defaultProjectID(t, dbConn)
	garbage := make([]byte, len(data))
	require.NoError(t, store.Put(ctx, project, hash, garbage))

	writeFile(t, work, "bad.txt", content)
	stagePath(t, work, "bad.txt")
	require.NoError(t, pusher.Run(ctx, work, "push over garbage"), "head mode accepts garbage of a legal size")

	broken := filepath.Join(t.TempDir(), "broken")
	err = repo.Clone(ctx, url, host, e2eOrgSlug, e2eProjectSlug, "", nil, broken)
	require.Error(t, err)
	var reported *clientdomain.ReportedChunkError
	require.True(t, errors.As(err, &reported), "got %v", err)
	require.Equal(t, hash, reported.Hash)
	require.Equal(t, clientdomain.CorruptChunkRemoved, reported.Outcome)
	require.ErrorContains(t, err, "needs to push it again")
	exists, err := store.Exists(ctx, project, hash)
	require.NoError(t, err)
	require.False(t, exists, "the report deleted the damaged object")

	stagePath(t, work, "bad.txt")
	require.NoError(t, pusher.Run(ctx, work, "push the same content again"))
	got, err := store.Get(ctx, project, hash)
	require.NoError(t, err)
	require.Equal(t, data, got, "staging the unchanged file and pushing uploads the chunk again")

	fixed := filepath.Join(t.TempDir(), "fixed")
	require.NoError(t, repo.Clone(ctx, url, host, e2eOrgSlug, e2eProjectSlug, "", nil, fixed))
	require.Equal(t, content, readFile(t, fixed, "bad.txt"))
}
