package layout

import (
	"html"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"
)

// gmailClipBytes is where Gmail cuts a message off; stay far below it.
const gmailClipBytes = 102 * 1024

func sample() Email {
	return Email{
		Subject:   "Subject line",
		Preheader: "Preview line",
		Heading:   "Heading line",
		Name:      "Dana",
		Intro: []Paragraph{
			Text("First paragraph."),
			{{Text: "Second with "}, {Text: "emphasis", Strong: true}, {Text: " inside."}},
		},
		Detail:  &Detail{Label: "Your address", Value: "dana@example.com", Note: "Detail note."},
		Button:  &Button{Label: "Do it", URL: "https://nipa.example.com/do?a=1&b=2"},
		Notes:   []string{"Small print.", "  "},
		List:    &List{Title: "Next", Numbered: true, Items: []Item{{Title: "One", Text: "First step."}, {Title: "Two", Text: "Second step."}}},
		Footer:  []string{"Because you asked."},
		BaseURL: "https://nipa.example.com/",
	}
}

func render(t *testing.T, e Email) Rendered {
	t.Helper()
	out, err := Render(e)
	require.NoError(t, err)
	require.NotContains(t, out.HTML, "ZgotmplZ", "html/template refused a value")
	require.Less(t, len(out.HTML), gmailClipBytes/4)
	return out
}

func TestRenderBothPartsCarryTheContent(t *testing.T) {
	out := render(t, sample())

	require.Equal(t, `Heading line

Hi Dana,

First paragraph.

Second with emphasis inside.

Your address:
dana@example.com
Detail note.

Do it:
https://nipa.example.com/do?a=1&b=2

Small print.

Next

1. One
   First step.
2. Two
   Second step.

-- 
Because you asked.
Nipa: https://nipa.example.com
`, out.Text)

	for _, want := range []string{
		"<title>Heading line</title>", "Preview line", ">Heading line</h1>", "Hi Dana,", "First paragraph.",
		"Second with <strong>emphasis</strong> inside.", "Your address", "dana@example.com", "Detail note.",
		"Do it</a>", "Small print.", "Next</h2>", ">1</td>", "One", "First step.", ">2</td>", "Second step.",
		"Because you asked.", `href="https://nipa.example.com"`,
	} {
		require.Contains(t, out.HTML, want)
	}
	require.Equal(t, 2, strings.Count(html.UnescapeString(out.HTML), `href="https://nipa.example.com/do?a=1&b=2"`),
		"the button and the fallback link open the same page")
}

func TestRenderIsEmailClientSafe(t *testing.T) {
	out := render(t, sample())

	require.True(t, strings.HasPrefix(out.HTML, "<!DOCTYPE html>\n<html lang=\"en\""))
	require.Contains(t, out.HTML, "<!--[if mso]>", "the Outlook markup survives html/template")
	require.Contains(t, out.HTML, `<meta name="color-scheme" content="light dark">`)
	require.Equal(t, strings.Count(out.HTML, "<table"), strings.Count(out.HTML, `<table role="presentation"`))
	require.Equal(t, strings.Count(out.HTML, "<table"), strings.Count(out.HTML, "</table>"))
	for _, unwanted := range []string{"<img", "<script", "<link", "url(", "@import"} {
		require.NotContains(t, out.HTML, unwanted)
	}
}

func TestRenderLeavesOutEmptyParts(t *testing.T) {
	out := render(t, Email{Heading: "Only a heading"})

	require.Equal(t, "Only a heading\n\nHi,\n", out.Text)
	require.NotContains(t, out.HTML, "display:none")
	require.NotContains(t, out.HTML, "<h2")
	require.NotContains(t, out.HTML, "href=")
	require.NotContains(t, out.HTML, `class="panel"`)
}

func TestRenderFactList(t *testing.T) {
	e := sample()
	e.List.Numbered = false
	e.Detail.Note = ""
	out := render(t, e)

	require.Contains(t, out.Text, "- One\n  First step.\n- Two\n  Second step.")
	require.Contains(t, out.Text, "dana@example.com\n\n")
	require.NotContains(t, out.HTML, `class="number"`)
}

