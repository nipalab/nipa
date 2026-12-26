package usecase

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"
	"go.uber.org/mock/gomock"

	"github.com/nipalab/nipa/internal/domain"
	"github.com/nipalab/nipa/internal/snow"
)

// expectParticipants makes 10 the author, 20 a requested reviewer, 25 a past
// reviewer, 30 an assignee and 40 a commenter.
func expectParticipants(deps *notifierDeps) {
	deps.reviews.EXPECT().ListReviewRequests(gomock.Any(), gomock.Any()).
		Return([]*domain.MergeRequestReviewRequest{{Reviewer: domain.ReviewActor{UserID: 20}}}, nil).AnyTimes()
	deps.reviews.EXPECT().ListReviews(gomock.Any(), gomock.Any()).
		Return([]*domain.MergeRequestReview{{Reviewer: domain.ReviewActor{UserID: 25}}}, nil).AnyTimes()
	deps.mrs.EXPECT().ListAssigneesByMergeRequest(gomock.Any(), gomock.Any()).
		Return([]domain.ReviewActor{{UserID: 30}}, nil).AnyTimes()
	deps.reviews.EXPECT().ListComments(gomock.Any(), gomock.Any()).
		Return([]*domain.MergeRequestComment{{User: domain.ReviewActor{UserID: 40}}}, nil).AnyTimes()
}

func recipientIDs(deliveries []*domain.EmailDelivery) []snow.ID {
	ids := make([]snow.ID, 0, len(deliveries))
	for _, delivery := range deliveries {
		ids = append(ids, delivery.UserID)
	}
	return ids
}

func TestEmailNotifier_SkipsParticipantsWithoutAccess(t *testing.T) {
	all := []snow.ID{10, 20, 25, 30, 40}
	for _, removed := range all {
		t.Run(removed.Base36(), func(t *testing.T) {
			deps := newNotifierDeps(t)
			expectParticipants(deps)
			deps.access.filters[removed] = readsOnly()
			captured := captureNotifierDeliveries(t, deps)

			// The actor is an admin, which must not help anybody else.
			ctx := permissionCtx(99, withAdmin())
			require.NoError(t, deps.notifier.Notify(ctx, testNotifyEvent(domain.WebhookEventMRMerged)))
			want := make([]snow.ID, 0, len(all))
			for _, id := range all {
				if id != removed {
					want = append(want, id)
				}
			}
			require.ElementsMatch(t, want, recipientIDs(*captured))
			require.Equal(t, 1, deps.access.calls, "project data is read once per event")
		})
	}
}

func TestEmailNotifier_NoReadersMeansNoMail(t *testing.T) {
	deps := newNotifierDeps(t)
	expectParticipants(deps)
	for _, id := range []snow.ID{10, 20, 25, 30, 40} {
		deps.access.filters[id] = readsOnly()
	}
	deps.users.EXPECT().GetByID(gomock.Any(), gomock.Any()).DoAndReturn(func(_ context.Context, id snow.ID) (*domain.User, error) {
		return testNotifierUser(id, "u@example.com"), nil
	}).Times(5)
	require.NoError(t, deps.notifier.Notify(context.Background(), testNotifyEvent(domain.WebhookEventMRClosed)))
	require.Zero(t, deps.kicker.kicks)
}

func TestEmailNotifier_AccessLookupFailures(t *testing.T) {
	boom := errors.New("db down")

	deps := newNotifierDeps(t)
	expectParticipants(deps)
	deps.access.errs[30] = boom
	captured := captureNotifierDeliveries(t, deps)
	require.NoError(t, deps.notifier.Notify(context.Background(), testNotifyEvent(domain.WebhookEventMRMerged)))
	require.ElementsMatch(t, []snow.ID{10, 20, 25, 40}, recipientIDs(*captured), "only the unclear account is left out")

	// Neither enqueues: the mock outbox has no expectation.
	anyUser := func(_ context.Context, id snow.ID) (*domain.User, error) {
		return testNotifierUser(id, "u@example.com"), nil
	}
	deps = newNotifierDeps(t)
	expectParticipants(deps)
	deps.users.EXPECT().GetByID(gomock.Any(), gomock.Any()).DoAndReturn(anyUser).AnyTimes()
	deps.access.err = boom
	require.ErrorIs(t, deps.notifier.Notify(context.Background(), testNotifyEvent(domain.WebhookEventMRMerged)), boom)

	deps = newNotifierDeps(t)
	expectParticipants(deps)
	deps.users.EXPECT().GetByID(gomock.Any(), gomock.Any()).DoAndReturn(anyUser).AnyTimes()
	deps.access.errs[10] = context.Canceled
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	require.ErrorIs(t, deps.notifier.Notify(ctx, testNotifyEvent(domain.WebhookEventMRMerged)), context.Canceled)
}

