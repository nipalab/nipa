package cli

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/require"
)

func TestSkillInstall_WorkingCopy(t *testing.T) {
	root := setupRepo(t, "main")
	sub := filepath.Join(root, "src")
	require.NoError(t, os.MkdirAll(sub, 0o755))
	cli := newStageCli()

	out, err := runCmdInDir(t, sub, cli.setupSkillCmd(), "install", "--agents-md")
	require.NoError(t, err)
	require.Contains(t, out, "nipa add .claude/skills/nipa .agents/skills/nipa AGENTS.md")
	for _, name := range []string{".claude/skills/nipa/SKILL.md", ".agents/skills/nipa/references/git-to-nipa.md", "AGENTS.md"} {
		require.FileExists(t, filepath.Join(root, name))
	}

	out, err = runCmdInDir(t, root, cli.setupSkillCmd(), "install", "--agents-md")
	require.NoError(t, err)
	require.Contains(t, out, "up to date")
	require.NotContains(t, out, "nipa add")

	writeFile(t, root, ".claude/skills/nipa/SKILL.md", "mine")
	_, err = runCmdInDir(t, root, cli.setupSkillCmd(), "install")
	require.ErrorContains(t, err, ".claude/skills/nipa/SKILL.md")
	_, err = runCmdInDir(t, root, cli.setupSkillCmd(), "install", "--force")
	require.NoError(t, err)

	writeFile(t, root, "AGENTS.md", "<!-- nipa:begin -->\n")
	_, err = runCmdInDir(t, root, cli.setupSkillCmd(), "install", "--agents-md")
	require.Error(t, err)
}

func TestSkillInstall_BrokenAgentsFileWritesNothing(t *testing.T) {
	root := setupRepo(t, "main")
	writeFile(t, root, "AGENTS.md", "<!-- nipa:begin -->\n")

	_, err := runCmdInDir(t, root, newStageCli().setupSkillCmd(), "install", "--agents-md")
	require.ErrorContains(t, err, "without")
	require.NoDirExists(t, filepath.Join(root, ".claude"))
	require.NoDirExists(t, filepath.Join(root, ".agents"))
}

func TestSkillInstall_GlobalAndAgent(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("USERPROFILE", home)
	cli := newStageCli()

	out, err := runCmdInDir(t, t.TempDir(), cli.setupSkillCmd(), "install", "--global", "--agent", "claude")
	require.NoError(t, err)
	require.NotContains(t, out, "nipa add")
	require.FileExists(t, filepath.Join(home, ".claude/skills/nipa/SKILL.md"))
	require.NoDirExists(t, filepath.Join(home, ".agents"))

	_, err = runCmdInDir(t, t.TempDir(), cli.setupSkillCmd(), "install", "--global", "--agents-md")
	require.ErrorContains(t, err, "--global")
	_, err = runCmdInDir(t, t.TempDir(), cli.setupSkillCmd(), "install", "--agent", "clippy")
	require.ErrorContains(t, err, "unknown agent")
	_, err = runCmdInDir(t, t.TempDir(), cli.setupSkillCmd(), "install")
	require.ErrorContains(t, err, "not a nipa repository")
}

func TestSkillShow(t *testing.T) {
	cli := newStageCli()
	out, err := runCmdInDir(t, t.TempDir(), cli.setupSkillCmd(), "show")
	require.NoError(t, err)
	require.Contains(t, out, "name: nipa")

	for _, name := range []string{"merge-requests", "references/merge-requests.md"} {
		out, err = runCmdInDir(t, t.TempDir(), cli.setupSkillCmd(), "show", name)
		require.NoError(t, err)
		require.Contains(t, out, "# Merge requests")
	}
	for _, name := range []string{"nope", "../SKILL"} {
		_, err = runCmdInDir(t, t.TempDir(), cli.setupSkillCmd(), "show", name)
		require.ErrorContains(t, err, "game-assets, git-to-nipa")
	}
}
