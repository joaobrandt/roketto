package zlib

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"time"
)

// maxBodyBytes caps an API answer. Real ones run to tens of kilobytes.
const maxBodyBytes = 8 << 20

// userAgent says what roketto is: the API needs no browser to answer it.
const userAgent = "roketto (self-hosted Z-Library client)"

// mirrorError is a failure of the domain itself, rather than of the account
// or the request: it could not be reached, or something other than the API
// answered, such as a bot wall. Another domain may do better.
type mirrorError struct{ error }

func (e mirrorError) Unwrap() error { return e.error }

// apiError is the API's own refusal: an answer that says it failed, and why.
type apiError struct {
	status int
	reason string
}

func (e *apiError) Error() string { return fmt.Sprintf("zlib: Z-Library answered %q", e.reason) }

// sessionRejected reports whether err is the API turning the session away, as
// it does once the session is no longer valid.
func sessionRejected(err error) bool {
	var refused *apiError
	if !errors.As(err, &refused) {
		return false
	}
	reason := strings.ToLower(refused.reason)
	return strings.Contains(reason, "invalid credentials") || strings.Contains(reason, "please login")
}

// Client searches and downloads from Z-Library as a signed-in account. It is
// created by Login and is safe for concurrent use.
//
// It knows one or more of Z-Library's domains, and keeps to the first that
// answers until that one fails as a domain: then the next in turn takes over.
type Client struct {
	mirrors []string // base URLs, in the order given
	account Account
	http    *http.Client
	files   *http.Client // for file transfers, which outlast http's timeout

	mu      sync.RWMutex
	current int // index of the mirror in use
	session session

	signingIn sync.Mutex // held while signing in, so a rejected session is renewed once
}

// Login signs in as the account on the first of mirrors that answers. Each is
// a base URL, such as "https://z-lib.example". It returns a Client that
// searches and downloads as that account.
//
// With a session saved in the account's SessionFile, Login checks that
// Z-Library still accepts it rather than signing in, so a changed password
// goes unnoticed until the session ends.
func Login(ctx context.Context, mirrors []string, account Account) (*Client, error) {
	if len(mirrors) == 0 {
		return nil, errors.New("zlib: no domain to sign in to")
	}
	bases := make([]string, len(mirrors))
	for i, m := range mirrors {
		u, err := url.Parse(m)
		if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" {
			return nil, fmt.Errorf("zlib: base URL %q is not an http(s) address", m)
		}
		bases[i] = strings.TrimSuffix(m, "/")
	}

	// File transfers get no overall timeout, since a large file can take
	// minutes: the caller's context bounds a transfer instead.
	transfers := http.DefaultTransport.(*http.Transport).Clone()
	transfers.ResponseHeaderTimeout = time.Minute

	account.Email = strings.TrimSpace(account.Email)
	c := &Client{
		mirrors: bases,
		account: account,
		http: &http.Client{
			Timeout: 30 * time.Second,
			// The API answers in place. A redirect comes from something in
			// front of it, and following one would carry the session along.
			CheckRedirect: func(*http.Request, []*http.Request) error {
				return http.ErrUseLastResponse
			},
		},
		files: &http.Client{Transport: transfers},
	}

	try := func(base string) error { return c.signIn(ctx, base) }
	if saved, ok := loadSession(account.SessionFile, account.Email); ok {
		// The profile answers only a session the API accepts; one it turns
		// away is renewed by signing in.
		c.session = saved
		try = func(base string) error {
			return c.authed(ctx, base, http.MethodGet, "/eapi/user/profile", nil, nil, nil)
		}
	}
	if err := c.onMirrors(ctx, try); err != nil {
		return nil, err
	}
	return c, nil
}

// onMirrors runs try on the mirror in use and then, for as long as it fails
// as a mirror, on each of the others in turn. The first to succeed becomes the
// one in use. Any other failure, such as the account's, is final.
func (c *Client) onMirrors(ctx context.Context, try func(base string) error) error {
	c.mu.RLock()
	first := c.current
	c.mu.RUnlock()

	var failures []error
	for i := range len(c.mirrors) {
		n := (first + i) % len(c.mirrors)
		err := try(c.mirrors[n])
		if err == nil {
			if n != first {
				c.mu.Lock()
				c.current = n
				c.mu.Unlock()
				slog.Warn("switched domain", "from", c.mirrors[first], "to", c.mirrors[n])
			}
			return nil
		}
		var down mirrorError
		if !errors.As(err, &down) || ctx.Err() != nil {
			return err
		}
		failures = append(failures, err)
	}
	return errors.Join(failures...)
}

