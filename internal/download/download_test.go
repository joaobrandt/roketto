package download

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/joaobrandt/roketto/internal/zlib"
)

// dune is the MD5 of "spice", the file most tests download.
const dune = "77f4de0c4db55dec736561ac64c7ea6b"

// fakeOpener serves body for every reference under the name Z-Library would
// give it, with allowance, failing instead while err is set. A non-nil gate
// holds each body open until it is closed, and a pause hands it out a byte at
// a time.
type fakeOpener struct {
	body      string
	name      string
	allowance *zlib.Allowance
	gate      chan struct{}
	pause     time.Duration

	mu    sync.Mutex
	err   error
	opens int
}

func (f *fakeOpener) Open(ctx context.Context, _ string) (*zlib.File, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.opens++
	if f.err != nil {
		return nil, f.err
	}
	var body io.Reader = strings.NewReader(f.body)
	if f.gate != nil {
		body = io.MultiReader(strings.NewReader(f.body[:1]), &gated{ctx, f.gate, strings.NewReader(f.body[1:])})
	}
	if f.pause > 0 {
		body = &trickle{ctx, f.body, f.pause}
	}
	return &zlib.File{Name: f.name, Size: int64(len(f.body)), Body: io.NopCloser(body), Allowance: f.allowance}, nil
}

func (f *fakeOpener) setErr(err error) {
	f.mu.Lock()
	f.err = err
	f.mu.Unlock()
}

func (f *fakeOpener) openCount() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.opens
}

// gated blocks reading r until gate closes or ctx ends.
type gated struct {
	ctx  context.Context
	gate chan struct{}
	r    io.Reader
}

func (g *gated) Read(p []byte) (int, error) {
	select {
	case <-g.gate:
		return g.r.Read(p)
	case <-g.ctx.Done():
		return 0, g.ctx.Err()
	}
}

// trickle reads out s a byte at a time, each after a pause, until ctx ends.
type trickle struct {
	ctx   context.Context
	s     string
	pause time.Duration
}

func (t *trickle) Read(p []byte) (int, error) {
	if t.s == "" {
		return 0, io.EOF
	}
	select {
	case <-time.After(t.pause):
	case <-t.ctx.Done():
		return 0, t.ctx.Err()
	}
	n := copy(p[:1], t.s)
	t.s = t.s[n:]
	return n, nil
}

func newQueue(t *testing.T, o Opener) (*Queue, string) {
	t.Helper()
	dir := t.TempDir()
	q, err := New(dir, "", o)
	if err != nil {
		t.Fatalf("New returned error: %v", err)
	}
	t.Cleanup(q.Close)
	return q, dir
}

// waitFor polls q until the job for md5 satisfies done.
func waitFor(t *testing.T, q *Queue, md5 string, done func(Job) bool) Job {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for {
		for _, j := range q.Jobs() {
			if j.MD5 == md5 && done(j) {
				return j
			}
		}
		if time.Now().After(deadline) {
			t.Fatalf("job %s never got there; jobs: %+v", md5, q.Jobs())
		}
		time.Sleep(5 * time.Millisecond)
	}
}

func finished(j Job) bool { return !j.Active() }

var duneRequest = Request{MD5: dune, Ref: "7/abc", Title: "Dune", Author: "Frank Herbert; Brian Herbert", Year: "1965", Format: "epub"}

func TestLaunchSavesFile(t *testing.T) {
	q, dir := newQueue(t, &fakeOpener{body: "spice", name: "Dune (Frank Herbert) (z-lib.example).EPUB"})

	job, err := q.Launch(duneRequest)
	if err != nil || job.State != Queued {
		t.Fatalf("Launch = %+v, %v; want a queued job", job, err)
	}
	job = waitFor(t, q, dune, finished)

	const want = "Frank Herbert - Dune (1965).epub"
	if job.State != Complete || job.File != want || job.Done != 5 || job.Size != 5 {
		t.Fatalf("job = %+v, want complete as %q with 5 of 5 bytes", job, want)
	}
	info, err := os.Stat(filepath.Join(dir, want))
	if err != nil {
		t.Fatal(err)
	}
	if got, _ := os.ReadFile(filepath.Join(dir, want)); string(got) != "spice" || info.Mode().Perm() != 0o644 {
		t.Errorf("saved %q with mode %v, want %q with mode 0644", got, info.Mode().Perm(), "spice")
	}
	if entries, _ := os.ReadDir(dir); len(entries) != 1 {
		t.Errorf("folder holds %d entries, want only the book", len(entries))
	}
}

