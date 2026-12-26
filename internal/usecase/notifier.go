package usecase

import (
	"context"
	"fmt"
	"log/slog"
	"net/url"
	"strings"
	"time"

	"github.com/nipalab/nipa/internal/domain"
	"github.com/nipalab/nipa/internal/mail"
	"github.com/nipalab/nipa/internal/mail/layout"
	"github.com/nipalab/nipa/internal/snow"
	"github.com/nipalab/nipa/internal/webhook"
)

// notificationRecipientLimit caps how many recipients one event fans out to.
const notificationRecipientLimit = 200

// notificationQuoteLimit caps, in characters, how much of a comment or review
// an email quotes: every recipient's outbox row stores a copy.
const notificationQuoteLimit = 2000

//go:generate go run go.uber.org/mock/mockgen -source=$GOFILE -destination=notifier_mock_test.go -package=usecase
type notifierOutbox interface {
	Enqueue(ctx context.Context, deliveries []*domain.EmailDelivery) error
	// ThreadRecipients returns the users that already received a delivery for
	// the thread key.
	ThreadRecipients(ctx context.Context, projectID snow.ID, threadKey string) (map[snow.ID]struct{}, error)
}

type notifierMRRepository interface {
	ListAssigneesByMergeRequest(ctx context.Context, mergeRequestID int64) ([]domain.ReviewActor, error)
}

type notifierReviewRepository interface {
	ListReviewRequests(ctx context.Context, mergeRequestID int64) ([]*domain.MergeRequestReviewRequest, error)
	ListReviews(ctx context.Context, mergeRequestID int64) ([]*domain.MergeRequestReview, error)
	ListComments(ctx context.Context, mergeRequestID int64) ([]*domain.MergeRequestComment, error)
}

// notifierAccess tells what other accounts may see of a project.
type notifierAccess interface {
	AccountFilters(ctx context.Context, projectID snow.ID, permission domain.Permission) (AccountFilter, error)
}

// NotifyComment is the comment behind mr.comment_created.
type NotifyComment struct {
	Thread *domain.MergeRequestThread
	Body   string
	Reply  bool // answers an existing thread
}

// NotifyEvent carries the resolved event context to the notifier.
type NotifyEvent struct {
	Event     string
	ProjectID snow.ID
	MR        *domain.MergeRequest
	Actor     snow.ID
	Envelope  webhook.Envelope
	Check     *domain.MergeRequestCheck
	Comment   *NotifyComment
	Review    *domain.MergeRequestReview
}

// path is the file the event's comment is anchored to, or "".
func (e NotifyEvent) path() string {
	if e.Comment == nil || e.Comment.Thread == nil {
		return ""
	}
	return e.Comment.Thread.FilePath
}

// EmailNotifier renders merge request notifications and queues them in the
// durable outbox. A nil notifier disables email; wiring is optional through
// HookEmitter.WithNotifier.
type EmailNotifier struct {
	outbox  notifierOutbox
	users   userLookup
	access  notifierAccess
	mrs     notifierMRRepository
	reviews notifierReviewRepository
	baseURL string
	kick    dispatcherKicker
	now     func() time.Time
	node    snow.Node
}

type dispatcherKicker interface {
	Kick()
}

func NewEmailNotifier(outbox notifierOutbox, users userLookup, access notifierAccess, mrs notifierMRRepository,
	reviews notifierReviewRepository, baseURL string, node snow.Node,
) *EmailNotifier {
	return &EmailNotifier{
		outbox:  outbox,
		users:   users,
		access:  access,
		mrs:     mrs,
		reviews: reviews,
		baseURL: baseURL,
		now:     time.Now,
		node:    node,
	}
}

// WithKicker asks the outbox dispatcher to poll immediately after an enqueue.
func (n *EmailNotifier) WithKicker(kicker dispatcherKicker) *EmailNotifier {
	n.kick = kicker
	return n
}

// notifierEvents is the set of events that produce email.
var notifierEvents = map[string]bool{
	domain.WebhookEventMRCreated:         true,
	domain.WebhookEventMRReady:           true,
	domain.WebhookEventMRReviewRequested: true,
	domain.WebhookEventMRReviewSubmitted: true,
	domain.WebhookEventMRCommentCreated:  true,
	domain.WebhookEventMRSynchronized:    true,
	domain.WebhookEventMRMerged:          true,
	domain.WebhookEventMRClosed:          true,
	domain.WebhookEventMRReopened:        true,
	domain.WebhookEventMRCheckReported:   true,
}

// Wants reports whether the event produces email at all.
func (n *EmailNotifier) Wants(event string) bool {
	return notifierEvents[event]
}

