package main

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"time"

	"github.com/nipalab/nipa/internal/client/cli"
	"github.com/nipalab/nipa/internal/client/config"
	"github.com/nipalab/nipa/internal/client/gitimport"
	"github.com/nipalab/nipa/internal/client/grpc"
	"github.com/nipalab/nipa/internal/client/localrepo"
	"github.com/nipalab/nipa/internal/client/output"
	"github.com/nipalab/nipa/internal/client/securestorage"
	"github.com/nipalab/nipa/internal/client/sshkey"
	"github.com/nipalab/nipa/internal/client/usecase"
	"github.com/nipalab/nipa/internal/obs"
)

func main() {
	setLogLevel()
	stopTracing := startTracing()
	// A clone written by an older nipa is upgraded in place when a command
	// opens it; say so, a large one takes a while.
	localrepo.SetUpgradeNotice(func(message string) { fmt.Fprintln(os.Stderr, message) })

	secureStorage := securestorage.New()
	prompter := cli.NewPrompter()

	resolveSigners := func(promptPassphrase func(string) (string, error)) func() ([]sshkey.Signer, error) {
		return func() ([]sshkey.Signer, error) {
			return sshkey.Resolve("", promptPassphrase)
		}
	}

	transport := grpc.NewTransport()
	session := usecase.NewSession(secureStorage, transport, prompter).
		WithSSHLogin(resolveSigners(prompter.PromptPassphrase))
	clientOpts, err := transferOptions()
	if err != nil {
		handleError(err)
	}
	grpcClient := grpc.NewClient(transport, session, clientOpts...)

	authUsecase := usecase.NewAuth(grpcClient, secureStorage, prompter).
		WithSSHLogin(resolveSigners(prompter.PromptPassphrase)).
		WithCleartextWarning(os.Stderr)
	repoUsecase := usecase.NewRepo(authUsecase, grpcClient, localrepo.NewLocalRepo())
	pushUsecase := usecase.NewPush(authUsecase, grpcClient, localrepo.NewLocalRepo())
	updateUsecase := usecase.NewUpdate(authUsecase, grpcClient, localrepo.NewLocalRepo())
	mergeUsecase := usecase.NewMerge(authUsecase, grpcClient, localrepo.NewLocalRepo(), pushUsecase)
	revertUsecase := usecase.NewRevert(authUsecase, grpcClient, localrepo.NewLocalRepo(), pushUsecase)
	diffUsecase := usecase.NewDiff(authUsecase, grpcClient, localrepo.NewLocalRepo())
	permissionUsecase := usecase.NewPermission(authUsecase, grpcClient)
	mrUsecase := usecase.NewMergeRequest(authUsecase, grpcClient, localrepo.NewLocalRepo())
	lockUsecase := usecase.NewFileLock(authUsecase, grpcClient, localrepo.NewLocalRepo())
	tagUsecase := usecase.NewTag(authUsecase, grpcClient, localrepo.NewLocalRepo())
	versionUsecase := usecase.NewVersion(grpcClient)
	externalsUsecase := usecase.NewExternals(
		func() usecase.ExternalsLocalRepo { return localrepo.NewLocalRepo() },
		func(ctx context.Context, origin string) (*usecase.ExternalsConn, error) {
			// One connection per external server, with its own session and
			// login (a cross-server external prompts for its host).
			transport := grpc.NewTransport()
			session := usecase.NewSession(secureStorage, transport, prompter).
				WithSSHLogin(resolveSigners(prompter.PromptPassphrase))
			c := grpc.NewClient(transport, session, clientOpts...)
			if err := c.Connect(ctx, origin); err != nil {
				return nil, err
			}
			auth := usecase.NewAuth(c, secureStorage, prompter).
				WithSSHLogin(resolveSigners(prompter.PromptPassphrase)).
				WithCleartextWarning(os.Stderr)
			return &usecase.ExternalsConn{Client: c, Auth: auth, Close: c.Close}, nil
		})
	registry := &Registry{
		authUsecase:       authUsecase,
		repoUsecase:       repoUsecase,
		pushUsecase:       pushUsecase,
		updateUsecase:     updateUsecase,
		mergeUsecase:      mergeUsecase,
		revertUsecase:     revertUsecase,
		diffUsecase:       diffUsecase,
		permissionUsecase: permissionUsecase,
		mrUsecase:         mrUsecase,
		issueUsecase:      usecase.NewIssue(authUsecase, grpcClient),
		lockUsecase:       lockUsecase,
		tagUsecase:        tagUsecase,
		versionUsecase:    versionUsecase,
		externalsUsecase:  externalsUsecase,
		blameUsecase:      usecase.NewBlame(authUsecase, grpcClient, localrepo.NewLocalRepo()),
		gitImporter:       gitimport.NewImporter(gitimport.NewGRPCTransport(grpcClient)),
	}

	newClient := func() *grpc.Client {
		transport := grpc.NewTransport()
		session := usecase.NewSession(secureStorage, transport).
			WithSSHLogin(resolveSigners(nil))
		opts, err := transferOptions()
		if err != nil {
			opts = clientOpts
		}
		return grpc.NewClient(transport, session, opts...)
	}

	cliClient := cli.NewCli(registry, grpcClient)
	if err := cliClient.Run(newServeCommand(authUsecase, newClient, secureStorage, resolveSigners(nil)), newMCPCommand(newClient, secureStorage)); err != nil {
		stopTracing()
		if errors.Is(err, cli.ErrExitCode) {
			os.Exit(1)
		}
		if errors.Is(err, cli.ErrBudgetViolations) {
			os.Exit(cli.ExitCode(err))
		}
		handleError(err)
	}
	stopTracing()
}

