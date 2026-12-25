package daemon

import (
	"context"
	"fmt"
	"net"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/credentials/insecure"
	"google.golang.org/grpc/metadata"
	"google.golang.org/grpc/status"

	clientDomain "github.com/nipalab/nipa/internal/client/domain"
	"github.com/nipalab/nipa/internal/client/grpc/daemonpb"
)

type testServer struct {
	*Server
	client daemonpb.NipaDaemonClient
	done   chan error
}

func startTestServer(t *testing.T, opts Options) *testServer {
	t.Helper()
	if opts.EndpointPath == "" {
		opts.EndpointPath = filepath.Join(t.TempDir(), "daemon.json")
	}
	srv, err := NewServer(opts)
	require.NoError(t, err)

	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() { done <- srv.Serve(ctx) }()
	select {
	case <-srv.Ready():
	case err := <-done:
		t.Fatalf("server exited before ready: %v", err)
	}

	conn, err := grpc.NewClient(
		fmt.Sprintf("127.0.0.1:%d", srv.Endpoint().Port),
		grpc.WithTransportCredentials(insecure.NewCredentials()),
	)
	require.NoError(t, err)
	t.Cleanup(func() {
		_ = conn.Close()
		srv.Stop()
		cancel()
		select {
		case err := <-done:
			if err != nil {
				t.Errorf("serve returned %v after a clean stop", err)
			}
		case <-time.After(5 * time.Second):
			t.Error("server did not stop")
		}
	})
	return &testServer{Server: srv, client: daemonpb.NewNipaDaemonClient(conn), done: done}
}

func authed(ctx context.Context, token string) context.Context {
	return metadata.AppendToOutgoingContext(ctx, TokenHeader, token)
}

func TestServer_PingRequiresToken(t *testing.T) {
	srv := startTestServer(t, Options{Version: "1.2.3"})

	_, err := srv.client.Ping(context.Background(), &daemonpb.PingRequest{})
	require.Equal(t, codes.Unauthenticated, status.Code(err), "missing token must be rejected")

	res, err := srv.client.Ping(authed(context.Background(), srv.Endpoint().Token), &daemonpb.PingRequest{})
	require.NoError(t, err)
	require.Equal(t, "1.2.3", res.GetVersion())
	require.Equal(t, int32(os.Getpid()), res.GetPid())
}

func TestServer_Login(t *testing.T) {
	var got LoginInput
	srv := startTestServer(t, Options{
		Login: func(_ context.Context, in LoginInput) (*clientDomain.MFAChallenge, error) {
			got = in
			return nil, nil
		},
	})

	ctx := authed(context.Background(), srv.Endpoint().Token)
	res, err := srv.client.Login(ctx, &daemonpb.LoginRequest{
		Host:     "nipa.example.com",
		Username: "alice",
		Password: "hunter2",
	})
	require.NoError(t, err)
	require.False(t, res.GetMfaRequired())
	require.Equal(t, LoginInput{Host: "nipa.example.com", Username: "alice", Password: "hunter2"}, got)
}

func TestServer_LoginMFAChallenge(t *testing.T) {
	var got []LoginInput
	srv := startTestServer(t, Options{
		Login: func(_ context.Context, in LoginInput) (*clientDomain.MFAChallenge, error) {
			got = append(got, in)
			if in.Challenge == "" {
				return &clientDomain.MFAChallenge{Challenge: "ch-1", ExpiresIn: 300}, nil
			}
			return nil, nil
		},
	})

	ctx := authed(context.Background(), srv.Endpoint().Token)
	res, err := srv.client.Login(ctx, &daemonpb.LoginRequest{Host: "h", Username: "alice", Password: "pw"})
	require.NoError(t, err)
	require.True(t, res.GetMfaRequired())
	require.Equal(t, "ch-1", res.GetMfaChallenge())
	require.Equal(t, int32(300), res.GetExpiresIn())

	res, err = srv.client.Login(ctx, &daemonpb.LoginRequest{Host: "h", Username: "alice", Otp: "123456", MfaChallenge: "ch-1"})
	require.NoError(t, err)
	require.False(t, res.GetMfaRequired())
	require.Equal(t, LoginInput{Host: "h", Username: "alice", OTP: "123456", Challenge: "ch-1"}, got[1])
}

func TestServer_LoginErrorIsMapped(t *testing.T) {
	srv := startTestServer(t, Options{
		Login: func(context.Context, LoginInput) (*clientDomain.MFAChallenge, error) {
			return nil, clientDomain.NewTokenError("bad credentials")
		},
	})

	ctx := authed(context.Background(), srv.Endpoint().Token)
	_, err := srv.client.Login(ctx, &daemonpb.LoginRequest{Host: "h", Username: "u", Password: "p"})
	require.Equal(t, codes.Unauthenticated, status.Code(err))
	require.Contains(t, status.Convert(err).Message(), "bad credentials")
}

type stubPasswordAuth struct {
	started   []string
	completed []string
	challenge *clientDomain.MFAChallenge
}

