package usecase

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"sort"
	"time"

	"github.com/nipalab/nipa/internal/domain"
	"github.com/nipalab/nipa/internal/snow"
	"github.com/nipalab/nipa/internal/webhook"
)

// hookPushFileLimit caps how many file entries a push payload carries.
const hookPushFileLimit = 500

//go:generate go run go.uber.org/mock/mockgen -source=$GOFILE -destination=webhook_emit_mock_test.go -package=usecase
type hookActiveRepository interface {
	ListActiveByProject(ctx context.Context, projectID snow.ID) ([]*domain.Webhook, error)
}

type hookProjectLookup interface {
	Get(ctx context.Context, id snow.ID) (*domain.Project, error)
}

type hookOrgLookup interface {
	GetByID(ctx context.Context, id snow.ID) (*domain.Organization, error)
}

type hookDefaultBranchLookup interface {
	GetDefaultBranch(ctx context.Context, projectID snow.ID) (*domain.Branch, error)
}

type hookSender interface {
	Enqueue(ctx context.Context, hook domain.Webhook, event string, payload []byte) (*domain.WebhookDelivery, error)
}

// emailNotifier is the optional email fan-out seam on the emitter.
type emailNotifier interface {
	Wants(event string) bool
	Notify(ctx context.Context, event NotifyEvent) error
}

// PushEvent describes a landed push for the webhook payload.
type PushEvent struct {
	ProjectID snow.ID
	Actor     snow.ID
	Branch    *domain.Branch
	Before    *domain.Commit
	AfterID   snow.ID
	Message   string
	Files     []*domain.PushFile
	Removed   []string
	// HeadBinary marks the touched paths that already existed in the old head;
	// its value is their binary flag.
	HeadBinary map[string]bool
	// Imported marks ref moves of a Git import; their commits are never
	// linked to issues.
	Imported bool
	// Externals lists the externals the push adds, removes or re-pins; set
	// only when it changed the root .nipaexternals.
	Externals []ExternalChange
}

// HookEmitter fans events out to the project webhooks that subscribe to them.
// It resolves the payload context (org/project slugs, actor name) only when at
// least one hook matches.
type HookEmitter struct {
	hooks    hookActiveRepository
	projects hookProjectLookup
	orgs     hookOrgLookup
	branches hookDefaultBranchLookup
	users    userLookup
	sender   hookSender
	notifier emailNotifier
	issues   issueSyncSink
	now      func() time.Time
}

func NewHookEmitter(hooks hookActiveRepository, projects hookProjectLookup, orgs hookOrgLookup, branches hookDefaultBranchLookup, users userLookup, sender hookSender) *HookEmitter {
	return &HookEmitter{
		hooks:    hooks,
		projects: projects,
		orgs:     orgs,
		branches: branches,
		users:    users,
		sender:   sender,
		now:      time.Now,
	}
}

// WithNotifier enables email notifications next to webhook deliveries. A nil
// notifier leaves email unwired.
func (e *HookEmitter) WithNotifier(notifier emailNotifier) *HookEmitter {
	e.notifier = notifier
	return e
}

// WithIssueSync records issue links for pushes, branches and merge requests
// next to webhook deliveries. A nil sink leaves it off.
func (e *HookEmitter) WithIssueSync(sink issueSyncSink) *HookEmitter {
	e.issues = sink
	return e
}

// syncIssues runs before the webhook fan-out, which returns early when no
// hook matches; a failure only logs.
func (e *HookEmitter) syncIssues(ctx context.Context, ev IssueEvent) {
	if e.issues == nil || !e.issues.Wants(ev.Event) {
		return
	}
	if err := e.issues.Handle(ctx, ev); err != nil {
		slog.Warn("recording issue links failed", "event", ev.Event, "project", ev.ProjectID, "error", err)
	}
}

