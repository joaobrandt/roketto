package web

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"net/url"
	"strings"
	"time"

	"github.com/joaobrandt/roketto/internal/download"
	"github.com/joaobrandt/roketto/internal/zlib"
)

// Launcher downloads files in the background; *download.Queue is the real
// one. The page calls a download a launch: its button sends a book to orbit.
type Launcher interface {
	Launch(download.Request) (download.Job, error)
	Relaunch(download.Request) (download.Job, error)
	Retry(md5 string) (download.Job, error)
	Forget(md5 string)
	ForgetFinished()
	Jobs() []download.Job
	Allowance() download.Allowance
}

// launch is a download as the page shows it, on a card's button and in the
// launches panel. A book not launched yet is newLaunch of the zero Job.
type launch struct {
	ID      string `json:"id"`
	Title   string `json:"title"`
	State   string `json:"state"`            // a download.State; empty before any launch
	Label   string `json:"label"`            // the button's text
	Percent int    `json:"percent"`          // of the file received, when its size is known
	Detail  string `json:"detail,omitempty"` // the saved file, or why the launch failed
	Active  bool   `json:"active"`           // waiting or downloading
}

func newLaunch(j download.Job) launch {
	l := launch{ID: j.MD5, Title: j.Title, State: string(j.State), Active: j.Active()}
	switch j.State {
	case download.Queued:
		l.Label = "Queued"
	case download.Resolving:
		l.Label = "Countdown"
	case download.Downloading:
		if j.Size > 0 {
			l.Percent = int(min(j.Done*100/j.Size, 100))
			l.Label = fmt.Sprintf("Launching %d%%", l.Percent)
		} else {
			l.Label = "Launching " + formatBytes(j.Done)
		}
	case download.Complete:
		l.Label, l.Percent, l.Detail = "In Orbit", 100, "Saved as "+j.File
	case download.Failed:
		l.Label, l.Detail = "Retry launch", launchError(j.Err)
	default:
		l.Label = "Launch to Orbit"
	}
	return l
}

// Disabled reports whether the button is out of use while its launch is
// under way. A failed launch can be retried, and a landed one relaunched.
func (l launch) Disabled() bool {
	return l.Active
}

// launch queues the download a result card's form asks for. The page's script
// asks for JSON back; a plain form post is sent back to the results instead,
// which then show the launch on the card.
//
// A book already landed is downloaded again only when the form says
// relaunch, which the script adds once the button has asked "Relaunch?".
func (h *handler) launch(w http.ResponseWriter, r *http.Request) {
	r.Body = http.MaxBytesReader(w, r.Body, 64<<10)
	launch := h.launcher.Launch
	if r.PostFormValue("relaunch") != "" {
		launch = h.launcher.Relaunch
	}
	req := download.Request{
		MD5:    r.PostFormValue("md5"),
		Ref:    r.PostFormValue("ref"),
		Title:  r.PostFormValue("title"),
		Author: r.PostFormValue("author"),
		Year:   r.PostFormValue("year"),
		Format: r.PostFormValue("format"),
	}
	job, err := launch(req)
	if err != nil {
		refuse(w, err, req.MD5)
		return
	}

	if strings.Contains(r.Header.Get("Accept"), "application/json") {
		writeJSON(w, http.StatusAccepted, newLaunch(job))
		return
	}
	http.Redirect(w, r, h.back(r), http.StatusSeeOther)
}

// allowance is the account's downloads as the page shows them.
type allowance struct {
	Left   int    `json:"left"`
	PerDay int    `json:"perDay,omitempty"`
	At     string `json:"at"` // RFC 3339, for the script to word in local time
}

// retry launches a failed launch again, from the launches panel, which knows
// only its ID: the launcher has the rest.
func (h *handler) retry(w http.ResponseWriter, r *http.Request) {
	md5 := r.PathValue("md5")
	job, err := h.launcher.Retry(md5)
	if err != nil {
		refuse(w, err, md5)
		return
	}
	writeJSON(w, http.StatusAccepted, newLaunch(job))
}

// forget drops a launch from the list, cancelling it if it is in flight.
func (h *handler) forget(w http.ResponseWriter, r *http.Request) {
	h.launcher.Forget(r.PathValue("md5"))
	w.WriteHeader(http.StatusNoContent)
}

// forgetFinished clears the launches that are over from the list.
func (h *handler) forgetFinished(w http.ResponseWriter, _ *http.Request) {
	h.launcher.ForgetFinished()
	w.WriteHeader(http.StatusNoContent)
}

// refuse answers a launch, or a retry, that the launcher turned down.
func refuse(w http.ResponseWriter, err error, md5 string) {
	switch {
	case errors.Is(err, download.ErrInvalidRequest):
		http.Error(w, "That is not a file from the search results.", http.StatusBadRequest)
	case errors.Is(err, download.ErrUnknown):
		http.Error(w, "That launch is no longer listed.", http.StatusNotFound)
	case errors.Is(err, download.ErrQueueFull):
		http.Error(w, "Too many launches are waiting. Try again later.", http.StatusServiceUnavailable)
	default:
		slog.Error("launch failed", "md5", md5, "err", err)
		http.Error(w, "The launch failed.", http.StatusInternalServerError)
	}
}

// launches lists every launch, newest first, for the page's script to follow,
// with the account's downloads left once Z-Library has counted them.
func (h *handler) launches(w http.ResponseWriter, _ *http.Request) {
	jobs := h.launcher.Jobs()
	answer := struct {
		Launches  []launch   `json:"launches"`
		Allowance *allowance `json:"allowance,omitempty"`
	}{Launches: make([]launch, len(jobs))}
	for i, j := range jobs {
		answer.Launches[i] = newLaunch(j)
	}
	if a := h.launcher.Allowance(); !a.At.IsZero() {
		answer.Allowance = &allowance{a.Left, a.PerDay, a.At.UTC().Format(time.RFC3339)}
	}
	writeJSON(w, http.StatusOK, answer)
}

// back is the page a form was posted from, so the browser returns to the same
// results, or the search page when that is unknown.
func (h *handler) back(r *http.Request) string {
	ref, err := url.Parse(r.Referer())
	if err == nil && ref.Host == r.Host && strings.HasPrefix(ref.Path, h.base+"/") {
		return ref.RequestURI()
	}
	return h.base + "/"
}

func writeJSON(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(status)
	if err := json.NewEncoder(w).Encode(v); err != nil {
		slog.Error("write JSON", "err", err)
	}
}

// launchError words a failed launch for the page.
func launchError(err error) string {
	switch {
	case errors.Is(err, zlib.ErrNoDownloadsLeft):
		return "The account has no downloads left today."
	case errors.Is(err, zlib.ErrLoginRejected):
		return "Z-Library refused to sign in again with ZLIB_EMAIL and ZLIB_PASSWORD."
	case errors.Is(err, context.DeadlineExceeded):
		return "The download took too long."
	case errors.Is(err, download.ErrInterrupted):
		return "A restart interrupted the launch."
	case errors.Is(err, download.ErrStalled):
		return "The download stalled, receiving nothing, and was given up."
	case errors.Is(err, download.ErrCorrupt):
		return "The file arrived damaged: it does not match its MD5."
	case err == nil:
		return "The download failed."
	default:
		return "The download failed: " + err.Error()
	}
}

// formatBytes writes n as a size, such as "5.2 MB".
func formatBytes(n int64) string {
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
