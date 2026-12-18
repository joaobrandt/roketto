package web

import (
	"bytes"
	"cmp"
	"context"
	"encoding/json"
	"encoding/xml"
	"fmt"
	"html"
	"io"
	"io/fs"
	"net/http"
	"net/http/httptest"
	"net/url"
	"reflect"
	"regexp"
	"strings"
	"testing"
	"time"

	"github.com/joaobrandt/roketto/internal/download"
	"github.com/joaobrandt/roketto/internal/zlib"
)

// fakeSearcher records the query it was asked and answers with books, and
// more if set, or err.
type fakeSearcher struct {
	books []zlib.Book
	more  bool
	err   error

	called bool
	got    zlib.Query
}

func (f *fakeSearcher) Search(_ context.Context, q zlib.Query) (zlib.Results, error) {
	f.called, f.got = true, q
	return zlib.Results{Books: f.books, More: f.more}, f.err
}

// fakeLauncher queues every launch it is asked for, newest first, unless err
// is set.
type fakeLauncher struct {
	jobs       []download.Job
	allowance  download.Allowance
	err        error
	got        []download.Request
	relaunches int // how many of got were relaunches
	retried    []string
	forgot     []string
	cleared    int // calls to ForgetFinished
}

// Retry queues the job for md5 again, or fails as the queue does.
func (f *fakeLauncher) Retry(md5 string) (download.Job, error) {
	f.retried = append(f.retried, md5)
	for _, j := range f.jobs {
		if j.MD5 == md5 {
			j.State, j.Err = download.Queued, nil
			return j, f.err
		}
	}
	return download.Job{}, download.ErrUnknown
}

func (f *fakeLauncher) Forget(md5 string) { f.forgot = append(f.forgot, md5) }
func (f *fakeLauncher) ForgetFinished()   { f.cleared++ }

func (f *fakeLauncher) Allowance() download.Allowance { return f.allowance }

func (f *fakeLauncher) Relaunch(r download.Request) (download.Job, error) {
	f.relaunches++
	return f.Launch(r)
}

func (f *fakeLauncher) Launch(r download.Request) (download.Job, error) {
	f.got = append(f.got, r)
	if f.err != nil {
		return download.Job{}, f.err
	}
	j := download.Job{Request: r, State: download.Queued, Size: -1}
	f.jobs = append([]download.Job{j}, f.jobs...)
	return j, nil
}

func (f *fakeLauncher) Jobs() []download.Job { return f.jobs }

func newHandler(t *testing.T, s Searcher, c Config) http.Handler {
	t.Helper()
	return newLaunchHandler(t, s, &fakeLauncher{}, c)
}

func newLaunchHandler(t *testing.T, s Searcher, l Launcher, c Config) http.Handler {
	t.Helper()
	h, err := New(s, l, c)
	if err != nil {
		t.Fatalf("New returned error: %v", err)
	}
	return h
}

func get(t *testing.T, h http.Handler, target string) (*httptest.ResponseRecorder, string) {
	t.Helper()
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, target, nil))
	return rec, rec.Body.String()
}

func TestHomeDoesNotSearch(t *testing.T) {
	s := &fakeSearcher{}
	rec, body := get(t, newHandler(t, s, Config{}), "/")

	if rec.Code != http.StatusOK {
		t.Errorf("status = %d, want 200", rec.Code)
	}
	if s.called {
		t.Error("home page ran a search")
	}
	if !strings.Contains(body, "Book Search") || !strings.Contains(body, `placeholder="Search Books"`) {
		t.Error("home page is missing the search form")
	}
}

// The AGPL asks that users of the page be offered roketto's source.
func TestFooterLinksToSource(t *testing.T) {
	h := newHandler(t, &fakeSearcher{books: []zlib.Book{{Title: "Dune"}}}, Config{})
	for _, target := range []string{"/", "/?q=dune"} {
		if _, body := get(t, h, target); !strings.Contains(body, `<a href="https://github.com/joaobrandt/roketto"`) {
			t.Errorf("%s has no link to the source", target)
		}
	}
}

