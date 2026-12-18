package zlib

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"io"
	"mime"
	"net/http"
	"net/url"
	"path"
	"strconv"
)

// File is a file being downloaded. Its Body must be closed.
type File struct {
	Name string // the name Z-Library gives the file, extension included
	Size int64  // in bytes, or -1 when the server does not say
	Body io.ReadCloser

	// Allowance is the account's downloads as Z-Library counted them on
	// handing out this file, or nil when it could not tell.
	Allowance *Allowance
}

// Allowance is an account's downloads for the day.
type Allowance struct {
	Left   int // left for today
	PerDay int // given a day
}

// fileLink is the API's answer to a request for a file: where to get it.
type fileLink struct {
	url       *url.URL
	extension string
}

// Open starts downloading the file that ref names, a Book's Ref. Asking for a
// file counts against the account's downloads for the day, unless it already
// downloaded that file today.
func (c *Client) Open(ctx context.Context, ref string) (*File, error) {
	if !ValidRef(ref) {
		return nil, ErrInvalidRef
	}
	id, hash := splitRef(ref)

	var link fileLink
	var base string
	err := c.onMirrors(ctx, func(b string) error {
		var err error
		link, err = c.fileLink(ctx, b, id, hash)
		base = b
		return err
	})
	if err != nil {
		return nil, err
	}
	allowance, _ := c.allowanceOn(ctx, base)

	req, err := http.NewRequestWithContext(ctx, http.MethodGet, link.url.String(), nil)
	if err != nil {
		return nil, fmt.Errorf("zlib: build download request: %w", err)
	}
	// The link is to a file host that needs no session, so none is sent.
	req.Header.Set("User-Agent", userAgent)
	resp, err := c.files.Do(req)
	if err != nil {
		return nil, fmt.Errorf("zlib: download: %w", withoutURL(err))
	}
	if resp.StatusCode != http.StatusOK {
		resp.Body.Close()
		return nil, fmt.Errorf("zlib: download: unexpected status %s", resp.Status)
	}
	return &File{Name: fileName(resp, link), Size: resp.ContentLength, Body: resp.Body, Allowance: allowance}, nil
}

// fileLink asks the mirror at base for a link to the file with the given ID
// and hash.
func (c *Client) fileLink(ctx context.Context, base, id, hash string) (fileLink, error) {
	var answer struct {
		File struct {
			Link      text  `json:"downloadLink"`
			Extension text  `json:"extension"`
			Allowed   *flag `json:"allowDownload"`
		} `json:"file"`
		Link text `json:"downloadLink"`
	}
	err := c.authed(ctx, base, http.MethodGet, "/eapi/book/"+id+"/"+hash+"/file", nil, nil, &answer)
	var refused *apiError
	if errors.As(err, &refused) {
		return fileLink{}, c.refusal(ctx, base, refused.reason)
	}
	if err != nil {
		return fileLink{}, err
	}
	raw := cmp.Or(string(answer.File.Link), string(answer.Link))
	if raw == "" || answer.File.Allowed != nil && !*answer.File.Allowed {
		return fileLink{}, c.refusal(ctx, base, "it gave no download link")
	}
	u, err := url.Parse(raw)
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" {
		// The link is left out, as withoutURL leaves it out of transport
		// errors: it may carry a token.
		return fileLink{}, errors.New("zlib: download: Z-Library gave an unusable download link")
	}
	return fileLink{url: u, extension: string(answer.File.Extension)}, nil
}

// refusal words a download the API turned down for the reason it gave. The
// API words a spent allowance in no one way, so a refusal to an account with
// no downloads left is put down to that.
func (c *Client) refusal(ctx context.Context, base, reason string) error {
	if a, err := c.allowanceOn(ctx, base); err == nil && a.Left == 0 {
		return ErrNoDownloadsLeft
	}
	return fmt.Errorf("zlib: Z-Library refused the download: %s", reason)
}

// Allowance asks Z-Library for the account's downloads today.
func (c *Client) Allowance(ctx context.Context) (*Allowance, error) {
	var a *Allowance
	err := c.onMirrors(ctx, func(base string) error {
		var err error
		a, err = c.allowanceOn(ctx, base)
		return err
	})
	return a, err
}

// allowanceOn asks the mirror at base for the account's downloads today.
func (c *Client) allowanceOn(ctx context.Context, base string) (*Allowance, error) {
	var answer struct {
		User struct {
			Today text `json:"downloads_today"`
			Limit text `json:"downloads_limit"`
		} `json:"user"`
	}
	if err := c.authed(ctx, base, http.MethodGet, "/eapi/user/profile", nil, nil, &answer); err != nil {
		return nil, err
	}
	today, err := strconv.Atoi(string(answer.User.Today))
	if err != nil {
		return nil, fmt.Errorf("zlib: profile: downloads today %q is not a number", answer.User.Today)
	}
	limit, err := strconv.Atoi(string(answer.User.Limit))
	if err != nil {
		return nil, fmt.Errorf("zlib: profile: downloads limit %q is not a number", answer.User.Limit)
	}
	return &Allowance{Left: max(limit-today, 0), PerDay: limit}, nil
}

// fileName is the name the file host gives the download, or else one that
// carries the extension the API gave.
func fileName(resp *http.Response, link fileLink) string {
	if _, params, err := mime.ParseMediaType(resp.Header.Get("Content-Disposition")); err == nil && params["filename"] != "" {
		return params["filename"]
	}
	if link.extension != "" {
		return "download." + link.extension
	}
	return path.Base(link.url.Path)
}

// withoutURL drops the request URL from a transport error: a download link
// carries a token, and errors end up in logs and on the page.
func withoutURL(err error) error {
	var ue *url.Error
	if errors.As(err, &ue) {
		return ue.Err
	}
	return err
}
