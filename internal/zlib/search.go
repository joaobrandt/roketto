package zlib

import (
	"context"
	"fmt"
	"net/http"
	"net/url"
	"regexp"
	"strconv"
	"strings"
)

// pageSize is the hits asked for per page of results.
const pageSize = 50

var (
	md5Pattern  = regexp.MustCompile(`^[0-9a-f]{32}$`)
	yearPattern = regexp.MustCompile(`^[0-9]{1,4}$`)
)

// Search returns the page of downloadable files matching q that q asks for. A
// query that matches nothing returns no books and no error.
func (c *Client) Search(ctx context.Context, q Query) (Results, error) {
	text := strings.TrimSpace(q.Text)
	if text == "" {
		return Results{}, ErrEmptyQuery
	}
	form := url.Values{
		"message": {text},
		"limit":   {strconv.Itoa(pageSize)},
		"page":    {strconv.Itoa(max(q.Page, 1))},
	}
	if len(q.Formats) > 0 {
		form["extensions[]"] = q.Formats
	}
	if len(q.Languages) > 0 {
		form["languages[]"] = q.Languages
	}
	if q.Sort != "" {
		form.Set("order", q.Sort)
	}
	// The search answers only requests that say they come from the app: any
	// other gets a 429 and an empty page.
	header := http.Header{"Source": {"android"}}

	var res Results
	err := c.onMirrors(ctx, func(base string) error {
		var answer searchAnswer
		if err := c.authed(ctx, base, http.MethodPost, "/eapi/book/search", form, header, &answer); err != nil {
			return err
		}
		res = answer.results(base)
		return nil
	})
	return res, err
}

// searchAnswer is the search's answer: one page of hits, and where it falls.
type searchAnswer struct {
	Books      []hit `json:"books"`
	Pagination struct {
		Current    text `json:"current"`
		TotalPages text `json:"total_pages"`
	} `json:"pagination"`
}

// hit is a search hit as the API has it. It has more fields than these.
type hit struct {
	ID        text `json:"id"`
	Hash      text `json:"hash"`
	MD5       text `json:"md5"`
	Title     text `json:"title"`
	Author    text `json:"author"`
	Publisher text `json:"publisher"`
	Year      text `json:"year"`
	Language  text `json:"language"`
	Extension text `json:"extension"`
	Filesize  text `json:"filesize"` // in bytes
	SizeText  text `json:"filesizeString"`
	Href      text `json:"href"` // the book's page, from the domain's root
	Cover     text `json:"cover"`
}

// results turns the answer from the mirror at base into Results.
func (a searchAnswer) results(base string) Results {
	var res Results
	for _, h := range a.Books {
		if b, ok := h.book(base); ok {
			res.Books = append(res.Books, b)
		}
	}
	current, _ := strconv.Atoi(string(a.Pagination.Current))
	total, _ := strconv.Atoi(string(a.Pagination.TotalPages))
	res.More = current > 0 && current < total
	return res
}

// book turns a hit from the mirror at base into a Book. It reports false for
// one roketto cannot download and check: with no file to open, no MD5 to
// check it against, or no title to name it after.
func (h hit) book(base string) (Book, bool) {
	b := Book{
		MD5:       strings.ToLower(string(h.MD5)),
		Ref:       newRef(string(h.ID), string(h.Hash)),
		URL:       absolute(base, string(h.Href)),
		Title:     string(h.Title),
		Author:    string(h.Author),
		Publisher: string(h.Publisher),
		Language:  string(h.Language),
		Format:    strings.ToLower(string(h.Extension)),
		Cover:     absolute("", string(h.Cover)),
	}
	if !md5Pattern.MatchString(b.MD5) || !ValidRef(b.Ref) || b.Title == "" {
		return Book{}, false
	}
	// The catalogue writes an unknown year as 0.
	if y := string(h.Year); yearPattern.MatchString(y) && strings.Trim(y, "0") != "" {
		b.Year = y
	}
	if n, err := strconv.ParseInt(string(h.Filesize), 10, 64); err == nil && n > 0 {
		b.Size = FormatBytes(n)
	} else {
		b.Size = string(h.SizeText)
	}
	return b, true
}

// absolute resolves ref, a link the API gave, against base. It returns "" for
// anything but an http(s) URL, including a relative link when base is "".
func absolute(base, ref string) string {
	if ref == "" {
		return ""
	}
	u, err := url.Parse(ref)
	if err != nil {
		return ""
	}
	if !u.IsAbs() {
		if base == "" || !strings.HasPrefix(ref, "/") {
			return ""
		}
		return base + ref
	}
	if u.Scheme != "http" && u.Scheme != "https" {
		return ""
	}
	return u.String()
}

// FormatBytes writes n as a size such as "5.2 MB".
func FormatBytes(n int64) string {
	const unit = 1000
	if n < unit {
		return fmt.Sprintf("%d B", n)
	}
	value, prefix := float64(n)/unit, 0
	for value >= unit && prefix < 3 {
		value /= unit
		prefix++
	}
	return fmt.Sprintf("%.1f %cB", value, "kMGT"[prefix])
}
