package daemon

import (
	"context"
	"fmt"
	"log/slog"

	clientDomain "github.com/nipalab/nipa/internal/client/domain"
	"github.com/nipalab/nipa/internal/client/grpc/daemonpb"
	serverDomain "github.com/nipalab/nipa/internal/domain"
	"github.com/nipalab/nipa/internal/grpc/pb"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
)

// ProxyConn is the per-repo server connection the proxy surface forwards to.
// It is the daemon's own client transport with the repo's host binding.
type ProxyConn interface {
	Connect(ctx context.Context, host string) error
	ServiceClient() (pb.NipaServiceClient, error)
	Close() error
}

// withProxy resolves a watched repo, binds the repo's proxy connection to its
// server host and hands the caller the raw typed client plus the project
// context derived from .nipa/config. Proxy requests carry the wrapped server
// message; any context the caller set is overwritten with the clone's.
// withMutation is withProxy for calls that change server state the activity
// poll reports, so a successful one refreshes the repo's activity.
func (s *Server) withMutation(ctx context.Context, root string, fn func(pb.NipaServiceClient, *pb.ProjectContext) error) error {
	if err := s.withProxy(ctx, root, fn); err != nil {
		return err
	}
	if rp, unref, err := s.repos.ref(root); err == nil {
		rp.changes.publish(nil)
		unref()
	}
	return nil
}

func (s *Server) withProxy(ctx context.Context, root string, fn func(pb.NipaServiceClient, *pb.ProjectContext) error) error {
	return s.withProxyConn(ctx, root, func(_ ProxyConn, client pb.NipaServiceClient, project *pb.ProjectContext) error {
		return fn(client, project)
	})
}

func (s *Server) withProxyConn(ctx context.Context, root string, fn func(ProxyConn, pb.NipaServiceClient, *pb.ProjectContext) error) error {
	rp, unref, err := s.repos.ref(root)
	if err != nil {
		return err
	}
	defer unref()
	if rp.proxy == nil {
		return status.Error(codes.FailedPrecondition, "proxy is not configured")
	}
	nu, err := clientDomain.ParseNipaUrl(rp.config().Url)
	if err != nil {
		return err
	}
	if err := rp.proxy.Connect(ctx, nu.Origin); err != nil {
		return err
	}
	client, err := rp.proxy.ServiceClient()
	if err != nil {
		return err
	}
	return fn(rp.proxy, client, &pb.ProjectContext{Org: nu.Org, Project: nu.Project})
}

// manifestStreamer is the optional ProxyConn method that reads manifests
// through StreamTreeManifest, so they are not bound by the gRPC message size.
type manifestStreamer interface {
	StreamTreeManifest(ctx context.Context, req *pb.GetTreeManifestRequest) (*pb.GetTreeManifestResponse, *pb.CommitDetail, error)
}

// ProxyBranchList lists the branches of the repo's project.
func (s *Server) ProxyBranchList(ctx context.Context, req *daemonpb.ProxyBranchListRequest) (*daemonpb.ProxyBranchListResponse, error) {
	var res *pb.GetListBranchResponse
	err := s.withProxy(ctx, req.GetRoot(), func(client pb.NipaServiceClient, project *pb.ProjectContext) error {
		request := req.GetRequest()
		if request == nil {
			request = &pb.GetListBranchRequest{}
		}
		request.Context = project
		var err error
		res, err = client.GetListBranch(ctx, request)
		return err
	})
	if err != nil {
		return nil, toStatusError(err)
	}
	return &daemonpb.ProxyBranchListResponse{Response: res}, nil
}

// ProxyBranchCreate creates a branch, optionally forked from a commit.
func (s *Server) ProxyBranchCreate(ctx context.Context, req *daemonpb.ProxyBranchCreateRequest) (*daemonpb.ProxyBranchCreateResponse, error) {
	var res *pb.CreateBranchResponse
	err := s.withProxy(ctx, req.GetRoot(), func(client pb.NipaServiceClient, project *pb.ProjectContext) error {
		request := req.GetRequest()
		if request == nil {
			request = &pb.CreateBranchRequest{}
		}
		request.Context = project
		var err error
		res, err = client.CreateBranch(ctx, request)
		return err
	})
	if err != nil {
		return nil, toStatusError(err)
	}
	return &daemonpb.ProxyBranchCreateResponse{Response: res}, nil
}

// ProxyBranchDelete deletes a branch.
func (s *Server) ProxyBranchDelete(ctx context.Context, req *daemonpb.ProxyBranchDeleteRequest) (*daemonpb.ProxyBranchDeleteResponse, error) {
	var res *pb.DeleteBranchResponse
	err := s.withProxy(ctx, req.GetRoot(), func(client pb.NipaServiceClient, project *pb.ProjectContext) error {
		request := req.GetRequest()
		if request == nil {
			request = &pb.DeleteBranchRequest{}
		}
		request.Context = project
		var err error
		res, err = client.DeleteBranch(ctx, request)
		return err
	})
	if err != nil {
		return nil, toStatusError(err)
	}
	return &daemonpb.ProxyBranchDeleteResponse{Response: res}, nil
}

