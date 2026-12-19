package cli

import (
	"fmt"

	"github.com/nipalab/nipa/internal/client/domain"
	"github.com/nipalab/nipa/internal/client/localrepo"
	"github.com/nipalab/nipa/internal/client/output"
	"github.com/nipalab/nipa/internal/client/usecase"
	"github.com/spf13/cobra"
)

func (c *Cli) setupStatusCmd() *cobra.Command {
	var noCache, fullExternals bool
	cmd := &cobra.Command{
		Use:           "status",
		Short:         "Show the working copy status",
		Long:          "Show files marked for the next push (A), marked as deleted (D), modified but not marked (M), untracked (?) and missing (!).",
		Args:          cobra.NoArgs,
		SilenceErrors: true,
		SilenceUsage:  true,
		RunE: func(cmd *cobra.Command, args []string) error {
			wc, cleanup, err := openWorkingCopy()
			if err != nil {
				return err
			}
			defer cleanup()
			st, err := wc.Status(cmd.Context(), usecase.StatusOptions{NoCache: noCache})
			if err != nil {
				return err
			}
			var windows *domain.MaintenanceStatus
			var exts []domain.ExternalInfo
			if root, err := localrepo.FindRepoRoot(); err == nil {
				windows = c.cloneMaintenance(cmd, root)
				exts = c.statusExternalsOf(cmd, root, fullExternals)
			}
			for _, w := range st.Warnings {
				_, _ = fmt.Fprintf(cmd.ErrOrStderr(), "warning: %s\n", w)
			}
			if jsonRequested(cmd) {
				out := output.NewStatus(st)
				out.Maintenance = windows
				if len(exts) > 0 {
					out.Externals = output.NewExternals(exts)
				}
				return output.WriteJSON(cmd.OutOrStdout(), out)
			}
			writeStatus(cmd, st)
			writeExternalsSection(cmd, exts)
			writeMaintenance(cmd.OutOrStdout(), windows)
			return nil
		},
	}
	cmd.Flags().BoolVar(&noCache, "no-cache", false, "Rehash every tracked file instead of trusting the stat cache")
	cmd.Flags().BoolVar(&fullExternals, "externals", false, "Run a full status inside each external and list every external")
	addJSONFlag(cmd)
	return cmd
}

func writeStatus(cmd *cobra.Command, st *domain.Status) {
	switch {
	case st.Head != nil:
		cmd.Printf("HEAD detached at %s\n", st.Head.Describe())
	case st.Branch != "":
		cmd.Printf("On branch %s\n", st.Branch)
	}
	if st.Root != "" {
		cmd.Printf("Root: %s/\n", st.Root)
	}
	for _, p := range st.Staged {
		cmd.Printf("A  %s\n", p)
	}
	for _, p := range st.Deleted {
		cmd.Printf("D  %s\n", p)
	}
	for _, p := range st.Modified {
		cmd.Printf("M  %s\n", p)
	}
	for _, p := range st.Untracked {
		cmd.Printf("?  %s\n", p)
	}
	for _, p := range st.Missing {
		cmd.Printf("!  %s\n", p)
	}
	for _, p := range st.Conflicts {
		cmd.Printf("C  %s\n", p)
	}
}

// statusExternalsOf lists the externals nipa status shows: the ones not ok
// from local metadata only, or every one with a full status inside each
// (--externals). A failure is a warning: status itself still succeeds.
func (c *Cli) statusExternalsOf(cmd *cobra.Command, root string, full bool) []domain.ExternalInfo {
	x := c.useCase.Externals()
	if x == nil {
		return nil
	}
	infos, warnings, err := x.List(cmd.Context(), root, usecase.ExternalsListOptions{Status: full})
	for _, w := range warnings {
		_, _ = fmt.Fprintf(cmd.ErrOrStderr(), "warning: %s\n", w)
	}
	if err != nil {
		_, _ = fmt.Fprintf(cmd.ErrOrStderr(), "warning: externals: %s\n", ErrorText(err))
		return nil
	}
	return statusExternals(infos, full)
}
