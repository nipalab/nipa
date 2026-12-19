package cli

import (
	"errors"
	"fmt"
	"strings"
	"text/tabwriter"

	"github.com/spf13/cobra"

	"github.com/nipalab/nipa/internal/client/domain"
	"github.com/nipalab/nipa/internal/client/localrepo"
	"github.com/nipalab/nipa/internal/client/output"
	"github.com/nipalab/nipa/internal/client/usecase"
)

// errExternalsFailed ends a command whose parent operation succeeded but
// some externals did not sync: the summary is already printed, the process
// exits 1 (main maps ErrExitCode to a silent exit 1).
var errExternalsFailed = fmt.Errorf("externals not synced: %w", ErrExitCode)

func (c *Cli) externalsUsecase() (*usecase.Externals, error) {
	x := c.useCase.Externals()
	if x == nil {
		return nil, domain.NewUserError("externals are not available in this build")
	}
	return x, nil
}

// addExternalsModeFlags adds --externals and --no-externals to clone,
// update and switch.
func addExternalsModeFlags(cmd *cobra.Command) {
	cmd.Flags().String("externals", usecase.ExternalsDefault, "Externals to sync after the command: none, default (skips optional ones not checked out) or all")
	cmd.Flags().Bool("no-externals", false, "Do not sync externals (same as --externals=none)")
}

// externalsMode reads --externals / --no-externals.
func externalsMode(cmd *cobra.Command) (string, error) {
	raw, _ := cmd.Flags().GetString("externals")
	mode, err := usecase.ParseExternalsMode(raw)
	if err != nil {
		return "", err
	}
	if off, _ := cmd.Flags().GetBool("no-externals"); off {
		if cmd.Flags().Changed("externals") && mode != usecase.ExternalsNone {
			return "", domain.NewUserError("--no-externals cannot be combined with --externals=" + mode)
		}
		return usecase.ExternalsNone, nil
	}
	return mode, nil
}

// syncOptions prints one line per external on stdout and warnings on
// stderr.
func externalsSyncOptions(cmd *cobra.Command, mode string, force bool, paths []string) usecase.ExternalsSyncOptions {
	return usecase.ExternalsSyncOptions{
		Mode:     mode,
		Force:    force,
		Paths:    paths,
		Progress: newProgressRenderer(cmd.OutOrStdout()),
		Report:   func(r usecase.ExternalResult) { printExternalResult(cmd, r) },
		Warn:     func(msg string) { _, _ = fmt.Fprintf(cmd.ErrOrStderr(), "warning: %s\n", msg) },
	}
}

func printExternalResult(cmd *cobra.Command, r usecase.ExternalResult) {
	cmd.Printf("external %s: %s\n", r.Path, r.Message())
}

// externalsError prints the summary of an *ExternalsSyncError and turns it
// into the silent exit 1; other errors pass through.
func externalsError(cmd *cobra.Command, err error) error {
	var se *usecase.ExternalsSyncError
	if errors.As(err, &se) {
		_, _ = fmt.Fprintln(cmd.ErrOrStderr(), se.Error())
		return errExternalsFailed
	}
	return err
}

// syncExternalsAfter is the externals step of clone, update and switch: it
// runs after the parent operation succeeded and never undoes it.
func (c *Cli) syncExternalsAfter(cmd *cobra.Command, root, mode string, force bool) error {
	x := c.useCase.Externals()
	if x == nil || mode == usecase.ExternalsNone {
		return nil
	}
	_, err := x.Sync(cmd.Context(), root, externalsSyncOptions(cmd, mode, force, nil))
	return externalsError(cmd, err)
}

