package cli

import (
	"fmt"
	"io"
	"strings"

	"github.com/nipalab/nipa/internal/client/usecase"
)

// pushProgress is the progress of a push. Its line ending warnings go to
// stderr, like those of add.
type pushProgress struct {
	*progressRenderer
	errOut io.Writer
}

func (p pushProgress) LineEndings(report usecase.EndingReport) {
	warnEndings(p.errOut, report)
}

// warnEndings prints one line per kind of line ending warning and reports
// whether it printed any.
func warnEndings(w io.Writer, report usecase.EndingReport) bool {
	for _, kind := range []struct {
		files usecase.EndingFiles
		what  string
	}{
		{report.Mixed, "with mixed LF and CRLF line endings"},
		{report.ToCRLF, "changed line endings from LF to CRLF"},
		{report.ToLF, "changed line endings from CRLF to LF"},
	} {
		if kind.files.Count > 0 {
			_, _ = fmt.Fprintf(w, "warning: %d file(s) %s: %s\n", kind.files.Count, kind.what, exampleList(kind.files))
		}
	}
	return !report.Empty()
}

func exampleList(files usecase.EndingFiles) string {
	out := strings.Join(files.Examples, ", ")
	if more := files.Count - len(files.Examples); more > 0 {
		out += fmt.Sprintf(" and %d more", more)
	}
	return out
}
