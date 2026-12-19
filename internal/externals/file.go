package externals

import (
	"strings"
)

// File is a parsed .nipaexternals file. It keeps every raw line so a rewrite
// (Set/Remove) changes only the lines it touches: comments, blank lines,
// order and spacing of the other lines survive verbatim.
type File struct {
	lines    []rawLine
	newline  bool // the content ends with a line break
	crlf     bool // new lines are written with CRLF
	warnings []Warning
}

type rawLine struct {
	text  string // without the trailing "\n" (a "\r" stays)
	entry *Entry // nil for blank and comment lines
}

// conflictMarkers are the line prefixes the merge engine (and diff3) writes.
var conflictMarkers = []string{"<<<<<<<", "=======", ">>>>>>>", "|||||||"}

func startsWithMarker(s string) bool {
	for _, m := range conflictMarkers {
		if strings.HasPrefix(s, m) {
			return true
		}
	}
	return false
}

// Parse reads a .nipaexternals file. An empty (or nil) input is an empty
// file. A malformed line fails the whole parse with a *ParseError naming the
// line; unknown options only add warnings (Warnings).
func Parse(data []byte) (*File, error) {
	f := &File{}
	if len(data) == 0 {
		return f, nil
	}
	text := string(data)
	f.newline = strings.HasSuffix(text, "\n")
	if f.newline {
		text = text[:len(text)-1]
	}
	raws := strings.Split(text, "\n")
	f.crlf = strings.HasSuffix(raws[0], "\r")
	entries := make([]*Entry, 0, len(raws))
	for i, raw := range raws {
		lineNo := i + 1
		entry, warns, err := parseLine(raw, lineNo)
		if err != nil {
			return nil, err
		}
		f.warnings = append(f.warnings, warns...)
		f.lines = append(f.lines, rawLine{text: raw, entry: entry})
		if entry != nil {
			entries = append(entries, entry)
		}
	}
	if err := checkSet(entries); err != nil {
		return nil, err
	}
	return f, nil
}

// Warnings lists the non-fatal remarks found while parsing (unknown options).
func (f *File) Warnings() []Warning {
	out := make([]Warning, len(f.warnings))
	copy(out, f.warnings)
	return out
}

// Entries returns a copy of every entry in file order.
func (f *File) Entries() []Entry {
	var out []Entry
	for _, l := range f.lines {
		if l.entry != nil {
			out = append(out, cloneEntry(*l.entry))
		}
	}
	return out
}

// Paths returns the mount path of every entry in file order.
func (f *File) Paths() []string {
	var out []string
	for _, l := range f.lines {
		if l.entry != nil {
			out = append(out, l.entry.Path)
		}
	}
	return out
}

// Lookup returns the entry mounted at path (normalized first).
func (f *File) Lookup(path string) (Entry, bool) {
	if i := f.index(path); i >= 0 {
		return cloneEntry(*f.lines[i].entry), true
	}
	return Entry{}, false
}

func (f *File) index(path string) int {
	p, err := normalizeRelPath(path, "path")
	if err != nil {
		return -1
	}
	for i, l := range f.lines {
		if l.entry != nil && l.entry.Path == p {
			return i
		}
	}
	return -1
}

// Set validates e and writes it: the line of the entry with the same path is
// replaced by e's canonical form (an inline comment on it is lost), or a new
// line is appended. The other lines are left untouched. On error the file is
// unchanged.
func (f *File) Set(e Entry) error {
	e = cloneEntry(e)
	if err := e.validate(0); err != nil {
		return err
	}
	idx := f.index(e.Path)
	others := make([]*Entry, 0, len(f.lines))
	for i, l := range f.lines {
		if l.entry != nil && i != idx {
			others = append(others, l.entry)
		}
	}
	lineNo := len(f.lines) + 1
	if idx >= 0 {
		lineNo = idx + 1
	}
	e.Line = lineNo
	if err := checkSet(append(others, &e)); err != nil {
		return err
	}
	text := Format(e)
	if f.crlf {
		text += "\r"
	}
	if idx >= 0 {
		f.lines[idx] = rawLine{text: text, entry: &e}
		return nil
	}
	f.lines = append(f.lines, rawLine{text: text, entry: &e})
	f.newline = true
	return nil
}

