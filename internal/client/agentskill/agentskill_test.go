package agentskill

import (
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"testing/fstest"

	"github.com/stretchr/testify/require"

	"github.com/nipalab/nipa/internal/client/domain"
)

func skillFS(files map[string]string) fstest.MapFS {
	out := fstest.MapFS{}
	for name, text := range files {
		out[name] = &fstest.MapFile{Data: []byte(text)}
	}
	return out
}

func read(t *testing.T, parts ...string) string {
	t.Helper()
	data, err := os.ReadFile(filepath.Join(parts...))
	require.NoError(t, err)
	return string(data)
}

func write(t *testing.T, text string, parts ...string) {
	t.Helper()
	name := filepath.Join(parts...)
	require.NoError(t, os.MkdirAll(filepath.Dir(name), 0o755))
	require.NoError(t, os.WriteFile(name, []byte(text), 0o644))
}

func TestDirs(t *testing.T) {
	dirs, err := Dirs(nil)
	require.NoError(t, err)
	require.Equal(t, []string{claudeDir, sharedDir}, dirs)

	dirs, err = Dirs([]string{"Codex", " cursor", "claude"})
	require.NoError(t, err)
	require.Equal(t, []string{sharedDir, claudeDir}, dirs)

	_, err = Dirs([]string{"clippy"})
	require.ErrorContains(t, err, `unknown agent "clippy" (expected one of agents, claude, codex`)
}

func TestInstall_FreshRepeatAndUpgrade(t *testing.T) {
	base := t.TempDir()
	dirs := []string{claudeDir, sharedDir}
	v1 := skillFS(map[string]string{"SKILL.md": "one", "references/old.md": "old", "references/gone.md": "gone"})

	res, err := Install(base, dirs, v1, false)
	require.NoError(t, err)
	require.Equal(t, []Result{{claudeDir, StatusInstalled}, {sharedDir, StatusInstalled}}, res)
	require.Equal(t, "old", read(t, base, sharedDir, "references/old.md"))

	res, err = Install(base, dirs, v1, false)
	require.NoError(t, err)
	require.Equal(t, []Result{{claudeDir, StatusUnchanged}, {sharedDir, StatusUnchanged}}, res)

	// old.md was edited and gone.md was not: only gone.md is dropped.
	write(t, "mine", base, claudeDir, "references/old.md")
	v2 := skillFS(map[string]string{"SKILL.md": "two", "references/new.md": "new"})
	res, err = Install(base, dirs, v2, false)
	require.NoError(t, err)
	require.Equal(t, []Result{{claudeDir, StatusUpdated}, {sharedDir, StatusUpdated}}, res)
	require.Equal(t, "two", read(t, base, claudeDir, "SKILL.md"))
	require.Equal(t, "new", read(t, base, claudeDir, "references/new.md"))
	require.Equal(t, "mine", read(t, base, claudeDir, "references/old.md"))
	require.NoFileExists(t, filepath.Join(base, claudeDir, "references/gone.md"))
	require.NoFileExists(t, filepath.Join(base, sharedDir, "references/old.md"))
}

func TestInstall_KeepsEditedFilesUnlessForced(t *testing.T) {
	base := t.TempDir()
	dirs := []string{claudeDir, sharedDir}
	_, err := Install(base, dirs, skillFS(map[string]string{"SKILL.md": "one"}), false)
	require.NoError(t, err)
	write(t, "mine", base, sharedDir, "SKILL.md")

	v2 := skillFS(map[string]string{"SKILL.md": "two"})
	_, err = Install(base, dirs, v2, false)
	require.ErrorContains(t, err, sharedDir+"/SKILL.md")
	var domErr *domain.Error
	require.ErrorAs(t, err, &domErr)
	require.Equal(t, "nipa skill install --force", domErr.Action)
	require.Equal(t, "one", read(t, base, claudeDir, "SKILL.md"), "nothing is written when one folder is refused")

	_, err = Install(base, dirs, v2, true)
	require.NoError(t, err)
	require.Equal(t, "two", read(t, base, sharedDir, "SKILL.md"))
}

func TestInstall_UnknownOriginCountsAsEdited(t *testing.T) {
	base := t.TempDir()
	write(t, "someone else's", base, claudeDir, "SKILL.md")
	write(t, "not json", base, claudeDir, MarkerFile)
	skill := skillFS(map[string]string{"SKILL.md": "one"})
	_, err := Install(base, []string{claudeDir}, skill, false)
	require.ErrorContains(t, err, "were edited")

	// The same content without a marker is adopted.
	write(t, "one", base, claudeDir, "SKILL.md")
	res, err := Install(base, []string{claudeDir}, skill, false)
	require.NoError(t, err)
	require.Equal(t, StatusUpdated, res[0].Status)
}

func TestInstall_MarkerCannotReachOutsideTheSkill(t *testing.T) {
	base := t.TempDir()
	write(t, "precious", base, claudeDir, "..", "precious.txt")
	write(t, `{"files":{"../precious.txt":"`+hash([]byte("precious"))+`"}}`, base, claudeDir, MarkerFile)
	_, err := Install(base, []string{claudeDir}, skillFS(map[string]string{"SKILL.md": "one"}), false)
	require.NoError(t, err)
	require.Equal(t, "precious", read(t, base, claudeDir, "..", "precious.txt"))
}

type brokenFS struct{}

func (brokenFS) Open(string) (fs.File, error) { return nil, errors.New("broken") }

