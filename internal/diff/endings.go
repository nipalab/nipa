package diff

import "bytes"

// EndingStyle is the line ending style of a text. Only "\n" ends a line, and
// a "\r" right before it is part of the ending; any other "\r" is content.
type EndingStyle uint8

const (
	// EndingsNone is a text without a line ending.
	EndingsNone EndingStyle = iota
	EndingsLF
	EndingsCRLF
	// EndingsMixed is a text with both LF and CRLF endings.
	EndingsMixed
)

func (s EndingStyle) String() string {
	switch s {
	case EndingsLF:
		return "LF"
	case EndingsCRLF:
		return "CRLF"
	case EndingsMixed:
		return "mixed LF/CRLF"
	default:
		return "none"
	}
}

// EndingScanner finds the ending style of the content written to it, without
// keeping any of it. The zero value is ready to use.
type EndingScanner struct {
	lf, crlf bool
	// cr is set when the last byte so far is a "\r": the next one tells
	// whether it belongs to an ending.
	cr bool
}

func (s *EndingScanner) Write(p []byte) (int, error) {
	if len(p) == 0 || (s.lf && s.crlf) {
		return len(p), nil
	}
	if p[0] == '\n' {
		s.crlf = s.crlf || s.cr
		s.lf = s.lf || !s.cr
	}
	if bytes.IndexByte(p, '\r') < 0 {
		s.lf = s.lf || bytes.IndexByte(p[1:], '\n') >= 0
	} else {
		crlf := bytes.Count(p, []byte("\r\n"))
		s.crlf = s.crlf || crlf > 0
		s.lf = s.lf || bytes.Count(p[1:], []byte{'\n'}) > crlf
	}
	s.cr = p[len(p)-1] == '\r'
	return len(p), nil
}

// Style is the style of the content written so far.
func (s *EndingScanner) Style() EndingStyle {
	switch {
	case s.lf && s.crlf:
		return EndingsMixed
	case s.lf:
		return EndingsLF
	case s.crlf:
		return EndingsCRLF
	default:
		return EndingsNone
	}
}

// DetectEndings returns the line ending style of data.
func DetectEndings(data []byte) EndingStyle {
	var s EndingScanner
	_, _ = s.Write(data)
	return s.Style()
}

// OnlyEndingsChanged reports whether two texts differ, and only in how their
// lines end (LF or CRLF). A missing final newline is a content difference. It
// allocates nothing and stops at the first line that differs otherwise.
func OnlyEndingsChanged(old, new []byte) bool {
	if bytes.Equal(old, new) {
		return false
	}
	for len(old) > 0 && len(new) > 0 {
		i, j := lineEnd(old, 0), lineEnd(new, 0)
		a, aEnded := cutEnding(old[:i])
		b, bEnded := cutEnding(new[:j])
		if aEnded != bEnded || !bytes.Equal(a, b) {
			return false
		}
		old, new = old[i:], new[j:]
	}
	return len(old) == len(new)
}

// cutEnding returns line without its ending and whether it had one.
func cutEnding(line []byte) ([]byte, bool) {
	text, ended := bytes.CutSuffix(line, []byte{'\n'})
	if !ended {
		return line, false
	}
	return bytes.TrimSuffix(text, []byte{'\r'}), true
}

// EndingsChange describes the change of FileDiff f when it is a modified or
// renamed text file that differs only in line endings, for example
// "LF -> CRLF"; it is empty for any other change, and for content that is not
// loaded or not loaded whole.
func EndingsChange(f FileDiff) string {
	c := f.Change
	if (c.Status != Modified && c.Status != Renamed) || c.Old.IsBinary || c.New.IsBinary ||
		f.OldUnavailable || f.NewUnavailable || f.Truncated || !OnlyEndingsChanged(f.Old, f.New) {
		return ""
	}
	from, to := DetectEndings(f.Old), DetectEndings(f.New)
	if from == to {
		return "still " + to.String()
	}
	return from.String() + " -> " + to.String()
}
