package download

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"

	"github.com/joaobrandt/roketto/internal/zlib"
)

// newKeptQueue starts a queue saving into dir and keeping its jobs in state.
func newKeptQueue(t *testing.T, dir, state string, o Opener) *Queue {
	t.Helper()
	q, err := New(dir, state, o)
	if err != nil {
		t.Fatalf("New returned error: %v", err)
	}
	t.Cleanup(q.Close)
	return q
}

func TestJobsOutliveRestart(t *testing.T) {
	dir, state := t.TempDir(), t.TempDir()
	o := &fakeOpener{body: "spice", name: "x.epub"}
	q := newKeptQueue(t, dir, state, o)
	_, _ = q.Launch(duneRequest)
	waitFor(t, q, dune, finished)
	o.setErr(fmt.Errorf("open: %w", zlib.ErrNoDownloadsLeft))
	messiah := Request{MD5: strings.Repeat("f", 32), Ref: "8/def", Title: "Dune Messiah"}
	_, _ = q.Launch(messiah)
	waitFor(t, q, messiah.MD5, finished)
	before := q.Jobs()
	q.Close()

	o.setErr(nil)
	q = newKeptQueue(t, dir, state, o)
	after := q.Jobs()
	if len(after) != 2 {
		t.Fatalf("after a restart the queue holds %+v, want both jobs", after)
	}
	if failed := after[0]; failed.Err == nil || failed.Err.Error() != before[0].Err.Error() ||
		!errors.Is(failed.Err, zlib.ErrNoDownloadsLeft) {
		t.Errorf("failed job's error = %v, want %v, still ErrNoDownloadsLeft", failed.Err, before[0].Err)
	}
	after[0].Err, before[0].Err = nil, nil
	if !reflect.DeepEqual(after, before) {
		t.Errorf("after a restart jobs = %+v\nwant %+v", after, before)
	}

	if job, _ := q.Launch(duneRequest); job.State != Complete {
		t.Errorf("launch after a restart = %+v, want the complete job", job)
	}
	if n := o.openCount(); n != 2 {
		t.Errorf("files were opened %d times, want 2: the landed book not again", n)
	}
}

func TestAllowanceOutlivesRestart(t *testing.T) {
	dir, state := t.TempDir(), t.TempDir()
	q := newKeptQueue(t, dir, state, &fakeOpener{body: "spice", name: "x.epub", allowance: &zlib.Allowance{Left: 7, PerDay: 25}})
	_, _ = q.Launch(duneRequest)
	waitFor(t, q, dune, finished)
	before := q.Allowance()
	q.Close()

	q = newKeptQueue(t, dir, state, &fakeOpener{})
	if after := q.Allowance(); after.Left != 7 || after.PerDay != 25 || !after.At.Equal(before.At) {
		t.Errorf("after a restart allowance = %+v, want %+v", after, before)
	}
}

func TestRestartInterruptsDownload(t *testing.T) {
	dir, state := t.TempDir(), t.TempDir()
	q := newKeptQueue(t, dir, state, &fakeOpener{body: "spice", name: "x.epub", gate: make(chan struct{})})
	_, _ = q.Launch(duneRequest)
	waitFor(t, q, dune, func(j Job) bool { return j.State == Downloading })
	q.Close()

	q = newKeptQueue(t, dir, state, &fakeOpener{})
	if jobs := q.Jobs(); len(jobs) != 1 || jobs[0].State != Failed || !errors.Is(jobs[0].Err, ErrInterrupted) {
		t.Errorf("after a restart jobs = %+v, want the download failed as interrupted", jobs)
	}
}