func TestEmailNotifier_CapsAfterFiltering(t *testing.T) {
	deps := newNotifierDeps(t)
	event := testNotifyEvent(domain.WebhookEventMRCreated)
	event.MR.CreatedBy = 0
	var requests []*domain.MergeRequestReviewRequest
	for i := range notificationRecipientLimit + 50 {
		id := snow.ID(1000 + i)
		requests = append(requests, &domain.MergeRequestReviewRequest{Reviewer: domain.ReviewActor{UserID: id}})
		if i < 30 {
			deps.access.filters[id] = readsOnly()
		}
	}
	deps.reviews.EXPECT().ListReviewRequests(gomock.Any(), gomock.Any()).Return(requests, nil)
	deps.mrs.EXPECT().ListAssigneesByMergeRequest(gomock.Any(), gomock.Any()).Return(nil, nil)
	captured := captureNotifierDeliveries(t, deps)
	require.NoError(t, deps.notifier.Notify(context.Background(), event))
	require.Len(t, *captured, notificationRecipientLimit)
	require.Equal(t, snow.ID(1030), (*captured)[0].UserID)
}

func TestEmailNotifier_InlineCommentOnlyForReadersOfThePath(t *testing.T) {
	const text, path = "The vault code is 1234", "secret/vault/door.blend"
	line := 7
	for _, reply := range []bool{false, true} {
		t.Run(fmt.Sprintf("reply=%v", reply), func(t *testing.T) {
			deps := newNotifierDeps(t)
			expectParticipants(deps)
			deps.access.filters[20] = readsOnly("art")
			deps.access.filters[25] = readsOnly("secret/other")
			deps.access.filters[30] = readsOnly("secret")
			deps.access.filters[40] = readsOnly()
			captured := captureNotifierDeliveries(t, deps)
			event := testNotifyEvent(domain.WebhookEventMRCommentCreated)
			event.Comment = &NotifyComment{Thread: &domain.MergeRequestThread{FilePath: path, NewLine: &line}, Body: text, Reply: reply}
			require.NoError(t, deps.notifier.Notify(context.Background(), event))
			require.ElementsMatch(t, []snow.ID{10, 20, 25, 30}, recipientIDs(*captured))

			for _, delivery := range *captured {
				msg := decodeDelivery(t, delivery)
				require.Contains(t, msg.Text, "alice commented on merge request !42\n")
				if delivery.UserID == 10 || delivery.UserID == 30 {
					for _, part := range []string{msg.Text, msg.HTML} {
						require.Contains(t, part, text)
						require.Contains(t, part, path+", line 7")
					}
					continue
				}
				row := fmt.Sprintf("%+v %s", *delivery, delivery.Body)
				for _, hidden := range []string{text, "vault", "secret", "door.blend", "line 7", "wrote", "replied"} {
					require.NotContains(t, msg.Text+msg.HTML+row, hidden)
				}
			}
		})
	}
}

func TestEmailNotifier_TopLevelCommentForEveryProjectReader(t *testing.T) {
	deps := newNotifierDeps(t)
	expectParticipants(deps)
	deps.access.filters[20] = readsOnly("art")
	captured := captureNotifierDeliveries(t, deps)
	event := testNotifyEvent(domain.WebhookEventMRCommentCreated)
	event.Comment = &NotifyComment{Thread: &domain.MergeRequestThread{}, Body: "hello"}
	require.NoError(t, deps.notifier.Notify(context.Background(), event))
	require.Len(t, *captured, 5)
	for _, delivery := range *captured {
		text := decodeDelivery(t, delivery).Text
		require.Contains(t, text, "alice wrote:\n> hello\n")
		require.NotContains(t, text, "File:")
	}
}

func TestEmailNotifier_LockRequestNeedsReadOnThePath(t *testing.T) {
	boom := errors.New("db down")
	for name, tc := range map[string]struct {
		set  func(*fakeAccess)
		want error
	}{
		"removed":        {func(a *fakeAccess) { a.filters[10] = readsOnly() }, nil},
		"other path":     {func(a *fakeAccess) { a.filters[10] = readsOnly("src") }, nil},
		"project lookup": {func(a *fakeAccess) { a.err = boom }, boom},
		"rule lookup":    {func(a *fakeAccess) { a.errs[10] = boom }, boom},
	} {
		t.Run(name, func(t *testing.T) {
			deps := newNotifierDeps(t)
			tc.set(deps.access)
			deps.users.EXPECT().GetByID(gomock.Any(), snow.ID(10)).Return(testNotifierUser(10, "holder@example.com"), nil)
			// No Enqueue expectation: nothing may be queued.
			require.ErrorIs(t, deps.notifier.NotifyLockRequest(permissionCtx(99, withAdmin()), testLockNotice()), tc.want)
		})
	}

	deps := newNotifierDeps(t)
	deps.access.filters[10] = readsOnly("art")
	deps.users.EXPECT().GetByID(gomock.Any(), snow.ID(10)).Return(testNotifierUser(10, "holder@example.com"), nil)
	deps.outbox.EXPECT().Enqueue(gomock.Any(), gomock.Any()).Return(nil)
	require.NoError(t, deps.notifier.NotifyLockRequest(context.Background(), testLockNotice()))
}

