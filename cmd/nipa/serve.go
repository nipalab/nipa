package main

import (
	"context"
	"os"
	"os/signal"
	"syscall"

	"github.com/spf13/cobra"

	"github.com/nipalab/nipa/internal/client/aicontext"
	"github.com/nipalab/nipa/internal/client/daemon"
	"github.com/nipalab/nipa/internal/client/domain"
	"github.com/nipalab/nipa/internal/client/generate"
	clientgrpc "github.com/nipalab/nipa/internal/client/grpc"
	"github.com/nipalab/nipa/internal/client/localrepo"
	"github.com/nipalab/nipa/internal/client/sshkey"
	"github.com/nipalab/nipa/internal/client/usecase"
)

func newServeCommand(auth *usecase.Auth, newClient func() *clientgrpc.Client, storage tokenStorage, signers func() ([]sshkey.Signer, error)) *cobra.Command {
	var port, jsonPort int
	var endpoint string
	cmd := &cobra.Command{
		Use:   "serve",
		Short: "Run the local daemon that GUI clients connect to",
		Long: "Serve the loopback gRPC API consumed by the desktop client, Explorer\n" +
			"integration and game-engine plugins. The daemon publishes its port and\n" +
			"capability token in ~/.config/nipa/daemon.json and stops on SIGINT/SIGTERM.",
		Args:          cobra.NoArgs,
		SilenceErrors: true,
		SilenceUsage:  true,
		RunE: func(cmd *cobra.Command, _ []string) error {
			srv, err := daemon.NewServer(daemon.Options{
				EndpointPath: endpoint,
				Port:         port,
				JSONPort:     jsonPort,
				Login:        serveLogin(newClient, storage),
				Runners: daemon.Runners{New: func(string) daemon.RepoOps {
					return serveRepoOps(auth, newClient())
				}},
				Accounts:  serveAccounts(newClient, storage, signers),
				Externals: serveExternals(newClient, storage, signers),
			})
			if err != nil {
				return err
			}
			ep := srv.Endpoint()
			cmd.Printf("nipa daemon listening on 127.0.0.1:%d, JSON bridge on 127.0.0.1:%d (pid %d)\n", ep.Port, ep.JSONPort, ep.PID)

			ctx, stop := signal.NotifyContext(cmd.Context(), os.Interrupt, syscall.SIGTERM)
			defer stop()
			return srv.Serve(ctx)
		},
	}
	cmd.Flags().IntVar(&port, "port", 0, "loopback port to bind (0 picks a free port)")
	cmd.Flags().IntVar(&jsonPort, "json-port", 0, "loopback port of the JSON/HTTP bridge (0 picks a free port; env NIPA_DAEMON_JSON_PORT)")
	cmd.Flags().StringVar(&endpoint, "endpoint", "", "discovery file path (default ~/.config/nipa/daemon.json)")
	return cmd
}

// serveRepoOps builds the operation graph of one watched root over a dedicated
// client, mirroring how the CLI wires its usecases per process.
func serveRepoOps(auth *usecase.Auth, client *clientgrpc.Client) daemon.RepoOps {
	push := usecase.NewPush(auth, client, localrepo.NewLocalRepo())
	return daemon.RepoOps{
		// Daemon clients preview what a sync overwrites (SyncPlan) and
		// confirm in their own UI, so the daemon's syncs do not refuse.
		Update:     usecase.NewUpdate(auth, client, localrepo.NewLocalRepo()).WithForce(true),
		Push:       push,
		Merge:      usecase.NewMerge(auth, client, localrepo.NewLocalRepo(), push),
		Revert:     usecase.NewRevert(auth, client, localrepo.NewLocalRepo(), push),
		Diff:       daemon.SerialDiff(usecase.NewDiff(auth, client, localrepo.NewLocalRepo())),
		Proxy:      client,
		Pins:       usecase.NewLockPins(auth, client, localrepo.NewLocalRepo()),
		PushCheck:  daemon.NewPushChecker(usecase.NewPush(auth, client, localrepo.NewLocalRepo()), usecase.NewDiff(auth, client, localrepo.NewLocalRepo())),
		Generate:   daemon.SerialGenerator(serveGenerator(auth, client)),
		Restore:    usecase.NewRevisionRestore(auth, client, localrepo.NewLocalRepo()),
		Refs:       daemon.NewGraphBuilder(usecase.NewDiff(auth, client, localrepo.NewLocalRepo())),
		Blame:      daemon.SerialBlame(usecase.NewBlame(auth, client, localrepo.NewLocalRepo())),
		Auth:       auth,
		Downloader: client,
	}
}

