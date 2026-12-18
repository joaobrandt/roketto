// Package web serves roketto's search page: a form modelled on Shelfmark's
// direct search, and the results rendered as its compact cards.
//
// The page is plain server-rendered HTML driven by a GET form, so every search
// has a shareable URL and works without JavaScript; the bundled script only
// adds conveniences on top.
package web

import (
	"bytes"
	"cmp"
	"context"
	"crypto/sha256"
	"embed"
	"encoding/hex"
	"errors"
	"fmt"
	"html/template"
	"io/fs"
	"log/slog"
	"net/http"
	"net/url"
	"slices"
	"strconv"
	"strings"

	"github.com/joaobrandt/roketto/internal/zlib"
)

//go:embed templates static
var assets embed.FS

// Searcher runs a search; *zlib.Client is the real one.
type Searcher interface {
	Search(ctx context.Context, q zlib.Query) (zlib.Results, error)
}

type handler struct {
	searcher Searcher
	launcher Launcher
	defaults Defaults
	base     string
	tmpl     *template.Template
}

// New returns the web interface's handler, searching through s, downloading
// through l, and served as c sets out.
func New(s Searcher, l Launcher, c Config) (http.Handler, error) {
	if err := c.Validate(); err != nil {
		return nil, err
	}

	// The files are embedded, so neither step can fail at runtime.
	static, err := fs.Sub(assets, "static")
	if err != nil {
		panic(err)
	}
	versions, err := assetVersions(static)
	if err != nil {
		panic(err)
	}

	h := &handler{
		searcher: s,
		launcher: l,
		defaults: c.Defaults,
		base:     c.Base,
		tmpl: template.Must(template.New("").Funcs(template.FuncMap{
			"asset":       assetURL(c.Base, versions),
			"path":        func(p string) string { return c.Base + p },
			"delay":       animationDelay,
			"placeholder": func(field string) string { return placeholders[field] },
			"gridIcon":    gridIcon,
		}).ParseFS(assets, "templates/*.html")),
	}

	mux := http.NewServeMux()
	mux.HandleFunc("GET /{$}", h.index)
	mux.HandleFunc("POST /downloads", h.launch)
	mux.HandleFunc("GET /downloads", h.launches)
	mux.HandleFunc("DELETE /downloads", h.forgetFinished)
	mux.HandleFunc("POST /downloads/{md5}/retry", h.retry)
	mux.HandleFunc("DELETE /downloads/{md5}", h.forget)
	mux.Handle("GET /static/", http.StripPrefix("/static/", cacheVersioned(http.FileServerFS(static))))
	// Browsers ask for this whether or not the page links it.
	mux.HandleFunc("GET /favicon.ico", func(w http.ResponseWriter, r *http.Request) {
		http.ServeFileFS(w, r, static, "favicon.ico")
	})
	// For a container's health check, which "roketto health" asks: answering
	// at all is the news.
	mux.HandleFunc("GET /healthz", func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "text/plain; charset=utf-8")
		w.Header().Set("Cache-Control", "no-store")
		fmt.Fprintln(w, "ok")
	})
	// Launches are the one thing a request changes, so another site must not
	// be able to make a visitor's browser launch, retry or forget one.
	var served http.Handler = http.NewCrossOriginProtection().Handler(mux)
	if c.Base != "" {
		served = under(c.Base, served)
	}
	return secureHeaders(served), nil
}

// secureHeaders sets the headers every response carries. No other site may
// frame the page, where a visitor could be tricked into clicking a launch,
// and browsers take each file as the type it is served as, never guessing.
func secureHeaders(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		h := w.Header()
		h.Set("Content-Security-Policy", "frame-ancestors 'none'")
		h.Set("X-Content-Type-Options", "nosniff")
		next.ServeHTTP(w, r)
	})
}

// under serves next beneath base and nothing outside it. The bare base
// redirects to the page at base/, as ServeMux does for a directory.
func under(base string, next http.Handler) http.Handler {
	strip := http.StripPrefix(base, next)
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case strings.HasPrefix(r.URL.Path, base+"/"):
			strip.ServeHTTP(w, r)
		case r.URL.Path == base:
			target := base + "/"
			if r.URL.RawQuery != "" {
				target += "?" + r.URL.RawQuery
			}
			http.Redirect(w, r, target, http.StatusMovedPermanently)
		default:
			http.NotFound(w, r)
		}
	})
}

// assetVersions fingerprints every static file by its content. Linking a file
// with its fingerprint changes the URL whenever the file changes, so browsers
// fetch a new icon or stylesheet instead of keeping a stale cached one.
func assetVersions(static fs.FS) (map[string]string, error) {
	versions := map[string]string{}
	err := fs.WalkDir(static, ".", func(name string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			return err
		}
		data, err := fs.ReadFile(static, name)
		if err != nil {
			return err
		}
		sum := sha256.Sum256(data)
		versions[name] = hex.EncodeToString(sum[:4])
		return nil
	})
	return versions, err
}

// assetURL returns the template function that links a static file by its
// fingerprinted URL beneath base. Naming a file that does not exist fails the
// render, so a typo cannot ship as a broken link.
func assetURL(base string, versions map[string]string) func(string) (string, error) {
	return func(name string) (string, error) {
		v, ok := versions[name]
		if !ok {
			return "", fmt.Errorf("no static file %q", name)
		}
		return base + "/static/" + name + "?v=" + v, nil
	}
}