// A crash leaves jobs in whatever state they were last saved in.
func TestLoadPicksUpAfterCrash(t *testing.T) {
	md5 := func(c string) string { return strings.Repeat(c, 32) }
	dir, state := t.TempDir(), t.TempDir()
	const kept = `{"launches": [
		{"md5": "` + dune + `", "ref": "7/abc", "title": "Waiting", "state": "queued", "size": -1},
		{"md5": "bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb", "ref": "2/b", "state": "resolving", "size": -1},
		{"md5": "cccccccccccccccccccccccccccccccc", "ref": "3/c", "state": "downloading", "size": 10},
		{"md5": "dddddddddddddddddddddddddddddddd", "ref": "4/d", "title": "Landed", "state": "complete", "size": 5, "file": "Landed.epub"},
		{"md5": "eeeeeeeeeeeeeeeeeeeeeeeeeeeeeeee", "ref": "5/e", "state": "failed", "size": -1, "error": "open: zlib: no downloads left today", "cause": "zlib: no downloads left today"},
		{"md5": "ffffffffffffffffffffffffffffffff", "ref": "6/f", "state": "failed", "size": -1, "error": "something odd"},
		{"md5": "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa", "title": "No reference", "state": "queued", "size": -1},
		{"md5": "` + dune + `", "state": "complete"},
		{"md5": "nope", "state": "complete"},
		{"md5": "00000000000000000000000000000000", "state": "orbiting"}
	]}`
	if err := os.WriteFile(filepath.Join(state, stateFile), []byte(kept), 0o600); err != nil {
		t.Fatal(err)
	}
	q := newKeptQueue(t, dir, state, &fakeOpener{body: "spice", name: "x.epub"})

	if job := waitFor(t, q, dune, finished); job.State != Complete || job.File != "Waiting.epub" {
		t.Errorf("waiting job = %+v, want it queued again and landed", job)
	}
	jobs := q.Jobs()
	var order []string
	for _, j := range jobs {
		order = append(order, j.MD5)
	}
	// The job with no reference to download it by is dropped, as are those
	// with no MD5 or no known state.
	if want := []string{md5("f"), md5("e"), md5("d"), md5("c"), md5("b"), dune}; !slices.Equal(order, want) {
		t.Fatalf("jobs = %v, want them in the order kept, newest first", order)
	}
	for _, j := range jobs[3:5] {
		if j.State != Failed || j.Done != 0 || !errors.Is(j.Err, ErrInterrupted) {
			t.Errorf("job under way = %+v, want it failed as interrupted", j)
		}
	}
	if j := jobs[2]; j.State != Complete || j.Done != 5 || j.Err != nil {
		t.Errorf("landed job = %+v, want 5 of 5 bytes", j)
	}
	if j := jobs[1]; !errors.Is(j.Err, zlib.ErrNoDownloadsLeft) || j.Err.Error() != "open: zlib: no downloads left today" {
		t.Errorf("failed job's error = %v, want its message, still ErrNoDownloadsLeft", j.Err)
	}
	if j := jobs[0]; j.Err == nil || j.Err.Error() != "something odd" {
		t.Errorf("failed job's error = %v, want its message", j.Err)
	}
}

func TestForgetFinished(t *testing.T) {
	dir, state := t.TempDir(), t.TempDir()
	const kept = `{"launches": [
		{"md5": "dddddddddddddddddddddddddddddddd", "state": "complete", "size": 5, "file": "Landed.epub"},
		{"md5": "eeeeeeeeeeeeeeeeeeeeeeeeeeeeeeee", "state": "failed", "size": -1, "error": "something odd"}
	]}`
	if err := os.WriteFile(filepath.Join(state, stateFile), []byte(kept), 0o600); err != nil {
		t.Fatal(err)
	}
	q := newKeptQueue(t, dir, state, &fakeOpener{body: "spice", name: "x.epub", gate: make(chan struct{})})
	_, _ = q.Launch(duneRequest)
	waitFor(t, q, dune, func(j Job) bool { return j.State == Downloading })

	q.ForgetFinished()
	if jobs := q.Jobs(); len(jobs) != 1 || jobs[0].MD5 != dune {
		t.Errorf("jobs = %+v, want only the one under way", jobs)
	}
}

func TestUnreadableStateFileIsReplaced(t *testing.T) {
	dir, state := t.TempDir(), t.TempDir()
	if err := os.WriteFile(filepath.Join(state, stateFile), []byte("{not json"), 0o600); err != nil {
		t.Fatal(err)
	}
	q := newKeptQueue(t, dir, state, &fakeOpener{body: "spice", name: "x.epub"})
	if jobs := q.Jobs(); len(jobs) != 0 {
		t.Fatalf("jobs = %+v, want none", jobs)
	}
	_, _ = q.Launch(duneRequest)
	waitFor(t, q, dune, finished)
	q.Close()

	data, err := os.ReadFile(filepath.Join(state, stateFile))
	var s saved
	if err == nil {
		err = json.Unmarshal(data, &s)
	}
	if err != nil || len(s.Launches) != 1 || s.Launches[0].State != Complete {
		t.Errorf("state file = %s, %v; want the landed job", data, err)
	}
	if entries, _ := os.ReadDir(state); len(entries) != 1 {
		t.Errorf("state folder holds %v, want only the state file", entries)
	}
}

func TestNewChecksStateFolder(t *testing.T) {
	dir := t.TempDir()
	if _, err := New(dir, filepath.Join(dir, "missing"), &fakeOpener{}); err == nil {
		t.Error("New with a missing state folder returned no error")
	}
}