func TestSearchRendersResults(t *testing.T) {
	s := &fakeSearcher{books: []zlib.Book{{
		MD5:       "0123456789abcdef0123456789abcdef",
		Ref:       "7/abc",
		URL:       "https://mirror.example/book/7/abc/dune.html",
		Title:     "Dune <Deluxe>",
		Author:    "Frank Herbert",
		Publisher: "Chilton Books",
		Year:      "1965",
		Language:  "English",
		Format:    "epub",
		Size:      "1.2 MB",
		Cover:     "https://covers.example/dune.jpg",
	}}}
	rec, body := get(t, newHandler(t, s, Config{}),
		"/?field=general&q=Herbert&lang=en&lang=pt&format=epub&sort=year")

	if rec.Code != http.StatusOK {
		t.Errorf("status = %d, want 200", rec.Code)
	}
	want := zlib.Query{
		Text:      "Herbert",
		Languages: []string{"english", "portuguese"},
		Formats:   []string{"epub"},
		Sort:      "year",
	}
	if !reflect.DeepEqual(s.got, want) {
		t.Errorf("searched for %+v, want %+v", s.got, want)
	}
	for _, fragment := range []string{
		"Dune &lt;Deluxe&gt;", // escaped, not injected
		`<a href="https://mirror.example/book/7/abc/dune.html" target="_blank" rel="noopener noreferrer">Dune &lt;Deluxe&gt;</a>`,
		"Frank Herbert",
		`<p class="published" title="Chilton Books">1965 · Chilton Books</p>`,
		`<span>English</span><span>•</span><span>epub</span><span>•</span><span>1.2 MB</span>`,
		`src="https://covers.example/dune.jpg"`,
		`<form class="launch" method="post" action="/downloads">`,
		`<input type="hidden" name="md5" value="0123456789abcdef0123456789abcdef">`,
		`<input type="hidden" name="ref" value="7/abc">`,
		`<input type="hidden" name="title" value="Dune &lt;Deluxe&gt;">`,
		`<input type="hidden" name="author" value="Frank Herbert">`,
		`<span class="label">Launch to Orbit</span>`,
		// The results are no live region: a launch's progress would be read
		// out with every tick. The announcer says only when one lands.
		`<section class="results">`,
		`<p class="announcer" role="status"></p>`,
		`<p class="toast" role="alert" hidden></p>`,
		`<button type="button" class="launches-clear" hidden>Clear finished</button>`,
		"1 result<",
		`<option value="year" selected>`,
		`value="pt" data-label="Portuguese" checked`,
		`<summary class="input"><span class="summary" data-empty="Any">English, Portuguese</span>`,
		`role="radiogroup" aria-label="Card display density"`,
		`value="regular" aria-label="Regular columns" data-tooltip="Regular columns" aria-checked="true" tabindex="0"`,
		`value="most" aria-label="Most columns" data-tooltip="Most columns" aria-checked="false" tabindex="-1"`,
	} {
		if !strings.Contains(body, fragment) {
			t.Errorf("page is missing %q", fragment)
		}
	}
}

func TestLoadMore(t *testing.T) {
	books := []zlib.Book{{MD5: "0123456789abcdef0123456789abcdef", Ref: "7/abc", Title: "Dune", Format: "epub"}}
	for _, tc := range []struct {
		base, target string
		more         bool
		page         int    // asked of the searcher
		want         string // the link to the next page, or "" for none
	}{
		{"", "/?field=general&q=dune", true, 0, `<a class="button more" href="/?field=general&amp;page=2&amp;q=dune">Load more</a>`},
		{"", "/?q=dune&page=3", true, 3, `href="/?page=4&amp;q=dune"`},
		{"", "/?q=dune&page=nope", true, 0, `href="/?page=2&amp;q=dune"`},
		{"/roketto", "/roketto/?q=dune", true, 0, `href="/roketto/?page=2&amp;q=dune"`},
		{"", "/?q=dune&page=2", false, 2, ""},
	} {
		s := &fakeSearcher{books: books, more: tc.more}
		_, body := get(t, newHandler(t, s, Config{Base: tc.base}), tc.target)
		if s.got.Page != tc.page {
			t.Errorf("%s: searched page %d, want %d", tc.target, s.got.Page, tc.page)
		}
		if has := strings.Contains(body, `class="button more"`); tc.want == "" && has || tc.want != "" && !strings.Contains(body, tc.want) {
			t.Errorf("%s: page does not link the next page as %q", tc.target, tc.want)
		}
	}
}

