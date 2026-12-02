package postgres

import (
	"context"
	"database/sql"
	"errors"

	sqlcPostgres "github.com/nipalab/nipa/ee/repository/postgres/sqlc"
	"github.com/nipalab/nipa/internal/domain"
	"github.com/nipalab/nipa/internal/repository/dbtx"
	"github.com/nipalab/nipa/internal/repository/pushbatch"
	"github.com/nipalab/nipa/internal/repository/treecache"
	"github.com/nipalab/nipa/internal/repository/treestore"
	"github.com/nipalab/nipa/internal/snow"
	"github.com/nipalab/nipa/internal/usecase"
)

type PushRepository struct {
	db *sql.DB
	// wrapTx, when set (tests only), wraps the push transaction, so a test
	// can count the statements a push sends.
	wrapTx func(sqlcPostgres.DBTX) sqlcPostgres.DBTX
	// cache receives the listings a push wrote or read once its
	// transaction committed (nil: no cache).
	cache *treecache.Cache
}

func NewPushRepository(db *sql.DB) *PushRepository {
	return &PushRepository{db: db}
}

// WithTreeCache makes the push read cached base listings and cache the
// listings it writes (and the bases it read) after its transaction commits,
// and returns the repository. It must be the cache of the server's branch
// repository (nil: none, the default).
func (p *PushRepository) WithTreeCache(cache *treecache.Cache) *PushRepository {
	p.cache = cache
	return p
}

// InsertChunksIfNotExist records loose chunk rows (InsertChunkRows).
func (p *PushRepository) InsertChunksIfNotExist(ctx context.Context, projectID snow.ID, chunks []usecase.ChunkRef) error {
	return p.InsertChunkRows(ctx, projectID, pushbatch.LooseRows(chunks))
}

// InsertChunkRows records the project's chunk rows for chunks confirm (or a
// server-side write) verified, at their locations (a pack and offset, or
// loose), together with their upload markers (project_chunk_uploads, which
// keep the garbage collector away from chunks a push has not committed
// yet), in one statement per batch each. A chunk row is the project's link to
// the content: rows that already exist are left alone and keep their
// location. It joins the transaction the context carries, if any.
func (p *PushRepository) InsertChunkRows(ctx context.Context, projectID snow.ID, rows []usecase.ChunkRow) error {
	q := sqlcPostgres.New(dbtx.New(p.db))
	err := pushbatch.InsertChunkRows(ctx, rows, func(ctx context.Context, payload []byte) error {
		return handleError(q.ChunkInsertManyOrIgnore(ctx, sqlcPostgres.ChunkInsertManyOrIgnoreParams{
			ProjectID: projectID.Int64(),
			ChunkRows: payload,
		}))
	})
	if err != nil {
		return err
	}
	hashes := make([]domain.Hash, 0, len(rows))
	for _, row := range rows {
		hashes = append(hashes, row.Hash)
	}
	return pushbatch.InsertHashes(ctx, hashes, func(ctx context.Context, payload []byte) error {
		return handleError(q.ProjectChunkUploadInsertMany(ctx, sqlcPostgres.ProjectChunkUploadInsertManyParams{
			ProjectID: projectID.Int64(),
			Hashes:    payload,
		}))
	})
}

