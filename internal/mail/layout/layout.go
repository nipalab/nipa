// Package layout renders Nipa's transactional emails. One Email value produces
// both the HTML and the plain-text part, so the two always say the same thing.
package layout

import (
	"bytes"
	_ "embed"
	"fmt"
	"html/template"
	"net/url"
	"regexp"
	"strings"
	"unicode"
	"unicode/utf8"
)

const (
	maxGreetingName   = 60
	maxName           = 80
	maxPreheaderRunes = 150
)

//go:embed email.html.tmpl
var htmlSource string

// html/template strips comments, so the Outlook-only markup and the padding
// that keeps body text out of the inbox preview are inserted as constants.
var htmlTemplate = template.Must(template.New("email").Funcs(template.FuncMap{
	"outlookHead": func() template.HTML {
		return `<!--[if mso]><xml><o:OfficeDocumentSettings xmlns:o="urn:schemas-microsoft-com:office:office"><o:PixelsPerInch>96</o:PixelsPerInch></o:OfficeDocumentSettings></xml><style>table{border-collapse:collapse;}td,p,a,h1,h2{font-family:'Segoe UI',Arial,sans-serif !important;}</style><![endif]-->`
	},
	"outlookOpen": func() template.HTML {
		return `<!--[if mso]><table role="presentation" width="600" align="center" cellpadding="0" cellspacing="0" border="0"><tr><td><![endif]-->`
	},
	"outlookClose": func() template.HTML {
		return `<!--[if mso]></td></tr></table><![endif]-->`
	},
	"inc": func(i int) int { return i + 1 },
	"previewPadding": func() template.HTML {
		return template.HTML(strings.Repeat("&#847;&zwnj;&nbsp;", 50)) //nolint:gosec // constant markup
	},
}).Parse(htmlSource))

// Span is a run of text inside a paragraph.
type Span struct {
	Text   string
	Strong bool
}

// Paragraph is one block of running text.
type Paragraph []Span

// Text returns a paragraph without emphasis.
func Text(text string) Paragraph { return Paragraph{{Text: text}} }

// Detail is a highlighted value the reader needs, such as an address.
type Detail struct {
	Label string
	Value string
	Note  string
}

// Row is one line of a facts panel, such as "Project: acme/game".
type Row struct {
	Label string
	Value string
}

// Quote is text somebody wrote; it keeps its line breaks.
type Quote struct {
	Label string
	Text  string
	// Limit cuts a longer text at that many characters, at the end of a line
	// or word when one is near. 0 keeps all of it.
	Limit int
}

// Link is a secondary link.
type Link struct {
	Label string
	URL   string
}

// Button is the single call to action. A URL that is not absolute http(s)
// (no base URL configured) is shown as a path instead of a dead button.
type Button struct {
	Label string
	URL   string
}

// List is a short list of steps (Numbered) or facts.
type List struct {
	Title    string
	Numbered bool
	Items    []Item
}

type Item struct {
	Title string
	Text  string
}

// Email is the content of one message. Heading is required; every other part
// is left out when empty. Values are plain text and are escaped on rendering.
type Email struct {
	Subject   string // not shown in the body; send Rendered.Subject
	Preheader string
	Heading   string
	// Compact is for frequent notifications: a smaller heading, no greeting
	// and no fallback link below the button.
	Compact    bool
	Name       string // recipient, for the greeting
	Intro      []Paragraph
	Detail     *Detail
	Rows       []Row // rows without a value are left out
	Quote      *Quote
	Button     *Button
	Notes      []string // small print directly below the button
	List       *List
	Footer     []string // why the reader got this email
	FooterLink *Link    // where to change that; left out without a usable URL
	BaseURL    string   // public web UI, linked in the footer
}

// Rendered holds the subject, safe to use as one header line, and the two
// bodies of a message.
type Rendered struct {
	Subject string
	Text    string
	HTML    string
}

type view struct {
	Email
	Greeting   string
	QuoteLines []string
	Link       bool // Button.URL can be opened
	SiteURL    string
	SiteName   string
}

// Render returns the HTML and plain-text parts of the email.
func Render(e Email) (Rendered, error) {
	v := newView(e)
	var buf bytes.Buffer
	if err := htmlTemplate.Execute(&buf, v); err != nil {
		return Rendered{}, fmt.Errorf("render email: %w", err)
	}
	return Rendered{Subject: cleanSubject(e.Subject), Text: renderText(v), HTML: buf.String()}, nil
}

// URL joins a path to the configured base URL.
func URL(baseURL, path string) string {
	return strings.TrimRight(strings.TrimSpace(baseURL), "/") + path
}