func (s *stubPasswordAuth) StartPasswordLogin(_ context.Context, address, username, password, otp string) (*clientDomain.MFAChallenge, error) {
	s.started = append(s.started, address, username, password, otp)
	return s.challenge, nil
}

func (s *stubPasswordAuth) CompleteLoginMFA(_ context.Context, address, username, challenge, code string) error {
	s.completed = append(s.completed, address, username, challenge, code)
	return nil
}

func TestPasswordLogin(t *testing.T) {
	auth := &stubPasswordAuth{challenge: &clientDomain.MFAChallenge{Challenge: "ch"}}
	login := PasswordLogin(auth)

	challenge, err := login(context.Background(), LoginInput{Host: "h", Username: "alice", Password: "pw", OTP: "1"})
	require.NoError(t, err)
	require.Equal(t, "ch", challenge.Challenge)
	require.Equal(t, []string{"h", "alice", "pw", "1"}, auth.started)

	challenge, err = login(context.Background(), LoginInput{Host: "h", Username: "alice", Password: "ignored", OTP: "2", Challenge: "ch"})
	require.NoError(t, err)
	require.Nil(t, challenge)
	require.Equal(t, []string{"h", "alice", "ch", "2"}, auth.completed)
	require.Len(t, auth.started, 4)
}

func TestServer_LoginWithoutHandler(t *testing.T) {
	srv := startTestServer(t, Options{})

	ctx := authed(context.Background(), srv.Endpoint().Token)
	_, err := srv.client.Login(ctx, &daemonpb.LoginRequest{Host: "h", Username: "u", Password: "p"})
	require.Equal(t, codes.FailedPrecondition, status.Code(err))
}

func TestServer_ShutdownRemovesEndpoint(t *testing.T) {
	srv := startTestServer(t, Options{})

	_, err := ReadEndpoint(srv.endpointPath)
	require.NoError(t, err, "the endpoint file is published while serving")

	ctx := authed(context.Background(), srv.Endpoint().Token)
	_, err = srv.client.Shutdown(ctx, &daemonpb.ShutdownRequest{})
	require.NoError(t, err)

	require.Eventually(t, func() bool {
		_, err := ReadEndpoint(srv.endpointPath)
		return err != nil
	}, 5*time.Second, 10*time.Millisecond, "the endpoint file must be removed on shutdown")
}

// otherServer is a second daemon on the endpoint file of another.
func otherServer(t *testing.T, path string) *Server {
	t.Helper()
	srv, err := NewServer(Options{EndpointPath: path})
	require.NoError(t, err)
	t.Cleanup(func() {
		srv.Stop()
		_ = srv.listener.Close()
		srv.bridge.close()
	})
	return srv
}

// recordAs writes ep as the record of a live process other than this one.
func recordAs(t *testing.T, path string, ep Endpoint) {
	t.Helper()
	ep.PID = os.Getppid()
	require.True(t, ProcessAlive(ep.PID))
	require.NoError(t, WriteEndpoint(path, ep))
}

func TestServer_ServeRejectsLiveDaemon(t *testing.T) {
	live := startTestServer(t, Options{})
	path := filepath.Join(t.TempDir(), "daemon.json")
	recordAs(t, path, live.Endpoint())

	err := otherServer(t, path).Serve(context.Background())
	require.ErrorContains(t, err, "already running")
	ep, err := ReadEndpoint(path)
	require.NoError(t, err)
	require.Equal(t, live.Endpoint().Token, ep.Token, "the record of the live daemon stays")
}

// The record of a killed daemon names a process id the system has given to
// another program since: nothing, something else, or a daemon with another
// token is at its port.
func TestServer_ServeReplacesStaleRecord(t *testing.T) {
	closed, err := net.Listen("tcp", "127.0.0.1:0")
	require.NoError(t, err)
	closedPort := closed.Addr().(*net.TCPAddr).Port
	require.NoError(t, closed.Close())
	silent, err := net.Listen("tcp", "127.0.0.1:0")
	require.NoError(t, err)
	defer func() { _ = silent.Close() }()
	other := startTestServer(t, Options{})

	old := runningPingTimeout
	runningPingTimeout = 300 * time.Millisecond
	defer func() { runningPingTimeout = old }()
	for name, ep := range map[string]Endpoint{
		"nobody listens":    {Port: closedPort, Token: "gone"},
		"never answers":     {Port: silent.Addr().(*net.TCPAddr).Port, Token: "gone"},
		"another daemon":    {Port: other.Endpoint().Port, Token: "gone"},
		"no port, no token": {},
		"no token":          {Port: other.Endpoint().Port},
	} {
		t.Run(name, func(t *testing.T) {
			path := filepath.Join(t.TempDir(), "daemon.json")
			recordAs(t, path, ep)
			srv := startTestServer(t, Options{EndpointPath: path})
			got, err := ReadEndpoint(path)
			require.NoError(t, err)
			require.Equal(t, srv.Endpoint().Token, got.Token)
		})
	}
}

