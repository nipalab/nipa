package grpc

import (
	"context"
	"sync"

	"github.com/nipalab/nipa/internal/chunkproof"
	"github.com/nipalab/nipa/internal/client/domain"
	serverDomain "github.com/nipalab/nipa/internal/domain"
	"github.com/nipalab/nipa/internal/grpc/pb"
)

// maxRememberedReports bounds the corrupt chunk reports one Client remembers;
// past it, a hash may be reported again.
const maxRememberedReports = 1024

type corruptKey struct {
	org, project string
	hash         serverDomain.Hash
}

type corruptReport struct {
	outcome domain.CorruptChunkOutcome
	err     error
}

// corruptReports remembers what the server answered to each reported chunk, so
// one command (one Client) reports a hash once.
type corruptReports struct {
	mu   sync.Mutex
	sent map[corruptKey]corruptReport
}

// ReportCorruptChunks tells the server that downloaded chunks failed their
// hash or length check, so it re-checks its stored copies and removes the
// damaged ones. Each project and hash is sent once per Client; a repeated
// report answers what the first one got. The scope is the download's, so the
// server applies the same visibility; hashes it did not answer for come back
// as CorruptChunkUnknown.
func (c *Client) ReportCorruptChunks(ctx context.Context, scope domain.ChunkScope, hashes []serverDomain.Hash) (map[serverDomain.Hash]domain.CorruptChunkOutcome, error) {
	outcomes := make(map[serverDomain.Hash]domain.CorruptChunkOutcome, len(hashes))
	var send []string
	var firstErr error
	c.corrupt.mu.Lock()
	for _, hash := range hashes {
		if report, ok := c.corrupt.sent[corruptKey{scope.Org, scope.Project, hash}]; ok {
			outcomes[hash] = report.outcome
			if firstErr == nil {
				firstErr = report.err
			}
			continue
		}
		send = append(send, hash.String())
	}
	c.corrupt.mu.Unlock()
	if len(send) == 0 {
		return outcomes, firstErr
	}
	answered, err := c.sendCorruptReport(ctx, scope, send)
	c.corrupt.mu.Lock()
	defer c.corrupt.mu.Unlock()
	if c.corrupt.sent == nil {
		c.corrupt.sent = make(map[corruptKey]corruptReport)
	}
	for _, raw := range send {
		hash, decodeErr := decodeHash(raw)
		if decodeErr != nil {
			continue
		}
		outcomes[hash] = answered[raw]
		if len(c.corrupt.sent) < maxRememberedReports {
			c.corrupt.sent[corruptKey{scope.Org, scope.Project, hash}] = corruptReport{outcome: answered[raw], err: err}
		}
	}
	if err != nil {
		return outcomes, err
	}
	return outcomes, firstErr
}

func (c *Client) sendCorruptReport(ctx context.Context, scope domain.ChunkScope, hashes []string) (map[string]domain.CorruptChunkOutcome, error) {
	client, err := c.transport.NipaServiceClient()
	if err != nil {
		return nil, err
	}
	authedCtx, err := c.authedContext(ctx)
	if err != nil {
		return nil, err
	}
	res, err := client.ReportCorruptChunks(authedCtx, &pb.ReportCorruptChunksRequest{
		Context:       &pb.ProjectContext{Org: scope.Org, Project: scope.Project},
		CommitIds:     scope.CommitIDs,
		Paths:         scope.Paths,
		Hashes:        hashes,
		ChunkProtocol: chunkproof.Protocol,
	})
	if err != nil {
		return nil, toDomainError(err)
	}
	if err := checkServerChunkProtocol(res.GetChunkProtocol()); err != nil {
		return nil, err
	}
	answered := make(map[string]domain.CorruptChunkOutcome, len(res.GetResults()))
	for _, result := range res.GetResults() {
		answered[result.GetHash()] = fromPBCorruptOutcome(result.GetOutcome())
	}
	return answered, nil
}

func fromPBCorruptOutcome(outcome pb.CorruptChunkOutcome) domain.CorruptChunkOutcome {
	switch outcome {
	case pb.CorruptChunkOutcome_CORRUPT_CHUNK_OUTCOME_REMOVED:
		return domain.CorruptChunkRemoved
	case pb.CorruptChunkOutcome_CORRUPT_CHUNK_OUTCOME_INTACT:
		return domain.CorruptChunkIntact
	case pb.CorruptChunkOutcome_CORRUPT_CHUNK_OUTCOME_MISSING:
		return domain.CorruptChunkMissing
	case pb.CorruptChunkOutcome_CORRUPT_CHUNK_OUTCOME_SKIPPED:
		return domain.CorruptChunkSkipped
	case pb.CorruptChunkOutcome_CORRUPT_CHUNK_OUTCOME_DAMAGED:
		return domain.CorruptChunkDamaged
	}
	return domain.CorruptChunkUnknown
}