// Notify resolves the participants of the event, renders one message per
// recipient and queues the deliveries in the outbox.
func (n *EmailNotifier) Notify(ctx context.Context, event NotifyEvent) error {
	if !n.Wants(event.Event) || event.MR == nil {
		return nil
	}
	if event.Event == domain.WebhookEventMRCheckReported &&
		(event.Check == nil || event.Check.State != domain.MergeRequestCheckFailed) {
		return nil
	}
	recipients, err := n.recipients(ctx, event)
	if err != nil {
		return err
	}
	if len(recipients) == 0 {
		return nil
	}
	threadKey := n.threadKey(event)
	existing, err := n.outbox.ThreadRecipients(ctx, event.ProjectID, threadKey)
	if err != nil {
		return err
	}
	// Rendered at most twice: with and without what was written about a path.
	variants := map[bool]layout.Rendered{}
	deliveries := make([]*domain.EmailDelivery, 0, len(recipients))
	for _, recipient := range recipients {
		rendered, ok := variants[recipient.seesPath]
		if !ok {
			if rendered, err = n.render(event, recipient.seesPath); err != nil {
				return err
			}
			variants[recipient.seesPath] = rendered
		}
		deliveryID := n.node.Generate()
		root := n.threadRoot(event, recipient.ID)
		msg := mail.Message{
			To:      []string{recipient.Email},
			Subject: rendered.Subject,
			Text:    rendered.Text,
			HTML:    rendered.HTML,
		}
		if _, seen := existing[recipient.ID]; seen {
			msg.MessageID = n.messageID(event, recipient.ID, deliveryID)
			msg.InReplyTo = root
			msg.References = []string{root}
		} else {
			msg.MessageID = root
		}
		body, err := mail.EncodeMessage(msg)
		if err != nil {
			return err
		}
		now := n.now()
		deliveries = append(deliveries, &domain.EmailDelivery{
			ID:            deliveryID,
			Event:         event.Event,
			ProjectID:     event.ProjectID,
			UserID:        recipient.ID,
			Email:         recipient.Email,
			Subject:       rendered.Subject,
			ThreadKey:     threadKey,
			Body:          body,
			State:         domain.EmailDeliveryPending,
			NextAttemptAt: &now,
		})
	}
	if err := n.outbox.Enqueue(ctx, deliveries); err != nil {
		return err
	}
	if n.kick != nil {
		n.kick.Kick()
	}
	return nil
}

// deliverable reports whether the account wants email and could sign in to see
// what the email is about.
func deliverable(user *domain.User) bool {
	return user != nil && !user.Deleted && user.EmailVerified && user.NotifyEmail && mail.ValidAddress(user.Email)
}

type notifyRecipient struct {
	*domain.User
	// seesPath allows showing the text and position of an inline comment.
	seesPath bool
}

// recipients resolves the participant set of the event to deliverable users
// who could open the merge request now: taking part once grants nothing. The
// actor and undeliverable users are skipped, duplicates collapse and the
// fan-out is capped. An account whose access cannot be determined is left out
// rather than failing the email of everybody else.
func (n *EmailNotifier) recipients(ctx context.Context, event NotifyEvent) ([]notifyRecipient, error) {
	ids, err := n.recipientIDs(ctx, event)
	if err != nil {
		return nil, err
	}
	seen := make(map[snow.ID]struct{}, len(ids))
	recipients := make([]notifyRecipient, 0, len(ids))
	var filterFor AccountFilter
	path := event.path()
	for _, id := range ids {
		if id == 0 || id == event.Actor {
			continue
		}
		if _, ok := seen[id]; ok {
			continue
		}
		seen[id] = struct{}{}
		user, err := n.users.GetByID(ctx, id)
		if err != nil {
			if domain.IsErrorNotFound(err) {
				continue
			}
			return nil, err
		}
		if !deliverable(user) {
			continue
		}
		if filterFor == nil {
			if filterFor, err = n.access.AccountFilters(ctx, event.ProjectID, domain.PermissionRead); err != nil {
				return nil, err
			}
		}
		filter, err := filterFor(ctx, user)
		if err != nil {
			if ctx.Err() != nil {
				return nil, err
			}
			slog.Warn("email recipient skipped: checking project access failed",
				"event", event.Event, "project", event.ProjectID, "user", id, "error", err)
			continue
		}
		if !filter.AllowsAny() {
			continue
		}
		recipients = append(recipients, notifyRecipient{User: user, seesPath: path == "" || filter.Allow(path)})
		if len(recipients) >= notificationRecipientLimit {
			break
		}
	}
	return recipients, nil
}

