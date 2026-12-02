//go:build treeproto

package treeproto

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/binary"
	"fmt"
	"sort"
	"strings"

	"github.com/nipalab/nipa/internal/domain"
	"github.com/nipalab/nipa/internal/snow"
	"github.com/nipalab/nipa/internal/treehash"
)

// shape is the seeded tree: root -> tops -> leaves -> files, like the
// everyday bench (25 x 66 leaves at 100k files) scaled to the test box
// (75 x 66 = 4,950 leaves, 5,026 directories, ~61 files per leaf at 300k).
type shape struct {
	tops, leavesPerTop, files int
}

func (s shape) leaves() int { return s.tops * s.leavesPerTop }

func (s shape) leafDir(leaf int) string {
	return fmt.Sprintf("d%02d/s%02d", leaf/s.leavesPerTop, leaf%s.leavesPerTop)
}

func (s shape) filePath(i int) string {
	return s.leafDir(i%s.leaves()) + fmt.Sprintf("/f%06d.txt", i)
}

// fileSpec is one file's content and metadata.
type fileSpec struct {
	Name     string
	Mode     int
	Hash     domain.Hash
	Size     int64
	IsBinary bool
	Encoding string
	Chunks   []domain.Hash
	// ChunkSizes parallels Chunks.
	ChunkSizes []int64
}

// dirSpec is a directory of the in-memory seed tree.
type dirSpec struct {
	Name  string
	Files []*fileSpec
	Dirs  []*dirSpec
	hash  domain.Hash
}

func (d *dirSpec) sortAll() {
	sort.Slice(d.Files, func(i, j int) bool { return d.Files[i].Name < d.Files[j].Name })
	sort.Slice(d.Dirs, func(i, j int) bool { return d.Dirs[i].Name < d.Dirs[j].Name })
	for _, c := range d.Dirs {
		c.sortAll()
	}
}

func (d *dirSpec) computeHash() domain.Hash {
	files := make([]treehash.FileEntry, 0, len(d.Files))
	for _, f := range d.Files {
		files = append(files, treehash.FileEntry{Name: f.Name, Hash: f.Hash, Mode: f.Mode})
	}
	trees := make([]treehash.TreeEntry, 0, len(d.Dirs))
	for _, c := range d.Dirs {
		trees = append(trees, treehash.TreeEntry{Name: c.Name, Hash: c.computeHash()})
	}
	d.hash = treehash.TreeHash(files, trees)
	return d.hash
}

func (d *dirSpec) child(name string) *dirSpec {
	for _, c := range d.Dirs {
		if c.Name == name {
			return c
		}
	}
	c := &dirSpec{Name: name}
	d.Dirs = append(d.Dirs, c)
	return c
}

func (d *dirSpec) countDirs() int {
	n := 1
	for _, c := range d.Dirs {
		n += c.countDirs()
	}
	return n
}

// hashOf derives a deterministic hash from a label and numbers.
func hashOf(label string, nums ...int64) domain.Hash {
	h := sha256.New()
	h.Write([]byte(label))
	var buf [8]byte
	for _, n := range nums {
		binary.BigEndian.PutUint64(buf[:], uint64(n))
		h.Write(buf[:])
	}
	var out domain.Hash
	copy(out[:], h.Sum(nil))
	return out
}

// chunkCount gives the seeded file i its chunk count: most files one chunk,
// a few small multi-chunk files, textures with tens and videos with hundreds.
func chunkCount(i int) int {
	h := hashOf("dist", int64(i))
	r := int(binary.BigEndian.Uint32(h[:4]) % 1000)
	switch {
	case r < 900:
		return 1
	case r < 980:
		return 2 + r%9
	case r < 997:
		return 10 + r%41
	default:
		return 100 + (r*7)%201
	}
}

// newContent builds a file's content from chunk count and a seed label.
func newContent(name, label string, id int64, chunks int) *fileSpec {
	f := &fileSpec{Name: name, Mode: 0o644, Encoding: "raw", IsBinary: chunks > 1}
	if chunks > 1 && id%3 == 0 {
		f.Encoding = "zstd"
	}
	for c := 0; c < chunks; c++ {
		size := int64(1 << 20)
		if chunks == 1 {
			size = 2048 + id%6000
		}
		f.Chunks = append(f.Chunks, hashOf(label, id, int64(c)))
		f.ChunkSizes = append(f.ChunkSizes, size)
		f.Size += size
	}
	f.Hash = treehash.FileHash(f.Chunks)
	return f
}

