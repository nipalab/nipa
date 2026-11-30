package cli

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/nipalab/nipa/internal/client/usecase"
	serverDomain "github.com/nipalab/nipa/internal/domain"
	"github.com/nipalab/nipa/internal/snow"
)

// chainLogRepo serves a linear history of n commits (ids n..1, each one's
// first parent the id below) the way the server's CommitLog walk does, and
// records the limit of every request.
type chainLogRepo struct {
	fakeRepoInterface
	n int

	mu     sync.Mutex
	limits []int
	// block, when set, makes every request after the first wait for the
	// context to end, like a slow server.
	block bool
}

func (c *chainLogRepo) GetCommitLog(ctx context.Context, _, _, _ string, start *snow.ID, limit int) ([]*serverDomain.CommitLogEntry, error) {
	c.mu.Lock()
	c.limits = append(c.limits, limit)
	calls := len(c.limits)
	c.mu.Unlock()
	if c.block && calls > 1 {
		<-ctx.Done()
		return nil, ctx.Err()
	}
	top := c.n
	if start != nil {
		top = int(*start)
	}
	var out []*serverDomain.CommitLogEntry
	for id := top; id >= 1 && len(out) < limit; id-- {
		e := &serverDomain.CommitLogEntry{
			Commit: serverDomain.Commit{
				ID:        snow.ID(id),
				Message:   fmt.Sprintf("change %d", id),
				CreatedAt: time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC),
			},
			AuthorName: "Alice",
		}
		if id > 1 {
			p := snow.ID(id - 1)
			e.Parent1ID = &p
		}
		out = append(out, e)
	}
	return out, nil
}

func (c *chainLogRepo) requests() []int {
	c.mu.Lock()
	defer c.mu.Unlock()
	return append([]int(nil), c.limits...)
}

func newChainLogCli(repo *chainLogRepo) *Cli {
	auth := usecase.NewAuth(fakeExecutor{}, &fakeStorage{}, &fakeInput{})
	return NewCli(&fakeUsecaseContainer{auth: auth, repo: usecase.NewRepo(auth, repo, fakeLocalRepo{})}, &fakeConnector{})
}

func entriesPager(t *testing.T, entries []*serverDomain.CommitLogEntry) *usecase.CommitLogPager {
	t.Helper()
	auth := usecase.NewAuth(fakeExecutor{}, &fakeStorage{}, &fakeInput{})
	repo := usecase.NewRepo(auth, &fakeLogRepo{entries: entries}, fakeLocalRepo{})
	p, err := repo.OpenLog(context.Background(), "example.com", "org", "project", "main")
	require.NoError(t, err)
	return p
}

func chainPager(t *testing.T, repo *chainLogRepo, opts ...usecase.CommitLogOption) *usecase.CommitLogPager {
	t.Helper()
	auth := usecase.NewAuth(fakeExecutor{}, &fakeStorage{}, &fakeInput{})
	p, err := usecase.NewRepo(auth, repo, fakeLocalRepo{}).OpenLog(context.Background(), "example.com", "org", "project", "main", opts...)
	require.NoError(t, err)
	return p
}

// runLogCmdOut runs `nipa log` writing stdout to out and returns stderr.
func runLogCmdOut(t *testing.T, cli *Cli, dir string, out io.Writer, args ...string) (string, error) {
	t.Helper()
	var stderr bytes.Buffer
	err := runInDir(t, dir, func() error {
		cmd := cli.setupLogCmd()
		cmd.SetOut(out)
		cmd.SetErr(&stderr)
		cmd.SetArgs(args)
		return cmd.Execute()
	})
	return stderr.String(), err
}

func onelineCount(out string) int {
	return strings.Count(out, " change ")
}

