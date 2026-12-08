package grpc

import (
	"context"
	"crypto/tls"
	"encoding/hex"
	"errors"
	"io/fs"
	"log/slog"
	"net/http"
	"strings"
	"sync"
	"time"

	"github.com/nipalab/nipa/internal/chunker"
	"github.com/nipalab/nipa/internal/client/domain"
	serverDomain "github.com/nipalab/nipa/internal/domain"
	pb "github.com/nipalab/nipa/internal/grpc/pb"
	"github.com/nipalab/nipa/internal/obs"
	"github.com/nipalab/nipa/internal/snow"
	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/credentials"
	"google.golang.org/grpc/credentials/insecure"
	"google.golang.org/grpc/metadata"
	"google.golang.org/grpc/status"
)

// MaxRecvMessageBytes caps unary server responses; gRPC's 4 MiB default is too
// small for large lock lists or commit walks.
const MaxRecvMessageBytes = 64 << 20

type Transport struct {
	mu         sync.Mutex
	url        string
	clientConn *grpc.ClientConn
}

func NewTransport() *Transport {
	return &Transport{}
}

// Connect binds the transport to an address: a bare host, or an http(s) origin
// as produced by domain.ParseNipaUrl/ParseEndpoint. https dials TLS (system
// root certificates); everything else stays cleartext h2c. Reconnecting to the
// same address is a no-op, so concurrent callers (the daemon proxies every
// request) reuse one connection instead of leaking one per call.
func (t *Transport) Connect(address string, opts ...grpc.DialOption) error {
	t.mu.Lock()
	defer t.mu.Unlock()
	if t.clientConn != nil && address == t.url {
		return nil
	}
	if t.clientConn != nil {
		err := t.clientConn.Close()
		if err != nil {
			slog.Error("unable to close grpc connection", "url", t.url, "error", err)
		}
		t.clientConn = nil
		t.url = ""
	}
	target, creds, err := dialTarget(address)
	if err != nil {
		return err
	}
	opts = append([]grpc.DialOption{grpc.WithDefaultCallOptions(grpc.MaxCallRecvMsgSize(MaxRecvMessageBytes))}, opts...)
	opts = append(opts,
		grpc.WithTransportCredentials(creds),
		obs.ActiveTracing().GRPCDialOption(),
	)
	conn, err := grpc.NewClient(target, opts...)
	if err != nil {
		return err
	}
	t.url = address
	t.clientConn = conn
	return nil
}

// dialTarget resolves a server address into the gRPC dial target and the
// matching transport credentials. An https origin selects TLS with the system
// root certificates and the standard 443 default port; a bare host or an http
// origin keeps the cleartext h2c behavior.
func dialTarget(address string) (string, credentials.TransportCredentials, error) {
	target, err := domain.ParseHost(address)
	if err != nil {
		return "", nil, err
	}
	if strings.HasPrefix(strings.ToLower(strings.TrimSpace(address)), "https://") {
		return target, credentials.NewTLS(&tls.Config{MinVersion: tls.VersionTLS12}), nil
	}
	return target, insecure.NewCredentials(), nil
}

// URL reports the host the transport is currently bound to.
func (t *Transport) URL() string {
	t.mu.Lock()
	defer t.mu.Unlock()
	return t.url
}

func (t *Transport) Close() error {
	t.mu.Lock()
	defer t.mu.Unlock()
	if t.clientConn != nil {
		err := t.clientConn.Close()
		t.clientConn = nil
		t.url = ""
		return err
	}
	return nil
}

func (t *Transport) NipaServiceClient() (pb.NipaServiceClient, error) {
	t.mu.Lock()
	defer t.mu.Unlock()
	if t.clientConn == nil {
		return nil, errors.New("not connected to a nipa server")
	}
	return pb.NewNipaServiceClient(t.clientConn), nil
}