func (c *Cli) setupExternalsCmd() *cobra.Command {
	cmd := &cobra.Command{
		Use:           "externals",
		Short:         "List, add, remove, sync and pin externals",
		Long:          "Externals bring other projects (or a folder of one) into this working copy as nested working copies, declared in the tracked .nipaexternals file. Without a subcommand, lists them.",
		Args:          cobra.NoArgs,
		SilenceErrors: true,
		SilenceUsage:  true,
		RunE:          c.runExternalsList,
	}
	addExternalsListFlags(cmd)
	list := &cobra.Command{
		Use:           "list",
		Short:         "List the externals and their state",
		Long:          "List each external: path, URL, pin, checked-out commit and state (ok, missing, moved, modified, not pinned, optional, out of date, no access, error). Reads only local metadata unless --status is given.",
		Args:          cobra.NoArgs,
		SilenceErrors: true,
		SilenceUsage:  true,
		RunE:          c.runExternalsList,
	}
	addExternalsListFlags(list)
	cmd.AddCommand(list, c.setupExternalsAddCmd(), c.setupExternalsRemoveCmd(), c.setupExternalsSyncCmd(), c.setupExternalsPinCmd(), c.setupExternalsBumpCmd())
	return cmd
}

func addExternalsListFlags(cmd *cobra.Command) {
	cmd.Flags().Bool("status", false, "Run a full status inside each external and report modified ones")
	addJSONFlag(cmd)
}

func (c *Cli) runExternalsList(cmd *cobra.Command, _ []string) error {
	x, err := c.externalsUsecase()
	if err != nil {
		return err
	}
	root, err := localrepo.FindRepoRoot()
	if err != nil {
		return err
	}
	withStatus, _ := cmd.Flags().GetBool("status")
	infos, warnings, err := x.List(cmd.Context(), root, usecase.ExternalsListOptions{Status: withStatus})
	if err != nil {
		return err
	}
	if jsonRequested(cmd) {
		return output.WriteJSON(cmd.OutOrStdout(), output.ExternalsList{Externals: output.NewExternals(infos), Warnings: warnings})
	}
	for _, w := range warnings {
		_, _ = fmt.Fprintf(cmd.ErrOrStderr(), "warning: %s\n", w)
	}
	if len(infos) == 0 {
		cmd.Println("No externals.")
		return nil
	}
	tw := tabwriter.NewWriter(cmd.OutOrStdout(), 0, 2, 2, ' ', 0)
	_, _ = fmt.Fprintln(tw, "PATH\tURL\tPIN\tCHECKED OUT\tSTATE")
	for _, i := range infos {
		checkedOut := i.CheckedOut
		if checkedOut == "" {
			checkedOut = "-"
		}
		pin := i.Pin()
		if pin == "" {
			pin = "-"
		}
		_, _ = fmt.Fprintf(tw, "%s\t%s\t%s\t%s\t%s\n", i.Path, i.URL, pin, checkedOut, externalStateText(i))
	}
	if err := tw.Flush(); err != nil {
		return err
	}
	if withStatus {
		for _, i := range infos {
			if i.Status != nil && i.State == domain.ExternalStateModified {
				cmd.Printf("\n%s:\n", i.Path)
				writeStatusFiles(cmd, i.Status, "  ")
			}
		}
	}
	return nil
}

func externalStateText(i domain.ExternalInfo) string {
	if i.Detail != "" {
		return i.State + " (" + i.Detail + ")"
	}
	return i.State
}

