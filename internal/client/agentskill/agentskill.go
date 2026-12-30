// Package agentskill installs the embedded Nipa skill into the folders AI
// coding agents read skills from, and maintains the Nipa block of an AGENTS.md.
package agentskill

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"sort"
	"strings"

	"github.com/nipalab/nipa/internal/client/domain"
)

const (
	// MarkerFile records the hashes of the installed files, so a later install
	// can tell an old copy (replaced) from an edited one (kept).
	MarkerFile = ".nipa-skill.json"

	claudeDir = ".claude/skills/nipa"
	sharedDir = ".agents/skills/nipa"

	blockBegin = "<!-- nipa:begin -->"
	blockEnd   = "<!-- nipa:end -->"

	// AgentsFile is the instructions file at the root of a working copy.
	AgentsFile = "AGENTS.md"
)

// agentDirs maps an agent to the skill folder it reads, relative to the
// project or the home folder. "agents" is the folder shared by most of them.
var agentDirs = map[string]string{
	"claude":   claudeDir,
	"agents":   sharedDir,
	"codex":    sharedDir,
	"copilot":  sharedDir,
	"cursor":   sharedDir,
	"gemini":   sharedDir,
	"opencode": sharedDir,
}

// Agents lists the accepted agent names, sorted.
func Agents() []string {
	out := make([]string, 0, len(agentDirs))
	for name := range agentDirs {
		out = append(out, name)
	}
	sort.Strings(out)
	return out
}

// Dirs returns the slash-separated skill folders of the agents, without
// duplicates. No agents means every folder.
func Dirs(agents []string) ([]string, error) {
	if len(agents) == 0 {
		return []string{claudeDir, sharedDir}, nil
	}
	var out []string
	seen := map[string]bool{}
	for _, raw := range agents {
		dir, ok := agentDirs[strings.ToLower(strings.TrimSpace(raw))]
		if !ok {
			return nil, domain.NewUserError(fmt.Sprintf("unknown agent %q (expected one of %s)", raw, strings.Join(Agents(), ", ")))
		}
		if !seen[dir] {
			seen[dir] = true
			out = append(out, dir)
		}
	}
	return out, nil
}

type Status string

const (
	StatusInstalled Status = "installed"
	StatusUpdated   Status = "updated"
	StatusUnchanged Status = "up to date"
)

// Result is what happened to one path: a skill folder or AgentsFile.
type Result struct {
	Path   string
	Status Status
}

type marker struct {
	Files map[string]string `json:"files"`
}

type dirPlan struct {
	dir    string
	status Status
	write  map[string][]byte
	remove []string
	edited []string
}

// Install copies skill into every dir below base. Files the user edited make
// it fail before anything is written, unless force is set.
func Install(base string, dirs []string, skill fs.FS, force bool) ([]Result, error) {
	files, err := readSkill(skill)
	if err != nil {
		return nil, err
	}
	plans := make([]dirPlan, 0, len(dirs))
	var edited []string
	for _, dir := range dirs {
		p, err := planDir(base, dir, files)
		if err != nil {
			return nil, err
		}
		edited = append(edited, p.edited...)
		plans = append(plans, p)
	}
	if len(edited) > 0 && !force {
		return nil, domain.NewUserError("these skill files were edited, use --force to overwrite them: "+strings.Join(edited, ", ")).
			WithHint("keep your changes elsewhere, or replace the files with --force", "nipa skill install --force")
	}
	results := make([]Result, 0, len(plans))
	for _, p := range plans {
		if err := p.apply(base); err != nil {
			return results, err
		}
		results = append(results, Result{Path: p.dir, Status: p.status})
	}
	return results, nil
}

