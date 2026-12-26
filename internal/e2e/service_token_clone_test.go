package e2e

import (
	"context"
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/require"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/metadata"
	"google.golang.org/grpc/status"

	"github.com/nipalab/nipa/internal/client/domain"
	clientgrpc "github.com/nipalab/nipa/internal/client/grpc"
	"github.com/nipalab/nipa/internal/client/localrepo"
	clientusecase "github.com/nipalab/nipa/internal/client/usecase"
	serverDomain "github.com/nipalab/nipa/internal/domain"
	"github.com/nipalab/nipa/internal/grpc/pb"
	serverusecase "github.com/nipalab/nipa/internal/usecase"
)

// withServiceTokenEnv runs fn with NIPA_SERVICE_TOKEN set to token (unset
// when empty) and restores the previous value.
func withServiceTokenEnv(t *testing.T, token string, fn func()) {
	t.Helper()
	prev, had := os.LookupEnv(clientusecase.ServiceTokenEnv)
	defer func() {
		if had {
			_ = os.Setenv(clientusecase.ServiceTokenEnv, prev)
		} else {
			_ = os.Unsetenv(clientusecase.ServiceTokenEnv)
		}
	}()
	if token == "" {
		require.NoError(t, os.Unsetenv(clientusecase.ServiceTokenEnv))
	} else {
		require.NoError(t, os.Setenv(clientusecase.ServiceTokenEnv, token))
	}
	fn()
}