func (t *Transport) LoginWithUsernamePassword(ctx context.Context, host, username, password string) (*domain.LoginResult, error) {
	client, err := t.NipaServiceClient()
	if err != nil {
		return nil, err
	}
	res, err := client.LoginWithUsernamePassword(ctx, &pb.LoginUsernamePasswordRequest{
		Username:    username,
		Password:    password,
		SupportsMfa: true,
	})
	if err != nil {
		return nil, toDomainError(err)
	}
	return &domain.LoginResult{
		AccessToken:  res.GetAccessToken(),
		RefreshToken: res.GetRefreshToken(),
		ExpiresIn:    int(res.GetExpiresIn()),
		Host:         host,
		MFAChallenge: res.GetMfaChallenge(),
	}, nil
}

func (t *Transport) CompleteLoginMFA(ctx context.Context, host, challenge, code string) (*domain.LoginResult, error) {
	client, err := t.NipaServiceClient()
	if err != nil {
		return nil, err
	}
	res, err := client.CompleteLoginMFA(ctx, &pb.CompleteLoginMFARequest{Challenge: challenge, Code: code})
	if err != nil {
		return nil, toDomainError(err)
	}
	return &domain.LoginResult{
		AccessToken:  res.GetAccessToken(),
		RefreshToken: res.GetRefreshToken(),
		ExpiresIn:    int(res.GetExpiresIn()),
		Host:         host,
	}, nil
}

func (t *Transport) LoginWithRefreshToken(ctx context.Context, host, refreshToken string) (*domain.LoginResult, error) {
	client, err := t.NipaServiceClient()
	if err != nil {
		return nil, err
	}
	res, err := client.LoginWithRefreshToken(ctx, &pb.LoginWithRefreshRequest{
		RefreshToken: refreshToken,
	})
	if err != nil {
		return nil, toDomainError(err)
	}
	return &domain.LoginResult{
		AccessToken:  res.GetAccessToken(),
		RefreshToken: res.GetRefreshToken(),
		ExpiresIn:    int(res.GetExpiresIn()),
		Host:         host,
	}, nil
}

func (t *Transport) BeginLoginSSHKey(ctx context.Context, host, email string) (*domain.SSHKeyChallenge, error) {
	client, err := t.NipaServiceClient()
	if err != nil {
		return nil, err
	}
	res, err := client.BeginLoginSSHKey(ctx, &pb.BeginLoginSSHKeyRequest{Email: email})
	if err != nil {
		return nil, toDomainError(err)
	}
	return &domain.SSHKeyChallenge{
		Nonce:     res.GetNonce(),
		Audience:  res.GetAudience(),
		ExpiresIn: int(res.GetExpiresIn()),
	}, nil
}

func (t *Transport) CompleteLoginSSHKey(ctx context.Context, host, email, nonce string, publicKey, signature []byte) (*domain.LoginResult, error) {
	client, err := t.NipaServiceClient()
	if err != nil {
		return nil, err
	}
	res, err := client.CompleteLoginSSHKey(ctx, &pb.CompleteLoginSSHKeyRequest{
		Email:     email,
		Nonce:     nonce,
		PublicKey: publicKey,
		Signature: signature,
	})
	if err != nil {
		return nil, toDomainError(err)
	}
	return &domain.LoginResult{
		AccessToken:  res.GetAccessToken(),
		RefreshToken: res.GetRefreshToken(),
		ExpiresIn:    int(res.GetExpiresIn()),
		Host:         host,
	}, nil
}

type tokenSession interface {
	AccessToken(ctx context.Context, host string) (string, error)
	Refresh(ctx context.Context, host string) (string, error)
}

// ClientOption customizes a Client at construction time.
type ClientOption func(*Client)

// WithUploadWorkers pins the number of concurrent chunk uploads (clamped to
// 64), direct and bundle uploads alike, disabling automatic tuning of uploads.
func WithUploadWorkers(workers int) ClientOption {
	return func(c *Client) {
		c.pinUploads(workers)
	}
}

// WithDownloadWorkers pins the number of concurrent chunk downloads (clamped
// to 256), disabling automatic tuning of downloads.
func WithDownloadWorkers(workers int) ClientOption {
	return func(c *Client) {
		c.downloads.pin(workers)
	}
}

// WithUploadWindowMiB sets the push upload window size reported by
// UploadWindowBytes; zero or less keeps the caller's default. The caller
// clamps the value (config.ResolveUploadWindowMiB).
func WithUploadWindowMiB(mib int) ClientOption {
	return func(c *Client) {
		if mib > 0 {
			c.uploadWindowBytes = mib << 20
		}
	}
}