func (e *HookEmitter) EmitPush(ctx context.Context, event PushEvent) error {
	e.syncIssues(ctx, IssueEvent{Event: domain.WebhookEventPush, ProjectID: event.ProjectID, Actor: event.Actor, Push: &event})
	return e.emit(ctx, domain.WebhookEventPush, event.ProjectID, event.Actor, pushEventPaths(event), func(env webhook.Envelope) any {
		return webhook.PushPayload{Envelope: env, Changes: []webhook.PushChange{newPushChange(event)}}
	}, nil)
}

func (e *HookEmitter) EmitMergeRequest(ctx context.Context, event string, projectID snow.ID, mr *domain.MergeRequest, actor snow.ID) error {
	return e.emitMergeRequest(ctx, NotifyEvent{Event: event, ProjectID: projectID, MR: mr, Actor: actor})
}

// EmitMergeRequestCheck publishes a status check event and carries the check
// to the email notifier.
func (e *HookEmitter) EmitMergeRequestCheck(ctx context.Context, event string, projectID snow.ID, mr *domain.MergeRequest, check *domain.MergeRequestCheck, actor snow.ID) error {
	return e.emitMergeRequest(ctx, NotifyEvent{Event: event, ProjectID: projectID, MR: mr, Actor: actor, Check: check})
}

// EmitMergeRequestComment publishes mr.comment_created and carries the comment
// to the email notifier.
func (e *HookEmitter) EmitMergeRequestComment(ctx context.Context, projectID snow.ID, mr *domain.MergeRequest, comment NotifyComment, actor snow.ID) error {
	return e.emitMergeRequest(ctx, NotifyEvent{
		Event: domain.WebhookEventMRCommentCreated, ProjectID: projectID, MR: mr, Actor: actor, Comment: &comment,
	})
}

// EmitMergeRequestReview publishes mr.review_submitted and carries the review
// to the email notifier.
func (e *HookEmitter) EmitMergeRequestReview(ctx context.Context, projectID snow.ID, mr *domain.MergeRequest, review *domain.MergeRequestReview, actor snow.ID) error {
	return e.emitMergeRequest(ctx, NotifyEvent{
		Event: domain.WebhookEventMRReviewSubmitted, ProjectID: projectID, MR: mr, Actor: actor, Review: review,
	})
}

// emitMergeRequest takes the event as the email notifier wants it. What it
// carries beyond the merge request is not part of the webhook payload.
func (e *HookEmitter) emitMergeRequest(ctx context.Context, ev NotifyEvent) error {
	event, projectID, mr, actor := ev.Event, ev.ProjectID, ev.MR, ev.Actor
	e.syncIssues(ctx, IssueEvent{Event: event, ProjectID: projectID, Actor: actor, MR: mr})
	var notify func(context.Context, webhook.Envelope) error
	if e.notifier != nil && e.notifier.Wants(event) {
		notify = func(ctx context.Context, env webhook.Envelope) error {
			ev.Envelope = env
			return e.notifier.Notify(ctx, ev)
		}
	}
	return e.emit(ctx, event, projectID, actor, nil, func(env webhook.Envelope) any {
		return webhook.MergeRequestPayload{Envelope: env, MergeRequest: newMergeRequestInfo(mr)}
	}, notify)
}

func (e *HookEmitter) EmitBranch(ctx context.Context, event string, projectID snow.ID, branch *domain.Branch, actor snow.ID) error {
	e.syncIssues(ctx, IssueEvent{Event: event, ProjectID: projectID, Actor: actor, Branch: branch})
	return e.emit(ctx, event, projectID, actor, nil, func(env webhook.Envelope) any {
		return webhook.BranchPayload{Envelope: env, Branch: newBranchInfo(branch)}
	}, nil)
}

func (e *HookEmitter) EmitTag(ctx context.Context, event string, projectID snow.ID, tag *domain.Tag, actor snow.ID) error {
	return e.emit(ctx, event, projectID, actor, nil, func(env webhook.Envelope) any {
		return webhook.TagPayload{Envelope: env, Tag: newTagInfo(tag)}
	}, nil)
}