// InstallAll installs the skill and, with block set, adds the Nipa section to
// the AgentsFile of base. A file it cannot update fails before any write.
func InstallAll(base string, dirs []string, skill fs.FS, block, force bool) ([]Result, error) {
	var b Block
	if block {
		var err error
		if b, err = PlanBlock(filepath.Join(base, AgentsFile)); err != nil {
			return nil, err
		}
	}
	results, err := Install(base, dirs, skill, force)
	if err != nil || !block {
		return results, err
	}
	if err := b.Write(); err != nil {
		return results, err
	}
	return append(results, Result{Path: AgentsFile, Status: b.Status}), nil
}

// State says what an install below a base folder looks like now.
type State struct {
	// Dirs are the skill folders that hold a copy; empty means not installed.
	Dirs []string
	// Outdated is set when installing again would change a file.
	Outdated bool
	// Edited lists the files only a forced install replaces.
	Edited []string
	// Block is set when AgentsFile has the Nipa section.
	Block bool
}

// Check compares what is installed below base with skill. It writes nothing.
func Check(base string, skill fs.FS) (State, error) {
	files, err := readSkill(skill)
	if err != nil {
		return State{}, err
	}
	var st State
	for _, dir := range []string{claudeDir, sharedDir} {
		p, err := planDir(base, dir, files)
		if err != nil {
			return State{}, err
		}
		if p.status == StatusInstalled {
			continue
		}
		st.Dirs = append(st.Dirs, dir)
		st.Edited = append(st.Edited, p.edited...)
		st.Outdated = st.Outdated || p.status == StatusUpdated
	}
	// A damaged section is reported when someone installs, not here.
	if b, err := PlanBlock(filepath.Join(base, AgentsFile)); err == nil && b.Present {
		st.Block = true
		st.Outdated = st.Outdated || b.Status == StatusUpdated
	}
	return st, nil
}

func readSkill(skill fs.FS) (map[string][]byte, error) {
	files := map[string][]byte{}
	err := fs.WalkDir(skill, ".", func(name string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			return err
		}
		data, err := fs.ReadFile(skill, name)
		files[name] = data
		return err
	})
	if err != nil {
		return nil, fmt.Errorf("read the embedded skill: %w", err)
	}
	return files, nil
}

func planDir(base, dir string, files map[string][]byte) (dirPlan, error) {
	p := dirPlan{dir: dir, status: StatusInstalled, write: map[string][]byte{}}
	root := filepath.Join(base, filepath.FromSlash(dir))
	recorded := readMarker(root)
	want := marker{Files: make(map[string]string, len(files))}
	for _, name := range sortedKeys(files) {
		want.Files[name] = hash(files[name])
		current, err := os.ReadFile(filepath.Join(root, filepath.FromSlash(name)))
		if errors.Is(err, fs.ErrNotExist) {
			p.write[name] = files[name]
			continue
		}
		if err != nil {
			return p, err
		}
		p.status = StatusUpdated
		sum := hash(current)
		if sum == want.Files[name] {
			continue
		}
		p.write[name] = files[name]
		if sum != recorded.Files[name] {
			p.edited = append(p.edited, path.Join(dir, name))
		}
	}
	// A file a newer skill no longer has goes away, unless it was edited. The
	// marker is a file anyone can write, so only names inside the skill count.
	for _, name := range sortedKeys(recorded.Files) {
		if _, still := files[name]; still || !filepath.IsLocal(filepath.FromSlash(name)) {
			continue
		}
		current, err := os.ReadFile(filepath.Join(root, filepath.FromSlash(name)))
		if err == nil && hash(current) == recorded.Files[name] {
			p.remove = append(p.remove, name)
		}
	}
	data, err := json.MarshalIndent(want, "", "  ")
	if err != nil {
		return p, err
	}
	data = append(data, '\n')
	if current, err := os.ReadFile(filepath.Join(root, MarkerFile)); err != nil || string(current) != string(data) {
		p.write[MarkerFile] = data
	}
	if p.status == StatusUpdated && len(p.write) == 0 && len(p.remove) == 0 {
		p.status = StatusUnchanged
	}
	return p, nil
}