// TestSearchISBN checks that an ISBN is searched as bare digits, and that one
// with nothing else is no search.
func TestSearchISBN(t *testing.T) {
	s := &fakeSearcher{}
	h := newHandler(t, s, Config{})
	get(t, h, "/?field=isbn&q=978-0-441-17271-9")
	if want := (zlib.Query{Text: "9780441172719"}); !reflect.DeepEqual(s.got, want) {
		t.Errorf("searched for %+v, want %+v", s.got, want)
	}

	s.called = false
	get(t, h, "/?field=isbn&q=--")
	if s.called {
		t.Error("an ISBN of hyphens alone was searched")
	}
}

// TestSearchFieldDefaultsToGeneral also covers fields and languages roketto
// does not know, as from an old or hand-written URL.
func TestSearchFieldDefaultsToGeneral(t *testing.T) {
	s := &fakeSearcher{}
	_, body := get(t, newHandler(t, s, Config{}), "/?field=author&q=dune&lang=xx")

	if want := (zlib.Query{Text: "dune", Languages: []string{"xx"}}); !reflect.DeepEqual(s.got, want) {
		t.Errorf("searched for %+v, want %+v", s.got, want)
	}
	if !strings.Contains(body, "No results found.") {
		t.Error("page does not say nothing was found")
	}
}

func TestSearchFailure(t *testing.T) {
	s := &fakeSearcher{err: fmt.Errorf("wrapped: %w", zlib.ErrLoginRejected)}
	rec, body := get(t, newHandler(t, s, Config{}), "/?q=dune")

	if rec.Code != http.StatusBadGateway {
		t.Errorf("status = %d, want 502", rec.Code)
	}
	if !strings.Contains(body, "refused to sign in again with ZLIB_EMAIL and ZLIB_PASSWORD") {
		t.Error("page does not explain the failure")
	}
}

func TestStaticAndUnknownPaths(t *testing.T) {
	h := newHandler(t, &fakeSearcher{}, Config{})
	if rec, _ := get(t, h, "/static/style.css"); rec.Code != http.StatusOK {
		t.Errorf("/static/style.css status = %d, want 200", rec.Code)
	}
	if rec, _ := get(t, h, "/favicon.ico"); rec.Code != http.StatusOK || !strings.HasPrefix(rec.Header().Get("Content-Type"), "image/") {
		t.Errorf("/favicon.ico = %d %q, want 200 with an image", rec.Code, rec.Header().Get("Content-Type"))
	}
	if rec, body := get(t, h, "/healthz"); rec.Code != http.StatusOK || body != "ok\n" {
		t.Errorf("/healthz = %d %q, want 200 ok", rec.Code, body)
	}
	if rec, _ := get(t, h, "/nope"); rec.Code != http.StatusNotFound {
		t.Errorf("/nope status = %d, want 404", rec.Code)
	}
}

// TestResponsesForbidFramingAndSniffing checks every kind of response: the
// page, a file, the launches, the base's redirect and a path outside it.
func TestResponsesForbidFramingAndSniffing(t *testing.T) {
	h := newHandler(t, &fakeSearcher{}, Config{Base: "/roketto"})
	for _, target := range []string{"/roketto/", "/roketto/static/style.css", "/roketto/downloads", "/roketto", "/elsewhere"} {
		rec, _ := get(t, h, target)
		csp, sniff := rec.Header().Get("Content-Security-Policy"), rec.Header().Get("X-Content-Type-Options")
		if csp != "frame-ancestors 'none'" || sniff != "nosniff" {
			t.Errorf("%s: Content-Security-Policy %q, X-Content-Type-Options %q; want frame-ancestors 'none', nosniff",
				target, csp, sniff)
		}
	}
}