// ProjectChunkSizes returns the stored size of every hash the project has a
// chunk row for; other hashes are absent. It joins the transaction the
// context carries, if any.
func (p *PushRepository) ProjectChunkSizes(ctx context.Context, projectID snow.ID, hashes []domain.Hash) (map[domain.Hash]int64, error) {
	q := sqlcPostgres.New(dbtx.New(p.db))
	sizes := make(map[domain.Hash]int64, len(hashes))
	err := pushbatch.LookupBatches(hashes, func(batch [][]byte) error {
		rows, err := q.ProjectChunkSizes(ctx, sqlcPostgres.ProjectChunkSizesParams{
			ProjectID: projectID.Int64(),
			Hashes:    batch,
		})
		if err != nil {
			return handleError(err)
		}
		for _, row := range rows {
			hash, err := domain.HashFromBytes(row.Hash)
			if err != nil {
				return domain.NewErrorDatabase(err.Error())
			}
			sizes[hash] = row.SizeBytes
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	return sizes, nil
}

func (p *PushRepository) ApplyPush(ctx context.Context, req usecase.ApplyPushRequest) error {
	return p.ApplyPushAll(ctx, []usecase.ApplyPushRequest{req})
}

// maxTreeWriteAttempts bounds the retries of a push whose new trees a
// concurrent push stored first (treestore.ErrConcurrentTree).
const maxTreeWriteAttempts = 5

// ApplyPushAll applies one or more commits in a single transaction. A rebase
// replays several commits, and either the whole chain lands or none of it does.
func (p *PushRepository) ApplyPushAll(ctx context.Context, reqs []usecase.ApplyPushRequest) error {
	for attempt := 1; ; attempt++ {
		err := p.applyPushAll(ctx, reqs)
		if errors.Is(err, treestore.ErrConcurrentTree) && attempt < maxTreeWriteAttempts {
			continue
		}
		if errors.Is(err, treestore.ErrConcurrentTree) {
			return domain.NewErrorConflict("the push raced other pushes storing the same folders; try again")
		}
		return err
	}
}

func (p *PushRepository) applyPushAll(ctx context.Context, reqs []usecase.ApplyPushRequest) error {
	tx, err := p.db.BeginTx(ctx, nil)
	if err != nil {
		return handleError(err)
	}
	defer func() { _ = tx.Rollback() }()

	var conn sqlcPostgres.DBTX = tx
	if p.wrapTx != nil {
		conn = p.wrapTx(conn)
	}
	q := sqlcPostgres.New(conn)
	cacheable, err := insertCommits(ctx, q, p.cache, reqs)
	if err != nil {
		return err
	}
	for _, req := range reqs {
		if req.BranchID == 0 {
			continue
		}
		if err := q.BranchUpdateCommit(ctx, sqlcPostgres.BranchUpdateCommitParams{
			CommitID: sql.NullInt64{Int64: req.CommitID.Int64(), Valid: true},
			ID:       req.BranchID.Int64(),
		}); err != nil {
			return handleError(err)
		}
	}
	if err := tx.Commit(); err != nil {
		return handleError(err)
	}
	// Only now are the listings committed rows; a rolled-back attempt
	// (ErrConcurrentTree included) never reaches this line.
	p.cache.PutTrees(cacheable)
	return nil
}

func (p *PushRepository) ApplyImport(ctx context.Context, req usecase.ApplyPushRequest) (*domain.Commit, error) {
	if req.Origin == "" {
		return nil, domain.NewErrorInternalServer("import commit has no origin")
	}
	var commit *domain.Commit
	var err error
	for attempt := 1; attempt <= maxTreeWriteAttempts; attempt++ {
		commit, err = p.applyImport(ctx, req)
		if !errors.Is(err, treestore.ErrConcurrentTree) {
			break
		}
	}
	if errors.Is(err, treestore.ErrConcurrentTree) {
		return nil, domain.NewErrorConflict("the import raced other pushes storing the same folders; try again")
	}
	if err != nil && domain.IsErrorConflict(err) {
		if existing, lookupErr := commitByOrigin(ctx, sqlcPostgres.New(p.db), req); lookupErr == nil && existing != nil {
			return existing, nil
		}
	}
	return commit, err
}

func (p *PushRepository) applyImport(ctx context.Context, req usecase.ApplyPushRequest) (*domain.Commit, error) {
	tx, err := p.db.BeginTx(ctx, nil)
	if err != nil {
		return nil, handleError(err)
	}
	defer func() { _ = tx.Rollback() }()

	var conn sqlcPostgres.DBTX = tx
	if p.wrapTx != nil {
		conn = p.wrapTx(conn)
	}
	q := sqlcPostgres.New(conn)
	existing, err := commitByOrigin(ctx, q, req)
	if err != nil || existing != nil {
		return existing, err
	}
	cacheable, err := insertCommits(ctx, q, p.cache, []usecase.ApplyPushRequest{req})
	if err != nil {
		return nil, err
	}
	row, err := q.CommitGet(ctx, req.CommitID.Int64())
	if err != nil {
		return nil, handleError(err)
	}
	if err := tx.Commit(); err != nil {
		return nil, handleError(err)
	}
	p.cache.PutTrees(cacheable)
	return commitToDomain(row), nil
}

func commitByOrigin(ctx context.Context, q *sqlcPostgres.Queries, req usecase.ApplyPushRequest) (*domain.Commit, error) {
	row, err := q.CommitGetByOrigin(ctx, sqlcPostgres.CommitGetByOriginParams{
		ProjectID: req.ProjectID.Int64(),
		Origin:    sql.NullString{String: req.Origin, Valid: true},
	})
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, handleError(err)
	}
	return commitToDomain(row), nil
}

// insertCommits stores the trees of the requests (treestore: one write for
// all of them, so a later commit of a rebase can keep a directory an earlier
// one stored) and then their commit rows and path change rows. Every request
// is for one project. With a cache it returns the listings to cache once the
// transaction commits (treestore.WriteResult.Cacheable).
func insertCommits(ctx context.Context, q *sqlcPostgres.Queries, cache *treecache.Cache, reqs []usecase.ApplyPushRequest) ([]*treecache.Tree, error) {
	if len(reqs) == 0 {
		return nil, nil
	}
	projectID := reqs[0].ProjectID
	for _, req := range reqs[1:] {
		if req.ProjectID != projectID {
			return nil, domain.NewErrorInternalServer("one push writes commits of several projects")
		}
	}
	written, err := treestore.WritePushesCached(ctx, NewTreeStore(q, projectID.Int64()), cache, reqs)
	if err != nil {
		return nil, err
	}
	for i, req := range reqs {
		if err := q.CommitInsert(ctx, sqlcPostgres.CommitInsertParams{
			ID:        req.CommitID.Int64(),
			Hash:      req.CommitHash.Bytes(),
			ProjectID: req.ProjectID.Int64(),
			TreeID:    written.RootIDs[i],
			Parent1ID: nullSnowID(req.ParentID),
			Parent2ID: nullSnowID(req.ParentID2),
			UserID:    req.UserID.Int64(),
			Message:   req.Message,

			AuthorName:  optionalString(req.AuthorName),
			AuthorEmail: optionalString(req.AuthorEmail),
			CreatedAt:   timePtrToNullTime(req.CreatedAt),
			Origin:      optionalString(req.Origin),
		}); err != nil {
			return nil, handleError(err)
		}
		if !req.IndexPaths {
			continue
		}
		if err := writePathIndex(ctx, q, req.CommitID, req.PathChanges); err != nil {
			return nil, err
		}
	}
	return written.Cacheable, nil
}

// pushBatchStore runs the chunk lookup of pushbatch against postgres.
type pushBatchStore struct {
	q         *sqlcPostgres.Queries
	projectID int64
}

func (s pushBatchStore) ChunkIDs(ctx context.Context, hashes [][]byte) (map[domain.Hash]int64, error) {
	rows, err := s.q.ChunkListByHashesForProject(ctx, sqlcPostgres.ChunkListByHashesForProjectParams{
		ProjectID: s.projectID,
		Hashes:    hashes,
	})
	if err != nil {
		return nil, handleError(err)
	}
	ids := make(map[domain.Hash]int64, len(rows))
	for _, row := range rows {
		hash, err := domain.HashFromBytes(row.Hash)
		if err != nil {
			return nil, domain.NewErrorDatabase(err.Error())
		}
		ids[hash] = row.ID
	}
	return ids, nil
}

// importAdvisoryNamespace keeps import ref locks apart from the other
// per-project advisory locks ("NIPIMPT").
const importAdvisoryNamespace int64 = 0x4e4950494d5054

// LockProject takes the project's transaction-scoped import lock. It must run
// inside a transaction carried by ctx.
func (p *PushRepository) LockProject(ctx context.Context, projectID snow.ID) error {
	_, err := dbtx.New(p.db).ExecContext(ctx, `SELECT pg_advisory_xact_lock($1)`, projectID.Int64()^importAdvisoryNamespace)
	return handleError(err)
}
