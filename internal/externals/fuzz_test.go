package externals

import (
	"strings"
	"testing"
)

func FuzzParse(f *testing.F) {
	for _, seed := range []string{
		sample,
		"",
		"a ../x\n",
		"\"a b\" \"../x\" root=\"c d\" k=\"v\\\"\"\r\n",
		"a ../x branch=main float optional sparse=a,b future\n# c\n",
		"<<<<<<< ours\n",
		"a https://h:1/o/p/q commit=4fz1k9q2ab tag=v1",
	} {
		f.Add([]byte(seed))
	}
	f.Fuzz(func(t *testing.T, data []byte) {
		file, err := Parse(data)
		if err != nil {
			return
		}
		if got := string(file.Bytes()); got != string(data) {
			t.Fatalf("verbatim round trip changed the file:\n%q\n%q", data, got)
		}
		entries := file.Entries()
		lines := make([]string, 0, len(entries))
		for _, e := range entries {
			lines = append(lines, Format(e))
		}
		again, err := Parse([]byte(strings.Join(lines, "\n")))
		if err != nil {
			t.Fatalf("formatted entries do not parse: %v\n%q", err, lines)
		}
		got := again.Entries()
		if len(got) != len(entries) {
			t.Fatalf("entry count %d != %d", len(got), len(entries))
		}
		for i := range got {
			want := entries[i]
			want.Line = i + 1
			if Format(got[i]) != Format(want) || got[i].Line != want.Line {
				t.Fatalf("entry %d changed:\n%#v\n%#v", i, want, got[i])
			}
		}
		rebuilt, _ := Parse(nil)
		for _, e := range entries {
			if err := rebuilt.Set(e); err != nil {
				t.Fatalf("Set of a parsed entry failed: %v", err)
			}
		}
	})
}
