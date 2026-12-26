package usecase

import (
	"context"
	"html"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
	"go.uber.org/mock/gomock"

	"github.com/nipalab/nipa/internal/domain"
	imail "github.com/nipalab/nipa/internal/mail"
	"github.com/nipalab/nipa/internal/snow"
	"github.com/nipalab/nipa/internal/webhook"
)

// maxNotificationHTML bounds what one outbox row stores: a merge request event
// queues up to notificationRecipientLimit of them.
const maxNotificationHTML = 12 * 1024

// emailTexts are the user-chosen values of an email.
type emailTexts struct{ person, org, title, branch, path, message, comment, notice, check, recipient string }

func sampleEmailTexts() emailTexts {
	return emailTexts{
		person: "Alice Moreau", org: "Acme Studio", title: "Rework the harbor lighting",
		branch: "feature/harbor-lighting", path: "assets/levels/harbor/harbor_lighting.blend",
		notice:  "We are moving asset storage to new disks.\nPlease push your work before it starts.",
		message: "Could you release this today?\nI need it for the trailer build.", check: "build/windows",
		comment:   "The lamps on the east pier are still too bright for the night scene.\nCould you lower them before we bake the lighting?",
		recipient: "Dana",
	}
}

type emailBuilder func(t *testing.T, baseURL string, v emailTexts) imail.Message

func queuedMessage(t *testing.T, queued []*domain.EmailDelivery) imail.Message {
	t.Helper()
	require.Len(t, queued, 1)
	msg := decodeDelivery(t, queued[0])
	require.Equal(t, queued[0].Subject, msg.Subject)
	return msg
}

func mergeRequestEmail(event string, change ...func(*NotifyEvent, emailTexts)) emailBuilder {
	return mergeRequestEmailTo(AllowAllFilter(), event, change...)
}

// mergeRequestEmailTo builds the email for a recipient who can read what
// access allows.
func mergeRequestEmailTo(access *PathFilter, event string, change ...func(*NotifyEvent, emailTexts)) emailBuilder {
	return func(t *testing.T, baseURL string, v emailTexts) imail.Message {
		deps := newNotifierDeps(t)
		deps.access.filters[10] = access
		deps.notifier.baseURL = baseURL
		deps.reviews.EXPECT().ListReviewRequests(gomock.Any(), gomock.Any()).Return(nil, nil).AnyTimes()
		deps.reviews.EXPECT().ListReviews(gomock.Any(), gomock.Any()).Return(nil, nil).AnyTimes()
		deps.reviews.EXPECT().ListComments(gomock.Any(), gomock.Any()).Return(nil, nil).AnyTimes()
		deps.mrs.EXPECT().ListAssigneesByMergeRequest(gomock.Any(), gomock.Any()).Return(nil, nil).AnyTimes()
		deps.users.EXPECT().GetByID(gomock.Any(), snow.ID(10)).Return(testNotifierUser(10, "dana@example.com"), nil)
		queued := captureNotifierDeliveries(t, deps)
		ev := testNotifyEvent(event)
		ev.Envelope.Actor.Username = v.person
		ev.MR.Title, ev.MR.SourceBranch = v.title, v.branch
		if event == domain.WebhookEventMRCheckReported {
			ev.Check = &domain.MergeRequestCheck{Name: v.check, State: domain.MergeRequestCheckFailed}
		}
		switch event {
		case domain.WebhookEventMRCommentCreated:
			ev.Comment = &NotifyComment{Thread: &domain.MergeRequestThread{}, Body: v.comment}
		case domain.WebhookEventMRReviewSubmitted:
			ev.Review = &domain.MergeRequestReview{State: domain.MergeRequestReviewApproved, Body: v.comment}
		}
		for _, f := range change {
			f(&ev, v)
		}
		require.NoError(t, deps.notifier.Notify(context.Background(), ev))
		return queuedMessage(t, *queued)
	}
}