// lockRequestNotifier is implemented by notifiers that email lock holders.
type lockRequestNotifier interface {
	NotifyLockRequest(ctx context.Context, notice LockRequestNotice) error
}

// LockRequestNotice carries a release request to the holder's email.
type LockRequestNotice struct {
	ProjectID snow.ID
	Lock      *domain.FileLock
	Request   *domain.FileLockRequest
	Envelope  webhook.Envelope
}

// EmitLockReleaseRequested publishes lock.release_requested and emails the
// holder when email is wired.
func (e *HookEmitter) EmitLockReleaseRequested(ctx context.Context, projectID snow.ID, lock *domain.FileLock, request *domain.FileLockRequest, actor snow.ID) error {
	var notify func(context.Context, webhook.Envelope) error
	if mailer, ok := e.notifier.(lockRequestNotifier); ok && mailer != nil {
		notify = func(ctx context.Context, env webhook.Envelope) error {
			return mailer.NotifyLockRequest(ctx, LockRequestNotice{ProjectID: projectID, Lock: lock, Request: request, Envelope: env})
		}
	}
	return e.emit(ctx, domain.WebhookEventLockReleaseRequested, projectID, actor, nil, func(env webhook.Envelope) any {
		return webhook.LockPayload{Envelope: env, Lock: webhook.LockInfo{
			ID:            lock.ID.Base36(),
			Path:          lock.Path,
			Branch:        lock.Branch,
			HeldBy:        lock.HeldBy.Base36(),
			HeldByName:    lock.HeldByName,
			RequesterID:   request.RequesterID.Base36(),
			RequesterName: env.Actor.Username,
			Message:       request.Message,
		}}
	}, notify)
}

func (e *HookEmitter) emit(ctx context.Context, event string, projectID, actor snow.ID, paths []string, build func(webhook.Envelope) any, notify func(context.Context, webhook.Envelope) error) error {
	hooks, err := e.hooks.ListActiveByProject(ctx, projectID)
	if err != nil {
		return err
	}
	matching := make([]*domain.Webhook, 0, len(hooks))
	for _, hook := range hooks {
		if hookWantsEvent(hook, event, paths) {
			matching = append(matching, hook)
		}
	}
	if len(matching) == 0 && notify == nil {
		return nil
	}

	env, err := e.envelope(ctx, event, projectID, actor)
	if err != nil {
		return err
	}
	var errs []error
	for _, hook := range matching {
		env.WebhookID = hook.ID.Base36()
		payload, err := json.Marshal(build(env))
		if err != nil {
			errs = append(errs, fmt.Errorf("encode %s payload for webhook %s: %w", event, hook.ID, err))
			continue
		}
		if _, err := e.sender.Enqueue(ctx, *hook, event, payload); err != nil {
			errs = append(errs, fmt.Errorf("queue %s for webhook %s: %w", event, hook.ID, err))
		}
	}
	if notify != nil {
		if err := notify(ctx, env); err != nil {
			errs = append(errs, fmt.Errorf("notify %s: %w", event, err))
		}
	}
	return errors.Join(errs...)
}

func (e *HookEmitter) envelope(ctx context.Context, event string, projectID, actor snow.ID) (webhook.Envelope, error) {
	project, err := e.projects.Get(ctx, projectID)
	if err != nil {
		return webhook.Envelope{}, err
	}
	org, err := e.orgs.GetByID(ctx, project.OrgID)
	if err != nil {
		return webhook.Envelope{}, err
	}
	env := webhook.Envelope{
		Event:        event,
		Timestamp:    e.now().UTC(),
		Actor:        webhook.Actor{ID: actor.Base36()},
		Organization: webhook.Organization{Slug: org.Slug},
		Project:      webhook.Project{Slug: project.Slug},
	}
	if branch, err := e.branches.GetDefaultBranch(ctx, projectID); err == nil && branch != nil {
		env.Project.DefaultBranch = branch.Name
	}
	if user, err := e.users.GetByID(ctx, actor); err == nil && user != nil {
		env.Actor.Username = user.Name
	}
	return env, nil
}