func TestLogLimit_DefaultShowsHundredWithHint(t *testing.T) {
	root := setupRepo(t, "main")
	repo := &chainLogRepo{n: 150}
	var out bytes.Buffer

	stderr, err := runLogCmdOut(t, newChainLogCli(repo), root, &out, "--oneline", "--no-pager")
	require.NoError(t, err)
	require.Equal(t, defaultLogLimit, onelineCount(out.String()))
	require.Contains(t, out.String(), "change 150")
	require.NotContains(t, out.String(), "change 50\n")
	require.NotContains(t, out.String(), "--all", "the hint never goes to stdout")
	require.Equal(t, logMoreHint(defaultLogLimit)+"\n", stderr)
	require.Equal(t, []int{defaultLogLimit}, repo.requests(), "the default asks the server for exactly the commits it shows")
}

func TestLogLimit_ExactlyHundredHasNoHint(t *testing.T) {
	root := setupRepo(t, "main")
	repo := &chainLogRepo{n: defaultLogLimit}
	var out bytes.Buffer

	stderr, err := runLogCmdOut(t, newChainLogCli(repo), root, &out, "--oneline", "--no-pager")
	require.NoError(t, err)
	require.Equal(t, defaultLogLimit, onelineCount(out.String()))
	require.Empty(t, stderr)
	require.Equal(t, []int{defaultLogLimit}, repo.requests())
}

func TestLogLimit_ExplicitLimit(t *testing.T) {
	root := setupRepo(t, "main")
	repo := &chainLogRepo{n: 150}
	var out bytes.Buffer

	stderr, err := runLogCmdOut(t, newChainLogCli(repo), root, &out, "-n", "5", "--oneline", "--no-pager")
	require.NoError(t, err)
	require.Equal(t, 5, onelineCount(out.String()))
	require.Empty(t, stderr, "an explicit -n never prints the hint")
	require.Equal(t, []int{5}, repo.requests())
}

func TestLogLimit_FullHistory(t *testing.T) {
	for _, args := range [][]string{{"-n", "0"}, {"--all"}, {"--all", "-n", "0"}} {
		t.Run(strings.Join(args, " "), func(t *testing.T) {
			root := setupRepo(t, "main")
			repo := &chainLogRepo{n: 1200}
			var out bytes.Buffer

			stderr, err := runLogCmdOut(t, newChainLogCli(repo), root, &out, append(args, "--oneline", "--no-pager")...)
			require.NoError(t, err)
			require.Equal(t, 1200, onelineCount(out.String()))
			require.Contains(t, out.String(), "change 1\n")
			require.Empty(t, stderr)
			require.Equal(t, []int{500, 500, 500}, repo.requests())
		})
	}
}

func TestLogLimit_RejectsBadFlags(t *testing.T) {
	root := setupRepo(t, "main")
	for _, args := range [][]string{{"--all", "-n", "5"}, {"-n", "-1"}} {
		repo := &chainLogRepo{n: 10}
		_, err := runLogCmdOut(t, newChainLogCli(repo), root, io.Discard, append(args, "--no-pager")...)
		require.Error(t, err, args)
		require.Empty(t, repo.requests(), "a rejected command must not reach the server")
	}
	_, err := runLogCmdOut(t, newChainLogCli(&chainLogRepo{n: 1}), root, io.Discard, "--all", "-n", "5")
	require.ErrorContains(t, err, "--all cannot be combined")
}

func TestLogLimit_JSONHintOnStderr(t *testing.T) {
	root := setupRepo(t, "main")
	repo := &chainLogRepo{n: 150}
	var out bytes.Buffer

	stderr, err := runLogCmdOut(t, newChainLogCli(repo), root, &out, "--json")
	require.NoError(t, err)
	var doc map[string]any
	require.NoError(t, json.Unmarshal(out.Bytes(), &doc), "stdout stays one JSON document")
	require.Contains(t, stderr, "--all")
}

func TestLogLimit_JSONServerError(t *testing.T) {
	root := setupRepo(t, "main")
	cli := newLogCli(nil, errors.New("boom"))
	_, err := runLogCmdOut(t, cli, root, io.Discard, "--json")
	require.ErrorContains(t, err, "boom")
}