// TestSVGsAreWellFormed parses every static SVG: an XML error does not fail
// loudly anywhere else, a browser just shows a broken image.
func TestSVGsAreWellFormed(t *testing.T) {
	names, err := fs.Glob(assets, "static/*.svg")
	if err != nil || len(names) == 0 {
		t.Fatalf("no SVGs found: %v", err)
	}
	for _, name := range names {
		data, err := fs.ReadFile(assets, name)
		if err != nil {
			t.Fatal(err)
		}
		dec := xml.NewDecoder(bytes.NewReader(data))
		for {
			if _, err := dec.Token(); err == io.EOF {
				break
			} else if err != nil {
				t.Errorf("%s: %v", name, err)
				break
			}
		}
	}
}

// TestAssetsAreFingerprinted checks that the page links every static file by a
// versioned URL beneath its base, and that such a URL is served as cacheable
// for good.
func TestAssetsAreFingerprinted(t *testing.T) {
	for _, base := range []string{"", "/roketto"} {
		h := newHandler(t, &fakeSearcher{}, Config{Base: base})
		_, body := get(t, h, base+"/")

		links := regexp.MustCompile(`(?:href|src)="(`+base+`/static/[^"]+)"`).FindAllStringSubmatch(body, -1)
		if len(links) == 0 {
			t.Fatalf("page under %q links no static files", base)
		}
		for _, link := range links {
			target := html.UnescapeString(link[1])
			if !strings.Contains(target, "?v=") {
				t.Errorf("%s is not fingerprinted", target)
				continue
			}
			rec, _ := get(t, h, target)
			if rec.Code != http.StatusOK || !strings.Contains(rec.Header().Get("Cache-Control"), "immutable") {
				t.Errorf("%s = %d, Cache-Control %q; want 200, immutable", target, rec.Code, rec.Header().Get("Cache-Control"))
			}
		}
	}
}

func TestBasePath(t *testing.T) {
	s := &fakeSearcher{}
	h := newHandler(t, s, Config{Base: "/roketto"})

	rec, body := get(t, h, "/roketto/?q=dune")
	if rec.Code != http.StatusOK || !s.called {
		t.Fatalf("/roketto/?q=dune = %d, searched %v; want 200 and a search", rec.Code, s.called)
	}
	for _, fragment := range []string{`href="/roketto/" class="logo"`, `action="/roketto/"`} {
		if !strings.Contains(body, fragment) {
			t.Errorf("page is missing %q", fragment)
		}
	}

	// The bare base redirects to the page, keeping the search.
	rec, _ = get(t, h, "/roketto?q=dune")
	if loc := rec.Header().Get("Location"); rec.Code != http.StatusMovedPermanently || loc != "/roketto/?q=dune" {
		t.Errorf("/roketto?q=dune = %d to %q, want 301 to /roketto/?q=dune", rec.Code, loc)
	}

	for _, inside := range []string{"/roketto/favicon.ico", "/roketto/healthz"} {
		if rec, _ := get(t, h, inside); rec.Code != http.StatusOK {
			t.Errorf("%s status = %d, want 200", inside, rec.Code)
		}
	}
	for _, outside := range []string{"/", "/static/style.css", "/rokettox", "/roketto/nope"} {
		if rec, _ := get(t, h, outside); rec.Code != http.StatusNotFound {
			t.Errorf("%s status = %d, want 404", outside, rec.Code)
		}
	}
}

var enPtEpub = Defaults{Languages: []string{"en", "pt"}, Formats: []string{"epub"}}

func TestDefaultsTickFreshForm(t *testing.T) {
	_, body := get(t, newHandler(t, &fakeSearcher{}, Config{Defaults: enPtEpub}), "/")

	for _, fragment := range []string{
		`value="en" data-label="English" checked`,
		`value="pt" data-label="Portuguese" checked`,
		`value="epub" data-label="EPUB" checked`,
		`id="options" class="options" hidden`, // only defaults: panel stays closed
		`options-toggle filtered`,             // but the toggle shows they apply
	} {
		if !strings.Contains(body, fragment) {
			t.Errorf("page is missing %q", fragment)
		}
	}
	if strings.Contains(body, `value="fr" data-label="French" checked`) {
		t.Error("a language outside the defaults is ticked")
	}
}

