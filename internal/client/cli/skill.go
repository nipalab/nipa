package cli

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strings"

	"github.com/spf13/cobra"

	"github.com/nipalab/nipa/internal/client/agentskill"
	"github.com/nipalab/nipa/internal/client/domain"
	"github.com/nipalab/nipa/internal/client/localrepo"
	agentplugin "github.com/nipalab/nipa/plugins/agent"
)

const agentsFile = "AGENTS.md"

func (c *Cli) setupSkillCmd() *cobra.Command {
	cmd := &cobra.Command{
		Use:   "skill",
		Short: "Teach AI coding agents how to use nipa",
	}
	cmd.AddCommand(c.setupSkillInstallCmd(), c.setupSkillShowCmd())
	return cmd
}

func (c *Cli) setupSkillInstallCmd() *cobra.Command {
	cmd := &cobra.Command{
		Use:   "install",
		Short: "Install the nipa skill for AI coding agents",
		Long: "Write the nipa skill (instructions for AI coding agents, in the Agent Skills format) into the working copy: " +
			".claude/skills/nipa for Claude Code and .agents/skills/nipa for other agents. Stage and push the files to share them " +
			"with the team, or use --global to install into your home folder for every project. Run it again after upgrading nipa " +
			"to update the files; files you edited are kept unless --force is given.",
		Args:          cobra.NoArgs,
		SilenceErrors: true,
		SilenceUsage:  true,
		RunE: func(cmd *cobra.Command, _ []string) error {
			global, _ := cmd.Flags().GetBool("global")
			force, _ := cmd.Flags().GetBool("force")
			agentsMD, _ := cmd.Flags().GetBool("agents-md")
			agents, _ := cmd.Flags().GetStringSlice("agent")

			if global && agentsMD {
				return domain.NewUserError("--agents-md writes to the working copy and cannot be combined with --global")
			}
			dirs, err := agentskill.Dirs(agents)
			if err != nil {
				return err
			}
			base, err := skillBase(global)
			if err != nil {
				return err
			}
			// Planned first: a broken AGENTS.md must not leave half an install.
			var block agentskill.Block
			if agentsMD {
				if block, err = agentskill.PlanBlock(filepath.Join(base, agentsFile)); err != nil {
					return err
				}
			}
			results, err := agentskill.Install(base, dirs, agentplugin.Skill(), force)
			if err != nil {
				return err
			}
			out := cmd.OutOrStdout()
			var changed []string
			report := func(path string, status agentskill.Status) {
				_, _ = fmt.Fprintf(out, "%s: %s\n", filepath.Join(base, filepath.FromSlash(path)), status)
				if status != agentskill.StatusUnchanged {
					changed = append(changed, path)
				}
			}
			for _, r := range results {
				report(r.Dir, r.Status)
			}
			if agentsMD {
				if err := block.Write(); err != nil {
					return err
				}
				report(agentsFile, block.Status)
			}
			if !global && len(changed) > 0 {
				_, _ = fmt.Fprintf(out, "To share it with the team, run: nipa add %s\n", strings.Join(changed, " "))
			}
			return nil
		},
	}
	cmd.Flags().Bool("global", false, "Install into your home folder instead of the working copy")
	cmd.Flags().StringSlice("agent", nil, "Only install for these agents: "+strings.Join(agentskill.Agents(), ", ")+" (default: all)")
	cmd.Flags().Bool("agents-md", false, "Also add a short nipa section to the AGENTS.md of the working copy")
	cmd.Flags().Bool("force", false, "Overwrite skill files that were edited")
	return cmd
}

func skillBase(global bool) (string, error) {
	if global {
		return os.UserHomeDir()
	}
	root, err := localrepo.FindRepoRoot()
	if err != nil {
		return "", domain.NewUserError("not a nipa repository (or any of the parent directories); use --global to install the skill for your user").
			WithHint("run this command inside a nipa clone, or install the skill for your user", "nipa skill install --global")
	}
	return root, nil
}

func (c *Cli) setupSkillShowCmd() *cobra.Command {
	return &cobra.Command{
		Use:   "show [reference]",
		Short: "Print the nipa skill, or one of its references",
		Long: "Print the skill text, for agents that do not read skill folders. Pass a reference name, for example " +
			"merge-requests, to print that file.",
		Args:          cobra.MaximumNArgs(1),
		SilenceErrors: true,
		SilenceUsage:  true,
		RunE: func(cmd *cobra.Command, args []string) error {
			skill := agentplugin.Skill()
			name := "SKILL.md"
			if len(args) == 1 {
				name = "references/" + strings.TrimSuffix(strings.TrimPrefix(args[0], "references/"), ".md") + ".md"
			}
			data, err := fs.ReadFile(skill, name)
			if errors.Is(err, fs.ErrNotExist) || errors.Is(err, fs.ErrInvalid) {
				return domain.NewUserError(fmt.Sprintf("unknown reference %q (expected one of %s)", args[0], strings.Join(skillReferences(skill), ", ")))
			}
			if err != nil {
				return err
			}
			_, err = cmd.OutOrStdout().Write(data)
			return err
		},
	}
}

func skillReferences(skill fs.FS) []string {
	matches, _ := fs.Glob(skill, "references/*.md")
	for i, m := range matches {
		matches[i] = strings.TrimSuffix(strings.TrimPrefix(m, "references/"), ".md")
	}
	return matches
}
