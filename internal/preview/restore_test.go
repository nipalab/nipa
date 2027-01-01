package preview

import (
	"os"
	"strconv"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"
)

func parseScene(t *testing.T, text string) *Scene {
	t.Helper()
	if strings.HasPrefix(strings.TrimPrefix(text, "\ufeff"), "%YAML") {
		s, err := ParseUnityYAML([]byte(text), resolveTest)
		require.NoError(t, err)
		return s
	}
	s, err := ParseGodotResource([]byte(text))
	require.NoError(t, err)
	return s
}

func restorable(old, new *Scene, id, key string) bool {
	for _, c := range DiffScenes(old, new).Changes {
		for _, p := range c.Props {
			if c.ID == id && p.Key == key {
				return p.Restorable
			}
		}
	}
	return false
}

// Every property offered in the fixtures goes back, in both directions, and
// only that property changes.
func TestRestoreProperty_Fixtures(t *testing.T) {
	for _, pair := range [][2]string{
		{"unity/Level_old.unity", "unity/Level.unity"},
		{"unity/Hero_old.mat", "unity/Hero.mat"},
		{"godot/level_old.tscn", "godot/level.tscn"},
	} {
		for _, dir := range [][2]string{pair, {pair[1], pair[0]}} {
			for _, crlf := range []bool{false, true} {
				read := func(name string, crlf bool) string {
					data, err := os.ReadFile("testdata/" + name)
					require.NoError(t, err)
					if crlf {
						return strings.ReplaceAll(string(data), "\n", "\r\n")
					}
					return string(data)
				}
				old, cur := parseScene(t, read(dir[0], false)), parseScene(t, read(dir[1], crlf))
				tried := 0
				for _, c := range DiffScenes(old, cur).Changes {
					for _, p := range c.Props {
						got, err := RestoreProperty(old, cur, c.ID, p.Key)
						if !p.Restorable {
							require.ErrorIs(t, err, ErrNotRestorable, "%s %s", c.Path, p.Key)
							continue
						}
						require.NoError(t, err, "%s %s", c.Path, p.Key)
						tried++
						if crlf {
							require.Equal(t, strings.Count(string(got), "\n"), strings.Count(string(got), "\r\n"))
						}
						for _, left := range DiffScenes(old, parseScene(t, string(got))).Changes {
							for _, q := range left.Props {
								if q.Key == "target" && !q.Restorable {
									continue // the same object, shown under its new path
								}
								require.False(t, left.ID == c.ID && q.Key == p.Key, "%s %s is still changed", c.Path, p.Key)
							}
						}
					}
				}
				require.Positive(t, tried, dir)
			}
		}
	}
}

const unityHead = "%YAML 1.1\n%TAG !u! tag:unity3d.com,2011:\n"

