package sqlite

import (
	"context"
	"database/sql"
	"time"

	"github.com/nipalab/nipa/internal/domain"
	"github.com/nipalab/nipa/internal/repository/dbtx"
	sqlcSqlite "github.com/nipalab/nipa/internal/repository/sqlc/sqlite"
	"github.com/nipalab/nipa/internal/repository/treecache"
	"github.com/nipalab/nipa/internal/repository/treestore"
	"github.com/nipalab/nipa/internal/snow"
	"gopkg.in/typ.v4/slices"
)

type BranchRepository struct {
	db      *sql.DB
	tx      *dbtx.Transactor
	queries *sqlcSqlite.Queries
	trees   treestore.Reader
}

func NewBranchRepository(db *sql.DB) *BranchRepository {
	return newBranchRepository(db, sqlcSqlite.New(dbtx.New(db)))
}

func newBranchRepository(db *sql.DB, queries *sqlcSqlite.Queries) *BranchRepository {
	return &BranchRepository{db: db, tx: dbtx.NewTransactor(db), queries: queries, trees: treestore.NewReader(treeSource{queries}, nil)}
}

// WithTreeCache makes the tree reads use cache (nil: none, the default) and
// returns the repository. The push repository of the same server must use
// the same cache, so the trees a push writes are cached once it commits.
func (b *BranchRepository) WithTreeCache(cache *treecache.Cache) *BranchRepository {
	b.trees = treestore.NewReader(treeSource{b.queries}, cache)
	return b
}

func (b *BranchRepository) ListBranches(ctx context.Context, projectID snow.ID, limit int, updatedAfter *time.Time, lastID snow.ID) ([]*domain.Branch, error) {
	rows, err := b.queries.BranchList(ctx, sqlcSqlite.BranchListParams{
		ProjectID:     projectID.Int64(),
		Limit:         int64(limit),
		LastUpdatedAt: timePtrToNullTime(updatedAfter),
		LastID:        lastID.Int64(),
	})
	if err != nil {
		return nil, handleError(err)
	}

	return slices.Map(rows, func(b sqlcSqlite.Branch) *domain.Branch {
		return branchToDomain(b)
	}), nil
}

func (b *BranchRepository) GetDefaultBranch(ctx context.Context, projectID snow.ID) (*domain.Branch, error) {
	row, err := b.queries.BranchGetDefault(ctx, projectID.Int64())
	if err != nil {
		return nil, handleError(err)
	}
	return branchToDomain(row), nil
}

func (b *BranchRepository) GetByProjectIDAndID(ctx context.Context, projectID snow.ID, branchID snow.ID) (*domain.Branch, error) {
	row, err := b.queries.BranchGet(ctx, sqlcSqlite.BranchGetParams{
		ProjectID: projectID.Int64(),
		ID:        branchID.Int64(),
	})
	if err != nil {
		return nil, handleError(err)
	}
	return branchToDomain(row), nil
}

func (b *BranchRepository) GetBranchByName(ctx context.Context, projectID snow.ID, name string) (*domain.Branch, error) {
	row, err := b.queries.BranchGetByName(ctx, sqlcSqlite.BranchGetByNameParams{ProjectID: projectID.Int64(), Name: name})
	if err != nil {
		return nil, handleError(err)
	}
	return branchToDomain(row), nil
}

func (b *BranchRepository) CreateBranch(ctx context.Context, branch domain.Branch) (*domain.Branch, error) {
	var commitID sql.NullInt64
	if branch.CommitID != nil {
		commitID = sql.NullInt64{Int64: branch.CommitID.Int64(), Valid: true}
	}
	err := b.queries.BranchCreate(ctx, sqlcSqlite.BranchCreateParams{
		ID:          branch.ID.Int64(),
		ProjectID:   branch.ProjectID.Int64(),
		Name:        branch.Name,
		Key:         branch.Name,
		CommitID:    commitID,
		IsDefault:   branch.IsDefault,
		IsProtected: branch.IsProtected,
	})
	if err != nil {
		return nil, handleError(err)
	}
	return b.GetBranchByName(ctx, branch.ProjectID, branch.Name)
}

func (b *BranchRepository) RenameBranch(ctx context.Context, projectID, branchID snow.ID, name, key string) error {
	err := b.queries.BranchSetName(ctx, sqlcSqlite.BranchSetNameParams{
		Name:      name,
		Key:       key,
		ProjectID: projectID.Int64(),
		ID:        branchID.Int64(),
	})
	return handleError(err)
}