// ProxyTreeManifest returns a branch tree manifest.
func (s *Server) ProxyTreeManifest(ctx context.Context, req *daemonpb.ProxyTreeManifestRequest) (*daemonpb.ProxyTreeManifestResponse, error) {
	var res *pb.GetTreeManifestResponse
	err := s.withProxyConn(ctx, req.GetRoot(), func(conn ProxyConn, client pb.NipaServiceClient, project *pb.ProjectContext) error {
		request := req.GetRequest()
		if request == nil {
			request = &pb.GetTreeManifestRequest{}
		}
		request.Context = project
		var err error
		if streamer, ok := conn.(manifestStreamer); ok {
			res, _, err = streamer.StreamTreeManifest(ctx, request)
			return err
		}
		res, err = client.GetTreeManifest(ctx, request)
		return err
	})
	if err != nil {
		return nil, toStatusError(err)
	}
	return &daemonpb.ProxyTreeManifestResponse{Response: res}, nil
}

// defaultProxyCommitLogLimit is the page a ProxyCommitLog caller gets when it
// passes no limit, the same as `nipa log` without -n. Callers page further by
// passing the last commit's first parent as start_commit_id.
const defaultProxyCommitLogLimit = 100

// ProxyCommitLog returns one page of the commit log of a branch.
func (s *Server) ProxyCommitLog(ctx context.Context, req *daemonpb.ProxyCommitLogRequest) (*daemonpb.ProxyCommitLogResponse, error) {
	var res *pb.GetCommitLogResponse
	err := s.withProxy(ctx, req.GetRoot(), func(client pb.NipaServiceClient, project *pb.ProjectContext) error {
		request := req.GetRequest()
		if request == nil {
			request = &pb.GetCommitLogRequest{}
		}
		request.Context = project
		if request.GetLimit() <= 0 {
			request.Limit = defaultProxyCommitLogLimit
		}
		var err error
		res, err = client.GetCommitLog(ctx, request)
		return err
	})
	if err != nil {
		return nil, toStatusError(err)
	}
	return &daemonpb.ProxyCommitLogResponse{Response: res}, nil
}

// ProxyCommitGet returns one commit plus its recursive tree manifest.
func (s *Server) ProxyCommitGet(ctx context.Context, req *daemonpb.ProxyCommitGetRequest) (*daemonpb.ProxyCommitGetResponse, error) {
	var res *pb.GetCommitResponse
	err := s.withProxyConn(ctx, req.GetRoot(), func(conn ProxyConn, client pb.NipaServiceClient, project *pb.ProjectContext) error {
		request := req.GetRequest()
		if request == nil {
			request = &pb.GetCommitRequest{}
		}
		request.Context = project
		if streamer, ok := conn.(manifestStreamer); ok {
			commitID := request.GetCommitId()
			manifest, commit, err := streamer.StreamTreeManifest(ctx, &pb.GetTreeManifestRequest{Context: project, CommitId: &commitID, Recursive: true})
			if err != nil {
				return err
			}
			res = &pb.GetCommitResponse{Commit: commit, RootTree: manifest.GetRootTree()}
			return nil
		}
		var err error
		res, err = client.GetCommit(ctx, request)
		return err
	})
	if err != nil {
		return nil, toStatusError(err)
	}
	return &daemonpb.ProxyCommitGetResponse{Response: res}, nil
}

// ProxyCommitWalk walks commits newest-first, both parents, stop-exclusive.
func (s *Server) ProxyCommitWalk(ctx context.Context, req *daemonpb.ProxyCommitWalkRequest) (*daemonpb.ProxyCommitWalkResponse, error) {
	var res *pb.WalkCommitsResponse
	err := s.withProxy(ctx, req.GetRoot(), func(client pb.NipaServiceClient, project *pb.ProjectContext) error {
		request := req.GetRequest()
		if request == nil {
			request = &pb.WalkCommitsRequest{}
		}
		request.Context = project
		var err error
		res, err = client.WalkCommits(ctx, request)
		return err
	})
	if err != nil {
		return nil, toStatusError(err)
	}
	return &daemonpb.ProxyCommitWalkResponse{Response: res}, nil
}

// ProxyMergeBase returns the merge base of two branch and/or commit refs.
func (s *Server) ProxyMergeBase(ctx context.Context, req *daemonpb.ProxyMergeBaseRequest) (*daemonpb.ProxyMergeBaseResponse, error) {
	var res *pb.GetMergeBaseResponse
	err := s.withProxy(ctx, req.GetRoot(), func(client pb.NipaServiceClient, project *pb.ProjectContext) error {
		request := req.GetRequest()
		if request == nil {
			request = &pb.GetMergeBaseRequest{}
		}
		request.Context = project
		var err error
		res, err = client.GetMergeBase(ctx, request)
		return err
	})
	if err != nil {
		return nil, toStatusError(err)
	}
	return &daemonpb.ProxyMergeBaseResponse{Response: res}, nil
}

