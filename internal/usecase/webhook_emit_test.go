package usecase

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
	"go.uber.org/mock/gomock"

	"github.com/nipalab/nipa/internal/domain"
	"github.com/nipalab/nipa/internal/snow"
	"github.com/nipalab/nipa/internal/webhook"
)

type hookEmitDeps struct {
	emitter  *HookEmitter
	hooks    *MockhookActiveRepository
	projects *MockhookProjectLookup
	orgs     *MockhookOrgLookup
	branches *MockhookDefaultBranchLookup
	users    *MockuserLookup
	sender   *MockhookSender
}

func newHookEmitDeps(t *testing.T) *hookEmitDeps {
	t.Helper()
	ctrl := gomock.NewController(t)
	deps := &hookEmitDeps{
		hooks:    NewMockhookActiveRepository(ctrl),
		projects: NewMockhookProjectLookup(ctrl),
		orgs:     NewMockhookOrgLookup(ctrl),
		branches: NewMockhookDefaultBranchLookup(ctrl),
		users:    NewMockuserLookup(ctrl),
		sender:   NewMockhookSender(ctrl),
	}
	deps.emitter = NewHookEmitter(deps.hooks, deps.projects, deps.orgs, deps.branches, deps.users, deps.sender)
	deps.emitter.now = func() time.Time { return time.Date(2026, 9, 27, 12, 0, 0, 0, time.UTC) }
	return deps
}

func (d *hookEmitDeps) expectPayloadContext(projectID snow.ID) {
	d.projects.EXPECT().Get(gomock.Any(), projectID).
		Return(&domain.Project{ID: projectID, OrgID: 3, Slug: "game"}, nil)
	d.orgs.EXPECT().GetByID(gomock.Any(), snow.ID(3)).
		Return(&domain.Organization{ID: 3, Slug: "acme"}, nil)
	d.branches.EXPECT().GetDefaultBranch(gomock.Any(), projectID).
		Return(&domain.Branch{ID: 2, ProjectID: projectID, Name: "main", IsDefault: true}, nil)
	d.users.EXPECT().GetByID(gomock.Any(), snow.ID(7)).
		Return(&domain.User{ID: 7, Name: "alice"}, nil)
}

func testHook(id int64, events []string, prefix string) *domain.Webhook {
	return &domain.Webhook{
		ID: snow.ID(id), ProjectID: 1, Name: "hook", URL: "https://example.com/hook",
		Secret: "s", Events: events, PathPrefix: prefix, IsActive: true,
	}
}

func samplePushEvent() PushEvent {
	return PushEvent{
		ProjectID: 1,
		Actor:     7,
		Branch:    &domain.Branch{ID: 5, ProjectID: 1, Name: "main"},
		Before:    &domain.Commit{ID: snow.ID(9)},
		AfterID:   11,
		Message:   "msg",
		Files: []*domain.PushFile{
			{Path: "assets/new.bin", SizeBytes: 10, IsBinary: true},
			{Path: "assets/old.bin", SizeBytes: 20, IsBinary: true},
			{Path: "docs/note.md", SizeBytes: 30},
		},
		Removed:    []string{"docs/old.md"},
		HeadBinary: map[string]bool{"assets/old.bin": true, "docs/note.md": false},
	}
}

