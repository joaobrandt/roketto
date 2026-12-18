package zlib

import (
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"reflect"
	"slices"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
)

const (
	testEmail    = "reader@example.com"
	testPassword = "correct horse"
	testUserID   = "42"
)

// fakeZlib stands in for one of Z-Library's domains, answering its API as the
// real one does: sign-in hands out a fresh key, and the rest of the API
// accepts only the latest. The search wants the app's source header, and the
// file endpoint links to /files/7 on the same server. While walled, it
// answers everything as a bot wall does.
type fakeZlib struct {
	books  string // the search's hits, as JSON
	file   string // the content of /files/7
	limit  int    // downloads a day
	refuse string // when set, the file endpoint refuses with this reason
	noLink bool   // the file endpoint answers, but with no link
	link   string // when set, the file endpoint gives this link instead

	mu         sync.Mutex
	wall       bool
	asked      int // requests answered, walled or not
	logins     int
	key        string // the one key the API accepts
	today      int    // downloads counted today
	lastForm   url.Values
	fileCookie bool // the file host was sent a cookie
}

func (f *fakeZlib) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	f.mu.Lock()
	defer f.mu.Unlock()

	f.asked++
	if f.wall {
		w.Header().Set("Content-Type", "text/html")
		w.WriteHeader(517)
		_, _ = w.Write([]byte(`<html><title>Access Denied | DiamWall</title></html>`))
		return
	}
	fail := func(reason string) {
		w.WriteHeader(http.StatusBadRequest)
		fmt.Fprintf(w, `{"success":0,"error":%q}`, reason)
	}
	signedIn := func() bool {
		id, err1 := r.Cookie("remix_userid")
		key, err2 := r.Cookie("remix_userkey")
		return err1 == nil && err2 == nil && id.Value == testUserID && f.key != "" && key.Value == f.key
	}

	switch r.URL.Path {
	case "/eapi/user/login":
		if r.Method != http.MethodPost || r.PostFormValue("email") != testEmail || r.PostFormValue("password") != testPassword {
			fail("Incorrect email or password")
			return
		}
		f.logins++
		f.key = "key-" + strconv.Itoa(f.logins)
		fmt.Fprintf(w, `{"success":1,"user":{"id":%s,"email":%q,"remix_userkey":%q}}`, testUserID, testEmail, f.key)
	case "/eapi/user/profile":
		if !signedIn() {
			fail("Please login")
			return
		}
		fmt.Fprintf(w, `{"success":1,"user":{"id":%s,"downloads_today":%d,"downloads_limit":%d,"isPremium":0}}`,
			testUserID, f.today, f.limit)
	case "/eapi/book/search":
		if r.Header.Get("source") != "android" {
			w.WriteHeader(http.StatusTooManyRequests)
			return
		}
		if !signedIn() {
			fail("Invalid credentials")
			return
		}
		_ = r.ParseForm()
		f.lastForm = r.PostForm
		fmt.Fprintf(w, `{"success":1,"books":%s,"exactBooksCount":120,
			"pagination":{"limit":50,"current":%s,"before":false,"next":2,"total_items":120,"total_pages":3}}`,
			f.books, r.PostForm.Get("page"))
	case "/eapi/book/7/abc/file":
		switch {
		case !signedIn():
			fail("Invalid credentials")
		case f.refuse != "":
			fail(f.refuse)
		case f.noLink:
			fmt.Fprint(w, `{"success":1,"file":{"allowDownload":false}}`)
		default:
			f.today++
			link := f.link
			if link == "" {
				link = "http://" + r.Host + "/files/7"
			}
			fmt.Fprintf(w, `{"success":1,"file":{"description":"Dune","author":"Frank Herbert","extension":"epub",
				"allowDownload":true,"downloadLink":%q}}`, link)
		}
	case "/files/7":
		_, f.fileCookie = r.Header["Cookie"]
		w.Header().Set("Content-Disposition", `attachment; filename="Dune (Frank Herbert) (z-lib.example).epub"`)
		_, _ = w.Write([]byte(f.file))
	default:
		http.NotFound(w, r)
	}
}

// expire invalidates the current key, as the site does when a session ends.
func (f *fakeZlib) expire() {
	f.mu.Lock()
	f.key = "expired"
	f.mu.Unlock()
}

func (f *fakeZlib) setWall(wall bool) {
	f.mu.Lock()
	f.wall = wall
	f.mu.Unlock()
}

// counts reports how many requests the fake has answered and how many
// sign-ins it has seen.
func (f *fakeZlib) counts() (asked, logins int) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.asked, f.logins
}

