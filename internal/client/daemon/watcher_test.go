package daemon

import (
	"errors"
	"os"
	"path/filepath"
	"sync"
	"testing"
	"time"

	"github.com/fsnotify/fsnotify"
	"github.com/stretchr/testify/require"

	"github.com/nipalab/nipa/internal/client/boundary"
	"github.com/nipalab/nipa/internal/client/localrepo"
	"github.com/nipalab/nipa/internal/externals"
)

// fakeSource drives the watcher deterministically in tests.
type fakeSource struct {
	eventsC chan string
	errsC   chan error

	mu     sync.Mutex
	closed bool
}

func newFakeSource() *fakeSource {
	return &fakeSource{
		eventsC: make(chan string, 32),
		errsC:   make(chan error, 32),
	}
}

func (f *fakeSource) events() <-chan string { return f.eventsC }
func (f *fakeSource) errors() <-chan error  { return f.errsC }

func (f *fakeSource) emit(path string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.closed {
		return
	}
	f.eventsC <- path
}

func (f *fakeSource) fail(err error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.closed {
		return
	}
	f.errsC <- err
}

func (f *fakeSource) Close() error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.closed = true
	return nil
}

func (f *fakeSource) closeEvents() {
	f.mu.Lock()
	defer f.mu.Unlock()
	close(f.eventsC)
}

func (f *fakeSource) closeErrors() {
	f.mu.Lock()
	defer f.mu.Unlock()
	close(f.errsC)
}

func recvBatch(t *testing.T, ch <-chan []string) []string {
	t.Helper()
	select {
	case batch := <-ch:
		return batch
	case <-time.After(2 * time.Second):
		t.Fatal("no watcher batch arrived")
		return nil
	}
}

func recvEvent(t *testing.T, ch <-chan string) string {
	t.Helper()
	select {
	case event := <-ch:
		return event
	case <-time.After(2 * time.Second):
		t.Fatal("no watcher event arrived")
		return ""
	}
}

func TestWatcher_DebouncesIntoOneBatch(t *testing.T) {
	src := newFakeSource()
	w := newWatcher(src, 20*time.Millisecond)
	t.Cleanup(func() { _ = w.Close() })

	src.emit("b/c.txt")
	src.emit("a.txt")
	src.emit("a.txt")

	require.Equal(t, []string{"a.txt", "b/c.txt"}, recvBatch(t, w.updates()),
		"the burst must coalesce into one sorted, deduplicated batch")
}

func TestWatcher_SeparatesQuietBatches(t *testing.T) {
	src := newFakeSource()
	w := newWatcher(src, 20*time.Millisecond)
	t.Cleanup(func() { _ = w.Close() })

	src.emit("a.txt")
	require.Equal(t, []string{"a.txt"}, recvBatch(t, w.updates()))

	src.emit("b.txt")
	require.Equal(t, []string{"b.txt"}, recvBatch(t, w.updates()))
}

func TestWatcher_ForwardsErrors(t *testing.T) {
	src := newFakeSource()
	w := newWatcher(src, 20*time.Millisecond)
	t.Cleanup(func() { _ = w.Close() })

	want := errors.New("queue overflow")
	src.fail(want)
	select {
	case err := <-w.errors():
		require.ErrorIs(t, err, want)
	case <-time.After(2 * time.Second):
		t.Fatal("no watcher error forwarded")
	}
}

func TestWatcher_CloseIsIdempotent(t *testing.T) {
	src := newFakeSource()
	w := newWatcher(src, 20*time.Millisecond)
	src.emit("a.txt")
	require.NoError(t, w.Close())
	require.NoError(t, w.Close())
}

func TestWatcher_StopsWhenSourceEventsClose(t *testing.T) {
	src := newFakeSource()
	w := newWatcher(src, 20*time.Millisecond)
	src.closeEvents()
	require.NoError(t, w.Close())
}

func TestWatcher_StopsWhenSourceErrorsClose(t *testing.T) {
	src := newFakeSource()
	w := newWatcher(src, 20*time.Millisecond)
	src.closeErrors()
	require.NoError(t, w.Close())
}