// Remove deletes the line of the entry mounted at path and reports whether
// there was one. Line numbers of later entries shift up by one.
func (f *File) Remove(path string) bool {
	idx := f.index(path)
	if idx < 0 {
		return false
	}
	f.lines = append(f.lines[:idx], f.lines[idx+1:]...)
	for i := idx; i < len(f.lines); i++ {
		if f.lines[i].entry != nil {
			f.lines[i].entry.Line = i + 1
		}
	}
	if len(f.lines) == 0 {
		f.newline = false
	}
	return true
}

// Bytes renders the file. A parsed file that was not changed renders to the
// exact bytes it was parsed from.
func (f *File) Bytes() []byte {
	var b strings.Builder
	for i, l := range f.lines {
		if i > 0 {
			b.WriteByte('\n')
		}
		b.WriteString(l.text)
	}
	if f.newline {
		b.WriteByte('\n')
	}
	return []byte(b.String())
}

// Format renders e as one canonical line (no line break): path, url, then
// commit, tag, branch, float, root, sparse, optional and the unknown options.
func Format(e Entry) string {
	fields := []string{quote(e.Path), quote(e.URL)}
	if e.Commit != "" {
		fields = append(fields, OptCommit+"="+quote(e.Commit))
	}
	if e.Tag != "" {
		fields = append(fields, OptTag+"="+quote(e.Tag))
	}
	if e.Branch != "" {
		fields = append(fields, OptBranch+"="+quote(e.Branch))
	}
	if e.Float {
		fields = append(fields, OptFloat)
	}
	if e.Root != "" {
		fields = append(fields, OptRoot+"="+quote(e.Root))
	}
	if len(e.Sparse) > 0 {
		fields = append(fields, OptSparse+"="+quote(strings.Join(e.Sparse, ",")))
	}
	if e.Optional {
		fields = append(fields, OptOptional)
	}
	for _, o := range e.Unknown {
		if o.Bare {
			fields = append(fields, quote(o.Key))
		} else {
			fields = append(fields, quote(o.Key)+"="+quote(o.Value))
		}
	}
	return strings.Join(fields, " ")
}

func cloneEntry(e Entry) Entry {
	if e.Sparse != nil {
		e.Sparse = append([]string(nil), e.Sparse...)
	}
	if e.Unknown != nil {
		e.Unknown = append([]Option(nil), e.Unknown...)
	}
	return e
}

// quote returns s, double-quoted (with \" and \\ escapes) when it is empty
// or holds whitespace, a quote, a backslash, '=', or starts with '#' or a
// conflict marker.
func quote(s string) string {
	if s != "" && !strings.ContainsAny(s, " \t\r\"\\=") && !strings.HasPrefix(s, "#") && !startsWithMarker(s) {
		return s
	}
	var b strings.Builder
	b.WriteByte('"')
	for i := 0; i < len(s); i++ {
		if s[i] == '"' || s[i] == '\\' {
			b.WriteByte('\\')
		}
		b.WriteByte(s[i])
	}
	b.WriteByte('"')
	return b.String()
}

// token is one whitespace separated field. key/value split at the first
// unquoted '='; hasEq reports whether there was one.
type token struct {
	key   string
	value string
	hasEq bool
}