func TestHookEmitter_EmitPush(t *testing.T) {
	deps := newHookEmitDeps(t)
	hook := testHook(1001, []string{domain.WebhookEventPush}, "")
	deps.hooks.EXPECT().ListActiveByProject(gomock.Any(), snow.ID(1)).Return([]*domain.Webhook{hook}, nil)
	deps.expectPayloadContext(snow.ID(1))

	var captured webhook.PushPayload
	deps.sender.EXPECT().Enqueue(gomock.Any(), gomock.Any(), domain.WebhookEventPush, gomock.Any()).
		DoAndReturn(func(_ context.Context, delivered domain.Webhook, event string, payload []byte) (*domain.WebhookDelivery, error) {
			require.Equal(t, hook.ID, delivered.ID)
			require.Equal(t, domain.WebhookEventPush, event)
			require.NoError(t, json.Unmarshal(payload, &captured))
			return &domain.WebhookDelivery{ID: snow.ID(5001)}, nil
		})

	require.NoError(t, deps.emitter.EmitPush(context.Background(), samplePushEvent()))

	require.Equal(t, domain.WebhookEventPush, captured.Event)
	require.Equal(t, hook.ID.Base36(), captured.WebhookID)
	require.Equal(t, time.Date(2026, 9, 27, 12, 0, 0, 0, time.UTC), captured.Timestamp)
	require.Equal(t, "acme", captured.Organization.Slug)
	require.Equal(t, "game", captured.Project.Slug)
	require.Equal(t, "main", captured.Project.DefaultBranch)
	require.Equal(t, snow.ID(7).Base36(), captured.Actor.ID)
	require.Equal(t, "alice", captured.Actor.Username)

	require.Len(t, captured.Changes, 1)
	change := captured.Changes[0]
	require.Equal(t, "main", change.Branch)
	require.Equal(t, snow.ID(5).Base36(), change.BranchID)
	require.False(t, change.Created)
	require.False(t, change.Deleted)
	require.False(t, change.Forced)
	require.Equal(t, snow.ID(9).Base36(), change.Before)
	require.Equal(t, snow.ID(11).Base36(), change.After)
	require.Equal(t, "msg", change.Message)
	require.False(t, change.FilesTruncated)
	require.Equal(t, []webhook.PushFile{
		{Path: "assets/new.bin", Operation: webhook.PushFileAdded, Binary: true, SizeBytes: 10},
		{Path: "assets/old.bin", Operation: webhook.PushFileModified, Binary: true, SizeBytes: 20},
		{Path: "docs/note.md", Operation: webhook.PushFileModified, Binary: false, SizeBytes: 30},
		{Path: "docs/old.md", Operation: webhook.PushFileDeleted, Binary: false},
	}, change.Files)
}

func TestHookEmitter_EmitPushOffEmptyBranch(t *testing.T) {
	deps := newHookEmitDeps(t)
	hook := testHook(1001, []string{domain.WebhookEventPush}, "")
	deps.hooks.EXPECT().ListActiveByProject(gomock.Any(), snow.ID(1)).Return([]*domain.Webhook{hook}, nil)
	deps.expectPayloadContext(snow.ID(1))

	var captured webhook.PushPayload
	deps.sender.EXPECT().Enqueue(gomock.Any(), gomock.Any(), domain.WebhookEventPush, gomock.Any()).
		DoAndReturn(func(_ context.Context, _ domain.Webhook, _ string, payload []byte) (*domain.WebhookDelivery, error) {
			require.NoError(t, json.Unmarshal(payload, &captured))
			return &domain.WebhookDelivery{}, nil
		})

	event := samplePushEvent()
	event.Before = nil
	event.HeadBinary = nil
	require.NoError(t, deps.emitter.EmitPush(context.Background(), event))

	change := captured.Changes[0]
	require.True(t, change.Created, "the first push to an empty branch marks it created")
	require.Empty(t, change.Before)
	require.Equal(t, webhook.PushFileAdded, change.Files[0].Operation)
}

func TestHookEmitter_SkipsUnsubscribedEvents(t *testing.T) {
	deps := newHookEmitDeps(t)
	hook := testHook(1001, []string{domain.WebhookEventMRCreated}, "")
	deps.hooks.EXPECT().ListActiveByProject(gomock.Any(), snow.ID(1)).Return([]*domain.Webhook{hook}, nil)
	// no project/org/user expectations: a filtered event resolves nothing

	require.NoError(t, deps.emitter.EmitPush(context.Background(), samplePushEvent()))
}