func TestDefaultsApplyToURLsNotFromTheForm(t *testing.T) {
	s := &fakeSearcher{}
	get(t, newHandler(t, s, Config{Defaults: enPtEpub}), "/?q=dune&lang=fr")

	// lang was given, so it wins; format was not, so the default applies.
	want := zlib.Query{Text: "dune", Languages: []string{"french"}, Formats: []string{"epub"}}
	if !reflect.DeepEqual(s.got, want) {
		t.Errorf("searched for %+v, want %+v", s.got, want)
	}
}

func TestFormSubmissionOverridesDefaults(t *testing.T) {
	s := &fakeSearcher{}
	_, body := get(t, newHandler(t, s, Config{Defaults: enPtEpub}), "/?field=general&q=dune&lang=fr")

	// Everything the form left unticked stays unticked, defaults or not.
	want := zlib.Query{Text: "dune", Languages: []string{"french"}}
	if !reflect.DeepEqual(s.got, want) {
		t.Errorf("searched for %+v, want %+v", s.got, want)
	}
	if !strings.Contains(body, `id="options" class="options">`) {
		t.Error("options panel is closed although the options differ from the defaults")
	}
}

func TestConfigValidate(t *testing.T) {
	for _, c := range []Config{
		{},
		{Base: "/roketto", Defaults: enPtEpub},
		{Base: "/books/roketto"},
	} {
		if err := c.Validate(); err != nil {
			t.Errorf("Validate(%+v) = %v, want nil", c, err)
		}
	}
	for _, c := range []Config{
		{Defaults: Defaults{Languages: []string{"xx"}}},
		{Defaults: Defaults{Formats: []string{"docx"}}},
		{Base: "roketto"},
		{Base: "/roketto/"},
		{Base: "/"},
		{Base: "/books/../roketto"},
		{Base: "/roketto?x=1"},
	} {
		if err := c.Validate(); err == nil {
			t.Errorf("Validate(%+v) returned no error", c)
		}
		if _, err := New(&fakeSearcher{}, &fakeLauncher{}, c); err == nil {
			t.Errorf("New(%+v) returned no error", c)
		}
	}
}

func post(t *testing.T, h http.Handler, target string, form url.Values, header http.Header) *httptest.ResponseRecorder {
	t.Helper()
	req := httptest.NewRequest(http.MethodPost, target, strings.NewReader(form.Encode()))
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	for name, values := range header {
		req.Header[name] = values
	}
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	return rec
}

var duneForm = url.Values{
	"md5": {"0123456789abcdef0123456789abcdef"}, "ref": {"7/abc"}, "title": {"Dune"},
	"author": {"Frank Herbert"}, "year": {"1965"}, "format": {"epub"},
}

func TestLaunchFromScript(t *testing.T) {
	l := &fakeLauncher{}
	rec := post(t, newLaunchHandler(t, &fakeSearcher{}, l, Config{}), "/downloads", duneForm,
		http.Header{"Accept": {"application/json"}})

	want := download.Request{MD5: "0123456789abcdef0123456789abcdef", Ref: "7/abc", Title: "Dune", Author: "Frank Herbert", Year: "1965", Format: "epub"}
	if len(l.got) != 1 || l.got[0] != want || l.relaunches != 0 {
		t.Errorf("launched %+v (%d relaunches), want %+v", l.got, l.relaunches, want)
	}
	var got launch
	if err := json.Unmarshal(rec.Body.Bytes(), &got); rec.Code != http.StatusAccepted || err != nil {
		t.Fatalf("POST /downloads = %d %q, want 202 with JSON", rec.Code, rec.Body)
	}
	if got.ID != want.MD5 || got.State != "queued" || got.Label != "Queued" || !got.Active {
		t.Errorf("answered %+v, want the queued launch", got)
	}
}