// closingWriter accepts limit writes and then fails like a pipe whose reader
// went away.
type closingWriter struct {
	limit  int
	writes int
	err    error
}

func (w *closingWriter) Write(p []byte) (int, error) {
	if w.writes >= w.limit {
		return 0, w.err
	}
	w.writes++
	return len(p), nil
}

func TestLogLimit_AllStopsWhenReaderQuits(t *testing.T) {
	for _, pipeErr := range []error{io.ErrClosedPipe, &os.PathError{Op: "write", Path: "|1", Err: syscall.EPIPE}} {
		root := setupRepo(t, "main")
		repo := &chainLogRepo{n: 5000}
		w := &closingWriter{limit: 3, err: pipeErr}

		_, err := runLogCmdOut(t, newChainLogCli(repo), root, w, "--all", "--no-pager")
		require.NoError(t, err, "a reader that went away is not an error")
		require.Equal(t, []int{500}, repo.requests(), "no page is fetched after the reader quit")
	}
}

func TestLogLimit_AllStopsOnRealPipeClose(t *testing.T) {
	root := setupRepo(t, "main")
	repo := &chainLogRepo{n: 5000}
	r, w := io.Pipe()
	go func() {
		buf := make([]byte, 64)
		_, _ = r.Read(buf)
		_ = r.Close()
	}()

	_, err := runLogCmdOut(t, newChainLogCli(repo), root, w, "--all", "--no-pager")
	require.NoError(t, err)
	require.Len(t, repo.requests(), 1)
}

func TestLogLimit_OtherWriteErrorsSurface(t *testing.T) {
	root := setupRepo(t, "main")
	wantErr := errors.New("disk full")
	_, err := runLogCmdOut(t, newChainLogCli(&chainLogRepo{n: 10}), root, &closingWriter{limit: 0, err: wantErr}, "--no-pager")
	require.ErrorIs(t, err, wantErr)
}

func TestLogLimit_StreamServerError(t *testing.T) {
	root := setupRepo(t, "main")
	wantErr := errors.New("log failed")
	_, err := runLogCmdOut(t, newLogCli(nil, wantErr), root, io.Discard, "--all", "--no-pager")
	require.ErrorIs(t, err, wantErr)
}

func TestLogPageLoader_HintOnlyWhenCut(t *testing.T) {
	hint := logMoreHint(100)
	load := logPageLoader(chainPager(t, &chainLogRepo{n: 150}, usecase.WithCommitLogMax(100)), true, hint)
	lines, done, err := load(context.Background())
	require.NoError(t, err)
	require.True(t, done)
	require.Len(t, lines, 101)
	require.Equal(t, hint, lines[len(lines)-1])

	load = logPageLoader(chainPager(t, &chainLogRepo{n: 100}, usecase.WithCommitLogMax(100)), true, hint)
	lines, done, err = load(context.Background())
	require.NoError(t, err)
	require.True(t, done)
	require.Len(t, lines, 100)

	wantErr := errors.New("down")
	load = logPageLoader(entriesPagerErr(t, wantErr), true, hint)
	_, _, err = load(context.Background())
	require.ErrorIs(t, err, wantErr)
}

func entriesPagerErr(t *testing.T, err error) *usecase.CommitLogPager {
	t.Helper()
	auth := usecase.NewAuth(fakeExecutor{}, &fakeStorage{}, &fakeInput{})
	p, openErr := usecase.NewRepo(auth, &fakeLogRepo{err: err}, fakeLocalRepo{}).OpenLog(context.Background(), "example.com", "org", "project", "main")
	require.NoError(t, openErr)
	return p
}