// UploadWindowBytes is the configured push upload window size in bytes, or 0
// when none was set and the uploader's default applies.
func (c *Client) UploadWindowBytes() int {
	return c.uploadWindowBytes
}

// WithDownloadStallSeconds sets how many seconds a chunk download may receive
// nothing, unless the link looks paused, before it is cancelled and restarted
// on a fresh connection (see stallGuard). Values at or above the absolute
// stall timeout (60 s) turn the early restart and its liveness probe off;
// zero or less keeps the default.
func WithDownloadStallSeconds(seconds int) ClientOption {
	return func(c *Client) {
		if seconds > 0 {
			c.peerStallTimeout = time.Duration(seconds) * time.Second
		}
	}
}

// WithHTTPClient replaces the HTTP client used for signed chunk transfers.
func WithHTTPClient(httpClient *http.Client) ClientOption {
	return func(c *Client) {
		if httpClient != nil {
			c.http = httpClient
		}
	}
}

type Client struct {
	transport *Transport
	session   tokenSession
	http      *http.Client
	// uploads (direct presigned PUTs, one chunk each), bundleUploads (many
	// chunks per PUT to the server's bundle URL) and downloads limit and tune
	// each kind of transfer on its own.
	uploads       *transferPool
	bundleUploads *transferPool
	downloads     *transferPool
	// uploadWindowBytes overrides the push upload window size when > 0.
	uploadWindowBytes int
	retry             retryPolicy
	// confirmSlots holds one token per ConfirmChunkUploads call in flight.
	confirmSlots chan struct{}
	// stallTimeout is how long a chunk transfer may make no progress.
	stallTimeout time.Duration
	// peerStallTimeout is how long a download may make no progress while
	// other downloads receive before it is restarted (0 turns that off).
	peerStallTimeout time.Duration
	// corrupt remembers the corrupt chunks this client reported.
	corrupt corruptReports
	// probeHTTP is the keep-alive-free client of the download pool's
	// liveness probes, built from http on first use (probeClient).
	probeOnce sync.Once
	probeHTTP *http.Client
}

func NewClient(transport *Transport, session tokenSession, opts ...ClientOption) *Client {
	c := &Client{
		transport:        transport,
		session:          session,
		http:             defaultHTTPClient(),
		uploads:          newTransferPool(defaultUploadWorkers, minUploadWorkers, maxUploadWorkers),
		bundleUploads:    newTransferPool(defaultBundleWorkers, minBundleWorkers, maxBundleWorkers),
		downloads:        newTransferPool(defaultDownloadWorkers, minDownloadWorkers, maxDownloadWorkers),
		retry:            defaultRetryPolicy,
		stallTimeout:     defaultStallTimeout,
		peerStallTimeout: defaultPeerStallTimeout,
		confirmSlots:     make(chan struct{}, maxConcurrentConfirms),
	}
	c.uploads.name, c.bundleUploads.name, c.downloads.name = "upload", "bundle upload", "download"
	for _, opt := range opts {
		opt(c)
	}
	c.downloads.prober = newLinkProber(c.sendProbe)
	c.downloads.prober.onAlive = c.downloads.wakeGuards
	return c
}

// SetUploadWorkers pins the concurrent chunk upload limit at runtime and
// disables automatic tuning of uploads.
func (c *Client) SetUploadWorkers(workers int) {
	c.pinUploads(workers)
}

// pinUploads pins both upload pools: a pinned upload limit is one number,
// whichever way the server takes the chunks.
func (c *Client) pinUploads(workers int) {
	c.uploads.pin(workers)
	c.bundleUploads.pin(workers)
}

// SetDownloadWorkers pins the concurrent chunk download limit at runtime and
// disables automatic tuning of downloads.
func (c *Client) SetDownloadWorkers(workers int) {
	c.downloads.pin(workers)
}

func (c *Client) Connect(ctx context.Context, host string) error {
	return c.transport.Connect(host, grpc.WithUnaryInterceptor(c.unaryAuthInterceptor()))
}