func lockRequestEmail(t *testing.T, baseURL string, v emailTexts) imail.Message {
	deps := newNotifierDeps(t)
	deps.notifier.baseURL = baseURL
	deps.users.EXPECT().GetByID(gomock.Any(), snow.ID(10)).Return(testNotifierUser(10, "dana@example.com"), nil)
	var queued []*domain.EmailDelivery
	captureDeliveries(deps.outbox, &queued)
	require.NoError(t, deps.notifier.NotifyLockRequest(context.Background(), LockRequestNotice{
		ProjectID: 1,
		Lock:      &domain.FileLock{ID: 9, Path: v.path, HeldBy: 10},
		Request:   &domain.FileLockRequest{RequesterID: 99, Message: v.message},
		Envelope: webhook.Envelope{
			Organization: webhook.Organization{Slug: "acme"},
			Project:      webhook.Project{Slug: "game"},
			Actor:        webhook.Actor{Username: v.person},
		},
	}))
	return queuedMessage(t, queued)
}

func captureInvitationOutbox(t *testing.T, into *[]*domain.EmailDelivery) *MockinvitationOutbox {
	outbox := NewMockinvitationOutbox(gomock.NewController(t))
	outbox.EXPECT().Enqueue(gomock.Any(), gomock.Any()).DoAndReturn(func(_ context.Context, ds []*domain.EmailDelivery) error {
		*into = ds
		return nil
	})
	return outbox
}

func mfaEmail(notice string) emailBuilder {
	return func(t *testing.T, baseURL string, v emailTexts) imail.Message {
		var queued []*domain.EmailDelivery
		m := NewMFAMailer(captureInvitationOutbox(t, &queued), newTestBranchNode(t), baseURL)
		m.now = func() time.Time { return maintNow }
		m.NotifyMFA(context.Background(), &domain.User{ID: 10, Name: v.recipient, Email: "dana@example.com"}, notice)
		return queuedMessage(t, queued)
	}
}

func invitationEmail(t *testing.T, baseURL string, v emailTexts) imail.Message {
	var queued []*domain.EmailDelivery
	users := NewMockuserLookup(gomock.NewController(t))
	users.EXPECT().GetByID(gomock.Any(), snow.ID(42)).Return(&domain.User{ID: 42, Name: v.person}, nil)
	i := &OrgInvitation{outbox: captureInvitationOutbox(t, &queued), users: users, node: newTestBranchNode(t), baseURL: baseURL}
	require.NoError(t, i.enqueue(context.Background(), 42, v.org, "dana@example.com", "sample-invitation-token", maintNow))
	return queuedMessage(t, queued)
}

func maintenanceEmail(notice MaintenanceNotice, window func(*domain.MaintenanceWindow)) emailBuilder {
	return func(t *testing.T, baseURL string, v emailTexts) imail.Message {
		m, outbox, _ := newTestMaintenanceEmailer(t, baseURL)
		outbox.EXPECT().ThreadRecipients(gomock.Any(), gomock.Any(), gomock.Any()).Return(nil, nil)
		var queued []*domain.EmailDelivery
		captureDeliveries(outbox, &queued)
		start := maintNow.Add(24 * time.Hour)
		end := start.Add(2 * time.Hour)
		w := domain.MaintenanceWindow{ID: 77, Mode: "read_only", Message: v.notice, StartsAt: start, EndsAt: &end}
		window(&w)
		_, err := m.Announce(context.Background(), MaintenanceAnnouncement{
			Notice: notice, Window: w, OrgName: v.org,
			Recipients: []domain.MaintenanceRecipient{{UserID: 10, Email: "dana@example.com"}},
		})
		require.NoError(t, err)
		return queuedMessage(t, queued)
	}
}

type sentEmail struct {
	build emailBuilder
	path  string // what the button opens
}

