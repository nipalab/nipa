package layout

import (
	"fmt"
	"strings"
)

// Shared by both parts.
const (
	fallbackHint = "Button not working? Copy this link into your browser:"
	pathHint     = "Open this page on your Nipa server:"
)

func (v view) FallbackHint() string { return fallbackHint }
func (v view) PathHint() string     { return pathHint }

// renderText lays the content out in blocks separated by blank lines. Lines
// are not wrapped: clients wrap to the window, and links stay whole.
func renderText(v view) string {
	blocks := []string{v.Heading}
	if v.Greeting != "" {
		blocks = append(blocks, v.Greeting)
	}
	for _, paragraph := range v.Intro {
		var line strings.Builder
		for _, span := range paragraph {
			line.WriteString(span.Text)
		}
		blocks = append(blocks, line.String())
	}
	if v.Detail != nil {
		block := v.Detail.Label + ":\n" + v.Detail.Value
		if v.Detail.Note != "" {
			block += "\n" + v.Detail.Note
		}
		blocks = append(blocks, block)
	}
	if len(v.Rows) > 0 {
		lines := make([]string, 0, len(v.Rows))
		for _, row := range v.Rows {
			lines = append(lines, row.Label+": "+row.Value)
		}
		blocks = append(blocks, strings.Join(lines, "\n"))
	}
	if v.Quote != nil {
		blocks = append(blocks, v.Quote.Label+":\n"+quoteText(v.QuoteLines))
	}
	if v.Button != nil {
		label := v.Button.Label + ":"
		if !v.Link {
			label = pathHint
		}
		blocks = append(blocks, label+"\n"+v.Button.URL)
	}
	blocks = append(blocks, v.Notes...)
	if v.List != nil {
		blocks = append(blocks, listText(v.List))
	}
	footer := v.Footer[:len(v.Footer):len(v.Footer)]
	if v.FooterLink != nil {
		footer = append(footer, v.FooterLink.Label+": "+v.FooterLink.URL)
	}
	if v.SiteURL != "" {
		footer = append(footer, "Nipa: "+v.SiteURL)
	}
	if len(footer) > 0 {
		// "-- " is the signature separator, which clients dim or fold.
		blocks = append(blocks, "-- \n"+strings.Join(footer, "\n"))
	}
	return strings.Join(blocks, "\n\n") + "\n"
}

func listText(list *List) string {
	lines := []string{list.Title, ""}
	for i, item := range list.Items {
		marker := "-"
		if list.Numbered {
			marker = fmt.Sprintf("%d.", i+1)
		}
		indent := strings.Repeat(" ", len(marker)+1)
		lines = append(lines, marker+" "+item.Title, indent+item.Text)
	}
	return strings.Join(lines, "\n")
}

func quoteText(lines []string) string {
	quoted := make([]string, 0, len(lines))
	for _, line := range lines {
		quoted = append(quoted, strings.TrimRight("> "+line, " "))
	}
	return strings.Join(quoted, "\n")
}
