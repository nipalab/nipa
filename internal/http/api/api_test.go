package api

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/emicklei/go-restful/v3"
	"github.com/golang-jwt/jwt/v5"
	database "github.com/nipalab/nipa/db"
	"github.com/nipalab/nipa/internal/chunker"
	"github.com/nipalab/nipa/internal/domain"
	"github.com/nipalab/nipa/internal/http/model"
	"github.com/nipalab/nipa/internal/mail"
	"github.com/nipalab/nipa/internal/maintenance"
	"github.com/nipalab/nipa/internal/repository/dbtx"
	sqlcSqlite "github.com/nipalab/nipa/internal/repository/sqlc/sqlite"
	"github.com/nipalab/nipa/internal/repository/sqlite"
	"github.com/nipalab/nipa/internal/snow"
	"github.com/nipalab/nipa/internal/storage"
	"github.com/nipalab/nipa/internal/treehash"
	"github.com/nipalab/nipa/internal/usecase"
	"github.com/nipalab/nipa/internal/webhook"
	"github.com/stretchr/testify/require"
)

type testRegistry struct {
	auth          *usecase.Auth
	mfa           *usecase.MFA
	user          *usecase.User
	sshKey        *usecase.SSHKey
	common        *usecase.Common
	permission    *usecase.Permission
	org           *usecase.Org
	orgInvitation *usecase.OrgInvitation
	group         *usecase.Group
	project       *usecase.Project
	branch        *usecase.Branch
	tag           *usecase.Tag
	chunk         *usecase.Chunk
	mergeRequest  *usecase.MergeRequest
	review        *usecase.MergeRequestReview
	check         *usecase.MergeRequestCheck
	fileLock      *usecase.FileLock
	webhook       *usecase.Webhook
	serviceToken  *usecase.ServiceToken
	emailDelivery *usecase.EmailDelivery
	audit         *usecase.Audit
	maintenance   *usecase.Maintenance
	issueTracker  *usecase.IssueTracker
}

func (r *testRegistry) ServiceToken() *usecase.ServiceToken { return r.serviceToken }

func (r *testRegistry) Auth() *usecase.Auth             { return r.auth }
func (r *testRegistry) User() *usecase.User             { return r.user }
func (r *testRegistry) SSHKey() *usecase.SSHKey         { return r.sshKey }
func (r *testRegistry) MFA() *usecase.MFA               { return r.mfa }
func (r *testRegistry) Common() *usecase.Common         { return r.common }
func (r *testRegistry) Permission() *usecase.Permission { return r.permission }
func (r *testRegistry) Org() *usecase.Org               { return r.org }
func (r *testRegistry) Group() *usecase.Group           { return r.group }
func (r *testRegistry) Project() *usecase.Project       { return r.project }
func (r *testRegistry) Branch() *usecase.Branch         { return r.branch }
func (r *testRegistry) Tag() *usecase.Tag               { return r.tag }
func (r *testRegistry) Chunk() *usecase.Chunk           { return r.chunk }
func (r *testRegistry) MergeRequest() *usecase.MergeRequest {
	return r.mergeRequest
}
func (r *testRegistry) MergeRequestReview() *usecase.MergeRequestReview {
	return r.review
}

func (r *testRegistry) MergeRequestCheck() *usecase.MergeRequestCheck {
	return r.check
}

func (r *testRegistry) FileLock() *usecase.FileLock { return r.fileLock }

func (r *testRegistry) Webhook() *usecase.Webhook { return r.webhook }

func (r *testRegistry) OrgInvitation() *usecase.OrgInvitation { return r.orgInvitation }
func (r *testRegistry) EmailDelivery() *usecase.EmailDelivery { return r.emailDelivery }
func (r *testRegistry) Audit() *usecase.Audit                 { return r.audit }
func (r *testRegistry) Maintenance() *usecase.Maintenance     { return r.maintenance }
func (r *testRegistry) IssueTracker() *usecase.IssueTracker   { return r.issueTracker }

type stubPasswordHasher struct{}

func (stubPasswordHasher) Hash(_ string) (string, error) { return "hash", nil }
func (stubPasswordHasher) Compare(_, _ string) bool      { return true }