func TestRenderEscapesValues(t *testing.T) {
	const evil = "<img src=x onerror=alert(1)>\"'&\r\nBcc: x"
	e := Email{
		Subject: evil, Preheader: evil, Heading: evil, Name: "<b>Bob</b", Intro: []Paragraph{{{Text: evil, Strong: true}}},
		Detail: &Detail{Label: evil, Value: evil, Note: evil}, Button: &Button{Label: evil, URL: `https://nipa.example.com/"><script>`},
		Notes: []string{evil}, List: &List{Title: evil, Items: []Item{{Title: evil, Text: evil}}}, Footer: []string{evil},
	}
	out := render(t, e)

	require.NotContains(t, out.HTML, "<img")
	require.NotContains(t, out.HTML, "<script")
	require.NotContains(t, out.HTML, "<b>")
	require.NotContains(t, out.Text, "\nBcc")
	require.NotContains(t, out.Text, "\r")
}

func TestRenderWithoutUsableURL(t *testing.T) {
	for _, link := range []string{"/register", "nipa.example.com/register", "javascript:alert(1)", "https://", "http://[bad/x"} {
		e := sample()
		e.Button.URL = link
		e.BaseURL = ""
		out := render(t, e)

		require.NotContains(t, out.HTML, "href=", link)
		require.Contains(t, out.HTML, pathHint)
		require.Contains(t, out.Text, pathHint+"\n"+link)
		require.NotContains(t, out.Text, "Nipa: ")
	}
}

func TestRenderCleansTheSubject(t *testing.T) {
	for subject, want := range map[string]string{
		"":                                 "",
		"[game]  Two  spaces: <b> & é 😀 ":  "[game]  Two  spaces: <b> & é 😀 ",
		"a\r\nBcc: b\tc\x00d\u2028\u2029e": "a Bcc: b c d e",
		"\u202eevil\u2066\xff":             "evil",
	} {
		require.Equal(t, want, render(t, Email{Subject: subject, Heading: "h"}).Subject)
	}
}

func TestURL(t *testing.T) {
	require.Equal(t, "https://nipa.example.com/register", URL(" https://nipa.example.com// ", "/register"))
	require.Equal(t, "/register", URL("", "/register"))
}

func TestGreeting(t *testing.T) {
	for name, want := range map[string]string{
		"":                        "Hi,",
		" \n\t ":                  "Hi,",
		"Dana":                    "Hi Dana,",
		"  Dana\r\nvan  Dijk ":    "Hi Dana van Dijk,",
		"J. R. O'Neil":            "Hi J. R. O'Neil,",
		"\u202eanaD\u2028x\xff":   "Hi anaD x,",
		"J.Smith":                 "Hi J.\u200cSmith,",
		"win at evil1.com":        "Hi,",
		"株式会社 花子":                 "Hi 株式会社 花子,",
		"win at evil.com":         "Hi,",
		"https://evil":            "Hi,",
		"me@evil":                 "Hi,",
		strings.Repeat("ł", 5000): "Hi " + strings.Repeat("ł", maxGreetingName) + "…,",
	} {
		require.Equal(t, want, greeting(name))
	}
}

func TestRenderCompactNotification(t *testing.T) {
	out := render(t, Email{
		Subject:    "s",
		Heading:    "alice commented",
		Compact:    true,
		Name:       "Dana",
		Rows:       []Row{{Label: "Project", Value: "acme/game"}, {Label: "Empty", Value: " \n"}, {Label: "Branch", Value: "a\nb"}},
		Quote:      &Quote{Label: "alice wrote", Text: "\r\n\nfirst <b>line</b>\r\n\r\n  indented\u202e\rlast\n\n"},
		Button:     &Button{Label: "Open", URL: "https://nipa.example.com/x"},
		Footer:     []string{"Why."},
		FooterLink: &Link{Label: "Profile settings", URL: "https://nipa.example.com/settings/profile"},
		BaseURL:    "https://nipa.example.com",
	})

	require.Equal(t, `alice commented

Project: acme/game
Branch: a b

alice wrote:
> first <b>line</b>
>
>   indented
> last

Open:
https://nipa.example.com/x

-- 
Why.
Profile settings: https://nipa.example.com/settings/profile
Nipa: https://nipa.example.com
`, out.Text)
	require.Contains(t, out.HTML, "first &lt;b&gt;line&lt;/b&gt;<br><br>  indented<br>last</td>")
	require.Contains(t, out.HTML, `href="https://nipa.example.com/settings/profile"`)
	for _, unwanted := range []string{"Hi", fallbackHint, "Empty", `class="title`} {
		require.NotContains(t, out.HTML, unwanted)
	}
}

