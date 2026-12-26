package registration

import (
	"fmt"
	"net/url"

	"github.com/nipalab/nipa/internal/mail/layout"
)

// The copy of the onboarding emails. The recipient may not be the person who
// typed the address, so every footer says why the email arrived.

func waitlistJoinedEmail(baseURL, name, email string) layout.Email {
	return layout.Email{
		Subject:   "You're on the Nipa waitlist",
		Preheader: "We'll email you as soon as you can create your account.",
		Heading:   "You're on the waitlist",
		Name:      name,
		Intro: []layout.Paragraph{
			layout.Text("Thanks for your interest in Nipa. Sign-up is by invitation for now, so we've added you to the waitlist."),
			layout.Text("There's nothing else you need to do. We'll email you as soon as you can create your account."),
		},
		Detail: &layout.Detail{Label: "We'll write to", Value: email},
		List: &layout.List{
			Title: "About Nipa",
			Items: []layout.Item{
				{Title: "Version control for game studios and 3D teams", Text: "Code, models, textures and audio live in one central project."},
				{Title: "Made for large binary files", Text: "When a big file changes, only the parts that changed are uploaded."},
				{Title: "File locks", Text: "Lock a file while you work on it, so nobody else pushes changes to it."},
				{Title: "Desktop app and command line", Text: "Use whichever suits you. Both work with the same projects."},
			},
		},
		Footer: []string{
			fmt.Sprintf("You received this email because %s was added to the Nipa waitlist. If you didn't ask to join, you can ignore it.", email),
		},
		BaseURL: baseURL,
	}
}

// waitlistOpenEmail says that the address can sign up; allowlisted means that
// only this address can, because sign-up is still invite-only.
func waitlistOpenEmail(baseURL, name, email string, allowlisted bool) layout.Email {
	note := "It's the address you joined the waitlist with."
	if allowlisted {
		note = "Your invitation only works for this address."
	}
	return layout.Email{
		Subject:   "You can now create your Nipa account",
		Preheader: "Thanks for waiting. Sign up with the address this email was sent to.",
		Heading:   "Your Nipa account is ready to create",
		Name:      name,
		Intro: []layout.Paragraph{
			layout.Text("Thanks for waiting. You're off the waitlist and can sign up for Nipa now."),
			layout.Text("A quick reminder: Nipa is centralized version control for game studios and 3D teams. It handles large binary files, lets you lock a file while you work on it, and comes with a desktop app and a command line."),
		},
		Detail: &layout.Detail{Label: "Sign up with this address", Value: email, Note: note},
		Button: &layout.Button{Label: "Create your account", URL: layout.URL(baseURL, "/register")},
		List: &layout.List{
			Title:    "What happens next",
			Numbered: true,
			Items: []layout.Item{
				{Title: "Confirm your email", Text: "Enter your name and email, and we'll send you a link to choose your password."},
				{Title: "Name your workspace", Text: "You become its owner, so you can create projects and invite your team."},
				{Title: "Push your first files", Text: "Create a project, clone it with the desktop app or the nipa command line, then add your files and push."},
			},
		},
		Footer: []string{
			fmt.Sprintf("You received this email because %s was on the Nipa waitlist. If you didn't ask to join, you can ignore it.", email),
		},
		BaseURL: baseURL,
	}
}

func verificationEmail(baseURL, name, email, token string) layout.Email {
	return layout.Email{
		Subject:   "Confirm your email address",
		Preheader: "Choose a password to activate your Nipa account.",
		Heading:   "Confirm your email address",
		Name:      name,
		Intro: []layout.Paragraph{{
			{Text: "Confirm that "}, {Text: email, Strong: true}, {Text: " is your address and choose a password to activate your Nipa account."},
		}},
		Button: &layout.Button{
			Label: "Confirm email address",
			URL:   layout.URL(baseURL, "/verify?token="+url.QueryEscape(token)),
		},
		Notes: []string{
			fmt.Sprintf("This link works once and expires in %d hours. If it has expired, sign up again with the same address to get a new one.", int(verificationTTL().Hours())),
		},
		Footer: []string{
			fmt.Sprintf("You received this email because someone signed up for Nipa with %s. If it wasn't you, ignore this email and the account stays inactive.", email),
		},
		BaseURL: baseURL,
	}
}

func existingAccountEmail(baseURL, name, email string) layout.Email {
	return layout.Email{
		Subject:   "You already have a Nipa account",
		Preheader: "There's no need to sign up again. You can sign in.",
		Heading:   "You already have an account",
		Name:      name,
		Intro: []layout.Paragraph{
			{{Text: "Someone, probably you, tried to sign up for Nipa with "}, {Text: email, Strong: true}, {Text: ". That address already has an account, so you can sign in instead."}},
			layout.Text("We didn't create a second account, and nothing in your existing one has changed."),
		},
		Button: &layout.Button{Label: "Sign in", URL: layout.URL(baseURL, "/login")},
		Footer: []string{
			fmt.Sprintf("You received this email because %s was entered on the Nipa sign-up page. If it wasn't you, you can ignore it.", email),
		},
		BaseURL: baseURL,
	}
}