// tokenize splits a line into fields. Double quotes group text with spaces
// (anywhere in a field, so root="My Dir" works); inside quotes \" and \\
// escape. An unquoted field starting with '#' starts a trailing comment.
func tokenize(line string, lineNo int) ([]token, error) {
	var toks []token
	i := 0
	n := len(line)
	for {
		for i < n && isSpace(line[i]) {
			i++
		}
		if i >= n || line[i] == '#' {
			return toks, nil
		}
		var cur strings.Builder
		var tok token
		inQuote := false
		for i < n {
			c := line[i]
			if inQuote {
				switch {
				case c == '\\' && i+1 < n && (line[i+1] == '"' || line[i+1] == '\\'):
					cur.WriteByte(line[i+1])
					i += 2
					continue
				case c == '"':
					inQuote = false
				default:
					cur.WriteByte(c)
				}
				i++
				continue
			}
			if isSpace(c) {
				break
			}
			switch {
			case c == '"':
				inQuote = true
			case c == '=' && !tok.hasEq:
				tok.hasEq = true
				tok.key = cur.String()
				cur.Reset()
			default:
				cur.WriteByte(c)
			}
			i++
		}
		if inQuote {
			return nil, errorf(lineNo, "unterminated quote")
		}
		if tok.hasEq {
			tok.value = cur.String()
		} else {
			tok.key = cur.String()
		}
		toks = append(toks, tok)
	}
}

func isSpace(c byte) bool {
	return c == ' ' || c == '\t' || c == '\r'
}

func parseLine(raw string, lineNo int) (*Entry, []Warning, error) {
	if startsWithMarker(raw) {
		return nil, nil, errorf(lineNo, "conflict marker %q; resolve the conflict in %s first", raw[:7], FileName)
	}
	toks, err := tokenize(raw, lineNo)
	if err != nil {
		return nil, nil, err
	}
	if len(toks) == 0 {
		return nil, nil, nil
	}
	if len(toks) < 2 {
		return nil, nil, errorf(lineNo, "expected \"<path> <url> [options]\"")
	}
	if toks[0].hasEq || toks[1].hasEq {
		return nil, nil, errorf(lineNo, "expected \"<path> <url> [options]\"; the path and url come first")
	}
	e := &Entry{Path: toks[0].key, URL: toks[1].key, Line: lineNo}
	var warns []Warning
	seen := map[string]bool{}
	for _, t := range toks[2:] {
		if seen[t.key] {
			return nil, nil, errorf(lineNo, "option %q given twice", t.key)
		}
		seen[t.key] = true
		w, err := e.applyOption(t, lineNo)
		if err != nil {
			return nil, nil, err
		}
		if w != "" {
			warns = append(warns, Warning{Line: lineNo, Msg: w})
		}
	}
	if err := e.validate(lineNo); err != nil {
		return nil, nil, err
	}
	return e, warns, nil
}

// applyOption sets one option on e. It returns a warning for an option this
// version does not know (kept in Unknown).
func (e *Entry) applyOption(t token, lineNo int) (string, error) {
	switch t.key {
	case OptFloat, OptOptional:
		if t.hasEq {
			return "", errorf(lineNo, "%s is a bare keyword and takes no value", t.key)
		}
		if t.key == OptFloat {
			e.Float = true
		} else {
			e.Optional = true
		}
		return "", nil
	case OptCommit, OptTag, OptBranch, OptRoot, OptSparse:
		if !t.hasEq || t.value == "" {
			return "", errorf(lineNo, "option %s needs a value (%s=...)", t.key, t.key)
		}
		switch t.key {
		case OptCommit:
			e.Commit = t.value
		case OptTag:
			e.Tag = t.value
		case OptBranch:
			e.Branch = t.value
		case OptRoot:
			e.Root = t.value
		case OptSparse:
			e.Sparse = strings.Split(t.value, ",")
		}
		return "", nil
	}
	if t.key == "" {
		return "", errorf(lineNo, "option without a name")
	}
	e.Unknown = append(e.Unknown, Option{Key: t.key, Value: t.value, Bare: !t.hasEq})
	return "unknown option " + quote(t.key) + " ignored (a newer nipa may understand it)", nil
}