func lazyPagerRun(t *testing.T, repo *chainLogRepo, in io.Reader, opts ...usecase.CommitLogOption) (chan error, *syncBuffer) {
	t.Helper()
	load := logPageLoader(chainPager(t, repo, opts...), true, logMoreHint(defaultLogLimit))
	lines, done, err := load(context.Background())
	require.NoError(t, err)
	if done {
		load = nil
	}
	out := &syncBuffer{}
	result := make(chan error, 1)
	go func() {
		result <- runLazyViewportPager(out, in, lines, load, logFooter, func() (int, int) { return 80, 24 }, make(chan os.Signal))
	}()
	return result, out
}

type syncBuffer struct {
	mu  sync.Mutex
	buf bytes.Buffer
}

func (b *syncBuffer) Write(p []byte) (int, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.Write(p)
}

func (b *syncBuffer) String() string {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.String()
}

func TestLazyPager_QuitFetchesOnlyFirstPage(t *testing.T) {
	repo := &chainLogRepo{n: 5000}
	in := &chanReader{ch: make(chan []byte, 1)}
	result, out := lazyPagerRun(t, repo, in)
	in.ch <- []byte("q")
	require.NoError(t, <-result)
	require.Equal(t, []int{500}, repo.requests(), "the first screen needs one page; quitting fetches nothing more")
	require.Contains(t, out.String(), "of 500+ (q to quit)")
}

func TestLazyPager_ScrollingToTheEndFetchesNextPage(t *testing.T) {
	repo := &chainLogRepo{n: 700}
	in := &chanReader{ch: make(chan []byte, 4)}
	result, out := lazyPagerRun(t, repo, in)
	in.ch <- []byte("G")
	require.Eventually(t, func() bool { return len(repo.requests()) == 2 }, 5*time.Second, 5*time.Millisecond)
	require.Eventually(t, func() bool { return strings.Contains(out.String(), "of 700 (q to quit)") }, 5*time.Second, 5*time.Millisecond)
	in.ch <- []byte("q")
	require.NoError(t, <-result)
	require.Equal(t, []int{500, 500}, repo.requests())
}

func TestLazyPager_DefaultLimitHintIsLastLine(t *testing.T) {
	repo := &chainLogRepo{n: 150}
	in := &chanReader{ch: make(chan []byte, 2)}
	result, out := lazyPagerRun(t, repo, in, usecase.WithCommitLogMax(defaultLogLimit))
	in.ch <- []byte("G")
	in.ch <- []byte("q")
	require.NoError(t, <-result)
	require.Contains(t, out.String(), logMoreHint(defaultLogLimit))
	require.Equal(t, []int{defaultLogLimit}, repo.requests())
}

func TestLazyPager_QuitCancelsLoadInFlight(t *testing.T) {
	repo := &chainLogRepo{n: 5000, block: true}
	in := &chanReader{ch: make(chan []byte, 2)}
	result, _ := lazyPagerRun(t, repo, in)
	in.ch <- []byte("G")
	require.Eventually(t, func() bool { return len(repo.requests()) == 2 }, 5*time.Second, 5*time.Millisecond)
	in.ch <- []byte("q")
	select {
	case err := <-result:
		require.NoError(t, err)
	case <-time.After(5 * time.Second):
		t.Fatal("quitting must not wait for the blocked fetch")
	}
}

func TestLazyPager_LoadErrorIsReturned(t *testing.T) {
	wantErr := errors.New("server went away")
	in := &chanReader{ch: make(chan []byte)}
	load := func(context.Context) ([]string, bool, error) { return nil, false, wantErr }
	err := runLazyViewportPager(io.Discard, in, []string{"a"}, load, logFooter, func() (int, int) { return 80, 24 }, make(chan os.Signal))
	require.ErrorIs(t, err, wantErr)
}

func TestLogFooter_Pending(t *testing.T) {
	vp := newLogViewport([]string{"a", "b"}, 10)
	vp.pending = true
	require.Contains(t, logFooter(vp), "of 2+")
	require.True(t, vp.nearEnd())
}