func (c *Cli) setupExternalsAddCmd() *cobra.Command {
	cmd := &cobra.Command{
		Use:   "add <path> <url>",
		Short: "Declare an external and check it out",
		Long: "Append an external to .nipaexternals, stage the file and check the external out at <path>. The pin defaults to the head commit of --branch " +
			"(or of the default branch); --tag pins the commit the tag names; --commit pins a commit; --float follows the branch head instead of pinning. " +
			"The URL may be absolute (host/org/project), same server (/org/project) or same org (../project).",
		Args:          cobra.ExactArgs(2),
		SilenceErrors: true,
		SilenceUsage:  true,
		RunE: func(cmd *cobra.Command, args []string) error {
			x, err := c.externalsUsecase()
			if err != nil {
				return err
			}
			root, err := localrepo.FindRepoRoot()
			if err != nil {
				return err
			}
			req := usecase.ExternalAddRequest{Path: args[0], URL: args[1]}
			req.Branch, _ = cmd.Flags().GetString("branch")
			req.Tag, _ = cmd.Flags().GetString("tag")
			req.Commit, _ = cmd.Flags().GetString("commit")
			req.Float, _ = cmd.Flags().GetBool("float")
			req.Root, _ = cmd.Flags().GetString("root")
			req.Sparse, _ = cmd.Flags().GetStringSlice("sparse")
			req.Optional, _ = cmd.Flags().GetBool("optional")
			e, _, err := x.Add(cmd.Context(), root, req, externalsSyncOptions(cmd, usecase.ExternalsAll, false, nil))
			if err != nil && e.Path == "" {
				return err
			}
			cmd.Printf("Added external %s (%s); .nipaexternals is staged, push it to share.\n", e.Path, describeEntryPin(e.Commit, e.Tag, e.Branch, e.Float))
			return externalsError(cmd, err)
		},
	}
	cmd.Flags().String("branch", "", "Branch to pin the head of (or follow with --float); recorded as branch= for bump")
	cmd.Flags().String("tag", "", "Pin the commit this tag names (the tag is recorded too)")
	cmd.Flags().String("commit", "", "Pin this commit (base36 id or hex hash)")
	cmd.Flags().Bool("float", false, "Follow the branch head instead of pinning a commit")
	cmd.Flags().String("root", "", "Folder of the external project to mount as the external's root")
	cmd.Flags().StringSlice("sparse", nil, "Sparse prefixes of the external (relative to --root when given)")
	cmd.Flags().Bool("optional", false, "Skip the external on clone/update unless --externals=all (once checked out it is synced)")
	return cmd
}

func describeEntryPin(commit, tag, branch string, float bool) string {
	return domain.ExternalInfo{Commit: commit, Tag: tag, Branch: branch, Float: float}.Pin()
}

func (c *Cli) setupExternalsRemoveCmd() *cobra.Command {
	cmd := &cobra.Command{
		Use:           "remove <path>",
		Short:         "Remove an external declaration",
		Long:          "Remove the external's line from .nipaexternals and stage the file. The nested working copy is deleted when it is clean (no local changes, shelves or pending merge/revert); otherwise, or with --keep-files, it stays.",
		Args:          cobra.ExactArgs(1),
		SilenceErrors: true,
		SilenceUsage:  true,
		RunE: func(cmd *cobra.Command, args []string) error {
			x, err := c.externalsUsecase()
			if err != nil {
				return err
			}
			root, err := localrepo.FindRepoRoot()
			if err != nil {
				return err
			}
			keep, _ := cmd.Flags().GetBool("keep-files")
			r, err := x.Remove(cmd.Context(), root, args[0], keep)
			if err != nil {
				return err
			}
			printExternalResult(cmd, r)
			return nil
		},
	}
	cmd.Flags().Bool("keep-files", false, "Keep the nested working copy on disk")
	return cmd
}

func (c *Cli) setupExternalsSyncCmd() *cobra.Command {
	cmd := &cobra.Command{
		Use:           "sync [<path>...]",
		Short:         "Bring the externals to their declared pins",
		Long:          "Clone missing externals, switch changed pins, update floating ones and remove clean copies of entries that left .nipaexternals (what clone, update and switch run afterwards). A copy you moved yourself is left alone.",
		SilenceErrors: true,
		SilenceUsage:  true,
		RunE: func(cmd *cobra.Command, args []string) error {
			x, err := c.externalsUsecase()
			if err != nil {
				return err
			}
			root, err := localrepo.FindRepoRoot()
			if err != nil {
				return err
			}
			mode, err := externalsMode(cmd)
			if err != nil {
				return err
			}
			force, _ := cmd.Flags().GetBool("force")
			results, err := x.Sync(cmd.Context(), root, externalsSyncOptions(cmd, mode, force, args))
			if err == nil && len(results) == 0 && mode != usecase.ExternalsNone {
				cmd.Println("No externals.")
			}
			return externalsError(cmd, err)
		},
	}
	cmd.Flags().Bool("force", false, "Overwrite local changes in the externals the sync switches or updates")
	addExternalsModeFlags(cmd)
	return cmd
}