func (b *BranchRepository) DeleteBranch(ctx context.Context, projectID, branchID snow.ID) error {
	affected, err := b.queries.BranchSoftDelete(ctx, sqlcSqlite.BranchSoftDeleteParams{
		ProjectID: projectID.Int64(),
		ID:        branchID.Int64(),
	})
	if err != nil {
		return handleError(err)
	}
	if affected == 0 {
		return domain.NewErrorRecordNotFound()
	}
	return nil
}

func (b *BranchRepository) HasOpenMergeRequests(ctx context.Context, projectID, branchID snow.ID) (bool, error) {
	count, err := b.queries.MergeRequestCountOpenByBranch(ctx, sqlcSqlite.MergeRequestCountOpenByBranchParams{
		ProjectID: projectID.Int64(),
		Status:    domain.MergeRequestOpen,
		BranchID:  branchID.Int64(),
	})
	if err != nil {
		return false, handleError(err)
	}
	return count > 0, nil
}

func (b *BranchRepository) SetBranchProtection(ctx context.Context, projectID, branchID snow.ID, protection domain.BranchProtection) error {
	return b.tx.WithinTx(ctx, func(ctx context.Context) error {
		q := b.queries
		if err := q.BranchSetProtection(ctx, sqlcSqlite.BranchSetProtectionParams{
			IsProtected:           protection.Protected,
			RequiredApprovals:     protection.RequiredApprovals,
			DismissStaleApprovals: protection.DismissStaleApprovals,
			RequireStatusChecks:   protection.RequireStatusChecks,
			ProjectID:             projectID.Int64(),
			ID:                    branchID.Int64(),
		}); err != nil {
			return handleError(err)
		}
		if err := q.BranchRequiredReviewerClear(ctx, branchID.Int64()); err != nil {
			return handleError(err)
		}
		for _, reviewer := range protection.RequiredReviewers {
			if err := q.BranchRequiredReviewerAdd(ctx, sqlcSqlite.BranchRequiredReviewerAddParams{
				BranchID: branchID.Int64(),
				UserID:   reviewer.Int64(),
			}); err != nil {
				return handleError(err)
			}
		}
		if err := q.BranchRequiredCheckClear(ctx, branchID.Int64()); err != nil {
			return handleError(err)
		}
		for _, name := range protection.RequiredChecks {
			if err := q.BranchRequiredCheckAdd(ctx, sqlcSqlite.BranchRequiredCheckAddParams{
				BranchID: branchID.Int64(),
				Name:     name,
			}); err != nil {
				return handleError(err)
			}
		}
		return nil
	})
}

func (b *BranchRepository) RequiredReviewers(ctx context.Context, branchID snow.ID) ([]domain.ReviewActor, error) {
	rows, err := b.queries.BranchRequiredReviewerList(ctx, branchID.Int64())
	if err != nil {
		return nil, handleError(err)
	}
	reviewers := make([]domain.ReviewActor, 0, len(rows))
	for _, row := range rows {
		reviewers = append(reviewers, domain.ReviewActor{
			UserID:   snow.ID(row.UserID),
			Name:     row.UserName,
			PhotoURL: row.UserPhotoUrl.String,
		})
	}
	return reviewers, nil
}

func (b *BranchRepository) RequiredChecks(ctx context.Context, branchID snow.ID) ([]string, error) {
	names, err := b.queries.BranchRequiredCheckList(ctx, branchID.Int64())
	if err != nil {
		return nil, handleError(err)
	}
	return names, nil
}

// branchIDBatches turns branch ids into the deduplicated id batches the
// *ListByBranches statements take.
func branchIDBatches(branchIDs []snow.ID) [][]int64 {
	ids := make([]int64, len(branchIDs))
	for i, id := range branchIDs {
		ids[i] = id.Int64()
	}
	return treeIDBatches(ids)
}

// RequiredReviewersByBranches is the batched RequiredReviewers: the required
// reviewers of every given branch keyed by branch id, each list ordered by
// user id. Branches without required reviewers have no entry.
func (b *BranchRepository) RequiredReviewersByBranches(ctx context.Context, branchIDs []snow.ID) (map[snow.ID][]domain.ReviewActor, error) {
	out := make(map[snow.ID][]domain.ReviewActor)
	for _, batch := range branchIDBatches(branchIDs) {
		rows, err := b.queries.BranchRequiredReviewerListByBranches(ctx, batch)
		if err != nil {
			return nil, handleError(err)
		}
		for _, row := range rows {
			branchID := snow.ID(row.BranchID)
			out[branchID] = append(out[branchID], domain.ReviewActor{
				UserID:   snow.ID(row.UserID),
				Name:     row.UserName,
				PhotoURL: row.UserPhotoUrl.String,
			})
		}
	}
	return out, nil
}