// sentEmails is every email this package queues.
func sentEmails() map[string]sentEmail {
	org, project := snow.ID(10), snow.ID(20)
	orgWindow := func(w *domain.MaintenanceWindow) { w.OrgID, w.OrgSlug = &org, "acme" }
	projectWindow := func(w *domain.MaintenanceWindow) {
		orgWindow(w)
		w.ProjectID, w.ProjectSlug = &project, "game"
	}
	const profile = "/settings/profile?tab=security"
	out := map[string]sentEmail{
		"lock-release-requested":  {lockRequestEmail, "/acme/game/locks"},
		"org-invitation":          {invitationEmail, "/invitations/sample-invitation-token"},
		"mfa-enabled":             {mfaEmail(MFANoticeEnabled), profile},
		"mfa-disabled":            {mfaEmail(MFANoticeDisabled), profile},
		"mfa-reset-by-admin":      {mfaEmail(MFANoticeResetByAdmin), profile},
		"mfa-recovery-code-used":  {mfaEmail(MFANoticeRecoveryCodeUsed), profile},
		"maintenance-scheduled":   {maintenanceEmail(MaintenanceNoticeScheduled, func(*domain.MaintenanceWindow) {}), "/"},
		"maintenance-started-org": {maintenanceEmail(MaintenanceNoticeScheduled, func(w *domain.MaintenanceWindow) { orgWindow(w); w.Mode, w.StartsAt = "full", maintNow }), "/acme"},
		"maintenance-updated":     {maintenanceEmail(MaintenanceNoticeUpdated, func(w *domain.MaintenanceWindow) { w.Mode, w.EndsAt = "frozen", nil }), "/"},
		"maintenance-finished":    {maintenanceEmail(MaintenanceNoticeFinished, projectWindow), "/acme/game"},
	}
	for event := range notifierEvents {
		name := "mr-" + strings.ReplaceAll(strings.TrimPrefix(event, "merge_request."), "_", "-")
		out[strings.ReplaceAll(name, "mr-mr.", "mr-")] = sentEmail{mergeRequestEmail(event), "/acme/game/merges/42"}
	}
	const merges = "/acme/game/merges/42"
	inline := func(reply bool) func(*NotifyEvent, emailTexts) {
		return func(ev *NotifyEvent, v emailTexts) {
			line := 128
			ev.Comment.Thread = &domain.MergeRequestThread{FilePath: v.path, NewLine: &line}
			ev.Comment.Reply = reply
		}
	}
	verdict := func(state string, withBody bool) func(*NotifyEvent, emailTexts) {
		return func(ev *NotifyEvent, _ emailTexts) {
			ev.Review.State = state
			if !withBody {
				ev.Review.Body = ""
			}
		}
	}
	const comment, review = domain.WebhookEventMRCommentCreated, domain.WebhookEventMRReviewSubmitted
	out["mr-comment-inline"] = sentEmail{mergeRequestEmail(comment, inline(false)), merges}
	out["mr-comment-inline-reply"] = sentEmail{mergeRequestEmail(comment, inline(true)), merges}
	out["mr-comment-hidden-path"] = sentEmail{mergeRequestEmailTo(readsOnly("docs"), comment, inline(false)), merges}
	out["mr-comment-long"] = sentEmail{mergeRequestEmail(comment, func(ev *NotifyEvent, v emailTexts) {
		ev.Comment.Body = strings.Repeat(v.comment+"\n\n", 40)
	}), merges}
	out["mr-review-changes-requested"] = sentEmail{mergeRequestEmail(review, verdict(domain.MergeRequestReviewChangesRequested, true)), merges}
	out["mr-review-commented"] = sentEmail{mergeRequestEmail(review, verdict(domain.MergeRequestReviewCommented, true)), merges}
	out["mr-review-approved-no-text"] = sentEmail{mergeRequestEmail(review, verdict(domain.MergeRequestReviewApproved, false)), merges}
	return out
}

