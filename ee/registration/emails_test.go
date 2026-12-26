package registration

import (
	"html"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/nipalab/nipa/internal/domain"
	"github.com/nipalab/nipa/internal/mail/layout"
)

type emailCase struct {
	subject string
	path    string // the page the button opens; empty when there is no button
	build   func(baseURL, name, email string) layout.Email
}

func emailCases() map[string]emailCase {
	return map[string]emailCase{
		"waitlist-joined": {"You're on the Nipa waitlist", "", waitlistJoinedEmail},
		"waitlist-open": {"You can now create your Nipa account", "/register", func(baseURL, name, email string) layout.Email {
			return waitlistOpenEmail(baseURL, name, email, true)
		}},
		"confirm-email": {"Confirm your email address", "/verify?token=sample-token_0123456789", func(baseURL, name, email string) layout.Email {
			return verificationEmail(baseURL, name, email, "sample-token_0123456789")
		}},
		"already-registered": {"You already have a Nipa account", "/login", existingAccountEmail},
	}
}

func renderCase(t *testing.T, c emailCase, baseURL, name, email string) layout.Rendered {
	t.Helper()
	content := c.build(baseURL, name, email)
	require.Equal(t, c.subject, content.Subject)
	out, err := layout.Render(content)
	require.NoError(t, err)
	require.Less(t, len(out.HTML), 40*1024, "far below Gmail's clipping limit")
	return out
}

// Set NIPA_EMAIL_PREVIEW_DIR to also write the rendered emails to that directory.
func TestOnboardingEmails(t *testing.T) {
	for kind, c := range emailCases() {
		t.Run(kind, func(t *testing.T) {
			out := renderCase(t, c, "https://nipa.example.com/", "Dana", "dana@example.com")
			for _, part := range []string{out.Text, html.UnescapeString(out.HTML)} {
				require.Contains(t, part, "Hi Dana,")
				require.Contains(t, part, "dana@example.com")
				require.Contains(t, part, "You received this email because")
				require.NotContains(t, part, "example.com//")
				if c.path != "" {
					require.Contains(t, part, "https://nipa.example.com"+c.path)
				}
			}

			if dir := os.Getenv("NIPA_EMAIL_PREVIEW_DIR"); dir != "" {
				preview := renderCase(t, c, "https://nipalab.com", "Dana", "dana@example.com")
				require.NoError(t, os.WriteFile(filepath.Join(dir, kind+".html"), []byte(preview.HTML), 0o600))
				require.NoError(t, os.WriteFile(filepath.Join(dir, kind+".txt"), []byte(preview.Text), 0o600))
			}
		})
	}
}

func TestOnboardingEmailsUnusualInput(t *testing.T) {
	for kind, c := range emailCases() {
		t.Run(kind, func(t *testing.T) {
			out := renderCase(t, c, "https://nipa.example.com", "", "dana@example.com")
			require.Contains(t, out.Text, "\nHi,\n")
			require.Contains(t, out.HTML, ">Hi,</p>")

			out = renderCase(t, c, "https://nipa.example.com", "<script>x\r\nBcc: a", "a\n<img>@example.com")
			require.NotContains(t, out.HTML, "<script")
			require.NotContains(t, out.HTML, "<img")
			require.NotContains(t, out.Text, "\nBcc")

			longEmail := strings.Repeat("d", 300) + "@example.com"
			out = renderCase(t, c, "https://nipa.example.com", strings.Repeat("Dana ", 1000), longEmail)
			require.Contains(t, out.Text, longEmail)

			out = renderCase(t, c, "", "Dana", "dana@example.com")
			require.NotContains(t, out.HTML, "href=")
			require.Contains(t, out.Text, c.path)
		})
	}
}

func TestVerificationEmailTokenInBothParts(t *testing.T) {
	token, _, err := newVerificationToken()
	require.NoError(t, err)
	out, err := layout.Render(verificationEmail("https://nipa.example.com", "Dana", "dana@example.com", token))
	require.NoError(t, err)

	pattern := regexp.MustCompile(`token=([A-Za-z0-9_-]{16,})`)
	for _, part := range []string{out.Text, out.HTML} {
		match := pattern.FindStringSubmatch(part)
		require.Len(t, match, 2)
		require.Equal(t, token, match[1])
	}
	require.Contains(t, out.Text, "expires in 72 hours")
}

func TestWaitlistOpenEmailNamesTheInvitationOnlyWhenInviteOnly(t *testing.T) {
	env := newWaitlistEnv(t)
	entry := &domain.WaitlistEntry{ID: 1, Email: "dana@example.com"}

	delivery, err := env.waitlist.openDelivery(entry, time.Now())
	require.NoError(t, err)
	require.Contains(t, decodeDelivery(t, delivery), "Your invitation only works for this address")

	env.waitlist.WithInvites(env.invites, false)
	delivery, err = env.waitlist.openDelivery(entry, time.Now())
	require.NoError(t, err)
	require.NotContains(t, decodeDelivery(t, delivery), "invitation")
}