type participantSource func(*EmailNotifier, context.Context, *domain.MergeRequest) ([]snow.ID, error)

// eventParticipants lists, per event, who is notified besides the author.
var eventParticipants = func() map[string][]participantSource {
	reviewers := (*EmailNotifier).reviewerIDs
	submitters := (*EmailNotifier).reviewSubmitterIDs
	assignees := (*EmailNotifier).assigneeIDs
	commenters := (*EmailNotifier).commenterIDs
	return map[string][]participantSource{
		domain.WebhookEventMRCreated:         {reviewers, assignees},
		domain.WebhookEventMRReady:           {reviewers, assignees},
		domain.WebhookEventMRReviewRequested: {reviewers, assignees},
		domain.WebhookEventMRReviewSubmitted: {assignees, commenters},
		domain.WebhookEventMRCommentCreated:  {reviewers, submitters, assignees, commenters},
		domain.WebhookEventMRSynchronized:    {reviewers, submitters, assignees},
		domain.WebhookEventMRMerged:          {reviewers, submitters, assignees, commenters},
		domain.WebhookEventMRClosed:          {reviewers, submitters, assignees, commenters},
		domain.WebhookEventMRReopened:        {reviewers, submitters, assignees, commenters},
		domain.WebhookEventMRCheckReported:   {reviewers, submitters, assignees},
	}
}()

func (n *EmailNotifier) recipientIDs(ctx context.Context, event NotifyEvent) ([]snow.ID, error) {
	ids := []snow.ID{event.MR.CreatedBy}
	for _, source := range eventParticipants[event.Event] {
		more, err := source(n, ctx, event.MR)
		if err != nil {
			return nil, err
		}
		ids = append(ids, more...)
	}
	return ids, nil
}

func (n *EmailNotifier) reviewerIDs(ctx context.Context, mr *domain.MergeRequest) ([]snow.ID, error) {
	requests, err := n.reviews.ListReviewRequests(ctx, mr.ID)
	if err != nil {
		return nil, err
	}
	ids := make([]snow.ID, 0, len(requests))
	for _, request := range requests {
		ids = append(ids, request.Reviewer.UserID)
	}
	return ids, nil
}

// reviewSubmitterIDs lists everyone who ever reviewed the request, dismissed
// reviews included: submitting a review answers the reviewer's request.
func (n *EmailNotifier) reviewSubmitterIDs(ctx context.Context, mr *domain.MergeRequest) ([]snow.ID, error) {
	reviews, err := n.reviews.ListReviews(ctx, mr.ID)
	if err != nil {
		return nil, err
	}
	ids := make([]snow.ID, 0, len(reviews))
	for _, review := range reviews {
		ids = append(ids, review.Reviewer.UserID)
	}
	return ids, nil
}

func (n *EmailNotifier) assigneeIDs(ctx context.Context, mr *domain.MergeRequest) ([]snow.ID, error) {
	actors, err := n.mrs.ListAssigneesByMergeRequest(ctx, mr.ID)
	if err != nil {
		return nil, err
	}
	ids := make([]snow.ID, 0, len(actors))
	for _, actor := range actors {
		ids = append(ids, actor.UserID)
	}
	return ids, nil
}

func (n *EmailNotifier) commenterIDs(ctx context.Context, mr *domain.MergeRequest) ([]snow.ID, error) {
	comments, err := n.reviews.ListComments(ctx, mr.ID)
	if err != nil {
		return nil, err
	}
	ids := make([]snow.ID, 0, len(comments))
	for _, comment := range comments {
		ids = append(ids, comment.User.UserID)
	}
	return ids, nil
}

// notifierCopy holds the subject prefix and the heading of each event; the
// heading takes the actor and the merge request number.
var notifierCopy = map[string]struct{ subject, heading string }{
	domain.WebhookEventMRCreated:         {"Merge request opened", "%s opened merge request !%d"},
	domain.WebhookEventMRReady:           {"Merge request ready for review", "%s marked merge request !%d ready for review"},
	domain.WebhookEventMRReviewRequested: {"Review requested", "%s requested a review on merge request !%d"},
	domain.WebhookEventMRReviewSubmitted: {"Review submitted", "%s reviewed merge request !%d"},
	domain.WebhookEventMRCommentCreated:  {"New comment", "%s commented on merge request !%d"},
	domain.WebhookEventMRSynchronized:    {"New pushes", "%s pushed to merge request !%d"},
	domain.WebhookEventMRMerged:          {"Merge request merged", "%s merged merge request !%d"},
	domain.WebhookEventMRClosed:          {"Merge request closed", "%s closed merge request !%d"},
	domain.WebhookEventMRReopened:        {"Merge request reopened", "%s reopened merge request !%d"},
	domain.WebhookEventMRCheckReported:   {"Status check failed", "%s reported a failed status check on merge request !%d"},
}

