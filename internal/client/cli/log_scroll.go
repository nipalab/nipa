package cli

import (
	"context"
	"fmt"
	"io"
	"os"
	"strings"

	serverDomain "github.com/nipalab/nipa/internal/domain"
)

type logKey int

const (
	keyNone logKey = iota
	keyUp
	keyDown
	keyPageUp
	keyPageDown
	keyHome
	keyEnd
	keyQuit
)

type logViewport struct {
	lines  []string
	top    int
	height int
	// pending is set while more lines may still be loaded.
	pending bool
}

func newLogViewport(lines []string, height int) *logViewport {
	v := &logViewport{lines: lines, height: height}
	v.clamp()
	return v
}

func (v *logViewport) setHeight(h int) {
	v.height = h
	v.clamp()
}

func (v *logViewport) total() int {
	return len(v.lines)
}

func (v *logViewport) lastTop() int {
	n := v.total() - v.height
	if n < 0 {
		return 0
	}
	return n
}

func (v *logViewport) clamp() {
	if v.top < 0 {
		v.top = 0
	}
	if lt := v.lastTop(); v.top > lt {
		v.top = lt
	}
}

func (v *logViewport) handleKey(k logKey) bool {
	switch k {
	case keyDown:
		if v.top < v.lastTop() {
			v.top++
		}
	case keyUp:
		if v.top > 0 {
			v.top--
		}
	case keyPageDown:
		v.top += v.height
	case keyPageUp:
		v.top -= v.height
	case keyHome:
		v.top = 0
	case keyEnd:
		v.top = v.lastTop()
	case keyQuit:
		return true
	}
	v.clamp()
	return false
}

// nearEnd reports whether less than a screen of loaded lines is left below
// the view, the point at which a lazy pager loads the next batch.
func (v *logViewport) nearEnd() bool {
	return v.top+2*v.height >= v.total()
}

func (v *logViewport) visibleLines() []string {
	end := v.top + v.height
	if end > v.total() {
		end = v.total()
	}
	if v.top >= end {
		return nil
	}
	return v.lines[v.top:end]
}

func readKeyFrom(in io.Reader) (logKey, error) {
	buf := make([]byte, 8)
	n, err := in.Read(buf)
	if err != nil {
		return keyNone, err
	}
	if n == 0 {
		return keyNone, io.ErrUnexpectedEOF
	}
	switch b := buf[0]; b {
	case 'q', 0x03: // q, Ctrl-C
		return keyQuit, nil
	case 'k', 0x10: // k, Ctrl-P
		return keyUp, nil
	case 'j', 0x0e: // j, Ctrl-N
		return keyDown, nil
	case ' ', 'f', 0x06: // space, f, Ctrl-F
		return keyPageDown, nil
	case 'b', 0x02: // b, Ctrl-B
		return keyPageUp, nil
	case 'g':
		return keyHome, nil
	case 'G':
		return keyEnd, nil
	case 0x1b: // ESC sequences
		return parseEscapeSequence(buf[1:n]), nil
	}
	return keyNone, nil
}

func parseEscapeSequence(rest []byte) logKey {
	if len(rest) >= 2 && rest[0] == '[' {
		switch rest[1] {
		case 'A':
			return keyUp
		case 'B':
			return keyDown
		case 'H':
			return keyHome
		case 'F':
			return keyEnd
		case '5':
			return keyPageUp
		case '6':
			return keyPageDown
		case '1', '7':
			return keyHome
		case '4', '8':
			return keyEnd
		}
	}
	if len(rest) >= 2 && rest[0] == 'O' {
		switch rest[1] {
		case 'A':
			return keyUp
		case 'B':
			return keyDown
		case 'H':
			return keyHome
		case 'F':
			return keyEnd
		}
	}
	return keyQuit
}

const (
	ansiColorYellow = "\x1b[33m"
	ansiColorReset  = "\x1b[0m"
)

func authorLine(e *serverDomain.CommitLogEntry) string {
	name, email := e.DisplayAuthor()
	if name == "" {
		name = "unknown"
	}
	if email != "" {
		return fmt.Sprintf("%s <%s>", name, email)
	}
	return name
}

func importedSuffix(e *serverDomain.CommitLogEntry) string {
	if short := serverDomain.OriginShortID(e.Origin); short != "" {
		return fmt.Sprintf(" (imported %s)", short)
	}
	return ""
}

func commitSubject(e *serverDomain.CommitLogEntry) string {
	if i := strings.IndexByte(e.Message, '\n'); i >= 0 {
		return e.Message[:i]
	}
	return e.Message
}

func commitIDStr(e *serverDomain.CommitLogEntry) string {
	return e.ID.Base36()
}

func formatCommitFull(e *serverDomain.CommitLogEntry, color bool) []string {
	commitLine := fmt.Sprintf("commit %s", commitIDStr(e))
	if color {
		commitLine = ansiColorYellow + commitLine + ansiColorReset
	}
	lines := []string{
		commitLine + importedSuffix(e),
		fmt.Sprintf("Author: %s", authorLine(e)),
		fmt.Sprintf("Date:   %s", e.CreatedAt.Format("Mon Jan 2 15:04:05 2006 -0700")),
	}
	if len(e.IssueKeys) > 0 {
		lines = append(lines, "Issues: "+issueKeyList(e.IssueKeys))
	}
	lines = append(lines, "")
	if e.Message != "" {
		for _, m := range strings.Split(e.Message, "\n") {
			lines = append(lines, "    "+m)
		}
	}
	lines = append(lines, "")
	return lines
}