// serve starts a server for each fake, returning their URLs.
func serve(t *testing.T, fakes ...http.Handler) []string {
	t.Helper()
	urls := make([]string, len(fakes))
	for i, f := range fakes {
		srv := httptest.NewServer(f)
		t.Cleanup(srv.Close)
		urls[i] = srv.URL
	}
	return urls
}

func signedIn(t *testing.T, f *fakeZlib) *Client {
	t.Helper()
	c, err := Login(t.Context(), []string{serve(t, f)[0] + "/"}, Account{Email: testEmail, Password: testPassword})
	if err != nil {
		t.Fatalf("Login returned error: %v", err)
	}
	return c
}

func TestLogin(t *testing.T) {
	f := &fakeZlib{}
	c := signedIn(t, f)
	if got := c.currentSession(); got != (session{testUserID, "key-1"}) {
		t.Errorf("session = %+v, want user %s with key-1", got, testUserID)
	}

	_, err := Login(t.Context(), serve(t, f), Account{Email: testEmail, Password: "wrong"})
	if !errors.Is(err, ErrLoginRejected) || !strings.Contains(err.Error(), "Incorrect email or password") {
		t.Errorf("Login with a wrong password = %v, want ErrLoginRejected with Z-Library's reason", err)
	}

	for _, mirrors := range [][]string{nil, {"ftp://z-lib.example"}, {"z-lib.example"}} {
		if _, err := Login(t.Context(), mirrors, Account{Email: testEmail, Password: testPassword}); err == nil {
			t.Errorf("Login(%q) succeeded, want an error", mirrors)
		}
	}
}

func TestSearch(t *testing.T) {
	f := &fakeZlib{books: `[
		{"id": 7, "hash": "abc", "md5": "0123456789ABCDEF0123456789ABCDEF", "title": "Dune", "author": "Frank Herbert",
		 "publisher": null, "year": 1965, "language": "English", "extension": "EPUB", "filesize": 1234567,
		 "filesizeString": "1.18 MB", "href": "/book/7/abc/dune.html", "cover": "https://covers.example/7.jpg",
		 "dl": "/dl/7/abc", "interestScore": "12"},
		{"id": "8", "hash": "def", "md5": "fedcba9876543210fedcba9876543210", "title": "Unknown year", "year": 0,
		 "extension": "pdf", "filesize": "", "filesizeString": "2 MB", "cover": "javascript:alert(1)"},
		{"id": 9, "hash": "ghi", "md5": "", "title": "No MD5", "extension": "epub"},
		{"id": 10, "hash": "../x", "md5": "11111111111111111111111111111111", "title": "Bad hash", "extension": "epub"},
		{"id": 11, "hash": "jkl", "md5": "22222222222222222222222222222222", "title": "", "extension": "epub"}
	]`}
	c := signedIn(t, f)
	base := c.mirrors[0]

	res, err := c.Search(t.Context(), Query{Text: " dune ", Languages: []string{"english"}, Sort: "year", Page: 1})
	if err != nil {
		t.Fatalf("Search returned error: %v", err)
	}
	want := []Book{
		{MD5: "0123456789abcdef0123456789abcdef", Ref: "7/abc", URL: base + "/book/7/abc/dune.html", Title: "Dune",
			Author: "Frank Herbert", Year: "1965", Language: "English", Size: "1.2 MB", Format: "epub",
			Cover: "https://covers.example/7.jpg"},
		{MD5: "fedcba9876543210fedcba9876543210", Ref: "8/def", Title: "Unknown year", Size: "2 MB", Format: "pdf"},
	}
	if !reflect.DeepEqual(res.Books, want) {
		t.Errorf("Search() books =\n%+v\nwant\n%+v", res.Books, want)
	}
	if !res.More {
		t.Error("More = false on page 1 of 3")
	}
	wantForm := url.Values{
		"message":     {"dune"},
		"limit":       {"50"},
		"page":        {"1"},
		"languages[]": {"english"},
		"order":       {"year"},
	}
	if f.lastForm.Encode() != wantForm.Encode() {
		t.Errorf("search form = %v, want %v", f.lastForm, wantForm)
	}

	res, err = c.Search(t.Context(), Query{Text: "dune", Formats: []string{"pdf"}, Page: 3})
	if err != nil || res.More {
		t.Errorf("Search(page 3 of 3) = %+v, %v; want no more pages", res, err)
	}
	if f.lastForm.Has("languages[]") || f.lastForm.Has("order") || !slices.Equal(f.lastForm["extensions[]"], []string{"pdf"}) {
		t.Errorf("search form = %v, want pdf only, with no languages or order", f.lastForm)
	}

	before, _ := f.counts()
	if _, err := c.Search(t.Context(), Query{Text: "  "}); !errors.Is(err, ErrEmptyQuery) {
		t.Errorf("Search(blank) = %v, want ErrEmptyQuery", err)
	}
	if after, _ := f.counts(); after != before {
		t.Error("a blank search was sent to Z-Library")
	}
}

