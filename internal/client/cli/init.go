package cli

import (
	"context"
	"fmt"
	"io"
	"os"
	"path/filepath"

	"github.com/spf13/cobra"

	"github.com/nipalab/nipa/internal/client/domain"
	"github.com/nipalab/nipa/internal/client/ignore"
)

func (c *Cli) setupInitCmd() *cobra.Command {
	cmd := &cobra.Command{
		Use:   "init <url> [dir]",
		Short: "Turn an existing folder into a working copy of a project",
		Long: "Adopt an existing folder (default: the current one) as a working copy of a server project, " +
			"like git init plus git remote add. Remote files missing from the folder are downloaded; files " +
			"already in the folder are never overwritten or deleted: identical ones are clean, different ones " +
			"show as modified and local-only ones as untracked. A path that is a file on one side and a folder " +
			"on the other refuses the command before anything is written.",
		Args:          cobra.RangeArgs(1, 2),
		SilenceErrors: true,
		SilenceUsage:  true,
		RunE: func(cmd *cobra.Command, args []string) error {
			target := "."
			if len(args) == 2 {
				target = args[1]
			}
			branch, _ := cmd.Flags().GetString("branch")
			nipaUrl, err := domain.ParseNipaUrl(args[0])
			if err != nil {
				return err
			}
			if nipaUrl.Path != "" {
				return domain.NewUserError(fmt.Sprintf("nipa init adopts a whole project; the URL names the sub-path %q", nipaUrl.Path)).
					WithHint("pass the project URL without a path; to check out part of a project use nipa clone --sparse", "nipa clone <url> <target> --sparse <dir>")
			}
			ctx := context.Background()
			if err := c.connector.Connect(ctx, nipaUrl.Origin); err != nil {
				return err
			}
			out := cmd.OutOrStdout()
			if err := c.useCase.Repo().Adopt(ctx, nipaUrl.Url, nipaUrl.Host, nipaUrl.Org, nipaUrl.Project, branch, target, newProgressRenderer(out)); err != nil {
				return err
			}
			_, _ = fmt.Fprintf(out, "Initialized a nipa working copy of %s/%s in %s\n", nipaUrl.Org, nipaUrl.Project, target)
			printGitHint(out, target)
			return nil
		},
	}
	cmd.Flags().StringP("branch", "b", "", "Branch to track (default: the project's default branch)")
	return cmd
}

// printGitHint suggests ignoring .git when the folder is a git checkout too
// and no ignore rule excludes it yet, so its objects are never pushed.
func printGitHint(out io.Writer, target string) {
	info, err := os.Stat(filepath.Join(target, ".git"))
	if err != nil || !info.IsDir() {
		return
	}
	matcher, err := ignore.New(target)
	if err == nil && matcher.Ignores(".git", true) {
		return
	}
	_, _ = fmt.Fprintf(out, "hint: this folder is also a git checkout; add \".git/\" to %s so git's objects are never added or pushed\n", ignore.FileName)
}