func TestFsnotifySource_RenamePrunesAndRemoveEmits(t *testing.T) {
	root := t.TempDir()
	require.NoError(t, os.MkdirAll(filepath.Join(root, "old", "deep"), 0o755))
	require.NoError(t, os.WriteFile(filepath.Join(root, "old", "deep", "f.txt"), []byte("x"), 0o644))

	src, err := newFsnotifySource(root)
	require.NoError(t, err)
	t.Cleanup(func() { _ = src.Close() })

	oldDeep := filepath.Join(root, "old", "deep")
	require.Eventually(t, func() bool {
		src.mu.Lock()
		defer src.mu.Unlock()
		return src.watched[oldDeep]
	}, 2*time.Second, 10*time.Millisecond)

	require.NoError(t, os.Rename(filepath.Join(root, "old"), filepath.Join(root, "new")))
	require.Eventually(t, func() bool {
		src.mu.Lock()
		defer src.mu.Unlock()
		return !src.watched[filepath.Join(root, "old")] && !src.watched[oldDeep]
	}, 2*time.Second, 10*time.Millisecond, "renaming a watched directory prunes its watches")

	// Removing a file emits an event even though no watch is attached to it.
	remove := filepath.Join(root, "gone.txt")
	require.NoError(t, os.WriteFile(remove, []byte("x"), 0o644))
	for {
		if event := recvEvent(t, src.events()); event == "gone.txt" {
			break
		}
	}
	require.NoError(t, os.Remove(remove))
	for {
		if event := recvEvent(t, src.events()); event == "gone.txt" {
			break
		}
	}
}

func TestFsnotifySource_AddMissingIsNoop(t *testing.T) {
	src, err := newFsnotifySource(t.TempDir())
	require.NoError(t, err)
	defer func() { _ = src.Close() }()

	require.NoError(t, src.add(filepath.Join(t.TempDir(), "missing")))
}

func TestFsnotifySource_StopsWhenBackendCloses(t *testing.T) {
	src, err := newFsnotifySource(t.TempDir())
	require.NoError(t, err)

	require.NoError(t, src.watcher.Close())
	select {
	case <-src.done:
	case <-time.After(2 * time.Second):
		t.Fatal("the source did not stop when its backend closed")
	}
	_ = src.Close()
}

func TestFsnotifySource_WatchesRecursivelySkipsNipa(t *testing.T) {
	root := t.TempDir()
	require.NoError(t, os.MkdirAll(filepath.Join(root, "assets"), 0o755))
	require.NoError(t, os.MkdirAll(filepath.Join(root, localrepo.ConfigDir), 0o755))

	src, err := newFsnotifySource(root)
	require.NoError(t, err)
	t.Cleanup(func() { _ = src.Close() })

	require.NoError(t, os.WriteFile(filepath.Join(root, "assets", "a.txt"), []byte("x"), 0o644))
	require.Equal(t, "assets/a.txt", recvEvent(t, src.events()))

	// Directories created after the source started are picked up. Keep
	// writing until the recursive watch reports the event: the first writes
	// can land before the directory watch is registered.
	require.NoError(t, os.MkdirAll(filepath.Join(root, "new", "deep"), 0o755))
	require.Eventually(t, func() bool {
		_ = os.WriteFile(filepath.Join(root, "new", "deep", "b.txt"), []byte("x"), 0o644)
		for {
			select {
			case event := <-src.events():
				if event == "new/deep/b.txt" {
					return true
				}
			case <-time.After(50 * time.Millisecond):
				return false
			}
		}
	}, 5*time.Second, 20*time.Millisecond)

	// Writes inside .nipa are never emitted.
	require.NoError(t, os.WriteFile(filepath.Join(root, localrepo.ConfigDir, "ignored.txt"), []byte("x"), 0o644))
	require.NoError(t, os.WriteFile(filepath.Join(root, "marker.txt"), []byte("x"), 0o644))
	for {
		event := recvEvent(t, src.events())
		require.NotContains(t, event, localrepo.ConfigDir)
		if event == "marker.txt" {
			break
		}
	}
}