// TestAPIRoutes exercises the fully wired HTTP API. It must call SetupRoute
// exactly once per process: SetupSwagger registers on the default mux, which
// panics on duplicate registration.
func TestAPIRoutes(t *testing.T) {
	dbConn, err := database.Open("sqlite3", ":memory:")
	require.NoError(t, err)
	t.Cleanup(func() { require.NoError(t, dbConn.Close()) })
	dbConn.SetMaxOpenConns(1)
	require.NoError(t, database.MigrateUp(dbConn, "sqlite3"))

	q := sqlcSqlite.New(dbConn)
	userID, err := q.UserCreate(context.Background(), sqlcSqlite.UserCreateParams{
		Name:     "alice",
		Email:    "alice@example.com",
		Password: "hashed-password",
		PhotoUrl: sql.NullString{},
		IsAdmin:  true,
	})
	require.NoError(t, err)

	node, _ := snow.NewNode(1)
	userRepo := sqlite.NewUserRepository(dbConn)
	groupRepo := sqlite.NewGroupRepository(dbConn)
	pbacRepo := sqlite.NewPBACRepository(dbConn)
	auditUc := usecase.NewAudit(sqlite.NewAuditRepository(dbConn), node, dbtx.NewTransactor(dbConn)).WithProjectOrgs(pbacRepo)
	orgUc := usecase.NewOrg(sqlite.NewOrgRepository(dbConn), node).WithAudit(auditUc)
	permissionUc := usecase.NewPermission(pbacRepo, userRepo, groupRepo, orgUc).WithAudit(auditUc)
	projectUc := usecase.NewProject(sqlite.NewProjectRepository(dbConn), node, permissionUc, orgUc).WithAudit(auditUc)
	branchRepo := sqlite.NewBranchRepository(dbConn)
	pushRepo := sqlite.NewPushRepository(dbConn)
	chunkStore, err := storage.NewLocalStore(t.TempDir())
	require.NoError(t, err)
	t.Cleanup(func() { _ = chunkStore.Close() })
	branchUc := usecase.NewBranchWithChunks(permissionUc, branchRepo, node, usecase.NewProjectChunkReader(usecase.StaticStores(chunkStore))).WithTags(sqlite.NewTagRepository(dbConn)).WithAudit(auditUc)
	reviewUc := usecase.NewMergeRequestReview(
		sqlite.NewMergeRequestReviewRepository(dbConn),
		sqlite.NewMergeRequestRepository(dbConn),
		branchRepo, branchUc, permissionUc, userRepo, node,
	)
	pusher := usecase.NewPush(permissionUc, branchRepo, pushRepo, node).WithReviews(reviewUc)
	chunkUc := usecase.NewChunk(pushRepo, chunkStore, usecase.ChunkTransferConfig{
		SigningKey:  "test-chunk-signing-key",
		PresignTTL:  time.Hour,
		MaxPageSize: 1000,
	})
	mergeRequestUc := usecase.NewMergeRequest(
		sqlite.NewMergeRequestRepository(dbConn), branchRepo, permissionUc, branchUc, node, dbtx.NewTransactor(dbConn),
	).WithReview(reviewUc)
	fileLockUc := usecase.NewFileLock(sqlite.NewFileLockRepository(dbConn), branchRepo, sqlite.NewProjectRepository(dbConn), permissionUc, node).WithAudit(auditUc)
	projectUc.WithLockScopeSwitcher(fileLockUc)
	webhookRepo := sqlite.NewWebhookRepository(dbConn)
	webhookDispatcher := webhook.NewDispatcher(webhookRepo, webhook.NewClient(webhook.ClientConfig{
		EgressAllowlist: []string{"127.0.0.1"},
	}), node, webhook.Config{
		MaxAttempts:    3,
		InitialBackoff: 5 * time.Millisecond,
		BackoffFactor:  2,
		SweepInterval:  10 * time.Millisecond,
		RetryBatch:     100,
		Workers:        2,
	})
	maintSvc := maintenance.NewService()
	webhookDispatcher.SetPause(maintSvc.Frozen)
	webhookDispatcher.Start()
	t.Cleanup(func() {
		ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
		defer cancel()
		_ = webhookDispatcher.Stop(ctx)
	})
	hookEmitter := usecase.NewHookEmitter(webhookRepo, sqlite.NewProjectRepository(dbConn), sqlite.NewOrgRepository(dbConn), branchRepo, userRepo, webhookDispatcher)
	branchUc = branchUc.WithHooks(hookEmitter)
	mergeRequestUc = mergeRequestUc.WithHooks(hookEmitter)
	reviewUc = reviewUc.WithHooks(hookEmitter)
	checkUc := usecase.NewMergeRequestCheck(
		sqlite.NewMergeRequestCheckRepository(dbConn),
		sqlite.NewMergeRequestRepository(dbConn),
		branchRepo,
		permissionUc,
		node,
	).WithHooks(hookEmitter)
	mergeRequestUc = mergeRequestUc.WithChecks(checkUc)
	pusher = pusher.WithHooks(hookEmitter)
	tagUc := usecase.NewTag(permissionUc, sqlite.NewTagRepository(dbConn), branchRepo, node).WithHooks(hookEmitter)
	mfaUc := usecase.NewMFA(sqlite.NewMFARepository(dbConn), userRepo, stubPasswordHasher{}, nil, dbtx.NewTransactor(dbConn))
	maintUc := usecase.NewMaintenance(sqlite.NewMaintenanceRepository(dbConn),
		usecase.NewCommon(sqlite.NewOrgRepository(dbConn), sqlite.NewProjectRepository(dbConn)), orgUc, permissionUc, maintSvc, node).WithAudit(auditUc)
	issueTrackerUc, fakeJira := newTestIssueTracker(t, dbConn, orgUc, permissionUc, node, auditUc)
	reg := &testRegistry{
		auth:          usecase.NewAuth("test-secret", stubPasswordHasher{}, userRepo, sqlite.NewAuthRepository(dbConn)).WithAudit(auditUc).WithMFA(mfaUc),
		mfa:           mfaUc,
		user:          usecase.NewUser(node, userRepo, stubPasswordHasher{}).WithAudit(auditUc),
		sshKey:        usecase.NewSSHKey(node, sqlite.NewSSHKeyRepository(dbConn)),
		common:        usecase.NewCommon(sqlite.NewOrgRepository(dbConn), sqlite.NewProjectRepository(dbConn)),
		permission:    permissionUc,
		org:           orgUc,
		orgInvitation: usecase.NewOrgInvitation(sqlite.NewOrgInvitationRepository(dbConn), orgUc, userRepo, node).WithOutbox(sqlite.NewEmailRepository(dbConn), "https://nipa.test"),
		group:         usecase.NewGroup(groupRepo, node, permissionUc, orgUc).WithAudit(auditUc),
		project:       projectUc,
		branch:        branchUc,
		tag:           tagUc,
		chunk:         chunkUc,
		mergeRequest:  mergeRequestUc,
		review:        reviewUc,
		check:         checkUc,
		fileLock:      fileLockUc,
		webhook:       usecase.NewWebhook(webhookRepo, permissionUc, userRepo, webhookDispatcher, node).WithAudit(auditUc),
		serviceToken: usecase.NewServiceToken(sqlite.NewServiceTokenRepository(dbConn), permissionUc, orgUc, userRepo,
			usecase.NewCommon(sqlite.NewOrgRepository(dbConn), sqlite.NewProjectRepository(dbConn)), node).WithAudit(auditUc).WithPause(maintSvc.Frozen),
		emailDelivery: usecase.NewEmailDelivery(sqlite.NewEmailRepository(dbConn), permissionUc),
		audit:         auditUc,
		maintenance:   maintUc,
		issueTracker:  issueTrackerUc,
	}

	seedPushTo := func(t *testing.T, branch, baseCommitID string, files map[string]string) *domain.PushResult {
		t.Helper()

		pushCtx := domain.ContextWithClaim(context.Background(), domain.Claims{UserID: snow.ID(userID), IsAdmin: true})
		pushFiles := make([]*domain.PushFile, 0, len(files))
		for path, content := range files {
			chunks, err := chunker.ChunkAll([]byte(content))
			require.NoError(t, err)
			hashes := make([]domain.Hash, 0, len(chunks))
			for _, c := range chunks {
				err := chunkUc.UploadForProject(pushCtx, snow.ID(1), c.Hash, c.Data)
				require.NoError(t, err)
				hashes = append(hashes, c.Hash)
			}
			pushFiles = append(pushFiles, &domain.PushFile{
				Path:        path,
				Mode:        0o644,
				SizeBytes:   int64(len(content)),
				FileHash:    treehash.FileHash(hashes),
				ChunkHashes: hashes,
			})
		}
		result, err := pusher.Push(pushCtx, snow.ID(1), branch, "", "seed", pushFiles, nil, "", baseCommitID)
		require.NoError(t, err)
		return result
	}
	seedBrowserFiles := func(t *testing.T, files map[string]string) *domain.PushResult {
		t.Helper()
		return seedPushTo(t, "main", "", files)
	}

	container := NewAPI(reg,
		WithAllowedOrigins([]string{"https://app.example.com"}),
		WithMaintenance(maintSvc),
		WithRoutes(func(ws *restful.WebService) {
			ws.Route(ws.GET("/ping").To(func(_ *restful.Request, resp *restful.Response) {
				resp.WriteHeader(http.StatusNoContent)
			}))
		}),
		WithPublicRoutes(func(ws *restful.WebService) {
			ws.Route(ws.GET("/ping-public").To(func(_ *restful.Request, resp *restful.Response) {
				resp.WriteHeader(http.StatusNoContent)
			}))
		}),
		WithWebService(func() *restful.WebService {
			ws := new(restful.WebService).Path("/api/webhooks/test")
			ws.Route(ws.POST("").To(func(_ *restful.Request, resp *restful.Response) {
				resp.WriteHeader(http.StatusAccepted)
			}))
			return ws
		}()),
	).SetupRoute()
	server := httptest.NewServer(container)
	t.Cleanup(server.Close)

	loginAs := func(t *testing.T, email string) (model.LoginResponse, *http.Cookie) {
		t.Helper()

		resp := doJSON(t, server.URL+"/api/v1/auth/login", `{"email":"`+email+`","password":"whatever"}`, nil, "")
		defer func() { _ = resp.Body.Close() }()
		require.Equal(t, http.StatusOK, resp.StatusCode)

		var loginResponse model.LoginResponse
		require.NoError(t, json.NewDecoder(resp.Body).Decode(&loginResponse))

		var refresh *http.Cookie
		for _, cookie := range resp.Cookies() {
			if cookie.Name == "nipa_refresh" {
				refresh = cookie
			}
		}
		require.NotNil(t, refresh)
		return loginResponse, refresh
	}
	login := func(t *testing.T) (model.LoginResponse, *http.Cookie) {
		t.Helper()
		return loginAs(t, "alice@example.com")
	}

	t.Run("login sets an httpOnly refresh cookie", func(t *testing.T) {
		loginResponse, refresh := login(t)

		require.Equal(t, "Bearer", loginResponse.TokenType)
		require.NotEmpty(t, loginResponse.AccessToken)
		require.Equal(t, 30*60, loginResponse.ExpiresIn)

		require.NotEmpty(t, refresh.Value)
		require.True(t, refresh.HttpOnly)
		require.True(t, refresh.Secure)
		require.Equal(t, http.SameSiteStrictMode, refresh.SameSite)
		require.Equal(t, "/api/v1/auth", refresh.Path)
		require.Greater(t, refresh.MaxAge, 0)

		parsed := parseLoginAccessToken(t, loginResponse.AccessToken, "test-secret")
		require.Equal(t, snow.ID(userID), parsed.UserID)
	})

	t.Run("mfa routes are wired", func(t *testing.T) {
		loginResponse, _ := login(t)

		resp := doGet(t, server.URL+"/api/v1/me/mfa", "")
		_ = resp.Body.Close()
		require.Equal(t, http.StatusUnauthorized, resp.StatusCode)

		resp = doGet(t, server.URL+"/api/v1/me/mfa", loginResponse.AccessToken)
		var status model.MFAStatusResponse
		require.NoError(t, json.NewDecoder(resp.Body).Decode(&status))
		_ = resp.Body.Close()
		require.Equal(t, http.StatusOK, resp.StatusCode)
		require.False(t, status.Available, "no MFA_ENCRYPTION_KEY in this server")

		resp = doMethod(t, http.MethodPost, server.URL+"/api/v1/me/mfa/totp", `{"password":"whatever"}`, loginResponse.AccessToken)
		_ = resp.Body.Close()
		require.Equal(t, http.StatusServiceUnavailable, resp.StatusCode)

		resp = doJSON(t, server.URL+"/api/v1/auth/mfa/verify", `{"challenge":"nope","code":"123456"}`, nil, "")
		_ = resp.Body.Close()
		require.Equal(t, http.StatusBadRequest, resp.StatusCode)
	})

	t.Run("cors grants only the configured origin", func(t *testing.T) {
		preflight := func(t *testing.T, path, origin string) *http.Response {
			t.Helper()
			req, err := http.NewRequest(http.MethodOptions, server.URL+path, nil)
			require.NoError(t, err)
			req.Header.Set("Origin", origin)
			req.Header.Set("Access-Control-Request-Method", "POST")
			req.Header.Set("Access-Control-Request-Headers", "Content-Type")
			resp, err := http.DefaultClient.Do(req)
			require.NoError(t, err)
			_ = resp.Body.Close()
			return resp
		}
		for _, path := range []string{"/api/v1/auth/login", "/api/v1/ping", "/api/chunks/o/p/h"} {
			resp := preflight(t, path, "https://app.example.com")
			require.Equal(t, http.StatusOK, resp.StatusCode, path)
			require.Equal(t, "https://app.example.com", resp.Header.Get("Access-Control-Allow-Origin"), path)
			require.Contains(t, resp.Header.Get("Access-Control-Allow-Methods"), "POST", path)

			resp = preflight(t, path, "https://evil.example.com")
			require.NotEqual(t, http.StatusOK, resp.StatusCode, path)
			require.Empty(t, resp.Header.Get("Access-Control-Allow-Origin"), path)
		}

		req, err := http.NewRequest(http.MethodGet, server.URL+"/api/v1/auth/ping-public", nil)
		require.NoError(t, err)
		req.Header.Set("Origin", "https://evil.example.com")
		resp, err := http.DefaultClient.Do(req)
		require.NoError(t, err)
		_ = resp.Body.Close()
		require.Empty(t, resp.Header.Get("Access-Control-Allow-Origin"))
	})

	t.Run("extension routes share the authenticated webservice", func(t *testing.T) {
		loginResponse, _ := login(t)

		resp := doGet(t, server.URL+"/api/v1/ping", loginResponse.AccessToken)
		defer func() { _ = resp.Body.Close() }()
		require.Equal(t, http.StatusNoContent, resp.StatusCode)

		unauthorized := doGet(t, server.URL+"/api/v1/ping", "")
		defer func() { _ = unauthorized.Body.Close() }()
		require.Equal(t, http.StatusUnauthorized, unauthorized.StatusCode)
	})

	t.Run("public extension routes skip authentication", func(t *testing.T) {
		resp := doGet(t, server.URL+"/api/v1/auth/ping-public", "")
		defer func() { _ = resp.Body.Close() }()
		require.Equal(t, http.StatusNoContent, resp.StatusCode)

		missing := doGet(t, server.URL+"/api/v1/auth/capabilities", "")
		defer func() { _ = missing.Body.Close() }()
		require.Equal(t, http.StatusNotFound, missing.StatusCode)
	})

	t.Run("extra webservices are served without authentication", func(t *testing.T) {
		resp := doJSON(t, server.URL+"/api/webhooks/test", `{}`, nil, "")
		defer func() { _ = resp.Body.Close() }()
		require.Equal(t, http.StatusAccepted, resp.StatusCode)
	})

	t.Run("refresh rotates the cookie", func(t *testing.T) {
		_, refresh := login(t)

		resp := doJSON(t, server.URL+"/api/v1/auth/refresh", `{}`, []*http.Cookie{refresh}, "")
		defer func() { _ = resp.Body.Close() }()
		require.Equal(t, http.StatusOK, resp.StatusCode)

		var refreshed model.LoginResponse
		require.NoError(t, json.NewDecoder(resp.Body).Decode(&refreshed))
		require.Equal(t, "Bearer", refreshed.TokenType)
		require.NotEmpty(t, refreshed.AccessToken)

		var rotated *http.Cookie
		for _, cookie := range resp.Cookies() {
			if cookie.Name == "nipa_refresh" {
				rotated = cookie
			}
		}
		require.NotNil(t, rotated)
		require.NotEmpty(t, rotated.Value)
		require.NotEqual(t, refresh.Value, rotated.Value)

		parsed := parseLoginAccessToken(t, refreshed.AccessToken, "test-secret")
		require.Equal(t, snow.ID(userID), parsed.UserID)
	})

	t.Run("refresh without a cookie is unauthorized", func(t *testing.T) {
		resp := doJSON(t, server.URL+"/api/v1/auth/refresh", `{}`, nil, "")
		defer func() { _ = resp.Body.Close() }()
		require.Equal(t, http.StatusUnauthorized, resp.StatusCode)

		var apiErr model.APIError
		require.NoError(t, json.NewDecoder(resp.Body).Decode(&apiErr))
		require.Equal(t, "refresh token required", apiErr.Error)
	})

	t.Run("logout revokes the refresh token and clears the cookie", func(t *testing.T) {
		_, refresh := login(t)

		resp := doJSON(t, server.URL+"/api/v1/auth/logout", `{}`, []*http.Cookie{refresh}, "")
		defer func() { _ = resp.Body.Close() }()
		require.Equal(t, http.StatusOK, resp.StatusCode)

		var cleared *http.Cookie
		for _, cookie := range resp.Cookies() {
			if cookie.Name == "nipa_refresh" {
				cleared = cookie
			}
		}
		require.NotNil(t, cleared)
		require.Equal(t, -1, cleared.MaxAge)

		replay := doJSON(t, server.URL+"/api/v1/auth/refresh", `{}`, []*http.Cookie{refresh}, "")
		defer func() { _ = replay.Body.Close() }()
		require.Equal(t, http.StatusNotFound, replay.StatusCode)
	})

	t.Run("stale refresh does not clobber a rotated cookie", func(t *testing.T) {
		_, first := login(t)

		rotatedResp := doJSON(t, server.URL+"/api/v1/auth/refresh", `{}`, []*http.Cookie{first}, "")
		defer func() { _ = rotatedResp.Body.Close() }()
		require.Equal(t, http.StatusOK, rotatedResp.StatusCode)

		var second *http.Cookie
		for _, cookie := range rotatedResp.Cookies() {
			if cookie.Name == "nipa_refresh" {
				second = cookie
			}
		}
		require.NotNil(t, second)

		staleResp := doJSON(t, server.URL+"/api/v1/auth/refresh", `{}`, []*http.Cookie{first}, "")
		defer func() { _ = staleResp.Body.Close() }()
		require.Equal(t, http.StatusNotFound, staleResp.StatusCode)
		for _, cookie := range staleResp.Cookies() {
			if cookie.Name == "nipa_refresh" {
				require.NotEqual(t, -1, cookie.MaxAge, "the losing tab must not clear the rotated cookie")
			}
		}

		okResp := doJSON(t, server.URL+"/api/v1/auth/refresh", `{}`, []*http.Cookie{second}, "")
		defer func() { _ = okResp.Body.Close() }()
		require.Equal(t, http.StatusOK, okResp.StatusCode)
	})

	t.Run("refresh and logout accept a request without content type", func(t *testing.T) {
		_, refresh := login(t)

		refreshed := doMethodCookies(t, http.MethodPost, server.URL+"/api/v1/auth/refresh", "", []*http.Cookie{refresh})
		require.Equal(t, http.StatusOK, refreshed.StatusCode)
		require.NoError(t, refreshed.Body.Close())

		var rotated *http.Cookie
		for _, cookie := range refreshed.Cookies() {
			if cookie.Name == "nipa_refresh" {
				rotated = cookie
			}
		}
		require.NotNil(t, rotated)

		loggedOut := doMethodCookies(t, http.MethodPost, server.URL+"/api/v1/auth/logout", "", []*http.Cookie{rotated})
		require.Equal(t, http.StatusOK, loggedOut.StatusCode)
		require.NoError(t, loggedOut.Body.Close())
	})

	t.Run("login unknown user", func(t *testing.T) {
		resp := doJSON(t, server.URL+"/api/v1/auth/login", `{"email":"ghost@example.com","password":"whatever"}`, nil, "")
		defer func() { _ = resp.Body.Close() }()

		require.Equal(t, http.StatusBadRequest, resp.StatusCode)
		var apiErr model.APIError
		require.NoError(t, json.NewDecoder(resp.Body).Decode(&apiErr))
		require.Equal(t, "invalid email or password", apiErr.Error)
	})

	t.Run("login invalid json", func(t *testing.T) {
		resp := doJSON(t, server.URL+"/api/v1/auth/login", `{"email":`, nil, "")
		defer func() { _ = resp.Body.Close() }()

		require.Equal(t, http.StatusBadRequest, resp.StatusCode)
		var apiErr model.APIError
		require.NoError(t, json.NewDecoder(resp.Body).Decode(&apiErr))
		require.Equal(t, "invalid request body", apiErr.Error)
	})

	t.Run("cross-origin writes are rejected", func(t *testing.T) {
		resp := doJSON(t, server.URL+"/api/v1/auth/login", `{"email":"alice@example.com","password":"whatever"}`, nil, "http://evil.example")
		defer func() { _ = resp.Body.Close() }()

		require.Equal(t, http.StatusForbidden, resp.StatusCode)
		var apiErr model.APIError
		require.NoError(t, json.NewDecoder(resp.Body).Decode(&apiErr))
		require.Equal(t, "cross-origin request rejected", apiErr.Error)
	})

	t.Run("same-origin writes are allowed", func(t *testing.T) {
		resp := doJSON(t, server.URL+"/api/v1/auth/login", `{"email":"alice@example.com","password":"whatever"}`, nil, server.URL)
		defer func() { _ = resp.Body.Close() }()

		require.Equal(t, http.StatusOK, resp.StatusCode)
	})

	t.Run("me returns the authenticated profile", func(t *testing.T) {
		loginResponse, _ := login(t)

		resp := doGet(t, server.URL+"/api/v1/me", loginResponse.AccessToken)
		defer func() { _ = resp.Body.Close() }()
		require.Equal(t, http.StatusOK, resp.StatusCode)

		var me model.UserResponse
		require.NoError(t, json.NewDecoder(resp.Body).Decode(&me))
		require.Equal(t, snow.ID(userID).Base36(), me.ID)
		require.Equal(t, "alice", me.Name)
		require.Equal(t, "alice@example.com", me.Email)
		require.True(t, me.IsAdmin)
	})

	t.Run("me requires a token", func(t *testing.T) {
		resp := doGet(t, server.URL+"/api/v1/me", "")
		defer func() { _ = resp.Body.Close() }()
		require.Equal(t, http.StatusUnauthorized, resp.StatusCode)
	})

	t.Run("me rejects an invalid token", func(t *testing.T) {
		resp := doGet(t, server.URL+"/api/v1/me", "not-a-token")
		defer func() { _ = resp.Body.Close() }()
		require.Equal(t, http.StatusUnauthorized, resp.StatusCode)
	})

	t.Run("project permissions for an admin", func(t *testing.T) {
		loginResponse, _ := login(t)

		resp := doGet(t, server.URL+"/api/v1/orgs/default/projects/default/permissions/me", loginResponse.AccessToken)
		defer func() { _ = resp.Body.Close() }()
		require.Equal(t, http.StatusOK, resp.StatusCode)

		var perms model.ProjectPermissionResponse
		require.NoError(t, json.NewDecoder(resp.Body).Decode(&perms))
		require.Equal(t, uint64(domain.PermissionAll), perms.ProjectPermission)
	})

	t.Run("project permissions reject unknown projects", func(t *testing.T) {
		loginResponse, _ := login(t)

		resp := doGet(t, server.URL+"/api/v1/orgs/default/projects/missing/permissions/me", loginResponse.AccessToken)
		defer func() { _ = resp.Body.Close() }()
		require.Equal(t, http.StatusNotFound, resp.StatusCode)
	})

	t.Run("project permissions require a token", func(t *testing.T) {
		resp := doGet(t, server.URL+"/api/v1/orgs/default/projects/default/permissions/me", "")
		defer func() { _ = resp.Body.Close() }()
		require.Equal(t, http.StatusUnauthorized, resp.StatusCode)
	})

	t.Run("organization membership and groups", func(t *testing.T) {
		aliceLogin, _ := login(t)
		superLogin, _ := loginAs(t, "nipa")
		aliceID := snow.ID(userID).Base36()
		base := server.URL + "/api/v1/orgs/default"

		orgs := decodeBody[[]model.OrgResponse](t, doGet(t, server.URL+"/api/v1/orgs", aliceLogin.AccessToken))
		require.Empty(t, orgs, "alice starts outside the organization")

		addAlice := doMethod(t, http.MethodPost, base+"/members",
			`{"user_id":"`+aliceID+`","role":"owner"}`, superLogin.AccessToken)
		require.Equal(t, http.StatusOK, addAlice.StatusCode)
		aliceMembership := decodeBody[model.OrgMemberResponse](t, addAlice)
		require.Equal(t, "owner", aliceMembership.Role)
		require.Equal(t, "alice@example.com", aliceMembership.Email)
		require.NotNil(t, aliceMembership.JoinedAt)

		orgs = decodeBody[[]model.OrgResponse](t, doGet(t, server.URL+"/api/v1/orgs", aliceLogin.AccessToken))
		require.Len(t, orgs, 1)
		require.Equal(t, "default", orgs[0].Slug)
		require.Equal(t, "owner", orgs[0].Role)

		createOrg := doMethod(t, http.MethodPost, server.URL+"/api/v1/orgs",
			`{"name":"Acme Corp"}`, aliceLogin.AccessToken)
		require.Equal(t, http.StatusOK, createOrg.StatusCode)
		acme := decodeBody[model.OrgResponse](t, createOrg)
		require.NotEmpty(t, acme.ID)
		require.Equal(t, "Acme Corp", acme.Name)
		require.Equal(t, "acme-corp", acme.Slug)
		require.Equal(t, "owner", acme.Role)

		duplicateOrg := doMethod(t, http.MethodPost, server.URL+"/api/v1/orgs",
			`{"name":"Acme","slug":"acme-corp"}`, aliceLogin.AccessToken)
		require.Equal(t, http.StatusConflict, duplicateOrg.StatusCode)
		_ = duplicateOrg.Body.Close()

		unauthenticatedOrg := doMethod(t, http.MethodPost, server.URL+"/api/v1/orgs",
			`{"name":"Anon"}`, "")
		require.Equal(t, http.StatusUnauthorized, unauthenticatedOrg.StatusCode)
		_ = unauthenticatedOrg.Body.Close()

		orgs = decodeBody[[]model.OrgResponse](t, doGet(t, server.URL+"/api/v1/orgs", aliceLogin.AccessToken))
		require.Len(t, orgs, 2)

		createBob := doMethod(t, http.MethodPost, server.URL+"/api/v1/users",
			`{"name":"bob","email":"bob@example.com","password":"password123"}`, aliceLogin.AccessToken)
		require.Equal(t, http.StatusOK, createBob.StatusCode)
		bob := decodeBody[model.UserResponse](t, createBob)
		require.False(t, bob.IsAdmin)

		duplicate := doMethod(t, http.MethodPost, server.URL+"/api/v1/users",
			`{"name":"bob2","email":"bob@example.com","password":"password123"}`, aliceLogin.AccessToken)
		require.Equal(t, http.StatusConflict, duplicate.StatusCode)
		_ = duplicate.Body.Close()

		addBob := doMethod(t, http.MethodPost, base+"/members",
			`{"email":"bob@example.com","role":"member"}`, superLogin.AccessToken)
		require.Equal(t, http.StatusOK, addBob.StatusCode)
		_ = addBob.Body.Close()

		members := decodeBody[[]model.OrgMemberResponse](t, doGet(t, base+"/members", aliceLogin.AccessToken))
		require.Len(t, members, 3, "seeded super admin, alice and bob")

		bobLogin, _ := loginAs(t, "bob@example.com")
		denied := doGet(t, base+"/members", bobLogin.AccessToken)
		require.Equal(t, http.StatusForbidden, denied.StatusCode)
		_ = denied.Body.Close()
		deniedUsers := doGet(t, server.URL+"/api/v1/users", bobLogin.AccessToken)
		require.Equal(t, http.StatusForbidden, deniedUsers.StatusCode)
		_ = deniedUsers.Body.Close()
		bobOrgs := decodeBody[[]model.OrgResponse](t, doGet(t, server.URL+"/api/v1/orgs", bobLogin.AccessToken))
		require.Len(t, bobOrgs, 1)
		require.Equal(t, "member", bobOrgs[0].Role)

		promote := doMethod(t, http.MethodPatch, base+"/members/"+bob.ID, `{"role":"owner"}`, aliceLogin.AccessToken)
		require.Equal(t, http.StatusOK, promote.StatusCode)
		_ = promote.Body.Close()
		ownerView := doGet(t, base+"/members", bobLogin.AccessToken)
		require.Equal(t, http.StatusOK, ownerView.StatusCode)
		_ = ownerView.Body.Close()
		demote := doMethod(t, http.MethodPatch, base+"/members/"+bob.ID, `{"role":"member"}`, aliceLogin.AccessToken)
		require.Equal(t, http.StatusOK, demote.StatusCode)
		_ = demote.Body.Close()

		createGroup := doMethod(t, http.MethodPost, base+"/groups",
			`{"name":"artists","description":"2d team"}`, aliceLogin.AccessToken)
		require.Equal(t, http.StatusOK, createGroup.StatusCode)
		group := decodeBody[model.GroupResponse](t, createGroup)
		require.Equal(t, "artists", group.Name)

		groups := decodeBody[[]model.GroupResponse](t, doGet(t, base+"/groups", aliceLogin.AccessToken))
		require.Len(t, groups, 1)
		require.Equal(t, int64(0), groups[0].MemberCount, "new group has no members yet")

		deniedGroups := doGet(t, base+"/groups", bobLogin.AccessToken)
		require.Equal(t, http.StatusForbidden, deniedGroups.StatusCode)
		_ = deniedGroups.Body.Close()

		addMember := doMethod(t, http.MethodPost, base+"/groups/"+group.ID+"/members",
			`{"user_id":"`+bob.ID+`"}`, aliceLogin.AccessToken)
		require.Equal(t, http.StatusOK, addMember.StatusCode)
		_ = addMember.Body.Close()

		groups = decodeBody[[]model.GroupResponse](t, doGet(t, base+"/groups", aliceLogin.AccessToken))
		require.Len(t, groups, 1)
		require.Equal(t, int64(1), groups[0].MemberCount, "list reports the resolved member count")
		require.Empty(t, groups[0].Members, "the list does not expand member details")

		detail := decodeBody[model.GroupResponse](t, doGet(t, base+"/groups/"+group.ID, aliceLogin.AccessToken))
		require.Equal(t, []string{bob.ID}, detail.MemberIDs)
		require.Equal(t, []model.GroupMemberResponse{
			{UserID: bob.ID, Name: "bob", Email: "bob@example.com"},
		}, detail.Members)
		require.Equal(t, int64(1), detail.MemberCount)

		removeMember := doMethod(t, http.MethodDelete, base+"/groups/"+group.ID+"/members/"+bob.ID, "", aliceLogin.AccessToken)
		require.Equal(t, http.StatusOK, removeMember.StatusCode)
		_ = removeMember.Body.Close()

		groups = decodeBody[[]model.GroupResponse](t, doGet(t, base+"/groups", aliceLogin.AccessToken))
		require.Len(t, groups, 1)
		require.Equal(t, int64(0), groups[0].MemberCount, "count drops back after removal")

		removeBob := doMethod(t, http.MethodDelete, base+"/members/"+bob.ID, "", aliceLogin.AccessToken)
		require.Equal(t, http.StatusOK, removeBob.StatusCode)
		_ = removeBob.Body.Close()
		bobOrgs = decodeBody[[]model.OrgResponse](t, doGet(t, server.URL+"/api/v1/orgs", bobLogin.AccessToken))
		require.Empty(t, bobOrgs)
	})

	t.Run("user administration", func(t *testing.T) {
		superLogin, _ := loginAs(t, "nipa")

		createCarol := doMethod(t, http.MethodPost, server.URL+"/api/v1/users",
			`{"name":"carol","email":"carol@example.com","password":"password123"}`, superLogin.AccessToken)
		require.Equal(t, http.StatusOK, createCarol.StatusCode)
		carol := decodeBody[model.UserResponse](t, createCarol)

		updateEmail := doMethod(t, http.MethodPatch, server.URL+"/api/v1/users/"+carol.ID,
			`{"email":"carol2@example.com"}`, superLogin.AccessToken)
		require.Equal(t, http.StatusOK, updateEmail.StatusCode)
		updated := decodeBody[model.UserResponse](t, updateEmail)
		require.Equal(t, "carol2@example.com", updated.Email)

		flags := doMethod(t, http.MethodPatch, server.URL+"/api/v1/users/"+carol.ID+"/admin",
			`{"is_admin":true,"is_super_admin":false}`, superLogin.AccessToken)
		require.Equal(t, http.StatusOK, flags.StatusCode)
		flagged := decodeBody[model.UserResponse](t, flags)
		require.True(t, flagged.IsAdmin)

		reset := doMethod(t, http.MethodPost, server.URL+"/api/v1/users/"+carol.ID+"/password",
			`{"password":"newpassword123"}`, superLogin.AccessToken)
		require.Equal(t, http.StatusOK, reset.StatusCode)
		_ = reset.Body.Close()

		selfDemote := doMethod(t, http.MethodPatch, server.URL+"/api/v1/users/1/admin",
			`{"is_admin":true,"is_super_admin":false}`, superLogin.AccessToken)
		require.Equal(t, http.StatusBadRequest, selfDemote.StatusCode)
		_ = selfDemote.Body.Close()

		selfDelete := doMethod(t, http.MethodDelete, server.URL+"/api/v1/users/1", "", superLogin.AccessToken)
		require.Equal(t, http.StatusBadRequest, selfDelete.StatusCode)
		_ = selfDelete.Body.Close()

		deactivate := doMethod(t, http.MethodDelete, server.URL+"/api/v1/users/"+carol.ID, "", superLogin.AccessToken)
		require.Equal(t, http.StatusOK, deactivate.StatusCode)
		_ = deactivate.Body.Close()

		users := decodeBody[[]model.UserResponse](t, doGet(t, server.URL+"/api/v1/users", superLogin.AccessToken))
		for _, user := range users {
			require.NotEqual(t, carol.ID, user.ID)
		}

		reactivate := doPostJSON(t, server.URL+"/api/v1/auth/login", `{"email":"alice@example.com","password":"whatever"}`)
		defer func() { _ = reactivate.Body.Close() }()
		require.Equal(t, http.StatusOK, reactivate.StatusCode)
	})

	t.Run("self profile and password", func(t *testing.T) {
		aliceLogin, _ := login(t)

		update := doMethod(t, http.MethodPatch, server.URL+"/api/v1/me",
			`{"name":"Alice Admin","photo_url":"https://example.com/a.png","notify_email":false}`, aliceLogin.AccessToken)
		require.Equal(t, http.StatusOK, update.StatusCode)
		profile := decodeBody[model.UserResponse](t, update)
		require.Equal(t, "Alice Admin", profile.Name)
		require.Equal(t, "https://example.com/a.png", profile.PhotoUrl)
		require.False(t, profile.NotifyEmail)

		me := decodeBody[model.UserResponse](t, doGet(t, server.URL+"/api/v1/me", aliceLogin.AccessToken))
		require.False(t, me.NotifyEmail)

		reenable := doMethod(t, http.MethodPatch, server.URL+"/api/v1/me",
			`{"name":"Alice Admin","notify_email":true}`, aliceLogin.AccessToken)
		require.Equal(t, http.StatusOK, reenable.StatusCode)
		require.True(t, decodeBody[model.UserResponse](t, reenable).NotifyEmail)

		short := doMethod(t, http.MethodPost, server.URL+"/api/v1/me/password",
			`{"old_password":"whatever","new_password":"short"}`, aliceLogin.AccessToken)
		require.Equal(t, http.StatusBadRequest, short.StatusCode)
		_ = short.Body.Close()

		change := doMethod(t, http.MethodPost, server.URL+"/api/v1/me/password",
			`{"old_password":"whatever","new_password":"longenough1"}`, aliceLogin.AccessToken)
		require.Equal(t, http.StatusOK, change.StatusCode)
		_ = change.Body.Close()
	})

	t.Run("session revocation", func(t *testing.T) {
		superLogin, _ := loginAs(t, "nipa")
		createDave := doMethod(t, http.MethodPost, server.URL+"/api/v1/users",
			`{"name":"dave","email":"dave@example.com","password":"password123"}`, superLogin.AccessToken)
		require.Equal(t, http.StatusOK, createDave.StatusCode)
		dave := decodeBody[model.UserResponse](t, createDave)
		promote := doMethod(t, http.MethodPatch, server.URL+"/api/v1/users/"+dave.ID+"/admin",
			`{"is_admin":true,"is_super_admin":false}`, superLogin.AccessToken)
		require.Equal(t, http.StatusOK, promote.StatusCode)
		_ = promote.Body.Close()

		status := func(token string) int {
			resp := doGet(t, server.URL+"/api/v1/me", token)
			_ = resp.Body.Close()
			return resp.StatusCode
		}

		daveLogin, _ := loginAs(t, "dave@example.com")
		require.Equal(t, http.StatusOK, status(daveLogin.AccessToken))
		demote := doMethod(t, http.MethodPatch, server.URL+"/api/v1/users/"+dave.ID+"/admin",
			`{"is_admin":false,"is_super_admin":false}`, superLogin.AccessToken)
		require.Equal(t, http.StatusOK, demote.StatusCode)
		_ = demote.Body.Close()
		require.Equal(t, http.StatusUnauthorized, status(daveLogin.AccessToken), "demotion revokes")

		daveLogin, _ = loginAs(t, "dave@example.com")
		reset := doMethod(t, http.MethodPost, server.URL+"/api/v1/users/"+dave.ID+"/password",
			`{"password":"newpassword123"}`, superLogin.AccessToken)
		require.Equal(t, http.StatusOK, reset.StatusCode)
		_ = reset.Body.Close()
		require.Equal(t, http.StatusUnauthorized, status(daveLogin.AccessToken), "admin password reset revokes")

		daveLogin, _ = loginAs(t, "dave@example.com")
		email := doMethod(t, http.MethodPatch, server.URL+"/api/v1/users/"+dave.ID,
			`{"email":"dave2@example.com"}`, superLogin.AccessToken)
		require.Equal(t, http.StatusOK, email.StatusCode)
		_ = email.Body.Close()
		require.Equal(t, http.StatusUnauthorized, status(daveLogin.AccessToken), "email change revokes")

		daveLogin, _ = loginAs(t, "dave2@example.com")
		change := doMethod(t, http.MethodPost, server.URL+"/api/v1/me/password",
			`{"old_password":"whatever","new_password":"longenough1"}`, daveLogin.AccessToken)
		require.Equal(t, http.StatusOK, change.StatusCode)
		var refreshed *http.Cookie
		for _, cookie := range change.Cookies() {
			if cookie.Name == "nipa_refresh" {
				refreshed = cookie
			}
		}
		fresh := decodeBody[model.LoginResponse](t, change)
		require.NotNil(t, refreshed)
		require.NotEmpty(t, refreshed.Value)
		require.Equal(t, http.StatusUnauthorized, status(daveLogin.AccessToken), "the old session is revoked")
		require.Equal(t, http.StatusOK, status(fresh.AccessToken), "the caller gets a fresh session")

		deactivate := doMethod(t, http.MethodDelete, server.URL+"/api/v1/users/"+dave.ID, "", superLogin.AccessToken)
		require.Equal(t, http.StatusOK, deactivate.StatusCode)
		_ = deactivate.Body.Close()
		require.Equal(t, http.StatusUnauthorized, status(fresh.AccessToken), "deactivation revokes")
	})

	t.Run("project lifecycle", func(t *testing.T) {
		aliceLogin, _ := login(t)
		bobLogin, _ := loginAs(t, "bob@example.com")
		base := server.URL + "/api/v1/orgs/default/projects"

		create := doMethod(t, http.MethodPost, base,
			`{"name":"My Game","description":"fun"}`, aliceLogin.AccessToken)
		require.Equal(t, http.StatusOK, create.StatusCode)
		project := decodeBody[model.ProjectResponse](t, create)
		require.Equal(t, "my-game", project.Slug)
		require.Equal(t, "My Game", project.Name)

		projects := decodeBody[[]model.ProjectResponse](t, doGet(t, base, aliceLogin.AccessToken))
		require.Len(t, projects, 2, "seeded default project plus my-game")

		hidden := doGet(t, base+"/my-game", bobLogin.AccessToken)
		require.Equal(t, http.StatusNotFound, hidden.StatusCode, "projects without read access look missing")
		_ = hidden.Body.Close()

		bobProjects := decodeBody[[]model.ProjectResponse](t, doGet(t, base, bobLogin.AccessToken))
		require.Empty(t, bobProjects)

		update := doMethod(t, http.MethodPatch, base+"/my-game",
			`{"name":"My Game 2","description":"v2"}`, aliceLogin.AccessToken)
		require.Equal(t, http.StatusOK, update.StatusCode)
		updated := decodeBody[model.ProjectResponse](t, update)
		require.Equal(t, "My Game 2", updated.Name)
		require.Equal(t, "my-game", updated.Slug)

		denied := doMethod(t, http.MethodPost, base, `{"name":"Nope"}`, bobLogin.AccessToken)
		require.Equal(t, http.StatusForbidden, denied.StatusCode)
		_ = denied.Body.Close()

		remove := doMethod(t, http.MethodDelete, base+"/my-game", "", aliceLogin.AccessToken)
		require.Equal(t, http.StatusOK, remove.StatusCode)
		_ = remove.Body.Close()

		gone := doGet(t, base+"/my-game", aliceLogin.AccessToken)
		require.Equal(t, http.StatusNotFound, gone.StatusCode)
		_ = gone.Body.Close()
	})

	t.Run("org owner has full project access", func(t *testing.T) {
		superLogin, _ := loginAs(t, "nipa")

		createDave := doMethod(t, http.MethodPost, server.URL+"/api/v1/users",
			`{"name":"dave","email":"dave@example.com","password":"password123"}`, superLogin.AccessToken)
		require.Equal(t, http.StatusOK, createDave.StatusCode)
		dave := decodeBody[model.UserResponse](t, createDave)
		require.False(t, dave.IsAdmin)
		daveLogin, _ := loginAs(t, "dave@example.com")

		createOrg := doMethod(t, http.MethodPost, server.URL+"/api/v1/orgs",
			`{"name":"Dave Studio","slug":"dave-studio"}`, daveLogin.AccessToken)
		require.Equal(t, http.StatusOK, createOrg.StatusCode)
		_ = createOrg.Body.Close()

		base := server.URL + "/api/v1/orgs/dave-studio/projects"
		create := doMethod(t, http.MethodPost, base, `{"name":"Game","slug":"game"}`, daveLogin.AccessToken)
		require.Equal(t, http.StatusOK, create.StatusCode)
		project := decodeBody[model.ProjectResponse](t, create)
		require.Equal(t, "game", project.Slug)

		got := doGet(t, base+"/game", daveLogin.AccessToken)
		require.Equal(t, http.StatusOK, got.StatusCode)
		_ = got.Body.Close()

		projects := decodeBody[[]model.ProjectResponse](t, doGet(t, base, daveLogin.AccessToken))
		require.Len(t, projects, 1)

		perms := decodeBody[model.ProjectPermissionResponse](t, doGet(t, base+"/game/permissions/me", daveLogin.AccessToken))
		require.Equal(t, uint64(domain.PermissionAll), perms.ProjectPermission)

		byID := doMethod(t, http.MethodPost, server.URL+"/api/v1/orgs/dave-studio/members",
			`{"user_id":"1","role":"member"}`, daveLogin.AccessToken)
		require.Equal(t, http.StatusBadRequest, byID.StatusCode, "owners cannot add by id")
		_ = byID.Body.Close()

		inviteBob := doMethod(t, http.MethodPost, server.URL+"/api/v1/orgs/dave-studio/members",
			`{"email":"bob@example.com","role":"member"}`, daveLogin.AccessToken)
		require.Equal(t, http.StatusAccepted, inviteBob.StatusCode)
		_ = inviteBob.Body.Close()

		bobLogin, _ := loginAs(t, "bob@example.com")
		mine := decodeBody[[]model.OrgInvitationResponse](t, doGet(t, server.URL+"/api/v1/me/invitations", bobLogin.AccessToken))
		require.NotEmpty(t, mine)
		var inviteID string
		for _, inv := range mine {
			if inv.OrgSlug == "dave-studio" {
				inviteID = inv.ID
			}
		}
		require.NotEmpty(t, inviteID)
		accept := doMethod(t, http.MethodPost, server.URL+"/api/v1/me/invitations/"+inviteID+"/accept", "{}", bobLogin.AccessToken)
		require.Equal(t, http.StatusOK, accept.StatusCode)
		_ = accept.Body.Close()

		hidden := doGet(t, base+"/game", bobLogin.AccessToken)
		require.Equal(t, http.StatusNotFound, hidden.StatusCode, "org members without rules stay denied")
		_ = hidden.Body.Close()
	})

	t.Run("org invitations", func(t *testing.T) {
		superLogin, _ := loginAs(t, "nipa")
		for _, u := range []string{"erin", "frank"} {
			created := doMethod(t, http.MethodPost, server.URL+"/api/v1/users",
				`{"name":"`+u+`","email":"`+u+`@example.com","password":"password123"}`, superLogin.AccessToken)
			require.Equal(t, http.StatusOK, created.StatusCode)
			_ = created.Body.Close()
		}
		erinLogin, _ := loginAs(t, "erin@example.com")
		frankLogin, _ := loginAs(t, "frank@example.com")
		orgBase := server.URL + "/api/v1/orgs/erin-studio"
		created := doMethod(t, http.MethodPost, server.URL+"/api/v1/orgs", `{"name":"Erin Studio","slug":"erin-studio"}`, erinLogin.AccessToken)
		require.Equal(t, http.StatusOK, created.StatusCode)
		_ = created.Body.Close()

		invite := func(email string) []byte {
			resp := doMethod(t, http.MethodPost, orgBase+"/invitations", `{"email":"`+email+`"}`, erinLogin.AccessToken)
			defer func() { _ = resp.Body.Close() }()
			require.Equal(t, http.StatusAccepted, resp.StatusCode)
			raw, err := io.ReadAll(resp.Body)
			require.NoError(t, err)
			return raw
		}
		known := invite("frank@example.com")
		unknown := invite("nobody@example.com")
		require.JSONEq(t, string(known), string(unknown), "same answer for known and unknown addresses")

		nonOwner := doMethod(t, http.MethodPost, orgBase+"/invitations", `{"email":"x@example.com"}`, frankLogin.AccessToken)
		require.Equal(t, http.StatusForbidden, nonOwner.StatusCode)
		_ = nonOwner.Body.Close()
		badEmail := doMethod(t, http.MethodPost, orgBase+"/invitations", `{"email":"nope"}`, erinLogin.AccessToken)
		require.Equal(t, http.StatusBadRequest, badEmail.StatusCode)
		_ = badEmail.Body.Close()
		listDenied := doGet(t, orgBase+"/invitations", frankLogin.AccessToken)
		require.Equal(t, http.StatusForbidden, listDenied.StatusCode)
		_ = listDenied.Body.Close()

		invs := decodeBody[[]model.OrgInvitationResponse](t, doGet(t, orgBase+"/invitations?status=pending", erinLogin.AccessToken))
		require.Len(t, invs, 2)
		var frankInv, nobodyInv model.OrgInvitationResponse
		for _, inv := range invs {
			if inv.Email == "frank@example.com" {
				frankInv = inv
			} else {
				nobodyInv = inv
			}
		}

		resend := doMethod(t, http.MethodPost, orgBase+"/invitations/"+nobodyInv.ID+"/resend", "{}", erinLogin.AccessToken)
		require.Equal(t, http.StatusAccepted, resend.StatusCode)
		_ = resend.Body.Close()
		revoke := doMethod(t, http.MethodDelete, orgBase+"/invitations/"+nobodyInv.ID, "", erinLogin.AccessToken)
		require.Equal(t, http.StatusOK, revoke.StatusCode)
		_ = revoke.Body.Close()
		again := doMethod(t, http.MethodDelete, orgBase+"/invitations/"+nobodyInv.ID, "", erinLogin.AccessToken)
		require.Equal(t, http.StatusConflict, again.StatusCode)
		_ = again.Body.Close()

		badToken := doGet(t, server.URL+"/api/v1/invitations/not-a-token", frankLogin.AccessToken)
		require.Equal(t, http.StatusNotFound, badToken.StatusCode)
		_ = badToken.Body.Close()
		wrongUser := doMethod(t, http.MethodPost, server.URL+"/api/v1/me/invitations/"+frankInv.ID+"/accept", "{}", erinLogin.AccessToken)
		require.Equal(t, http.StatusNotFound, wrongUser.StatusCode, "email mismatch looks like a missing invitation")
		_ = wrongUser.Body.Close()
		unauth := doMethod(t, http.MethodPost, server.URL+"/api/v1/me/invitations/"+frankInv.ID+"/accept", "{}", "")
		require.Equal(t, http.StatusUnauthorized, unauth.StatusCode)
		_ = unauth.Body.Close()

		decline := doMethod(t, http.MethodPost, server.URL+"/api/v1/me/invitations/"+frankInv.ID+"/decline", "{}", frankLogin.AccessToken)
		require.Equal(t, http.StatusOK, decline.StatusCode)
		_ = decline.Body.Close()
		declined := decodeBody[[]model.OrgInvitationResponse](t, doGet(t, orgBase+"/invitations?status=declined", erinLogin.AccessToken))
		require.Len(t, declined, 1)

		invite("frank@example.com")
		token := func(email string) string {
			var body []byte
			require.NoError(t, dbConn.QueryRow("SELECT body FROM email_deliveries WHERE email = ? AND event = 'org.invitation' ORDER BY id DESC LIMIT 1", email).Scan(&body))
			msg, err := mail.DecodeMessage(body)
			require.NoError(t, err)
			_, tok, ok := strings.Cut(msg.Text, "https://nipa.test/invitations/")
			require.True(t, ok)
			return strings.Fields(tok)[0]
		}
		tok := token("frank@example.com")
		preview := decodeBody[model.OrgInvitationResponse](t, doGet(t, server.URL+"/api/v1/invitations/"+tok, frankLogin.AccessToken))
		require.Equal(t, "erin-studio", preview.OrgSlug)
		require.Equal(t, "frank@example.com", preview.Email)
		stolen := doGet(t, server.URL+"/api/v1/invitations/"+tok, erinLogin.AccessToken)
		require.Equal(t, http.StatusNotFound, stolen.StatusCode, "a leaked token is useless to another account")
		_ = stolen.Body.Close()
		viaToken := doMethod(t, http.MethodPost, server.URL+"/api/v1/invitations/"+tok+"/decline", "{}", frankLogin.AccessToken)
		require.Equal(t, http.StatusOK, viaToken.StatusCode)
		_ = viaToken.Body.Close()
		replay := doMethod(t, http.MethodPost, server.URL+"/api/v1/invitations/"+tok+"/accept", "{}", frankLogin.AccessToken)
		require.Equal(t, http.StatusNotFound, replay.StatusCode, "a declined invitation cannot be accepted")
		_ = replay.Body.Close()

		invite("frank@example.com")
		tok = token("frank@example.com")
		byToken := doMethod(t, http.MethodPost, server.URL+"/api/v1/invitations/"+tok+"/accept", "{}", frankLogin.AccessToken)
		require.Equal(t, http.StatusOK, byToken.StatusCode)
		accepted := decodeBody[model.OrgInvitationResponse](t, byToken)
		require.Equal(t, "accepted", accepted.Status)
		invite("frank2@example.com")
		mine := decodeBody[[]model.OrgInvitationResponse](t, doGet(t, server.URL+"/api/v1/me/invitations", frankLogin.AccessToken))
		require.Empty(t, mine, "the accepted invitation is gone from the list")
		members := decodeBody[[]model.OrgMemberResponse](t, doGet(t, orgBase+"/members", erinLogin.AccessToken))
		require.Len(t, members, 2)

		for _, path := range []string{"/invitations/%21/resend", "/invitations/%21"} {
			method := http.MethodPost
			if path == "/invitations/%21" {
				method = http.MethodDelete
			}
			bad := doMethod(t, method, orgBase+path, "{}", erinLogin.AccessToken)
			require.Equal(t, http.StatusBadRequest, bad.StatusCode)
			_ = bad.Body.Close()
		}
		for _, action := range []string{"accept", "decline"} {
			bad := doMethod(t, http.MethodPost, server.URL+"/api/v1/me/invitations/%21/"+action, "{}", frankLogin.AccessToken)
			require.Equal(t, http.StatusBadRequest, bad.StatusCode)
			_ = bad.Body.Close()
		}
		members0 := orgBase + "/members"
		unknownEmail := doMethod(t, http.MethodPost, members0, `{"email":"ghost@example.com"}`, superLogin.AccessToken)
		require.Equal(t, http.StatusNotFound, unknownEmail.StatusCode)
		unknownEmailMsg := decodeBody[model.APIError](t, unknownEmail)
		unknownID := doMethod(t, http.MethodPost, members0, `{"user_id":"zzzzzz"}`, superLogin.AccessToken)
		require.Equal(t, http.StatusNotFound, unknownID.StatusCode)
		unknownIDMsg := decodeBody[model.APIError](t, unknownID)
		require.Equal(t, unknownEmailMsg, unknownIDMsg, "admins get one generic answer for every missing account")
		both := doMethod(t, http.MethodPost, members0, `{"user_id":"1","email":"a@b.co"}`, erinLogin.AccessToken)
		require.Equal(t, http.StatusBadRequest, both.StatusCode)
		_ = both.Body.Close()
		neither := doMethod(t, http.MethodPost, members0, `{}`, superLogin.AccessToken)
		require.Equal(t, http.StatusBadRequest, neither.StatusCode)
		_ = neither.Body.Close()
		badID := doMethod(t, http.MethodPost, members0, `{"user_id":"!"}`, superLogin.AccessToken)
		require.Equal(t, http.StatusBadRequest, badID.StatusCode)
		_ = badID.Body.Close()
		direct := doMethod(t, http.MethodPost, members0, `{"email":"alice@example.com","role":"owner"}`, superLogin.AccessToken)
		require.Equal(t, http.StatusOK, direct.StatusCode, "global admins still add directly")
		_ = direct.Body.Close()

		missingOrg := doMethod(t, http.MethodPost, server.URL+"/api/v1/orgs/missing/invitations", `{"email":"a@b.co"}`, erinLogin.AccessToken)
		require.Equal(t, http.StatusNotFound, missingOrg.StatusCode)
		_ = missingOrg.Body.Close()

		alreadyMember := doMethod(t, http.MethodPost, orgBase+"/invitations", `{"email":"frank@example.com"}`, erinLogin.AccessToken)
		require.Equal(t, http.StatusConflict, alreadyMember.StatusCode)
		_ = alreadyMember.Body.Close()
		notMember := doMethod(t, http.MethodPatch, orgBase+"/members/1", `{"role":"owner"}`, erinLogin.AccessToken)
		require.Equal(t, http.StatusNotFound, notMember.StatusCode, "a role update never adds a user")
		_ = notMember.Body.Close()
	})

	t.Run("repository browser", func(t *testing.T) {
		seed := seedBrowserFiles(t, map[string]string{
			"public/a.txt":   "hello",
			"secret/key.bin": "top secret",
		})
		aliceLogin, _ := login(t)
		base := server.URL + "/api/v1/orgs/default/projects/default"

		tree := decodeBody[model.TreeResponse](t, doGet(t, base+"/tree?rev=main", aliceLogin.AccessToken))
		require.Len(t, tree.Entries, 2)

		subtree := decodeBody[model.TreeResponse](t, doGet(t, base+"/tree?rev=main&path=public", aliceLogin.AccessToken))
		require.Len(t, subtree.Entries, 1)
		require.Equal(t, "public/a.txt", subtree.Entries[0].Path)

		blob := doGet(t, base+"/blob?rev=main&path=public/a.txt", aliceLogin.AccessToken)
		require.Equal(t, http.StatusOK, blob.StatusCode)
		raw, err := io.ReadAll(blob.Body)
		_ = blob.Body.Close()
		require.NoError(t, err)
		require.Equal(t, "hello", string(raw))

		commits := decodeBody[[]model.CommitResponse](t, doGet(t, base+"/commits?branch=main", aliceLogin.AccessToken))
		require.Len(t, commits, 1)
		require.Equal(t, seed.CommitID.Base36(), commits[0].ID)
		require.Equal(t, "seed", commits[0].Message)

		commitDiff := decodeBody[model.CommitDiffResponse](t,
			doGet(t, base+"/commits/"+seed.CommitID.Base36()+"/diff", aliceLogin.AccessToken))
		require.Len(t, commitDiff.Files, 2)
		require.NotEmpty(t, commitDiff.Files[0].Patch)

		branches := decodeBody[[]model.BranchResponse](t, doGet(t, base+"/branches", aliceLogin.AccessToken))
		require.Len(t, branches, 1)
		require.Equal(t, "main", branches[0].Name)
		require.True(t, branches[0].IsDefault)

		reader, err := userRepo.Create(context.Background(), domain.User{
			ID: node.Generate(), Name: "reader", Email: "reader@example.com", Password: "hashed-password",
		})
		require.NoError(t, err)
		projectID := snow.ID(1)
		_, err = pbacRepo.CreateRule(context.Background(), domain.PBACRule{
			UserID: &reader.ID, OrgID: 1, ProjectID: &projectID,
			PathPrefix: "public", Permission: domain.PermissionRead,
		})
		require.NoError(t, err)

		readerLogin, _ := loginAs(t, "reader@example.com")
		readerTree := decodeBody[model.TreeResponse](t, doGet(t, base+"/tree?rev=main", readerLogin.AccessToken))
		require.Len(t, readerTree.Entries, 1)
		require.Equal(t, "public", readerTree.Entries[0].Path)

		hidden := doGet(t, base+"/blob?rev=main&path=secret/key.bin", readerLogin.AccessToken)
		require.Equal(t, http.StatusNotFound, hidden.StatusCode)
		_ = hidden.Body.Close()
	})

	t.Run("branch management", func(t *testing.T) {
		aliceLogin, _ := login(t)
		bobLogin, _ := loginAs(t, "bob@example.com")
		base := server.URL + "/api/v1/orgs/default/projects/default/branches"

		create := doMethod(t, http.MethodPost, base, `{"name":"feature","from":"main"}`, aliceLogin.AccessToken)
		require.Equal(t, http.StatusOK, create.StatusCode)
		feature := decodeBody[model.BranchResponse](t, create)
		require.Equal(t, "feature", feature.Name)

		rename := doMethod(t, http.MethodPatch, base+"/feature", `{"name":"renamed"}`, aliceLogin.AccessToken)
		require.Equal(t, http.StatusOK, rename.StatusCode)
		renamed := decodeBody[model.BranchResponse](t, rename)
		require.Equal(t, "renamed", renamed.Name)

		protect := doMethod(t, http.MethodPut, base+"/renamed/protection", `{"protected":true,"dismiss_stale_approvals":false}`, aliceLogin.AccessToken)
		require.Equal(t, http.StatusOK, protect.StatusCode)
		protected := decodeBody[model.BranchResponse](t, protect)
		require.True(t, protected.IsProtected)
		require.False(t, protected.DismissStaleApprovals)

		denied := doMethod(t, http.MethodPost, base, `{"name":"nope"}`, bobLogin.AccessToken)
		require.Equal(t, http.StatusForbidden, denied.StatusCode)
		_ = denied.Body.Close()

		makeDefault := doMethod(t, http.MethodPost, base+"/renamed/default", "", aliceLogin.AccessToken)
		require.Equal(t, http.StatusOK, makeDefault.StatusCode)
		require.True(t, decodeBody[model.BranchResponse](t, makeDefault).IsDefault)

		blocked := doMethod(t, http.MethodDelete, base+"/renamed", "", aliceLogin.AccessToken)
		require.Equal(t, http.StatusConflict, blocked.StatusCode)
		_ = blocked.Body.Close()

		restore := doMethod(t, http.MethodPost, base+"/main/default", "", aliceLogin.AccessToken)
		require.Equal(t, http.StatusOK, restore.StatusCode)
		_ = restore.Body.Close()

		stillProtected := doMethod(t, http.MethodDelete, base+"/renamed", "", aliceLogin.AccessToken)
		require.Equal(t, http.StatusConflict, stillProtected.StatusCode)
		_ = stillProtected.Body.Close()

		unprotect := doMethod(t, http.MethodPut, base+"/renamed/protection", `{"protected":false}`, aliceLogin.AccessToken)
		require.Equal(t, http.StatusOK, unprotect.StatusCode)
		require.False(t, decodeBody[model.BranchResponse](t, unprotect).IsProtected)

		remove := doMethod(t, http.MethodDelete, base+"/renamed", "", aliceLogin.AccessToken)
		require.Equal(t, http.StatusOK, remove.StatusCode)
		_ = remove.Body.Close()

		branches := decodeBody[[]model.BranchResponse](t, doGet(t, base, aliceLogin.AccessToken))
		require.Len(t, branches, 1)
		require.Equal(t, "main", branches[0].Name)
	})

	t.Run("tags", func(t *testing.T) {
		aliceLogin, _ := login(t)
		bobLogin, _ := loginAs(t, "bob@example.com")
		projectBase := server.URL + "/api/v1/orgs/default/projects/default"
		base := projectBase + "/tags"

		branches := decodeBody[[]model.BranchResponse](t, doGet(t, projectBase+"/branches", aliceLogin.AccessToken))
		var mainHead string
		for _, branch := range branches {
			if branch.Name == "main" {
				mainHead = branch.CommitID
			}
		}
		require.NotEmpty(t, mainHead)

		create := doMethod(t, http.MethodPost, base, `{"name":"v1.0.0","from":"main","message":"first release"}`, aliceLogin.AccessToken)
		require.Equal(t, http.StatusOK, create.StatusCode)
		tag := decodeBody[model.TagResponse](t, create)
		require.Equal(t, "v1.0.0", tag.Name)
		require.Equal(t, mainHead, tag.CommitID)
		require.Equal(t, "first release", tag.Message)
		require.NotEmpty(t, tag.ID)

		fromCommit := doMethod(t, http.MethodPost, base, `{"name":"v1.0.1","from":"`+mainHead+`"}`, aliceLogin.AccessToken)
		require.Equal(t, http.StatusOK, fromCommit.StatusCode)
		require.Equal(t, mainHead, decodeBody[model.TagResponse](t, fromCommit).CommitID)

		got := decodeBody[model.TagResponse](t, doGet(t, base+"/v1.0.0", aliceLogin.AccessToken))
		require.Equal(t, tag.ID, got.ID)
		require.Equal(t, "v1.0.0", got.Name)

		tags := decodeBody[[]model.TagResponse](t, doGet(t, base, aliceLogin.AccessToken))
		require.Len(t, tags, 2)

		badCursor := doGet(t, base+"?last_id="+tag.ID, aliceLogin.AccessToken)
		require.Equal(t, http.StatusBadRequest, badCursor.StatusCode)
		_ = badCursor.Body.Close()

		duplicate := doMethod(t, http.MethodPost, base, `{"name":"v1.0.0","from":"main"}`, aliceLogin.AccessToken)
		require.Equal(t, http.StatusConflict, duplicate.StatusCode)
		_ = duplicate.Body.Close()

		denied := doMethod(t, http.MethodPost, base, `{"name":"v2.0.0","from":"main"}`, bobLogin.AccessToken)
		require.Equal(t, http.StatusForbidden, denied.StatusCode)
		_ = denied.Body.Close()

		remove := doMethod(t, http.MethodDelete, base+"/v1.0.0", "", aliceLogin.AccessToken)
		require.Equal(t, http.StatusOK, remove.StatusCode)
		_ = remove.Body.Close()

		gone := doGet(t, base+"/v1.0.0", aliceLogin.AccessToken)
		require.Equal(t, http.StatusNotFound, gone.StatusCode)
		_ = gone.Body.Close()

		remaining := decodeBody[[]model.TagResponse](t, doGet(t, base, aliceLogin.AccessToken))
		require.Len(t, remaining, 1)
		require.Equal(t, "v1.0.1", remaining[0].Name)
	})

	t.Run("merge requests", func(t *testing.T) {
		aliceLogin, _ := login(t)
		base := server.URL + "/api/v1/orgs/default/projects/default"

		createBranch := doMethod(t, http.MethodPost, base+"/branches", `{"name":"feature","from":"main"}`, aliceLogin.AccessToken)
		require.Equal(t, http.StatusOK, createBranch.StatusCode)
		_ = createBranch.Body.Close()

		branches := decodeBody[[]model.BranchResponse](t, doGet(t, base+"/branches", aliceLogin.AccessToken))
		var mainHead string
		for _, branch := range branches {
			if branch.Name == "main" {
				mainHead = branch.CommitID
			}
		}
		require.NotEmpty(t, mainHead)
		featurePush := seedPushTo(t, "feature", mainHead, map[string]string{"feature.txt": "feature"})

		createMR := doMethod(t, http.MethodPost, base+"/merge-requests",
			`{"title":"Add feature","description":"body","source_branch":"feature","target_branch":"main"}`,
			aliceLogin.AccessToken)
		require.Equal(t, http.StatusOK, createMR.StatusCode)
		mr := decodeBody[model.MergeRequestResponse](t, createMR)
		require.Equal(t, "open", mr.Status)

		mrURL := base + "/merge-requests/" + strconv.FormatInt(mr.Number, 10)
		detail := decodeBody[model.MergeRequestResponse](t, doGet(t, mrURL, aliceLogin.AccessToken))
		require.NotNil(t, detail.Mergeability)
		require.Equal(t, domain.MergeabilityMergeable, detail.Mergeability.Status)

		updated := decodeBody[model.MergeRequestResponse](t,
			doMethod(t, http.MethodPatch, mrURL, `{"title":"Add feature v2","description":"updated"}`, aliceLogin.AccessToken))
		require.Equal(t, "Add feature v2", updated.Title)
		require.Equal(t, "updated", updated.Description)

		drafted := decodeBody[model.MergeRequestResponse](t,
			doMethod(t, http.MethodPatch, mrURL, `{"draft":true}`, aliceLogin.AccessToken))
		require.True(t, drafted.Draft)

		draftBlocked := doMethod(t, http.MethodPost, mrURL+"/merge", `{}`, aliceLogin.AccessToken)
		require.Equal(t, http.StatusConflict, draftBlocked.StatusCode)
		_ = draftBlocked.Body.Close()

		drafts := decodeBody[model.MergeRequestListResponse](t, doGet(t, base+"/merge-requests?draft=true", aliceLogin.AccessToken))
		require.Len(t, drafts.MergeRequests, 1)
		require.True(t, drafts.MergeRequests[0].Draft)

		ready := decodeBody[model.MergeRequestResponse](t,
			doMethod(t, http.MethodPatch, mrURL, `{"draft":false}`, aliceLogin.AccessToken))
		require.False(t, ready.Draft)

		diff := decodeBody[model.MergeRequestDiffResponse](t, doGet(t, mrURL+"/diff", aliceLogin.AccessToken))
		require.Len(t, diff.Files, 1)
		require.Equal(t, "feature.txt", diff.Files[0].Path)

		commits := decodeBody[[]model.CommitResponse](t, doGet(t, mrURL+"/commits", aliceLogin.AccessToken))
		require.Len(t, commits, 1, "only the source-side commit belongs to the request")
		require.Equal(t, featurePush.CommitID.Base36(), commits[0].ID)
		require.Equal(t, "seed", commits[0].Message)
		require.Equal(t, "Alice Admin", commits[0].AuthorName)

		merge := doMethod(t, http.MethodPost, mrURL+"/merge", `{}`, aliceLogin.AccessToken)
		require.Equal(t, http.StatusOK, merge.StatusCode)
		merged := decodeBody[model.MergeRequestResponse](t, merge)
		require.Equal(t, domain.MergeRequestMerged, merged.Status)
		require.Equal(t, featurePush.CommitID.Base36(), merged.MergeCommitID)

		again := doMethod(t, http.MethodPost, mrURL+"/merge", `{}`, aliceLogin.AccessToken)
		require.Equal(t, http.StatusConflict, again.StatusCode)
		_ = again.Body.Close()

		// Diverged: lagging branch created before the merge, then main advances.
		createBranch = doMethod(t, http.MethodPost, base+"/branches", `{"name":"lagging","from":"feature"}`, aliceLogin.AccessToken)
		require.Equal(t, http.StatusOK, createBranch.StatusCode)
		_ = createBranch.Body.Close()
		seedPushTo(t, "lagging", featurePush.CommitID.Base36(), map[string]string{"lagging.txt": "lag"})
		seedPushTo(t, "main", featurePush.CommitID.Base36(), map[string]string{"after.txt": "after"})

		createMR = doMethod(t, http.MethodPost, base+"/merge-requests",
			`{"title":"Lagging","source_branch":"lagging","target_branch":"main"}`, aliceLogin.AccessToken)
		require.Equal(t, http.StatusOK, createMR.StatusCode)
		lagging := decodeBody[model.MergeRequestResponse](t, createMR)

		laggingURL := base + "/merge-requests/" + strconv.FormatInt(lagging.Number, 10)
		check := decodeBody[*model.MergeabilityResponse](t, doGet(t, laggingURL+"/check", aliceLogin.AccessToken))
		require.Equal(t, domain.MergeabilityBehind, check.Status)

		blocked := doMethod(t, http.MethodPost, laggingURL+"/merge", `{}`, aliceLogin.AccessToken)
		require.Equal(t, http.StatusConflict, blocked.StatusCode)
		_ = blocked.Body.Close()

		closed := decodeBody[model.MergeRequestResponse](t,
			doMethod(t, http.MethodPost, laggingURL+"/close", "", aliceLogin.AccessToken))
		require.Equal(t, domain.MergeRequestClosed, closed.Status)
		reopened := decodeBody[model.MergeRequestResponse](t,
			doMethod(t, http.MethodPost, laggingURL+"/reopen", "", aliceLogin.AccessToken))
		require.Equal(t, "open", reopened.Status)

		list := decodeBody[model.MergeRequestListResponse](t, doGet(t, base+"/merge-requests?status=merged", aliceLogin.AccessToken))
		require.Len(t, list.MergeRequests, 1)

		// pagination: the newest number is the keyset cursor
		firstPage := decodeBody[model.MergeRequestListResponse](t, doGet(t, base+"/merge-requests?limit=1", aliceLogin.AccessToken))
		require.Len(t, firstPage.MergeRequests, 1)
		require.Equal(t, lagging.Number, firstPage.MergeRequests[0].Number)
		require.Equal(t, strconv.FormatInt(lagging.Number, 10), firstPage.NextCursor)
		secondPage := decodeBody[model.MergeRequestListResponse](t,
			doGet(t, base+"/merge-requests?limit=1&after="+firstPage.NextCursor, aliceLogin.AccessToken))
		require.Len(t, secondPage.MergeRequests, 1)
		require.Equal(t, mr.Number, secondPage.MergeRequests[0].Number)

		// filters narrow the page
		byAuthor := decodeBody[model.MergeRequestListResponse](t, doGet(t, base+"/merge-requests?author="+mr.CreatedBy, aliceLogin.AccessToken))
		require.Len(t, byAuthor.MergeRequests, 2)
		bySource := decodeBody[model.MergeRequestListResponse](t, doGet(t, base+"/merge-requests?source=lagging", aliceLogin.AccessToken))
		require.Len(t, bySource.MergeRequests, 1)
		require.Equal(t, lagging.Number, bySource.MergeRequests[0].Number)
		byTarget := decodeBody[model.MergeRequestListResponse](t, doGet(t, base+"/merge-requests?target=ghost", aliceLogin.AccessToken))
		require.Empty(t, byTarget.MergeRequests)

		badAfter := doMethod(t, http.MethodGet, base+"/merge-requests?after=nope", "", aliceLogin.AccessToken)
		require.Equal(t, http.StatusBadRequest, badAfter.StatusCode)
		_ = badAfter.Body.Close()

		badAuthor := doMethod(t, http.MethodGet, base+"/merge-requests?author=!!", "", aliceLogin.AccessToken)
		require.Equal(t, http.StatusBadRequest, badAuthor.StatusCode)
		_ = badAuthor.Body.Close()

		// a non-positive limit falls back to the default page size
		zeroLimit := decodeBody[model.MergeRequestListResponse](t, doGet(t, base+"/merge-requests?limit=0", aliceLogin.AccessToken))
		require.Len(t, zeroLimit.MergeRequests, 2)

		// Protected targets can only be moved by merging a merge request.
		createBranch = doMethod(t, http.MethodPost, base+"/branches", `{"name":"protected-fix","from":"main"}`, aliceLogin.AccessToken)
		require.Equal(t, http.StatusOK, createBranch.StatusCode)
		_ = createBranch.Body.Close()
		branches = decodeBody[[]model.BranchResponse](t, doGet(t, base+"/branches", aliceLogin.AccessToken))
		var currentMain string
		for _, branch := range branches {
			if branch.Name == "main" {
				currentMain = branch.CommitID
			}
		}
		require.NotEmpty(t, currentMain)
		seedPushTo(t, "protected-fix", currentMain, map[string]string{"fix.txt": "fix"})

		protect := doMethod(t, http.MethodPut, base+"/branches/main/protection", `{"protected":true}`, aliceLogin.AccessToken)
		require.Equal(t, http.StatusOK, protect.StatusCode)
		_ = protect.Body.Close()

		createMR = doMethod(t, http.MethodPost, base+"/merge-requests",
			`{"title":"Fix","source_branch":"protected-fix","target_branch":"main"}`, aliceLogin.AccessToken)
		require.Equal(t, http.StatusOK, createMR.StatusCode)
		fixMR := decodeBody[model.MergeRequestResponse](t, createMR)

		merge = doMethod(t, http.MethodPost, base+"/merge-requests/"+strconv.FormatInt(fixMR.Number, 10)+"/merge", "", aliceLogin.AccessToken)
		require.Equal(t, http.StatusOK, merge.StatusCode)
		require.Equal(t, domain.MergeRequestMerged, decodeBody[model.MergeRequestResponse](t, merge).Status)

		unprotect := doMethod(t, http.MethodPut, base+"/branches/main/protection", `{"protected":false}`, aliceLogin.AccessToken)
		require.Equal(t, http.StatusOK, unprotect.StatusCode)
		_ = unprotect.Body.Close()
	})

	t.Run("project ACL admin", func(t *testing.T) {
		aliceLogin, _ := login(t)
		base := server.URL + "/api/v1/orgs/default/projects/default/permissions"

		createViewer := doMethod(t, http.MethodPost, server.URL+"/api/v1/users",
			`{"name":"viewer","email":"acl-viewer@example.com","password":"password123"}`, aliceLogin.AccessToken)
		require.Equal(t, http.StatusOK, createViewer.StatusCode)
		viewer := decodeBody[model.UserResponse](t, createViewer)
		viewerLogin, _ := loginAs(t, "acl-viewer@example.com")

		createUser := doMethod(t, http.MethodPost, server.URL+"/api/v1/users",
			`{"name":"grantee","email":"grantee@example.com","password":"password123"}`, aliceLogin.AccessToken)
		require.Equal(t, http.StatusOK, createUser.StatusCode)
		grantee := decodeBody[model.UserResponse](t, createUser)
		_ = viewer
		t.Logf("grantee id=%q email=%q", grantee.ID, grantee.Email)

		createRule := doMethod(t, http.MethodPost, base+"/rules",
			`{"user_id":"`+grantee.ID+`","path_prefix":"public","permission":1}`, aliceLogin.AccessToken)
		require.Equal(t, http.StatusOK, createRule.StatusCode)
		rule := decodeBody[model.PBACRuleResponse](t, createRule)
		require.NotZero(t, rule.ID)

		rules := decodeBody[[]model.PBACRuleResponse](t, doGet(t, base+"/rules", aliceLogin.AccessToken))
		require.Len(t, rules, 2, "reader rule from the repository browser plus the grantee rule")
		var granteeRule *model.PBACRuleResponse
		for i := range rules {
			if rules[i].ID == rule.ID {
				granteeRule = &rules[i]
			}
		}
		require.NotNil(t, granteeRule)
		require.Equal(t, grantee.ID, granteeRule.UserID)
		require.Equal(t, "grantee", granteeRule.UserName)
		require.Equal(t, "grantee@example.com", granteeRule.UserEmail)

		granteeLogin, _ := loginAs(t, "grantee@example.com")
		info := decodeBody[model.ProjectPermissionResponse](t, doGet(t, base+"/me", granteeLogin.AccessToken))
		require.Equal(t, uint64(1), info.ProjectPermission)
		require.Len(t, info.Rules, 1)

		denied := doMethod(t, http.MethodPost, base+"/rules", `{"user_id":"1","permission":1}`, viewerLogin.AccessToken)
		require.Equal(t, http.StatusForbidden, denied.StatusCode)
		_ = denied.Body.Close()

		badRule := doMethod(t, http.MethodPost, base+"/rules", `{"user_id":"1","permission":1048576}`, aliceLogin.AccessToken)
		require.Equal(t, http.StatusBadRequest, badRule.StatusCode)
		_ = badRule.Body.Close()

		badDefault := doMethod(t, http.MethodPut, base+"/defaults", `{"path_prefix":"docs","permission":1048576}`, aliceLogin.AccessToken)
		require.Equal(t, http.StatusBadRequest, badDefault.StatusCode)
		_ = badDefault.Body.Close()

		setDefault := doMethod(t, http.MethodPut, base+"/defaults", `{"path_prefix":"docs","permission":1}`, aliceLogin.AccessToken)
		require.Equal(t, http.StatusOK, setDefault.StatusCode)
		_ = setDefault.Body.Close()

		defaults := decodeBody[[]model.PermissionEntry](t, doGet(t, base+"/defaults", aliceLogin.AccessToken))
		require.Len(t, defaults, 1)

		removeDefault := doMethod(t, http.MethodDelete, base+"/defaults?path=docs", "", aliceLogin.AccessToken)
		require.Equal(t, http.StatusOK, removeDefault.StatusCode)
		_ = removeDefault.Body.Close()

		removeRule := doMethod(t, http.MethodDelete, base+"/rules/"+strconv.FormatInt(rule.ID, 10), "", aliceLogin.AccessToken)
		require.Equal(t, http.StatusOK, removeRule.StatusCode)
		_ = removeRule.Body.Close()

		rules = decodeBody[[]model.PBACRuleResponse](t, doGet(t, base+"/rules", aliceLogin.AccessToken))
		require.Len(t, rules, 1)
	})

	t.Run("webhooks admin", func(t *testing.T) {
		aliceLogin, _ := login(t)
		base := server.URL + "/api/v1/orgs/default/projects/default/webhooks"

		created := doMethod(t, http.MethodPost, base,
			`{"name":"ci","url":"https://example.com/hook","events":["push","mr.merged"],"path_prefix":"assets"}`,
			aliceLogin.AccessToken)
		require.Equal(t, http.StatusOK, created.StatusCode)
		webhook := decodeBody[model.WebhookResponse](t, created)
		require.NotEmpty(t, webhook.ID)
		require.Equal(t, "ci", webhook.Name)
		require.Equal(t, []string{domain.WebhookEventMRMerged, domain.WebhookEventPush}, webhook.Events)
		require.Equal(t, "assets", webhook.PathPrefix)
		require.True(t, webhook.IsActive)
		require.Len(t, webhook.Secret, 64)

		list := decodeBody[[]model.WebhookResponse](t, doGet(t, base, aliceLogin.AccessToken))
		require.Len(t, list, 1)
		require.Empty(t, list[0].Secret, "list never exposes the secret")

		updated := doMethod(t, http.MethodPatch, base+"/"+webhook.ID, `{"is_active":false}`, aliceLogin.AccessToken)
		require.Equal(t, http.StatusOK, updated.StatusCode)
		updatedWebhook := decodeBody[model.WebhookResponse](t, updated)
		require.False(t, updatedWebhook.IsActive)
		require.Equal(t, webhook.URL, updatedWebhook.URL)

		rotated := doMethod(t, http.MethodPost, base+"/"+webhook.ID+"/rotate-secret", `{}`, aliceLogin.AccessToken)
		require.Equal(t, http.StatusOK, rotated.StatusCode)
		rotatedWebhook := decodeBody[model.WebhookResponse](t, rotated)
		require.Len(t, rotatedWebhook.Secret, 64)
		require.NotEqual(t, webhook.Secret, rotatedWebhook.Secret)

		badURL := doMethod(t, http.MethodPost, base, `{"url":"not-a-url","events":["push"]}`, aliceLogin.AccessToken)
		require.Equal(t, http.StatusBadRequest, badURL.StatusCode)
		_ = badURL.Body.Close()

		testDelivery := doMethod(t, http.MethodPost, base+"/"+webhook.ID+"/test", `{}`, aliceLogin.AccessToken)
		require.Equal(t, http.StatusOK, testDelivery.StatusCode)
		delivery := decodeBody[model.WebhookDeliveryResponse](t, testDelivery)
		require.NotEmpty(t, delivery.ID)
		require.Equal(t, domain.WebhookEventPing, delivery.EventType)
		require.Equal(t, domain.WebhookDeliveryPending, delivery.State)

		deliveries := decodeBody[[]model.WebhookDeliveryResponse](t, doGet(t, base+"/"+webhook.ID+"/deliveries", aliceLogin.AccessToken))
		require.Len(t, deliveries, 1)
		require.Equal(t, delivery.ID, deliveries[0].ID)

		redeliver := doMethod(t, http.MethodPost, base+"/"+webhook.ID+"/deliveries/"+delivery.ID+"/redeliver", `{}`, aliceLogin.AccessToken)
		require.Equal(t, http.StatusOK, redeliver.StatusCode)
		require.Equal(t, delivery.ID, decodeBody[model.WebhookDeliveryResponse](t, redeliver).ID)

		badLimit := doGet(t, base+"/"+webhook.ID+"/deliveries?limit=nope", aliceLogin.AccessToken)
		require.Equal(t, http.StatusBadRequest, badLimit.StatusCode)
		_ = badLimit.Body.Close()

		deleted := doMethod(t, http.MethodDelete, base+"/"+webhook.ID, "", aliceLogin.AccessToken)
		require.Equal(t, http.StatusOK, deleted.StatusCode)
		_ = deleted.Body.Close()

		missing := doMethod(t, http.MethodGet, base+"/"+webhook.ID, "", aliceLogin.AccessToken)
		require.Equal(t, http.StatusNotFound, missing.StatusCode)
		_ = missing.Body.Close()
	})

	t.Run("email deliveries admin", func(t *testing.T) {
		aliceLogin, _ := login(t)
		base := server.URL + "/api/v1/orgs/default/projects/default/emails/deliveries"

		emailRepo := sqlite.NewEmailRepository(dbConn)
		now := time.Now()
		require.NoError(t, emailRepo.Enqueue(context.Background(), []*domain.EmailDelivery{
			{ID: 9001, Event: "mr.merged", ProjectID: 1, UserID: 1, Email: "dev@example.com", Subject: "merged", Body: []byte("{}"), State: domain.EmailDeliveryDelivered, NextAttemptAt: &now},
			{ID: 9002, Event: "mr.comment_created", ProjectID: 1, UserID: 1, Email: "dev@example.com", Subject: "comment", Body: []byte("{}"), State: domain.EmailDeliveryFailed, NextAttemptAt: &now},
			{ID: 9003, Event: "mr.created", ProjectID: 1, UserID: 1, Email: "dev@example.com", Subject: "created", Body: []byte("{}"), State: domain.EmailDeliveryPending, NextAttemptAt: &now},
		}))
		require.NoError(t, emailRepo.MarkDelivered(context.Background(), 9001, now))
		require.NoError(t, emailRepo.MarkFailed(context.Background(), 9002, "smtp down"))

		list := decodeBody[model.EmailDeliveryListResponse](t, doGet(t, base, aliceLogin.AccessToken))
		require.Len(t, list.Deliveries, 3)
		require.Equal(t, snow.ID(9003).Base36(), list.Deliveries[0].ID, "newest first")
		require.Equal(t, "mr.created", list.Deliveries[0].Event)
		require.Equal(t, "dev@example.com", list.Deliveries[0].Email)
		require.Empty(t, list.NextCursor)

		failed := decodeBody[model.EmailDeliveryListResponse](t, doGet(t, base+"?state=failed", aliceLogin.AccessToken))
		require.Len(t, failed.Deliveries, 1)
		require.Equal(t, snow.ID(9002).Base36(), failed.Deliveries[0].ID)
		require.Equal(t, "smtp down", failed.Deliveries[0].LastError)

		firstPage := decodeBody[model.EmailDeliveryListResponse](t, doGet(t, base+"?limit=1", aliceLogin.AccessToken))
		require.Len(t, firstPage.Deliveries, 1)
		require.Equal(t, snow.ID(9003).Base36(), firstPage.NextCursor)
		secondPage := decodeBody[model.EmailDeliveryListResponse](t,
			doGet(t, base+"?limit=1&after="+firstPage.NextCursor, aliceLogin.AccessToken))
		require.Len(t, secondPage.Deliveries, 1)
		require.Equal(t, snow.ID(9002).Base36(), secondPage.Deliveries[0].ID)

		redelivered := decodeBody[model.EmailDeliveryResponse](t,
			doMethod(t, http.MethodPost, base+"/"+snow.ID(9002).Base36()+"/redeliver", "{}", aliceLogin.AccessToken))
		require.Equal(t, "pending", redelivered.State)
		require.Zero(t, redelivered.Attempts)
		require.Empty(t, redelivered.LastError)
		require.Nil(t, redelivered.DeliveredAt)

		deliveredRedeliver := decodeBody[model.EmailDeliveryResponse](t,
			doMethod(t, http.MethodPost, base+"/"+snow.ID(9001).Base36()+"/redeliver", "{}", aliceLogin.AccessToken))
		require.Equal(t, "pending", deliveredRedeliver.State)
		require.Nil(t, deliveredRedeliver.DeliveredAt, "redelivery clears the delivered marker")

		pending := doMethod(t, http.MethodPost, base+"/"+snow.ID(9003).Base36()+"/redeliver", "{}", aliceLogin.AccessToken)
		require.Equal(t, http.StatusConflict, pending.StatusCode)
		_ = pending.Body.Close()

		invalidState := doGet(t, base+"?state=bogus", aliceLogin.AccessToken)
		require.Equal(t, http.StatusBadRequest, invalidState.StatusCode)
		_ = invalidState.Body.Close()

		invalidAfter := doGet(t, base+"?after=!!!", aliceLogin.AccessToken)
		require.Equal(t, http.StatusBadRequest, invalidAfter.StatusCode)
		_ = invalidAfter.Body.Close()

		invalidLimit := doGet(t, base+"?limit=abc", aliceLogin.AccessToken)
		require.Equal(t, http.StatusBadRequest, invalidLimit.StatusCode)
		_ = invalidLimit.Body.Close()

		missing := doMethod(t, http.MethodPost, base+"/1/redeliver", "{}", aliceLogin.AccessToken)
		require.Equal(t, http.StatusNotFound, missing.StatusCode)
		_ = missing.Body.Close()

		badID := doMethod(t, http.MethodPost, base+"/!!!/redeliver", "{}", aliceLogin.AccessToken)
		require.Equal(t, http.StatusBadRequest, badID.StatusCode)
		_ = badID.Body.Close()

		unknownProject := doGet(t, server.URL+"/api/v1/orgs/default/projects/missing/emails/deliveries", aliceLogin.AccessToken)
		require.Equal(t, http.StatusNotFound, unknownProject.StatusCode)
		_ = unknownProject.Body.Close()

		superLogin, _ := loginAs(t, "nipa")
		createdOutsider := doMethod(t, http.MethodPost, server.URL+"/api/v1/users",
			`{"name":"outsider","email":"outsider@example.com","password":"password123"}`, superLogin.AccessToken)
		require.Equal(t, http.StatusOK, createdOutsider.StatusCode)
		_ = createdOutsider.Body.Close()
		outsiderLogin, _ := loginAs(t, "outsider@example.com")
		forbidden := doGet(t, base, outsiderLogin.AccessToken)
		require.Equal(t, http.StatusForbidden, forbidden.StatusCode)
		_ = forbidden.Body.Close()
	})

	t.Run("webhook delivery", func(t *testing.T) {
		aliceLogin, _ := login(t)
		base := server.URL + "/api/v1/orgs/default/projects/default"

		type received struct {
			event     string
			body      []byte
			signature string
		}
		requests := make(chan received, 10)
		receiver := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			body, _ := io.ReadAll(r.Body)
			requests <- received{
				event:     r.Header.Get(webhook.EventHeader),
				body:      body,
				signature: r.Header.Get(webhook.SignatureHeader),
			}
			w.WriteHeader(http.StatusOK)
		}))
		t.Cleanup(receiver.Close)

		created := doMethod(t, http.MethodPost, base+"/webhooks",
			`{"name":"ci","url":"`+receiver.URL+`","events":["push","branch.created","mr.synchronized"]}`, aliceLogin.AccessToken)
		require.Equal(t, http.StatusOK, created.StatusCode)
		hook := decodeBody[model.WebhookResponse](t, created)
		t.Cleanup(func() {
			resp := doMethod(t, http.MethodDelete, base+"/webhooks/"+hook.ID, "", aliceLogin.AccessToken)
			_ = resp.Body.Close()
		})

		branches := decodeBody[[]model.BranchResponse](t, doGet(t, base+"/branches", aliceLogin.AccessToken))
		var mainHead string
		for _, branch := range branches {
			if branch.Name == "main" {
				mainHead = branch.CommitID
			}
		}
		require.NotEmpty(t, mainHead)
		seedPushTo(t, "main", mainHead, map[string]string{"hook/note.txt": "hello"})

		createBranch := doMethod(t, http.MethodPost, base+"/branches", `{"name":"hook-branch","from":"main"}`, aliceLogin.AccessToken)
		require.Equal(t, http.StatusOK, createBranch.StatusCode)
		_ = createBranch.Body.Close()

		var inbox []received
		waitForEvent := func(event string) received {
			t.Helper()
			timeout := time.After(5 * time.Second)
			for {
				for _, delivery := range inbox {
					if delivery.event == event {
						return delivery
					}
				}
				select {
				case delivery := <-requests:
					inbox = append(inbox, delivery)
				case <-timeout:
					t.Fatalf("timed out waiting for %q delivery, got %v", event, inbox)
				}
			}
		}
		pushDelivery := waitForEvent(domain.WebhookEventPush)
		branchDelivery := waitForEvent(domain.WebhookEventBranchCreated)

		require.NotEmpty(t, pushDelivery.event)
		require.True(t, webhook.Verify(hook.Secret, pushDelivery.body, pushDelivery.signature))
		var pushPayload webhook.PushPayload
		require.NoError(t, json.Unmarshal(pushDelivery.body, &pushPayload))
		require.Equal(t, hook.ID, pushPayload.WebhookID)
		require.Equal(t, "default", pushPayload.Organization.Slug)
		require.Equal(t, "default", pushPayload.Project.Slug)
		require.Len(t, pushPayload.Changes, 1)
		require.Equal(t, "main", pushPayload.Changes[0].Branch)
		require.NotEmpty(t, pushPayload.Changes[0].After)
		require.Contains(t, pushPayload.Changes[0].Files, webhook.PushFile{
			Path: "hook/note.txt", Operation: webhook.PushFileAdded, SizeBytes: 5,
		})

		require.NotEmpty(t, branchDelivery.event)
		require.True(t, webhook.Verify(hook.Secret, branchDelivery.body, branchDelivery.signature))
		var branchPayload webhook.BranchPayload
		require.NoError(t, json.Unmarshal(branchDelivery.body, &branchPayload))
		require.Equal(t, "hook-branch", branchPayload.Branch.Name)
		require.NotEmpty(t, branchPayload.Branch.CommitID)

		// a push to an open merge request's source branch synchronizes it
		createMR := doMethod(t, http.MethodPost, base+"/merge-requests",
			`{"title":"Sync","source_branch":"hook-branch","target_branch":"main"}`, aliceLogin.AccessToken)
		require.Equal(t, http.StatusOK, createMR.StatusCode)
		mergeRequest := decodeBody[model.MergeRequestResponse](t, createMR)

		branches = decodeBody[[]model.BranchResponse](t, doGet(t, base+"/branches", aliceLogin.AccessToken))
		var syncHead string
		for _, branch := range branches {
			if branch.Name == "hook-branch" {
				syncHead = branch.CommitID
			}
		}
		require.NotEmpty(t, syncHead)
		seedPushTo(t, "hook-branch", syncHead, map[string]string{"hook/sync.txt": "sync"})
		syncDelivery := waitForEvent(domain.WebhookEventMRSynchronized)
		require.NotEmpty(t, syncDelivery.event, "expected an mr.synchronized delivery, got %v", inbox)
		require.True(t, webhook.Verify(hook.Secret, syncDelivery.body, syncDelivery.signature))
		var syncPayload webhook.MergeRequestPayload
		require.NoError(t, json.Unmarshal(syncDelivery.body, &syncPayload))
		require.Equal(t, hook.ID, syncPayload.WebhookID)
		require.Equal(t, mergeRequest.Number, syncPayload.MergeRequest.Number)
		require.Equal(t, "hook-branch", syncPayload.MergeRequest.SourceBranch)
		require.Equal(t, domain.MergeRequestOpen, syncPayload.MergeRequest.State)

		listed := decodeBody[[]model.WebhookDeliveryResponse](t, doGet(t, base+"/webhooks/"+hook.ID+"/deliveries", aliceLogin.AccessToken))
		require.Len(t, listed, 4)
	})

	t.Run("merge request reviews", func(t *testing.T) {
		aliceLogin, _ := login(t)
		base := server.URL + "/api/v1/orgs/default/projects/default"

		// a second user with project write access, so someone else can review
		createReviewer := doMethod(t, http.MethodPost, server.URL+"/api/v1/users",
			`{"name":"rev","email":"mr-reviewer@example.com","password":"password123"}`, aliceLogin.AccessToken)
		require.Equal(t, http.StatusOK, createReviewer.StatusCode)
		reviewer := decodeBody[model.UserResponse](t, createReviewer)
		reviewerLogin, _ := loginAs(t, "mr-reviewer@example.com")
		grant := doMethod(t, http.MethodPost, base+"/permissions/rules",
			`{"user_id":"`+reviewer.ID+`","path_prefix":"","permission":`+
				strconv.FormatUint(uint64(domain.PermissionRead|domain.PermissionWrite), 10)+`}`,
			aliceLogin.AccessToken)
		require.Equal(t, http.StatusOK, grant.StatusCode)
		_ = grant.Body.Close()

		branches := decodeBody[[]model.BranchResponse](t, doGet(t, base+"/branches", aliceLogin.AccessToken))
		var mainHead string
		for _, branch := range branches {
			if branch.Name == "main" {
				mainHead = branch.CommitID
			}
		}
		createBranch := doMethod(t, http.MethodPost, base+"/branches", `{"name":"reviewed","from":"main"}`, aliceLogin.AccessToken)
		require.Equal(t, http.StatusOK, createBranch.StatusCode)
		_ = createBranch.Body.Close()
		head := seedPushTo(t, "reviewed", mainHead, map[string]string{"code.txt": "one\ntwo\nthree\n"})

		createMR := doMethod(t, http.MethodPost, base+"/merge-requests",
			`{"title":"Reviewed change","source_branch":"reviewed","target_branch":"main"}`, aliceLogin.AccessToken)
		require.Equal(t, http.StatusOK, createMR.StatusCode)
		mr := decodeBody[model.MergeRequestResponse](t, createMR)
		mrURL := base + "/merge-requests/" + strconv.FormatInt(mr.Number, 10)
		require.Nil(t, mr.Review, "a fresh merge request has no live review decision")

		// requesting a review
		requestReview := doMethod(t, http.MethodPost, mrURL+"/review-requests",
			`{"user_id":"`+reviewer.ID+`"}`, aliceLogin.AccessToken)
		require.Equal(t, http.StatusOK, requestReview.StatusCode)
		pending := decodeBody[model.ReviewRequestResponse](t, requestReview)
		require.Equal(t, reviewer.ID, pending.Reviewer.UserID)

		state := decodeBody[model.ReviewStateResponse](t, doGet(t, mrURL+"/review-state", aliceLogin.AccessToken))
		require.Equal(t, []string{reviewer.ID}, state.OutstandingReviewers)
		require.Zero(t, state.Approvals)

		// the author cannot approve their own change
		selfApprove := doMethod(t, http.MethodPost, mrURL+"/reviews", `{"state":"approved","body":"self"}`, aliceLogin.AccessToken)
		require.Equal(t, http.StatusBadRequest, selfApprove.StatusCode)
		_ = selfApprove.Body.Close()

		// a decision with an inline comment and a top-level comment
		submit := doMethod(t, http.MethodPost, mrURL+"/reviews",
			`{"state":"changes_requested","body":"please fix","comments":[`+
				`{"file_path":"code.txt","new_line":2,"body":"rename this"},`+
				`{"body":"overall"}]}`, reviewerLogin.AccessToken)
		require.Equal(t, http.StatusOK, submit.StatusCode)
		review := decodeBody[model.ReviewResponse](t, submit)
		require.Equal(t, "changes_requested", review.State)
		require.False(t, review.Stale)
		require.Equal(t, head.CommitID.Base36(), review.HeadCommitID)

		state = decodeBody[model.ReviewStateResponse](t, doGet(t, mrURL+"/review-state", aliceLogin.AccessToken))
		require.Equal(t, 1, state.ChangesRequested)
		require.Empty(t, state.OutstandingReviewers, "reviewing answers the request")
		require.Empty(t, decodeBody[[]model.ReviewRequestResponse](t, doGet(t, mrURL+"/review-requests", aliceLogin.AccessToken)))

		threads := decodeBody[[]model.ThreadResponse](t, doGet(t, mrURL+"/threads", aliceLogin.AccessToken))
		require.Len(t, threads, 2)
		byPath := map[string]model.ThreadResponse{}
		for _, thread := range threads {
			byPath[thread.FilePath] = thread
			require.Len(t, thread.Comments, 1)
			require.Equal(t, "right", thread.Side)
			require.False(t, thread.Outdated)
		}
		inline := byPath["code.txt"]
		require.Equal(t, 2, *inline.NewLine)
		require.Equal(t, "rename this", inline.Comments[0].Body)
		require.Equal(t, reviewer.ID, inline.Comments[0].User.UserID)
		require.NotEmpty(t, byPath[""].CreatedBy.UserID)

		// replying, resolving and reopening a thread
		reply := doMethod(t, http.MethodPost, mrURL+"/threads/"+inline.ID+"/comments",
			`{"body":"done, renamed"}`, reviewerLogin.AccessToken)
		require.Equal(t, http.StatusOK, reply.StatusCode)
		require.Equal(t, "done, renamed", decodeBody[model.CommentResponse](t, reply).Body)

		resolve := doMethod(t, http.MethodPost, mrURL+"/threads/"+inline.ID+"/resolve",
			`{"resolved":true}`, aliceLogin.AccessToken)
		require.Equal(t, http.StatusOK, resolve.StatusCode)
		require.True(t, decodeBody[model.ThreadResponse](t, resolve).Resolved)

		unresolved := decodeBody[[]model.ThreadResponse](t, doGet(t, mrURL+"/threads?resolved=false", aliceLogin.AccessToken))
		require.Len(t, unresolved, 1)
		require.Equal(t, byPath[""].ID, unresolved[0].ID)

		// a comment anchored to a line the diff does not show is rejected
		badAnchor := doMethod(t, http.MethodPost, mrURL+"/threads",
			`{"file_path":"code.txt","new_line":99,"body":"nowhere"}`, reviewerLogin.AccessToken)
		require.Equal(t, http.StatusBadRequest, badAnchor.StatusCode)
		_ = badAnchor.Body.Close()

		// a new push to the source branch makes the decision stale
		seedPushTo(t, "reviewed", head.CommitID.Base36(), map[string]string{"code.txt": "one\nTWO\nthree\n"})

		reviews := decodeBody[[]model.ReviewResponse](t, doGet(t, mrURL+"/reviews", aliceLogin.AccessToken))
		require.Len(t, reviews, 1)
		require.True(t, reviews[0].Stale)
		require.NotNil(t, reviews[0].DismissedAt)
		require.Equal(t, domain.MergeRequestDismissedNewCommits, reviews[0].DismissedReason)

		state = decodeBody[model.ReviewStateResponse](t, doGet(t, mrURL+"/review-state", aliceLogin.AccessToken))
		require.Zero(t, state.ChangesRequested, "a dismissed decision stops counting")
		require.Zero(t, state.DismissedApprovals, "only dismissed approvals are reported")

		// the outdated comment thread is flagged but kept
		threads = decodeBody[[]model.ThreadResponse](t, doGet(t, mrURL+"/threads", aliceLogin.AccessToken))
		require.Len(t, threads, 2)
		require.True(t, byPath["code.txt"].ID == threads[0].ID || byPath["code.txt"].ID == threads[1].ID)
		outdated := 0
		for _, thread := range threads {
			if thread.Outdated {
				outdated++
			}
		}
		require.Equal(t, 1, outdated)

		// the timeline records the request, the review and the pushes
		timeline := decodeBody[[]model.TimelineItemResponse](t, doGet(t, mrURL+"/timeline", aliceLogin.AccessToken))
		kinds := make([]string, 0, len(timeline))
		for _, item := range timeline {
			kinds = append(kinds, item.Kind)
			if item.Kind == domain.MergeRequestEventReviewRequested {
				require.NotNil(t, item.Subject)
				require.Equal(t, reviewer.ID, item.Subject.UserID)
			}
		}
		require.Equal(t, []string{
			domain.MergeRequestEventOpened,
			domain.MergeRequestEventReviewRequested,
			domain.MergeRequestEventReviewSubmitted,
			domain.MergeRequestEventPushed,
		}, kinds)

		// re-reviewing for the new head re-approves, the reviewer may withdraw
		reReview := doMethod(t, http.MethodPost, mrURL+"/reviews",
			`{"state":"approved","body":"looks good now"}`, reviewerLogin.AccessToken)
		require.Equal(t, http.StatusOK, reReview.StatusCode)
		approval := decodeBody[model.ReviewResponse](t, reReview)
		require.Equal(t, "approved", approval.State)
		require.False(t, approval.Stale)

		state = decodeBody[model.ReviewStateResponse](t, doGet(t, mrURL+"/review-state", aliceLogin.AccessToken))
		require.Equal(t, 1, state.Approvals)

		// the merge request list carries the review summary of every request
		// that still has a live decision
		list := decodeBody[model.MergeRequestListResponse](t, doGet(t, base+"/merge-requests", aliceLogin.AccessToken))
		var listed *model.MergeRequestResponse
		for i := range list.MergeRequests {
			if list.MergeRequests[i].Number == mr.Number {
				listed = &list.MergeRequests[i]
			}
		}
		require.NotNil(t, listed)
		require.NotNil(t, listed.Review)
		require.Equal(t, 1, listed.Review.Approvals)

		// write access is not enough to withdraw somebody else's review
		createPeer := doMethod(t, http.MethodPost, server.URL+"/api/v1/users",
			`{"name":"peer","email":"mr-peer@example.com","password":"password123"}`, aliceLogin.AccessToken)
		require.Equal(t, http.StatusOK, createPeer.StatusCode)
		peer := decodeBody[model.UserResponse](t, createPeer)
		peerLogin, _ := loginAs(t, "mr-peer@example.com")
		peerGrant := doMethod(t, http.MethodPost, base+"/permissions/rules",
			`{"user_id":"`+peer.ID+`","path_prefix":"","permission":`+
				strconv.FormatUint(uint64(domain.PermissionRead|domain.PermissionWrite), 10)+`}`,
			aliceLogin.AccessToken)
		require.Equal(t, http.StatusOK, peerGrant.StatusCode)
		_ = peerGrant.Body.Close()

		notYours := doMethod(t, http.MethodDelete, mrURL+"/reviews/"+approval.ID, "", peerLogin.AccessToken)
		require.Equal(t, http.StatusForbidden, notYours.StatusCode)
		_ = notYours.Body.Close()

		withdraw := doMethod(t, http.MethodDelete, mrURL+"/reviews/"+approval.ID, "", reviewerLogin.AccessToken)
		require.Equal(t, http.StatusOK, withdraw.StatusCode)
		_ = withdraw.Body.Close()
		state = decodeBody[model.ReviewStateResponse](t, doGet(t, mrURL+"/review-state", aliceLogin.AccessToken))
		require.Zero(t, state.Approvals)

		// the merge request author can dismiss a review instead of deleting it,
		// which keeps it in the history
		again := doMethod(t, http.MethodPost, mrURL+"/reviews",
			`{"state":"approved","body":"still fine"}`, reviewerLogin.AccessToken)
		require.Equal(t, http.StatusOK, again.StatusCode)
		last := decodeBody[model.ReviewResponse](t, again)

		dismiss := doMethod(t, http.MethodPost, mrURL+"/reviews/"+last.ID+"/dismiss", `{}`, aliceLogin.AccessToken)
		require.Equal(t, http.StatusOK, dismiss.StatusCode)
		require.Equal(t, "manual", decodeBody[model.ReviewResponse](t, dismiss).DismissedReason)
		state = decodeBody[model.ReviewStateResponse](t, doGet(t, mrURL+"/review-state", aliceLogin.AccessToken))
		require.Zero(t, state.Approvals)
		require.Equal(t, 1, state.DismissedApprovals)

		// handler error paths: unknown merge request, unparsable ids
		missing := base + "/merge-requests/424242"
		for _, tc := range []struct {
			method string
			url    string
			body   string
			want   int
		}{
			{http.MethodGet, missing + "/reviews", "", http.StatusNotFound},
			{http.MethodPost, missing + "/reviews", `{"state":"commented","body":"x"}`, http.StatusNotFound},
			{http.MethodGet, missing + "/review-state", "", http.StatusNotFound},
			{http.MethodGet, missing + "/threads", "", http.StatusNotFound},
			{http.MethodPost, missing + "/threads", `{"body":"x"}`, http.StatusNotFound},
			{http.MethodGet, missing + "/review-requests", "", http.StatusNotFound},
			{http.MethodPost, missing + "/review-requests", `{"user_id":"1"}`, http.StatusNotFound},
			{http.MethodDelete, missing + "/review-requests", `{"user_id":"1"}`, http.StatusNotFound},
			{http.MethodGet, missing + "/timeline", "", http.StatusNotFound},
			{http.MethodGet, missing + "/commits", "", http.StatusNotFound},
			{http.MethodDelete, mrURL + "/reviews/not-base36", "", http.StatusBadRequest},
			{http.MethodPost, mrURL + "/reviews/not-base36/dismiss", "", http.StatusBadRequest},
			{http.MethodPost, mrURL + "/threads/not-base36/comments", `{"body":"x"}`, http.StatusBadRequest},
			{http.MethodPatch, mrURL + "/threads/not-base36/comments/not-base36", `{"body":"x"}`, http.StatusBadRequest},
			{http.MethodDelete, mrURL + "/threads/not-base36/comments/not-base36", "", http.StatusBadRequest},
			{http.MethodPost, mrURL + "/threads/not-base36/resolve", `{"resolved":true}`, http.StatusBadRequest},
			{http.MethodDelete, mrURL + "/threads/not-base36", "", http.StatusBadRequest},
		} {
			resp := doMethod(t, tc.method, tc.url, tc.body, aliceLogin.AccessToken)
			require.Equal(t, tc.want, resp.StatusCode, "%s %s", tc.method, tc.url)
			_ = resp.Body.Close()
		}

		unauthenticated := doMethod(t, http.MethodGet, mrURL+"/reviews", "", "")
		require.Equal(t, http.StatusUnauthorized, unauthenticated.StatusCode)
		_ = unauthenticated.Body.Close()
	})

	t.Run("merge request approval gate", func(t *testing.T) {
		aliceLogin, _ := login(t)
		base := server.URL + "/api/v1/orgs/default/projects/default"

		createReviewer := doMethod(t, http.MethodPost, server.URL+"/api/v1/users",
			`{"name":"gate","email":"mr-gate@example.com","password":"password123"}`, aliceLogin.AccessToken)
		require.Equal(t, http.StatusOK, createReviewer.StatusCode)
		reviewer := decodeBody[model.UserResponse](t, createReviewer)
		reviewerLogin, _ := loginAs(t, "mr-gate@example.com")
		grant := doMethod(t, http.MethodPost, base+"/permissions/rules",
			`{"user_id":"`+reviewer.ID+`","path_prefix":"","permission":`+
				strconv.FormatUint(uint64(domain.PermissionRead|domain.PermissionWrite), 10)+`}`,
			aliceLogin.AccessToken)
		require.Equal(t, http.StatusOK, grant.StatusCode)
		_ = grant.Body.Close()

		branches := decodeBody[[]model.BranchResponse](t, doGet(t, base+"/branches", aliceLogin.AccessToken))
		var mainHead string
		for _, branch := range branches {
			if branch.Name == "main" {
				mainHead = branch.CommitID
			}
		}
		require.NotEmpty(t, mainHead)
		createBranch := doMethod(t, http.MethodPost, base+"/branches", `{"name":"gated","from":"main"}`, aliceLogin.AccessToken)
		require.Equal(t, http.StatusOK, createBranch.StatusCode)
		_ = createBranch.Body.Close()
		seedPushTo(t, "gated", mainHead, map[string]string{"gated.txt": "gated content\n"})

		createMR := doMethod(t, http.MethodPost, base+"/merge-requests",
			`{"title":"Gated change","source_branch":"gated","target_branch":"main"}`, aliceLogin.AccessToken)
		require.Equal(t, http.StatusOK, createMR.StatusCode)
		mr := decodeBody[model.MergeRequestResponse](t, createMR)
		mrURL := base + "/merge-requests/" + strconv.FormatInt(mr.Number, 10)

		protect := doMethod(t, http.MethodPut, base+"/branches/main/protection",
			`{"protected":true,"required_approvals":1}`, aliceLogin.AccessToken)
		require.Equal(t, http.StatusOK, protect.StatusCode)
		require.EqualValues(t, 1, decodeBody[model.BranchResponse](t, protect).RequiredApprovals)

		// the target branch requires an approval the request does not have yet
		check := decodeBody[model.MergeabilityResponse](t, doGet(t, mrURL+"/check", aliceLogin.AccessToken))
		require.Equal(t, domain.MergeabilityMergeable, check.Status)
		require.Equal(t, domain.MergeabilityBlockedApprovals, check.BlockedBy)

		blocked := doMethod(t, http.MethodPost, mrURL+"/merge", "", aliceLogin.AccessToken)
		require.Equal(t, http.StatusConflict, blocked.StatusCode)
		_ = blocked.Body.Close()

		// a live objection blocks even when the approval count is met
		object := doMethod(t, http.MethodPost, mrURL+"/reviews",
			`{"state":"changes_requested","body":"not yet"}`, reviewerLogin.AccessToken)
		require.Equal(t, http.StatusOK, object.StatusCode)
		_ = object.Body.Close()
		check = decodeBody[model.MergeabilityResponse](t, doGet(t, mrURL+"/check", aliceLogin.AccessToken))
		require.Equal(t, domain.MergeabilityBlockedChangesRequested, check.BlockedBy)

		// re-reviewing for the same head replaces the decision
		approve := doMethod(t, http.MethodPost, mrURL+"/reviews",
			`{"state":"approved","body":"looks good"}`, reviewerLogin.AccessToken)
		require.Equal(t, http.StatusOK, approve.StatusCode)
		_ = approve.Body.Close()
		check = decodeBody[model.MergeabilityResponse](t, doGet(t, mrURL+"/check", aliceLogin.AccessToken))
		require.Empty(t, check.BlockedBy)

		merge := doMethod(t, http.MethodPost, mrURL+"/merge", "", aliceLogin.AccessToken)
		require.Equal(t, http.StatusOK, merge.StatusCode)
		merged := decodeBody[model.MergeRequestResponse](t, merge)
		require.Equal(t, domain.MergeRequestMerged, merged.Status)

		// the timeline records the whole lifecycle
		timeline := decodeBody[[]model.TimelineItemResponse](t, doGet(t, mrURL+"/timeline", aliceLogin.AccessToken))
		kinds := make([]string, 0, len(timeline))
		for _, item := range timeline {
			kinds = append(kinds, item.Kind)
		}
		require.Contains(t, kinds, domain.MergeRequestEventOpened)
		require.Contains(t, kinds, domain.MergeRequestEventReviewSubmitted)
		require.Contains(t, kinds, domain.MergeRequestEventMerged)

		// cleanup: the next subtests must not inherit the protection policy
		unprotect := doMethod(t, http.MethodPut, base+"/branches/main/protection",
			`{"protected":false,"required_approvals":0}`, aliceLogin.AccessToken)
		require.Equal(t, http.StatusOK, unprotect.StatusCode)
		_ = unprotect.Body.Close()
	})

	t.Run("admin audit lists recorded actions for super admins", func(t *testing.T) {
		aliceLogin, _ := login(t)
		denied := doGet(t, server.URL+"/api/v1/admin/audit", aliceLogin.AccessToken)
		require.Equal(t, http.StatusForbidden, denied.StatusCode)
		_ = denied.Body.Close()

		superLogin, _ := loginAs(t, "nipa")
		superID := parseLoginAccessToken(t, superLogin.AccessToken, "test-secret").UserID
		page := decodeBody[model.AuditListResponse](t, doGet(t, server.URL+"/api/v1/admin/audit?action=org.member", superLogin.AccessToken))
		require.NotEmpty(t, page.Entries)
		var added *model.AuditEntryResponse
		for i, entry := range page.Entries {
			require.True(t, strings.HasPrefix(entry.Action, "org.member"))
			if entry.Action == domain.AuditOrgMemberAdded && entry.ActorUserID == superID.Base36() {
				added = &page.Entries[i]
			}
		}
		require.NotNil(t, added)
		require.Equal(t, "user", added.ActorType)
		require.Equal(t, "127.0.0.1", added.ClientIP)
		require.NotEmpty(t, added.UserAgent)
		require.NotEmpty(t, added.OrgID)

		first := decodeBody[model.AuditListResponse](t, doGet(t, server.URL+"/api/v1/admin/audit?limit=1", superLogin.AccessToken))
		require.Len(t, first.Entries, 1)
		require.NotEmpty(t, first.NextCursor)
		second := decodeBody[model.AuditListResponse](t, doGet(t, server.URL+"/api/v1/admin/audit?limit=1&after="+first.NextCursor, superLogin.AccessToken))
		require.Len(t, second.Entries, 1)
		require.NotEqual(t, first.Entries[0].ID, second.Entries[0].ID)

		for _, query := range []string{"since=yesterday", "actor=!", "limit=x"} {
			bad := doGet(t, server.URL+"/api/v1/admin/audit?"+query, superLogin.AccessToken)
			require.Equal(t, http.StatusBadRequest, bad.StatusCode, query)
			_ = bad.Body.Close()
		}
		ranged := decodeBody[model.AuditListResponse](t, doGet(t, server.URL+"/api/v1/admin/audit?since=2000-01-01T00:00:00Z&until=2999-01-01T00:00:00Z&actor="+superID.Base36(), superLogin.AccessToken))
		require.NotEmpty(t, ranged.Entries)

		logins := decodeBody[model.AuditListResponse](t, doGet(t, server.URL+"/api/v1/admin/audit?action=auth.login&actor="+superID.Base36(), superLogin.AccessToken))
		require.NotEmpty(t, logins.Entries)
		require.Equal(t, domain.AuditAuthLoginSucceeded, logins.Entries[0].Action)
		require.Equal(t, "127.0.0.1", logins.Entries[0].ClientIP, "the auth routes carry the request meta to the login usecase")
		require.Equal(t, "password", logins.Entries[0].Metadata["method"])

		failed := decodeBody[model.AuditListResponse](t, doGet(t, server.URL+"/api/v1/admin/audit?action=auth.login.failed", superLogin.AccessToken))
		var ghost *model.AuditEntryResponse
		for i, entry := range failed.Entries {
			if entry.Metadata["email"] == "ghost@example.com" {
				ghost = &failed.Entries[i]
			}
		}
		require.NotNil(t, ghost)
		require.Equal(t, "system", ghost.ActorType)
		require.Equal(t, "127.0.0.1", ghost.ClientIP)
		require.Empty(t, ghost.TargetID)
	})

	t.Run("service tokens and commit ancestry", func(t *testing.T) {
		aliceLogin, _ := login(t)
		base := server.URL + "/api/v1/orgs/default/projects/default"

		createBranch := doMethod(t, http.MethodPost, base+"/branches", `{"name":"st-line","from":"main"}`, aliceLogin.AccessToken)
		require.Equal(t, http.StatusOK, createBranch.StatusCode)
		branch := decodeBody[model.BranchResponse](t, createBranch)
		first := seedPushTo(t, "st-line", branch.CommitID, map[string]string{"st/one.txt": "one"})
		second := seedPushTo(t, "st-line", first.CommitID.Base36(), map[string]string{"st/two.txt": "two"})

		created := decodeBody[model.ServiceTokenResponse](t, doMethod(t, http.MethodPost, base+"/service-tokens",
			`{"name":"BugBase","scopes":["read","checks:write"]}`, aliceLogin.AccessToken))
		require.True(t, strings.HasPrefix(created.Token, domain.ServiceTokenPrefix))
		require.Equal(t, []string{"read", "checks:write"}, created.Scopes)
		token := created.Token

		listed := decodeBody[[]model.ServiceTokenResponse](t, doGet(t, base+"/service-tokens", aliceLogin.AccessToken))
		require.NotEmpty(t, listed)
		require.Empty(t, listed[0].Token, "the token is shown once")
		require.Equal(t, created.Hint, listed[0].Hint)

		bad := doMethod(t, http.MethodPost, base+"/service-tokens", `{"name":"x","scopes":["root"]}`, aliceLogin.AccessToken)
		require.Equal(t, http.StatusBadRequest, bad.StatusCode)
		_ = bad.Body.Close()

		status := func(method, url, body, bearer string) int {
			resp := doMethod(t, method, url, body, bearer)
			_ = resp.Body.Close()
			return resp.StatusCode
		}
		require.Equal(t, http.StatusOK, status(http.MethodGet, base+"/branches", "", token))
		require.Equal(t, http.StatusOK, status(http.MethodGet, base+"/tags", "", token))
		require.Equal(t, http.StatusForbidden, status(http.MethodGet, base+"/webhooks", "", token), "missing webhooks:write")
		require.Equal(t, http.StatusForbidden, status(http.MethodGet, server.URL+"/api/v1/me", "", token), "not a service token route")
		require.Equal(t, http.StatusForbidden, status(http.MethodGet, base+"/service-tokens", "", token), "tokens cannot manage tokens")
		require.Equal(t, http.StatusForbidden, status(http.MethodGet, server.URL+"/api/v1/orgs/default/projects/missing/branches", "", token))
		require.Equal(t, http.StatusUnauthorized, status(http.MethodGet, base+"/branches", "", domain.ServiceTokenPrefix+"bogus"))
		require.Equal(t, http.StatusForbidden, status(http.MethodGet, base+"/tree?rev=st-line&path=st", "", token), "tree needs contents:read")
		require.Equal(t, http.StatusForbidden, status(http.MethodGet, base+"/blob?rev=st-line&path=st/one.txt", "", token), "blob needs contents:read")

		contents := decodeBody[model.ServiceTokenResponse](t, doMethod(t, http.MethodPost, base+"/service-tokens",
			`{"name":"CI clone","scopes":["contents:read"]}`, aliceLogin.AccessToken))
		require.Equal(t, []string{"contents:read"}, contents.Scopes)
		require.Equal(t, http.StatusOK, status(http.MethodGet, base+"/tree?rev=st-line&path=st", "", contents.Token))
		blob := doGet(t, base+"/blob?rev=st-line&path=st/one.txt", contents.Token)
		require.Equal(t, http.StatusOK, blob.StatusCode)
		blobBody, err := io.ReadAll(blob.Body)
		require.NoError(t, err)
		_ = blob.Body.Close()
		require.Equal(t, "one", string(blobBody))
		require.Equal(t, http.StatusForbidden, status(http.MethodGet, base+"/branches", "", contents.Token), "contents:read does not imply read")
		require.Equal(t, http.StatusForbidden, status(http.MethodGet, server.URL+"/api/v1/orgs/default/projects/missing/tree", "", contents.Token))

		contains := func(commit, ref string) model.CommitContainsResponse {
			resp := doGet(t, base+"/commits/"+commit+"/contains?ref="+ref, token)
			require.Equal(t, http.StatusOK, resp.StatusCode)
			return decodeBody[model.CommitContainsResponse](t, resp)
		}
		got := contains(first.CommitID.Base36(), "st-line")
		require.True(t, got.Contains)
		require.Equal(t, second.CommitID.Base36(), got.RefCommit)
		require.False(t, contains(second.CommitID.Base36(), first.CommitID.Base36()).Contains)
		require.True(t, contains(first.CommitID.Base36(), second.CommitHash.String()).Contains)

		tag := doMethod(t, http.MethodPost, base+"/tags", `{"name":"st-v1","from":"st-line"}`, aliceLogin.AccessToken)
		require.Equal(t, http.StatusOK, tag.StatusCode)
		_ = tag.Body.Close()
		require.True(t, contains(first.CommitID.Base36(), "st-v1").Contains)
		require.Equal(t, http.StatusNotFound, status(http.MethodGet, base+"/commits/"+first.CommitID.Base36()+"/contains?ref=nope", "", token))
		require.Equal(t, http.StatusBadRequest, status(http.MethodGet, base+"/commits/!!/contains?ref=main", "", token))

		revoked := decodeBody[model.ServiceTokenResponse](t, doMethod(t, http.MethodDelete, base+"/service-tokens/"+created.ID, "", aliceLogin.AccessToken))
		require.NotNil(t, revoked.RevokedAt)
		require.Equal(t, http.StatusUnauthorized, status(http.MethodGet, base+"/branches", "", token))
		require.Equal(t, http.StatusNotFound, status(http.MethodDelete, base+"/service-tokens/"+created.ID, "", aliceLogin.AccessToken))
		require.Equal(t, http.StatusBadRequest, status(http.MethodDelete, base+"/service-tokens/!!", "", aliceLogin.AccessToken))
		require.Equal(t, http.StatusNotFound, status(http.MethodGet, server.URL+"/api/v1/orgs/default/projects/missing/service-tokens", "", aliceLogin.AccessToken))
	})

	t.Run("organization service tokens", func(t *testing.T) {
		superLogin, _ := loginAs(t, "nipa")
		superTok := superLogin.AccessToken
		orgBase := server.URL + "/api/v1/orgs/default"
		status := func(method, url, body, bearer string) int {
			resp := doMethod(t, method, url, body, bearer)
			_ = resp.Body.Close()
			return resp.StatusCode
		}
		user := decodeBody[model.UserResponse](t, doMethod(t, http.MethodPost, server.URL+"/api/v1/users",
			`{"name":"orgtoken","email":"orgtoken@example.com","password":"password123"}`, superTok))
		require.Equal(t, http.StatusOK, status(http.MethodPost, orgBase+"/members", `{"user_id":"`+user.ID+`","role":"member"}`, superTok))
		ownerLogin, _ := loginAs(t, "orgtoken@example.com")
		ownerTok := ownerLogin.AccessToken
		const body = `{"name":"Jenkins","scopes":["read"]}`

		require.Equal(t, http.StatusForbidden, status(http.MethodGet, orgBase+"/service-tokens", "", ownerTok), "members cannot list")
		require.Equal(t, http.StatusForbidden, status(http.MethodPost, orgBase+"/service-tokens", body, ownerTok))
		require.Equal(t, http.StatusOK, status(http.MethodPatch, orgBase+"/members/"+user.ID, `{"role":"owner"}`, superTok))

		created := decodeBody[model.ServiceTokenResponse](t, doMethod(t, http.MethodPost, orgBase+"/service-tokens", body, ownerTok))
		require.True(t, strings.HasPrefix(created.Token, domain.ServiceTokenPrefix))
		require.NotEmpty(t, created.OrgID)
		require.Empty(t, created.ProjectID)
		require.Equal(t, http.StatusBadRequest, status(http.MethodPost, orgBase+"/service-tokens", `{"name":"x","scopes":["root"]}`, ownerTok))
		listed := decodeBody[[]model.ServiceTokenResponse](t, doGet(t, orgBase+"/service-tokens", ownerTok))
		require.Len(t, listed, 1)
		require.Empty(t, listed[0].Token, "the token is shown once")

		later := decodeBody[model.ProjectResponse](t, doMethod(t, http.MethodPost, orgBase+"/projects", `{"name":"Org token later","slug":"org-token-later"}`, superTok))
		token := created.Token
		require.Equal(t, http.StatusOK, status(http.MethodGet, orgBase+"/projects/default/branches", "", token))
		require.Equal(t, http.StatusOK, status(http.MethodGet, orgBase+"/projects/"+later.Slug, "", token), "projects created later are covered")
		projects := decodeBody[[]model.ProjectResponse](t, doGet(t, orgBase+"/projects", token))
		require.GreaterOrEqual(t, len(projects), 2)

		require.Equal(t, http.StatusOK, status(http.MethodPost, server.URL+"/api/v1/orgs", `{"name":"Token Other","slug":"token-other"}`, superTok))
		require.Equal(t, http.StatusForbidden, status(http.MethodGet, server.URL+"/api/v1/orgs/token-other/projects", "", token))
		require.Equal(t, http.StatusForbidden, status(http.MethodGet, orgBase+"/projects/default/tree", "", token), "scopes apply")
		require.Equal(t, http.StatusForbidden, status(http.MethodGet, orgBase+"/service-tokens", "", token), "tokens cannot manage tokens")
		require.Equal(t, http.StatusForbidden, status(http.MethodPost, orgBase+"/projects", `{"name":"x"}`, token))
		require.Equal(t, http.StatusForbidden, status(http.MethodGet, orgBase+"/members", "", token))

		projectToken := decodeBody[model.ServiceTokenResponse](t, doMethod(t, http.MethodPost, orgBase+"/projects/default/service-tokens", body, ownerTok))
		require.Equal(t, http.StatusForbidden, status(http.MethodGet, orgBase+"/projects", "", projectToken.Token), "a project token cannot list the organization")
		require.Equal(t, http.StatusNotFound, status(http.MethodDelete, orgBase+"/service-tokens/"+projectToken.ID, "", ownerTok))

		require.Equal(t, http.StatusOK, status(http.MethodPatch, orgBase+"/members/"+user.ID, `{"role":"member"}`, superTok))
		require.Equal(t, http.StatusForbidden, status(http.MethodGet, orgBase+"/projects/default/branches", "", token), "a demoted creator disables the token")
		require.Equal(t, http.StatusOK, status(http.MethodPatch, orgBase+"/members/"+user.ID, `{"role":"owner"}`, superTok))

		require.Equal(t, http.StatusBadRequest, status(http.MethodDelete, orgBase+"/service-tokens/!!", "", ownerTok))
		revoked := decodeBody[model.ServiceTokenResponse](t, doMethod(t, http.MethodDelete, orgBase+"/service-tokens/"+created.ID, "", ownerTok))
		require.NotNil(t, revoked.RevokedAt)
		require.Equal(t, http.StatusUnauthorized, status(http.MethodGet, orgBase+"/projects/default/branches", "", token))
		for _, m := range []string{http.MethodGet, http.MethodPost} {
			require.Equal(t, http.StatusNotFound, status(m, server.URL+"/api/v1/orgs/missing/service-tokens", body, superTok))
		}
		require.Equal(t, http.StatusNotFound, status(http.MethodDelete, server.URL+"/api/v1/orgs/missing/service-tokens/"+created.ID, "", superTok))
		require.Equal(t, http.StatusOK, status(http.MethodDelete, orgBase+"/projects/"+later.Slug, "", superTok))
		require.Equal(t, http.StatusOK, status(http.MethodDelete, orgBase+"/members/"+user.ID, "", superTok))
	})

	t.Run("issue tracker", func(t *testing.T) {
		superLogin, _ := loginAs(t, "nipa")
		testIssueTrackerRoutes(t, dbConn, server.URL, superLogin.AccessToken, fakeJira, func(t *testing.T, email string) string {
			tok, _ := loginAs(t, email)
			return tok.AccessToken
		})
	})

	t.Run("maintenance windows", func(t *testing.T) {
		superLogin, _ := loginAs(t, "nipa")
		superTok := superLogin.AccessToken
		newUser := func(t *testing.T, name string) (model.UserResponse, string) {
			t.Helper()
			created := doMethod(t, http.MethodPost, server.URL+"/api/v1/users",
				`{"name":"`+name+`","email":"`+name+`@example.com","password":"password123"}`, superTok)
			require.Equal(t, http.StatusOK, created.StatusCode)
			user := decodeBody[model.UserResponse](t, created)
			tok, _ := loginAs(t, name+"@example.com")
			return user, tok.AccessToken
		}
		expect := func(t *testing.T, method, url, body, tok string, code int) {
			t.Helper()
			resp := doMethod(t, method, url, body, tok)
			_ = resp.Body.Close()
			require.Equal(t, code, resp.StatusCode, method+" "+url)
		}
		_, ownerTok := newUser(t, "mt-owner")
		_, memberTok := newUser(t, "mt-member")
		padmin, padminTok := newUser(t, "mt-padmin")
		_, strangerTok := newUser(t, "mt-stranger")

		v1 := server.URL + "/api/v1"
		orgURL := v1 + "/orgs/maint-co"
		projectURL := orgURL + "/projects/game"
		expect(t, http.MethodPost, v1+"/orgs", `{"name":"Maint Co","slug":"maint-co"}`, ownerTok, http.StatusOK)
		expect(t, http.MethodPost, orgURL+"/projects", `{"name":"Game","slug":"game"}`, ownerTok, http.StatusOK)
		expect(t, http.MethodPost, orgURL+"/projects", `{"name":"Bad","slug":"bad","storage_server_id":"!!"}`, ownerTok, http.StatusBadRequest)
		expect(t, http.MethodPost, orgURL+"/projects", `{"name":"Own","slug":"own","storage_server_id":"abc"}`, ownerTok, http.StatusBadRequest)
		expect(t, http.MethodPost, orgURL+"/members", `{"email":"mt-member@example.com","role":"member"}`, superTok, http.StatusOK)
		expect(t, http.MethodPost, orgURL+"/members", `{"email":"mt-padmin@example.com","role":"member"}`, superTok, http.StatusOK)
		expect(t, http.MethodPost, projectURL+"/permissions/rules",
			`{"user_id":"`+padmin.ID+`","path_prefix":"","permission":`+strconv.FormatUint(uint64(domain.PermissionAll), 10)+`}`, ownerTok, http.StatusOK)

		public := decodeBody[model.MaintenanceStatusResponse](t, doGet(t, server.URL+"/api/maintenance", ""))
		require.Nil(t, public.Server)
		require.Equal(t, "db", public.Source)

		admin := v1 + "/admin/maintenance"
		expect(t, http.MethodGet, admin, "", "", http.StatusUnauthorized)
		expect(t, http.MethodGet, admin, "", ownerTok, http.StatusForbidden)
		expect(t, http.MethodPut, admin, `{"mode":"full"}`, ownerTok, http.StatusForbidden)
		expect(t, http.MethodPut, admin, `{"mode":"closed"}`, superTok, http.StatusBadRequest)
		expect(t, http.MethodPut, admin, `{"mode":`, superTok, http.StatusBadRequest)

		set := doMethod(t, http.MethodPut, admin, `{"mode":"read_only","message":"disk swap","ends_at":"2999-01-01T00:00:00Z","notify":true}`, superTok)
		require.Equal(t, http.StatusOK, set.StatusCode)
		stored := decodeBody[model.MaintenanceWindowResponse](t, set)
		require.Equal(t, "read_only", stored.Mode)
		require.True(t, stored.Active)
		require.Equal(t, "disk swap", stored.Message)
		require.NotNil(t, stored.EndsAt)
		require.NotNil(t, stored.Notified)
		require.False(t, *stored.Notified)

		public = decodeBody[model.MaintenanceStatusResponse](t, doGet(t, server.URL+"/api/maintenance", ""))
		require.Equal(t, "read_only", public.Server.Mode)
		require.True(t, public.Server.Active)

		org := decodeBody[model.OrgMaintenanceResponse](t, doGet(t, orgURL+"/maintenance", memberTok))
		require.Equal(t, "read_only", org.Server.Mode)
		require.Nil(t, org.Org)
		expect(t, http.MethodGet, orgURL+"/maintenance", "", strangerTok, http.StatusForbidden)
		expect(t, http.MethodGet, v1+"/orgs/missing/maintenance", "", superTok, http.StatusNotFound)

		expect(t, http.MethodPut, orgURL+"/maintenance", `{"mode":"full"}`, memberTok, http.StatusForbidden)
		expect(t, http.MethodPut, orgURL+"/maintenance", `{"mode":"full"}`, padminTok, http.StatusForbidden)
		expect(t, http.MethodPut, orgURL+"/maintenance", `{"mode":"frozen"}`, ownerTok, http.StatusBadRequest)
		start := time.Now().Add(time.Hour).UTC().Format(time.RFC3339)
		orgSet := doMethod(t, http.MethodPut, orgURL+"/maintenance", `{"mode":"full","message":"move","starts_at":"`+start+`"}`, ownerTok)
		require.Equal(t, http.StatusOK, orgSet.StatusCode)
		orgWindow := decodeBody[model.MaintenanceWindowResponse](t, orgSet)
		require.False(t, orgWindow.Active)
		require.Equal(t, "maint-co", orgWindow.Org)

		expect(t, http.MethodPut, projectURL+"/maintenance", `{"mode":"read_only"}`, padminTok, http.StatusForbidden)
		projectSet := doMethod(t, http.MethodPut, projectURL+"/maintenance", `{"mode":"read_only","message":"lfs repair"}`, ownerTok)
		require.Equal(t, http.StatusOK, projectSet.StatusCode)
		require.Equal(t, "maint-co/game", decodeBody[model.MaintenanceWindowResponse](t, projectSet).Project)

		project := decodeBody[model.ProjectMaintenanceResponse](t, doGet(t, projectURL+"/maintenance", padminTok))
		require.Equal(t, "read_only", project.Server.Mode)
		require.Equal(t, "full", project.Org.Mode)
		require.Equal(t, "lfs repair", project.Project.Message)
		expect(t, http.MethodGet, projectURL+"/maintenance", "", strangerTok, http.StatusForbidden)

		require.Len(t, decodeBody[model.OrgMaintenanceResponse](t, doGet(t, orgURL+"/maintenance", ownerTok)).Projects, 1)
		require.Empty(t, decodeBody[model.OrgMaintenanceResponse](t, doGet(t, orgURL+"/maintenance", memberTok)).Projects)

		all := decodeBody[model.AdminMaintenanceResponse](t, doGet(t, admin, superTok))
		require.Equal(t, "read_only", all.Server.Mode)
		require.Equal(t, "db", all.Source)
		require.Len(t, all.Orgs, 1)
		require.Equal(t, "maint-co", all.Orgs[0].Org)
		require.Len(t, all.Projects, 1)
		require.Equal(t, "maint-co/game", all.Projects[0].Project)

		dbSnap := maintSvc.Snapshot()
		fileSnap := maintenance.NewSnapshot(dbSnap.Windows(), time.Now())
		fileSnap.Server, fileSnap.Source = &maintenance.Window{Mode: maintenance.Full}, maintenance.SourceFile
		require.NoError(t, maintSvc.Apply(context.Background(), fileSnap))
		expect(t, http.MethodPut, admin, `{"mode":"full"}`, superTok, http.StatusConflict)
		expect(t, http.MethodDelete, admin, "", superTok, http.StatusConflict)
		rawStatus := doGet(t, server.URL+"/api/maintenance", "")
		rawBody, err := io.ReadAll(rawStatus.Body)
		_ = rawStatus.Body.Close()
		require.NoError(t, err)
		require.NotContains(t, string(rawBody), "starts_at", "a file override has no start")
		require.NoError(t, json.Unmarshal(rawBody, &public))
		require.Equal(t, "file", public.Source)
		require.Equal(t, "full", public.Server.Mode)
		require.NoError(t, maintSvc.Apply(context.Background(), dbSnap))

		expect(t, http.MethodDelete, projectURL+"/maintenance", "", padminTok, http.StatusForbidden)
		expect(t, http.MethodDelete, projectURL+"/maintenance", "", ownerTok, http.StatusNoContent)
		expect(t, http.MethodDelete, projectURL+"/maintenance", "", ownerTok, http.StatusNotFound)
		expect(t, http.MethodDelete, orgURL+"/maintenance", "", memberTok, http.StatusForbidden)
		expect(t, http.MethodDelete, orgURL+"/maintenance", "", ownerTok, http.StatusNoContent)
		expect(t, http.MethodDelete, admin, "", ownerTok, http.StatusForbidden)
		expect(t, http.MethodDelete, admin, "", superTok, http.StatusNoContent)
		expect(t, http.MethodDelete, admin, "", superTok, http.StatusNotFound)

		public = decodeBody[model.MaintenanceStatusResponse](t, doGet(t, server.URL+"/api/maintenance", ""))
		require.Nil(t, public.Server)

		page := decodeBody[model.AuditListResponse](t, doGet(t, v1+"/admin/audit?action=maintenance", superTok))
		actions := map[string]int{}
		for _, entry := range page.Entries {
			actions[entry.Action]++
		}
		require.Equal(t, 3, actions[domain.AuditMaintenanceScheduled])
		require.Equal(t, 3, actions[domain.AuditMaintenanceEnded])
	})

	t.Run("maintenance enforcement", func(t *testing.T) {
		superLogin, _ := loginAs(t, "nipa")
		superTok := superLogin.AccessToken
		v1 := server.URL + "/api/v1"
		admin := v1 + "/admin/maintenance"
		status := func(t *testing.T, method, url, body, tok string) *http.Response {
			t.Helper()
			resp := doMethod(t, method, url, body, tok)
			_ = resp.Body.Close()
			return resp
		}
		expect := func(t *testing.T, method, url, body, tok string, code int) {
			t.Helper()
			require.Equal(t, code, status(t, method, url, body, tok).StatusCode, method+" "+url)
		}
		refused := func(t *testing.T, method, url, body, tok, marker string) {
			t.Helper()
			resp := status(t, method, url, body, tok)
			require.Equal(t, http.StatusServiceUnavailable, resp.StatusCode, method+" "+url)
			require.Equal(t, marker, resp.Header.Get("X-Nipa-Maintenance"), method+" "+url)
		}
		passes := func(t *testing.T, method, url, body, tok string) {
			t.Helper()
			require.NotEqual(t, http.StatusServiceUnavailable, status(t, method, url, body, tok).StatusCode, method+" "+url)
		}
		expect(t, http.MethodPost, v1+"/orgs", `{"name":"Enforce","slug":"mt-enf"}`, superTok, http.StatusOK)
		orgURL := v1 + "/orgs/mt-enf"
		expect(t, http.MethodPost, orgURL+"/projects", `{"name":"A","slug":"a"}`, superTok, http.StatusOK)
		expect(t, http.MethodPost, orgURL+"/projects", `{"name":"B","slug":"b"}`, superTok, http.StatusOK)
		projA, projB := orgURL+"/projects/a", orgURL+"/projects/b"
		lock := `{"path":"art/hero.png"}`
		hook := server.URL + "/api/webhooks/test"

		later := time.Now().Add(time.Hour).UTC().Format(time.RFC3339)
		expect(t, http.MethodPut, admin, `{"mode":"full","starts_at":"`+later+`"}`, superTok, http.StatusOK)
		passes(t, http.MethodPost, projA+"/locks", lock, superTok)
		expect(t, http.MethodPost, hook, "", "", http.StatusAccepted)

		end := time.Now().Add(time.Hour).UTC().Format(time.RFC3339)
		expect(t, http.MethodPut, admin, `{"mode":"read_only","message":"backup","starts_at":"`+time.Now().Add(-time.Minute).UTC().Format(time.RFC3339)+`","ends_at":"`+end+`"}`, superTok, http.StatusOK)
		expect(t, http.MethodGet, projA+"/branches", "", superTok, http.StatusOK)
		resp := doMethod(t, http.MethodPost, projA+"/locks", lock, superTok)
		require.Equal(t, http.StatusServiceUnavailable, resp.StatusCode)
		require.Equal(t, "server;read_only", resp.Header.Get("X-Nipa-Maintenance"))
		retry, err := strconv.Atoi(resp.Header.Get("Retry-After"))
		require.NoError(t, err)
		require.InDelta(t, 3600, retry, 60)
		var rejection struct {
			Error       string           `json:"error"`
			Maintenance maintenance.Info `json:"maintenance"`
		}
		require.NoError(t, json.NewDecoder(resp.Body).Decode(&rejection))
		_ = resp.Body.Close()
		require.Equal(t, "server is in maintenance (read-only): backup", rejection.Error)
		require.Equal(t, maintenance.ScopeServer, rejection.Maintenance.Scope)
		refused(t, http.MethodPost, hook, "", "", "server;read_only")
		refused(t, http.MethodPut, server.URL+"/api/chunk-bundles/mt-enf/a", "", "", "server;read_only")
		expect(t, http.MethodGet, server.URL+"/api/maintenance", "", "", http.StatusOK)
		expect(t, http.MethodGet, v1+"/me", "", superTok, http.StatusOK)
		loginAs(t, "nipa")

		expect(t, http.MethodPut, admin, `{"mode":"full"}`, superTok, http.StatusOK)
		refused(t, http.MethodGet, projA+"/branches", "", superTok, "server;full")
		refused(t, http.MethodGet, v1+"/orgs", "", superTok, "server;full")
		expect(t, http.MethodGet, v1+"/me", "", superTok, http.StatusOK)
		expect(t, http.MethodGet, projA+"/permissions/me", "", superTok, http.StatusOK)
		expect(t, http.MethodGet, admin, "", superTok, http.StatusOK)
		expect(t, http.MethodGet, projA+"/maintenance", "", superTok, http.StatusOK)
		loginAs(t, "nipa")
		expect(t, http.MethodDelete, admin, "", superTok, http.StatusNoContent)
		expect(t, http.MethodGet, v1+"/orgs", "", superTok, http.StatusOK)

		expect(t, http.MethodPut, projA+"/maintenance", `{"mode":"read_only"}`, superTok, http.StatusOK)
		refused(t, http.MethodPost, projA+"/locks", lock, superTok, "project;read_only")
		passes(t, http.MethodPost, projB+"/locks", lock, superTok)
		expect(t, http.MethodPost, hook, "", "", http.StatusAccepted)

		expect(t, http.MethodPut, projA+"/maintenance", `{"mode":"full"}`, superTok, http.StatusOK)
		refused(t, http.MethodGet, projA+"/branches", "", superTok, "project;full")
		expect(t, http.MethodGet, projB+"/branches", "", superTok, http.StatusOK)
		expect(t, http.MethodGet, v1+"/orgs", "", superTok, http.StatusOK)

		expect(t, http.MethodPut, orgURL+"/maintenance", `{"mode":"full"}`, superTok, http.StatusOK)
		refused(t, http.MethodGet, projB+"/branches", "", superTok, "org;full")
		refused(t, http.MethodGet, projA+"/branches", "", superTok, "org;full")
		refused(t, http.MethodGet, orgURL+"/members", "", superTok, "org;full")
		expect(t, http.MethodGet, v1+"/orgs/default/projects/default/branches", "", superTok, http.StatusOK)
		expect(t, http.MethodDelete, orgURL+"/maintenance", "", superTok, http.StatusNoContent)
		expect(t, http.MethodDelete, projA+"/maintenance", "", superTok, http.StatusNoContent)
		expect(t, http.MethodGet, projA+"/branches", "", superTok, http.StatusOK)
	})

	t.Run("maintenance frozen", func(t *testing.T) {
		superLogin, cookie := loginAs(t, "nipa")
		cookies := []*http.Cookie{cookie}
		superTok := superLogin.AccessToken
		v1 := server.URL + "/api/v1"
		admin := v1 + "/admin/maintenance"
		status := func(t *testing.T, method, url, body, tok string) int {
			t.Helper()
			resp := doMethod(t, method, url, body, tok)
			_ = resp.Body.Close()
			return resp.StatusCode
		}
		expect := func(t *testing.T, method, url, body, tok string, code int) {
			t.Helper()
			require.Equal(t, code, status(t, method, url, body, tok), method+" "+url)
		}
		refused := func(t *testing.T, method, url, body, tok string) {
			t.Helper()
			resp := doMethod(t, method, url, body, tok)
			_ = resp.Body.Close()
			require.Equal(t, http.StatusServiceUnavailable, resp.StatusCode, method+" "+url)
			require.Equal(t, "server;frozen", resp.Header.Get("X-Nipa-Maintenance"), method+" "+url)
		}
		require.Equal(t, http.StatusOK, status(t, http.MethodPost, v1+"/orgs", `{"name":"Frozen","slug":"mt-frz"}`, superTok))
		proj := v1 + "/orgs/mt-frz/projects/a"
		require.Equal(t, http.StatusOK, status(t, http.MethodPost, v1+"/orgs/mt-frz/projects", `{"name":"A","slug":"a"}`, superTok))
		st := decodeBody[model.ServiceTokenResponse](t, doMethod(t, http.MethodPost, proj+"/service-tokens", `{"name":"ci","scopes":["read"]}`, superTok))
		expect(t, http.MethodPut, v1+"/orgs/mt-frz/maintenance", `{"mode":"frozen"}`, superTok, http.StatusBadRequest)
		expect(t, http.MethodPut, admin, `{"mode":"frozen","message":"moving the database"}`, superTok, http.StatusOK)
		require.True(t, maintSvc.Frozen())

		changes := func() int64 {
			var n int64
			require.NoError(t, dbConn.QueryRow("SELECT total_changes()").Scan(&n))
			return n
		}
		before := changes()
		for _, url := range []string{proj + "/branches", v1 + "/orgs", v1 + "/me", proj + "/permissions/me", admin, proj + "/maintenance", server.URL + "/api/maintenance", proj + "/locks", proj + "/merge-requests"} {
			require.Equal(t, http.StatusOK, status(t, http.MethodGet, url, "", superTok), url)
		}
		require.Equal(t, http.StatusOK, status(t, http.MethodGet, proj+"/branches", "", st.Token), "service tokens still read")
		refused(t, http.MethodPost, proj+"/locks", `{"path":"art/hero.png"}`, superTok)
		refused(t, http.MethodPut, admin, `{"mode":"full"}`, superTok)
		refused(t, http.MethodDelete, admin, "", superTok)
		refused(t, http.MethodPut, proj+"/maintenance", `{"mode":"full"}`, superTok)
		refused(t, http.MethodPost, server.URL+"/api/webhooks/test", "", "")
		refused(t, http.MethodPut, server.URL+"/api/chunk-bundles/mt-frz/a", "", "")
		refused(t, http.MethodPost, v1+"/auth/login", `{"email":"nipa@example.com","password":"secret"}`, "")
		resp := doMethodCookies(t, http.MethodPost, v1+"/auth/refresh", "", cookies)
		_ = resp.Body.Close()
		require.Equal(t, http.StatusServiceUnavailable, resp.StatusCode, "refresh is closed while frozen")
		refused(t, http.MethodPost, v1+"/auth/logout", "", superTok)
		require.Equal(t, before, changes(), "a frozen server writes nothing")

		require.NoError(t, maintUc.WithSystemActor().EndServer(context.Background()))
		require.False(t, maintSvc.Frozen())
		require.Greater(t, changes(), before, "the probe sees writes")
		resp = doMethodCookies(t, http.MethodPost, v1+"/auth/refresh", "", cookies)
		_ = resp.Body.Close()
		require.Equal(t, http.StatusOK, resp.StatusCode, "the session survives frozen maintenance")
		require.NotEqual(t, http.StatusServiceUnavailable, status(t, http.MethodPost, proj+"/locks", `{"path":"art/hero.png"}`, superTok))
	})

	t.Run("every route has a maintenance class", func(t *testing.T) {
		registered := map[string]bool{}
		var lines []string
		for _, ws := range restful.RegisteredWebServices() {
			for _, r := range ws.Routes() {
				key := r.Method + " " + r.Path
				registered[strings.TrimSuffix(key, "/")] = true
				lines = append(lines, string(RouteClass(r.Method, r.Path))+" "+key)
			}
		}
		sort.Strings(lines)
		got := strings.Join(lines, "\n") + "\n"
		golden := filepath.Join("testdata", "maintenance_routes.golden")
		if os.Getenv("NIPA_UPDATE_GOLDEN") == "1" {
			require.NoError(t, os.MkdirAll("testdata", 0o755))
			require.NoError(t, os.WriteFile(golden, []byte(got), 0o644))
		}
		want, err := os.ReadFile(golden)
		require.NoError(t, err)
		require.Equal(t, string(want), got, "a route was added, removed or reclassified: classify it in routeClasses if it must stay open in maintenance, then rerun with NIPA_UPDATE_GOLDEN=1")

		enterpriseOnly := map[string]bool{
			"GET /api/v1/auth/capabilities":              true,
			"GET /api/v1/auth/oauth/{provider}/start":    true,
			"GET /api/v1/auth/oauth/{provider}/callback": true,
			"POST /api/v1/auth/oauth/complete":           true,
		}
		for key := range routeClasses {
			if !enterpriseOnly[key] {
				require.True(t, registered[key], "%s is classified but not registered", key)
			}
		}
	})

	t.Run("openapi doc is served", func(t *testing.T) {
		resp, err := http.Get(server.URL + "/docs/api.json")
		require.NoError(t, err)
		defer func() { _ = resp.Body.Close() }()

		require.Equal(t, http.StatusOK, resp.StatusCode)
	})
}

