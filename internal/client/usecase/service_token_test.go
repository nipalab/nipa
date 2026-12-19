package usecase

import (
	"context"
	"errors"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/nipalab/nipa/internal/client/domain"
)

func envWith(values map[string]string) func(string) string {
	return func(key string) string { return values[key] }
}

func TestEnvServiceToken(t *testing.T) {
	require.Empty(t, envServiceToken(nil))
	require.Empty(t, envServiceToken(envWith(nil)))
	require.Equal(t, "nipa_st_abc", envServiceToken(envWith(map[string]string{ServiceTokenEnv: "  nipa_st_abc\n"})))
}

func TestSession_ServiceTokenFromEnv(t *testing.T) {
	storage := &stubSecureStorage{loadErr: errors.New("keyring must not be read")}
	executor := &stubRefreshExecutor{}
	input := &stubUserInput{err: errors.New("must not prompt")}
	session := NewSession(storage, executor, input)
	session.getenv = envWith(map[string]string{ServiceTokenEnv: "nipa_st_abc"})

	token, err := session.AccessToken(context.Background(), "https://nipa.example.com")
	require.NoError(t, err)
	require.Equal(t, "nipa_st_abc", token)

	_, err = session.Refresh(context.Background(), "https://nipa.example.com")
	var domErr *domain.Error
	require.ErrorAs(t, err, &domErr)
	require.Equal(t, 401, domErr.Code)
	require.Contains(t, err.Error(), ServiceTokenEnv)
	require.Empty(t, executor.lastRefresh, "a service token is never refreshed")
	require.Empty(t, executor.lastUsername, "a service token never falls back to a password login")
	require.Empty(t, storage.savedTokens, "a service token is never stored")
}

func TestSession_ServiceTokenFromEnvRejectsOtherTokens(t *testing.T) {
	session := NewSession(&stubSecureStorage{}, &stubRefreshExecutor{})
	session.getenv = envWith(map[string]string{ServiceTokenEnv: "eyJhbGciOi.payload.sig"})
	_, err := session.AccessToken(context.Background(), "example.com")
	var domErr *domain.Error
	require.ErrorAs(t, err, &domErr)
	require.Equal(t, 400, domErr.Code)
	require.Contains(t, err.Error(), "nipa_st_")
}

func TestSession_NoServiceTokenKeepsStoredSession(t *testing.T) {
	storage := &stubSecureStorage{loadResult: &domain.LoginResult{AccessToken: "jwt", Host: "example.com"}}
	session := NewSession(storage, &stubRefreshExecutor{})
	session.getenv = envWith(map[string]string{ServiceTokenEnv: "   "})
	token, err := session.AccessToken(context.Background(), "example.com")
	require.NoError(t, err)
	require.Equal(t, "jwt", token)
}

func TestAuth_MakeSureLoggedInWithServiceToken(t *testing.T) {
	storage := &stubSecureStorage{loadErr: errors.New("keyring must not be read")}
	input := &stubUserInput{err: errors.New("must not prompt")}
	auth := NewAuth(&stubLoginExecutor{}, storage, input)

	auth.getenv = envWith(map[string]string{ServiceTokenEnv: "nipa_st_abc"})
	require.NoError(t, auth.MakeSureLoggedIn(context.Background(), "nipa.example.com"))
	require.Empty(t, storage.savedTokens)

	auth.getenv = envWith(map[string]string{ServiceTokenEnv: "not-a-service-token"})
	err := auth.MakeSureLoggedIn(context.Background(), "nipa.example.com")
	var domErr *domain.Error
	require.ErrorAs(t, err, &domErr)
	require.Equal(t, 400, domErr.Code)
	require.Contains(t, err.Error(), ServiceTokenEnv+" must hold a project service token")
}