func TestLaunchNumbersATakenName(t *testing.T) {
	q, dir := newQueue(t, &fakeOpener{body: "spice", name: "x.epub"})
	if err := os.WriteFile(filepath.Join(dir, "Frank Herbert - Dune (1965).epub"), []byte("old"), 0o644); err != nil {
		t.Fatal(err)
	}

	_, _ = q.Launch(duneRequest)
	if job := waitFor(t, q, dune, finished); job.File != "Frank Herbert - Dune (1965) (2).epub" {
		t.Errorf("saved as %q, want the name numbered", job.File)
	}
	if got, _ := os.ReadFile(filepath.Join(dir, "Frank Herbert - Dune (1965).epub")); string(got) != "old" {
		t.Error("the existing file was overwritten")
	}
}

func TestFailedLaunchCanBeRetried(t *testing.T) {
	o := &fakeOpener{body: "spice", name: "x.epub", err: zlib.ErrNoDownloadsLeft}
	q, _ := newQueue(t, o)

	_, _ = q.Launch(duneRequest)
	if job := waitFor(t, q, dune, finished); job.State != Failed || !errors.Is(job.Err, zlib.ErrNoDownloadsLeft) {
		t.Fatalf("job = %+v, want failed with ErrNoDownloadsLeft", job)
	}

	o.setErr(nil)
	if job, _ := q.Launch(duneRequest); job.State != Queued {
		t.Fatalf("relaunch = %+v, want queued again", job)
	}
	if job := waitFor(t, q, dune, finished); job.State != Complete || job.Err != nil {
		t.Errorf("job = %+v, want complete", job)
	}
	if n := len(q.Jobs()); n != 1 {
		t.Errorf("queue holds %d jobs after a retry, want 1", n)
	}
}

func TestLaunchDoesNotDownloadTwice(t *testing.T) {
	o := &fakeOpener{body: "spice", name: "x.epub", gate: make(chan struct{})}
	q, _ := newQueue(t, o)

	_, _ = q.Launch(duneRequest)
	job := waitFor(t, q, dune, func(j Job) bool { return j.State == Downloading })
	if job.Size != 5 || job.Done != 1 {
		t.Errorf("downloading job = %+v, want 1 of 5 bytes", job)
	}
	if again, _ := q.Launch(duneRequest); again.State != Downloading {
		t.Errorf("second launch = %+v, want the job under way", again)
	}
	if again, _ := q.Relaunch(duneRequest); again.State != Downloading {
		t.Errorf("relaunch = %+v, want the job under way", again)
	}
	close(o.gate)
	waitFor(t, q, dune, finished)
	if again, _ := q.Launch(duneRequest); again.State != Complete {
		t.Errorf("launch after landing = %+v, want the complete job", again)
	}
	if n := o.openCount(); n != 1 {
		t.Errorf("file was opened %d times, want 1", n)
	}
}

func TestRelaunchDownloadsAgain(t *testing.T) {
	o := &fakeOpener{body: "spice", name: "x.epub"}
	q, _ := newQueue(t, o)
	_, _ = q.Launch(duneRequest)
	waitFor(t, q, dune, finished)

	if job, _ := q.Relaunch(duneRequest); job.State != Queued {
		t.Fatalf("relaunch = %+v, want queued again", job)
	}
	if job := waitFor(t, q, dune, finished); job.State != Complete || job.File != "Frank Herbert - Dune (1965) (2).epub" {
		t.Errorf("job = %+v, want complete under a numbered name", job)
	}
	if n := o.openCount(); n != 2 {
		t.Errorf("file was opened %d times, want 2", n)
	}
	if n := len(q.Jobs()); n != 1 {
		t.Errorf("queue holds %d jobs after a relaunch, want 1", n)
	}
}