func TestRelaunch(t *testing.T) {
	l := &fakeLauncher{}
	form := url.Values{"relaunch": {"1"}}
	for name, values := range duneForm {
		form[name] = values
	}
	rec := post(t, newLaunchHandler(t, &fakeSearcher{}, l, Config{}), "/downloads", form,
		http.Header{"Accept": {"application/json"}})

	if rec.Code != http.StatusAccepted || len(l.got) != 1 || l.relaunches != 1 {
		t.Errorf("POST /downloads with relaunch = %d, %d launches, %d relaunches; want 202 and 1 relaunch",
			rec.Code, len(l.got), l.relaunches)
	}
}

func TestLaunchWithoutScriptReturnsToResults(t *testing.T) {
	h := newHandler(t, &fakeSearcher{}, Config{Base: "/roketto"})
	for _, tc := range []struct{ referer, want string }{
		{"http://example.com/roketto/?q=dune&lang=en", "/roketto/?q=dune&lang=en"},
		{"http://elsewhere.example/roketto/?q=dune", "/roketto/"},
		{"", "/roketto/"},
	} {
		rec := post(t, h, "/roketto/downloads", duneForm, http.Header{"Referer": {tc.referer}})
		if loc := rec.Header().Get("Location"); rec.Code != http.StatusSeeOther || loc != tc.want {
			t.Errorf("from %q: %d to %q, want 303 to %q", tc.referer, rec.Code, loc, tc.want)
		}
	}
}

func TestLaunchRefusals(t *testing.T) {
	for _, tc := range []struct {
		err    error
		header http.Header
		want   int
	}{
		{download.ErrInvalidRequest, nil, http.StatusBadRequest},
		{download.ErrQueueFull, nil, http.StatusServiceUnavailable},
		{fmt.Errorf("the queue broke"), nil, http.StatusInternalServerError},
		// Another site's page posting the form is turned away before launching.
		{nil, http.Header{"Sec-Fetch-Site": {"cross-site"}}, http.StatusForbidden},
	} {
		l := &fakeLauncher{err: tc.err}
		rec := post(t, newLaunchHandler(t, &fakeSearcher{}, l, Config{}), "/downloads", duneForm, tc.header)
		if rec.Code != tc.want {
			t.Errorf("%v %v: status = %d, want %d", tc.err, tc.header, rec.Code, tc.want)
		}
	}
}

func TestLaunchesReportsEveryJob(t *testing.T) {
	l := &fakeLauncher{jobs: []download.Job{
		{Request: download.Request{MD5: "a", Title: "Going up"}, State: download.Downloading, Done: 50, Size: 200},
		{Request: download.Request{MD5: "b"}, State: download.Downloading, Done: 1_500_000, Size: -1},
		{Request: download.Request{MD5: "c"}, State: download.Complete, File: "Dune.epub"},
		{Request: download.Request{MD5: "d"}, State: download.Failed, Err: fmt.Errorf("open: %w", zlib.ErrNoDownloadsLeft)},
		{Request: download.Request{MD5: "e"}, State: download.Failed, Err: download.ErrInterrupted},
	}}
	rec, body := get(t, newLaunchHandler(t, &fakeSearcher{}, l, Config{}), "/downloads")

	var got struct{ Launches []launch }
	if err := json.Unmarshal([]byte(body), &got); rec.Code != http.StatusOK || err != nil {
		t.Fatalf("GET /downloads = %d %q, want 200 with JSON", rec.Code, body)
	}
	want := []launch{
		{ID: "a", Title: "Going up", State: "downloading", Label: "Launching 25%", Percent: 25, Active: true},
		{ID: "b", State: "downloading", Label: "Launching 1.5 MB", Active: true},
		{ID: "c", State: "complete", Label: "In Orbit", Percent: 100, Detail: "Saved as Dune.epub"},
		{ID: "d", State: "failed", Label: "Retry launch", Detail: "The account has no downloads left today."},
		{ID: "e", State: "failed", Label: "Retry launch", Detail: "A restart interrupted the launch."},
	}
	if !reflect.DeepEqual(got.Launches, want) {
		t.Errorf("launches = %+v\nwant %+v", got.Launches, want)
	}
}

