package domain

import (
	"errors"
	"testing"

	"github.com/stretchr/testify/require"

	serverDomain "github.com/nipalab/nipa/internal/domain"
)

func TestReportedChunkError_Messages(t *testing.T) {
	var hash serverDomain.Hash
	hash[0] = 0xab
	corrupt := NewCorruptChunkError(hash, "chunk hash mismatch for "+hash.String())
	cases := map[string]struct {
		outcome   CorruptChunkOutcome
		reportErr error
		want      string
	}{
		"removed":       {outcome: CorruptChunkRemoved, want: "is damaged; it was reported and the server removed it, so whoever still has this file's content needs to push it again"},
		"missing":       {outcome: CorruptChunkMissing, want: "the server no longer holds chunk " + hash.String()},
		"intact":        {outcome: CorruptChunkIntact, want: "checks out, so it was damaged on the way; try again"},
		"skipped":       {outcome: CorruptChunkSkipped, want: "in a pack"},
		"damaged":       {outcome: CorruptChunkDamaged, want: "ask the server administrator to restore it"},
		"unknown":       {outcome: CorruptChunkUnknown, want: "may be damaged; it was reported"},
		"report failed": {outcome: CorruptChunkRemoved, reportErr: errors.New("unimplemented"), want: "reporting it failed (unimplemented)"},
	}
	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			err := &ReportedChunkError{Err: corrupt, Hash: hash, Outcome: tc.outcome, ReportErr: tc.reportErr}
			require.Contains(t, err.Error(), tc.want)
			require.True(t, len(err.Error()) > len(corrupt.Error()) && err.Error()[:len(corrupt.Error())] == corrupt.Error(),
				"the original mismatch comes first")
			require.ErrorIs(t, err, corrupt)
		})
	}
}

func TestAsCorruptChunk(t *testing.T) {
	sentinel := errors.New("too large")
	corrupt := &CorruptChunkError{Hash: serverDomain.Hash{1}, Message: "oversized", Cause: sentinel}
	require.ErrorIs(t, corrupt, sentinel)

	got, ok := AsCorruptChunk(errors.Join(errors.New("wrapped"), corrupt))
	require.True(t, ok)
	require.Same(t, corrupt, got)

	_, ok = AsCorruptChunk(&ReportedChunkError{Err: corrupt})
	require.False(t, ok, "a reported chunk is not reported again")
	_, ok = AsCorruptChunk(errors.New("plain"))
	require.False(t, ok)
	_, ok = AsCorruptChunk(nil)
	require.False(t, ok)
}