func TestEmailNotifier_UnverifiedAccountsGetNothing(t *testing.T) {
	deps := newNotifierDeps(t)
	event := testNotifyEvent(domain.WebhookEventMRCreated)
	deps.reviews.EXPECT().ListReviewRequests(gomock.Any(), gomock.Any()).Return(nil, nil)
	deps.mrs.EXPECT().ListAssigneesByMergeRequest(gomock.Any(), gomock.Any()).Return(nil, nil)
	user := testNotifierUser(10, "author@example.com")
	user.EmailVerified = false
	deps.users.EXPECT().GetByID(gomock.Any(), snow.ID(10)).Return(user, nil)
	require.NoError(t, deps.notifier.Notify(context.Background(), event))
	require.Zero(t, deps.access.calls, "no access query without a deliverable participant")
}

func TestCommentPosition(t *testing.T) {
	five, six := 5, 6
	for want, thread := range map[string]*domain.MergeRequestThread{
		"":                           {},
		"a.go":                       {FilePath: "a.go"},
		"a.go, line 6":               {FilePath: "a.go", OldLine: &five, NewLine: &six},
		"a.go, line 5 (old version)": {FilePath: "a.go", OldLine: &five},
	} {
		require.Equal(t, want, commentPosition(thread))
	}
	require.Empty(t, commentPosition(nil))
}

func commentEmail(t *testing.T, body string) (text, html string) {
	t.Helper()
	v := sampleEmailTexts()
	v.comment = body
	msg := mergeRequestEmail(domain.WebhookEventMRCommentCreated)(t, "https://nipa.example.com", v)
	return msg.Text, msg.HTML
}

func TestCommentEmailQuotesPlainSource(t *testing.T) {
	text, html := commentEmail(t, "**Bold** <img src=x> [x](http://a.example) @bob\r\n\r\n    code \u202ereversed")
	require.Contains(t, text, "Alice Moreau wrote:\n> **Bold** <img src=x> [x](http://a.example) @bob\n>\n>     code reversed\n")
	require.Contains(t, html, "**Bold** &lt;img src=x&gt; [x](http://a.example) @bob<br><br>")
	require.NotContains(t, html, "<img")
	require.NotContains(t, html, `href="http://a.example`)
	require.NotContains(t, text+html, "\u202e")
}

func TestCommentEmailLimitsTheQuote(t *testing.T) {
	text, html := commentEmail(t, strings.Repeat("é", 60000))
	require.Equal(t, notificationQuoteLimit, strings.Count(text, "é"))
	require.Contains(t, text, "é…\n\nView merge request:\nhttps://nipa.example.com/acme/game/merges/42\n")
	require.Equal(t, notificationQuoteLimit, strings.Count(html, "é"))

	// The worst case for one stored row: every character escaped.
	_, html = commentEmail(t, strings.Repeat("\"", 60000))
	require.Less(t, len(html), maxNotificationHTML+5*notificationQuoteLimit)
}

func TestReviewEmailVerdicts(t *testing.T) {
	build := func(state, body string) string {
		deps := newNotifierDeps(t)
		expectParticipants(deps)
		captured := captureNotifierDeliveries(t, deps)
		event := testNotifyEvent(domain.WebhookEventMRReviewSubmitted)
		event.Review = &domain.MergeRequestReview{State: state, Body: body}
		require.NoError(t, deps.notifier.Notify(context.Background(), event))
		return decodeDelivery(t, (*captured)[0]).Text
	}
	for state, verdict := range map[string]string{
		domain.MergeRequestReviewApproved:         "Approved",
		domain.MergeRequestReviewChangesRequested: "Changes requested",
		domain.MergeRequestReviewCommented:        "Commented",
	} {
		text := build(state, "Fix the seams\nplease")
		require.Contains(t, text, "alice reviewed merge request !42\n")
		require.Contains(t, text, "\nReview: "+verdict+"\n")
		require.Contains(t, text, "alice wrote:\n> Fix the seams\n> please\n")
		text = build(state, "")
		require.Contains(t, text, "\nReview: "+verdict+"\n")
		require.NotContains(t, text, "wrote")
	}
}
