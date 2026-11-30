package cli

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/signal"
	"syscall"

	"github.com/nipalab/nipa/internal/client/domain"
	"github.com/nipalab/nipa/internal/client/localrepo"
	"github.com/nipalab/nipa/internal/client/output"
	"github.com/nipalab/nipa/internal/client/usecase"
	serverDomain "github.com/nipalab/nipa/internal/domain"
	"github.com/nipalab/nipa/internal/snow"
	"github.com/spf13/cobra"
	"golang.org/x/term"
)

// defaultLogLimit is how many commits `nipa log` shows without -n or --all.
const defaultLogLimit = 100

func (c *Cli) setupLogCmd() *cobra.Command {
	cmd := &cobra.Command{
		Use:   "log",
		Short: "Show commit history",
		Long: fmt.Sprintf("Show the commit history of the current branch, newest first. Shows the latest %d commits unless -n or --all is given; "+
			"-n 0 and --all show the full history. Displays an interactive, scrollable list when stdout is a terminal "+
			"(further commits are fetched as you scroll); use --oneline for one line per commit, or --no-pager to print without the interactive pager.", defaultLogLimit),
		Args:          cobra.NoArgs,
		SilenceErrors: true,
		SilenceUsage:  true,
		RunE: func(cmd *cobra.Command, args []string) error {
			cfg, err := c.loadConfig()
			if err != nil {
				return err
			}
			limit, defaulted, err := logLimitFromFlags(cmd)
			if err != nil {
				return err
			}
			oneline, _ := cmd.Flags().GetBool("oneline")
			noPager, _ := cmd.Flags().GetBool("no-pager")
			ctx := context.Background()
			pager, err := c.openLog(ctx, cfg, limit)
			if err != nil {
				return err
			}
			hint := ""
			if defaulted {
				hint = logMoreHint(limit)
			}
			out := cmd.OutOrStdout()
			if !jsonRequested(cmd) && !noPager && isTTY(out) {
				return c.runLogInteractive(ctx, out, os.Stdin, pager, oneline, hint)
			}
			if jsonRequested(cmd) {
				err = writeLogJSON(ctx, out, pager)
			} else {
				err = streamLogPlain(ctx, out, pager, oneline)
			}
			if err == nil && hint != "" && pager.More() {
				_, _ = fmt.Fprintln(cmd.ErrOrStderr(), hint)
			}
			return err
		},
	}
	cmd.Flags().IntP("limit", "n", 0, fmt.Sprintf("Maximum number of commits to show (default %d; 0 = full history)", defaultLogLimit))
	cmd.Flags().Bool("all", false, "Show the full history (same as -n 0)")
	cmd.Flags().BoolP("oneline", "o", false, "Show one line per commit")
	cmd.Flags().Bool("no-pager", false, "Print log without the interactive pager")
	addJSONFlag(cmd)
	return cmd
}

// logLimitFromFlags returns the number of commits to show (0 = all) and
// whether it is the default limit, the only case that prints the hint.
func logLimitFromFlags(cmd *cobra.Command) (int, bool, error) {
	all, _ := cmd.Flags().GetBool("all")
	limit, _ := cmd.Flags().GetInt("limit")
	switch {
	case limit < 0:
		return 0, false, domain.NewUserError("--limit must be 0 (full history) or a positive number")
	case all && limit > 0:
		return 0, false, domain.NewUserError("--all cannot be combined with a positive -n/--limit")
	case all:
		return 0, false, nil
	case cmd.Flags().Changed("limit"):
		return limit, false, nil
	}
	return defaultLogLimit, true, nil
}

// logMoreHint tells the user how to see past the default limit.
func logMoreHint(limit int) string {
	return fmt.Sprintf("Showing the latest %d commits; use -n <count> or --all to see more.", limit)
}

// runLogInteractive shows the log in the scrollable pager. The first page is
// fetched before the pager takes over the screen (so errors print normally);
// every further page is fetched only when scrolling nears the loaded end, and
// quitting cancels any fetch in flight. hint, when set, becomes the last line
// once the walk stops at the limit with more history left.
func (c *Cli) runLogInteractive(ctx context.Context, out io.Writer, in *os.File, pager *usecase.CommitLogPager, oneline bool, hint string) error {
	load := logPageLoader(pager, oneline, hint)
	lines, done, err := load(ctx)
	if err != nil {
		return err
	}
	if done {
		load = nil
	}
	return runInteractiveLazyPager(out, in, lines, load, logFooter)
}

