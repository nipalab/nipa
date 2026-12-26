package usecase

import (
	"context"
	"fmt"
	"net/url"
	"strings"
	"time"

	"github.com/nipalab/nipa/internal/domain"
	imail "github.com/nipalab/nipa/internal/mail"
	"github.com/nipalab/nipa/internal/mail/layout"
	"github.com/nipalab/nipa/internal/maintenance"
	"github.com/nipalab/nipa/internal/snow"
)

const maintenanceEventPrefix = "maintenance."

// MaintenanceEmailer queues maintenance announcements in the email outbox.
// They are service notices: they ignore the notification opt-out.
type MaintenanceEmailer struct {
	outbox  notifierOutbox
	node    snow.Node
	baseURL string
	kick    dispatcherKicker
	now     func() time.Time
}

func NewMaintenanceEmailer(outbox notifierOutbox, node snow.Node, baseURL string) *MaintenanceEmailer {
	return &MaintenanceEmailer{outbox: outbox, node: node, baseURL: baseURL, now: time.Now}
}

func (m *MaintenanceEmailer) WithKicker(kicker dispatcherKicker) *MaintenanceEmailer {
	m.kick = kicker
	return m
}

func (m *MaintenanceEmailer) Kick() {
	if m.kick != nil {
		m.kick.Kick()
	}
}

func (m *MaintenanceEmailer) Announce(ctx context.Context, a MaintenanceAnnouncement) (int, error) {
	recipients := dedupeMaintenanceRecipients(a.Recipients)
	if len(recipients) == 0 {
		return 0, nil
	}
	var projectID snow.ID
	if a.Window.ProjectID != nil {
		projectID = *a.Window.ProjectID
	}
	threadKey := "maintenance:" + a.Window.ID.Base36()
	seen, err := m.outbox.ThreadRecipients(ctx, projectID, threadKey)
	if err != nil {
		return 0, err
	}
	now := m.now()
	rendered, err := m.render(a, now)
	if err != nil {
		return 0, err
	}
	host := m.messageHost()
	deliveries := make([]*domain.EmailDelivery, 0, len(recipients))
	for _, r := range recipients {
		id := m.node.Generate()
		root := fmt.Sprintf("<nipa-maintenance-%s-%s@%s>", a.Window.ID.Base36(), r.UserID.Base36(), host)
		msg := imail.Message{To: []string{r.Email}, Subject: rendered.Subject, Text: rendered.Text, HTML: rendered.HTML, MessageID: root}
		if _, ok := seen[r.UserID]; ok {
			msg.MessageID = fmt.Sprintf("<nipa-maintenance-%s-%s-%s@%s>", a.Window.ID.Base36(), r.UserID.Base36(), id.Base36(), host)
			msg.InReplyTo = root
			msg.References = []string{root}
		}
		body, err := imail.EncodeMessage(msg)
		if err != nil {
			return 0, err
		}
		deliveries = append(deliveries, &domain.EmailDelivery{
			ID:            id,
			Event:         maintenanceEventPrefix + string(a.Notice),
			ProjectID:     projectID,
			UserID:        r.UserID,
			Email:         r.Email,
			Subject:       rendered.Subject,
			ThreadKey:     threadKey,
			Body:          body,
			State:         domain.EmailDeliveryPending,
			NextAttemptAt: &now,
		})
	}
	if err := m.outbox.Enqueue(ctx, deliveries); err != nil {
		return 0, err
	}
	return len(deliveries), nil
}

func dedupeMaintenanceRecipients(in []domain.MaintenanceRecipient) []domain.MaintenanceRecipient {
	ids := make(map[snow.ID]struct{}, len(in))
	emails := make(map[string]struct{}, len(in))
	out := make([]domain.MaintenanceRecipient, 0, len(in))
	for _, r := range in {
		r.Email = strings.TrimSpace(r.Email)
		email := strings.ToLower(r.Email)
		if !imail.ValidAddress(r.Email) {
			continue
		}
		if _, ok := ids[r.UserID]; ok {
			continue
		}
		if _, ok := emails[email]; ok {
			continue
		}
		ids[r.UserID], emails[email] = struct{}{}, struct{}{}
		out = append(out, r)
	}
	return out
}