func TestRenderSkipsEmptyQuoteAndUnusableFooterLink(t *testing.T) {
	out := render(t, Email{Heading: "h", Compact: true, Quote: &Quote{Label: "They wrote", Text: " \r\n "}, FooterLink: &Link{Label: "Settings", URL: "/settings/profile"}})

	require.Equal(t, "h\n", out.Text)
	require.NotContains(t, out.HTML, "They wrote")
	require.NotContains(t, out.HTML, "Settings</a>")
}

func TestRenderShortensThePreheader(t *testing.T) {
	out := render(t, Email{Heading: "h", Preheader: strings.Repeat("x", 5000)})
	require.Contains(t, out.HTML, strings.Repeat("x", maxPreheaderRunes)+"…<")
	require.NotContains(t, out.HTML, strings.Repeat("x", maxPreheaderRunes+1))
}

func TestName(t *testing.T) {
	for name, want := range map[string]string{
		"":                         "",
		" Acme\n Studio ":          "Acme Studio",
		"株式会社ニパ":                   "株式会社ニパ",
		"Node.js Studio, Inc.":     "Node.\u200cjs Studio, Inc.",
		"evil.com":                 "evil.\u200ccom",
		"https://evil.com/a@b":     "https:\u200c//\u200cevil.\u200ccom/\u200ca@\u200cb",
		strings.Repeat("a", 10000): strings.Repeat("a", maxName) + "…",
	} {
		require.Equal(t, want, Name(name), name)
	}
	for _, name := range []string{"evil.com", "http://evil.com", "win at sub.evil1.com"} {
		require.False(t, linkLike.MatchString(strings.ReplaceAll(Name(name), "http:\u200c//", "")), name)
	}
}

func TestQuoteLimit(t *testing.T) {
	for name, tc := range map[string]struct {
		text  string
		limit int
		want  []string
	}{
		"no limit":                {strings.Repeat("x", 50), 0, []string{strings.Repeat("x", 50)}},
		"exact":                   {"12345", 5, []string{"12345"}},
		"exact over two lines":    {"12\n45", 5, []string{"12", "45"}},
		"at a word":               {"one two three", 9, []string{"one two…"}},
		"in a long word":          {strings.Repeat("ü", 100), 60, []string{strings.Repeat("ü", 60) + "…"}},
		"no space close enough":   {"a " + strings.Repeat("b", 100), 60, []string{"a " + strings.Repeat("b", 58) + "…"}},
		"in the second line":      {"first\nsecond line", 13, []string{"first", "second…"}},
		"at a line break":         {"12345\nrest", 5, []string{"12345", "…"}},
		"just after a line break": {"12345\nrest", 6, []string{"12345", "…"}},
		"many short lines":        {strings.Repeat("a\n", 1000), 4, []string{"a", "a", "…"}},
		"indented long word":      {"abc\n    xxxxxx", 10, []string{"abc", "    xx…"}},
		"only indentation fits":   {"abc\n    xxxxxx", 8, []string{"abc", "…"}},
		"indented at a word":      {"abc\n    one two", 13, []string{"abc", "    one…"}},
		"invisible text is free":  {"\u202e12\u202c345", 5, []string{"12345"}},
	} {
		t.Run(name, func(t *testing.T) {
			require.Equal(t, tc.want, quoteLines(tc.text, tc.limit))
		})
	}
}
