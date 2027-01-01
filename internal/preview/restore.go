package preview

import (
	"bytes"
	"errors"
	"strconv"
	"strings"

	"go.yaml.in/yaml/v3"

	"github.com/nipalab/nipa/internal/godotres"
)

// ErrNotRestorable reports a property that cannot be put back by itself: it
// shares its lines with others, its container is gone, or its old value
// refers to an object the scene no longer has.
var ErrNotRestorable = errors.New("this property cannot be restored on its own")

// sceneSource keeps what a parsed scene was read from, so one property can be
// written back as its original text.
type sceneSource interface {
	// bytes is the file as read.
	bytes() []byte
	// layout finds the text of every property of an object; nil when the
	// object is not there.
	layout(id string) *objectLayout
	// resolves reports whether what the value of pc (a piece of old) refers to
	// exists in this scene too.
	resolves(old sceneSource, pc *piece) bool
	parse(data []byte) (*Scene, error)
}

// piece is the text of one property or container: whole lines, start to end
// in the file.
type piece struct {
	start, end int
	parent     string
	pos        int    // position among the entries of parent
	index      int    // position in a list keyed by index, else -1
	prefix     string // what precedes it on its first line (indent, "- ")
	shared     bool   // starts on the line of the list item that holds it
	own        bool   // no other property is on its lines
	value      *yaml.Node
	raw        string
}

type objectLayout struct {
	pieces   map[string]*piece
	children map[string][]string // container → its entries, in file order
	// head is where the first property goes in an object without any, or -1
	// when containers must not be emptied or filled.
	head int
}

func newLayout(head int) *objectLayout {
	return &objectLayout{pieces: map[string]*piece{}, children: map[string][]string{}, head: head}
}

func (l *objectLayout) add(key string, pc *piece) {
	if prev, dup := l.pieces[key]; dup {
		prev.own = false
		return
	}
	l.pieces[key] = pc
	pc.pos = len(l.children[pc.parent])
	l.children[pc.parent] = append(l.children[pc.parent], key)
}

// splice replaces the bytes start to end of the new file by those of the old.
type splice struct{ start, end, oldStart, oldEnd int }

// planRestore works out how the property key of object id goes back from its
// text in new to its text in old.
func planRestore(old, new *Scene, id, key string) (splice, bool) {
	none := splice{}
	if old.source == nil || new.source == nil {
		return none, false
	}
	ol, nl := old.source.layout(id), new.source.layout(id)
	if ol == nil || nl == nil {
		return none, false
	}
	o, n := ol.pieces[key], nl.pieces[key]
	if o != nil && (!o.own || !new.source.resolves(old.source, o)) {
		return none, false
	}
	switch {
	case o != nil && n != nil:
		if !n.own || o.prefix != n.prefix || len(ol.children[key])+len(nl.children[key]) > 0 ||
			pieceText(old, o) == pieceText(new, n) {
			return none, false
		}
		return splice{n.start, n.end, o.start, o.end}, true
	case n != nil:
		siblings := nl.children[n.parent]
		if !n.own || n.shared || len(nl.children[key]) > 0 || (nl.head < 0 && len(siblings) < 2) || (n.index >= 0 && n.index != len(siblings)-1) {
			return none, false
		}
		return splice{start: n.start, end: n.end}, true
	case o != nil:
		if o.shared || len(ol.children[key]) > 0 {
			return none, false
		}
		at, ok := insertAt(ol, nl, o)
		return splice{at, at, o.start, o.end}, ok
	}
	return none, false
}

// maxAnchorSearch bounds how far insertAt looks each way, so comparing files
// that replaced thousands of entries stays linear.
const maxAnchorSearch = 1000

// insertAt finds the place for a property the new file lacks: after the
// nearest entry before it that is still there, or else before the next one.
func insertAt(ol, nl *objectLayout, o *piece) (int, bool) {
	siblings := nl.children[o.parent]
	if len(siblings) == 0 {
		return nl.head, nl.head >= 0
	}
	if o.index >= 0 && o.index != len(siblings) {
		return 0, false
	}
	fits := func(k string) *piece {
		pc := nl.pieces[k]
		if pc == nil || !pc.own || pc.parent != o.parent || len(pc.prefix) != len(o.prefix) {
			return nil
		}
		return pc
	}
	entries := ol.children[o.parent]
	for i := o.pos - 1; i >= max(0, o.pos-maxAnchorSearch); i-- {
		if pc := fits(entries[i]); pc != nil {
			return pc.end, true
		}
	}
	for i := o.pos + 1; i < min(len(entries), o.pos+1+maxAnchorSearch); i++ {
		if pc := fits(entries[i]); pc != nil && !pc.shared {
			return pc.start, true
		}
	}
	return 0, false
}