// failingOpener fails every download with err.
type failingOpener struct{ err error }

func (o failingOpener) Open(context.Context, string) (*zlib.File, error) { return nil, o.err }

// TestLaunchErrorsOutliveRestart checks that each failure launchError words is
// worded the same after a restart. The queue keeps only the errors it knows
// of, so one missing from its list would come back as a bare message. Add an
// error here whenever launchError words a new one.
func TestLaunchErrorsOutliveRestart(t *testing.T) {
	for _, cause := range []error{
		zlib.ErrNoDownloadsLeft,
		zlib.ErrLoginRejected,
		context.DeadlineExceeded,
		download.ErrInterrupted,
		download.ErrStalled,
		download.ErrCorrupt,
	} {
		err := fmt.Errorf("open: %w", cause)
		want := launchError(err)
		if strings.HasPrefix(want, "The download failed") {
			t.Errorf("launchError(%v) = %q, a generic message", cause, want)
		}

		dir, state := t.TempDir(), t.TempDir()
		q, qerr := download.New(dir, state, failingOpener{err})
		if qerr != nil {
			t.Fatalf("New returned error: %v", qerr)
		}
		_, _ = q.Launch(download.Request{MD5: "0123456789abcdef0123456789abcdef", Ref: "7/abc"})
		for deadline := time.Now().Add(5 * time.Second); q.Jobs()[0].Active(); time.Sleep(5 * time.Millisecond) {
			if time.Now().After(deadline) {
				t.Fatalf("%v: the launch never failed; jobs: %+v", cause, q.Jobs())
			}
		}
		q.Close()

		q, qerr = download.New(dir, state, failingOpener{err})
		if qerr != nil {
			t.Fatalf("New after restart returned error: %v", qerr)
		}
		jobs := q.Jobs()
		q.Close()
		if len(jobs) != 1 || launchError(jobs[0].Err) != want {
			t.Errorf("%v: after a restart, jobs %+v; want one worded %q", cause, jobs, want)
		}
	}
}

func TestPanelActions(t *testing.T) {
	const failed = "0123456789abcdef0123456789abcdef"
	l := &fakeLauncher{jobs: []download.Job{{Request: download.Request{MD5: failed, Title: "Dune"}, State: download.Failed}}}
	h := newLaunchHandler(t, &fakeSearcher{}, l, Config{Base: "/roketto"})
	do := func(method, target string, header http.Header) *httptest.ResponseRecorder {
		req := httptest.NewRequest(method, target, nil)
		for name, values := range header {
			req.Header[name] = values
		}
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, req)
		return rec
	}

	rec := do(http.MethodPost, "/roketto/downloads/"+failed+"/retry", nil)
	var got launch
	if err := json.Unmarshal(rec.Body.Bytes(), &got); rec.Code != http.StatusAccepted || err != nil ||
		got.ID != failed || got.State != "queued" || got.Title != "Dune" {
		t.Errorf("retry = %d %s, want 202 with the queued launch", rec.Code, rec.Body)
	}
	if rec := do(http.MethodPost, "/roketto/downloads/"+strings.Repeat("f", 32)+"/retry", nil); rec.Code != http.StatusNotFound {
		t.Errorf("retry of no launch = %d, want 404", rec.Code)
	}

	if rec := do(http.MethodDelete, "/roketto/downloads/"+failed, nil); rec.Code != http.StatusNoContent ||
		!reflect.DeepEqual(l.forgot, []string{failed}) {
		t.Errorf("forget = %d, forgot %q; want 204 and %s", rec.Code, l.forgot, failed)
	}
	if rec := do(http.MethodDelete, "/roketto/downloads", nil); rec.Code != http.StatusNoContent || l.cleared != 1 {
		t.Errorf("clear = %d, cleared %d times; want 204 and once", rec.Code, l.cleared)
	}

	// Another site's page cannot make the browser retry or forget either.
	crossSite := http.Header{"Sec-Fetch-Site": {"cross-site"}}
	for _, method := range []string{http.MethodPost, http.MethodDelete} {
		target := "/roketto/downloads/" + failed
		if method == http.MethodPost {
			target += "/retry"
		}
		if rec := do(method, target, crossSite); rec.Code != http.StatusForbidden {
			t.Errorf("cross-site %s %s = %d, want 403", method, target, rec.Code)
		}
	}
	if len(l.retried) != 2 || len(l.forgot) != 1 || l.cleared != 1 {
		t.Errorf("launcher saw %d retries, %d forgets and %d clears after cross-site requests, want 2, 1, 1",
			len(l.retried), len(l.forgot), l.cleared)
	}
}