// signIn signs in on the mirror at base and keeps the session it hands out,
// saving it in the account's SessionFile, if it has one.
func (c *Client) signIn(ctx context.Context, base string) error {
	var answer struct {
		User struct {
			ID  text `json:"id"`
			Key text `json:"remix_userkey"`
		} `json:"user"`
	}
	form := url.Values{"email": {c.account.Email}, "password": {c.account.Password}}
	err := c.call(ctx, base, http.MethodPost, "/eapi/user/login", form, nil, session{}, &answer)
	var refused *apiError
	if errors.As(err, &refused) {
		return fmt.Errorf("%w: %s", ErrLoginRejected, refused.reason)
	}
	if err != nil {
		return err
	}
	if answer.User.ID == "" || answer.User.Key == "" {
		return mirrorError{errors.New("zlib: sign in: the answer holds no session")}
	}
	s := session{userID: string(answer.User.ID), key: string(answer.User.Key)}
	c.mu.Lock()
	c.session = s
	c.mu.Unlock()

	if path := c.account.SessionFile; path != "" {
		// Only the next start misses it: this one has the session.
		if err := saveSession(path, c.account.Email, s); err != nil {
			slog.Warn("Z-Library session not saved", "file", path, "err", err)
		}
	}
	return nil
}

func (c *Client) currentSession() session {
	c.mu.RLock()
	defer c.mu.RUnlock()
	return c.session
}

// authed calls the API on the mirror at base as the signed-in account. A
// session the API turns away is renewed by signing in again, and the call
// tried once more.
func (c *Client) authed(ctx context.Context, base, method, path string, form url.Values, header http.Header, v any) error {
	s := c.currentSession()
	err := c.call(ctx, base, method, path, form, header, s, v)
	if !sessionRejected(err) {
		return err
	}
	if err := c.renew(ctx, base, s); err != nil {
		return err
	}
	return c.call(ctx, base, method, path, form, header, c.currentSession(), v)
}

// renew signs in again in place of stale, the session the API turned away,
// unless another call has renewed it meanwhile. Signing in is rate-limited,
// so calls that find the session stale together sign in only once.
func (c *Client) renew(ctx context.Context, base string, stale session) error {
	c.signingIn.Lock()
	defer c.signingIn.Unlock()
	if c.currentSession() != stale {
		return nil
	}
	slog.Info("signing in again", "domain", base)
	return c.signIn(ctx, base)
}

// call sends a request to the API on the mirror at base, as s when it holds a
// session, and decodes a successful answer into v.
//
// Only JSON is the API's own answer. Anything else, such as a bot wall's page
// or a redirect, is the domain failing, whatever its status says.
func (c *Client) call(ctx context.Context, base, method, path string, form url.Values, header http.Header, s session, v any) error {
	var body io.Reader
	if form != nil {
		body = strings.NewReader(form.Encode())
	}
	req, err := http.NewRequestWithContext(ctx, method, base+path, body)
	if err != nil {
		return fmt.Errorf("zlib: build request: %w", err)
	}
	for k, vs := range header {
		req.Header[k] = vs
	}
	req.Header.Set("User-Agent", userAgent)
	req.Header.Set("Accept", "application/json")
	if form != nil {
		req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	}
	if s.key != "" {
		req.Header.Set("Cookie", s.cookie())
	}

	resp, err := c.http.Do(req)
	if err != nil {
		return mirrorError{fmt.Errorf("zlib: %s: %w", path, err)}
	}
	defer resp.Body.Close()
	data, err := io.ReadAll(io.LimitReader(resp.Body, maxBodyBytes))
	if err != nil {
		return mirrorError{fmt.Errorf("zlib: %s: %w", path, err)}
	}

	var envelope struct {
		Success flag `json:"success"`
		Error   text `json:"error"`
	}
	if resp.StatusCode >= 300 && resp.StatusCode < 400 || json.Unmarshal(data, &envelope) != nil {
		return mirrorError{fmt.Errorf("zlib: %s: %s with no API answer", path, resp.Status)}
	}
	if !envelope.Success {
		reason := string(envelope.Error)
		if reason == "" {
			reason = resp.Status
		}
		return &apiError{status: resp.StatusCode, reason: reason}
	}
	if v != nil {
		if err := json.Unmarshal(data, v); err != nil {
			return fmt.Errorf("zlib: %s: %w", path, err)
		}
	}
	return nil
}
