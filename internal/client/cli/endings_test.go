package cli

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/nipalab/nipa/internal/chunker"
	"github.com/nipalab/nipa/internal/client/output"
	"github.com/nipalab/nipa/internal/client/usecase"
	serverDomain "github.com/nipalab/nipa/internal/domain"
)

const endingsHint = "  hint: files are stored exactly as they are; if this was not intended, change the line endings back and add them again\n"

func setupEndingsRepo(t *testing.T) string {
	t.Helper()
	root := setupDiffRepo(t, map[string]string{"a.txt": "one\ntwo\n", "b.txt": "one\r\ntwo\r\n", "c.txt": "one\ntwo\n"})
	writeFile(t, root, "a.txt", "one\r\ntwo\r\n")
	writeFile(t, root, "b.txt", "one\ntwo\n")
	writeFile(t, root, "c.txt", "one\r\ntwo\n")
	writeFile(t, root, "new.txt", "one\r\ntwo\r\n")
	return root
}

const endingsWarnings = "warning: 1 file(s) with mixed LF and CRLF line endings: c.txt\n" +
	"warning: 1 file(s) changed line endings from LF to CRLF: a.txt\n" +
	"warning: 1 file(s) changed line endings from CRLF to LF: b.txt\n"

func TestAddCmd_WarnsAboutLineEndings(t *testing.T) {
	root := setupEndingsRepo(t)
	out, err := runCmdInDir(t, root, newStageCli().setupAddCmd(), ".")
	require.NoError(t, err)
	require.Equal(t, endingsWarnings+endingsHint, out)
	require.Equal(t, []string{"a.txt", "b.txt", "c.txt", "new.txt"}, stagedPathsAt(t, root), "the warning stops nothing")

	out, err = runCmdInDir(t, root, newStageCli().setupAddCmd(), "new.txt")
	require.NoError(t, err)
	require.Empty(t, out, "a new file with uniform CRLF endings is fine")
}

func TestPushCmd_WarnsAboutLineEndings(t *testing.T) {
	root := setupEndingsRepo(t)
	for _, p := range []string{"a.txt", "b.txt", "c.txt", "new.txt"} {
		stagePath(t, root, p)
	}
	client := &fakePushClient{}
	cmd := newPushCli(t, client).setupPushCmd()
	var stdout, stderr strings.Builder
	cmd.SetOut(&stdout)
	cmd.SetErr(&stderr)
	cmd.SetArgs([]string{"-m", "push"})
	t.Chdir(root)
	require.NoError(t, cmd.Execute())
	require.Equal(t, endingsWarnings, stderr.String())
	require.Contains(t, stdout.String(), "Uploaded")
	require.NotContains(t, stdout.String(), "warning")
	require.Len(t, client.files, 4)
}

func TestPushCmd_DryRunJSONHasNoEndingWarning(t *testing.T) {
	root := setupEndingsRepo(t)
	stagePath(t, root, "a.txt")
	out, err := runCmdInDir(t, root, newPushCli(t, &fakePushClient{}).setupPushCmd(), "--dry-run", "--json")
	require.NoError(t, err)
	require.True(t, json.Valid([]byte(out)), out)
}