func hookWantsEvent(hook *domain.Webhook, event string, paths []string) bool {
	if !hook.IsActive || !hookSubscribes(hook, event) {
		return false
	}
	if event != domain.WebhookEventPush || hook.PathPrefix == "" || len(paths) == 0 {
		return true
	}
	for _, path := range paths {
		if domain.PrefixCovers(hook.PathPrefix, path) {
			return true
		}
	}
	return false
}

func hookSubscribes(hook *domain.Webhook, event string) bool {
	for _, subscribed := range hook.Events {
		if subscribed == event {
			return true
		}
	}
	return false
}

func pushEventPaths(event PushEvent) []string {
	return touchedPushPaths(event.Files, event.Removed)
}

func newPushChange(event PushEvent) webhook.PushChange {
	change := webhook.PushChange{
		Branch:   event.Branch.Name,
		BranchID: event.Branch.ID.Base36(),
		Created:  event.Before == nil,
		After:    event.AfterID.Base36(),
		Message:  event.Message,
	}
	if event.Before != nil {
		change.Before = event.Before.ID.Base36()
	}
	files := make([]webhook.PushFile, 0, len(event.Files)+len(event.Removed))
	for _, file := range event.Files {
		operation := webhook.PushFileAdded
		binary := file.IsBinary
		if headBinary, tracked := event.HeadBinary[file.Path]; tracked {
			operation = webhook.PushFileModified
			binary = binary || headBinary
		}
		files = append(files, webhook.PushFile{
			Path:      file.Path,
			Operation: operation,
			Binary:    binary,
			SizeBytes: file.SizeBytes,
		})
	}
	for _, path := range event.Removed {
		files = append(files, webhook.PushFile{
			Path:      path,
			Operation: webhook.PushFileDeleted,
			Binary:    event.HeadBinary[path],
		})
	}
	sort.Slice(files, func(i, j int) bool { return files[i].Path < files[j].Path })
	if len(files) > hookPushFileLimit {
		files = files[:hookPushFileLimit]
		change.FilesTruncated = true
	}
	change.Files = files
	for _, x := range event.Externals {
		change.ExternalsChanged = append(change.ExternalsChanged, webhook.ExternalChange{Path: x.Path, URL: x.URL, Old: x.Old, New: x.New})
	}
	return change
}

func newMergeRequestInfo(mr *domain.MergeRequest) webhook.MergeRequestInfo {
	info := webhook.MergeRequestInfo{
		ID:           snow.ID(mr.ID).Base36(),
		Number:       mr.Number,
		Title:        mr.Title,
		Description:  mr.Description,
		State:        mr.Status,
		SourceBranch: mr.SourceBranch,
		TargetBranch: mr.TargetBranch,
		AuthorID:     mr.CreatedBy.Base36(),
		CreatedAt:    mr.CreatedAt,
		UpdatedAt:    mr.UpdatedAt,
	}
	if mr.MergeCommitID != nil {
		info.MergeCommitID = mr.MergeCommitID.Base36()
	}
	return info
}

func newBranchInfo(branch *domain.Branch) webhook.BranchInfo {
	info := webhook.BranchInfo{
		ID:      branch.ID.Base36(),
		Name:    branch.Name,
		Default: branch.IsDefault,
	}
	if branch.CommitID != nil {
		info.CommitID = branch.CommitID.Base36()
	}
	return info
}

func newTagInfo(tag *domain.Tag) webhook.TagInfo {
	return webhook.TagInfo{
		ID:        tag.ID.Base36(),
		Name:      tag.Name,
		CommitID:  tag.CommitID.Base36(),
		Message:   tag.Message,
		CreatedBy: tag.UserID.Base36(),
	}
}
