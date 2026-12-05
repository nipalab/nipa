package main

import (
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/nipalab/nipa/internal/client/config"
	"github.com/nipalab/nipa/internal/client/grpc"
)

func TestTransferOptions(t *testing.T) {
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	t.Setenv(config.EnvUploadWorkers, "")
	t.Setenv(config.EnvDownloadWorkers, "")
	t.Setenv(config.EnvUploadWindowMiB, "")
	t.Setenv(config.EnvDownloadStallSeconds, "")
	opts, err := transferOptions()
	require.NoError(t, err)
	require.Empty(t, opts, "nothing pinned keeps the client defaults")

	t.Setenv(config.EnvUploadWorkers, "8")
	t.Setenv(config.EnvDownloadWorkers, "128")
	t.Setenv(config.EnvUploadWindowMiB, "1000")
	t.Setenv(config.EnvDownloadStallSeconds, "20")
	opts, err = transferOptions()
	require.NoError(t, err)
	require.Len(t, opts, 4)
	client := grpc.NewClient(grpc.NewTransport(), nil, opts...)
	require.Equal(t, config.MaxUploadWindowMiB<<20, client.UploadWindowBytes(), "the window is clamped")

	t.Setenv(config.EnvDownloadStallSeconds, "-3")
	_, err = transferOptions()
	require.ErrorContains(t, err, config.EnvDownloadStallSeconds)
	t.Setenv(config.EnvDownloadStallSeconds, "")

	t.Setenv(config.EnvUploadWindowMiB, "lots")
	_, err = transferOptions()
	require.ErrorContains(t, err, config.EnvUploadWindowMiB)

	t.Setenv(config.EnvDownloadWorkers, "none")
	_, err = transferOptions()
	require.ErrorContains(t, err, config.EnvDownloadWorkers)

	t.Setenv(config.EnvUploadWorkers, "none")
	_, err = transferOptions()
	require.ErrorContains(t, err, config.EnvUploadWorkers)
}