func (c *Client) Close() error {
	return c.transport.Close()
}

// Address reports the address (with scheme) the client is connected to.
func (c *Client) Address() string {
	return c.transport.URL()
}

// ServiceClient returns the typed gRPC client over the transport's
// authenticated connection. Connect must have been called first.
func (c *Client) ServiceClient() (pb.NipaServiceClient, error) {
	return c.transport.NipaServiceClient()
}

func (c *Client) LoginWithUsernamePassword(ctx context.Context, host, username, password string) (*domain.LoginResult, error) {
	return c.transport.LoginWithUsernamePassword(ctx, host, username, password)
}

func (c *Client) CompleteLoginMFA(ctx context.Context, host, challenge, code string) (*domain.LoginResult, error) {
	return c.transport.CompleteLoginMFA(ctx, host, challenge, code)
}

func (c *Client) LoginWithRefreshToken(ctx context.Context, host, refreshToken string) (*domain.LoginResult, error) {
	return c.transport.LoginWithRefreshToken(ctx, host, refreshToken)
}

func (c *Client) BeginLoginSSHKey(ctx context.Context, host, email string) (*domain.SSHKeyChallenge, error) {
	return c.transport.BeginLoginSSHKey(ctx, host, email)
}

func (c *Client) CompleteLoginSSHKey(ctx context.Context, host, email, nonce string, publicKey, signature []byte) (*domain.LoginResult, error) {
	return c.transport.CompleteLoginSSHKey(ctx, host, email, nonce, publicKey, signature)
}

func (c *Client) unaryAuthInterceptor() grpc.UnaryClientInterceptor {
	return func(
		ctx context.Context,
		method string,
		req, reply any,
		cc *grpc.ClientConn,
		invoker grpc.UnaryInvoker,
		opts ...grpc.CallOption,
	) error {
		if method == "/greet.NipaService/LoginWithRefreshToken" {
			return c.invokeWithThrottleRetry(ctx, func() error {
				return invoker(ctx, method, req, reply, cc, opts...)
			})
		}
		if method == "/greet.NipaService/GetMaintenanceStatus" {
			if token, err := c.session.AccessToken(ctx, c.transport.URL()); err == nil && token != "" {
				ctx = withBearerToken(ctx, token)
			}
			return invoker(ctx, method, req, reply, cc, opts...)
		}
		if method == "/greet.NipaService/LoginWithUsernamePassword" ||
			method == "/greet.NipaService/BeginLoginSSHKey" ||
			method == "/greet.NipaService/CompleteLoginSSHKey" ||
			method == "/greet.NipaService/CompleteLoginMFA" ||
			method == "/greet.NipaService/GetServerVersion" {
			return invoker(ctx, method, req, reply, cc, opts...)
		}

		return c.invokeWithThrottleRetry(ctx, func() error {
			return c.invokeAuthed(ctx, method, req, reply, cc, invoker, opts...)
		})
	}
}

func (c *Client) invokeAuthed(ctx context.Context, method string, req, reply any, cc *grpc.ClientConn, invoker grpc.UnaryInvoker, opts ...grpc.CallOption) error {
	return c.callAuthed(ctx, func(authCtx context.Context) error {
		return invoker(authCtx, method, req, reply, cc, opts...)
	})
}

// callAuthed runs call with the bearer token and repeats it once with a
// refreshed token when the server rejects the first one.
func (c *Client) callAuthed(ctx context.Context, call func(context.Context) error) error {
	accToken, err := c.session.AccessToken(ctx, c.transport.URL())
	if err != nil {
		return status.Error(codes.Unauthenticated, "unable to get access token")
	}
	err = call(withBearerToken(ctx, accToken))
	if status.Code(err) != codes.Unauthenticated {
		return err
	}

	accToken, err = c.session.Refresh(ctx, c.transport.URL())
	if err != nil {
		return err
	}
	return call(withBearerToken(ctx, accToken))
}

func (c *Client) GetDefaultBranch(ctx context.Context, org, project string) (*serverDomain.Branch, error) {
	client, err := c.transport.NipaServiceClient()
	if err != nil {
		return nil, err
	}
	res, err := client.GetDefaultBranch(ctx, &pb.GetDefaultBranchRequest{
		Context: &pb.ProjectContext{Org: org, Project: project},
	})
	if err != nil {
		return nil, toDomainError(err)
	}
	return toServerBranch(res.GetBranch()), nil
}