var maintenanceModeTexts = map[string]struct{ name, effect string }{
	string(maintenance.ReadOnly): {"Read-only", "During maintenance you can sign in, browse, clone and update; pushes, locks, merge requests and other changes are refused."},
	string(maintenance.Full):     {"Closed", "During maintenance you can sign in, but reading and changing data are refused."},
	string(maintenance.Frozen):   {"Frozen while the database is moved", "During maintenance, signed-in sessions can still read; signing in and every change are refused."},
}

func (m *MaintenanceEmailer) render(a MaintenanceAnnouncement, now time.Time) (layout.Rendered, error) {
	w := a.Window
	subjectScope := maintenanceScopeText(w, a.OrgName)
	scope := maintenanceScopeText(w, layout.Name(a.OrgName))
	content := layout.Email{
		Compact: true,
		Quote:   &layout.Quote{Label: "Message", Text: w.Message},
		Footer:  []string{maintenanceReason(w) + " Maintenance notices are sent even when email notifications are off."},
		BaseURL: m.baseURL,
	}
	switch {
	case a.Notice == MaintenanceNoticeFinished:
		content.Subject = "Maintenance finished: " + subjectScope
		content.Heading = "Maintenance has ended"
	case a.Notice == MaintenanceNoticeUpdated:
		content.Subject = "Maintenance updated: " + subjectScope
		content.Heading = "Maintenance was updated"
	case !w.StartsAt.After(now):
		content.Subject = "Maintenance started: " + subjectScope
		content.Heading = "Maintenance has started"
	default:
		content.Subject = "Maintenance scheduled: " + subjectScope
		content.Heading = "Maintenance is scheduled"
	}
	content.Preheader = "This applies to " + scope + "."
	if a.Notice == MaintenanceNoticeFinished {
		content.Intro = []layout.Paragraph{layout.Text("Maintenance of " + scope + " has ended.")}
	} else {
		mode, ok := maintenanceModeTexts[w.Mode]
		if ok {
			content.Intro = []layout.Paragraph{layout.Text(mode.effect)}
		} else {
			mode.name = w.Mode
		}
		end := "Not announced"
		if w.EndsAt != nil {
			end = mailTime(*w.EndsAt)
		}
		content.Preheader = "Starts " + mailTime(w.StartsAt) + ". " + content.Preheader
		content.Rows = []layout.Row{
			{Label: "Applies to", Value: scope},
			{Label: "Mode", Value: mode.name},
			{Label: "Starts", Value: mailTime(w.StartsAt)},
			{Label: "Estimated end", Value: end},
		}
		content.Notes = []string{"The end is an estimate: maintenance ends when an administrator ends it."}
	}
	if link := m.link(w); link != "" {
		content.Button = &layout.Button{Label: "Open Nipa", URL: link}
	}
	return layout.Render(content)
}

// maintenanceReason mirrors how the recipients of each scope are chosen.
func maintenanceReason(w domain.MaintenanceWindow) string {
	switch {
	case w.ProjectID != nil:
		return "You received this email because you administer this project or its organization."
	case w.OrgID != nil:
		return "You received this email because you own this organization or administer one of its projects."
	default:
		return "You received this email because you own an organization on this server."
	}
}

func maintenanceScopeText(w domain.MaintenanceWindow, orgName string) string {
	switch {
	case w.ProjectID != nil:
		return fmt.Sprintf("project %s/%s", w.OrgSlug, w.ProjectSlug)
	case w.OrgID != nil:
		if orgName != "" && orgName != w.OrgSlug {
			return fmt.Sprintf("organization %s (%s)", orgName, w.OrgSlug)
		}
		return "organization " + w.OrgSlug
	default:
		return "the Nipa server"
	}
}

// mailTime is how emails show a moment, whatever the zone of the reader.
func mailTime(t time.Time) string {
	return t.UTC().Format("Mon 2 Jan 2006 15:04 UTC")
}

func (m *MaintenanceEmailer) link(w domain.MaintenanceWindow) string {
	base := strings.TrimRight(strings.TrimSpace(m.baseURL), "/")
	switch {
	case base == "":
		return ""
	case w.ProjectID != nil:
		return base + "/" + url.PathEscape(w.OrgSlug) + "/" + url.PathEscape(w.ProjectSlug)
	case w.OrgID != nil:
		return base + "/" + url.PathEscape(w.OrgSlug)
	default:
		return base + "/"
	}
}

func (m *MaintenanceEmailer) messageHost() string {
	if parsed, err := url.Parse(m.baseURL); err == nil && parsed.Hostname() != "" {
		return parsed.Hostname()
	}
	return "nipa.local"
}