// RequiredChecksByBranches is the batched RequiredChecks: the required check
// names of every given branch keyed by branch id, each list ordered by name.
// Branches without required checks have no entry.
func (b *BranchRepository) RequiredChecksByBranches(ctx context.Context, branchIDs []snow.ID) (map[snow.ID][]string, error) {
	out := make(map[snow.ID][]string)
	for _, batch := range branchIDBatches(branchIDs) {
		rows, err := b.queries.BranchRequiredCheckListByBranches(ctx, batch)
		if err != nil {
			return nil, handleError(err)
		}
		for _, row := range rows {
			branchID := snow.ID(row.BranchID)
			out[branchID] = append(out[branchID], row.Name)
		}
	}
	return out, nil
}

func (b *BranchRepository) SetDefaultBranch(ctx context.Context, projectID, branchID snow.ID) error {
	return handleError(b.tx.WithinTx(ctx, func(ctx context.Context) error {
		if err := b.queries.BranchRemoveDefault(ctx, projectID.Int64()); err != nil {
			return err
		}
		return b.queries.BranchMarkDefault(ctx, sqlcSqlite.BranchMarkDefaultParams{
			ProjectID: projectID.Int64(),
			ID:        branchID.Int64(),
		})
	}))
}

func (b *BranchRepository) UpdateCommitIf(ctx context.Context, branchID snow.ID, fromCommitID, toCommitID *snow.ID) error {
	res, err := b.queries.BranchUpdateCommitIf(ctx, sqlcSqlite.BranchUpdateCommitIfParams{
		ID:           branchID.Int64(),
		FromCommitID: nullSnowID(fromCommitID),
		ToCommitID:   nullSnowID(toCommitID),
	})
	if err != nil {
		return handleError(err)
	}
	n, err := res.RowsAffected()
	if err != nil {
		return handleError(err)
	}
	if n == 0 {
		return domain.NewErrorConflict("branch has moved; refresh and try again")
	}
	return nil
}

func (b *BranchRepository) GetCommit(ctx context.Context, commitID snow.ID) (*domain.Commit, error) {
	row, err := b.queries.CommitGet(ctx, commitID.Int64())
	if err != nil {
		return nil, handleError(err)
	}
	return commitToDomain(row), nil
}

func (b *BranchRepository) CommitAncestors(ctx context.Context, projectID, startID snow.ID, limit int) ([]*domain.Commit, error) {
	rows, err := b.queries.CommitAncestors(ctx, sqlcSqlite.CommitAncestorsParams{
		ProjectID:     projectID.Int64(),
		StartCommitID: startID.Int64(),
		Limit:         int64(limit),
	})
	if err != nil {
		return nil, handleError(err)
	}
	return slices.Map(rows, commitToDomain), nil
}

func (b *BranchRepository) GetCommitByHash(ctx context.Context, projectID snow.ID, hash domain.Hash) (*domain.Commit, error) {
	row, err := b.queries.CommitGetByHash(ctx, sqlcSqlite.CommitGetByHashParams{ProjectID: projectID.Int64(), Hash: hash.Bytes()})
	if err != nil {
		return nil, handleError(err)
	}
	return commitToDomain(row), nil
}

func (b *BranchRepository) CommitsByOrigins(ctx context.Context, projectID snow.ID, origins []string) ([]*domain.Commit, error) {
	var commits []*domain.Commit
	for start := 0; start < len(origins); start += originBatch {
		end := min(start+originBatch, len(origins))
		rows, err := b.queries.CommitListByOrigins(ctx, sqlcSqlite.CommitListByOriginsParams{
			ProjectID: projectID.Int64(),
			Origins:   slices.Map(origins[start:end], optionalString),
		})
		if err != nil {
			return nil, handleError(err)
		}
		commits = append(commits, slices.Map(rows, commitToDomain)...)
	}
	return commits, nil
}

const originBatch = 500