func TestHookEmitter_PathPrefixFiltersPush(t *testing.T) {
	deps := newHookEmitDeps(t)
	hook := testHook(1001, []string{domain.WebhookEventPush}, "assets")
	deps.hooks.EXPECT().ListActiveByProject(gomock.Any(), snow.ID(1)).
		Return([]*domain.Webhook{hook}, nil).Times(2)

	event := samplePushEvent()
	event.Files = []*domain.PushFile{{Path: "docs/note.md", SizeBytes: 1}}
	event.Removed = nil
	event.HeadBinary = nil
	require.NoError(t, deps.emitter.EmitPush(context.Background(), event), "no touched path is covered")

	deps.expectPayloadContext(snow.ID(1))
	deps.sender.EXPECT().Enqueue(gomock.Any(), gomock.Any(), domain.WebhookEventPush, gomock.Any()).
		Return(&domain.WebhookDelivery{}, nil)
	require.NoError(t, deps.emitter.EmitPush(context.Background(), samplePushEvent()))
}

func TestHookEmitter_FansOutPerHook(t *testing.T) {
	deps := newHookEmitDeps(t)
	first := testHook(1001, []string{domain.WebhookEventPush}, "")
	second := testHook(1002, []string{domain.WebhookEventPush}, "")
	deps.hooks.EXPECT().ListActiveByProject(gomock.Any(), snow.ID(1)).
		Return([]*domain.Webhook{first, second}, nil)
	deps.expectPayloadContext(snow.ID(1))

	webhookIDs := map[string]bool{}
	deps.sender.EXPECT().Enqueue(gomock.Any(), gomock.Any(), domain.WebhookEventPush, gomock.Any()).
		DoAndReturn(func(_ context.Context, _ domain.Webhook, _ string, payload []byte) (*domain.WebhookDelivery, error) {
			var captured webhook.PushPayload
			require.NoError(t, json.Unmarshal(payload, &captured))
			webhookIDs[captured.WebhookID] = true
			return &domain.WebhookDelivery{}, nil
		}).Times(2)

	require.NoError(t, deps.emitter.EmitPush(context.Background(), samplePushEvent()))
	require.Equal(t, map[string]bool{first.ID.Base36(): true, second.ID.Base36(): true}, webhookIDs)
}

func TestHookEmitter_TruncatesPushFiles(t *testing.T) {
	deps := newHookEmitDeps(t)
	hook := testHook(1001, []string{domain.WebhookEventPush}, "")
	deps.hooks.EXPECT().ListActiveByProject(gomock.Any(), snow.ID(1)).Return([]*domain.Webhook{hook}, nil)
	deps.expectPayloadContext(snow.ID(1))

	var captured webhook.PushPayload
	deps.sender.EXPECT().Enqueue(gomock.Any(), gomock.Any(), domain.WebhookEventPush, gomock.Any()).
		DoAndReturn(func(_ context.Context, _ domain.Webhook, _ string, payload []byte) (*domain.WebhookDelivery, error) {
			require.NoError(t, json.Unmarshal(payload, &captured))
			return &domain.WebhookDelivery{}, nil
		})

	event := samplePushEvent()
	event.Files = make([]*domain.PushFile, hookPushFileLimit+1)
	event.Removed = nil
	event.HeadBinary = nil
	for i := range event.Files {
		event.Files[i] = &domain.PushFile{Path: fmt.Sprintf("assets/%04d.bin", i), SizeBytes: 1}
	}
	require.NoError(t, deps.emitter.EmitPush(context.Background(), event))

	change := captured.Changes[0]
	require.Len(t, change.Files, hookPushFileLimit)
	require.True(t, change.FilesTruncated)
}