// serveGenerator gathers prompt input over its own diff usecase and resolves
// the model per call, so settings saved from the app apply without a restart.
func serveGenerator(auth *usecase.Auth, client *clientgrpc.Client) *generate.Generator {
	diff := usecase.NewDiff(auth, client, localrepo.NewLocalRepo())
	repo := usecase.NewRepo(auth, client, localrepo.NewLocalRepo())
	return &generate.Generator{Sources: func(root string) (generate.Sources, error) {
		col := aicontext.New(diff, root)
		col.History = repo
		col.Connector = client
		return col, nil
	}}
}

// daemonInput replaces the terminal prompter in the daemon: it has no
// terminal, so a missing session must be fixed by signing in from the app.
type daemonInput struct{}

func (daemonInput) PromptUsernameAndPassword() (string, string, error) {
	return "", "", domain.NewTokenError("sign in to this server first")
}

func connectClient(ctx context.Context, newClient func() *clientgrpc.Client, address string) (*clientgrpc.Client, error) {
	c := newClient()
	if err := c.Connect(ctx, address); err != nil {
		_ = c.Close()
		return nil, err
	}
	return c, nil
}

// serveLogin signs in over a fresh connection to the server being logged into.
func serveLogin(newClient func() *clientgrpc.Client, storage tokenStorage) daemon.LoginFunc {
	return func(ctx context.Context, in daemon.LoginInput) (*domain.MFAChallenge, error) {
		ep, err := domain.ParseEndpoint(in.Host)
		if err != nil {
			return nil, err
		}
		c, err := connectClient(ctx, newClient, ep.Address)
		if err != nil {
			return nil, err
		}
		defer func() { _ = c.Close() }()
		in.Host = ep.Address
		return daemon.PasswordLogin(usecase.NewAuth(c, storage, daemonInput{}))(ctx, in)
	}
}

// serveExternals is the daemon's externals usecase: a connection per
// external server like the CLI, but logins never prompt (daemonInput), so an
// external on a host the user is not signed in to fails on its own.
func serveExternals(newClient func() *clientgrpc.Client, storage tokenStorage, signers func() ([]sshkey.Signer, error)) *usecase.Externals {
	return newExternals(newClient, func(c *clientgrpc.Client) *usecase.Auth {
		return usecase.NewAuth(c, storage, daemonInput{}).WithSSHLogin(signers)
	})
}

func serveAccounts(newClient func() *clientgrpc.Client, storage tokenStorage, signers func() ([]sshkey.Signer, error)) daemon.Accounts {
	auth := func(c *clientgrpc.Client) *usecase.Auth {
		return usecase.NewAuth(c, storage, daemonInput{}).WithSSHLogin(signers)
	}
	return daemon.Accounts{
		Session: func(host string) (daemon.Session, bool) {
			token, err := storage.LoadToken(host)
			if err != nil || token == nil || token.AccessToken == "" {
				return daemon.Session{}, false
			}
			id, _ := clientgrpc.TokenSubject(token.AccessToken)
			return daemon.Session{Email: token.Email, UserID: id}, true
		},
		LoginSSH: func(ctx context.Context, address string, login daemon.SSHLogin) error {
			keys, err := loginSigners(signers, login)
			if err != nil {
				return err
			}
			c, err := connectClient(ctx, newClient, address)
			if err != nil {
				return err
			}
			defer func() { _ = c.Close() }()
			return auth(c).LoginWithSSHKey(ctx, address, login.Email, keys)
		},
		Connect: func(ctx context.Context, address string) (daemon.RemoteConn, error) {
			return connectClient(ctx, newClient, address)
		},
		Clone: func(ctx context.Context, rawURL, branch string, sparse []string, target string, progress usecase.DownloadProgress) error {
			nu, err := domain.ParseNipaUrl(rawURL)
			if err != nil {
				return err
			}
			c, err := connectClient(ctx, newClient, nu.Origin)
			if err != nil {
				return err
			}
			defer func() { _ = c.Close() }()
			paths := append([]string{}, sparse...)
			if nu.Path != "" {
				paths = append(paths, nu.Path)
			}
			lr := localrepo.NewLocalRepo()
			defer func() { _ = lr.Close() }()
			return usecase.NewRepo(auth(c), c, lr).Clone(ctx, nu.Url, nu.Host, nu.Org, nu.Project, branch, paths, target, progress)
		},
	}
}

func loginSigners(signers func() ([]sshkey.Signer, error), login daemon.SSHLogin) ([]sshkey.Signer, error) {
	if login.KeyPath == "" {
		return signers()
	}
	signer, err := sshkey.Load(login.KeyPath, login.Passphrase)
	if err != nil {
		return nil, err
	}
	return []sshkey.Signer{signer}, nil
}
