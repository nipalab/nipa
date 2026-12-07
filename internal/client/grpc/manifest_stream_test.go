package grpc

import (
	"context"
	"encoding/hex"
	"errors"
	"testing"

	"github.com/stretchr/testify/require"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"

	"github.com/nipalab/nipa/internal/client/domain"
	serverDomain "github.com/nipalab/nipa/internal/domain"
	pb "github.com/nipalab/nipa/internal/grpc/pb"
)

// recordingSink collects what StreamTreeManifestTo delivers, rebuilding the
// tree so it can be compared with the assembled one.
type recordingSink struct {
	restarts int
	order    []string
	root     *serverDomain.TreeNode
	dirs     map[string]*serverDomain.TreeNode
	failOn   string
}

func (s *recordingSink) Restart() error {
	s.restarts++
	s.order, s.root, s.dirs = nil, nil, map[string]*serverDomain.TreeNode{}
	return nil
}

func (s *recordingSink) Dir(path string, hash serverDomain.Hash) error {
	if s.failOn != "" && path == s.failOn {
		return errors.New("sink full")
	}
	s.order = append(s.order, "D "+path)
	node := &serverDomain.TreeNode{Hash: hash, TreeChildren: []*serverDomain.TreeNode{}, FileChildren: []*serverDomain.File{}}
	if path == "" {
		node.Name = "root"
		s.root = node
	} else {
		parent, name := "", path
		if i := lastSlash(path); i >= 0 {
			parent, name = path[:i], path[i+1:]
		}
		node.Name = name
		s.dirs[parent].TreeChildren = append(s.dirs[parent].TreeChildren, node)
	}
	s.dirs[path] = node
	return nil
}

func (s *recordingSink) File(path string, f *serverDomain.File) error {
	s.order = append(s.order, "F "+path)
	parent := ""
	if i := lastSlash(path); i >= 0 {
		parent = path[:i]
	}
	s.dirs[parent].FileChildren = append(s.dirs[parent].FileChildren, f)
	return nil
}

func lastSlash(p string) int {
	for i := len(p) - 1; i >= 0; i-- {
		if p[i] == '/' {
			return i
		}
	}
	return -1
}

func TestClient_StreamTreeManifestTo_DeliversWhatTheTreeHolds(t *testing.T) {
	entries := []*pb.TreeManifestEntry{
		dirEntry(0, "root"),
		fileEntry("readme"),
		sizedFileEntry("sized.bin", []int64{4, 5}, h32(7), h32(8)),
		dirEntry(1, "a"),
		sizedFileEntry("x", []int64{3}, h32(1)),
		chunksEntry([]int64{5}, h32(2)),
		dirEntry(2, "deep"),
		dirEntry(3, "deeper"),
		fileEntry("y", h32(3)),
		dirEntry(1, "b"),
		sizedFileEntry("z", []int64{3}, h32(4)),
		chunksEntry(nil, h32(5)),
	}
	fs := &fakeServer{rawManifestParts: []*pb.TreeManifestPart{
		{Branch: "main", View: []byte("view-1"), Entries: entries[:4]},
		{Entries: entries[4:]},
	}}
	c := connectedClient(t, fs, &stubSession{accessToken: "tok"})
	sink := &recordingSink{}
	view, err := c.StreamTreeManifestTo(context.Background(), "org", "project", ManifestTarget{CommitID: "c1"}, []string{"a"}, sink)
	require.NoError(t, err)
	require.Equal(t, []byte("view-1"), view)
	require.Equal(t, 1, sink.restarts)
	require.Equal(t, "c1", fs.lastManifestReq.GetCommitId())
	require.True(t, fs.lastManifestReq.GetRecursive())
	require.Equal(t, []string{"a"}, fs.lastManifestReq.GetPaths())
	require.Nil(t, fs.lastManifestReq.BaseCommitId, "a full manifest names no base")
	require.Equal(t, []string{
		"D ", "F readme", "F sized.bin", "D a", "F a/x", "D a/deep", "D a/deep/deeper", "F a/deep/deeper/y", "D b", "F b/z",
	}, sink.order)

	want, err := assembleTree(entries)
	require.NoError(t, err)
	require.Equal(t, want, sink.root, "the entries delivered build the tree the assembler builds")
}

func TestClient_StreamTreeManifestTo_Branch(t *testing.T) {
	fs := &fakeServer{treeManifest: &pb.TreeManifest{Path: "root", TreeHash: hex.EncodeToString(h32(9))}}
	c := connectedClient(t, fs, &stubSession{accessToken: "tok"})
	sink := &recordingSink{}
	view, err := c.StreamTreeManifestTo(context.Background(), "org", "project", ManifestTarget{Branch: "dev"}, nil, sink)
	require.NoError(t, err)
	require.Nil(t, view)
	require.Equal(t, "dev", fs.lastBranch)
	require.Nil(t, fs.lastManifestReq.CommitId)
	require.Equal(t, []string{"D "}, sink.order)

	empty := &recordingSink{}
	fs.treeManifest = nil
	_, err = c.StreamTreeManifestTo(context.Background(), "org", "project", ManifestTarget{Branch: "dev"}, nil, empty)
	require.NoError(t, err)
	require.Empty(t, empty.order, "a branch without a tree delivers nothing")
}