func TestRestoreProperty_Unity(t *testing.T) {
	obj := func(body string) string {
		return unityHead + "--- !u!114 &1\nMonoBehaviour:\n" + body + "--- !u!1 &2\nGameObject:\n  m_Name: Other\n"
	}
	for _, tc := range []struct{ name, key, old, new, want string }{
		{"one value", "speed", "  speed: 5\n  lives: 3\n", "  speed: 50\n  lives: 4\n", "  speed: 5\n  lives: 4\n"},
		{"the same line twice", "b.v", "  a:\n    v: 1\n  b:\n    v: 2\n", "  a:\n    v: 2\n  b:\n    v: 1\n", "  a:\n    v: 2\n  b:\n    v: 2\n"},
		{"wrapped reference", "ref", "  ref: {fileID: 1, guid: 9f8e7d6c5b4a39281706f5e4d3c2b1a0,\n    type: 2}\n  x: 1\n", "  ref: {fileID: 0}\n  x: 2\n", "  ref: {fileID: 1, guid: 9f8e7d6c5b4a39281706f5e4d3c2b1a0,\n    type: 2}\n  x: 2\n"},
		{"first entry of a list item", "l[0].a", "  l:\n  - a: 1\n    b: 1\n", "  l:\n  - a: 2\n    b: 2\n", "  l:\n  - a: 1\n    b: 2\n"},
		{"list value", "l[1]", "  l:\n  - 1\n  - 2\n", "  l:\n  - 3\n  - 4\n", "  l:\n  - 3\n  - 2\n"},
		{"list grew", "l[1]", "  l:\n  - 1\n", "  l:\n  - 1\n  - 2\n", "  l:\n  - 1\n"},
		{"list shrank", "l[1]", "  l:\n  - 1\n  - 2\n  z: 1\n", "  l:\n  - 1\n  z: 2\n", "  l:\n  - 1\n  - 2\n  z: 2\n"},
		{"added field", "b", "  a: 1\n  c: 1\n", "  a: 1\n  b: 2\n  c: 2\n", "  a: 1\n  c: 2\n"},
		{"removed field", "b", "  a: 1\n  b: 2\n  c: 1\n", "  a: 1\n  c: 2\n", "  a: 1\n  b: 2\n  c: 2\n"},
		{"removed first field", "a", "  a: 1\n  c: 1\n", "  c: 2\n", "  a: 1\n  c: 2\n"},
		{"material list", "l._B", "  l:\n  - _A: 1\n  - _B: 2\n", "  l:\n  - _A: 3\n  - _B: 4\n", "  l:\n  - _A: 3\n  - _B: 2\n"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			old, cur := parseScene(t, obj(tc.old)), parseScene(t, "\ufeff"+obj(tc.new))
			require.True(t, restorable(old, cur, "1", tc.key))
			got, err := RestoreProperty(old, cur, "1", tc.key)
			require.NoError(t, err)
			require.Equal(t, "\ufeff"+obj(tc.want), string(got))
		})
	}

	for _, tc := range []struct{ name, key, old, new string }{
		{"shared line", "f.a.b", "  f: {a: {b: 1}, c: 1}\n", "  f: {a: {b: 2}, c: 2}\n"},
		{"object is gone", "ref", "  ref: {fileID: 9}\n--- !u!1 &9\nGameObject:\n  m_Name: Gone\n", "  ref: {fileID: 0}\n"},
		{"only the name of the target changed", "ref", "  ref: {fileID: 9}\n--- !u!1 &9\nGameObject:\n  m_Name: A\n", "  ref: {fileID: 9}\n--- !u!1 &9\nGameObject:\n  m_Name: B\n"},
		{"list of scene objects", "l[0]", "  l:\n  - {fileID: 1}\n", "  l:\n  - {fileID: 2}\n"},
		{"inside a list", "l[1]", "  l:\n  - 1\n", "  l:\n  - 1\n  - 2\n  - 3\n"},
		{"skipped list entry", "l[2]", "  l:\n  - 1\n  - 2\n  - 3\n", "  l:\n  - 1\n"},
		{"value became a list", "l", "  l: []\n", "  l:\n  - 1\n"},
		{"last entry of a container", "m.a", "  m: {}\n", "  m:\n    a: 1\n"},
		{"container is gone", "m.a", "  m:\n    a: 1\n    b: 1\n", "  x: 1\n"},
		{"first field of a list item added", "l[0].a", "  l:\n  - b: 1\n    c: 1\n", "  l:\n  - a: 1\n    b: 1\n    c: 1\n"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			old, cur := parseScene(t, obj(tc.old)), parseScene(t, obj(tc.new))
			require.False(t, restorable(old, cur, "1", tc.key))
			_, err := RestoreProperty(old, cur, "1", tc.key)
			require.ErrorIs(t, err, ErrNotRestorable)
		})
	}
}

func TestRestoreProperty_PrefabOverrides(t *testing.T) {
	override := func(target, path, value string) string {
		return "    - target: {fileID: " + target + ", guid: 1234567890abcdef1234567890abcdef, type: 3}\n      propertyPath: " + path + "\n      value: " + value + "\n      objectReference: {fileID: 0}\n"
	}
	prefab := func(parent string, overrides ...string) string {
		return unityHead + "--- !u!1001 &5\nPrefabInstance:\n  m_Modification:\n    m_TransformParent: {fileID: " + parent + "}\n    m_Modifications:\n" +
			strings.Join(overrides, "") + "    m_RemovedComponents: []\n"
	}
	x, x2, y := override("7", "m_LocalPosition.x", "3"), override("7", "m_LocalPosition.x", "4"), override("7", "m_LocalPosition.y", "1")
	xKey, yKey := "override 7.m_LocalPosition.x", "override 7.m_LocalPosition.y"

	for _, tc := range []struct{ name, key, old, new, want string }{
		{"changed", xKey, prefab("0", x, y), prefab("0", x2, y), prefab("0", x, y)},
		{"added", yKey, prefab("0", x), prefab("0", x2, y), prefab("0", x2)},
		{"removed", yKey, prefab("0", x, y), prefab("0", x2), prefab("0", x2, y)},
		{"removed first", xKey, prefab("0", x, y), prefab("0", y), prefab("0", x, y)},
	} {
		got, err := RestoreProperty(parseScene(t, tc.old), parseScene(t, tc.new), "5", tc.key)
		require.NoError(t, err, tc.name)
		require.Equal(t, tc.want, string(got), tc.name)
	}

	old, cur := parseScene(t, prefab("0", x)), parseScene(t, prefab("8", x))
	_, err := RestoreProperty(old, cur, "5", "m_Modification.m_TransformParent")
	require.ErrorIs(t, err, ErrNotRestorable, "the parent lists its children too")
}