func TestInstall_Errors(t *testing.T) {
	_, err := Install(t.TempDir(), []string{claudeDir}, brokenFS{}, false)
	require.ErrorContains(t, err, "broken")

	skill := skillFS(map[string]string{"SKILL.md": "one"})
	base := t.TempDir()
	require.NoError(t, os.MkdirAll(filepath.Join(base, claudeDir, "SKILL.md"), 0o755))
	_, err = Install(base, []string{claudeDir}, skill, true)
	require.Error(t, err, "a folder in the way of a file")
}

func writeBlock(name string) (Status, error) {
	b, err := PlanBlock(name)
	if err != nil {
		return "", err
	}
	return b.Status, b.Write()
}

func TestPlanBlock_ReadOnlyFile(t *testing.T) {
	name := filepath.Join(t.TempDir(), "AGENTS.md")
	write(t, "# Rules\n", name)
	require.NoError(t, os.Chmod(name, 0o444))
	if f, err := os.OpenFile(name, os.O_WRONLY, 0); err == nil {
		_ = f.Close()
		t.Skip("this user can write read-only files")
	}
	_, err := PlanBlock(name)
	require.ErrorIs(t, err, fs.ErrPermission)
}

func TestBlock(t *testing.T) {
	name := filepath.Join(t.TempDir(), "AGENTS.md")
	status, err := writeBlock(name)
	require.NoError(t, err)
	require.Equal(t, StatusInstalled, status)
	require.True(t, strings.HasPrefix(read(t, name), blockBegin+"\n## Version control: Nipa\n"))

	status, err = writeBlock(name)
	require.NoError(t, err)
	require.Equal(t, StatusUnchanged, status)

	write(t, "# Rules\n\n"+blockBegin+"\nold text\n"+blockEnd+"\n\nAfter.\n", name)
	status, err = writeBlock(name)
	require.NoError(t, err)
	require.Equal(t, StatusUpdated, status)
	text := read(t, name)
	require.True(t, strings.HasPrefix(text, "# Rules\n\n"+blockBegin))
	require.True(t, strings.HasSuffix(text, blockEnd+"\n\nAfter.\n"))
	require.NotContains(t, text, "old text")
}

func TestBlock_AppendsWithTheFilesLineEndings(t *testing.T) {
	name := filepath.Join(t.TempDir(), "AGENTS.md")
	write(t, "# Rules\r\nBe kind.\r\n", name)
	_, err := writeBlock(name)
	require.NoError(t, err)
	text := read(t, name)
	require.True(t, strings.HasPrefix(text, "# Rules\r\nBe kind.\r\n\r\n"+blockBegin+"\r\n"))
	require.Equal(t, strings.Count(text, "\n"), strings.Count(text, "\r\n"))
}

func TestBlock_Errors(t *testing.T) {
	dir := t.TempDir()
	_, err := writeBlock(dir)
	require.Error(t, err)

	name := filepath.Join(dir, "AGENTS.md")
	write(t, blockBegin+"\nno end\n", name)
	_, err = writeBlock(name)
	require.ErrorContains(t, err, "without")
	require.Equal(t, blockBegin+"\nno end\n", read(t, name))
}

func TestInstallAll(t *testing.T) {
	base := t.TempDir()
	skill := skillFS(map[string]string{"SKILL.md": "one"})
	res, err := InstallAll(base, []string{claudeDir}, skill, true, false)
	require.NoError(t, err)
	require.Equal(t, []Result{{claudeDir, StatusInstalled}, {AgentsFile, StatusInstalled}}, res)
	res, err = InstallAll(base, []string{claudeDir}, skill, false, false)
	require.NoError(t, err)
	require.Equal(t, []Result{{claudeDir, StatusUnchanged}}, res)

	broken := t.TempDir()
	write(t, blockBegin, broken, AgentsFile)
	_, err = InstallAll(broken, []string{claudeDir}, skill, true, false)
	require.Error(t, err)
	require.NoDirExists(t, filepath.Join(broken, ".claude"))
}

func TestCheck(t *testing.T) {
	base := t.TempDir()
	v1 := skillFS(map[string]string{"SKILL.md": "one"})
	v2 := skillFS(map[string]string{"SKILL.md": "two"})
	check := func(skill fs.FS) State {
		t.Helper()
		st, err := Check(base, skill)
		require.NoError(t, err)
		return st
	}
	write(t, "# Rules\n", base, AgentsFile)
	require.Equal(t, State{}, check(v1))

	_, err := InstallAll(base, []string{claudeDir}, v1, true, false)
	require.NoError(t, err)
	require.Equal(t, State{Dirs: []string{claudeDir}, Block: true}, check(v1))
	require.Equal(t, State{Dirs: []string{claudeDir}, Block: true, Outdated: true}, check(v2))

	write(t, blockBegin+"\nold\n"+blockEnd, base, AgentsFile)
	require.True(t, check(v1).Outdated, "an old section counts too")
	write(t, blockBegin, base, AgentsFile)
	require.Equal(t, State{Dirs: []string{claudeDir}}, check(v1), "a damaged section is not an error here")

	write(t, "mine", base, claudeDir, "SKILL.md")
	require.Equal(t, State{Dirs: []string{claudeDir}, Outdated: true, Edited: []string{claudeDir + "/SKILL.md"}}, check(v1))

	_, err = Check(base, brokenFS{})
	require.Error(t, err)
	require.NoError(t, os.Remove(filepath.Join(base, claudeDir, "SKILL.md")))
	require.NoError(t, os.Mkdir(filepath.Join(base, claudeDir, "SKILL.md"), 0o755))
	_, err = Check(base, v1)
	require.Error(t, err)
}