// cacheVersioned lets browsers keep a fingerprinted file for good: its URL
// changes when its content does.
func cacheVersioned(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Query().Has("v") {
			w.Header().Set("Cache-Control", "public, max-age=31536000, immutable")
		}
		next.ServeHTTP(w, r)
	})
}

// index renders the search page, running the search first when the request
// carries one.
func (h *handler) index(w http.ResponseWriter, r *http.Request) {
	f := parseForm(r.URL.Query(), h.defaults)
	p := newPage(f, h.defaults)
	for _, j := range h.launcher.Jobs() {
		p.launches[j.MD5] = newLaunch(j)
	}

	status := http.StatusOK
	if q, ok := f.query(); ok {
		p.Searched = true
		res, err := h.searcher.Search(r.Context(), q)
		if err != nil {
			slog.Error("search failed", "query", f.Q, "field", f.Field, "page", f.Page, "err", err)
			p.Err = errorMessage(err)
			status = http.StatusBadGateway
		}
		p.Books = res.Books
		if res.More {
			// The same search, a page on.
			next := r.URL.Query()
			next.Set("page", strconv.Itoa(max(f.Page, 1)+1))
			p.NextPage = h.base + "/?" + next.Encode()
		}
	}

	// Rendered into a buffer first so a template error cannot leave a
	// half-written page behind a 200.
	var buf bytes.Buffer
	if err := h.tmpl.ExecuteTemplate(&buf, "index.html", p); err != nil {
		slog.Error("render page", "err", err)
		http.Error(w, "internal error", http.StatusInternalServerError)
		return
	}
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.WriteHeader(status)
	_, _ = buf.WriteTo(w)
}

// form is the search as submitted.
type form struct {
	Field     string // one of fields; says what the text is
	Q         string
	Languages []string // codes, such as "en"
	Formats   []string
	Sort      string
	Page      int // of the results, from 1; 0 when not given
}

// parseForm reads the submitted search. The form always submits field, so a
// request without it did not come from the form — a fresh page, or a typed or
// bookmarked URL — and takes the defaults for any option it leaves unset. A
// request from the form keeps exactly what was ticked, even nothing.
func parseForm(v url.Values, d Defaults) form {
	f := form{
		Field:     v.Get("field"),
		Q:         strings.TrimSpace(v.Get("q")),
		Languages: nonEmpty(v["lang"]),
		Formats:   nonEmpty(v["format"]),
		Sort:      v.Get("sort"),
	}
	if n, err := strconv.Atoi(v.Get("page")); err == nil && n > 0 {
		f.Page = n
	}
	if !v.Has("field") {
		if !v.Has("lang") {
			f.Languages = slices.Clone(d.Languages)
		}
		if !v.Has("format") {
			f.Formats = slices.Clone(d.Formats)
		}
	}
	if _, ok := placeholders[f.Field]; !ok {
		f.Field = "general"
	}
	return f
}

// query turns the form into a search, reporting false when there is nothing
// to search for.
func (f form) query() (zlib.Query, bool) {
	if f.Q == "" {
		return zlib.Query{}, false
	}
	text := f.Q
	if f.Field == "isbn" {
		// The catalogue holds ISBNs as bare digits.
		text = strings.NewReplacer("-", "", " ", "").Replace(text)
		if text == "" {
			return zlib.Query{}, false
		}
	}
	return zlib.Query{
		Text:      text,
		Languages: zlibLanguages(f.Languages),
		Formats:   f.Formats,
		Sort:      f.Sort,
		Page:      f.Page,
	}, true
}

// zlibLanguages names the languages with the given codes as Z-Library does.
// A code the form does not offer, from a typed URL, goes as it is.
func zlibLanguages(codes []string) []string {
	if len(codes) == 0 {
		return nil
	}
	names := make([]string, len(codes))
	for i, code := range codes {
		names[i] = cmp.Or(languageNames[code], code)
	}
	return names
}

func nonEmpty(values []string) []string {
	return slices.DeleteFunc(slices.Clone(values), func(s string) bool { return s == "" })
}

// errorMessage words a failed search for the page.
func errorMessage(err error) string {
	switch {
	case errors.Is(err, zlib.ErrLoginRejected):
		return "Z-Library refused to sign in again with ZLIB_EMAIL and ZLIB_PASSWORD."
	case errors.Is(err, context.DeadlineExceeded):
		return "Z-Library took too long to answer. Try again."
	default:
		return "The search failed: " + err.Error()
	}
}

// gridIcon draws an n×n grid of rounded squares, the density picker's icons.
func gridIcon(n int) template.HTML {
	const size, gap = 24.0, 2.0
	cell := (size - gap*float64(n-1)) / float64(n)
	var b strings.Builder
	b.WriteString(`<svg viewBox="0 0 24 24" aria-hidden="true">`)
	for row := range n {
		for col := range n {
			fmt.Fprintf(&b, `<rect x="%.2f" y="%.2f" width="%.2f" height="%.2f" rx="%.2f"/>`,
				float64(col)*(cell+gap), float64(row)*(cell+gap), cell, cell, cell/5)
		}
	}
	b.WriteString(`</svg>`)
	return template.HTML(b.String())
}

// animationDelay staggers the cards' entrance as Shelfmark does, capped so a
// long result list does not take seconds to finish appearing.
func animationDelay(i int) template.CSS {
	return template.CSS(strconv.Itoa(min(i*50, 1000)) + "ms")
}