func TestHookEmitter_EmitMergeRequest(t *testing.T) {
	deps := newHookEmitDeps(t)
	hook := testHook(1001, []string{domain.WebhookEventMRCreated}, "")
	deps.hooks.EXPECT().ListActiveByProject(gomock.Any(), snow.ID(1)).Return([]*domain.Webhook{hook}, nil)
	deps.expectPayloadContext(snow.ID(1))

	created := time.Date(2026, 1, 2, 3, 4, 5, 0, time.UTC)
	mr := &domain.MergeRequest{
		ID: 42, Number: 7, ProjectID: 1, SourceBranchID: 3, TargetBranchID: 2,
		SourceBranch: "feature", TargetBranch: "main", Title: "Add asset",
		Description: "body", Status: domain.MergeRequestOpen, CreatedBy: 8,
		CreatedAt: created, UpdatedAt: created,
	}

	var captured webhook.MergeRequestPayload
	deps.sender.EXPECT().Enqueue(gomock.Any(), gomock.Any(), domain.WebhookEventMRCreated, gomock.Any()).
		DoAndReturn(func(_ context.Context, _ domain.Webhook, _ string, payload []byte) (*domain.WebhookDelivery, error) {
			require.NoError(t, json.Unmarshal(payload, &captured))
			return &domain.WebhookDelivery{}, nil
		})

	require.NoError(t, deps.emitter.EmitMergeRequest(context.Background(), domain.WebhookEventMRCreated, snow.ID(1), mr, snow.ID(7)))

	require.Equal(t, domain.WebhookEventMRCreated, captured.Event)
	require.Equal(t, snow.ID(42).Base36(), captured.MergeRequest.ID)
	require.Equal(t, int64(7), captured.MergeRequest.Number)
	require.Equal(t, "Add asset", captured.MergeRequest.Title)
	require.Equal(t, "body", captured.MergeRequest.Description)
	require.Equal(t, domain.MergeRequestOpen, captured.MergeRequest.State)
	require.Equal(t, "feature", captured.MergeRequest.SourceBranch)
	require.Equal(t, "main", captured.MergeRequest.TargetBranch)
	require.Equal(t, snow.ID(8).Base36(), captured.MergeRequest.AuthorID)
	require.Empty(t, captured.MergeRequest.MergeCommitID)
	require.Equal(t, created, captured.MergeRequest.CreatedAt)
}

func TestHookEmitter_EmitBranch(t *testing.T) {
	deps := newHookEmitDeps(t)
	hook := testHook(1001, []string{domain.WebhookEventBranchDeleted}, "")
	deps.hooks.EXPECT().ListActiveByProject(gomock.Any(), snow.ID(1)).Return([]*domain.Webhook{hook}, nil)
	deps.expectPayloadContext(snow.ID(1))

	head := snow.ID(12)
	branch := &domain.Branch{ID: 5, ProjectID: 1, Name: "release", CommitID: &head}

	var captured webhook.BranchPayload
	deps.sender.EXPECT().Enqueue(gomock.Any(), gomock.Any(), domain.WebhookEventBranchDeleted, gomock.Any()).
		DoAndReturn(func(_ context.Context, _ domain.Webhook, _ string, payload []byte) (*domain.WebhookDelivery, error) {
			require.NoError(t, json.Unmarshal(payload, &captured))
			return &domain.WebhookDelivery{}, nil
		})

	require.NoError(t, deps.emitter.EmitBranch(context.Background(), domain.WebhookEventBranchDeleted, snow.ID(1), branch, snow.ID(7)))

	require.Equal(t, domain.WebhookEventBranchDeleted, captured.Event)
	require.Equal(t, snow.ID(5).Base36(), captured.Branch.ID)
	require.Equal(t, "release", captured.Branch.Name)
	require.Equal(t, head.Base36(), captured.Branch.CommitID)
	require.False(t, captured.Branch.Default)
}

