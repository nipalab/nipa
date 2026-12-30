package agent

import (
	"encoding/json"
	"io/fs"
	"os"
	"regexp"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"
)

func TestSkill_FrontmatterAndLinks(t *testing.T) {
	data, err := fs.ReadFile(Skill(), "SKILL.md")
	require.NoError(t, err)
	text := string(data)

	require.True(t, strings.HasPrefix(text, "---\nname: nipa\ndescription: "))
	description := regexp.MustCompile(`(?m)^description: (.+)$`).FindStringSubmatch(text)
	require.Len(t, description, 2)
	require.LessOrEqual(t, len(description[1]), 1024, "the Agent Skills format limits the description")
	require.NotContains(t, description[1], ": ", "a colon and space breaks the unquoted YAML value")
	require.Less(t, strings.Count(text, "\n"), 500)

	links := regexp.MustCompile(`\]\((references/[^)]+)\)`).FindAllStringSubmatch(text, -1)
	linked := map[string]bool{}
	for _, l := range links {
		linked[l[1]] = true
	}
	files, err := fs.Glob(Skill(), "references/*")
	require.NoError(t, err)
	require.Len(t, linked, len(files))
	for _, f := range files {
		require.True(t, linked[f], "SKILL.md does not link %s", f)
	}
}

func TestPluginManifests(t *testing.T) {
	read := func(name string, out any) {
		data, err := os.ReadFile(name)
		require.NoError(t, err)
		require.NoError(t, json.Unmarshal(data, out), name)
	}
	var plugin struct{ Name string }
	read(".claude-plugin/plugin.json", &plugin)
	var market struct {
		Name    string
		Plugins []struct{ Name, Source string }
	}
	read("../../.claude-plugin/marketplace.json", &market)
	require.Equal(t, "nipalab", market.Name)
	require.Len(t, market.Plugins, 1)
	require.Equal(t, plugin.Name, market.Plugins[0].Name)
	require.Equal(t, "./plugins/agent", market.Plugins[0].Source)

	var servers struct {
		MCPServers map[string]struct {
			Command string
			Args    []string
		} `json:"mcpServers"`
	}
	read(".mcp.json", &servers)
	require.Equal(t, "nipa", servers.MCPServers["nipa"].Command)
	require.Equal(t, []string{"mcp"}, servers.MCPServers["nipa"].Args, "the plugin stays read-only")
}