func (c *Cli) setupExternalsPinCmd() *cobra.Command {
	return &cobra.Command{
		Use:           "pin [<path>...]",
		Short:         "Record the checked-out commit of externals as their pin",
		Long:          "Write each external's checked-out commit as commit= in .nipaexternals (after you pushed inside the external) and stage the file. Refuses an external with a pending merge or revert.",
		SilenceErrors: true,
		SilenceUsage:  true,
		RunE: func(cmd *cobra.Command, args []string) error {
			x, err := c.externalsUsecase()
			if err != nil {
				return err
			}
			root, err := localrepo.FindRepoRoot()
			if err != nil {
				return err
			}
			results, err := x.Pin(cmd.Context(), root, args)
			for _, r := range results {
				printExternalResult(cmd, r)
			}
			return externalsError(cmd, err)
		},
	}
}

func (c *Cli) setupExternalsBumpCmd() *cobra.Command {
	cmd := &cobra.Command{
		Use:           "bump [<path>...]",
		Short:         "Move pinned externals to the head of their branch",
		Long:          "For each external with branch= (all of them without arguments), pin the branch's head commit, stage .nipaexternals and sync the external to it.",
		SilenceErrors: true,
		SilenceUsage:  true,
		RunE: func(cmd *cobra.Command, args []string) error {
			x, err := c.externalsUsecase()
			if err != nil {
				return err
			}
			root, err := localrepo.FindRepoRoot()
			if err != nil {
				return err
			}
			force, _ := cmd.Flags().GetBool("force")
			opts := externalsSyncOptions(cmd, usecase.ExternalsAll, force, nil)
			report := opts.Report
			opts.Report = nil
			results, err := x.Bump(cmd.Context(), root, args, opts)
			for _, r := range results {
				report(r)
			}
			return externalsError(cmd, err)
		},
	}
	cmd.Flags().Bool("force", false, "Overwrite local changes in the externals the bump switches")
	return cmd
}

// writeExternalsSection prints the externals that are not ok under
// `Externals:` in nipa status.
func writeExternalsSection(cmd *cobra.Command, infos []domain.ExternalInfo) {
	if len(infos) == 0 {
		return
	}
	cmd.Println("Externals:")
	for _, i := range infos {
		cmd.Printf("  %s: %s\n", i.Path, externalStateText(i))
		if i.Status != nil && statusHasFiles(i.Status) {
			writeStatusFiles(cmd, i.Status, "    ")
		}
	}
}

// statusExternals is the externals part of nipa status: every external not
// ok (outside the sparse checkout counts as ok), every one with full.
func statusExternals(infos []domain.ExternalInfo, full bool) []domain.ExternalInfo {
	var out []domain.ExternalInfo
	for _, i := range infos {
		if full || (i.State != domain.ExternalStateOK && i.State != domain.ExternalStateOutsideSparse) {
			out = append(out, i)
		}
	}
	return out
}

func statusHasFiles(st *domain.Status) bool {
	return len(st.Staged)+len(st.Deleted)+len(st.Modified)+len(st.Untracked)+len(st.Missing)+len(st.Conflicts) > 0
}

// writeStatusFiles prints a status's file lines with an indent.
func writeStatusFiles(cmd *cobra.Command, st *domain.Status, indent string) {
	for _, group := range []struct {
		code  string
		paths []string
	}{{"A", st.Staged}, {"D", st.Deleted}, {"M", st.Modified}, {"?", st.Untracked}, {"!", st.Missing}, {"C", st.Conflicts}} {
		for _, p := range group.paths {
			cmd.Printf("%s%s  %s\n", indent, group.code, p)
		}
	}
}

// warnUnpinnedExternals is the nipa tag -c warning for externals a tag
// would not reproduce.
func warnUnpinnedExternals(cmd *cobra.Command, root string) {
	unpinned := usecase.UnpinnedExternals(root)
	if len(unpinned) == 0 {
		return
	}
	noun := "externals are"
	if len(unpinned) == 1 {
		noun = "external is"
	}
	_, _ = fmt.Fprintf(cmd.ErrOrStderr(), "warning: %d %s not pinned; the tag will not reproduce them (%s)\n", len(unpinned), noun, strings.Join(unpinned, ", "))
}