func TestHookEmitter_EmitTag(t *testing.T) {
	deps := newHookEmitDeps(t)
	hook := testHook(1001, []string{domain.WebhookEventTagCreated}, "")
	deps.hooks.EXPECT().ListActiveByProject(gomock.Any(), snow.ID(1)).Return([]*domain.Webhook{hook}, nil)
	deps.expectPayloadContext(snow.ID(1))

	tag := &domain.Tag{ID: 5, ProjectID: 1, Name: "v1.0.0", CommitID: 12, Message: "first release", UserID: 8}

	var captured webhook.TagPayload
	deps.sender.EXPECT().Enqueue(gomock.Any(), gomock.Any(), domain.WebhookEventTagCreated, gomock.Any()).
		DoAndReturn(func(_ context.Context, _ domain.Webhook, _ string, payload []byte) (*domain.WebhookDelivery, error) {
			require.NoError(t, json.Unmarshal(payload, &captured))
			return &domain.WebhookDelivery{}, nil
		})

	require.NoError(t, deps.emitter.EmitTag(context.Background(), domain.WebhookEventTagCreated, snow.ID(1), tag, snow.ID(7)))

	require.Equal(t, domain.WebhookEventTagCreated, captured.Event)
	require.Equal(t, snow.ID(5).Base36(), captured.Tag.ID)
	require.Equal(t, "v1.0.0", captured.Tag.Name)
	require.Equal(t, snow.ID(12).Base36(), captured.Tag.CommitID)
	require.Equal(t, "first release", captured.Tag.Message)
	require.Equal(t, snow.ID(8).Base36(), captured.Tag.CreatedBy)
}

func TestHookEmitter_NoHooksSkipsLookups(t *testing.T) {
	deps := newHookEmitDeps(t)
	deps.hooks.EXPECT().ListActiveByProject(gomock.Any(), snow.ID(1)).Return(nil, nil)

	require.NoError(t, deps.emitter.EmitPush(context.Background(), samplePushEvent()))
}

func TestHookEmitter_Errors(t *testing.T) {
	t.Run("hook listing", func(t *testing.T) {
		deps := newHookEmitDeps(t)
		deps.hooks.EXPECT().ListActiveByProject(gomock.Any(), snow.ID(1)).Return(nil, errors.New("db down"))

		require.ErrorContains(t, deps.emitter.EmitPush(context.Background(), samplePushEvent()), "db down")
	})

	t.Run("payload context", func(t *testing.T) {
		deps := newHookEmitDeps(t)
		hook := testHook(1001, []string{domain.WebhookEventPush}, "")
		deps.hooks.EXPECT().ListActiveByProject(gomock.Any(), snow.ID(1)).Return([]*domain.Webhook{hook}, nil)
		deps.projects.EXPECT().Get(gomock.Any(), snow.ID(1)).Return(nil, errors.New("project missing"))

		require.ErrorContains(t, deps.emitter.EmitPush(context.Background(), samplePushEvent()), "project missing")
	})

	t.Run("sender", func(t *testing.T) {
		deps := newHookEmitDeps(t)
		hook := testHook(1001, []string{domain.WebhookEventPush}, "")
		deps.hooks.EXPECT().ListActiveByProject(gomock.Any(), snow.ID(1)).Return([]*domain.Webhook{hook}, nil)
		deps.expectPayloadContext(snow.ID(1))
		deps.sender.EXPECT().Enqueue(gomock.Any(), gomock.Any(), domain.WebhookEventPush, gomock.Any()).
			Return(nil, errors.New("queue full"))

		require.ErrorContains(t, deps.emitter.EmitPush(context.Background(), samplePushEvent()), "queue full")
	})
}