func issueKeyList(keys []serverDomain.IssueKeyRef) string {
	names := make([]string, len(keys))
	for i, key := range keys {
		names[i] = key.Key
	}
	return strings.Join(names, ", ")
}

func formatCommitOneline(e *serverDomain.CommitLogEntry, color bool) string {
	idStr := commitIDStr(e)
	if color {
		idStr = ansiColorYellow + idStr + ansiColorReset
	}
	line := fmt.Sprintf("%s%s %s", idStr, importedSuffix(e), commitSubject(e))
	if len(e.IssueKeys) > 0 {
		line += " [" + issueKeyList(e.IssueKeys) + "]"
	}
	return line
}

func logLines(entries []*serverDomain.CommitLogEntry, oneline bool, color bool) []string {
	var lines []string
	for _, e := range entries {
		if e == nil {
			continue
		}
		if oneline {
			lines = append(lines, formatCommitOneline(e, color))
		} else {
			lines = append(lines, formatCommitFull(e, color)...)
		}
	}
	return lines
}

func printLogPlain(out io.Writer, entries []*serverDomain.CommitLogEntry, oneline bool) error {
	for _, line := range logLines(entries, oneline, false) {
		if _, err := fmt.Fprintln(out, line); err != nil {
			return err
		}
	}
	return nil
}

func heightRows(total int) int {
	if total <= 1 {
		return 1
	}
	return total - 1
}

func runLogPager(out io.Writer, in io.Reader, entries []*serverDomain.CommitLogEntry, oneline bool, getSize func() (int, int), sigs <-chan os.Signal) error {
	return runViewportPager(out, in, logLines(entries, oneline, true), logFooter, getSize, sigs)
}

func runViewportPager(out io.Writer, in io.Reader, lines []string, footer func(*logViewport) string, getSize func() (int, int), sigs <-chan os.Signal) error {
	return runLazyViewportPager(out, in, lines, nil, footer, getSize, sigs)
}

// lineLoader returns the next batch of pager lines and whether it was the
// last one.
type lineLoader func(ctx context.Context) (lines []string, done bool, err error)

// loadedLines is one lineLoader result handed back to the pager loop.
type loadedLines struct {
	lines []string
	done  bool
	err   error
}

// runLazyViewportPager drives the pager over lines, appending what load
// returns whenever the view comes within a screen of the loaded end. At most
// one load runs at a time, off the key loop so scrolling stays responsive;
// quitting cancels a load in flight and returns without its result.
func runLazyViewportPager(out io.Writer, in io.Reader, lines []string, load lineLoader, footer func(*logViewport) string, getSize func() (int, int), sigs <-chan os.Signal) error {
	_, _ = io.WriteString(out, "\x1b[?1049h\x1b[?25l")
	defer func() { _, _ = io.WriteString(out, "\x1b[?25h\x1b[?1049l") }()

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	_, height := getSize()
	vp := newLogViewport(lines, heightRows(height))
	vp.pending = load != nil
	results := make(chan loadedLines, 1)
	loading := false
	maybeLoad := func() {
		if !vp.pending || loading || !vp.nearEnd() {
			return
		}
		loading = true
		go func() {
			l, done, err := load(ctx)
			results <- loadedLines{lines: l, done: done, err: err}
		}()
	}
	maybeLoad()
	drawLog(out, vp, footer(vp))

	keys := make(chan logKey)
	go func() {
		defer close(keys)
		for {
			k, err := readKeyFrom(in)
			if err != nil {
				return
			}
			keys <- k
		}
	}()

	for {
		select {
		case k, ok := <-keys:
			if !ok {
				return nil
			}
			if vp.handleKey(k) {
				return nil
			}
		case r := <-results:
			loading = false
			if r.err != nil {
				return r.err
			}
			vp.lines = append(vp.lines, r.lines...)
			vp.pending = !r.done
		case <-sigs:
			_, height := getSize()
			vp.setHeight(heightRows(height))
		}
		maybeLoad()
		drawLog(out, vp, footer(vp))
	}
}

func drawLog(out io.Writer, vp *logViewport, footer string) {
	var b strings.Builder
	b.WriteString("\x1b[H")
	lines := vp.visibleLines()
	for i := 0; i < vp.height; i++ {
		if i < len(lines) {
			b.WriteString(lines[i])
		}
		b.WriteString("\x1b[K\r\n")
	}
	b.WriteString("\x1b[K" + footer)
	_, _ = io.WriteString(out, b.String())
}

func logFooter(vp *logViewport) string {
	if vp.total() == 0 {
		return "nipa log: no commits"
	}
	last := vp.top + len(vp.visibleLines())
	more := ""
	if vp.pending {
		more = "+"
	}
	return fmt.Sprintf("nipa log: lines %d-%d of %d%s (q to quit)", vp.top+1, last, vp.total(), more)
}