func TestDamagedFileIsNotSaved(t *testing.T) {
	q, dir := newQueue(t, &fakeOpener{body: "spicy", name: "x.epub"})
	_, _ = q.Launch(duneRequest)

	if job := waitFor(t, q, dune, finished); job.State != Failed || !errors.Is(job.Err, ErrCorrupt) {
		t.Errorf("job = %+v, want failed as corrupt", job)
	}
	if entries, _ := os.ReadDir(dir); len(entries) != 0 {
		t.Errorf("folder holds %v, want nothing", entries)
	}
}

// TestForgetAbandonsDownload forgets a launch under way, then launches it
// again: the abandoned download must leave nothing behind, nor touch the new
// launch as it winds down.
func TestForgetAbandonsDownload(t *testing.T) {
	o := &fakeOpener{body: "spice", name: "x.epub", gate: make(chan struct{})}
	q, dir := newQueue(t, o)
	_, _ = q.Launch(duneRequest)
	waitFor(t, q, dune, func(j Job) bool { return j.State == Downloading })

	q.Forget(dune)
	if jobs := q.Jobs(); len(jobs) != 0 {
		t.Fatalf("jobs after Forget = %+v, want none", jobs)
	}
	for deadline := time.Now().Add(5 * time.Second); ; time.Sleep(5 * time.Millisecond) {
		if entries, _ := os.ReadDir(dir); len(entries) == 0 {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("the abandoned download's partial file was never removed")
		}
	}

	if job, _ := q.Launch(duneRequest); job.State != Queued {
		t.Fatalf("launch after Forget = %+v, want queued afresh", job)
	}
	close(o.gate)
	if job := waitFor(t, q, dune, finished); job.State != Complete || job.File != "Frank Herbert - Dune (1965).epub" {
		t.Errorf("job = %+v, want complete under the first name", job)
	}
}

// TestForgetWhileQueued forgets a launch still waiting for a worker and
// launches it again, leaving its MD5 queued twice: it is downloaded once.
func TestForgetWhileQueued(t *testing.T) {
	o := &fakeOpener{body: "spice", name: "x.epub", gate: make(chan struct{})}
	q, _ := newQueue(t, o)
	for _, c := range "123" { // keep every worker busy
		md5 := strings.Repeat(string(c), 32)
		_, _ = q.Launch(Request{MD5: md5, Ref: "1/" + string(c)})
		waitFor(t, q, md5, func(j Job) bool { return j.State == Downloading })
	}
	_, _ = q.Launch(duneRequest)

	q.Forget(dune)
	if job, _ := q.Launch(duneRequest); job.State != Queued {
		t.Fatalf("launch after Forget = %+v, want queued afresh", job)
	}
	close(o.gate)
	if job := waitFor(t, q, dune, finished); job.State != Complete {
		t.Errorf("job = %+v, want complete", job)
	}
	q.Close()
	if n := o.openCount(); n != 4 {
		t.Errorf("files were opened %d times, want 4: the busy three, and Dune once", n)
	}
}

func TestRetryUsesLaunchDetails(t *testing.T) {
	o := &fakeOpener{body: "spice", name: "x.epub", err: zlib.ErrNoDownloadsLeft}
	q, _ := newQueue(t, o)
	if _, err := q.Retry(dune); !errors.Is(err, ErrUnknown) {
		t.Errorf("Retry of no launch = %v, want ErrUnknown", err)
	}
	_, _ = q.Launch(duneRequest)
	waitFor(t, q, dune, finished)

	o.setErr(nil)
	if job, err := q.Retry(strings.ToUpper(dune)); err != nil || job.State != Queued {
		t.Fatalf("Retry = %+v, %v; want queued again", job, err)
	}
	if job := waitFor(t, q, dune, finished); job.State != Complete || job.File != "Frank Herbert - Dune (1965).epub" {
		t.Errorf("job = %+v, want complete, named from the first launch", job)
	}
	if job, _ := q.Retry(dune); job.State != Complete || o.openCount() != 2 {
		t.Errorf("Retry of a landed launch = %+v after %d opens, want it as it was", job, o.openCount())
	}
}