// Trees are immutable per-project rows (treestore): a tree id names one
// directory content wherever it appears, so the nodes read here have no
// parent, and a file's ID is its content id (TreeID is the tree that lists
// it). Every read below goes through treestore.Reader: listings and chunk
// lists the tree cache holds cost no statement (WithTreeCache), the others
// one statement per batch of trees, plus one for chunk lists where the
// caller asks for chunks.

func (b *BranchRepository) GetTreeNode(ctx context.Context, id int64) (*domain.TreeNode, error) {
	return b.trees.Root(ctx, id)
}

func (b *BranchRepository) GetTreeChildByName(ctx context.Context, parentID int64, name string) (*domain.TreeNode, error) {
	return b.trees.ChildDir(ctx, parentID, name)
}

// level reads and decodes the listings of the given trees (treestore.Reader:
// cached listings, the others one statement per treestore.ReadBatch ids).
// Unknown ids are absent from the result.
func (b *BranchRepository) level(ctx context.Context, ids []int64) (treestore.Level, error) {
	return b.trees.Level(ctx, ids)
}

func (b *BranchRepository) ListTreeChildren(ctx context.Context, parentID int64) ([]*domain.TreeNode, error) {
	level, err := b.level(ctx, []int64{parentID})
	if err != nil {
		return nil, err
	}
	children := level.Dirs[parentID]
	if children == nil {
		children = []*domain.TreeNode{}
	}
	return children, nil
}

// ListFileMetaByTree returns the files of one directory without their chunks.
func (b *BranchRepository) ListFileMetaByTree(ctx context.Context, treeID int64) ([]*domain.File, error) {
	level, err := b.level(ctx, []int64{treeID})
	if err != nil {
		return nil, err
	}
	files := level.Files[treeID]
	if files == nil {
		files = []*domain.File{}
	}
	return files, nil
}

// ListTreeEntries returns the entries of one directory without chunk lists:
// one listing read, or none when the listing is cached.
func (b *BranchRepository) ListTreeEntries(ctx context.Context, treeID int64) ([]domain.TreeEntry, error) {
	return b.trees.Entries(ctx, treeID)
}

func (b *BranchRepository) ListFilesByTree(ctx context.Context, treeID int64) ([]*domain.File, error) {
	byTree, err := b.ListFilesByTrees(ctx, []int64{treeID})
	if err != nil {
		return nil, err
	}
	files := byTree[treeID]
	if files == nil {
		files = []*domain.File{}
	}
	return files, nil
}

// treeBatchSize bounds the ids of one batched statement (branch ids here;
// tree reads batch by treestore.ReadBatch, the same bound).
const treeBatchSize = treestore.ReadBatch

// ListTreeChildrenByTrees is the batched ListTreeChildren: it returns the
// sub-directories of every requested tree, keyed by the requested id and
// ordered by name. Trees without sub-directories have no entry.
func (b *BranchRepository) ListTreeChildrenByTrees(ctx context.Context, parentIDs []int64) (map[int64][]*domain.TreeNode, error) {
	level, err := b.level(ctx, parentIDs)
	if err != nil {
		return nil, err
	}
	return level.Dirs, nil
}

// ListFilesByTrees is the batched ListFilesByTree: it returns the files of
// every requested tree with their chunk lists, keyed by the requested id,
// files ordered by name and chunks by chunk index. Trees without files have
// no entry. Every name gets its own File value and chunk slice, also when two
// names (or two trees) list the same content.
func (b *BranchRepository) ListFilesByTrees(ctx context.Context, treeIDs []int64) (map[int64][]*domain.File, error) {
	return b.trees.Files(ctx, treeIDs)
}

// ListFileMetaByTrees is the batched ListFileMetaByTree: the files of every
// requested tree without their chunks, keyed by the requested id and ordered
// by name. Trees without files have no entry.
func (b *BranchRepository) ListFileMetaByTrees(ctx context.Context, treeIDs []int64) (map[int64][]*domain.File, error) {
	level, err := b.level(ctx, treeIDs)
	if err != nil {
		return nil, err
	}
	return level.Files, nil
}

// ListFileMetaAndChildrenByTrees returns the files (without chunks) and the
// sub-directories of every requested tree from one read of the listings.
func (b *BranchRepository) ListFileMetaAndChildrenByTrees(ctx context.Context, treeIDs []int64) (map[int64][]*domain.File, map[int64][]*domain.TreeNode, error) {
	level, err := b.level(ctx, treeIDs)
	if err != nil {
		return nil, nil, err
	}
	return level.Files, level.Dirs, nil
}