func (c *Client) GetBranchByName(ctx context.Context, org, project, name string) (*serverDomain.Branch, error) {
	client, err := c.transport.NipaServiceClient()
	if err != nil {
		return nil, err
	}
	res, err := client.GetBranchByName(ctx, &pb.GetBranchByNameRequest{
		Context: &pb.ProjectContext{Org: org, Project: project},
		Name:    name,
	})
	if err != nil {
		return nil, toDomainError(err)
	}
	return toServerBranch(res.GetBranch()), nil
}

func (c *Client) ListBranches(ctx context.Context, org, project string) ([]*serverDomain.Branch, error) {
	client, err := c.transport.NipaServiceClient()
	if err != nil {
		return nil, err
	}
	res, err := client.GetListBranch(ctx, &pb.GetListBranchRequest{
		Context: &pb.ProjectContext{Org: org, Project: project},
		Limit:   100,
	})
	if err != nil {
		return nil, toDomainError(err)
	}
	branches := make([]*serverDomain.Branch, 0, len(res.GetBranches()))
	for _, b := range res.GetBranches() {
		if sb := toServerBranch(b); sb != nil {
			branches = append(branches, sb)
		}
	}
	return branches, nil
}

func (c *Client) GetCommitLog(ctx context.Context, org, project, branch string, startCommitID *snow.ID, limit int) ([]*serverDomain.CommitLogEntry, error) {
	client, err := c.transport.NipaServiceClient()
	if err != nil {
		return nil, err
	}
	var startID *string
	if startCommitID != nil {
		s := startCommitID.Base36()
		startID = &s
	}
	res, err := client.GetCommitLog(ctx, &pb.GetCommitLogRequest{
		Context:       &pb.ProjectContext{Org: org, Project: project},
		Branch:        branch,
		StartCommitId: startID,
		Limit:         int32(limit),
	})
	if err != nil {
		return nil, toDomainError(err)
	}
	entries := make([]*serverDomain.CommitLogEntry, 0, len(res.GetCommits()))
	for _, e := range res.GetCommits() {
		if se := toServerCommitLogEntry(e); se != nil {
			entries = append(entries, se)
		}
	}
	return entries, nil
}

// GetPathCommitLog lists the commits of rev (branch name or commit id) that
// changed path, newest first. The server scans at most 500 commits.
func (c *Client) GetPathCommitLog(ctx context.Context, org, project, rev, path string, limit int) ([]*serverDomain.CommitLogEntry, error) {
	client, err := c.transport.NipaServiceClient()
	if err != nil {
		return nil, err
	}
	res, err := client.GetCommitLog(ctx, &pb.GetCommitLogRequest{
		Context: &pb.ProjectContext{Org: org, Project: project},
		Branch:  rev,
		Limit:   int32(limit),
		Path:    path,
	})
	if err != nil {
		return nil, toDomainError(err)
	}
	entries := make([]*serverDomain.CommitLogEntry, 0, len(res.GetCommits()))
	for _, e := range res.GetCommits() {
		if se := toServerCommitLogEntry(e); se != nil {
			entries = append(entries, se)
		}
	}
	return entries, nil
}

// GetCommitDirManifest returns the files of one directory of a commit: the
// root's own files for "", otherwise the directory's subtree.
func (c *Client) GetCommitDirManifest(ctx context.Context, org, project, commitID, dir string) (*serverDomain.TreeNode, error) {
	req := &pb.GetTreeManifestRequest{
		Context:  &pb.ProjectContext{Org: org, Project: project},
		CommitId: &commitID,
	}
	if dir != "" {
		req.Paths = []string{dir}
		req.Recursive = true
	}
	return c.treeManifest(ctx, req)
}