// setLogLevel applies NIPA_LOG_LEVEL (debug, info, warn, error) to the
// client's diagnostic log on stderr, e.g. debug for the transfer tuner's
// limit changes; unset keeps info.
func setLogLevel() {
	raw := os.Getenv("NIPA_LOG_LEVEL")
	if raw == "" {
		return
	}
	level, err := obs.ParseLevel(raw)
	if err != nil {
		fmt.Fprintln(os.Stderr, "warning:", err)
		return
	}
	slog.SetLogLoggerLevel(level)
}

// startTracing boots the client tracer from the environment and returns a
// flush function the process must call before exiting. Failures disable
// tracing without failing the command.
func startTracing() func() {
	cfg, err := config.ResolveTracing()
	if err != nil {
		fmt.Fprintln(os.Stderr, "warning: tracing disabled:", err)
		return func() {}
	}
	if !cfg.Enabled {
		return func() {}
	}
	tracing, err := obs.SetupTracing(context.Background(), cfg)
	if err != nil {
		fmt.Fprintln(os.Stderr, "warning: tracing disabled:", err)
		return func() {}
	}
	return func() {
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		_ = tracing.Shutdown(ctx)
	}
}

func handleError(err error) {
	if cli.JSONRequested(os.Args[1:]) {
		_ = output.WriteError(os.Stderr, err)
	} else {
		fmt.Fprintln(os.Stderr, cli.ErrorText(err))
	}
	os.Exit(cli.ExitCode(err))
}

// transferOptions turns the user's transfer settings (environment, then
// ~/.config/nipa/config.json) into client options; unset values keep the
// client defaults and leave that direction auto-tuned.
func transferOptions() ([]grpc.ClientOption, error) {
	var opts []grpc.ClientOption
	workers, pinned, err := config.ResolveUploadWorkers()
	if err != nil {
		return nil, err
	}
	if pinned {
		opts = append(opts, grpc.WithUploadWorkers(workers))
	}
	workers, pinned, err = config.ResolveDownloadWorkers()
	if err != nil {
		return nil, err
	}
	if pinned {
		opts = append(opts, grpc.WithDownloadWorkers(workers))
	}
	stallSeconds, set, err := config.ResolveDownloadStallSeconds()
	if err != nil {
		return nil, err
	}
	if set {
		opts = append(opts, grpc.WithDownloadStallSeconds(stallSeconds))
	}
	windowMiB, set, err := config.ResolveUploadWindowMiB()
	if err != nil {
		return nil, err
	}
	if set {
		opts = append(opts, grpc.WithUploadWindowMiB(windowMiB))
	}
	return opts, nil
}