// ListChunksByFiles returns the chunk lists of the given files (by File.ID,
// the content id) in chunk-index order. Files without chunks (and unknown ids)
// have no entry.
func (b *BranchRepository) ListChunksByFiles(ctx context.Context, fileIDs []int64) (map[int64][]domain.Chunk, error) {
	return b.trees.Chunks(ctx, fileIDs)
}

// treeIDBatches drops duplicate ids and splits the rest into treeBatchSize
// slices, keeping first-seen order.
func treeIDBatches(ids []int64) [][]int64 {
	return idBatches(ids, treeBatchSize)
}

// idBatches drops duplicate ids and splits the rest into slices of size,
// keeping first-seen order.
func idBatches(ids []int64, size int) [][]int64 {
	seen := make(map[int64]struct{}, len(ids))
	unique := make([]int64, 0, len(ids))
	for _, id := range ids {
		if _, ok := seen[id]; ok {
			continue
		}
		seen[id] = struct{}{}
		unique = append(unique, id)
	}
	var batches [][]int64
	for start := 0; start < len(unique); start += size {
		batches = append(batches, unique[start:min(start+size, len(unique))])
	}
	return batches
}

func (b *BranchRepository) CommitLog(ctx context.Context, projectID snow.ID, startCommitID snow.ID, limit int) ([]*domain.CommitLogEntry, error) {
	rows, err := b.queries.CommitLog(ctx, sqlcSqlite.CommitLogParams{
		ProjectID:     projectID.Int64(),
		StartCommitID: startCommitID.Int64(),
		Limit:         int64(limit),
	})
	if err != nil {
		return nil, handleError(err)
	}
	return slices.Map(rows, func(row sqlcSqlite.CommitLogRow) *domain.CommitLogEntry {
		return commitLogEntryToDomain(row)
	}), nil
}

func commitLogEntryToDomain(row sqlcSqlite.CommitLogRow) *domain.CommitLogEntry {
	return &domain.CommitLogEntry{
		Commit: domain.Commit{
			ID:        snow.ID(row.ID),
			Hash:      bytesToHash(row.Hash),
			ProjectID: snow.ID(row.ProjectID),
			TreeID:    row.TreeID,
			Parent1ID: nullInt64SnowIDPtr(row.Parent1ID),
			Parent2ID: nullInt64SnowIDPtr(row.Parent2ID),
			UserID:    snow.ID(row.UserID),
			Message:   row.Message,
			CreatedAt: row.CreatedAt,

			AuthorName:  row.CommitAuthorName.String,
			AuthorEmail: row.CommitAuthorEmail.String,
			Origin:      row.Origin.String,
		},
		AuthorName:  row.AuthorName,
		AuthorEmail: row.AuthorEmail,
	}
}

func (b *BranchRepository) CommitLogUntil(ctx context.Context, projectID snow.ID, startCommitID, stopCommitID snow.ID, limit int) ([]*domain.CommitLogEntry, error) {
	rows, err := b.queries.CommitLogUntil(ctx, sqlcSqlite.CommitLogUntilParams{
		ProjectID:     projectID.Int64(),
		StartCommitID: startCommitID.Int64(),
		StopCommitID:  stopCommitID.Int64(),
		Limit:         int64(limit),
	})
	if err != nil {
		return nil, handleError(err)
	}
	return slices.Map(rows, func(row sqlcSqlite.CommitLogUntilRow) *domain.CommitLogEntry {
		return commitLogUntilEntryToDomain(row)
	}), nil
}

func commitLogUntilEntryToDomain(row sqlcSqlite.CommitLogUntilRow) *domain.CommitLogEntry {
	return &domain.CommitLogEntry{
		Commit: domain.Commit{
			ID:        snow.ID(row.ID),
			Hash:      bytesToHash(row.Hash),
			ProjectID: snow.ID(row.ProjectID),
			TreeID:    row.TreeID,
			Parent1ID: nullInt64SnowIDPtr(row.Parent1ID),
			Parent2ID: nullInt64SnowIDPtr(row.Parent2ID),
			UserID:    snow.ID(row.UserID),
			Message:   row.Message,
			CreatedAt: row.CreatedAt,

			AuthorName:  row.CommitAuthorName.String,
			AuthorEmail: row.CommitAuthorEmail.String,
			Origin:      row.Origin.String,
		},
		AuthorName:  row.AuthorName,
		AuthorEmail: row.AuthorEmail,
	}
}