func (p dirPlan) apply(base string) error {
	root := filepath.Join(base, filepath.FromSlash(p.dir))
	for _, name := range sortedKeys(p.write) {
		full := filepath.Join(root, filepath.FromSlash(name))
		if err := os.MkdirAll(filepath.Dir(full), 0o755); err != nil {
			return err
		}
		if err := os.WriteFile(full, p.write[name], 0o644); err != nil {
			return err
		}
	}
	for _, name := range p.remove {
		if err := os.Remove(filepath.Join(root, filepath.FromSlash(name))); err != nil {
			return err
		}
	}
	return nil
}

// readMarker returns an empty marker when the file is missing or damaged: the
// files then count as edited, which is the safe side.
func readMarker(root string) marker {
	var m marker
	data, err := os.ReadFile(filepath.Join(root, MarkerFile))
	if err != nil || json.Unmarshal(data, &m) != nil {
		return marker{}
	}
	return m
}

func hash(data []byte) string {
	sum := sha256.Sum256(data)
	return hex.EncodeToString(sum[:])
}

func sortedKeys[V any](m map[string]V) []string {
	out := make([]string, 0, len(m))
	for k := range m {
		out = append(out, k)
	}
	sort.Strings(out)
	return out
}

const blockText = `## Version control: Nipa

This project uses Nipa, not Git. Do not run ` + "`git`" + ` for its history.

- ` + "`nipa status`, `nipa diff`, `nipa add <path>`, `nipa update`" + ` are the daily commands.
- ` + "`nipa push -m \"<message>\"`" + ` creates the commit on the server. Push only when asked.
- Run ` + "`nipa lock <path>`" + ` before editing a tracked binary file.
- Ask before ` + "`nipa restore`, `nipa revert`" + ` or any ` + "`--force`" + `.
- Run ` + "`nipa skill show`" + ` for the full guide.
`

// Block is a planned change of an instructions file.
type Block struct {
	Status Status
	// Present is set when the file already holds the block.
	Present bool
	name    string
	next    string
}

// PlanBlock works out how to add the Nipa block to the instructions file at
// name, or replace the one it already holds. Everything around the block is
// kept. It writes nothing, so a caller can find a file it cannot update before
// changing anything else.
func PlanBlock(name string) (Block, error) {
	data, err := os.ReadFile(name)
	status := StatusUpdated
	if errors.Is(err, fs.ErrNotExist) {
		status = StatusInstalled
	} else if err != nil {
		return Block{}, err
	}
	old := string(data)
	eol := "\n"
	if strings.Contains(old, "\r\n") {
		eol = "\r\n"
	}
	block := strings.ReplaceAll(blockBegin+"\n"+blockText+blockEnd, "\n", eol)

	var next string
	begin := strings.Index(old, blockBegin)
	switch {
	case begin >= 0:
		length := strings.Index(old[begin:], blockEnd)
		if length < 0 {
			return Block{}, domain.NewUserError(fmt.Sprintf("%s has %q without %q", filepath.Base(name), blockBegin, blockEnd)).
				WithHint("remove the incomplete block and run the command again", "")
		}
		next = old[:begin] + block + old[begin+length+len(blockEnd):]
	case strings.TrimSpace(old) == "":
		next = block + eol
	default:
		next = strings.TrimRight(old, "\r\n") + eol + eol + block + eol
	}
	if next == old {
		return Block{Status: StatusUnchanged, Present: true}, nil
	}
	if status == StatusUpdated {
		f, err := os.OpenFile(name, os.O_WRONLY, 0)
		if err != nil {
			return Block{}, err
		}
		if err := f.Close(); err != nil {
			return Block{}, err
		}
	}
	return Block{Status: status, Present: begin >= 0, name: name, next: next}, nil
}

// Write applies the planned change.
func (b Block) Write() error {
	if b.Status == StatusUnchanged {
		return nil
	}
	return os.WriteFile(b.name, []byte(b.next), 0o644)
}