func TestHookEmitter_ToleratesOptionalLookupFailures(t *testing.T) {
	deps := newHookEmitDeps(t)
	hook := testHook(1001, []string{domain.WebhookEventPush}, "")
	deps.hooks.EXPECT().ListActiveByProject(gomock.Any(), snow.ID(1)).Return([]*domain.Webhook{hook}, nil)
	deps.projects.EXPECT().Get(gomock.Any(), snow.ID(1)).
		Return(&domain.Project{ID: 1, OrgID: 3, Slug: "game"}, nil)
	deps.orgs.EXPECT().GetByID(gomock.Any(), snow.ID(3)).
		Return(&domain.Organization{ID: 3, Slug: "acme"}, nil)
	deps.branches.EXPECT().GetDefaultBranch(gomock.Any(), snow.ID(1)).Return(nil, errors.New("no default"))
	deps.users.EXPECT().GetByID(gomock.Any(), snow.ID(7)).Return(nil, domain.NewErrorRecordNotFound())

	var captured webhook.PushPayload
	deps.sender.EXPECT().Enqueue(gomock.Any(), gomock.Any(), domain.WebhookEventPush, gomock.Any()).
		DoAndReturn(func(_ context.Context, _ domain.Webhook, _ string, payload []byte) (*domain.WebhookDelivery, error) {
			require.NoError(t, json.Unmarshal(payload, &captured))
			return &domain.WebhookDelivery{}, nil
		})

	require.NoError(t, deps.emitter.EmitPush(context.Background(), samplePushEvent()))
	require.Empty(t, captured.Project.DefaultBranch)
	require.Empty(t, captured.Actor.Username)
}

type fakeEmailNotifier struct {
	wants  map[string]bool
	events []NotifyEvent
	err    error
}

func (f *fakeEmailNotifier) Wants(event string) bool { return f.wants[event] }

func (f *fakeEmailNotifier) Notify(_ context.Context, event NotifyEvent) error {
	f.events = append(f.events, event)
	return f.err
}

func testEmitMergeRequest() *domain.MergeRequest {
	return &domain.MergeRequest{
		ID:           5,
		Number:       42,
		Title:        "Fix textures",
		Status:       domain.MergeRequestOpen,
		SourceBranch: "feature",
		TargetBranch: "main",
		CreatedBy:    10,
	}
}

func TestHookEmitter_NotifierRunsWithoutHooks(t *testing.T) {
	deps := newHookEmitDeps(t)
	notifier := &fakeEmailNotifier{wants: map[string]bool{domain.WebhookEventMRCreated: true}}
	deps.emitter = deps.emitter.WithNotifier(notifier)
	deps.hooks.EXPECT().ListActiveByProject(gomock.Any(), snow.ID(1)).Return(nil, nil)
	deps.expectPayloadContext(snow.ID(1))

	require.NoError(t, deps.emitter.EmitMergeRequest(context.Background(), domain.WebhookEventMRCreated, snow.ID(1), testEmitMergeRequest(), snow.ID(7)))

	require.Len(t, notifier.events, 1, "the notifier runs even when no webhook matches")
	got := notifier.events[0]
	require.Equal(t, domain.WebhookEventMRCreated, got.Event)
	require.Equal(t, snow.ID(1), got.ProjectID)
	require.Equal(t, snow.ID(7), got.Actor)
	require.Equal(t, "acme", got.Envelope.Organization.Slug)
	require.Equal(t, "game", got.Envelope.Project.Slug)
	require.Equal(t, "alice", got.Envelope.Actor.Username)
	require.Equal(t, int64(5), got.MR.ID)
	require.Nil(t, got.Check)
}

func TestHookEmitter_NotifierSkippedWhenNotWanted(t *testing.T) {
	deps := newHookEmitDeps(t)
	notifier := &fakeEmailNotifier{wants: map[string]bool{}}
	deps.emitter = deps.emitter.WithNotifier(notifier)
	deps.hooks.EXPECT().ListActiveByProject(gomock.Any(), snow.ID(1)).Return(nil, nil)

	require.NoError(t, deps.emitter.EmitMergeRequest(context.Background(), domain.WebhookEventMRCreated, snow.ID(1), testEmitMergeRequest(), snow.ID(7)))
	require.Empty(t, notifier.events, "an unwanted event resolves no context and sends nothing")
}

