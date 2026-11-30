package domain

import (
	"errors"
	"fmt"

	serverDomain "github.com/nipalab/nipa/internal/domain"
)

// CorruptChunkError is a downloaded chunk whose bytes do not match its hash or
// expected length. The download path reports it to the server
// (ReportCorruptChunks) and wraps it in a ReportedChunkError.
type CorruptChunkError struct {
	Hash    serverDomain.Hash
	Message string
	// Cause is an underlying sentinel, if any (an oversized body).
	Cause error
}

// NewCorruptChunkError is the mismatch of the downloaded chunk hash.
func NewCorruptChunkError(hash serverDomain.Hash, message string) *CorruptChunkError {
	return &CorruptChunkError{Hash: hash, Message: message}
}

func (e *CorruptChunkError) Error() string { return e.Message }

func (e *CorruptChunkError) Unwrap() error { return e.Cause }

// CorruptChunkOutcome is the server's verdict on a reported chunk.
type CorruptChunkOutcome int

const (
	// CorruptChunkUnknown: no verdict (report failed, or not checked).
	CorruptChunkUnknown CorruptChunkOutcome = iota
	// CorruptChunkRemoved: the stored copy was damaged and was removed.
	CorruptChunkRemoved
	// CorruptChunkIntact: the stored copy matches its hash.
	CorruptChunkIntact
	// CorruptChunkMissing: the server holds no copy.
	CorruptChunkMissing
	// CorruptChunkSkipped: the server did not check the chunk.
	CorruptChunkSkipped
	// CorruptChunkDamaged: the stored copy is damaged but stays.
	CorruptChunkDamaged
)

// ReportedChunkError is a CorruptChunkError (Err keeps it, unchanged) with
// the outcome of reporting it to the server and what the user can do.
type ReportedChunkError struct {
	Err       error
	Hash      serverDomain.Hash
	Outcome   CorruptChunkOutcome
	ReportErr error
}

func (e *ReportedChunkError) Unwrap() error { return e.Err }

func (e *ReportedChunkError) Error() string {
	const repush = "whoever still has this file's content needs to push it again"
	var advice string
	switch {
	case e.ReportErr != nil:
		advice = fmt.Sprintf("the server's stored copy of chunk %s looks damaged and reporting it failed (%v); %s", e.Hash, e.ReportErr, repush)
	case e.Outcome == CorruptChunkRemoved:
		advice = fmt.Sprintf("the server's stored copy of chunk %s is damaged; it was reported and the server removed it, so %s", e.Hash, repush)
	case e.Outcome == CorruptChunkMissing:
		advice = fmt.Sprintf("the server no longer holds chunk %s; %s", e.Hash, repush)
	case e.Outcome == CorruptChunkIntact:
		advice = fmt.Sprintf("it was reported and the server's stored copy of chunk %s checks out, so it was damaged on the way; try again", e.Hash)
	case e.Outcome == CorruptChunkSkipped:
		advice = fmt.Sprintf("it was reported, but the server keeps chunk %s in a pack it does not check or change on a report; ask the server administrator", e.Hash)
	case e.Outcome == CorruptChunkDamaged:
		advice = fmt.Sprintf("the server's stored copy of chunk %s is damaged and the server cannot remove it; ask the server administrator to restore it", e.Hash)
	default:
		advice = fmt.Sprintf("the server's stored copy of chunk %s may be damaged; it was reported, and %s", e.Hash, repush)
	}
	return e.Err.Error() + ": " + advice
}

// AsCorruptChunk returns the corrupt chunk err carries, unless it was
// reported already.
func AsCorruptChunk(err error) (*CorruptChunkError, bool) {
	var reported *ReportedChunkError
	if errors.As(err, &reported) {
		return nil, false
	}
	var corrupt *CorruptChunkError
	if errors.As(err, &corrupt) {
		return corrupt, true
	}
	return nil, false
}