// TestEndToEnd_ServiceTokenClone clones, updates, switches to a tag and reads
// the log with a contents:read service token from NIPA_SERVICE_TOKEN (no
// login, nothing stored), and proves writes are refused. It mutates the
// process environment, so it does not run in parallel.
func TestEndToEnd_ServiceTokenClone(t *testing.T) {
	t.Setenv(clientusecase.ServiceTokenEnv, "")
	ctx := context.Background()
	host, uc := startTestServerWithUsecases(t, openTestDB(t))
	url := "http://" + host + "/" + e2eOrgSlug + "/" + e2eProjectSlug

	// The project admin pushes a release, tags it and mints the token.
	userStore := newMemoryStore()
	userTransport := clientgrpc.NewTransport()
	userClient := clientgrpc.NewClient(userTransport, clientusecase.NewSession(userStore, userTransport, failPrompt{}))
	userAuth := clientusecase.NewAuth(userClient, userStore, failPrompt{})
	require.NoError(t, userClient.Connect(ctx, host))
	loginResult, err := userClient.LoginWithUsernamePassword(ctx, host, e2eSuperAdminEmail, e2eSuperAdminPass)
	require.NoError(t, err)
	require.NoError(t, userStore.SaveToken(loginResult))

	work := filepath.Join(t.TempDir(), "work")
	var pusher *clientusecase.Push
	withServiceTokenEnv(t, "", func() {
		require.NoError(t, clientusecase.NewRepo(userAuth, userClient, localrepo.NewLocalRepo()).Clone(ctx, url, host, e2eOrgSlug, e2eProjectSlug, "", nil, work))
		pusher = clientusecase.NewPush(userAuth, userClient, localrepo.NewLocalRepo())
		writeFile(t, work, "game/level.txt", "level one\n")
		stagePath(t, work, "game/level.txt")
		require.NoError(t, pusher.Run(ctx, work, "level one"))
		_, err := clientusecase.NewTag(userAuth, userClient, localrepo.NewLocalRepo()).Create(ctx, work, "v1.0.0", "first", clientusecase.TagTarget{})
		require.NoError(t, err)
		writeFile(t, work, "game/level.txt", "level two\n")
		stagePath(t, work, "game/level.txt")
		require.NoError(t, pusher.Run(ctx, work, "level two"))
	})

	claims, err := uc.Auth.ValidateToken(ctx, loginResult.AccessToken)
	require.NoError(t, err)
	adminCtx := serverDomain.ContextWithClaim(ctx, *claims)
	org, project, err := uc.Common.ResolveBySlug(ctx, e2eOrgSlug, e2eProjectSlug)
	require.NoError(t, err)
	_, contentsToken, err := uc.ServiceToken.Create(adminCtx, project.ID, serverusecase.ServiceTokenInput{Name: "jenkins", Scopes: []string{serverDomain.ServiceTokenScopeContentsRead}})
	require.NoError(t, err)
	_, readToken, err := uc.ServiceToken.Create(adminCtx, project.ID, serverusecase.ServiceTokenInput{Name: "metadata", Scopes: []string{serverDomain.ServiceTokenScopeRead}})
	require.NoError(t, err)

	_, orgToken, err := uc.ServiceToken.CreateForOrg(adminCtx, org.ID, serverusecase.ServiceTokenInput{Name: "org ci", Scopes: []string{serverDomain.ServiceTokenScopeContentsRead}})
	require.NoError(t, err)

	// A fresh client with an empty token store and a prompt that fails: any
	// login attempt or stored session would make the test fail.
	ciStore := newMemoryStore()
	ciTransport := clientgrpc.NewTransport()
	ciClient := clientgrpc.NewClient(ciTransport, clientusecase.NewSession(ciStore, ciTransport, failPrompt{}))
	ciAuth := clientusecase.NewAuth(ciClient, ciStore, failPrompt{})
	require.NoError(t, ciClient.Connect(ctx, host))
	ciRepo := clientusecase.NewRepo(ciAuth, ciClient, localrepo.NewLocalRepo())
	ciUpdate := clientusecase.NewUpdate(ciAuth, ciClient, localrepo.NewLocalRepo())
	ciPush := clientusecase.NewPush(ciAuth, ciClient, localrepo.NewLocalRepo())
	checkout := filepath.Join(t.TempDir(), "ci")

	withServiceTokenEnv(t, readToken, func() {
		err := ciRepo.Clone(ctx, url, host, e2eOrgSlug, e2eProjectSlug, "", nil, filepath.Join(t.TempDir(), "denied"))
		require.Error(t, err, "the metadata-only read scope must not clone")
		require.Contains(t, err.Error(), "contents:read")
	})

	withServiceTokenEnv(t, orgToken, func() {
		dir := filepath.Join(t.TempDir(), "org")
		require.NoError(t, ciRepo.Clone(ctx, url, host, e2eOrgSlug, e2eProjectSlug, "", nil, dir))
		assertFileContent(t, dir, "game/level.txt", "level two\n")
	})

	withServiceTokenEnv(t, contentsToken, func() {
		require.NoError(t, ciRepo.Clone(ctx, url, host, e2eOrgSlug, e2eProjectSlug, "", nil, checkout))
		assertFileContent(t, checkout, "game/level.txt", "level two\n")

		log, err := ciRepo.Log(ctx, host, e2eOrgSlug, e2eProjectSlug, "main")
		require.NoError(t, err)
		require.GreaterOrEqual(t, len(log), 2)
		require.Equal(t, "level two", log[0].Message)

		require.NoError(t, ciUpdate.SwitchTag(ctx, checkout, "v1.0.0"))
		assertFileContent(t, checkout, "game/level.txt", "level one\n")
		require.NoError(t, ciUpdate.Switch(ctx, checkout, "main"))
		assertFileContent(t, checkout, "game/level.txt", "level two\n")
	})

	withServiceTokenEnv(t, "", func() {
		writeFile(t, work, "game/level.txt", "level three\n")
		stagePath(t, work, "game/level.txt")
		require.NoError(t, pusher.Run(ctx, work, "level three"))
	})

	withServiceTokenEnv(t, contentsToken, func() {
		require.NoError(t, ciUpdate.Run(ctx, checkout))
		assertFileContent(t, checkout, "game/level.txt", "level three\n")

		writeFile(t, checkout, "game/ci.txt", "from ci\n")
		stagePath(t, checkout, "game/ci.txt")
		err := ciPush.Run(ctx, checkout, "ci must not push")
		require.Error(t, err, "a service token must never push")
		require.Contains(t, err.Error(), "service tokens are read-only")

		_, err = clientusecase.NewTag(ciAuth, ciClient, localrepo.NewLocalRepo()).Create(ctx, checkout, "ci-tag", "", clientusecase.TagTarget{})
		require.Error(t, err)
		require.Contains(t, err.Error(), "service tokens are read-only")
	})
	_, err = ciStore.LoadToken(host)
	require.Error(t, err, "the service token must never be stored")

	// The token is bound to its project and revocation takes effect at once.
	raw := rawServiceClient(t, host)
	call := func(token, org, proj string) error {
		_, err := raw.GetDefaultBranch(bearer(ctx, token), &pb.GetDefaultBranchRequest{Context: &pb.ProjectContext{Org: org, Project: proj}})
		return err
	}
	require.NoError(t, call(contentsToken, e2eOrgSlug, e2eProjectSlug))
	require.Equal(t, codes.PermissionDenied, status.Code(call(contentsToken, e2eOrgSlug, "missing")))
	require.NoError(t, call(orgToken, e2eOrgSlug, e2eProjectSlug))
	require.Equal(t, codes.PermissionDenied, status.Code(call(orgToken, e2eOrgSlug, "missing")))
	require.Equal(t, codes.PermissionDenied, status.Code(call(orgToken, "missing", e2eProjectSlug)))
	require.Equal(t, codes.PermissionDenied, status.Code(call(orgToken, e2eOrgSlug, "")), "gRPC calls must name a project")
	stream, err := raw.StreamTreeManifest(bearer(ctx, contentsToken), &pb.GetTreeManifestRequest{Context: &pb.ProjectContext{Org: e2eOrgSlug, Project: "missing"}, Branch: "main", Recursive: true})
	require.NoError(t, err)
	_, err = stream.Recv()
	require.Equal(t, codes.PermissionDenied, status.Code(err), "the stream checks the project of its request")

	tokens, err := uc.ServiceToken.List(adminCtx, project.ID)
	require.NoError(t, err)
	for _, token := range tokens {
		if token.Name == "jenkins" {
			_, err = uc.ServiceToken.Revoke(adminCtx, project.ID, token.ID)
			require.NoError(t, err)
		}
	}
	require.Equal(t, codes.Unauthenticated, status.Code(call(contentsToken, e2eOrgSlug, e2eProjectSlug)))
	withServiceTokenEnv(t, contentsToken, func() {
		err := ciUpdate.Run(ctx, checkout)
		require.Error(t, err)
		var domErr *domain.Error
		require.ErrorAs(t, err, &domErr)
		require.Contains(t, err.Error(), clientusecase.ServiceTokenEnv)
	})
}

func rawServiceClient(t *testing.T, host string) pb.NipaServiceClient {
	t.Helper()
	transport := clientgrpc.NewTransport()
	require.NoError(t, transport.Connect(host))
	t.Cleanup(func() { _ = transport.Close() })
	client, err := transport.NipaServiceClient()
	require.NoError(t, err)
	return client
}

func bearer(ctx context.Context, token string) context.Context {
	return metadata.AppendToOutgoingContext(ctx, "authorization", "Bearer "+token)
}