func nullInt64SnowIDPtr(i sql.NullInt64) *snow.ID {
	if !i.Valid {
		return nil
	}
	id := snow.ID(i.Int64)
	return &id
}

func branchToDomain(b sqlcSqlite.Branch) *domain.Branch {
	var commitID *snow.ID
	if b.CommitID.Valid {
		id := snow.ID(b.CommitID.Int64)
		commitID = &id
	}
	return &domain.Branch{
		ID:                    snow.ID(b.ID),
		ProjectID:             snow.ID(b.ProjectID),
		Name:                  b.Name,
		IsProtected:           b.IsProtected,
		RequiredApprovals:     b.RequiredApprovals,
		DismissStaleApprovals: b.DismissStaleApprovals,
		RequireStatusChecks:   b.RequireStatusChecks,
		IsDefault:             b.IsDefault,
		CommitID:              commitID,
		UpdatedAt:             b.UpdatedAt,
		CreatedAt:             b.CreatedAt,
		Deleted:               b.Deleted,
		DeletedAt:             nullTimePtr(b.DeletedAt),
	}
}

func commitToDomain(c sqlcSqlite.Commit) *domain.Commit {
	var parent1ID, parent2ID *snow.ID
	if c.Parent1ID.Valid {
		id := snow.ID(c.Parent1ID.Int64)
		parent1ID = &id
	}
	if c.Parent2ID.Valid {
		id := snow.ID(c.Parent2ID.Int64)
		parent2ID = &id
	}
	return &domain.Commit{
		ID:        snow.ID(c.ID),
		Hash:      bytesToHash(c.Hash),
		ProjectID: snow.ID(c.ProjectID),
		TreeID:    c.TreeID,
		Parent1ID: parent1ID,
		Parent2ID: parent2ID,
		UserID:    snow.ID(c.UserID),
		Message:   c.Message,
		CreatedAt: c.CreatedAt,

		AuthorName:  c.AuthorName.String,
		AuthorEmail: c.AuthorEmail.String,
		Origin:      c.Origin.String,
	}
}

func chunkToDomain(c sqlcSqlite.Chunk) domain.Chunk {
	return domain.Chunk{
		ID:        c.ID,
		Hash:      bytesToHash(c.Hash),
		SizeBytes: c.SizeBytes,
		CreatedAt: c.CreatedAt.Time,
	}
}

func bytesToHash(b []byte) domain.Hash {
	var h domain.Hash
	copy(h[:], b)
	return h
}

// treeSource reads trees rows for treestore.Reader.
type treeSource struct {
	q *sqlcSqlite.Queries
}

func (s treeSource) Root(ctx context.Context, id int64) (treestore.Row, error) {
	row, err := s.q.TreeRootGet(ctx, id)
	if err != nil {
		return treestore.Row{}, handleError(err)
	}
	return treestore.Row{ID: row.ID, Hash: row.Hash}, nil
}

func (s treeSource) Listing(ctx context.Context, id int64) (treestore.Row, error) {
	row, err := s.q.TreeListingGet(ctx, id)
	if err != nil {
		return treestore.Row{}, handleError(err)
	}
	return treestore.Row{ID: row.ID, ProjectID: row.ProjectID, Hash: row.Hash, Entries: row.Entries}, nil
}

func (s treeSource) Listings(ctx context.Context, ids []int64) ([]treestore.Row, error) {
	rows, err := s.q.TreeListingsByIDs(ctx, ids)
	if err != nil {
		return nil, handleError(err)
	}
	out := make([]treestore.Row, len(rows))
	for i, row := range rows {
		out[i] = treestore.Row{ID: row.ID, ProjectID: row.ProjectID, Hash: row.Hash, Entries: row.Entries}
	}
	return out, nil
}

func (s treeSource) ChunkLists(ctx context.Context, ids []int64, add func(treestore.ChunkRow)) error {
	payload, err := jsonPayload(ids)
	if err != nil {
		return err
	}
	rows, err := s.q.ContentChunkListByContents(ctx, payload)
	if err != nil {
		return handleError(err)
	}
	for _, row := range rows {
		add(treestore.ChunkRow{ContentID: row.ContentID, ProjectID: row.ProjectID, Chunk: chunkToDomain(sqlcSqlite.Chunk{
			ID:        row.ID,
			Hash:      row.Hash,
			SizeBytes: row.SizeBytes,
			CreatedAt: row.CreatedAt,
		})})
	}
	return nil
}
