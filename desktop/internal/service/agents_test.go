package service

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/nipalab/nipa/desktop/internal/clipath"
)

func TestService_Skill(t *testing.T) {
	root := t.TempDir()
	h := newHarness()
	h.store.repos = []string{root}
	changed := 0
	h.svc.Events = func(name string, _ any) {
		if name == EventRepoChanged {
			changed++
		}
	}
	st, err := h.svc.SkillStatus(root)
	require.NoError(t, err)
	require.Equal(t, SkillMissing, st.Status)

	st, err = h.svc.InstallSkill(root, true, false)
	require.NoError(t, err)
	require.Equal(t, SkillState{Status: SkillCurrent, Paths: []string{".claude/skills/nipa", ".agents/skills/nipa"}, AgentsFile: true}, st)
	require.Equal(t, 1, changed)

	// An old AGENTS.md section makes the install outdated, and updating brings
	// it back without asking for it again.
	agents := filepath.Join(root, "AGENTS.md")
	require.NoError(t, os.WriteFile(agents, []byte("<!-- nipa:begin -->\nold\n<!-- nipa:end -->\n"), 0o600))
	st, err = h.svc.SkillStatus(root)
	require.NoError(t, err)
	require.Equal(t, SkillOutdated, st.Status)

	// A clone set up for one agent stays that way.
	require.NoError(t, os.RemoveAll(filepath.Join(root, ".agents")))
	st, err = h.svc.InstallSkill(root, false, false)
	require.NoError(t, err)
	require.Equal(t, SkillState{Status: SkillCurrent, Paths: []string{".claude/skills/nipa"}, AgentsFile: true}, st)
	data, err := os.ReadFile(agents)
	require.NoError(t, err)
	require.NotContains(t, string(data), "old\n")

	skill := filepath.Join(root, ".claude", "skills", "nipa", "SKILL.md")
	require.NoError(t, os.WriteFile(skill, []byte("mine"), 0o600))
	st, err = h.svc.SkillStatus(root)
	require.NoError(t, err)
	require.Equal(t, SkillEdited, st.Status)
	require.Equal(t, []string{".claude/skills/nipa/SKILL.md"}, st.Edited)
	_, err = h.svc.InstallSkill(root, false, false)
	require.ErrorContains(t, err, "edited")
	st, err = h.svc.InstallSkill(root, false, true)
	require.NoError(t, err)
	require.Equal(t, SkillCurrent, st.Status)
}

func TestService_SkillErrors(t *testing.T) {
	root := t.TempDir()
	h := newHarness()
	_, err := h.svc.SkillStatus(root)
	require.Error(t, err, "unknown clone")
	_, err = h.svc.InstallSkill(root, false, false)
	require.Error(t, err, "unknown clone")

	h.store.repos = []string{root}
	require.NoError(t, os.WriteFile(filepath.Join(root, "AGENTS.md"), []byte("<!-- nipa:begin -->"), 0o600))
	_, err = h.svc.InstallSkill(root, true, false)
	require.Error(t, err, "a damaged section")
	require.NoDirExists(t, filepath.Join(root, ".claude"))

	require.NoError(t, os.MkdirAll(filepath.Join(root, ".claude", "skills", "nipa", "SKILL.md"), 0o755))
	_, err = h.svc.SkillStatus(root)
	require.Error(t, err)
	_, err = h.svc.InstallSkill(root, false, false)
	require.Error(t, err)
}

func TestService_GlobalSkill(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("USERPROFILE", home)
	h := newHarness()
	st, err := h.svc.GlobalSkillStatus()
	require.NoError(t, err)
	require.Equal(t, SkillMissing, st.Status)
	st, err = h.svc.InstallGlobalSkill(false)
	require.NoError(t, err)
	require.Equal(t, SkillCurrent, st.Status)
	require.FileExists(t, filepath.Join(home, ".agents", "skills", "nipa", "SKILL.md"))
	require.NoFileExists(t, filepath.Join(home, "AGENTS.md"))
}

func TestService_CommandLine(t *testing.T) {
	bin := t.TempDir()
	t.Setenv("PATH", bin)
	t.Setenv("HOME", t.TempDir())
	h := newHarness()
	st, err := h.svc.CommandLine()
	require.NoError(t, err)
	require.Equal(t, clipath.StatusUnavailable, st.Status, "no nipa next to the test binary")
	_, err = h.svc.InstallCommandLine()
	require.Error(t, err)

	require.NoError(t, os.WriteFile(filepath.Join(bin, "nipa"), []byte("x"), 0o755))
	st, err = h.svc.InstallCommandLine()
	require.NoError(t, err)
	require.Equal(t, clipath.State{Status: clipath.StatusReady, Path: filepath.Join(bin, "nipa")}, st)
}
