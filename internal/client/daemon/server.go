package daemon

import (
	"context"
	"fmt"
	"net"
	"os"
	"strconv"
	"sync"
	"time"

	clientDomain "github.com/nipalab/nipa/internal/client/domain"
	"github.com/nipalab/nipa/internal/client/grpc/daemonpb"
	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/metadata"
	"google.golang.org/grpc/status"
)

// EnvPort pins the daemon loopback port; 0 picks a free port.
const EnvPort = "NIPA_DAEMON_PORT"

// EnvEventInterval overrides the WatchEvents poll interval (a Go duration),
// for tests that cannot wait for the 15 s minimum.
const EnvEventInterval = "NIPA_DAEMON_EVENT_INTERVAL"

// MaxMessageBytes bounds one loopback gRPC message in either direction;
// status and push plans of large clones exceed the 4 MiB gRPC default.
const MaxMessageBytes = 256 << 20

// LoginInput is one sign-in step: a password (with an optional two-factor
// code) or, when Challenge is set, the code that finishes that challenge.
type LoginInput struct {
	Host      string
	Username  string
	Password  string
	OTP       string
	Challenge string
}

// LoginFunc stores credentials for host so the daemon owns the session. It
// returns the challenge when the account still needs a two-factor code.
type LoginFunc func(ctx context.Context, in LoginInput) (*clientDomain.MFAChallenge, error)

type passwordAuth interface {
	StartPasswordLogin(ctx context.Context, address, username, password, otp string) (*clientDomain.MFAChallenge, error)
	CompleteLoginMFA(ctx context.Context, address, username, challenge, code string) error
}

// PasswordLogin adapts a password login usecase to a LoginFunc.
func PasswordLogin(auth passwordAuth) LoginFunc {
	return func(ctx context.Context, in LoginInput) (*clientDomain.MFAChallenge, error) {
		if in.Challenge != "" {
			return nil, auth.CompleteLoginMFA(ctx, in.Host, in.Username, in.Challenge, in.OTP)
		}
		return auth.StartPasswordLogin(ctx, in.Host, in.Username, in.Password, in.OTP)
	}
}

// Options configures a daemon Server.
type Options struct {
	EndpointPath string // discovery file; defaults to EndpointPath()
	Port         int    // loopback port; 0 uses NIPA_DAEMON_PORT or a free port
	JSONPort     int    // JSON bridge port; 0 uses NIPA_DAEMON_JSON_PORT or a free port
	Version      string // defaults to Version
	Login        LoginFunc
	Runners      Runners // per-root long-operation usecase factories
	Accounts     Accounts
	// Externals runs the externals RPCs, the externals step of Update,
	// Switch and Clone and the externals array of Status; nil disables them.
	Externals  ExternalsRunner
	PruneQuiet time.Duration // quiet period before GUI reads are pruned from the cache; defaults to 30 s
	// ThumbnailCacheDir holds rendered thumbnails; empty uses
	// thumbcache.DefaultDir ($NIPA_THUMBNAIL_CACHE_DIR or <user cache>/nipa/thumbs).
	ThumbnailCacheDir string
	// PreviewCacheBytes bounds the in-memory cache of rendered previews,
	// image compare summaries and multi-surface texture bytes that lets the
	// image viewer switch level, face or threshold without decoding again.
	// Zero uses 256 MiB; a negative value disables the cache.
	PreviewCacheBytes int64
}

// Server hosts the loopback gRPC API for GUI clients. It owns no working-copy
// state yet: phase 2 only covers discovery, auth and lifecycle.
type Server struct {
	daemonpb.UnimplementedNipaDaemonServer

	endpointPath string
	version      string
	token        string
	pid          int
	login        LoginFunc
	accounts     Accounts
	externals    ExternalsRunner

	listener net.Listener
	grpc     *grpc.Server
	bridge   *jsonBridge
	repos    *registry
	thumbs   *thumbnails
	previews *previewCache
	ready    chan struct{}
	stop     chan struct{}
	stopOnce sync.Once

	eventEvery time.Duration
}

var _ daemonpb.NipaDaemonServer = (*Server)(nil)