func (c *Client) CreateBranch(ctx context.Context, org, project, name, fromBranch, fromCommitID, fromCommitHash string) (*serverDomain.Branch, error) {
	client, err := c.transport.NipaServiceClient()
	if err != nil {
		return nil, err
	}
	res, err := client.CreateBranch(ctx, &pb.CreateBranchRequest{
		Context:        &pb.ProjectContext{Org: org, Project: project},
		Name:           name,
		FromBranch:     fromBranch,
		FromCommitId:   fromCommitID,
		FromCommitHash: fromCommitHash,
	})
	if err != nil {
		return nil, toDomainError(err)
	}
	return toServerBranch(res.GetBranch()), nil
}

func (c *Client) DeleteBranch(ctx context.Context, org, project, name string) error {
	client, err := c.transport.NipaServiceClient()
	if err != nil {
		return err
	}
	_, err = client.DeleteBranch(ctx, &pb.DeleteBranchRequest{
		Context: &pb.ProjectContext{Org: org, Project: project},
		Name:    name,
	})
	return toDomainError(err)
}

func (c *Client) GetTreeNodeManifest(ctx context.Context, org, project, branch string, paths []string) (*serverDomain.TreeNode, error) {
	return c.treeManifest(ctx, &pb.GetTreeManifestRequest{
		Context:   &pb.ProjectContext{Org: org, Project: project},
		Branch:    branch,
		Paths:     paths,
		Recursive: true,
	})
}

func (c *Client) GetCommitTreeManifest(ctx context.Context, org, project, commitID string, paths []string) (*serverDomain.TreeNode, error) {
	return c.treeManifest(ctx, &pb.GetTreeManifestRequest{
		Context:   &pb.ProjectContext{Org: org, Project: project},
		CommitId:  &commitID,
		Paths:     paths,
		Recursive: true,
	})
}

func (c *Client) authedContext(ctx context.Context) (context.Context, error) {
	accToken, err := c.session.AccessToken(ctx, c.transport.URL())
	if err != nil {
		return nil, status.Error(codes.Unauthenticated, "unable to get access token")
	}
	return withBearerToken(ctx, accToken), nil
}

// withBearerToken replaces any authorization metadata on ctx so a stale token
// can never precede the fresh one (the server authenticates with the first
// authorization header it receives).
func withBearerToken(ctx context.Context, token string) context.Context {
	outgoing, _ := metadata.FromOutgoingContext(ctx)
	if outgoing == nil {
		outgoing = metadata.MD{}
	}
	outgoing = outgoing.Copy()
	outgoing.Set("authorization", "Bearer "+token)
	return metadata.NewOutgoingContext(ctx, outgoing)
}

// intToPBFileMode classifies a Unix permission (PushFile.Mode, as produced by
// the push scan and git import) with the same bit rule the status path uses
// (serverDomain.ClassifyPerm); only the 0o777 bits count. There are no decimal
// "444"/"755" producers, and matching them would misclassify real permissions
// (decimal 444 is 0o674, which is executable).
func intToPBFileMode(mode int) pb.FileMode {
	return pb.FileMode(serverDomain.ClassifyPerm(fs.FileMode(uint32(mode))))
}

func toServerBranch(pbBranch *pb.Branch) *serverDomain.Branch {
	if pbBranch == nil {
		return nil
	}
	id, _ := snow.ParseBase36(pbBranch.GetId())
	var commitID *snow.ID
	if cid, err := snow.ParseBase36(pbBranch.GetCommitId()); err == nil && pbBranch.GetCommitId() != "" {
		commitID = &cid
	}
	return &serverDomain.Branch{
		ID:                    id,
		Name:                  pbBranch.GetName(),
		IsProtected:           pbBranch.GetIsProtected(),
		RequiredApprovals:     pbBranch.GetRequiredApprovals(),
		DismissStaleApprovals: pbBranch.GetDismissStaleApprovals(),
		IsDefault:             pbBranch.GetIsDefault(),
		CommitID:              commitID,
		UpdatedAt:             pbBranch.GetUpdatedAt().AsTime(),
		CreatedAt:             pbBranch.GetCreatedAt().AsTime(),
	}
}

