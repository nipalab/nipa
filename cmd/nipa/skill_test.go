package main

import (
	"io/fs"
	"regexp"
	"strings"
	"testing"

	"github.com/spf13/cobra"
	"github.com/stretchr/testify/require"

	"github.com/nipalab/nipa/internal/client/cli"
	agentplugin "github.com/nipalab/nipa/plugins/agent"
)

var (
	inlineCode = regexp.MustCompile("`(nipa [^`]+)`")
	shellWord  = regexp.MustCompile(`"[^"]*"|\S+`)
)

// skillCommands returns every nipa command line in a skill file: the lines of
// its shell blocks and its inline code.
func skillCommands(text string) []string {
	var out []string
	fenced := false
	for _, line := range strings.Split(text, "\n") {
		if strings.HasPrefix(line, "```") {
			fenced = !fenced
			continue
		}
		if fenced {
			line, _, _ = strings.Cut(line, " #")
			if strings.HasPrefix(line, "nipa ") {
				out = append(out, strings.TrimSpace(line))
			}
			continue
		}
		for _, m := range inlineCode.FindAllStringSubmatch(line, -1) {
			out = append(out, m[1])
		}
	}
	return out
}

// checkCommand parses line against the real command tree without running it.
func checkCommand(line string) error {
	root := cli.NewCli(&Registry{}, nil).Command(newMCPCommand(newServeTestClient, fakeStorage{}))
	words := shellWord.FindAllString(line, -1)[1:]
	cmd, rest, err := root.Find(words)
	if err != nil || len(rest) == 0 {
		return err
	}
	cmd.InitDefaultHelpFlag()
	if err := cmd.ParseFlags(rest); err != nil {
		return err
	}
	if help, _ := cmd.Flags().GetBool("help"); help {
		return nil
	}
	if !cmd.Runnable() {
		return cobra.NoArgs(cmd, cmd.Flags().Args())
	}
	return cmd.ValidateArgs(cmd.Flags().Args())
}

func TestSkill_CommandsExist(t *testing.T) {
	checked := 0
	err := fs.WalkDir(agentplugin.Skill(), ".", func(name string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			return err
		}
		data, err := fs.ReadFile(agentplugin.Skill(), name)
		require.NoError(t, err)
		for _, line := range skillCommands(string(data)) {
			if strings.HasPrefix(line, "nipa <command>") {
				continue
			}
			require.NoError(t, checkCommand(line), "%s: %s", name, line)
			checked++
		}
		return nil
	})
	require.NoError(t, err)
	require.Greater(t, checked, 80, "the skill's commands were not found")
}

func TestCheckCommand_RejectsWrongCommands(t *testing.T) {
	for _, line := range []string{
		"nipa commit",
		"nipa mr approve 3",
		"nipa push --amend",
		"nipa clone http://host/org/project",
	} {
		require.Error(t, checkCommand(line), line)
	}
}