func doJSON(t *testing.T, url, body string, cookies []*http.Cookie, origin string) *http.Response {
	t.Helper()

	req, err := http.NewRequest(http.MethodPost, url, bytes.NewBufferString(body))
	require.NoError(t, err)
	req.Header.Set("Content-Type", "application/json")
	if origin != "" {
		req.Header.Set("Origin", origin)
	}
	for _, cookie := range cookies {
		req.AddCookie(cookie)
	}
	resp, err := http.DefaultClient.Do(req)
	require.NoError(t, err)
	return resp
}

func doGet(t *testing.T, url, accessToken string) *http.Response {
	t.Helper()
	return doMethod(t, http.MethodGet, url, "", accessToken)
}

func doMethod(t *testing.T, method, url, body, accessToken string) *http.Response {
	t.Helper()

	req, err := http.NewRequest(method, url, bytes.NewBufferString(body))
	require.NoError(t, err)
	if body != "" {
		req.Header.Set("Content-Type", "application/json")
	}
	if accessToken != "" {
		req.Header.Set("Authorization", "Bearer "+accessToken)
	}
	resp, err := http.DefaultClient.Do(req)
	require.NoError(t, err)
	return resp
}

func doMethodCookies(t *testing.T, method, url, body string, cookies []*http.Cookie) *http.Response {
	t.Helper()

	req, err := http.NewRequest(method, url, bytes.NewBufferString(body))
	require.NoError(t, err)
	if body != "" {
		req.Header.Set("Content-Type", "application/json")
	}
	for _, cookie := range cookies {
		req.AddCookie(cookie)
	}
	resp, err := http.DefaultClient.Do(req)
	require.NoError(t, err)
	return resp
}

func decodeBody[T any](t *testing.T, resp *http.Response) T {
	t.Helper()
	defer func() { _ = resp.Body.Close() }()
	var out T
	require.NoError(t, json.NewDecoder(resp.Body).Decode(&out))
	return out
}

func doPostJSON(t *testing.T, url, body string) *http.Response {
	t.Helper()

	resp, err := http.Post(url, "application/json", bytes.NewBufferString(body))
	require.NoError(t, err)
	return resp
}

func parseLoginAccessToken(t *testing.T, token string, secret string) *domain.Claims {
	t.Helper()

	claims := domain.Claims{}
	parsed, err := jwt.ParseWithClaims(token, &claims, func(_ *jwt.Token) (interface{}, error) {
		return []byte(secret), nil
	})
	require.NoError(t, err)
	require.True(t, parsed.Valid)
	return &claims
}