// logPageLoader turns each next page of the pager into pager lines.
func logPageLoader(pager *usecase.CommitLogPager, oneline bool, hint string) lineLoader {
	return func(ctx context.Context) ([]string, bool, error) {
		page, err := pager.Next(ctx)
		if err != nil {
			return nil, false, err
		}
		lines := logLines(page, oneline, true)
		done := pager.Done()
		if done && hint != "" && pager.More() {
			lines = append(lines, hint)
		}
		return lines, done, nil
	}
}

// streamLogPlain prints the log page by page as it arrives, so memory stays
// flat and output starts after the first page. A reader that went away (a
// closed pipe, e.g. `nipa log --all | head`) ends the walk without an error.
func streamLogPlain(ctx context.Context, out io.Writer, pager *usecase.CommitLogPager, oneline bool) error {
	// Go kills the process with SIGPIPE when a write to stdout hits a closed
	// pipe; ignoring it turns that into the EPIPE error handled below.
	signal.Ignore(syscall.SIGPIPE)
	for {
		page, err := pager.Next(ctx)
		if err != nil {
			return err
		}
		if len(page) == 0 {
			return nil
		}
		if err := printLogPlain(out, page, oneline); err != nil {
			if isClosedPipe(err) {
				return nil
			}
			return err
		}
	}
}

// writeLogJSON collects the requested commits and writes them as one JSON
// document.
func writeLogJSON(ctx context.Context, out io.Writer, pager *usecase.CommitLogPager) error {
	var entries []*serverDomain.CommitLogEntry
	for {
		page, err := pager.Next(ctx)
		if err != nil {
			return err
		}
		if len(page) == 0 {
			return output.WriteJSON(out, output.NewLog(entries))
		}
		entries = append(entries, page...)
	}
}

func isClosedPipe(err error) bool {
	return errors.Is(err, syscall.EPIPE) || errors.Is(err, io.ErrClosedPipe)
}

// runInteractivePager puts the input terminal in raw mode, watches for window
// resize signals, and drives the scrollable pager until the user quits.
func runInteractivePager(out io.Writer, in *os.File, lines []string, footer func(*logViewport) string) error {
	return runInteractiveLazyPager(out, in, lines, nil, footer)
}

// runInteractiveLazyPager is runInteractivePager with more lines loaded on
// demand by load (nil when lines is everything).
func runInteractiveLazyPager(out io.Writer, in *os.File, lines []string, load lineLoader, footer func(*logViewport) string) error {
	fd := int(in.Fd())
	state, err := term.MakeRaw(fd)
	if err != nil {
		return err
	}
	defer func() { _ = term.Restore(fd, state) }()
	sigs := make(chan os.Signal, 1)
	notifyResize(sigs)
	defer signal.Stop(sigs)
	return runLazyViewportPager(out, in, lines, load, footer, func() (int, int) {
		w, h, err := term.GetSize(fd)
		if err != nil {
			return 80, 24
		}
		return w, h
	}, sigs)
}

// openLog connects to the server and opens a pager over the branch history
// (or the detached pin's), capped at limit commits (0 = all).
func (c *Cli) openLog(ctx context.Context, cfg *domain.Config, limit int) (*usecase.CommitLogPager, error) {
	nipaUrl, err := domain.ParseNipaUrl(cfg.Url)
	if err != nil {
		return nil, err
	}
	if err := c.connector.Connect(ctx, nipaUrl.Origin); err != nil {
		return nil, err
	}
	opts := []usecase.CommitLogOption{}
	if limit > 0 {
		opts = append(opts, usecase.WithCommitLogMax(limit))
	}
	if cfg.Head != nil {
		start, err := detachedLogStart()
		if err != nil {
			return nil, err
		}
		if start != nil {
			opts = append(opts, usecase.WithCommitLogStart(*start))
		}
	}
	return c.useCase.Repo().OpenLog(ctx, nipaUrl.Host, nipaUrl.Org, nipaUrl.Project, cfg.Branch, opts...)
}

// detachedLogStart resolves the pinned commit a detached working copy walks
// history from. A missing or unparsable pin falls back to the branch head.
func detachedLogStart() (*snow.ID, error) {
	root, err := localrepo.FindRepoRoot()
	if err != nil {
		return nil, err
	}
	lr := localrepo.NewLocalRepo()
	if err := lr.Init(root); err != nil {
		return nil, err
	}
	defer func() { _ = lr.Close() }()
	pin, err := lr.LoadCommit()
	if err != nil {
		return nil, err
	}
	if pin == nil || pin.CommitID == "" {
		return nil, nil
	}
	id, err := snow.ParseBase36(pin.CommitID)
	if err != nil {
		return nil, nil
	}
	return &id, nil
}

func isTTY(w io.Writer) bool {
	f, ok := w.(*os.File)
	if !ok {
		return false
	}
	return term.IsTerminal(int(f.Fd()))
}
