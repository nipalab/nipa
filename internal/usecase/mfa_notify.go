package usecase

import (
	"context"
	"time"

	"github.com/nipalab/nipa/internal/domain"
	imail "github.com/nipalab/nipa/internal/mail"
	"github.com/nipalab/nipa/internal/mail/layout"
	"github.com/nipalab/nipa/internal/obs"
	"github.com/nipalab/nipa/internal/snow"
)

const mfaNoticeEvent = "user.mfa"

// MFAMailer tells the account owner about changes to their second factor.
// These are security notices: they ignore the notification opt-out.
type MFAMailer struct {
	outbox  invitationOutbox
	node    snow.Node
	baseURL string
	kick    dispatcherKicker
	now     func() time.Time
}

func NewMFAMailer(outbox invitationOutbox, node snow.Node, baseURL string) *MFAMailer {
	return &MFAMailer{outbox: outbox, node: node, baseURL: baseURL, now: time.Now}
}

func (m *MFAMailer) WithKicker(kicker dispatcherKicker) *MFAMailer {
	m.kick = kicker
	return m
}

var mfaNoticeTexts = map[string]struct{ subject, body string }{
	MFANoticeEnabled: {
		"Two-factor authentication was turned on",
		"Two-factor authentication was turned on for your Nipa account. Signing in with a password now also asks for a code from your authenticator app.",
	},
	MFANoticeDisabled: {
		"Two-factor authentication was turned off",
		"Two-factor authentication was turned off for your Nipa account. Signing in with a password no longer asks for a code.",
	},
	MFANoticeResetByAdmin: {
		"An administrator turned off two-factor authentication",
		"An administrator turned off two-factor authentication for your Nipa account. Signing in with a password no longer asks for a code.",
	},
	MFANoticeRecoveryCodeUsed: {
		"A recovery code was used",
		"One of the recovery codes of your Nipa account was just used. Each code works once.",
	},
}

func (m *MFAMailer) NotifyMFA(ctx context.Context, user *domain.User, notice string) {
	text, ok := mfaNoticeTexts[notice]
	if !ok || user == nil || !imail.ValidAddress(user.Email) {
		return
	}
	if err := m.enqueue(ctx, user, text.subject, text.body); err != nil {
		obs.Log(ctx).Warn("queue two-factor notice failed", "user", user.ID.Base36(), "notice", notice, "error", err)
		return
	}
	if m.kick != nil {
		m.kick.Kick()
	}
}

func (m *MFAMailer) enqueue(ctx context.Context, user *domain.User, subject, body string) error {
	now := m.now()
	warning := "If this was not you, change your password and contact your administrator."
	rendered, err := layout.Render(layout.Email{
		Subject:   subject,
		Preheader: warning,
		Heading:   subject,
		Name:      user.Name,
		Intro: []layout.Paragraph{
			layout.Text(body),
			{{Text: warning, Strong: true}},
		},
		Rows: []layout.Row{
			{Label: "Account", Value: user.Email},
			{Label: "Time", Value: mailTime(now)},
		},
		Button:  &layout.Button{Label: "Review your security settings", URL: layout.URL(m.baseURL, "/settings/profile?tab=security")},
		Footer:  []string{"You received this email because it concerns the security of your Nipa account. These notices are sent even when email notifications are off."},
		BaseURL: m.baseURL,
	})
	if err != nil {
		return err
	}
	encoded, err := imail.EncodeMessage(imail.Message{
		To:      []string{user.Email},
		Subject: rendered.Subject,
		Text:    rendered.Text,
		HTML:    rendered.HTML,
	})
	if err != nil {
		return err
	}
	return m.outbox.Enqueue(ctx, []*domain.EmailDelivery{{
		ID:            m.node.Generate(),
		Event:         mfaNoticeEvent,
		UserID:        user.ID,
		Email:         user.Email,
		Subject:       rendered.Subject,
		Body:          encoded,
		State:         domain.EmailDeliveryPending,
		NextAttemptAt: &now,
	}})
}
