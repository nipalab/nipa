// Command covermerge merges Go coverage profiles that share a covermode; used
// by CI to combine the race-enabled and no-race test jobs.
package main

import (
	"bufio"
	"flag"
	"fmt"
	"io"
	"log"
	"os"
	"regexp"
	"sort"
	"strconv"
	"strings"
)

var blockPattern = regexp.MustCompile(`^(.+):(\d+)\.(\d+),(\d+)\.(\d+) (\d+) (\d+)$`)

type blockKey struct {
	file                string
	startLine, startCol int
	endLine, endCol     int
}

type block struct {
	numStmt int
	count   int64
}

type profile struct {
	mode   string
	blocks map[blockKey]block
}

func parseProfile(r io.Reader) (*profile, error) {
	p := &profile{blocks: map[blockKey]block{}}
	scanner := bufio.NewScanner(r)
	scanner.Buffer(make([]byte, 64*1024), 1024*1024)
	lineNo := 0
	for scanner.Scan() {
		lineNo++
		line := scanner.Text()
		if line == "" {
			continue
		}
		if p.mode == "" {
			if !strings.HasPrefix(line, "mode: ") {
				return nil, fmt.Errorf("line %d: missing mode header", lineNo)
			}
			mode := strings.TrimPrefix(line, "mode: ")
			if mode != "set" && mode != "count" && mode != "atomic" {
				return nil, fmt.Errorf("line %d: unknown covermode %q", lineNo, mode)
			}
			p.mode = mode
			continue
		}
		m := blockPattern.FindStringSubmatch(line)
		if m == nil {
			return nil, fmt.Errorf("line %d: malformed coverage line", lineNo)
		}
		key := blockKey{file: m[1]}
		var nums [6]int
		for i := range nums {
			var err error
			nums[i], err = strconv.Atoi(m[i+2])
			if err != nil {
				return nil, fmt.Errorf("line %d: %w", lineNo, err)
			}
		}
		key.startLine, key.startCol = nums[0], nums[1]
		key.endLine, key.endCol = nums[2], nums[3]
		b := block{numStmt: nums[4], count: int64(nums[5])}
		if prev, ok := p.blocks[key]; ok {
			if prev.numStmt != b.numStmt {
				return nil, fmt.Errorf("line %d: statement count changed for %s", lineNo, key)
			}
			if p.mode == "set" {
				if b.count > 0 {
					prev.count = 1
				}
			} else {
				prev.count += b.count
			}
			p.blocks[key] = prev
		} else {
			if p.mode == "set" && b.count > 0 {
				b.count = 1
			}
			p.blocks[key] = b
		}
	}
	if err := scanner.Err(); err != nil {
		return nil, err
	}
	if p.mode == "" {
		return nil, fmt.Errorf("empty coverage profile")
	}
	return p, nil
}

func (k blockKey) String() string {
	return fmt.Sprintf("%s:%d.%d,%d.%d", k.file, k.startLine, k.startCol, k.endLine, k.endCol)
}

func mergeProfiles(profiles []*profile) (*profile, error) {
	if len(profiles) == 0 {
		return nil, fmt.Errorf("no coverage profiles to merge")
	}
	out := &profile{mode: profiles[0].mode, blocks: map[blockKey]block{}}
	for _, p := range profiles {
		if p.mode != out.mode {
			return nil, fmt.Errorf("cannot merge covermode %q into %q", p.mode, out.mode)
		}
		for key, b := range p.blocks {
			prev, ok := out.blocks[key]
			if !ok {
				out.blocks[key] = b
				continue
			}
			if prev.numStmt != b.numStmt {
				return nil, fmt.Errorf("statement count changed for %s", key)
			}
			if out.mode == "set" {
				if b.count > 0 {
					prev.count = 1
				}
			} else {
				prev.count += b.count
			}
			out.blocks[key] = prev
		}
	}
	return out, nil
}

func writeProfile(w io.Writer, p *profile) error {
	if _, err := fmt.Fprintf(w, "mode: %s\n", p.mode); err != nil {
		return err
	}
	keys := make([]blockKey, 0, len(p.blocks))
	for key := range p.blocks {
		keys = append(keys, key)
	}
	sort.Slice(keys, func(i, j int) bool {
		a, b := keys[i], keys[j]
		if a.file != b.file {
			return a.file < b.file
		}
		if a.startLine != b.startLine {
			return a.startLine < b.startLine
		}
		if a.startCol != b.startCol {
			return a.startCol < b.startCol
		}
		if a.endLine != b.endLine {
			return a.endLine < b.endLine
		}
		return a.endCol < b.endCol
	})
	for _, key := range keys {
		b := p.blocks[key]
		if _, err := fmt.Fprintf(w, "%s %d %d\n", key, b.numStmt, b.count); err != nil {
			return err
		}
	}
	return nil
}

func mergeFiles(out string, inputs []string) error {
	profiles := make([]*profile, 0, len(inputs))
	for _, path := range inputs {
		f, err := os.Open(path)
		if err != nil {
			return err
		}
		p, err := parseProfile(f)
		closeErr := f.Close()
		if err != nil {
			return fmt.Errorf("%s: %w", path, err)
		}
		if closeErr != nil {
			return fmt.Errorf("%s: %w", path, closeErr)
		}
		profiles = append(profiles, p)
	}
	merged, err := mergeProfiles(profiles)
	if err != nil {
		return err
	}
	f, err := os.Create(out)
	if err != nil {
		return err
	}
	if err := writeProfile(f, merged); err != nil {
		_ = f.Close()
		return err
	}
	return f.Close()
}

func main() {
	out := flag.String("out", "", "merged coverage profile to write")
	flag.Parse()
	if *out == "" || flag.NArg() == 0 {
		log.Fatal("covermerge: -out and at least one input profile are required")
	}
	if err := mergeFiles(*out, flag.Args()); err != nil {
		log.Fatalf("covermerge: %v", err)
	}
}