var reviewVerdicts = map[string]string{
	domain.MergeRequestReviewApproved:         "Approved",
	domain.MergeRequestReviewChangesRequested: "Changes requested",
	domain.MergeRequestReviewCommented:        "Commented",
}

// render builds the subject and bodies. They are the same for every recipient,
// except that only those who can read the file see an inline comment on it.
func (n *EmailNotifier) render(event NotifyEvent, seesPath bool) (layout.Rendered, error) {
	words := notifierCopy[event.Event]
	mr := event.MR
	org, project := event.Envelope.Organization.Slug, event.Envelope.Project.Slug
	content := layout.Email{
		Subject:   fmt.Sprintf("[%s] %s !%d: %s", project, words.subject, mr.Number, mr.Title),
		Preheader: fmt.Sprintf("%s in %s/%s", mr.Title, org, project),
		Heading:   fmt.Sprintf(words.heading, actorName(event.Envelope.Actor), mr.Number),
		Compact:   true,
		Intro:     []layout.Paragraph{{{Text: mr.Title, Strong: true}}},
		Rows:      []layout.Row{{Label: "Project", Value: org + "/" + project}},
		BaseURL:   n.baseURL,
	}
	if event.Check != nil {
		content.Rows = append(content.Rows, layout.Row{Label: "Failed check", Value: event.Check.Name})
	}
	if event.Review != nil {
		content.Rows = append(content.Rows, layout.Row{Label: "Review", Value: reviewVerdicts[event.Review.State]})
		content.Quote = wroteQuote(event, "wrote", event.Review.Body)
	}
	if comment := event.Comment; comment != nil && seesPath {
		content.Rows = append(content.Rows, layout.Row{Label: "File", Value: commentPosition(comment.Thread)})
		verb := "wrote"
		if comment.Reply {
			verb = "replied"
		}
		content.Quote = wroteQuote(event, verb, comment.Body)
	}
	if mr.SourceBranch != "" && mr.TargetBranch != "" {
		content.Rows = append(content.Rows,
			layout.Row{Label: "From branch", Value: mr.SourceBranch},
			layout.Row{Label: "Into branch", Value: mr.TargetBranch})
	}
	if link := n.mergeRequestURL(event); link != "" {
		content.Button = &layout.Button{Label: "View merge request", URL: link}
	}
	n.optOutFooter(&content, "You received this email because you take part in this merge request.")
	return layout.Render(content)
}

// wroteQuote quotes what the actor wrote; the button leads to the rest of a
// text over the limit.
func wroteQuote(event NotifyEvent, verb, text string) *layout.Quote {
	return &layout.Quote{Label: actorName(event.Envelope.Actor) + " " + verb, Text: text, Limit: notificationQuoteLimit}
}

// commentPosition names the file and line of an inline comment. A line that
// only the old version has is marked, because its number counts there.
func commentPosition(thread *domain.MergeRequestThread) string {
	switch {
	case thread == nil || thread.IsTopLevel():
		return ""
	case thread.NewLine != nil:
		return fmt.Sprintf("%s, line %d", thread.FilePath, *thread.NewLine)
	case thread.OldLine != nil:
		return fmt.Sprintf("%s, line %d (old version)", thread.FilePath, *thread.OldLine)
	}
	return thread.FilePath
}

// optOutFooter says why the email came and where notify_email is turned off.
func (n *EmailNotifier) optOutFooter(content *layout.Email, reason string) {
	content.Footer = []string{reason + " You can turn off email notifications in your Nipa profile settings."}
	content.FooterLink = &layout.Link{Label: "Profile settings", URL: layout.URL(n.baseURL, "/settings/profile")}
}

func actorName(actor webhook.Actor) string {
	if name := layout.Name(actor.Username); name != "" {
		return name
	}
	return "Someone"
}

func (n *EmailNotifier) mergeRequestURL(event NotifyEvent) string {
	base := strings.TrimRight(strings.TrimSpace(n.baseURL), "/")
	if base == "" {
		return ""
	}
	return fmt.Sprintf("%s/%s/%s/merges/%d", base,
		event.Envelope.Organization.Slug, event.Envelope.Project.Slug, event.MR.Number)
}