func writeWatchTree(t *testing.T, root string, files map[string]string) {
	t.Helper()
	for rel, content := range files {
		p := filepath.Join(root, filepath.FromSlash(rel))
		require.NoError(t, os.MkdirAll(filepath.Dir(p), 0o755))
		require.NoError(t, os.WriteFile(p, []byte(content), 0o644))
	}
}

func TestFsnotifySource_SkipsExternalsAndNestedCopies(t *testing.T) {
	root := t.TempDir()
	writeWatchTree(t, root, map[string]string{
		externals.FileName:          "ext ../engine commit=4fz1k9q2ab\n",
		"ext/src/e.c":               "x",
		"nested/.nipa/config":       "{}",
		"nested/lib/l.txt":          "x",
		"plain/deep/p.txt":          "x",
		"plain/near-copy/.nipa/foo": "a .nipa without config is not a working copy",
	})

	src, err := newFsnotifySource(root)
	require.NoError(t, err)
	t.Cleanup(func() { _ = src.Close() })

	src.mu.Lock()
	watched := map[string]bool{}
	for dir := range src.watched {
		rel, _ := filepath.Rel(root, dir)
		watched[filepath.ToSlash(rel)] = true
	}
	src.mu.Unlock()
	require.Equal(t, map[string]bool{".": true, "plain": true, "plain/deep": true, "plain/near-copy": true}, watched)

	// Writes inside the external and the nested copy (its nipa.db included)
	// never reach the parent.
	writeWatchTree(t, root, map[string]string{
		"ext/src/e.c":          "changed",
		"nested/lib/l.txt":     "changed",
		"nested/.nipa/nipa.db": "db",
		"plain/deep/p.txt":     "changed",
	})
	require.Equal(t, "plain/deep/p.txt", recvEvent(t, src.events()))
}

// handleOnlySource is an fsnotifySource without its run loop, so a test can
// feed handle events deterministically.
func handleOnlySource(t *testing.T, root string) *fsnotifySource {
	t.Helper()
	backend, err := fsnotify.NewWatcher()
	require.NoError(t, err)
	t.Cleanup(func() { _ = backend.Close() })
	s := &fsnotifySource{root: root, bounds: boundary.Load(root), watcher: backend, eventsC: make(chan string, 64), stop: make(chan struct{}), watched: map[string]bool{}}
	require.NoError(t, s.addRecursive(root))
	return s
}

func drainEvents(s *fsnotifySource) []string {
	var out []string
	for {
		select {
		case e := <-s.eventsC:
			out = append(out, e)
		default:
			return out
		}
	}
}

func TestFsnotifySource_HandleFiltersBoundaries(t *testing.T) {
	root := t.TempDir()
	writeWatchTree(t, root, map[string]string{
		externals.FileName: "ext ../engine commit=4fz1k9q2ab\n",
		"ext/e.c":          "x",
		"late/deep/f.txt":  "x",
		"later/g.txt":      "x",
		"plain/p.txt":      "x",
	})
	s := handleOnlySource(t, root)
	abs := func(rel string) string { return filepath.Join(root, filepath.FromSlash(rel)) }
	require.True(t, s.watched[abs("late/deep")])

	// A working copy created below root after the watch started: its .nipa
	// events are dropped, and once .nipa/config exists every event inside it
	// is dropped and its watches go.
	writeWatchTree(t, root, map[string]string{"late/.nipa/config": "{}"})
	s.handle(fsnotify.Event{Name: abs("late/.nipa"), Op: fsnotify.Create})
	s.handle(fsnotify.Event{Name: abs("late/.nipa/nipa.db"), Op: fsnotify.Write})
	s.handle(fsnotify.Event{Name: abs("late/deep/f.txt"), Op: fsnotify.Write})
	s.handle(fsnotify.Event{Name: abs("ext/e.c"), Op: fsnotify.Write})
	s.handle(fsnotify.Event{Name: abs("plain/p.txt"), Op: fsnotify.Write})
	require.Equal(t, []string{"plain/p.txt"}, drainEvents(s))
	require.False(t, s.watched[abs("late")])
	require.False(t, s.watched[abs("late/deep")])

	// Declaring a path in .nipaexternals reloads the boundaries and drops the
	// watches of the newly declared folder; the file itself is parent content.
	require.True(t, s.watched[abs("later")])
	writeWatchTree(t, root, map[string]string{externals.FileName: "ext ../engine commit=4fz1k9q2ab\nlater ../other tag=v1\n"})
	s.handle(fsnotify.Event{Name: abs(externals.FileName), Op: fsnotify.Write})
	require.Equal(t, []string{externals.FileName}, drainEvents(s))
	require.False(t, s.watched[abs("later")])
	s.handle(fsnotify.Event{Name: abs("later/g.txt"), Op: fsnotify.Write})
	require.Empty(t, drainEvents(s))
}

