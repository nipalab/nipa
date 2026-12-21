package service

import (
	"context"
	"fmt"
	"strconv"
	"strings"
	"time"

	"google.golang.org/protobuf/types/known/timestamppb"

	"github.com/nipalab/nipa/internal/client/grpc/daemonpb"
	"github.com/nipalab/nipa/internal/grpc/pb"
)

// remoteVersionPage is how many tags or commits one picker page lists.
const remoteVersionPage = 50

// RemoteTagsPage is one page of a project's release tags on a server, newest
// first. Next is the opaque cursor of the following page, empty on the last.
type RemoteTagsPage struct {
	Tags []Tag  `json:"tags"`
	Next string `json:"next"`
}

// RemoteTags lists a project's release tags on any server the daemon holds a
// session for (an external's project), one page at a time: after is the Next
// of the previous page, empty for the first.
func (s *Service) RemoteTags(ctx context.Context, server, org, project, after string) (*RemoteTagsPage, error) {
	req := &pb.ListTagsRequest{Context: &pb.ProjectContext{Org: org, Project: project}, Limit: remoteVersionPage + 1}
	if after != "" {
		at, id, err := parseTagCursor(after)
		if err != nil {
			return nil, err
		}
		req.LastCreatedAt, req.LastId = timestamppb.New(at), &id
	}
	client, err := s.daemon(ctx)
	if err != nil {
		return nil, err
	}
	res, err := client.RemoteTags(ctx, &daemonpb.RemoteTagsRequest{Server: server, Request: req})
	if err != nil {
		return nil, s.daemonCall(err)
	}
	list := res.GetResponse().GetTags()
	page := &RemoteTagsPage{Tags: make([]Tag, 0, min(len(list), remoteVersionPage))}
	for i, t := range list {
		if i == remoteVersionPage {
			last := list[i-1]
			page.Next = tagCursor(last.GetCreatedAt().AsTime(), last.GetId())
			break
		}
		page.Tags = append(page.Tags, toTag(t))
	}
	return page, nil
}

// tagCursor keeps the exact creation time (nanoseconds) of the last tag of a
// page, so the server's keyset (created_at, id) resumes right after it.
func tagCursor(at time.Time, id string) string {
	return strconv.FormatInt(at.UnixNano(), 10) + ":" + id
}

func parseTagCursor(cursor string) (time.Time, string, error) {
	nanos, id, ok := strings.Cut(cursor, ":")
	n, err := strconv.ParseInt(nanos, 10, 64)
	if !ok || err != nil || id == "" {
		return time.Time{}, "", fmt.Errorf("invalid tag cursor %q", cursor)
	}
	return time.Unix(0, n).UTC(), id, nil
}

// RemoteCommits lists a branch's commits (the default branch when empty) on
// any server the daemon holds a session for, newest first, one page at a
// time from start (the Next of the previous page; empty: the branch head).
func (s *Service) RemoteCommits(ctx context.Context, server, org, project, branch, start string) (*HistoryPage, error) {
	req := &pb.GetCommitLogRequest{Context: &pb.ProjectContext{Org: org, Project: project}, Branch: branch, Limit: remoteVersionPage + 1}
	if start != "" {
		req.StartCommitId = &start
	}
	client, err := s.daemon(ctx)
	if err != nil {
		return nil, err
	}
	res, err := client.RemoteCommits(ctx, &daemonpb.RemoteCommitsRequest{Server: server, Request: req})
	if err != nil {
		return nil, s.daemonCall(err)
	}
	entries := res.GetResponse().GetCommits()
	page := &HistoryPage{Commits: make([]Commit, 0, min(len(entries), remoteVersionPage))}
	for i, e := range entries {
		if i == remoteVersionPage {
			page.Next = e.GetCommitId()
			break
		}
		page.Commits = append(page.Commits, toCommit(e))
	}
	return page, nil
}