// Set NIPA_EMAIL_PREVIEW_DIR to also write the rendered emails to that directory.
func TestSentEmails(t *testing.T) {
	for name, e := range sentEmails() {
		t.Run(name, func(t *testing.T) {
			v := sampleEmailTexts()
			msg := e.build(t, "https://nipa.example.com/", v)
			require.Less(t, len(msg.HTML), maxNotificationHTML)
			link := "https://nipa.example.com" + e.path
			require.Contains(t, msg.Text, "\n"+link+"\n")
			require.Contains(t, html.UnescapeString(msg.HTML), `href="`+link+`"`)
			require.NotContains(t, msg.HTML, "ZgotmplZ")
			for _, part := range []string{msg.Text, msg.HTML} {
				require.Contains(t, part, "You received this email because")
			}
			if dir := os.Getenv("NIPA_EMAIL_PREVIEW_DIR"); dir != "" {
				require.NoError(t, os.WriteFile(filepath.Join(dir, name+".html"), []byte(msg.HTML), 0o600))
				require.NoError(t, os.WriteFile(filepath.Join(dir, name+".txt"), []byte(msg.Text), 0o600))
			}

			msg = e.build(t, "", v)
			require.NotContains(t, msg.HTML, "href=")
			require.NotContains(t, msg.Text, "http")
		})
	}
}

func TestSentEmailsWithHostileText(t *testing.T) {
	const evil = "<script>alert(1)</script>\"'&\u202e\r\nBcc: x@evil.example"
	evilTexts := emailTexts{person: evil, org: evil, title: evil, branch: evil, path: evil, message: evil, comment: evil, notice: evil, check: evil, recipient: evil}
	long := strings.Repeat("x", 5000)
	longTexts := emailTexts{person: long, org: long, title: long, branch: long, path: long, message: long, comment: long, notice: long, check: long, recipient: long}
	for name, e := range sentEmails() {
		t.Run(name, func(t *testing.T) {
			msg := e.build(t, "https://nipa.example.com", evilTexts)
			require.NotContains(t, msg.HTML, "<script")
			require.NotContains(t, msg.HTML, "\u202e")
			require.NotContains(t, msg.Text, "\u202e")
			require.NotContains(t, msg.Text, "\nBcc", "only a quote keeps line breaks")

			msg = e.build(t, "https://nipa.example.com", longTexts)
			require.Contains(t, msg.Text, "https://nipa.example.com"+e.path)
		})
	}
}

func TestMergeRequestEmailContent(t *testing.T) {
	v := sampleEmailTexts()
	msg := mergeRequestEmail(domain.WebhookEventMRCheckReported)(t, "https://nipa.example.com", v)
	require.Equal(t, `Alice Moreau reported a failed status check on merge request !42

Rework the harbor lighting

Project: acme/game
Failed check: build/windows
From branch: feature/harbor-lighting
Into branch: main

View merge request:
https://nipa.example.com/acme/game/merges/42

-- 
You received this email because you take part in this merge request. You can turn off email notifications in your Nipa profile settings.
Profile settings: https://nipa.example.com/settings/profile
Nipa: https://nipa.example.com
`, msg.Text)

	v.person, v.branch = " ", ""
	msg = mergeRequestEmail(domain.WebhookEventMRMerged)(t, "https://nipa.example.com", v)
	require.Contains(t, msg.Text, "Someone merged merge request !42\n")
	require.NotContains(t, msg.Text, "branch:")
	require.NotContains(t, msg.Text, "Failed check")
}

func TestInvitationEmailKeepsNamesOutOfItsOwnWords(t *testing.T) {
	v := sampleEmailTexts()
	v.org, v.person = "Prize at evil.com", "Support http://evil.com"
	msg := invitationEmail(t, "https://nipa.example.com", v)

	require.Equal(t, "Support http://evil.com invited you to join Prize at evil.com on Nipa", msg.Subject)
	require.True(t, strings.HasPrefix(msg.Text, "You're invited to join an organization on Nipa\n\nHi,\n"))
	require.Contains(t, msg.Text, "\nOrganization: Prize at evil.\u200ccom\nInvited by: Support http:")
	for _, part := range []string{msg.Text, msg.HTML} {
		require.NotContains(t, part, "evil.com", "mail clients must not turn a name into a link")
	}
	require.Contains(t, msg.Text, "This link expires in 7 days, on "+mailTime(maintNow.Add(orgInvitationTTL))+".")
}