// NewServer binds the loopback listener and prepares the gRPC service. The
// endpoint file is published by Serve, so clients only discover daemons that
// are actually serving.
func NewServer(opts Options) (*Server, error) {
	endpointPath := opts.EndpointPath
	if endpointPath == "" {
		path, err := EndpointPath()
		if err != nil {
			return nil, err
		}
		endpointPath = path
	}
	port, err := resolvePort(opts.Port, EnvPort)
	if err != nil {
		return nil, err
	}
	jsonPort, err := resolvePort(opts.JSONPort, EnvJSONPort)
	if err != nil {
		return nil, err
	}
	version := opts.Version
	if version == "" {
		version = Version
	}
	var eventEvery time.Duration
	if raw := os.Getenv(EnvEventInterval); raw != "" {
		parsed, err := time.ParseDuration(raw)
		if err != nil || parsed <= 0 {
			return nil, clientDomain.NewUserError(fmt.Sprintf("invalid %s %q", EnvEventInterval, raw))
		}
		eventEvery = parsed
	}
	token, err := newToken()
	if err != nil {
		return nil, err
	}
	listener, err := net.Listen("tcp", fmt.Sprintf("127.0.0.1:%d", port))
	if err != nil {
		return nil, err
	}
	jsonListener, err := net.Listen("tcp", fmt.Sprintf("127.0.0.1:%d", jsonPort))
	if err != nil {
		_ = listener.Close()
		return nil, err
	}

	s := &Server{
		endpointPath: endpointPath,
		version:      version,
		token:        token,
		pid:          os.Getpid(),
		login:        opts.Login,
		accounts:     opts.Accounts,
		externals:    opts.Externals,
		listener:     listener,
		repos:        newRegistry(opts.Runners),
		thumbs:       newThumbnails(opts.ThumbnailCacheDir),
		previews:     newPreviewCache(opts.PreviewCacheBytes),
		ready:        make(chan struct{}),
		stop:         make(chan struct{}),
		eventEvery:   eventEvery,
	}
	s.repos.pruneQuiet = opts.PruneQuiet
	s.grpc = grpc.NewServer(
		grpc.MaxRecvMsgSize(MaxMessageBytes),
		grpc.MaxSendMsgSize(MaxMessageBytes),
		grpc.UnaryInterceptor(s.unaryAuth),
		grpc.StreamInterceptor(s.streamAuth),
	)
	daemonpb.RegisterNipaDaemonServer(s.grpc, s)
	s.bridge, err = newJSONBridge(jsonListener, listener.Addr().String())
	if err != nil {
		_ = listener.Close()
		_ = jsonListener.Close()
		return nil, err
	}
	return s, nil
}

func resolvePort(explicit int, env string) (int, error) {
	if explicit != 0 {
		return explicit, nil
	}
	raw := os.Getenv(env)
	if raw == "" {
		return 0, nil
	}
	parsed, err := strconv.Atoi(raw)
	if err != nil || parsed < 0 || parsed > 65535 {
		return 0, clientDomain.NewUserError(fmt.Sprintf("invalid %s %q", env, raw))
	}
	return parsed, nil
}

// Endpoint describes the bound loopback endpoint.
func (s *Server) Endpoint() Endpoint {
	port := 0
	if addr, ok := s.listener.Addr().(*net.TCPAddr); ok {
		port = addr.Port
	}
	return Endpoint{PID: s.pid, Port: port, JSONPort: s.bridge.port(), Token: s.token, Version: s.version}
}

// Ready is closed once the endpoint file is published and gRPC is serving.
func (s *Server) Ready() <-chan struct{} {
	return s.ready
}

