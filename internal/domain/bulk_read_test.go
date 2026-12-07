package domain

import (
	"context"
	"sync"
	"testing"

	"github.com/stretchr/testify/require"
)

func TestBulkRead_Context(t *testing.T) {
	ctx := context.Background()
	require.Nil(t, BulkReadFromContext(ctx))
	require.Equal(t, ctx, ContextWithBulkRead(ctx, nil), "nil carries nothing")
	b := &BulkRead{}
	require.Same(t, b, BulkReadFromContext(ContextWithBulkRead(ctx, b)))
}

func TestBulkRead_AdmitListingStaysWithinTheLimit(t *testing.T) {
	b := &BulkRead{}
	require.True(t, b.AdmitListing(60, 100))
	require.False(t, b.AdmitListing(41, 100), "60+41 passes the limit")
	require.True(t, b.AdmitListing(40, 100))
	require.False(t, b.AdmitListing(1, 100))

	// Concurrent admissions never pass the limit together.
	b = &BulkRead{}
	var wg sync.WaitGroup
	var mu sync.Mutex
	admitted := 0
	for i := 0; i < 64; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for j := 0; j < 100; j++ {
				if b.AdmitListing(7, 1000) {
					mu.Lock()
					admitted++
					mu.Unlock()
				}
			}
		}()
	}
	wg.Wait()
	require.Equal(t, 1000/7, admitted)
}