func TestFsnotifySource_UndeclaredExternalIsWatchedAgain(t *testing.T) {
	root := t.TempDir()
	writeWatchTree(t, root, map[string]string{
		externals.FileName:   "ext ../engine commit=4fz1k9q2ab\nother ../o tag=v1\n",
		"ext/deep/e.c":       "x",
		"other/.nipa/config": "{}",
		"other/o.txt":        "x",
	})
	s := handleOnlySource(t, root)
	abs := func(rel string) string { return filepath.Join(root, filepath.FromSlash(rel)) }
	require.False(t, s.watched[abs("ext")])
	require.False(t, s.watched[abs("other")])
	s.handle(fsnotify.Event{Name: abs("ext/deep/e.c"), Op: fsnotify.Write})
	require.Empty(t, drainEvents(s))

	// Removing both declarations: ext is plain parent content again and is
	// walked back into the watch; other still holds a nested working copy
	// and stays out.
	writeWatchTree(t, root, map[string]string{externals.FileName: ""})
	s.handle(fsnotify.Event{Name: abs(externals.FileName), Op: fsnotify.Write})
	require.Equal(t, []string{externals.FileName}, drainEvents(s))
	require.True(t, s.watched[abs("ext")])
	require.True(t, s.watched[abs("ext/deep")])
	require.False(t, s.watched[abs("other")])
	s.handle(fsnotify.Event{Name: abs("ext/deep/e.c"), Op: fsnotify.Write})
	s.handle(fsnotify.Event{Name: abs("other/o.txt"), Op: fsnotify.Write})
	require.Equal(t, []string{"ext/deep/e.c"}, drainEvents(s))

	// A file that stops parsing declares nothing either.
	writeWatchTree(t, root, map[string]string{externals.FileName: "ext ../engine commit=4fz1k9q2ab\n"})
	s.handle(fsnotify.Event{Name: abs(externals.FileName), Op: fsnotify.Write})
	_ = drainEvents(s)
	require.False(t, s.watched[abs("ext")])
	writeWatchTree(t, root, map[string]string{externals.FileName: "not a valid line at all ==\n"})
	s.handle(fsnotify.Event{Name: abs(externals.FileName), Op: fsnotify.Write})
	_ = drainEvents(s)
	require.Error(t, s.bounds.Warning())
	require.True(t, s.watched[abs("ext/deep")])
}

func TestFsnotifySource_UndeclaredExternalWritesArriveAgain(t *testing.T) {
	root := t.TempDir()
	writeWatchTree(t, root, map[string]string{
		externals.FileName: "ext ../engine commit=4fz1k9q2ab\n",
		"ext/e.c":          "x",
	})
	src, err := newFsnotifySource(root)
	require.NoError(t, err)
	t.Cleanup(func() { _ = src.Close() })

	require.NoError(t, os.Remove(filepath.Join(root, externals.FileName)))
	require.Equal(t, externals.FileName, recvEvent(t, src.events()))
	writeWatchTree(t, root, map[string]string{"ext/e.c": "changed"})
	require.Equal(t, "ext/e.c", recvEvent(t, src.events()))
}