func TestMFAEmailContent(t *testing.T) {
	msg := mfaEmail(MFANoticeResetByAdmin)(t, "https://nipa.example.com", sampleEmailTexts())
	for _, want := range []string{
		"An administrator turned off two-factor authentication\n\nHi Dana,\n",
		"If this was not you, change your password and contact your administrator.",
		"Account: dana@example.com\nTime: " + mailTime(maintNow) + "\n",
	} {
		require.Contains(t, msg.Text, want)
	}
	require.NotContains(t, msg.Text, "Profile settings:", "security notices have no opt-out")
}

func TestLockRequestEmailQuotesTheMessage(t *testing.T) {
	v := sampleEmailTexts()
	msg := lockRequestEmail(t, "https://nipa.example.com", v)
	require.Contains(t, msg.Text, "Alice Moreau asked you to release your lock on "+v.path+".")
	require.Contains(t, msg.Text, "Alice Moreau wrote:\n> Could you release this today?\n> I need it for the trailer build.\n")
	require.Contains(t, msg.HTML, "Could you release this today?<br>I need it for the trailer build.")

	v.message = "  "
	require.NotContains(t, lockRequestEmail(t, "https://nipa.example.com", v).Text, "wrote")
}

func TestSentEmailSubjectsAreOneCleanLine(t *testing.T) {
	const dirty = "Harbor\r\nBcc: x@evil.example\u202e\u2028end"
	const cleaned = "Harbor Bcc: x@evil.example end"
	v := sampleEmailTexts()
	v.title, v.path, v.org, v.person = dirty, dirty, dirty, dirty

	for name, tc := range map[string]struct {
		build emailBuilder
		want  string
	}{
		"merge request": {mergeRequestEmail(domain.WebhookEventMRCommentCreated), "[game] New comment !42: " + cleaned},
		"lock":          {lockRequestEmail, "[game] Release requested: " + cleaned},
		"invitation":    {invitationEmail, cleaned + " invited you to join " + cleaned + " on Nipa"},
		"maintenance":   {orgMaintenanceEmail(MaintenanceNoticeUpdated), "Maintenance updated: organization " + cleaned + " (acme)"},
	} {
		t.Run(name, func(t *testing.T) {
			// The builders also check that the stored delivery has this subject.
			require.Equal(t, tc.want, tc.build(t, "https://nipa.example.com", v).Subject)
		})
	}
}

func TestSentEmailSubjectsKeepOrdinaryText(t *testing.T) {
	v := sampleEmailTexts()
	v.title = "  Fix  <b> \"x\" & ünïcode 😀 "
	require.Equal(t, "[game] Merge request merged !42: "+v.title,
		mergeRequestEmail(domain.WebhookEventMRMerged)(t, "https://nipa.example.com", v).Subject)
}

func orgMaintenanceEmail(notice MaintenanceNotice) emailBuilder {
	return maintenanceEmail(notice, func(w *domain.MaintenanceWindow) {
		org := snow.ID(10)
		w.OrgID, w.OrgSlug = &org, "acme"
	})
}

func TestMaintenanceEmailDoesNotLinkTheOrganizationName(t *testing.T) {
	v := sampleEmailTexts()
	v.org = "evil.example"
	for _, notice := range []MaintenanceNotice{MaintenanceNoticeScheduled, MaintenanceNoticeUpdated, MaintenanceNoticeFinished} {
		t.Run(string(notice), func(t *testing.T) {
			msg := orgMaintenanceEmail(notice)(t, "https://nipa.test", v)
			require.Contains(t, msg.Subject, ": organization evil.example (acme)")
			for _, part := range []string{msg.Text, msg.HTML} {
				require.NotContains(t, part, "evil.example")
				require.Contains(t, part, "organization evil.\u200cexample (acme)")
			}
		})
	}
}