func TestHookEmitter_NotifierErrorIsReturned(t *testing.T) {
	deps := newHookEmitDeps(t)
	notifier := &fakeEmailNotifier{
		wants: map[string]bool{domain.WebhookEventMRMerged: true},
		err:   errors.New("outbox down"),
	}
	deps.emitter = deps.emitter.WithNotifier(notifier)
	deps.hooks.EXPECT().ListActiveByProject(gomock.Any(), snow.ID(1)).Return(nil, nil)
	deps.expectPayloadContext(snow.ID(1))

	err := deps.emitter.EmitMergeRequest(context.Background(), domain.WebhookEventMRMerged, snow.ID(1), testEmitMergeRequest(), snow.ID(7))
	require.ErrorContains(t, err, "outbox down")
}

func TestHookEmitter_EmitMergeRequestCheckCarriesCheck(t *testing.T) {
	deps := newHookEmitDeps(t)
	notifier := &fakeEmailNotifier{wants: map[string]bool{domain.WebhookEventMRCheckReported: true}}
	deps.emitter = deps.emitter.WithNotifier(notifier)
	deps.hooks.EXPECT().ListActiveByProject(gomock.Any(), snow.ID(1)).Return(nil, nil)
	deps.expectPayloadContext(snow.ID(1))

	check := &domain.MergeRequestCheck{ID: snow.ID(9), Name: "build", State: domain.MergeRequestCheckFailed}
	require.NoError(t, deps.emitter.EmitMergeRequestCheck(context.Background(), domain.WebhookEventMRCheckReported, snow.ID(1), testEmitMergeRequest(), check, snow.ID(7)))

	require.Len(t, notifier.events, 1)
	require.NotNil(t, notifier.events[0].Check)
	require.Equal(t, "build", notifier.events[0].Check.Name)
	require.Equal(t, domain.MergeRequestCheckFailed, notifier.events[0].Check.State)
}

// The email gets what was written; the webhook payload stays the merge request
// alone, because hooks are not checked against path rules.
func TestHookEmitter_CommentAndReviewReachOnlyTheNotifier(t *testing.T) {
	thread := &domain.MergeRequestThread{ID: 3, FilePath: "secret/plan.txt"}
	review := &domain.MergeRequestReview{ID: 4, State: domain.MergeRequestReviewApproved, Body: "the text"}
	for event, emit := range map[string]func(*HookEmitter) error{
		domain.WebhookEventMRCommentCreated: func(e *HookEmitter) error {
			return e.EmitMergeRequestComment(context.Background(), 1, testEmitMergeRequest(), NotifyComment{Thread: thread, Body: "the text", Reply: true}, 7)
		},
		domain.WebhookEventMRReviewSubmitted: func(e *HookEmitter) error {
			return e.EmitMergeRequestReview(context.Background(), 1, testEmitMergeRequest(), review, 7)
		},
	} {
		t.Run(event, func(t *testing.T) {
			payloads := map[bool][]byte{}
			for _, withText := range []bool{false, true} {
				deps := newHookEmitDeps(t)
				notifier := &fakeEmailNotifier{wants: map[string]bool{event: true}}
				deps.emitter = deps.emitter.WithNotifier(notifier)
				deps.emitter.now = func() time.Time { return time.Unix(1000, 0) }
				deps.hooks.EXPECT().ListActiveByProject(gomock.Any(), snow.ID(1)).
					Return([]*domain.Webhook{testHook(1001, []string{event}, "")}, nil)
				deps.expectPayloadContext(snow.ID(1))
				deps.sender.EXPECT().Enqueue(gomock.Any(), gomock.Any(), event, gomock.Any()).
					DoAndReturn(func(_ context.Context, _ domain.Webhook, _ string, body []byte) (*domain.WebhookDelivery, error) {
						payloads[withText] = body
						return &domain.WebhookDelivery{}, nil
					})
				if !withText {
					require.NoError(t, deps.emitter.EmitMergeRequest(context.Background(), event, 1, testEmitMergeRequest(), 7))
					continue
				}
				require.NoError(t, emit(deps.emitter))
				require.Len(t, notifier.events, 1)
				got := notifier.events[0]
				require.Equal(t, event, got.Event)
				require.Equal(t, snow.ID(7), got.Actor)
				require.Equal(t, "acme", got.Envelope.Organization.Slug)
				if event == domain.WebhookEventMRCommentCreated {
					require.Equal(t, &NotifyComment{Thread: thread, Body: "the text", Reply: true}, got.Comment)
				} else {
					require.Same(t, review, got.Review)
				}
			}
			require.JSONEq(t, string(payloads[false]), string(payloads[true]))
		})
	}
}