// Serve publishes the endpoint and serves until ctx is cancelled, Stop is
// called, or the gRPC server stops on its own. The endpoint file is removed
// only if it still holds this daemon's token.
func (s *Server) Serve(ctx context.Context) error {
	if existing, err := ReadEndpoint(s.endpointPath); err == nil {
		if existing.PID != s.pid && ProcessAlive(existing.PID) {
			return clientDomain.NewUserError(fmt.Sprintf("nipa daemon already running (pid %d, port %d)", existing.PID, existing.Port))
		}
	}
	if err := WriteEndpoint(s.endpointPath, s.Endpoint()); err != nil {
		return err
	}
	close(s.ready)

	serveErr := make(chan error, 1)
	go func() { serveErr <- s.grpc.Serve(s.listener) }()
	bridgeErr := make(chan error, 1)
	go func() { bridgeErr <- s.bridge.serve() }()

	select {
	case <-ctx.Done():
	case <-s.stop:
	case err := <-serveErr:
		s.bridge.close()
		_ = RemoveEndpoint(s.endpointPath, s.token)
		s.repos.closeAll()
		return err
	case err := <-bridgeErr:
		if err != nil {
			s.bridge.close()
			s.grpc.GracefulStop()
			<-serveErr //nolint:errcheck // waits for Serve to return; the bridge error is the one reported
			s.repos.closeAll()
			_ = RemoveEndpoint(s.endpointPath, s.token)
			return fmt.Errorf("json bridge: %w", err)
		}
	}

	s.Stop()
	s.bridge.close()
	s.grpc.GracefulStop()
	<-serveErr //nolint:errcheck // waits for Serve to return, which is nil after GracefulStop
	s.repos.closeAll()
	return RemoveEndpoint(s.endpointPath, s.token)
}

// Stop requests a graceful shutdown; it is safe to call multiple times and
// from RPC handlers.
func (s *Server) Stop() {
	s.stopOnce.Do(func() { close(s.stop) })
}

// Ping reports liveness and version; clients use it as the discovery handshake.
func (s *Server) Ping(context.Context, *daemonpb.PingRequest) (*daemonpb.PingResponse, error) {
	return &daemonpb.PingResponse{Version: s.version, Pid: int32(s.pid)}, nil
}

// Login stores credentials for host via the configured LoginFunc. The daemon
// never prompts: rejected credentials surface as RPC errors, a two-factor
// challenge as mfa_required, and the GUI owns the dialog.
func (s *Server) Login(ctx context.Context, req *daemonpb.LoginRequest) (*daemonpb.LoginResponse, error) {
	if s.login == nil {
		return nil, status.Error(codes.FailedPrecondition, "login is not configured")
	}
	challenge, err := s.login(ctx, LoginInput{
		Host:      req.GetHost(),
		Username:  req.GetUsername(),
		Password:  req.GetPassword(),
		OTP:       req.GetOtp(),
		Challenge: req.GetMfaChallenge(),
	})
	if err != nil {
		return nil, toStatusError(err)
	}
	if challenge == nil {
		return &daemonpb.LoginResponse{}, nil
	}
	return &daemonpb.LoginResponse{
		MfaRequired:  true,
		MfaChallenge: challenge.Challenge,
		ExpiresIn:    int32(challenge.ExpiresIn),
	}, nil
}

// Shutdown stops the daemon gracefully.
func (s *Server) Shutdown(context.Context, *daemonpb.ShutdownRequest) (*daemonpb.ShutdownResponse, error) {
	s.Stop()
	return &daemonpb.ShutdownResponse{}, nil
}

func (s *Server) unaryAuth(
	ctx context.Context,
	req any,
	_ *grpc.UnaryServerInfo,
	handler grpc.UnaryHandler,
) (any, error) {
	if !s.tokenValid(ctx) {
		return nil, status.Error(codes.Unauthenticated, "invalid daemon token")
	}
	return handler(ctx, req)
}

func (s *Server) streamAuth(
	srv any,
	stream grpc.ServerStream,
	_ *grpc.StreamServerInfo,
	handler grpc.StreamHandler,
) error {
	if !s.tokenValid(stream.Context()) {
		return status.Error(codes.Unauthenticated, "invalid daemon token")
	}
	return handler(srv, stream)
}

func (s *Server) tokenValid(ctx context.Context) bool {
	md, ok := metadata.FromIncomingContext(ctx)
	if !ok {
		return false
	}
	for _, presented := range md.Get(TokenHeader) {
		if VerifyToken(s.token, presented) {
			return true
		}
	}
	return false
}
