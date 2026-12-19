package cli

import (
	"fmt"
	"time"

	"github.com/nipalab/nipa/internal/client/domain"
	"github.com/nipalab/nipa/internal/client/localrepo"
	"github.com/nipalab/nipa/internal/client/output"
	"github.com/nipalab/nipa/internal/client/usecase"
	"github.com/spf13/cobra"
)

func (c *Cli) setupLockCmd() *cobra.Command {
	cmd := &cobra.Command{
		Use:           "lock <path>",
		Short:         "Lock a binary file or directory so only you can change it",
		Long:          "Tracked binary files can only land when the pusher holds a lock on them. Lock a file before editing it, or a directory prefix to cover a whole editing pass. Adding a brand-new file needs no lock unless a directory or pre-emptive lock guards it.\n\nBy default a project uses the global lock scope: a lock applies on every branch and is released when the change lands on the default branch (a push to a feature branch keeps it), so --branch is ignored. A project admin can opt in to the branch lock scope, where locks on the default branch guard only the default branch and locks on other branches are scoped to that branch (--branch picks the branch).",
		Args:          cobra.ExactArgs(1),
		SilenceErrors: true,
		SilenceUsage:  true,
		RunE: func(cmd *cobra.Command, args []string) error {
			branch, _ := cmd.Flags().GetString("branch")
			ttlFlag, _ := cmd.Flags().GetString("ttl")
			var ttl time.Duration
			if ttlFlag != "" {
				parsed, err := time.ParseDuration(ttlFlag)
				if err != nil || parsed <= 0 {
					return domain.NewUserError(fmt.Sprintf("invalid --ttl %q: use a duration such as 30m or 2h", ttlFlag))
				}
				ttl = parsed
			}
			root, err := localrepo.FindRepoRoot()
			if err != nil {
				return err
			}
			lock, err := c.useCase.Lock().Lock(cmd.Context(), root, args[0], usecase.LockOptions{Branch: branch, TTL: ttl})
			if err != nil {
				return err
			}
			cmd.Printf("Locked %s (%s%s).\n", lockPathLabel(root, lock.Path), describeLockScopeIn(lock, lock.LockScope == domain.LockScopeGlobal), describeLockExpiry(lock, time.Now()))
			if lock.BranchIgnored {
				cmd.PrintErrf("note: --branch is ignored in global lock scope; the lock applies on every branch\n")
			}
			if lock.Warning != "" {
				cmd.PrintErrf("warning: %s\n", lock.Warning)
			}
			return nil
		},
	}
	cmd.Flags().String("branch", "", "Branch scope (defaults to the current branch); ignored in the global lock scope, where locks apply on every branch")
	cmd.Flags().String("ttl", "", "Release the lock automatically after this duration (1m to 168h, e.g. 2h); locking again renews it")
	cmd.AddCommand(c.setupLockListCmd(), c.setupLockRequestCmd())
	return cmd
}

func (c *Cli) setupLockListCmd() *cobra.Command {
	cmd := &cobra.Command{
		Use:           "list",
		Short:         "List active binary file locks",
		Args:          cobra.NoArgs,
		SilenceErrors: true,
		SilenceUsage:  true,
		RunE: func(cmd *cobra.Command, _ []string) error {
			root, err := localrepo.FindRepoRoot()
			if err != nil {
				return err
			}
			list, err := c.useCase.Lock().List(cmd.Context(), root)
			if err != nil {
				return err
			}
			if jsonRequested(cmd) {
				return output.WriteJSON(cmd.OutOrStdout(), output.NewLocks(list))
			}
			cmd.Printf("Lock scope: %s\n", list.Scope())
			if list == nil || len(list.Locks) == 0 {
				cmd.Println("no locks")
				return nil
			}
			global := list.Global()
			now := time.Now()
			cmd.Printf("%-40s  %-24s  %-20s  %-20s  %s\n", "PATH", "SCOPE", "HOLDER", "ACQUIRED", "EXPIRES")
			for _, lock := range list.Locks {
				via := ""
				if lock.MergeRequestNumber != nil {
					via = fmt.Sprintf("  (MR #%d)", *lock.MergeRequestNumber)
				}
				expires := "never"
				if lock.ExpiresAt != nil {
					expires = "in " + formatLockRemaining(lock.ExpiresAt.Sub(now))
				}
				if n := len(lock.Requests); n > 0 {
					via += fmt.Sprintf("  (%d release request(s))", n)
				}
				cmd.Printf("%-40s  %-24s  %-20s  %-20s  %s%s\n",
					lockPathLabel(root, lock.Path), describeLockScopeIn(lock, global), lockHolder(lock), lock.AcquiredAt.UTC().Format(time.RFC3339), expires, via)
			}
			return nil
		},
	}
	addJSONFlag(cmd)
	return cmd
}