type stubLockMailer struct {
	notices []LockRequestNotice
	err     error
}

func (s *stubLockMailer) Wants(string) bool { return false }
func (s *stubLockMailer) Notify(context.Context, NotifyEvent) error {
	return nil
}
func (s *stubLockMailer) NotifyLockRequest(_ context.Context, n LockRequestNotice) error {
	s.notices = append(s.notices, n)
	return s.err
}

func TestHookEmitter_EmitLockReleaseRequested(t *testing.T) {
	lock := &domain.FileLock{ID: 9, Path: "art/a.psd", Branch: "feature", HeldBy: 3, HeldByName: "bob"}
	request := &domain.FileLockRequest{RequesterID: 7, Message: "please"}

	deps := newHookEmitDeps(t)
	mailer := &stubLockMailer{}
	deps.emitter.WithNotifier(mailer)
	hook := testHook(1001, []string{domain.WebhookEventLockReleaseRequested}, "")
	deps.hooks.EXPECT().ListActiveByProject(gomock.Any(), snow.ID(1)).Return([]*domain.Webhook{hook}, nil)
	deps.expectPayloadContext(snow.ID(1))
	var payload webhook.LockPayload
	deps.sender.EXPECT().Enqueue(gomock.Any(), gomock.Any(), domain.WebhookEventLockReleaseRequested, gomock.Any()).
		DoAndReturn(func(_ context.Context, _ domain.Webhook, _ string, body []byte) (*domain.WebhookDelivery, error) {
			require.NoError(t, json.Unmarshal(body, &payload))
			return &domain.WebhookDelivery{}, nil
		})

	require.NoError(t, deps.emitter.EmitLockReleaseRequested(context.Background(), 1, lock, request, 7))
	require.Equal(t, "art/a.psd", payload.Lock.Path)
	require.Equal(t, "feature", payload.Lock.Branch)
	require.Equal(t, snow.ID(3).Base36(), payload.Lock.HeldBy)
	require.Equal(t, "alice", payload.Lock.RequesterName)
	require.Equal(t, "please", payload.Lock.Message)
	require.Len(t, mailer.notices, 1)
	require.Equal(t, "acme", mailer.notices[0].Envelope.Organization.Slug)

	deps = newHookEmitDeps(t)
	failing := &stubLockMailer{err: errors.New("mail down")}
	deps.emitter.WithNotifier(failing)
	deps.hooks.EXPECT().ListActiveByProject(gomock.Any(), snow.ID(1)).Return(nil, nil)
	deps.expectPayloadContext(snow.ID(1))
	require.ErrorContains(t, deps.emitter.EmitLockReleaseRequested(context.Background(), 1, lock, request, 7), "mail down")

	deps = newHookEmitDeps(t)
	deps.hooks.EXPECT().ListActiveByProject(gomock.Any(), snow.ID(1)).Return(nil, nil)
	require.NoError(t, deps.emitter.EmitLockReleaseRequested(context.Background(), 1, lock, request, 7), "no hook and no mail does nothing")
}