// RestoreProperty returns the file of new with one property of one object put
// back to what it is in old, as its original text; everything else keeps its
// bytes. It works for the changes DiffScenes marks Restorable.
func RestoreProperty(old, new *Scene, id, key string) ([]byte, error) {
	sp, ok := planRestore(old, new, id, key)
	if !ok {
		return nil, ErrNotRestorable
	}
	src, dst := old.source.bytes(), new.source.bytes()
	text := withEndingOf(src[sp.oldStart:sp.oldEnd], dst)
	eol := []byte("\n")
	if usesCRLF(dst) {
		eol = []byte("\r\n")
	}
	var out bytes.Buffer
	out.Write(dst[:sp.start])
	if len(text) > 0 {
		if sp.start > 0 && dst[sp.start-1] != '\n' {
			out.Write(eol)
		}
		out.Write(text)
		if text[len(text)-1] != '\n' && sp.end < len(dst) {
			out.Write(eol)
		}
	}
	out.Write(dst[sp.end:])

	// The text came from line positions: make sure that it did what it should
	// and nothing else before anyone writes it.
	got, err := new.source.parse(out.Bytes())
	if err != nil || !restoredOnly(old, new, got, id, key) {
		return nil, ErrNotRestorable
	}
	return out.Bytes(), nil
}

// restoredOnly reports whether got is new with key of object id as in old.
func restoredOnly(old, new, got *Scene, id, key string) bool {
	if len(got.Objects) != len(new.Objects) {
		return false
	}
	for i := range got.Objects {
		if got.Objects[i].ID != new.Objects[i].ID {
			return false
		}
	}
	gl, nl, ol := got.source.layout(id), new.source.layout(id), old.source.layout(id)
	same := func(a *Scene, pa *piece, b *Scene, pb *piece) bool {
		if pa == nil || pb == nil {
			return pa == pb
		}
		return pieceText(a, pa) == pieceText(b, pb)
	}
	if !same(got, gl.pieces[key], old, ol.pieces[key]) {
		return false
	}
	// Containers hold the restored text, so only the leaves are compared.
	leaves := func(l *objectLayout) int {
		n := 0
		for k := range l.pieces {
			if k != key && len(l.children[k]) == 0 {
				n++
			}
		}
		return n
	}
	for k, pc := range nl.pieces {
		if k != key && len(nl.children[k]) == 0 && !same(got, gl.pieces[k], new, pc) {
			return false
		}
	}
	return leaves(gl) == leaves(nl)
}

// pieceText is the text of pc without what line endings make of it.
func pieceText(s *Scene, pc *piece) string {
	return strings.TrimRight(strings.ReplaceAll(string(s.source.bytes()[pc.start:pc.end]), "\r\n", "\n"), "\n")
}

func usesCRLF(data []byte) bool {
	i := bytes.IndexByte(data, '\n')
	return i > 0 && data[i-1] == '\r'
}

// withEndingOf gives text the line endings of the file it goes into.
func withEndingOf(text, like []byte) []byte {
	text = bytes.ReplaceAll(text, []byte("\r\n"), []byte("\n"))
	if usesCRLF(like) {
		text = bytes.ReplaceAll(text, []byte("\n"), []byte("\r\n"))
	}
	return text
}

type unitySource struct {
	data    []byte
	p       *unityParser
	layouts map[string]*objectLayout
}

func (s *unitySource) bytes() []byte { return s.data }

func (s *unitySource) parse(data []byte) (*Scene, error) { return ParseUnityYAML(data, s.p.resolve) }

// Lists of scene objects that mirror a link stored elsewhere: changing one
// side alone breaks the hierarchy.
func unityLinked(key string) bool {
	return key == "m_Roots" || key == "m_Modification.m_TransformParent" || strings.HasPrefix(key, "m_Modification.m_Added")
}

func (s *unitySource) layout(id string) *objectLayout {
	if l, ok := s.layouts[id]; ok {
		return l
	}
	d := s.p.docs[id]
	if d == nil {
		return nil
	}
	w := &unityLayout{objectLayout: newLayout(-1), data: s.data, lines: []int{d.start}}
	for i := d.start; i < d.end; i++ {
		if s.data[i] == '\n' {
			w.lines = append(w.lines, i+1)
		}
	}
	if w.lines[len(w.lines)-1] != d.end {
		w.lines = append(w.lines, d.end)
	}
	if d.body != nil && d.body.Kind == yaml.MappingNode {
		w.prefab = d.class == 1001
		w.mapping("", d.body, len(w.lines), 0, false)
	}
	s.layouts[id] = w.objectLayout
	return w.objectLayout
}

// resolves looks for references to scene objects that are gone.
func (s *unitySource) resolves(old sceneSource, pc *piece) bool {
	from, ok := old.(*unitySource)
	return ok && !s.dangling(from, pc.value)
}