// shortStall gives up on a stalled transfer after d, for one test.
func shortStall(t *testing.T, d time.Duration) {
	t.Helper()
	old := stallTimeout
	stallTimeout = d
	t.Cleanup(func() { stallTimeout = old })
}

func TestStalledDownloadFails(t *testing.T) {
	shortStall(t, 100*time.Millisecond)
	q, dir := newQueue(t, &fakeOpener{body: "spice", name: "x.epub", gate: make(chan struct{})})
	_, _ = q.Launch(duneRequest)

	if job := waitFor(t, q, dune, finished); job.State != Failed || !errors.Is(job.Err, ErrStalled) {
		t.Errorf("job = %+v, want failed as stalled", job)
	}
	if entries, _ := os.ReadDir(dir); len(entries) != 0 {
		t.Errorf("folder holds %v, want nothing", entries)
	}
}

// TestSlowDownloadIsNotStalled checks that only a pause stalls a transfer:
// this one takes longer than stallTimeout, but never waits that long.
func TestSlowDownloadIsNotStalled(t *testing.T) {
	shortStall(t, 100*time.Millisecond)
	q, _ := newQueue(t, &fakeOpener{body: "spice", name: "x.epub", pause: 30 * time.Millisecond})
	_, _ = q.Launch(duneRequest)

	if job := waitFor(t, q, dune, finished); job.State != Complete {
		t.Errorf("job = %+v, want complete", job)
	}
}

func TestAllowanceIsCounted(t *testing.T) {
	o := &fakeOpener{body: "spice", name: "x.epub", allowance: &zlib.Allowance{Left: 24, PerDay: 25}}
	q, _ := newQueue(t, o)
	if a := q.Allowance(); !a.At.IsZero() {
		t.Errorf("allowance before any launch = %+v, want none", a)
	}
	_, _ = q.Launch(duneRequest)
	waitFor(t, q, dune, finished)
	if a := q.Allowance(); a.Left != 24 || a.PerDay != 25 || a.At.IsZero() {
		t.Errorf("allowance = %+v, want 24 of 25 left, counted now", a)
	}

	// Running out says none are left, keeping the downloads a day.
	o.setErr(fmt.Errorf("open: %w", zlib.ErrNoDownloadsLeft))
	messiah := Request{MD5: strings.Repeat("f", 32), Ref: "8/def"}
	_, _ = q.Launch(messiah)
	waitFor(t, q, messiah.MD5, finished)
	if a := q.Allowance(); a.Left != 0 || a.PerDay != 25 {
		t.Errorf("allowance = %+v, want 0 of 25 left", a)
	}
}

func TestLaunchRejectsInvalidRequest(t *testing.T) {
	q, _ := newQueue(t, &fakeOpener{})
	for _, md5 := range []string{"", "abc", "../../etc/passwd", strings.Repeat("g", 32)} {
		if _, err := q.Launch(Request{MD5: md5, Ref: "7/abc"}); !errors.Is(err, ErrInvalidRequest) {
			t.Errorf("Launch(MD5 %q) = %v, want ErrInvalidRequest", md5, err)
		}
	}
	for _, ref := range []string{"", "7", "../../etc/passwd", "7/abc/file"} {
		if _, err := q.Launch(Request{MD5: dune, Ref: ref}); !errors.Is(err, ErrInvalidRequest) {
			t.Errorf("Launch(ref %q) = %v, want ErrInvalidRequest", ref, err)
		}
	}
	if _, err := q.Launch(Request{MD5: strings.ToUpper(dune), Ref: " 7/abc "}); err != nil {
		t.Errorf("Launch of an upper-case MD5 = %v, want it accepted", err)
	}
}

