package cli

import (
	"github.com/nipalab/nipa/internal/client/domain"
	"github.com/nipalab/nipa/internal/client/localrepo"
	"github.com/spf13/cobra"
)

func (c *Cli) setupSwitchCmd() *cobra.Command {
	cmd := &cobra.Command{
		Use:           "switch [branch]",
		Short:         "Switch the working copy to another branch, a tag or a commit",
		Long:          "Fetch the tree of the given branch, tag or commit, materialize it in the working copy, and point the local repository at it. Switching to a tag or a commit detaches HEAD there; switching to a branch reattaches it. Refuses to run while changes are staged, or when a file it would replace has local changes (--force discards those).",
		Args:          cobra.MaximumNArgs(1),
		SilenceErrors: true,
		SilenceUsage:  true,
		RunE: func(cmd *cobra.Command, args []string) error {
			tagName, _ := cmd.Flags().GetString("tag")
			commit, _ := cmd.Flags().GetString("commit")
			force, _ := cmd.Flags().GetBool("force")
			mode, err := externalsMode(cmd)
			if err != nil {
				return err
			}
			cfg, err := c.loadConfig()
			if err != nil {
				return err
			}
			root, err := localrepo.FindRepoRoot()
			if err != nil {
				return err
			}
			if tagName != "" && commit != "" {
				return domain.NewUserError("--tag and --commit are mutually exclusive")
			}
			if commit != "" {
				if len(args) != 0 {
					return domain.NewUserError("--commit cannot be combined with a branch name")
				}
				update := c.useCase.Update().WithForce(force)
				if err := update.SwitchCommit(cmd.Context(), root, commit, newProgressRenderer(cmd.OutOrStdout())); err != nil {
					return err
				}
				head := "commit " + commit
				if after, err := c.loadConfig(); err == nil && after.Head != nil {
					head = after.Head.Describe()
				}
				cmd.Printf("HEAD detached at %s\n", head)
				return c.syncExternalsAfter(cmd, root, mode, force)
			}
			if tagName != "" {
				if len(args) != 0 {
					return domain.NewUserError("--tag cannot be combined with a branch name")
				}
				if err := c.useCase.Update().WithForce(force).SwitchTag(cmd.Context(), root, tagName, newProgressRenderer(cmd.OutOrStdout())); err != nil {
					return err
				}
				cmd.Printf("HEAD detached at tag %q\n", tagName)
				return c.syncExternalsAfter(cmd, root, mode, force)
			}
			if len(args) != 1 {
				return domain.NewUserError("a branch name is required (or use --tag or --commit)")
			}
			branch := args[0]
			if cfg.Branch == branch && cfg.Head == nil {
				cmd.Printf("Already on branch %q\n", branch)
				return nil
			}
			if err := c.useCase.Update().WithForce(force).Switch(cmd.Context(), root, branch, newProgressRenderer(cmd.OutOrStdout())); err != nil {
				return err
			}
			cmd.Printf("Switched to branch %q\n", branch)
			return c.syncExternalsAfter(cmd, root, mode, force)
		},
	}
	cmd.Flags().String("tag", "", "Switch to a tag instead of a branch (detaches HEAD)")
	cmd.Flags().String("commit", "", "Switch to a commit (base36 id or hex hash) instead of a branch (detaches HEAD)")
	cmd.Flags().Bool("force", false, "Overwrite locally changed files the switch replaces instead of refusing")
	addExternalsModeFlags(cmd)
	return cmd
}
