package cli

import (
	"context"
	"path/filepath"

	"github.com/nipalab/nipa/internal/client/domain"
	"github.com/spf13/cobra"
)

func (c *Cli) setupCloneCmd() *cobra.Command {
	cmd := &cobra.Command{
		Use:           "clone <url> <target>",
		Short:         "Clone a repository",
		Long:          "Clone a repository from a remote source to a target folder on your local machine.",
		Args:          cobra.ExactArgs(2),
		SilenceErrors: true,
		SilenceUsage:  true,
		RunE: func(cmd *cobra.Command, args []string) error {
			url := args[0]
			target := args[1]
			branch, _ := cmd.Flags().GetString("branch")
			sparse, _ := cmd.Flags().GetStringSlice("sparse")
			root, _ := cmd.Flags().GetString("root")
			nipaUrl, err := domain.ParseNipaUrl(url)
			if err != nil {
				return err
			}
			paths := append([]string{}, sparse...)
			if nipaUrl.Path != "" {
				if root != "" {
					return domain.NewUserError("--root cannot be combined with a path in the URL").
						WithHint("a URL path is a sparse prefix; --root mounts a folder as the working copy root", "nipa clone --root <path> <project url> <target>")
				}
				paths = append(paths, nipaUrl.Path)
			}
			mode, err := externalsMode(cmd)
			if err != nil {
				return err
			}
			ctx := context.Background()
			err = c.connector.Connect(ctx, nipaUrl.Origin)
			if err != nil {
				return err
			}
			if err := c.useCase.Repo().CloneRooted(ctx, nipaUrl.Url, nipaUrl.Host, nipaUrl.Org, nipaUrl.Project, branch, root, paths, target, newProgressRenderer(cmd.OutOrStdout())); err != nil {
				return err
			}
			abs, err := filepath.Abs(target)
			if err != nil {
				return err
			}
			return c.syncExternalsAfter(cmd, abs, mode, false)
		},
	}
	addExternalsModeFlags(cmd)
	cmd.Flags().StringP("branch", "b", "", "Branch to clone (default: the project's default branch)")
	cmd.Flags().StringSlice("sparse", nil, "Directory prefixes to check out (comma separated, repeatable; relative to --root when given)")
	cmd.Flags().String("root", "", "Project folder to check out as the working copy root (fixed for the life of the clone; merge and revert are not available in it)")
	return cmd
}