// messageHost is the domain used in generated Message-IDs.
func (n *EmailNotifier) messageHost() string {
	if parsed, err := url.Parse(n.baseURL); err == nil && parsed.Hostname() != "" {
		return parsed.Hostname()
	}
	return "nipa.local"
}

// threadKey identifies the outbox thread of one merge request.
func (n *EmailNotifier) threadKey(event NotifyEvent) string {
	return fmt.Sprintf("%s/%s/mr%d", event.Envelope.Organization.Slug, event.Envelope.Project.Slug, event.MR.Number)
}

// threadRoot is the Message-ID of the first notification sent to one
// recipient about one merge request; replies from that recipient reference it.
// The recipient is part of the id so distinct emails never share a Message-ID.
func (n *EmailNotifier) threadRoot(event NotifyEvent, recipient snow.ID) string {
	return fmt.Sprintf("<nipa-%s-%s-mr%d-%s@%s>", event.Envelope.Organization.Slug,
		event.Envelope.Project.Slug, event.MR.Number, recipient.Base36(), n.messageHost())
}

func (n *EmailNotifier) messageID(event NotifyEvent, recipient, delivery snow.ID) string {
	return fmt.Sprintf("<nipa-%s-%s-mr%d-%s-%s@%s>", event.Envelope.Organization.Slug,
		event.Envelope.Project.Slug, event.MR.Number, recipient.Base36(), delivery.Base36(), n.messageHost())
}

// NotifyLockRequest emails the holder of a lock that someone asked for it.
// Holders without a deliverable address, who opted out or who can no longer
// read the locked path are skipped.
func (n *EmailNotifier) NotifyLockRequest(ctx context.Context, notice LockRequestNotice) error {
	holder, err := n.users.GetByID(ctx, notice.Lock.HeldBy)
	if err != nil {
		if domain.IsErrorNotFound(err) {
			return nil
		}
		return err
	}
	if !deliverable(holder) {
		return nil
	}
	filterFor, err := n.access.AccountFilters(ctx, notice.ProjectID, domain.PermissionRead)
	if err != nil {
		return err
	}
	filter, err := filterFor(ctx, holder)
	if err != nil {
		return err
	}
	if !filter.Allow(notice.Lock.Path) {
		return nil
	}
	org, project := notice.Envelope.Organization.Slug, notice.Envelope.Project.Slug
	requester := actorName(notice.Envelope.Actor)
	content := layout.Email{
		Subject:   fmt.Sprintf("[%s] Release requested: %s", project, notice.Lock.Path),
		Preheader: fmt.Sprintf("%s in %s/%s", notice.Lock.Path, org, project),
		Heading:   "Lock release requested",
		Compact:   true,
		Intro: []layout.Paragraph{{
			{Text: requester + " asked you to release your lock on "}, {Text: notice.Lock.Path, Strong: true}, {Text: "."},
		}},
		Rows:    []layout.Row{{Label: "Project", Value: org + "/" + project}},
		Quote:   &layout.Quote{Label: requester + " wrote", Text: notice.Request.Message},
		BaseURL: n.baseURL,
	}
	if strings.TrimSpace(n.baseURL) != "" {
		content.Button = &layout.Button{Label: "Open the locks", URL: layout.URL(n.baseURL, fmt.Sprintf("/%s/%s/locks", org, project))}
	}
	n.optOutFooter(&content, "You received this email because you hold this lock.")
	rendered, err := layout.Render(content)
	if err != nil {
		return err
	}
	deliveryID := n.node.Generate()
	body, err := mail.EncodeMessage(mail.Message{
		To:        []string{holder.Email},
		Subject:   rendered.Subject,
		Text:      rendered.Text,
		HTML:      rendered.HTML,
		MessageID: fmt.Sprintf("<nipa-%s-%s-lockreq-%s@%s>", org, project, deliveryID.Base36(), n.messageHost()),
	})
	if err != nil {
		return err
	}
	now := n.now()
	err = n.outbox.Enqueue(ctx, []*domain.EmailDelivery{{
		ID:            deliveryID,
		Event:         domain.WebhookEventLockReleaseRequested,
		ProjectID:     notice.ProjectID,
		UserID:        holder.ID,
		Email:         holder.Email,
		Subject:       rendered.Subject,
		ThreadKey:     fmt.Sprintf("%s/%s/lock%s", org, project, notice.Lock.ID.Base36()),
		Body:          body,
		State:         domain.EmailDeliveryPending,
		NextAttemptAt: &now,
	}})
	if err != nil {
		return err
	}
	if n.kick != nil {
		n.kick.Kick()
	}
	return nil
}
