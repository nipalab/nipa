package dbtest

import (
	"context"
	"database/sql"
	"database/sql/driver"
	"fmt"
	"sort"
	"strconv"
	"strings"
	"sync"

	"modernc.org/sqlite"

	database "github.com/nipalab/nipa/db"
)

// Tracer records the SQL text of every statement sent through the databases
// it opens, so a test can tell which tables a real workload touched
// (TablesTouched): SQLite has no table statistics to compare.
type Tracer struct {
	mu   sync.Mutex
	seen map[string]struct{}
}

// NewTracer returns a tracer with nothing recorded.
func NewTracer() *Tracer {
	return &Tracer{seen: map[string]struct{}{}}
}

// Open opens the SQLite database at path with the server's connection options
// (database.WithSQLiteOptions), recording every statement its connections
// prepare, execute or query.
func (t *Tracer) Open(path string) *sql.DB {
	return sql.OpenDB(tracingConnector{t: t, dsn: database.WithSQLiteOptions(path)})
}

func (t *Tracer) record(query string) {
	t.mu.Lock()
	defer t.mu.Unlock()
	t.seen[query] = struct{}{}
}

// Statements returns the distinct statements recorded so far, sorted.
func (t *Tracer) Statements() []string {
	t.mu.Lock()
	defer t.mu.Unlock()
	out := make([]string, 0, len(t.seen))
	for q := range t.seen {
		out = append(out, q)
	}
	sort.Strings(out)
	return out
}

// Reset forgets every statement recorded so far.
func (t *Tracer) Reset() {
	t.mu.Lock()
	defer t.mu.Unlock()
	t.seen = map[string]struct{}{}
}

type tracingConnector struct {
	t   *Tracer
	dsn string
}

func (c tracingConnector) Connect(context.Context) (driver.Conn, error) {
	conn, err := (&sqlite.Driver{}).Open(c.dsn)
	if err != nil {
		return nil, err
	}
	return &tracingConn{t: c.t, conn: conn}, nil
}

func (c tracingConnector) Driver() driver.Driver { return &sqlite.Driver{} }

// tracingConn records the statement text and hands everything else to the
// SQLite connection, which implements every optional interface used here.
type tracingConn struct {
	t    *Tracer
	conn driver.Conn
}

func (c *tracingConn) Prepare(query string) (driver.Stmt, error) {
	c.t.record(query)
	return c.conn.Prepare(query)
}

func (c *tracingConn) PrepareContext(ctx context.Context, query string) (driver.Stmt, error) {
	c.t.record(query)
	return c.conn.(driver.ConnPrepareContext).PrepareContext(ctx, query)
}

func (c *tracingConn) ExecContext(ctx context.Context, query string, args []driver.NamedValue) (driver.Result, error) {
	c.t.record(query)
	return c.conn.(driver.ExecerContext).ExecContext(ctx, query, args)
}

func (c *tracingConn) QueryContext(ctx context.Context, query string, args []driver.NamedValue) (driver.Rows, error) {
	c.t.record(query)
	return c.conn.(driver.QueryerContext).QueryContext(ctx, query, args)
}

func (c *tracingConn) Close() error { return c.conn.Close() }

func (c *tracingConn) Begin() (driver.Tx, error) {
	return c.BeginTx(context.Background(), driver.TxOptions{})
}

func (c *tracingConn) BeginTx(ctx context.Context, opts driver.TxOptions) (driver.Tx, error) {
	return c.conn.(driver.ConnBeginTx).BeginTx(ctx, opts)
}

func (c *tracingConn) Ping(ctx context.Context) error {
	return c.conn.(driver.Pinger).Ping(ctx)
}

func (c *tracingConn) ResetSession(ctx context.Context) error {
	return c.conn.(driver.SessionResetter).ResetSession(ctx)
}

func (c *tracingConn) IsValid() bool {
	return c.conn.(driver.Validator).IsValid()
}

// TablesTouched compiles every statement with EXPLAIN on db (a database of
// the same schema) and returns, per table, the statements whose program opens
// one of its b-trees (the table or any of its indexes) to read or write it, or
// clears or destroys one. Statements that do not compile there (a temporary
// table of another connection) are returned in failed.
func TablesTouched(ctx context.Context, db *sql.DB, statements []string) (touched map[string][]string, failed map[string]error, err error) {
	tables, err := rootPages(ctx, db)
	if err != nil {
		return nil, nil, err
	}
	touched = map[string][]string{}
	failed = map[string]error{}
	for _, stmt := range statements {
		pages, err := openedRootPages(ctx, db, stmt)
		if err != nil {
			failed[stmt] = err
			continue
		}
		names := map[string]bool{}
		for _, page := range pages {
			if name, ok := tables[page]; ok && !names[name] {
				names[name] = true
				touched[name] = append(touched[name], stmt)
			}
		}
	}
	return touched, failed, nil
}

// rootPages maps every b-tree root page of the main schema to its table.
func rootPages(ctx context.Context, db *sql.DB) (map[int64]string, error) {
	rows, err := db.QueryContext(ctx, `SELECT rootpage, tbl_name FROM sqlite_schema WHERE rootpage > 0`)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()
	out := map[int64]string{}
	for rows.Next() {
		var page int64
		var table string
		if err := rows.Scan(&page, &table); err != nil {
			return nil, err
		}
		out[page] = table
	}
	return out, rows.Err()
}

// parameterCount is the number of arguments the statement binds (NULL is
// enough to compile it), numbered the way SQLite numbers them: ?N takes
// index N, a plain ? the index after the largest one so far. String literals
// are skipped.
func parameterCount(stmt string) int {
	largest := 0
	quoted := false
	for i := 0; i < len(stmt); i++ {
		c := stmt[i]
		switch {
		case c == '\'':
			quoted = !quoted
		case c == '?' && !quoted:
			j := i + 1
			for j < len(stmt) && stmt[j] >= '0' && stmt[j] <= '9' {
				j++
			}
			if j == i+1 {
				largest++
				continue
			}
			if n, err := strconv.Atoi(stmt[i+1 : j]); err == nil && n > largest {
				largest = n
			}
			i = j - 1
		}
	}
	return largest
}

// openedRootPages lists the main-schema root pages the statement's program
// opens (OpenRead, OpenWrite, ReopenIdx), clears or destroys.
func openedRootPages(ctx context.Context, db *sql.DB, stmt string) ([]int64, error) {
	rows, err := db.QueryContext(ctx, "EXPLAIN "+stmt, make([]any, parameterCount(stmt))...)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()
	cols, err := rows.Columns()
	if err != nil {
		return nil, err
	}
	if len(cols) < 5 || !strings.EqualFold(cols[1], "opcode") {
		return nil, fmt.Errorf("unexpected EXPLAIN columns %v", cols)
	}
	var pages []int64
	for rows.Next() {
		var addr, p1, p2, p3 int64
		var opcode string
		rest := make([]any, len(cols)-5)
		dest := []any{&addr, &opcode, &p1, &p2, &p3}
		for i := range rest {
			dest = append(dest, &rest[i])
		}
		if err := rows.Scan(dest...); err != nil {
			return nil, err
		}
		switch opcode {
		case "OpenRead", "OpenWrite", "ReopenIdx":
			if p3 == 0 {
				pages = append(pages, p2)
			}
		case "Clear":
			if p2 == 0 {
				pages = append(pages, p1)
			}
		case "Destroy":
			if p3 == 0 {
				pages = append(pages, p1)
			}
		}
	}
	return pages, rows.Err()
}