func (s *unitySource) dangling(from *unitySource, n *yaml.Node) bool {
	if n == nil {
		return false
	}
	if id, guid, ok := refOf(n); ok {
		return guid == "" && id != "0" && s.p.docs[id] == nil && from.p.docs[id] != nil
	}
	for _, c := range n.Content {
		if s.dangling(from, c) {
			return true
		}
	}
	return false
}

// unityLayout walks an object like unityParser.flattenDoc does and records
// where each property is. Lines are 1-based and an end line is exclusive.
type unityLayout struct {
	*objectLayout
	data   []byte
	lines  []int // offset of each line of the object, then its end
	prefab bool
}

func (w *unityLayout) entry(key, parent string, index int, at, value *yaml.Node, endLine, holderLine int, flow bool) {
	line, col := at.Line, at.Column
	pc := &piece{parent: parent, index: index, value: value, shared: line == holderLine}
	if line < 1 || endLine <= line || endLine > len(w.lines) {
		w.add(key, pc)
		return
	}
	pc.start, pc.end = w.lines[line-1], w.lines[endLine-1]
	if pc.start+col-1 > pc.end {
		w.add(key, pc)
		return
	}
	pc.prefix = string(w.data[pc.start : pc.start+col-1])
	_, guid, ref := refOf(value)
	member := index >= 0 && ref && guid == "" // an entry of a list of scene objects
	pc.own = !flow && !member && !unityLinked(key)
	w.add(key, pc)
}

// mapping records the entries of n, which ends before endLine. holderLine is
// the line of the list item n is, 0 for none.
func (w *unityLayout) mapping(parent string, n *yaml.Node, endLine, holderLine int, flow bool) {
	flow = flow || n.Style&yaml.FlowStyle != 0
	for i := 0; i+1 < len(n.Content); i += 2 {
		k, v := n.Content[i], n.Content[i+1]
		key, end := k.Value, endLine
		if parent != "" {
			key = parent + "." + key
		}
		if i+2 < len(n.Content) {
			end = n.Content[i+2].Line
		}
		w.entry(key, parent, -1, k, v, end, holderLine, flow)
		w.value(key, v, end, flow)
	}
}

func (w *unityLayout) value(key string, n *yaml.Node, endLine int, flow bool) {
	if strings.Count(key, ".") > maxPropDepth || len(n.Content) == 0 {
		return
	}
	switch n.Kind {
	case yaml.MappingNode:
		if _, _, ok := refOf(n); ok {
			return
		}
		if _, ok := flowScalars(n); ok {
			return
		}
		w.mapping(key, n, endLine, 0, flow)
	case yaml.SequenceNode:
		flow = flow || n.Style&yaml.FlowStyle != 0
		overrides := w.prefab && key == "m_Modification.m_Modifications"
		names := singleKeys(n)
		for i, item := range n.Content {
			end := endLine
			if i+1 < len(n.Content) {
				end = n.Content[i+1].Line
			}
			switch {
			case overrides:
				name, _ := unityOverride(item)
				w.entry(name, key, -1, item, item, end, 0, flow)
			case names != nil:
				name := key + "." + names[i]
				w.entry(name, key, -1, item, item.Content[1], end, 0, flow)
				w.value(name, item.Content[1], end, flow)
			default:
				name := key + "[" + strconv.Itoa(i) + "]"
				w.entry(name, key, i, item, item, end, 0, flow)
				w.item(name, item, end, flow)
			}
		}
	}
}

// item records what a list item holds; its first entry is on its own line.
func (w *unityLayout) item(key string, n *yaml.Node, endLine int, flow bool) {
	if n.Kind == yaml.MappingNode && n.Style&yaml.FlowStyle == 0 {
		if _, _, ok := refOf(n); !ok {
			w.mapping(key, n, endLine, n.Line, flow)
			return
		}
	}
	w.value(key, n, endLine, flow)
}

type godotSource struct {
	data    []byte
	p       *godotParser
	objects map[string]godotText
	layouts map[string]*objectLayout
}

// godotText is where the properties of an object are; head is the end of its
// section header.
type godotText struct {
	head  int
	props []godotres.Prop
}

func (s *godotSource) bytes() []byte { return s.data }

func (s *godotSource) parse(data []byte) (*Scene, error) { return ParseGodotResource(data) }

func (s *godotSource) layout(id string) *objectLayout {
	if l, ok := s.layouts[id]; ok {
		return l
	}
	obj, ok := s.objects[id]
	if !ok {
		return nil
	}
	l := newLayout(obj.head)
	for _, pr := range obj.props {
		start, end := pr.Span()
		l.add(pr.Key, &piece{start: start, end: end, index: -1, own: true, raw: pr.Raw})
	}
	s.layouts[id] = l
	return l
}

// resolves reports whether the ids in the raw value name the same resources
// here, since ids are renumbered on save.
func (s *godotSource) resolves(old sceneSource, pc *piece) bool {
	from, ok := old.(*godotSource)
	return ok && from.p.render(pc.raw) == s.p.render(pc.raw)
}