func toServerCommitLogEntry(e *pb.CommitLogEntry) *serverDomain.CommitLogEntry {
	if e == nil {
		return nil
	}
	id, _ := snow.ParseBase36(e.GetCommitId())
	hash, _ := decodeHash(e.GetCommitHash())
	var parent1ID, parent2ID *snow.ID
	if p, err := snow.ParseBase36(e.GetParent_1Id()); err == nil && e.GetParent_1Id() != "" {
		parent1ID = &p
	}
	if p, err := snow.ParseBase36(e.GetParent_2Id()); err == nil && e.GetParent_2Id() != "" {
		parent2ID = &p
	}
	return &serverDomain.CommitLogEntry{
		Commit: serverDomain.Commit{
			ID:        id,
			Hash:      hash,
			Parent1ID: parent1ID,
			Parent2ID: parent2ID,
			Message:   e.GetMessage(),
			CreatedAt: e.GetCreatedAt().AsTime(),
			Origin:    e.GetOrigin(),
		},
		AuthorName:  e.GetAuthorName(),
		AuthorEmail: e.GetAuthorEmail(),
		IssueKeys:   toIssueKeys(e.GetIssueKeys()),
	}
}

func toServerTreeNode(manifest *pb.TreeManifest) *serverDomain.TreeNode {
	if manifest == nil {
		return nil
	}
	node := &serverDomain.TreeNode{
		Name:         manifest.GetPath(),
		TreeChildren: make([]*serverDomain.TreeNode, 0, len(manifest.GetSubTrees())),
		FileChildren: make([]*serverDomain.File, 0, len(manifest.GetFiles())),
	}
	if hash, err := decodeHash(manifest.GetTreeHash()); err == nil {
		node.Hash = hash
	}
	for _, sub := range manifest.GetSubTrees() {
		node.TreeChildren = append(node.TreeChildren, toServerTreeNode(sub))
	}
	for _, f := range manifest.GetFiles() {
		node.FileChildren = append(node.FileChildren, toServerFile(f))
	}
	return node
}

func toServerFile(node *pb.FileNode) *serverDomain.File {
	if node == nil {
		return nil
	}
	file := &serverDomain.File{
		Name:      node.GetPath(),
		Mode:      int(node.GetMode()),
		SizeBytes: node.GetSizeBytes(),
		IsBinary:  node.GetIsBinary(),
		Encoding:  node.GetEncoding(),
	}
	sizes := node.GetChunkSizes()
	if len(sizes) != len(node.GetChunkHashes()) {
		sizes = nil
	}
	var hashes []serverDomain.Hash
	for i, h := range node.GetChunkHashes() {
		if hash, err := decodeHash(h); err == nil {
			hashes = append(hashes, hash)
			chunk := serverDomain.Chunk{Hash: hash}
			if sizes != nil {
				chunk.SizeBytes = sizes[i]
			}
			file.Chunks = append(file.Chunks, chunk)
		}
	}
	file.Hash = chunker.FileHash(hashes)
	return file
}

func decodeHash(s string) (serverDomain.Hash, error) {
	var h serverDomain.Hash
	if len(s) != hex.EncodedLen(len(h)) {
		return h, errors.New("invalid hash length")
	}
	_, err := hex.Decode(h[:], []byte(s))
	return h, err
}

func toDomainError(err error) error {
	if err == nil || isDomainError(err) {
		return err
	}
	if refused, ok := maintenanceError(err); ok {
		return refused
	}
	st, ok := status.FromError(err)
	if !ok {
		return err
	}
	switch st.Code() {
	case codes.NotFound:
		return &domain.Error{Code: 404, Message: st.Message()}
	case codes.InvalidArgument:
		return &domain.Error{Code: 400, Message: st.Message()}
	case codes.Unauthenticated:
		return &domain.Error{Code: 401, Message: st.Message(), Hint: "authentication failed or the stored session expired"}
	case codes.PermissionDenied:
		return &domain.Error{Code: 403, Message: st.Message()}
	case codes.FailedPrecondition:
		return &domain.Error{Code: 409, Message: st.Message()}
	case codes.ResourceExhausted:
		if strings.HasPrefix(st.Message(), serverDomain.RateLimitMessage) {
			return &domain.Error{Code: 429, Message: st.Message()}
		}
		return &domain.Error{Code: 402, Message: st.Message()}
	default:
		return err
	}
}
