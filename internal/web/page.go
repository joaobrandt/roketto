package web

import (
	"slices"
	"strings"

	"github.com/joaobrandt/roketto/internal/download"
	"github.com/joaobrandt/roketto/internal/zlib"
)

// page is everything the template renders, with each control's choices
// already marked selected so the template only has to lay them out.
type page struct {
	Query       string
	Placeholder string
	Fields      []choice
	Languages   multiChoice
	Formats     multiChoice
	Sorts       []choice
	OptionsOpen bool // the options panel starts open when the options differ from the defaults
	Filtered    bool // some option narrows the search, even if only by default
	Densities   []density

	Searched bool
	Books    []zlib.Book
	NextPage string // the URL of the results' next page, if there is one
	Err      string

	launches map[string]launch // by MD5
}

// Launched reports whether any book has been launched, so that the page shows
// the launches status, and keeps its place, from the start.
func (p page) Launched() bool {
	return len(p.launches) > 0
}

// Launch is how the book with the given MD5 stands: launched, or not yet.
func (p page) Launch(md5 string) launch {
	if l, ok := p.launches[md5]; ok {
		return l
	}
	return newLaunch(download.Job{})
}

// choice is an option as rendered, knowing whether it is selected.
type choice struct {
	option
	Selected bool
}

// multiChoice is a control that takes several values, rendered as a dropdown
// of checkboxes.
type multiChoice struct {
	Name    string // form parameter
	Label   string
	Empty   string // summary shown when nothing is checked
	Choices []choice
}

// Summary names the checked choices, or Empty when there are none.
func (m multiChoice) Summary() string {
	var labels []string
	for _, c := range m.Choices {
		if c.Selected {
			labels = append(labels, c.Label)
		}
	}
	if len(labels) == 0 {
		return m.Empty
	}
	return strings.Join(labels, ", ")
}

func newPage(f form, d Defaults) page {
	return page{
		Query:       f.Q,
		Placeholder: placeholders[f.Field],
		Fields:      choices(fields, f.Field),
		Languages:   multiChoice{"lang", "Language", "Any", choices(languages, f.Languages...)},
		Formats:     multiChoice{"format", "Formats", "Any", choices(formats, f.Formats...)},
		Sorts:       choices(sorts, f.Sort),
		OptionsOpen: !sameSet(f.Languages, d.Languages) || !sameSet(f.Formats, d.Formats),
		Filtered:    len(f.Languages) > 0 || len(f.Formats) > 0,
		Densities:   densities,
		launches:    map[string]launch{},
	}
}

func choices(opts []option, selected ...string) []choice {
	out := make([]choice, len(opts))
	for i, o := range opts {
		out[i] = choice{o, slices.Contains(selected, o.Value)}
	}
	return out
}