// A tracked LF file is saved with CRLF endings, as an editor on Windows does:
// add warns, diff says so in one line, and push warns and sends the bytes that
// are on disk.
func TestLineEndings_EditorSavesTrackedFileAsCRLF(t *testing.T) {
	const saved = "using System;\r\n\r\nclass A {}\r\n"
	root := setupDiffRepo(t, map[string]string{"src.cs": "using System;\n\nclass A {}\n"})
	writeFile(t, root, "src.cs", saved)
	const warning = "warning: 1 file(s) changed line endings from LF to CRLF: src.cs\n"

	out, err := runCmdInDir(t, root, newStageCli().setupAddCmd(), "src.cs")
	require.NoError(t, err)
	require.Equal(t, warning+endingsHint, out)

	out, err = runCmdInDir(t, root, newDiffCmd(t), "--no-color", "--no-pager")
	require.NoError(t, err)
	require.Equal(t, "diff --nipa a/src.cs b/src.cs\nOnly line endings changed (LF -> CRLF)\n", out)

	client := &fakePushClient{}
	out, err = runCmdInDir(t, root, newPushCli(t, client).setupPushCmd(), "-m", "save as CRLF")
	require.NoError(t, err)
	require.Contains(t, out, warning)

	require.Len(t, client.files, 1)
	file := client.files[0]
	require.False(t, file.IsBinary)
	require.Equal(t, int64(len(saved)), file.SizeBytes)
	uploaded := map[serverDomain.Hash][]byte{}
	for _, window := range client.uploaded {
		for _, ch := range window {
			uploaded[ch.Hash] = ch.Data
		}
	}
	var pushed []byte
	for _, h := range file.ChunkHashes {
		require.Contains(t, uploaded, h)
		pushed, err = chunker.DecodeAppend(pushed, file.Encoding, uploaded[h])
		require.NoError(t, err)
	}
	require.Equal(t, saved, string(pushed), "the bytes are sent as they are")
	onDisk, err := os.ReadFile(filepath.Join(root, "src.cs"))
	require.NoError(t, err)
	require.Equal(t, saved, string(onDisk), "the working file is not touched")
}

func TestWarnEndings_Aggregates(t *testing.T) {
	var out strings.Builder
	require.False(t, warnEndings(&out, usecase.EndingReport{}))
	require.Empty(t, out.String())
	require.True(t, warnEndings(&out, usecase.EndingReport{ToCRLF: usecase.EndingFiles{Count: 1200, Examples: []string{"a", "b", "c"}}}))
	require.Equal(t, "warning: 1200 file(s) changed line endings from LF to CRLF: a, b, c and 1197 more\n", out.String())
}

func TestDiffCmd_OnlyLineEndings(t *testing.T) {
	root := setupEndingsRepo(t)
	out, err := runCmdInDir(t, root, newDiffCmd(t), "--no-color", "--no-pager")
	require.NoError(t, err)
	require.Equal(t, strings.Join([]string{
		"diff --nipa a/a.txt b/a.txt",
		"Only line endings changed (LF -> CRLF)",
		"diff --nipa a/b.txt b/b.txt",
		"Only line endings changed (CRLF -> LF)",
		"diff --nipa a/c.txt b/c.txt",
		"Only line endings changed (LF -> mixed LF/CRLF)",
		"",
	}, "\n"), out)

	for flag, want := range map[string]string{
		"-w":            "",
		"-b":            "",
		"--name-only":   "a.txt\nb.txt\nc.txt\n",
		"--name-status": "M\ta.txt\nM\tb.txt\nM\tc.txt\n",
	} {
		out, err = runCmdInDir(t, root, newDiffCmd(t), "--no-color", "--no-pager", flag)
		require.NoError(t, err)
		require.Equal(t, want, out, flag)
	}
	out, err = runCmdInDir(t, root, newDiffCmd(t), "--no-color", "--no-pager", "--stat")
	require.NoError(t, err)
	require.Contains(t, out, "a.txt | 4 ++--")
}

func TestDiffCmd_OnlyLineEndingsJSON(t *testing.T) {
	root := setupEndingsRepo(t)
	writeFile(t, root, "b.txt", "one\nTWO\n")
	out, err := runCmdInDir(t, root, newDiffCmd(t), "--json")
	require.NoError(t, err)
	var got output.Diff
	require.NoError(t, json.Unmarshal([]byte(out), &got))
	require.Len(t, got.Changes, 3)
	require.Equal(t, "LF -> CRLF", got.Changes[0].LineEndings)
	require.Len(t, got.Changes[0].Hunks, 1, "the hunks stay")
	require.Empty(t, got.Changes[1].LineEndings)
}

func TestColorizePatchLine_EndingsNote(t *testing.T) {
	note := "Only line endings changed (LF -> CRLF)"
	require.Equal(t, ansiBold+note+ansiColorReset, colorizePatchLine(note))
}