func TestCloseRemovesPartialFile(t *testing.T) {
	dir := t.TempDir()
	q, err := New(dir, "", &fakeOpener{body: "spice", name: "x.epub", gate: make(chan struct{})})
	if err != nil {
		t.Fatal(err)
	}
	_, _ = q.Launch(duneRequest)
	waitFor(t, q, dune, func(j Job) bool { return j.State == Downloading })

	q.Close()
	if entries, _ := os.ReadDir(dir); len(entries) != 0 {
		t.Errorf("folder holds %v after Close, want nothing", entries)
	}
}

func TestNewRemovesStalePartialFiles(t *testing.T) {
	dir := t.TempDir()
	for _, name := range []string{".roketto-123.part", "keep.epub", ".roketto-notes"} {
		if err := os.WriteFile(filepath.Join(dir, name), nil, 0o644); err != nil {
			t.Fatal(err)
		}
	}
	q, err := New(dir, "", &fakeOpener{})
	if err != nil {
		t.Fatal(err)
	}
	q.Close()

	var left []string
	entries, _ := os.ReadDir(dir)
	for _, e := range entries {
		left = append(left, e.Name())
	}
	if strings.Join(left, ",") != ".roketto-notes,keep.epub" {
		t.Errorf("folder holds %v, want only the partial file gone", left)
	}
}

func TestCheckFolder(t *testing.T) {
	dir := t.TempDir()
	file := filepath.Join(dir, "book.epub")
	if err := os.WriteFile(file, nil, 0o644); err != nil {
		t.Fatal(err)
	}
	if err := CheckFolder(dir); err != nil {
		t.Errorf("CheckFolder(folder) = %v, want nil", err)
	}
	for _, bad := range []string{filepath.Join(dir, "missing"), file} {
		if err := CheckFolder(bad); err == nil {
			t.Errorf("CheckFolder(%q) returned no error", bad)
		}
	}
}

func TestFileName(t *testing.T) {
	for _, tc := range []struct {
		r    Request
		ext  string
		want string
	}{
		{duneRequest, "epub", "Frank Herbert - Dune (1965).epub"},
		{Request{MD5: dune, Title: "Dune"}, "pdf", "Dune.pdf"},
		{Request{MD5: dune, Title: `AC/DC: "Live"?`, Author: "a\\b"}, "epub", `a_b - AC_DC_ _Live__.epub`},
		{Request{MD5: dune, Title: "..hidden\x00 \t name.."}, "epub", "hidden name.epub"},
		{Request{MD5: dune}, "epub", dune + ".epub"},
		{Request{MD5: dune, Title: "Dune"}, "", "Dune"},
	} {
		if got := fileName(clean(tc.r), tc.ext); got != tc.want {
			t.Errorf("fileName(%+v, %q) = %q, want %q", tc.r, tc.ext, got, tc.want)
		}
	}

	long := fileName(Request{Title: strings.Repeat("é", 300)}, "epub")
	if len(long) > maxName+len(".epub") || !strings.HasSuffix(long, "é.epub") {
		t.Errorf("long name = %d bytes ending %q, want it cut whole runes short of %d", len(long), long[len(long)-8:], maxName)
	}
}

func TestClean(t *testing.T) {
	got := clean(Request{MD5: " " + strings.ToUpper(dune) + " ", Year: "circa 1965", Format: "../epub"})
	if got.MD5 != dune || got.Year != "" || got.Format != "" {
		t.Errorf("clean = %+v, want the MD5 lower-cased and the bad year and format dropped", got)
	}
}

func TestExtension(t *testing.T) {
	for _, tc := range []struct{ name, format, want string }{
		{"Dune (z-lib.example).EPUB", "pdf", "epub"},
		{"no extension", "pdf", "pdf"},
		{"weird.tar.gzipped", "epub", "epub"},
	} {
		if got := extension(tc.name, tc.format); got != tc.want {
			t.Errorf("extension(%q, %q) = %q, want %q", tc.name, tc.format, got, tc.want)
		}
	}
}