// A daemon that is slow to answer is waited for and keeps its place.
func TestServer_ServeWaitsForSlowDaemon(t *testing.T) {
	slow := otherServer(t, filepath.Join(t.TempDir(), "slow.json"))
	path := filepath.Join(t.TempDir(), "daemon.json")
	recordAs(t, path, slow.Endpoint())
	go func() {
		time.Sleep(500 * time.Millisecond)
		_ = slow.Serve(context.Background())
	}()
	require.ErrorContains(t, otherServer(t, path).Serve(context.Background()), "already running")
}

// A daemon that publishes its record while the old one is asked is not
// overwritten.
func TestServer_ServeSeesDaemonStartedMeanwhile(t *testing.T) {
	silent, err := net.Listen("tcp", "127.0.0.1:0")
	require.NoError(t, err)
	defer func() { _ = silent.Close() }()
	live := startTestServer(t, Options{})
	path := filepath.Join(t.TempDir(), "daemon.json")
	recordAs(t, path, Endpoint{Port: silent.Addr().(*net.TCPAddr).Port, Token: "gone"})
	old := runningPingTimeout
	runningPingTimeout = time.Second
	defer func() { runningPingTimeout = old }()
	go func() {
		time.Sleep(300 * time.Millisecond)
		ep := live.Endpoint()
		ep.PID = os.Getppid()
		_ = WriteEndpoint(path, ep)
	}()
	require.ErrorContains(t, otherServer(t, path).Serve(context.Background()), "already running")
}

func TestNewServer_PortFromEnv(t *testing.T) {
	t.Setenv(EnvPort, "0")
	srv, err := NewServer(Options{EndpointPath: filepath.Join(t.TempDir(), "daemon.json")})
	require.NoError(t, err)
	defer func() { _ = srv.listener.Close() }()
	require.NotZero(t, srv.Endpoint().Port)
}

func TestNewServer_DefaultEndpointPath(t *testing.T) {
	srv, err := NewServer(Options{})
	require.NoError(t, err)
	defer func() { _ = srv.listener.Close() }()

	want, err := EndpointPath()
	require.NoError(t, err)
	require.Equal(t, want, srv.endpointPath)
}

func TestNewServer_PortInUse(t *testing.T) {
	busy, err := net.Listen("tcp", "127.0.0.1:0")
	require.NoError(t, err)
	defer func() { _ = busy.Close() }()
	port := busy.Addr().(*net.TCPAddr).Port

	_, err = NewServer(Options{Port: port})
	require.Error(t, err)
}

func TestServer_ServeFailsOnUnwritableEndpoint(t *testing.T) {
	blocked := filepath.Join(t.TempDir(), "daemon.json")
	require.NoError(t, os.Mkdir(blocked, 0o700))

	srv, err := NewServer(Options{EndpointPath: blocked})
	require.NoError(t, err)
	defer func() {
		srv.Stop()
		_ = srv.listener.Close()
	}()

	require.Error(t, srv.Serve(context.Background()), "publishing the endpoint must fail cleanly")
}

func TestServer_GRPCStopExitsServe(t *testing.T) {
	path := filepath.Join(t.TempDir(), "daemon.json")
	srv, err := NewServer(Options{EndpointPath: path})
	require.NoError(t, err)

	srv.grpc.Stop()
	require.Error(t, srv.Serve(context.Background()))
	_, statErr := ReadEndpoint(path)
	require.ErrorIs(t, statErr, os.ErrNotExist, "the endpoint is cleaned up when gRPC stops")
}

func TestServer_StreamRequiresToken(t *testing.T) {
	srv := startTestServer(t, Options{})

	stream, err := srv.client.Update(context.Background(), &daemonpb.UpdateRequest{Root: "/nope"})
	require.NoError(t, err)
	_, err = stream.Recv()
	require.Equal(t, codes.Unauthenticated, status.Code(err))
}

func TestNewServer_InvalidEnvPort(t *testing.T) {
	t.Setenv(EnvPort, "nope")
	_, err := NewServer(Options{EndpointPath: filepath.Join(t.TempDir(), "daemon.json")})
	require.ErrorContains(t, err, EnvPort)

	t.Setenv(EnvPort, "70000")
	_, err = NewServer(Options{EndpointPath: filepath.Join(t.TempDir(), "daemon.json")})
	require.ErrorContains(t, err, EnvPort)
}

func TestNewServer_EventIntervalEnv(t *testing.T) {
	for _, raw := range []string{"soon", "-1s"} {
		t.Setenv(EnvEventInterval, raw)
		_, err := NewServer(Options{EndpointPath: filepath.Join(t.TempDir(), "daemon.json")})
		require.ErrorContains(t, err, EnvEventInterval)
	}
	t.Setenv(EnvEventInterval, "250ms")
	srv, err := NewServer(Options{EndpointPath: filepath.Join(t.TempDir(), "daemon.json")})
	require.NoError(t, err)
	require.Equal(t, 250*time.Millisecond, srv.eventEvery)
	require.NoError(t, srv.listener.Close())
}