func TestClient_StreamTreeManifestTo_RestartsOnARetry(t *testing.T) {
	fs := &fakeServer{
		manifestErrs: []error{status.Error(codes.Unauthenticated, "expired")},
		treeManifest: &pb.TreeManifest{Path: "root", TreeHash: hex.EncodeToString(h32(9)), Files: []*pb.FileNode{{Path: "a"}}},
	}
	c := connectedClient(t, fs, &stubSession{accessToken: "old", refreshToken: "new"})
	sink := &recordingSink{}
	_, err := c.StreamTreeManifestTo(context.Background(), "org", "project", ManifestTarget{CommitID: "c"}, nil, sink)
	require.NoError(t, err)
	require.Equal(t, 2, sink.restarts, "the retried stream starts the sink over")
	require.Equal(t, []string{"D ", "F a"}, sink.order)
}

func TestClient_StreamTreeManifestTo_Refusals(t *testing.T) {
	ctx := context.Background()
	stream := func(parts ...*pb.TreeManifestPart) error {
		c := connectedClient(t, &fakeServer{rawManifestParts: parts}, &stubSession{accessToken: "tok"})
		_, err := c.StreamTreeManifestTo(ctx, "org", "project", ManifestTarget{CommitID: "c"}, nil, &recordingSink{})
		return err
	}
	part := func(entries ...*pb.TreeManifestEntry) *pb.TreeManifestPart {
		return &pb.TreeManifestPart{Entries: entries}
	}
	require.ErrorContains(t, stream(&pb.TreeManifestPart{Delta: true, Entries: []*pb.TreeManifestEntry{dirEntry(0, "root")}}), "a delta nobody asked for")
	require.ErrorContains(t, stream(part(fileEntry("orphan"))), "file \"orphan\" before any directory")
	require.ErrorContains(t, stream(part(dirEntry(0, "root"), chunksEntry(nil, h32(1)))), "chunks before any file")
	require.ErrorContains(t, stream(part(dirEntry(0, "root"), dirEntry(2, "skip"))), "at depth 2")
	require.ErrorContains(t, stream(part(dirEntry(0, "root"), dirEntry(0, "again"))), "at depth 0")
	require.ErrorContains(t, stream(part(dirEntry(0, "root"), fileEntry("x", []byte{1, 2}))), "hash has 2 bytes")
	require.ErrorContains(t, stream(part(&pb.TreeManifestEntry{Entry: &pb.TreeManifestEntry_Dir{Dir: &pb.TreeManifestDir{Name: "root"}}})), "hash has 0 bytes")
	require.ErrorContains(t, stream(part(&pb.TreeManifestEntry{})), "empty entry")
	err := stream(part(dirEntry(0, "root"), dirEntry(1, "d"), dirEntry(2, "e"), fileEntry("..")))
	var domErr *domain.Error
	require.ErrorAs(t, err, &domErr)
	require.Contains(t, domErr.Message, `unsafe path "d/e/.."`)
	require.ErrorContains(t, stream(part(dirEntry(0, "root"), dirEntry(1, ".nipa"))), `unsafe path ".nipa"`)

	// What the sink refuses stops the stream with the sink's error.
	c := connectedClient(t, &fakeServer{rawManifestParts: []*pb.TreeManifestPart{part(dirEntry(0, "root"), dirEntry(1, "a"))}}, &stubSession{accessToken: "tok"})
	_, err = c.StreamTreeManifestTo(ctx, "org", "project", ManifestTarget{CommitID: "c"}, nil, &recordingSink{failOn: "a"})
	require.EqualError(t, err, "sink full")

	// Transport errors are domain errors, and a server without the RPC says so.
	notFound := connectedClient(t, &fakeServer{treeManifestErr: status.Error(codes.NotFound, "no such commit")}, &stubSession{accessToken: "tok"})
	_, err = notFound.StreamTreeManifestTo(ctx, "org", "project", ManifestTarget{Branch: "x"}, nil, &recordingSink{})
	require.ErrorAs(t, err, &domErr)
	require.Equal(t, 404, domErr.Code)
	legacy := connectedClient(t, &legacyPushServer{}, &stubSession{accessToken: "tok"})
	_, err = legacy.StreamTreeManifestTo(ctx, "org", "project", ManifestTarget{Branch: "x"}, nil, &recordingSink{})
	require.ErrorContains(t, err, "does not support streamed tree manifests")
	notConnected := NewClient(NewTransport(), &stubSession{accessToken: "tok"})
	_, err = notConnected.StreamTreeManifestTo(ctx, "org", "project", ManifestTarget{Branch: "x"}, nil, &recordingSink{})
	require.ErrorContains(t, err, "not connected")
}