// newView cleans every value once, so both renderers see the same content.
func newView(e Email) view {
	v := view{Email: Email{
		Preheader: truncate(clean(e.Preheader), maxPreheaderRunes),
		Heading:   clean(e.Heading),
		Notes:     cleanAll(e.Notes),
		Footer:    cleanAll(e.Footer),
		Compact:   e.Compact,
	}}
	if !e.Compact {
		v.Greeting = greeting(e.Name)
	}
	for _, paragraph := range e.Intro {
		spans := make(Paragraph, 0, len(paragraph))
		for _, span := range paragraph {
			spans = append(spans, Span{Text: cleanSpan(span.Text), Strong: span.Strong})
		}
		v.Intro = append(v.Intro, spans)
	}
	if e.Detail != nil {
		v.Detail = &Detail{Label: clean(e.Detail.Label), Value: clean(e.Detail.Value), Note: clean(e.Detail.Note)}
	}
	for _, row := range e.Rows {
		if value := clean(row.Value); value != "" {
			v.Rows = append(v.Rows, Row{Label: clean(row.Label), Value: value})
		}
	}
	if e.Quote != nil {
		if lines := quoteLines(e.Quote.Text, e.Quote.Limit); len(lines) > 0 {
			v.Quote, v.QuoteLines = &Quote{Label: clean(e.Quote.Label)}, lines
		}
	}
	if e.FooterLink != nil {
		if _, ok := webHost(clean(e.FooterLink.URL)); ok {
			v.FooterLink = &Link{Label: clean(e.FooterLink.Label), URL: clean(e.FooterLink.URL)}
		}
	}
	if e.Button != nil {
		v.Button = &Button{Label: clean(e.Button.Label), URL: clean(e.Button.URL)}
		_, v.Link = webHost(v.Button.URL)
	}
	if e.List != nil {
		v.List = &List{Title: clean(e.List.Title), Numbered: e.List.Numbered}
		for _, item := range e.List.Items {
			v.List.Items = append(v.List.Items, Item{Title: clean(item.Title), Text: clean(item.Text)})
		}
	}
	if host, ok := webHost(URL(e.BaseURL, "")); ok {
		v.SiteName, v.SiteURL = host, URL(e.BaseURL, "")
	}
	return v
}

func webHost(raw string) (string, bool) {
	parsed, err := url.Parse(raw)
	if err != nil || (parsed.Scheme != "https" && parsed.Scheme != "http") || parsed.Hostname() == "" {
		return "", false
	}
	return parsed.Host, true
}

// linkLike matches what mail clients turn into a link by themselves.
var linkLike = regexp.MustCompile(`[/\\@]|[\pL\pN-]{2,}\.\pL{2,}`)

// greeting leaves out a name that looks like a link: anyone can type a name
// and someone else's address into the sign-up form.
func greeting(name string) string {
	name = clean(name)
	if name == "" || linkLike.MatchString(name) {
		return "Hi,"
	}
	return "Hi " + truncate(Name(name), maxGreetingName) + ","
}

var linkJoint = regexp.MustCompile(`([.:/\\@])(\S)`)

// Name prepares the name of a person or an organization, which its owner is
// free to choose, for display in an email. It shortens a very long name and
// puts an invisible non-joiner after the characters that hold a link together,
// so that mail clients do not turn "evil.example" into one while names such as
// "Node.js Studio" still read as written. Not for values the reader may copy,
// such as paths.
func Name(name string) string {
	return linkJoint.ReplaceAllString(truncate(clean(name), maxName), "$1\u200c$2")
}

func truncate(s string, limit int) string {
	if utf8.RuneCountInString(s) <= limit {
		return s
	}
	return strings.TrimSpace(string([]rune(s)[:limit])) + "…"
}

// quoteLines splits text into cleaned lines without blank ones at the ends. A
// text over the limit ends in "…".
func quoteLines(text string, limit int) []string {
	text = strings.NewReplacer("\r\n", "\n", "\r", "\n", "\u2028", "\n", "\u2029", "\n\n").Replace(text)
	lines := strings.Split(text, "\n")
	for i, line := range lines {
		lines[i] = strings.TrimRight(cleanSpan(line), " ")
	}
	for len(lines) > 0 && lines[0] == "" {
		lines = lines[1:]
	}
	for len(lines) > 0 && lines[len(lines)-1] == "" {
		lines = lines[:len(lines)-1]
	}
	if limit <= 0 {
		return lines
	}
	for i, line := range lines {
		size := utf8.RuneCountInString(line)
		if size > limit {
			return append(lines[:i], cutLine(line, limit)+"…")
		}
		limit -= size + 1 // the line break counts too
		if limit <= 0 && i < len(lines)-1 {
			return append(lines[:i+1], "…")
		}
	}
	return lines
}

// cutLine shortens a line to limit characters, at a space if one is among the
// last few and has text before it: indentation is no place to cut.
func cutLine(line string, limit int) string {
	const near = 40
	cut := string([]rune(line)[:limit])
	if space := strings.LastIndexByte(cut, ' '); strings.TrimSpace(cut[:max(space, 0)]) != "" && utf8.RuneCountInString(cut[space:]) <= near {
		cut = cut[:space]
	}
	return strings.TrimRight(cut, " ")
}

// clean puts a value on one line and drops characters that could reorder or
// hide the text around it.
func clean(s string) string { return strings.Join(strings.Fields(cleanSpan(s)), " ") }

var lineBreaks = regexp.MustCompile(`[\p{Cc}\x{2028}\x{2029}]+`)

// cleanSubject changes only what clean must remove. Spaces stay as typed:
// mail filters and conversation views compare subjects.
func cleanSubject(s string) string {
	return cleanSpan(lineBreaks.ReplaceAllString(s, " "))
}

// cleanSpan keeps outer spaces, which separate a span from its neighbors.
func cleanSpan(s string) string {
	return strings.Map(func(r rune) rune {
		switch {
		case unicode.IsControl(r), r == '\u2028', r == '\u2029':
			return ' '
		case unicode.Is(unicode.Bidi_Control, r):
			return -1
		}
		return r
	}, strings.ToValidUTF8(s, ""))
}

func cleanAll(values []string) []string {
	out := make([]string, 0, len(values))
	for _, value := range values {
		if value = clean(value); value != "" {
			out = append(out, value)
		}
	}
	return out
}