func TestRestoreProperty_Godot(t *testing.T) {
	const head = "[gd_scene load_steps=2 format=3]\n\n[ext_resource type=\"Texture2D\" path=\"res://a.png\" id=\"1_a\"]\n\n"
	node := func(props string) string { return head + "[node name=\"Hero\" type=\"Sprite2D\"]\n" + props }
	for _, tc := range []struct{ name, key, old, new, want string }{
		{"one value", "speed", "speed = 5.0\nlives = 3\n", "speed = 50.0\nlives = 4\n", "speed = 5.0\nlives = 4\n"},
		{"multi-line value", "data", "data = {\n\"a\": 1\n}\n", "data = {}\nz = 1\n", "data = {\n\"a\": 1\n}\nz = 1\n"},
		{"default again", "speed", "lives = 3\n", "speed = 50.0\nlives = 3\n", "lives = 3\n"},
		{"only property", "speed", "", "speed = 50.0\n", ""},
		{"back into an empty node", "speed", "speed = 5.0\n", "", "speed = 5.0\n"},
		{"back after its neighbor", "b", "a = 1\nb = 2\n", "a = 3", "a = 3\nb = 2\n"},
		{"back before its neighbor", "a", "a = 1\nb = 2\n", "b = 3\n", "a = 1\nb = 3\n"},
		{"without a last newline", "a", "a = 1", "a = 2\nb = 3\n", "a = 1\nb = 3\n"},
		{"resource", "texture", "texture = ExtResource(\"1_a\")\n", "texture = null\n", "texture = ExtResource(\"1_a\")\n"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			old, cur := parseScene(t, node(tc.old)), parseScene(t, node(tc.new))
			require.True(t, restorable(old, cur, ".", tc.key))
			got, err := RestoreProperty(old, cur, ".", tc.key)
			require.NoError(t, err)
			require.Equal(t, node(tc.want), string(got))
		})
	}

	old := parseScene(t, node("texture = ExtResource(\"1_a\")\n"))
	gone := parseScene(t, "[gd_scene format=3]\n\n[node name=\"Hero\" type=\"Sprite2D\"]\ntexture = null\n")
	require.False(t, restorable(old, gone, ".", "texture"), "the resource is gone")
	grouped := parseScene(t, strings.Replace(node(""), "type=\"Sprite2D\"", "type=\"Sprite2D\" groups=[\"x\"]", 1))
	require.False(t, restorable(old, grouped, ".", "groups"), "header attributes stay")
	_, err := RestoreProperty(old, gone, "Nope", "texture")
	require.ErrorIs(t, err, ErrNotRestorable)
	bom := parseScene(t, "\ufeff"+node("texture = null\n"))
	require.False(t, restorable(old, bom, ".", "texture"))

	config := func(v string) *Scene {
		return parseScene(t, "config_version="+v+"\n\n[application]\n\nconfig/name=\"G\"\n")
	}
	got, err := RestoreProperty(config("4"), config("5"), "global", "config_version")
	require.NoError(t, err)
	require.Equal(t, "config_version=4\n\n[application]\n\nconfig/name=\"G\"\n", string(got))
}

// Godot reads indented properties too; the indent belongs to its own line.
func TestRestoreProperty_GodotIndented(t *testing.T) {
	const head = "[resource]\n"
	for _, tc := range []struct{ name, key, old, new, want string }{
		{"back before its neighbor", "a", "  a = 1\n  b = 2\n", "  b = 3\n", "  a = 1\n  b = 3\n"},
		{"back after its neighbor", "b", "  a = 1\n\tb = 2\n", "  a = 3\n", "  a = 3\n\tb = 2\n"},
		{"default again", "a", "b = 2\n", "    a = 1\nb = 2\n", "b = 2\n"},
		{"one value", "a", "  a = 1\n  b = 2\n", "  a = 5\n  b = 3\n", "  a = 1\n  b = 3\n"},
	} {
		got, err := RestoreProperty(parseScene(t, head+tc.old), parseScene(t, head+tc.new), "resource", tc.key)
		require.NoError(t, err, tc.name)
		require.Equal(t, head+tc.want, string(got), tc.name)
	}
}

func manyProps(prefix string, n int, value string) string {
	var b strings.Builder
	b.WriteString("[resource]\n")
	for i := range n {
		b.WriteString(prefix + strconv.Itoa(i) + " = " + value + "\n")
	}
	return b.String()
}

func TestSceneSource_LayoutIsBuiltOnce(t *testing.T) {
	for id, s := range map[string]*Scene{
		"resource": parseScene(t, "[resource]\na = 1\n"),
		"1":        parseScene(t, unityHead+"--- !u!114 &1\nMonoBehaviour:\n  a: 1\n"),
	} {
		require.Same(t, s.source.layout(id), s.source.layout(id))
		require.Nil(t, s.source.layout("nope"))
	}
}

func BenchmarkDiffScenes_ManyChangedProps(b *testing.B) {
	for _, bc := range []struct{ name, old, new string }{
		{"changed", manyProps("p", 5000, "1"), manyProps("p", 5000, "2")},
		{"replaced", manyProps("p", 20000, "1"), manyProps("q", 20000, "1")},
	} {
		b.Run(bc.name, func(b *testing.B) {
			for b.Loop() {
				old, err := ParseGodotResource([]byte(bc.old))
				require.NoError(b, err)
				cur, err := ParseGodotResource([]byte(bc.new))
				require.NoError(b, err)
				DiffScenes(old, cur)
			}
		})
	}
}
