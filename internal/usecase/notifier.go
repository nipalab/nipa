package usecase

import (
	"context"
	"fmt"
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

// NotifyEvent carries the resolved event context to the notifier.
type NotifyEvent struct {
	Event     string
	ProjectID snow.ID
	MR        *domain.MergeRequest
	Actor     snow.ID
	Envelope  webhook.Envelope
	Check     *domain.MergeRequestCheck
}

// EmailNotifier renders merge request notifications and queues them in the
// durable outbox. A nil notifier disables email; wiring is optional through
// HookEmitter.WithNotifier.
type EmailNotifier struct {
	outbox  notifierOutbox
	users   userLookup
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

func NewEmailNotifier(outbox notifierOutbox, users userLookup, mrs notifierMRRepository,
	reviews notifierReviewRepository, baseURL string, node snow.Node,
) *EmailNotifier {
	return &EmailNotifier{
		outbox:  outbox,
		users:   users,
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
	subject, rendered, err := n.render(event)
	if err != nil {
		return err
	}
	deliveries := make([]*domain.EmailDelivery, 0, len(recipients))
	for _, recipient := range recipients {
		deliveryID := n.node.Generate()
		root := n.threadRoot(event, recipient.ID)
		msg := mail.Message{
			To:      []string{recipient.Email},
			Subject: subject,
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
			Subject:       subject,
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

// recipients resolves the participant set of the event to deliverable users:
// the actor, users without an email, deleted users and users who opted out are
// skipped, duplicates collapse and the fan-out is capped.
func (n *EmailNotifier) recipients(ctx context.Context, event NotifyEvent) ([]*domain.User, error) {
	ids, err := n.recipientIDs(ctx, event)
	if err != nil {
		return nil, err
	}
	seen := make(map[snow.ID]struct{}, len(ids))
	recipients := make([]*domain.User, 0, len(ids))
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
		if user == nil || user.Deleted || !user.NotifyEmail || !mail.ValidAddress(user.Email) {
			continue
		}
		recipients = append(recipients, user)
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

// render builds the subject and the bodies, which are the same for every
// recipient of the event.
func (n *EmailNotifier) render(event NotifyEvent) (string, layout.Rendered, error) {
	words := notifierCopy[event.Event]
	mr := event.MR
	org, project := event.Envelope.Organization.Slug, event.Envelope.Project.Slug
	subject := fmt.Sprintf("[%s] %s !%d: %s", project, words.subject, mr.Number, mr.Title)

	content := layout.Email{
		Subject:   subject,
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
	if mr.SourceBranch != "" && mr.TargetBranch != "" {
		content.Rows = append(content.Rows,
			layout.Row{Label: "From branch", Value: mr.SourceBranch},
			layout.Row{Label: "Into branch", Value: mr.TargetBranch})
	}
	if link := n.mergeRequestURL(event); link != "" {
		content.Button = &layout.Button{Label: "View merge request", URL: link}
	}
	n.optOutFooter(&content, "You received this email because you take part in this merge request.")
	rendered, err := layout.Render(content)
	return subject, rendered, err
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
// Holders without a deliverable address or who opted out are skipped.
func (n *EmailNotifier) NotifyLockRequest(ctx context.Context, notice LockRequestNotice) error {
	holder, err := n.users.GetByID(ctx, notice.Lock.HeldBy)
	if err != nil {
		if domain.IsErrorNotFound(err) {
			return nil
		}
		return err
	}
	if holder == nil || holder.Deleted || !holder.NotifyEmail || !mail.ValidAddress(holder.Email) {
		return nil
	}
	org, project := notice.Envelope.Organization.Slug, notice.Envelope.Project.Slug
	subject := fmt.Sprintf("[%s] Release requested: %s", project, notice.Lock.Path)
	requester := actorName(notice.Envelope.Actor)
	content := layout.Email{
		Subject:   subject,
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
		Subject:   subject,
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
		Subject:       subject,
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
