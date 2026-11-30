package usecase

import (
	"context"
	"time"

	clientDomain "github.com/nipalab/nipa/internal/client/domain"
	"github.com/nipalab/nipa/internal/domain"
)

// corruptChunkReporter is the optional transport method that tells the server
// a downloaded chunk failed its check (grpc.Client.ReportCorruptChunks).
type corruptChunkReporter interface {
	ReportCorruptChunks(ctx context.Context, scope clientDomain.ChunkScope, hashes []domain.Hash) (map[domain.Hash]clientDomain.CorruptChunkOutcome, error)
}

// corruptReportTimeout bounds the best-effort report, which runs after the
// download already failed and may outlive a cancelled command context.
const corruptReportTimeout = 15 * time.Second

// reportCorruptChunk reports the corrupt chunk err carries to the server, best
// effort, and returns err wrapped with the outcome and what to do. The
// download still fails: err stays the cause (errors.Is/As find it) and its
// message comes first; a failed or unsupported report only changes the
// advice. Errors without a corrupt chunk, and clients that cannot report,
// are returned as they are.
func reportCorruptChunk(ctx context.Context, client any, scope clientDomain.ChunkScope, err error) error {
	corrupt, ok := clientDomain.AsCorruptChunk(err)
	if !ok {
		return err
	}
	reporter, ok := client.(corruptChunkReporter)
	if !ok {
		return err
	}
	reportCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), corruptReportTimeout)
	defer cancel()
	outcomes, reportErr := reporter.ReportCorruptChunks(reportCtx, scope, []domain.Hash{corrupt.Hash})
	return &clientDomain.ReportedChunkError{Err: err, Hash: corrupt.Hash, Outcome: outcomes[corrupt.Hash], ReportErr: reportErr}
}
