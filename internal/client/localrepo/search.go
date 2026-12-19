package localrepo

import (
	"context"
	"errors"
	"strings"
	"unicode"

	sqlcLocalrepo "github.com/nipalab/nipa/internal/repository/sqlc/localrepo"
)

// PathHit is one tracked file whose path contains the searched characters in
// order.
type PathHit struct {
	Path      string
	SizeBytes int64
	IsBinary  bool
}

// SearchPaths returns up to max tracked files whose path contains every
// non-space character of query in order, ignoring ASCII case. It is a
// prefilter: callers rank the hits. truncated reports that more rows matched.
func (l *LocalRepo) SearchPaths(query string, max int) ([]PathHit, bool, error) {
	return l.SearchPathsUnder("", query, max)
}

// SearchPathsUnder is SearchPaths over the paths below the folder prefix
// ("" for all): the query matches the part of the path below it, inside the
// query, so the max rows are never spent on rows that match only through
// the prefix (a re-rooted clone searches below its root).
func (l *LocalRepo) SearchPathsUnder(prefix, query string, max int) ([]PathHit, bool, error) {
	if l.db == nil {
		return nil, false, errors.New("local repo not initialized")
	}
	pattern := SubsequencePattern(query)
	if pattern == "" || max <= 0 {
		return nil, false, nil
	}
	if prefix != "" {
		// Stored paths start with a slash (stripRoot).
		pattern = "/" + escapeLike(prefix) + "/" + pattern
	}
	rows, err := sqlcLocalrepo.New(l.db).FileSearchPaths(context.Background(), sqlcLocalrepo.FileSearchPathsParams{Pattern: pattern, MaxRows: int64(max) + 1})
	if err != nil {
		return nil, false, err
	}
	truncated := len(rows) > max
	if truncated {
		rows = rows[:max]
	}
	out := make([]PathHit, 0, len(rows))
	for _, r := range rows {
		out = append(out, PathHit{Path: stripRoot(r.Path), SizeBytes: r.SizeBytes, IsBinary: r.IsBinary})
	}
	return out, truncated, nil
}

// SubsequencePattern turns query into a LIKE pattern (escape \) matching
// paths that hold its characters in order. SQLite folds case for ASCII only,
// so other characters become single-character wildcards and the caller's
// ranking checks them. Empty when query has no searchable character.
func SubsequencePattern(query string) string {
	var b strings.Builder
	for _, r := range query {
		switch {
		case unicode.IsSpace(r):
			continue
		case r == '%' || r == '_' || r == '\\':
			b.WriteString("%\\")
			b.WriteRune(r)
		case r > unicode.MaxASCII:
			b.WriteString("%_")
		default:
			b.WriteByte('%')
			b.WriteRune(r)
		}
	}
	if b.Len() == 0 {
		return ""
	}
	b.WriteByte('%')
	return b.String()
}

// escapeLike escapes the LIKE wildcards (and the escape itself) of a literal.
func escapeLike(s string) string {
	var b strings.Builder
	for _, r := range s {
		if r == '%' || r == '_' || r == '\\' {
			b.WriteByte('\\')
		}
		b.WriteRune(r)
	}
	return b.String()
}
