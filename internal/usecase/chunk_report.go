package usecase

import (
	"context"
	"fmt"
	"log/slog"
	"sync"

	"go.opentelemetry.io/otel/attribute"

	"github.com/nipalab/nipa/internal/domain"
	"github.com/nipalab/nipa/internal/obs"
	"github.com/nipalab/nipa/internal/storage"
)

// MaxCorruptChunkReport is the most hashes one corrupt chunk report may name.
// Every one costs a full read-back, and a client reports the few chunks one
// command failed on, so it is far below the chunk page size.
const MaxCorruptChunkReport = 100

// corruptReportStripes is the number of locks reports of the same hash
// serialize on.
const corruptReportStripes = 64

// CorruptChunkOutcome is what the server did with one reported chunk.
type CorruptChunkOutcome int

const (
	// CorruptChunkRemoved: the stored object failed the server's own hash
	// check and was deleted, so presign offers its upload again.
	CorruptChunkRemoved CorruptChunkOutcome = iota + 1
	// CorruptChunkIntact: the stored bytes match the hash; nothing changed.
	CorruptChunkIntact
	// CorruptChunkMissing: the project has no row or no object for the hash.
	CorruptChunkMissing
	// CorruptChunkSkipped: the row points into a pack, which is never
	// modified; the chunk was not checked.
	CorruptChunkSkipped
	// CorruptChunkDamaged: the object failed the check but the project's
	// store cannot drop it (no DirectTransferStore, or a read-only project).
	CorruptChunkDamaged
)

// CorruptChunkResult is the outcome for one reported hash.
type CorruptChunkResult struct {
	Hash    domain.Hash
	Outcome CorruptChunkOutcome
}

// CheckCorruptChunkReport refuses a report naming more than
// MaxCorruptChunkReport hashes.
func CheckCorruptChunkReport(n int) error {
	if n > MaxCorruptChunkReport {
		return domain.NewErrorUser(fmt.Sprintf("at most %d chunks can be reported at once", MaxCorruptChunkReport))
	}
	return nil
}

// ReportCorruptChunks re-checks chunks a client found damaged on download.
// The caller filtered hashes to the ones it may download
// (Branch.DownloadableChunks). The report is never trusted: every loose row's
// object is read back from the raw store and hashed, whatever the verify
// mode, and only an object failing that check is deleted (from a
// DirectTransferStore, like a failed confirm read-back), so a later presign
// issues its upload again and confirm verifies the new bytes. Rows are kept;
// packed rows are skipped (a pack's bytes were hashed by the server when it
// wrote them and a pack is never rewritten).
//
// No GC guard is taken: nothing here records or relies on content, and a
// sweep removing the same object or row is harmless. Reports of one hash
// on this instance are serialized, so two reports cannot both read the bad
// object and the second delete a correct upload landing in between.
func (c *Chunk) ReportCorruptChunks(ctx context.Context, project *domain.Project, hashes []domain.Hash) (results []CorruptChunkResult, err error) {
	ctx, span := obs.StartSpan(ctx, "chunk.report_corrupt",
		attribute.String(obs.AttrProject, project.Slug),
		attribute.Int(obs.AttrChunkCount, len(hashes)))
	defer func() { obs.FinishSpan(span, err) }()
	results, err = c.reportCorruptChunks(ctx, project, hashes)
	result := "ok"
	if err != nil {
		result = "error"
	}
	c.metrics.ObserveChunkOp("report_corrupt", result)
	return results, err
}

func (c *Chunk) reportCorruptChunks(ctx context.Context, project *domain.Project, hashes []domain.Hash) ([]CorruptChunkResult, error) {
	if err := CheckCorruptChunkReport(len(hashes)); err != nil {
		return nil, err
	}
	hashes = uniqueHashes(hashes)
	if len(hashes) == 0 {
		return nil, nil
	}
	resolved, err := c.stores.ForProject(ctx, project.ID)
	if err != nil {
		return nil, err
	}
	records, err := c.chunkRepo.ProjectChunkRecords(ctx, project.ID, hashes)
	if err != nil {
		return nil, err
	}
	store := unwrapStore(resolved.Store)
	results := make([]CorruptChunkResult, len(hashes))
	isLoose := func(i int) bool {
		results[i].Hash = hashes[i]
		record, ok := records[hashes[i]]
		switch {
		case !ok:
			results[i].Outcome = CorruptChunkMissing
		case record.Location.Packed():
			results[i].Outcome = CorruptChunkSkipped
		default:
			return true
		}
		return false
	}
	err = fanOut(ctx, c.verifySlots, len(hashes), isLoose, func(ctx context.Context, i int) error {
		outcome, err := c.recheckChunk(ctx, store, resolved.ReadOnly, project, hashes[i])
		results[i].Outcome = outcome
		return err
	})
	if err != nil {
		return nil, err
	}
	return results, nil
}

// recheckChunk reads one loose object back and drops it when it fails the
// hash check, holding the hash's report lock throughout.
func (c *Chunk) recheckChunk(ctx context.Context, store storage.ChunkStore, readOnly bool, project *domain.Project, hash domain.Hash) (CorruptChunkOutcome, error) {
	lock := c.reportLock(hash)
	lock.Lock()
	defer lock.Unlock()
	_, state, err := hashStored(ctx, store, project.ID, hash)
	switch {
	case err != nil:
		return 0, err
	case state == storedMissing:
		return CorruptChunkMissing, nil
	case state == storedValid:
		return CorruptChunkIntact, nil
	}
	c.metrics.ObserveChunkVerifyFailure("report")
	_, canDrop := store.(storage.DirectTransferStore)
	if readOnly || !canDrop {
		slog.Warn("reported chunk is damaged and cannot be removed", "project", project.ID.Base36(), "hash", hash.String())
		return CorruptChunkDamaged, nil
	}
	if err := c.dropInvalidChunk(ctx, store, project.ID, hash); err != nil {
		return 0, err
	}
	slog.Warn("removed damaged chunk after a report", "project", project.ID.Base36(), "hash", hash.String())
	return CorruptChunkRemoved, nil
}

func (c *Chunk) reportLock(hash domain.Hash) *sync.Mutex {
	return &c.reportLocks[int(hash[0])%corruptReportStripes]
}
