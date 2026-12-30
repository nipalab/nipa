package cli

import (
	"context"
	"io"

	"github.com/nipalab/nipa/internal/client/usecase"
	"github.com/nipalab/nipa/internal/version"
	"github.com/spf13/cobra"
)

type usecaseContainer interface {
	Auth() *usecase.Auth
	Repo() *usecase.Repo
	Push() *usecase.Push
	Update() *usecase.Update
	Merge() *usecase.Merge
	Revert() *usecase.Revert
	Diff() *usecase.Diff
	Permission() *usecase.Permission
	MR() *usecase.MergeRequest
	Issue() *usecase.Issue
	Lock() *usecase.FileLock
	Tag() *usecase.Tag
	Version() *usecase.Version
	Externals() *usecase.Externals
	Blame() BlameRunner
	GitImport() GitImporter
}

type connector interface {
	Connect(ctx context.Context, host string) error
}

type Cli struct {
	useCase   usecaseContainer
	connector connector
	terminal  func(io.Reader) bool
}

func NewCli(useCase usecaseContainer, connector connector) *Cli {
	return &Cli{
		useCase:   useCase,
		connector: connector,
	}
}

func (c *Cli) Run(extra ...*cobra.Command) error {
	return c.Command(extra...).Execute()
}

// Command builds the whole command tree, with extra added to the root.
func (c *Cli) Command(extra ...*cobra.Command) *cobra.Command {
	var rootCmd = &cobra.Command{
		Use:     "nipa",
		Short:   "nipa is centralized version control system for your project",
		Version: version.Resolve().Version,
	}
	rootCmd.AddCommand(c.setupLoginCmd())
	rootCmd.AddCommand(c.setupCloneCmd())
	rootCmd.AddCommand(c.setupInitCmd())
	rootCmd.AddCommand(c.setupBranchCmd())
	rootCmd.AddCommand(c.setupAddCmd())
	rootCmd.AddCommand(c.setupRemoveCmd())
	rootCmd.AddCommand(c.setupIgnoreCmd())
	rootCmd.AddCommand(c.setupRestoreCmd())
	rootCmd.AddCommand(c.setupStatusCmd())
	rootCmd.AddCommand(c.setupPushCmd())
	rootCmd.AddCommand(c.setupUpdateCmd())
	rootCmd.AddCommand(c.setupSwitchCmd())
	rootCmd.AddCommand(c.setupMergeCmd())
	rootCmd.AddCommand(c.setupRevertCmd())
	rootCmd.AddCommand(c.setupLogCmd())
	rootCmd.AddCommand(c.setupDiffCmd())
	rootCmd.AddCommand(c.setupBlameCmd())
	rootCmd.AddCommand(c.setupAssetsCmd())
	rootCmd.AddCommand(c.setupProvenanceCmd())
	rootCmd.AddCommand(c.setupAclCmd())
	rootCmd.AddCommand(c.setupGroupCmd())
	rootCmd.AddCommand(c.setupSparseCheckoutCmd())
	rootCmd.AddCommand(c.setupMrCmd())
	rootCmd.AddCommand(c.setupLockCmd())
	rootCmd.AddCommand(c.setupUnlockCmd())
	rootCmd.AddCommand(c.setupTagCmd())
	rootCmd.AddCommand(c.setupGCCmd())
	rootCmd.AddCommand(c.setupShelveCmd())
	rootCmd.AddCommand(c.setupImportCmd())
	rootCmd.AddCommand(c.setupVersionCmd())
	rootCmd.AddCommand(c.setupExternalsCmd())
	rootCmd.AddCommand(c.setupSkillCmd())
	rootCmd.AddCommand(extra...)
	return rootCmd
}
