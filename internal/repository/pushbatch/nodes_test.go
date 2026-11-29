package pushbatch

import (
	"context"
	"encoding/hex"
	"encoding/json"
	"errors"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/nipalab/nipa/internal/domain"
	"github.com/nipalab/nipa/internal/usecase"
)

// nodeStore records the node batches; the other statements are not used.
type nodeStore struct {
	fakeStore
	nodeBatches [][]nodeRow
	nextNodeID  int64
	nodeErr     error
	dropNode    string
}

func (s *nodeStore) InsertNodes(_ context.Context, payload []byte) (map[NodeKey]int64, error) {
	if s.nodeErr != nil {
		return nil, s.nodeErr
	}
	var rows []nodeRow
	if err := json.Unmarshal(payload, &rows); err != nil {
		return nil, err
	}
	s.nodeBatches = append(s.nodeBatches, rows)
	ids := map[NodeKey]int64{}
	for _, row := range rows {
		s.nextNodeID++
		if row.Name == s.dropNode {
			continue
		}
		key := NodeKey{Name: row.Name}
		if row.ParentID != nil {
			key.ParentID = *row.ParentID
		}
		ids[key] = 100 + s.nextNodeID
	}
	return ids, nil
}

func pushNode(id int64, name string, parent int64) usecase.PushNodeRow {
	n := usecase.PushNodeRow{ID: id, Hash: hashOf(int(id)), Name: name, Mode: 0o444}
	if parent != 0 {
		p := parent
		n.ParentID = &p
	}
	return n
}

// The breadth-first node list of a push into a/x of a tree with a, b at the
// top and x, y under a: root, a (rebuilt), b (kept), x (rebuilt), y (kept).
func pushTreeNodes() []usecase.PushNodeRow {
	return []usecase.PushNodeRow{
		pushNode(1, "root", 0),
		pushNode(2, "a", 1),
		pushNode(3, "b", 1),
		pushNode(4, "x", 2),
		pushNode(5, "y", 2),
	}
}

func TestInsertNodes_OneStatementPerLevel(t *testing.T) {
	store := &nodeStore{}
	ids, err := InsertNodes(context.Background(), store, pushTreeNodes())
	require.NoError(t, err)

	require.Len(t, store.nodeBatches, 3, "root, top level and second level")
	require.Len(t, store.nodeBatches[0], 1)
	require.Nil(t, store.nodeBatches[0][0].ParentID, "the root has no parent")
	require.Equal(t, []string{"a", "b"}, []string{store.nodeBatches[1][0].Name, store.nodeBatches[1][1].Name}, "request order within a level")
	require.Equal(t, []string{"x", "y"}, []string{store.nodeBatches[2][0].Name, store.nodeBatches[2][1].Name})

	require.Equal(t, map[int64]int64{1: 101, 2: 102, 3: 103, 4: 104, 5: 105}, ids)
	require.Equal(t, int64(101), *store.nodeBatches[1][0].ParentID, "a child carries its parent's real id")
	require.Equal(t, int64(102), *store.nodeBatches[2][1].ParentID)
	row := store.nodeBatches[1][1]
	require.Equal(t, hex.EncodeToString(hashOf(3).Bytes()), row.Hash)
	require.Equal(t, int64(0o444), row.Mode)
}

func TestInsertNodes_SplitsWideLevels(t *testing.T) {
	old := nodeBatch
	nodeBatch = 2
	t.Cleanup(func() { nodeBatch = old })
	store := &nodeStore{}
	nodes := []usecase.PushNodeRow{pushNode(1, "root", 0)}
	for i := int64(2); i <= 6; i++ {
		nodes = append(nodes, pushNode(i, string(rune('a'+i)), 1))
	}
	ids, err := InsertNodes(context.Background(), store, nodes)
	require.NoError(t, err)
	require.Len(t, ids, 6)
	require.Len(t, store.nodeBatches, 4, "the root, then five children in batches of two")
}

func TestInsertNodes_Errors(t *testing.T) {
	t.Run("statement", func(t *testing.T) {
		boom := errors.New("db down")
		_, err := InsertNodes(context.Background(), &nodeStore{nodeErr: boom}, pushTreeNodes())
		require.ErrorIs(t, err, boom)
	})
	t.Run("a node the database did not return", func(t *testing.T) {
		_, err := InsertNodes(context.Background(), &nodeStore{dropNode: "y"}, pushTreeNodes())
		var domErr *domain.Error
		require.ErrorAs(t, err, &domErr)
		require.Equal(t, 500, domErr.Code)
		require.Contains(t, domErr.InternalMessage, `"y"`)
	})
	t.Run("a parent outside the push", func(t *testing.T) {
		_, err := InsertNodes(context.Background(), &nodeStore{}, []usecase.PushNodeRow{pushNode(1, "root", 0), pushNode(2, "a", 9)})
		var domErr *domain.Error
		require.ErrorAs(t, err, &domErr)
		require.Equal(t, 500, domErr.Code)
	})
	t.Run("a name twice under one parent", func(t *testing.T) {
		store := &nodeStore{}
		_, err := InsertNodes(context.Background(), store, []usecase.PushNodeRow{pushNode(1, "root", 0), pushNode(2, "a", 1), pushNode(3, "a", 1)})
		var domErr *domain.Error
		require.ErrorAs(t, err, &domErr)
		require.Equal(t, 500, domErr.Code)
		require.Len(t, store.nodeBatches, 1, "nothing of the bad level is written")
	})
	t.Run("no nodes", func(t *testing.T) {
		store := &nodeStore{}
		ids, err := InsertNodes(context.Background(), store, nil)
		require.NoError(t, err)
		require.Empty(t, ids)
		require.Empty(t, store.nodeBatches)
	})
}
