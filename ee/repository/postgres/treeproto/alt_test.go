//go:build treeproto

package treeproto

import (
	"context"
	"database/sql"

	"github.com/nipalab/nipa/internal/domain"
)

// altLayout estimates the cheaper alternative: keep today's tables but store
// each ref row's content node id, so reads skip the content-node lateral
// lookup. The pointer lives in a side table (tp_alt.node_content) of the
// scratch database instead of a tree_nodes column; reads join it by primary
// key exactly as they would read the column through tree_nodes' primary key.
// Writes are today's (the push knows each kept sibling's content id from the
// base read, so the column would cost no extra statement); only the reads are
// measured.
type altLayout struct {
	*currentLayout
}

func (a altLayout) Name() string { return "content-ptr" }

const altSchema = `
CREATE SCHEMA IF NOT EXISTS tp_alt;
DROP TABLE IF EXISTS tp_alt.node_content;
CREATE TABLE tp_alt.node_content (node_id BIGINT PRIMARY KEY, content_id BIGINT NOT NULL);
INSERT INTO tp_alt.node_content (node_id, content_id)
SELECT n.id, x.id
FROM tree_nodes n
JOIN (
    SELECT DISTINCT ON (c.hash) c.hash, c.id
    FROM tree_nodes c
    WHERE EXISTS (SELECT 1 FROM files f WHERE f.tree_id = c.id)
       OR EXISTS (SELECT 1 FROM tree_nodes k WHERE k.parent_tree_id = c.id)
    ORDER BY c.hash, c.id
) x ON x.hash = n.hash;
ANALYZE tp_alt.node_content;
`

const altChildrenSQL = `SELECT r.node_id, t.id, t.hash, t.name, t.mode
FROM tp_alt.node_content r JOIN tree_nodes t ON t.parent_tree_id = r.content_id
WHERE r.node_id = ANY($1::bigint[])
ORDER BY r.node_id, t.name`

const altFilesSQL = `SELECT r.node_id, f.id, f.hash, f.name, f.mode, f.tree_id, f.size_bytes, f.is_binary, f.encoding
FROM tp_alt.node_content r JOIN files f ON f.tree_id = r.content_id
WHERE r.node_id = ANY($1::bigint[])
ORDER BY r.node_id, f.name`

// todayChunksByContentTreesSQL is ChunkListByContentTrees.
const todayChunksByContentTreesSQL = `SELECT chunks.id, chunks.hash, chunks.size_bytes, chunks.created_at, file_chunks.file_id
FROM files f
JOIN file_chunks ON file_chunks.file_id = f.id
JOIN chunks ON chunks.id = file_chunks.chunk_id
WHERE f.tree_id = ANY($1::bigint[])
ORDER BY f.tree_id, f.name, file_chunks.chunk_index`

func (a altLayout) ChildByName(ctx context.Context, parent *domain.TreeNode, name string) (*domain.TreeNode, error) {
	var n domain.TreeNode
	var hash []byte
	var mode int64
	err := a.db.QueryRowContext(ctx, `SELECT t.id, t.hash, t.name, t.mode
FROM tp_alt.node_content r JOIN tree_nodes t ON t.parent_tree_id = r.content_id AND t.name = $2
WHERE r.node_id = $1`, parent.ID, name).Scan(&n.ID, &hash, &n.Name, &mode)
	if err != nil {
		return nil, err
	}
	copy(n.Hash[:], hash)
	n.Mode = int(mode)
	return &n, nil
}

func (a altLayout) Level(ctx context.Context, ids []int64, withChunks bool) (map[int64][]*domain.File, map[int64][]*domain.TreeNode, error) {
	files := map[int64][]*domain.File{}
	children := map[int64][]*domain.TreeNode{}
	for start := 0; start < len(ids); start += treeBatchSize {
		batch := ids[start:min(start+treeBatchSize, len(ids))]
		rows, err := a.db.QueryContext(ctx, altFilesSQL, batch)
		if err != nil {
			return nil, nil, err
		}
		byID := map[int64][]*domain.File{}
		var contentTrees []int64
		seen := map[int64]bool{}
		for rows.Next() {
			var ref int64
			var f domain.File
			var hash []byte
			var mode int64
			var tree sql.NullInt64
			if err := rows.Scan(&ref, &f.ID, &hash, &f.Name, &mode, &tree, &f.SizeBytes, &f.IsBinary, &f.Encoding); err != nil {
				_ = rows.Close()
				return nil, nil, err
			}
			copy(f.Hash[:], hash)
			f.Mode = int(mode)
			f.TreeID = tree.Int64
			fp := &f
			files[ref] = append(files[ref], fp)
			byID[f.ID] = append(byID[f.ID], fp)
			if !seen[f.TreeID] {
				seen[f.TreeID] = true
				contentTrees = append(contentTrees, f.TreeID)
			}
		}
		if err := rows.Close(); err != nil {
			return nil, nil, err
		}
		if withChunks && len(contentTrees) > 0 {
			crows, err := a.db.QueryContext(ctx, todayChunksByContentTreesSQL, contentTrees)
			if err != nil {
				return nil, nil, err
			}
			for crows.Next() {
				var ch domain.Chunk
				var hash []byte
				var created sql.NullTime
				var fileID int64
				if err := crows.Scan(&ch.ID, &hash, &ch.SizeBytes, &created, &fileID); err != nil {
					_ = crows.Close()
					return nil, nil, err
				}
				copy(ch.Hash[:], hash)
				for _, f := range byID[fileID] {
					f.Chunks = append(f.Chunks, ch)
				}
			}
			if err := crows.Close(); err != nil {
				return nil, nil, err
			}
		}
		rows, err = a.db.QueryContext(ctx, altChildrenSQL, batch)
		if err != nil {
			return nil, nil, err
		}
		for rows.Next() {
			var ref int64
			var n domain.TreeNode
			var hash []byte
			var mode int64
			if err := rows.Scan(&ref, &n.ID, &hash, &n.Name, &mode); err != nil {
				_ = rows.Close()
				return nil, nil, err
			}
			copy(n.Hash[:], hash)
			n.Mode = int(mode)
			nn := n
			children[ref] = append(children[ref], &nn)
		}
		if err := rows.Close(); err != nil {
			return nil, nil, err
		}
	}
	return files, children, nil
}