func (c *Cli) setupLockRequestCmd() *cobra.Command {
	cmd := &cobra.Command{
		Use:           "request <path>",
		Short:         "Ask the holder of a lock to release it",
		Long:          "Notifies the holder (webhook and email) that you need the file. Asking again within 24 hours only updates your message.",
		Args:          cobra.ExactArgs(1),
		SilenceErrors: true,
		SilenceUsage:  true,
		RunE: func(cmd *cobra.Command, args []string) error {
			branch, _ := cmd.Flags().GetString("branch")
			message, _ := cmd.Flags().GetString("message")
			root, err := localrepo.FindRepoRoot()
			if err != nil {
				return err
			}
			lock, _, err := c.useCase.Lock().RequestRelease(cmd.Context(), root, args[0], branch, message)
			if err != nil {
				return err
			}
			cmd.Printf("Asked %s to release %s.\n", lockHolder(lock), lockPathLabel(root, lock.Path))
			return nil
		},
	}
	cmd.Flags().String("branch", "", "Branch scope (defaults to the current branch); ignored in the global lock scope, where locks apply on every branch")
	cmd.Flags().StringP("message", "m", "", "Optional note for the holder")
	return cmd
}

func (c *Cli) setupUnlockCmd() *cobra.Command {
	cmd := &cobra.Command{
		Use:           "unlock <path>",
		Short:         "Release a binary file lock you hold",
		Args:          cobra.ExactArgs(1),
		SilenceErrors: true,
		SilenceUsage:  true,
		RunE: func(cmd *cobra.Command, args []string) error {
			branch, _ := cmd.Flags().GetString("branch")
			root, err := localrepo.FindRepoRoot()
			if err != nil {
				return err
			}
			if err := c.useCase.Lock().Unlock(cmd.Context(), root, args[0], branch); err != nil {
				return err
			}
			cmd.Printf("Unlocked %s.\n", args[0])
			return nil
		},
	}
	cmd.Flags().String("branch", "", "Branch scope (defaults to the current branch); ignored in the global lock scope, where locks apply on every branch")
	return cmd
}

// lockPathLabel shows a lock's server path the way the working copy at root
// sees it: as is without a working root; in a re-rooted copy (nipa clone
// --root) the disk path with the server path as a hint, or the server path
// with a leading slash for a lock outside the root.
func lockPathLabel(root, server string) string {
	wr := domain.WorkingRootOf(root)
	if wr.IsIdentity() {
		return server
	}
	disk, ok := wr.ToDisk(server)
	if !ok {
		return "/" + server
	}
	if disk == "" {
		disk = "."
	}
	return fmt.Sprintf("%s (%s)", disk, server)
}

func describeLockScopeIn(lock *domain.FileLock, global bool) string {
	if global {
		return "global"
	}
	return describeLockScope(lock)
}

func describeLockScope(lock *domain.FileLock) string {
	if lock.Global {
		return "mainline"
	}
	return fmt.Sprintf("branch %q", lock.Branch)
}

func describeLockExpiry(lock *domain.FileLock, now time.Time) string {
	if lock.ExpiresAt == nil {
		return ""
	}
	return ", expires in " + formatLockRemaining(lock.ExpiresAt.Sub(now))
}

func formatLockRemaining(d time.Duration) string {
	if d <= 0 {
		return "0s"
	}
	if d < time.Minute {
		return d.Round(time.Second).String()
	}
	return d.Round(time.Minute).String()
}

func lockHolder(lock *domain.FileLock) string {
	if lock.HeldByName != "" {
		return lock.HeldByName
	}
	return lock.HeldBy
}