func TestSessionRenewed(t *testing.T) {
	f := &fakeZlib{books: `[]`}
	c := signedIn(t, f)

	f.expire()
	if _, err := c.Search(t.Context(), Query{Text: "dune"}); err != nil {
		t.Fatalf("Search after the session expired: %v", err)
	}
	if _, logins := f.counts(); logins != 2 {
		t.Errorf("logins = %d, want 2: one to start, one to renew", logins)
	}

	// Requests that find the session stale together renew it only once:
	// signing in is rate-limited.
	f.expire()
	var wg sync.WaitGroup
	for range 5 {
		wg.Go(func() {
			if _, err := c.Search(t.Context(), Query{Text: "dune"}); err != nil {
				t.Errorf("concurrent Search: %v", err)
			}
		})
	}
	wg.Wait()
	if _, logins := f.counts(); logins != 3 {
		t.Errorf("logins = %d, want 3: five stale searches renew once", logins)
	}
}

func TestFailover(t *testing.T) {
	walled, good := &fakeZlib{wall: true}, &fakeZlib{books: `[]`}
	c, err := Login(t.Context(), serve(t, walled, good), Account{Email: testEmail, Password: testPassword})
	if err != nil {
		t.Fatalf("Login past a walled domain: %v", err)
	}
	if _, err := c.Search(t.Context(), Query{Text: "dune"}); err != nil {
		t.Fatalf("Search: %v", err)
	}
	if asked, _ := walled.counts(); asked != 1 {
		t.Errorf("walled domain asked %d times, want once: the working one stays in use", asked)
	}

	// The session from one domain is renewed on the next when that one
	// turns it away.
	a, b := &fakeZlib{books: `[]`}, &fakeZlib{books: `[]`}
	c, err = Login(t.Context(), serve(t, a, b), Account{Email: testEmail, Password: testPassword})
	if err != nil {
		t.Fatalf("Login: %v", err)
	}
	a.setWall(true)
	if _, err := c.Search(t.Context(), Query{Text: "dune"}); err != nil {
		t.Fatalf("Search once the first domain is walled: %v", err)
	}
	if _, logins := b.counts(); logins != 1 {
		t.Errorf("second domain saw %d sign-ins, want 1", logins)
	}

	_, err = Login(t.Context(), serve(t, &fakeZlib{wall: true}, &fakeZlib{wall: true}), Account{Email: testEmail, Password: testPassword})
	if err == nil || !strings.Contains(err.Error(), "517") {
		t.Errorf("Login with every domain walled = %v, want an error naming the 517", err)
	}
}

func TestRedirectNotFollowed(t *testing.T) {
	var followed atomic.Bool
	elsewhere := http.HandlerFunc(func(http.ResponseWriter, *http.Request) { followed.Store(true) })
	target := serve(t, elsewhere)[0]
	redirect := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, target+r.URL.Path, http.StatusTemporaryRedirect)
	})

	_, err := Login(t.Context(), serve(t, redirect), Account{Email: testEmail, Password: testPassword})
	if err == nil || followed.Load() {
		t.Errorf("Login against a redirect = %v (followed: %v), want an error and no request elsewhere", err, followed.Load())
	}
}

func TestJSONValues(t *testing.T) {
	for _, tc := range []struct {
		json string
		want text
	}{
		{`"  Dune "`, "Dune"},
		{`1965`, "1965"},
		{`12345678901234567890`, "12345678901234567890"},
		{`null`, ""},
		{`false`, ""},
		{`{"a": 1}`, ""},
	} {
		var got text
		if err := got.UnmarshalJSON([]byte(tc.json)); err != nil || got != tc.want {
			t.Errorf("text from %s = %q, %v; want %q", tc.json, got, err, tc.want)
		}
	}
	for _, tc := range []struct {
		json string
		want flag
	}{
		{`1`, true}, {`"1"`, true}, {`true`, true}, {`0`, false}, {`false`, false}, {`null`, false},
	} {
		var got flag
		if err := got.UnmarshalJSON([]byte(tc.json)); err != nil || got != tc.want {
			t.Errorf("flag from %s = %v, %v; want %v", tc.json, got, err, tc.want)
		}
	}
}