// buildSeed returns the seed tree of the shape.
func buildSeed(s shape) (*dirSpec, int) {
	root := &dirSpec{Name: "root"}
	chunks := 0
	for i := 0; i < s.files; i++ {
		leaf := i % s.leaves()
		top := root.child(fmt.Sprintf("d%02d", leaf/s.leavesPerTop))
		dir := top.child(fmt.Sprintf("s%02d", leaf%s.leavesPerTop))
		n := chunkCount(i)
		chunks += n
		dir.Files = append(dir.Files, newContent(fmt.Sprintf("f%06d.txt", i), "seed", int64(i), n))
	}
	root.sortAll()
	root.computeHash()
	return root, chunks
}

// change is one pushed file: its full path and new content.
type change struct {
	Path string
	File *fileSpec
}

func (c change) dir() string  { return dirOf(c.Path) }
func (c change) base() string { return c.Path[strings.LastIndex(c.Path, "/")+1:] }

func dirOf(p string) string {
	i := strings.LastIndex(p, "/")
	if i < 0 {
		return ""
	}
	return p[:i]
}

func joinPath(dir, name string) string {
	if dir == "" {
		return name
	}
	return dir + "/" + name
}

// pushPlan is the set of directories a push rebuilds, as buildNewTree
// computes it: every directory of a changed file and its ancestors.
type pushPlan struct {
	changed map[string][]change
	rebuild map[string]bool
	subdirs map[string][]string
}

func newPushPlan(changes []change) *pushPlan {
	p := &pushPlan{changed: map[string][]change{}, rebuild: map[string]bool{"": true}, subdirs: map[string][]string{}}
	for _, c := range changes {
		d := c.dir()
		p.changed[d] = append(p.changed[d], c)
		for x := d; x != ""; x = dirOf(x) {
			p.rebuild[x] = true
		}
	}
	for d := range p.rebuild {
		if d == "" {
			continue
		}
		parent := dirOf(d)
		p.subdirs[parent] = append(p.subdirs[parent], d[strings.LastIndex(d, "/")+1:])
	}
	for k := range p.subdirs {
		sort.Strings(p.subdirs[k])
	}
	return p
}

// commitRef is a branch head of one layout.
type commitRef struct {
	ID   snow.ID
	Hash domain.Hash
}

// insertChunkRows records the chunks of the files in public.chunks for the
// project (the upload/confirm step, not part of a push).
func insertChunkRows(ctx context.Context, db *sql.DB, projectID int64, files []*fileSpec) error {
	var hashes [][]byte
	var sizes []int64
	for _, f := range files {
		for i, h := range f.Chunks {
			hashes = append(hashes, h.Bytes())
			sizes = append(sizes, f.ChunkSizes[i])
		}
	}
	const batch = 20000
	for start := 0; start < len(hashes); start += batch {
		end := min(start+batch, len(hashes))
		if _, err := db.ExecContext(ctx, `INSERT INTO chunks (project_id, hash, size_bytes)
SELECT $1, h, s FROM unnest($2::bytea[], $3::bigint[]) AS i(h, s)
ON CONFLICT (project_id, hash) DO NOTHING`, projectID, hashes[start:end], sizes[start:end]); err != nil {
			return err
		}
	}
	return nil
}

// historyChanges is push p of the generated history: a one-file push, or a
// 20-file push every tenth push, of new one-chunk text content.
func historyChanges(s shape, p int, label string) []change {
	n := 1
	if p%10 == 9 {
		n = 20
	}
	out := make([]change, 0, n)
	seen := map[string]bool{}
	for k := 0; k < n; k++ {
		i := (p*104729 + k*7919 + 1) % s.files
		path := s.filePath(i)
		if seen[path] {
			continue
		}
		seen[path] = true
		f := newContent(path[strings.LastIndex(path, "/")+1:], label, int64(p*100+k), 1)
		out = append(out, change{Path: path, File: f})
	}
	return out
}

func changeFiles(changes []change) []*fileSpec {
	out := make([]*fileSpec, 0, len(changes))
	for _, c := range changes {
		out = append(out, c.File)
	}
	return out
}
