package mcp

import (
	"context"
	"io/fs"
	"regexp"
	"testing"

	"github.com/stretchr/testify/require"

	agentplugin "github.com/nipalab/nipa/plugins/agent"
)

var toolName = regexp.MustCompile(`\bnipa_[a-z_]+\b`)

func TestInstructions_SentOnInitialize(t *testing.T) {
	session := connect(t, Options{NewUseCases: offlineUseCases})
	require.Equal(t, instructions, session.InitializeResult().Instructions)
	require.Less(t, len(instructions), 2000, "clients keep this in context for the whole session")
}

func TestInstructionsAndSkill_NameRealTools(t *testing.T) {
	session := connect(t, Options{NewUseCases: offlineUseCases, Allow: AllCaps()})
	known := toolNames(t, session)
	prompts, err := session.ListPrompts(context.Background(), nil)
	require.NoError(t, err)
	for _, p := range prompts.Prompts {
		known[p.Name] = true
	}
	check := func(source, text string) {
		for _, name := range toolName.FindAllString(text, -1) {
			require.True(t, known[name], "%s names the unknown tool %s", source, name)
		}
	}
	check("instructions", instructions)
	require.NoError(t, fs.WalkDir(agentplugin.Skill(), ".", func(name string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			return err
		}
		data, err := fs.ReadFile(agentplugin.Skill(), name)
		check(name, string(data))
		return err
	}))
}