// ProxyLockFile acquires a binary file lock (branch empty = mainline lock).
func (s *Server) ProxyLockFile(ctx context.Context, req *daemonpb.ProxyLockFileRequest) (*daemonpb.ProxyLockFileResponse, error) {
	var res *pb.LockFileResponse
	err := s.withMutation(ctx, req.GetRoot(), func(client pb.NipaServiceClient, project *pb.ProjectContext) error {
		request := req.GetRequest()
		if request == nil {
			request = &pb.LockFileRequest{}
		}
		request.Context = project
		request.Path = lockRequestPath(req.GetRoot(), request.GetPath())
		var err error
		res, err = client.LockFile(ctx, request)
		return err
	})
	if err != nil {
		return nil, toStatusError(err)
	}
	path := res.GetLock().GetPath()
	if path == "" {
		path = req.GetRequest().GetPath()
	}
	out := &daemonpb.ProxyLockFileResponse{Response: res}
	if err := s.withPins(ctx, req.GetRoot(), func(rp *repo) error { return rp.pins.Pin(ctx, rp.root, path) }); err != nil {
		// path is the lock's server path; the warning names the working copy's.
		out.Warning = fmt.Sprintf("locked, but the old version of %s was not kept locally: %v", clientDomain.WorkingRootOf(req.GetRoot()).DiskOrServer(path), err)
	}
	return out, nil
}

// ProxyUnlockFile releases a file lock.
func (s *Server) ProxyUnlockFile(ctx context.Context, req *daemonpb.ProxyUnlockFileRequest) (*daemonpb.ProxyUnlockFileResponse, error) {
	var res *pb.UnlockFileResponse
	// The path is mapped once, with the clone open: the request is updated in
	// place, so mapping it again for the unpin would add the root twice.
	var path string
	err := s.withMutation(ctx, req.GetRoot(), func(client pb.NipaServiceClient, project *pb.ProjectContext) error {
		request := req.GetRequest()
		if request == nil {
			request = &pb.UnlockFileRequest{}
		}
		request.Context = project
		path = lockRequestPath(req.GetRoot(), request.GetPath())
		request.Path = path
		var err error
		res, err = client.UnlockFile(ctx, request)
		return err
	})
	if err != nil {
		return nil, toStatusError(err)
	}
	if err := s.withPins(ctx, req.GetRoot(), func(rp *repo) error { return rp.pins.Unpin(ctx, rp.root, path) }); err != nil {
		slog.Warn("daemon unpin failed", "root", req.GetRoot(), "path", path, "error", err)
	}
	return &daemonpb.ProxyUnlockFileResponse{Response: res}, nil
}

// lockRequestPath maps a lock path the GUI gives (relative to the working
// copy, like every path of Status) to the server path locks are kept by: in a
// re-rooted clone (nipa clone --root) the root is added; otherwise the path
// goes through as given.
func lockRequestPath(root, p string) string {
	wr := clientDomain.WorkingRootOf(root)
	if wr.IsIdentity() || p == "" {
		return p
	}
	n, err := serverDomain.NormalizePathPrefix(p)
	if err != nil {
		return p
	}
	return wr.ToServer(n)
}

func (s *Server) withPins(ctx context.Context, root string, fn func(*repo) error) error {
	return s.repos.withRepo(ctx, root, true, func(rp *repo) error {
		if rp.pins == nil {
			return nil
		}
		return fn(rp)
	})
}

// ProxyLockRequestRelease asks the holder of a lock to release it.
func (s *Server) ProxyLockRequestRelease(ctx context.Context, req *daemonpb.ProxyLockRequestReleaseRequest) (*daemonpb.ProxyLockRequestReleaseResponse, error) {
	var res *pb.RequestFileLockReleaseResponse
	err := s.withProxy(ctx, req.GetRoot(), func(client pb.NipaServiceClient, project *pb.ProjectContext) error {
		request := req.GetRequest()
		if request == nil {
			request = &pb.RequestFileLockReleaseRequest{}
		}
		request.Context = project
		var err error
		res, err = client.RequestFileLockRelease(ctx, request)
		return err
	})
	if err != nil {
		return nil, toStatusError(err)
	}
	return &daemonpb.ProxyLockRequestReleaseResponse{Response: res}, nil
}

// ProxyListFileLocks lists the locks visible in the project.
func (s *Server) ProxyListFileLocks(ctx context.Context, req *daemonpb.ProxyListFileLocksRequest) (*daemonpb.ProxyListFileLocksResponse, error) {
	var res *pb.ListFileLocksResponse
	err := s.withProxy(ctx, req.GetRoot(), func(client pb.NipaServiceClient, project *pb.ProjectContext) error {
		request := req.GetRequest()
		if request == nil {
			request = &pb.ListFileLocksRequest{}
		}
		request.Context = project
		var err error
		res, err = client.ListFileLocks(ctx, request)
		return err
	})
	if err != nil {
		return nil, toStatusError(err)
	}
	return &daemonpb.ProxyListFileLocksResponse{Response: res}, nil
}