func TestLaunchesReportAllowance(t *testing.T) {
	counted := time.Date(2026, 10, 13, 14, 5, 0, 0, time.FixedZone("BRT", -3*60*60))
	for _, tc := range []struct {
		allowance download.Allowance
		want      string
	}{
		{download.Allowance{Left: 24, PerDay: 25, At: counted}, `"allowance":{"left":24,"perDay":25,"at":"2026-10-13T17:05:00Z"}`},
		{download.Allowance{Left: 3, At: counted}, `"allowance":{"left":3,"at":"2026-10-13T17:05:00Z"}`},
		{download.Allowance{}, ""}, // not counted yet
	} {
		l := &fakeLauncher{allowance: tc.allowance}
		_, body := get(t, newLaunchHandler(t, &fakeSearcher{}, l, Config{}), "/downloads")
		if tc.want == "" && strings.Contains(body, "allowance") || !strings.Contains(body, tc.want) {
			t.Errorf("%+v: GET /downloads = %s, want %s", tc.allowance, body, cmp.Or(tc.want, "no allowance"))
		}
	}
}

func TestCardShowsItsLaunch(t *testing.T) {
	const md5 = "0123456789abcdef0123456789abcdef"
	s := &fakeSearcher{books: []zlib.Book{{MD5: md5, Ref: "7/abc", Title: "Dune", Format: "epub"}}}
	l := &fakeLauncher{jobs: []download.Job{{Request: download.Request{MD5: md5}, State: download.Complete, File: "Dune.epub"}}}
	_, body := get(t, newLaunchHandler(t, s, l, Config{}), "/?q=dune")

	// Landed, but not disabled: a click asks to relaunch.
	want := `<button class="button launch-button" type="submit" data-state="complete" style="--progress: 100%" title="Saved as Dune.epub">`
	if !strings.Contains(body, want) || !strings.Contains(body, `<span class="label">In Orbit</span>`) {
		t.Errorf("card does not show its landed launch; want %q", want)
	}
	for _, icon := range []string{"rocket-upright", "rocket", "orbit", "burst"} {
		if !strings.Contains(body, `<svg class="`+icon+`"`) {
			t.Errorf("card has no %s icon to switch to", icon)
		}
	}
}

func TestLaunchesStatus(t *testing.T) {
	landed := &fakeLauncher{jobs: []download.Job{{Request: download.Request{MD5: "abc123"}, State: download.Complete}}}
	for _, tc := range []struct {
		name   string
		l      Launcher
		target string
		want   string
	}{
		{"beside the search bar", landed, "/?q=dune",
			`<div class="launches-slot"><aside class="launches" aria-label="Launches">`},
		{"hidden before any launch", &fakeLauncher{}, "/?q=dune",
			`<div class="launches-slot"><aside class="launches" aria-label="Launches" hidden>`},
		{"floating on the home page", landed, "/",
			`<aside class="launches floating" aria-label="Launches">`},
	} {
		_, body := get(t, newLaunchHandler(t, &fakeSearcher{}, tc.l, Config{}), tc.target)
		if !strings.Contains(body, tc.want) || strings.Count(body, `<aside class="launches`) != 1 {
			t.Errorf("%s: page does not hold one launches status like %q", tc.name, tc.want)
		}
	}
}
