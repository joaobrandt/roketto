// Package download saves files from Z-Library to a folder in the background,
// a few at a time, much as Shelfmark's download queue does.
//
// A file is written under a hidden temporary name in the folder itself and
// renamed into place once complete, so whatever watches the folder, such as a
// library's auto-import, never sees a partial file.
//
// Given a state folder, the queue also keeps its jobs there, in
// launches.json, so they outlive a restart.
package download

import (
	"context"
	"crypto/md5"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"log/slog"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/joaobrandt/roketto/internal/zlib"
)

const (
	workers    = 3   // files downloading at once, Shelfmark's default
	maxPending = 100 // files waiting for a worker
	maxJobs    = 200 // jobs remembered; the oldest finished ones go first
	timeout    = time.Hour

	// Partial files are named partPrefix + random + partSuffix.
	partPrefix = ".roketto-"
	partSuffix = ".part"
)

// stallTimeout gives up on a transfer that sends nothing for that long, well
// before its timeout. It is a variable so that tests need not wait for it.
var stallTimeout = 2 * time.Minute

var (
	// ErrInvalidRequest is returned for a request that does not name a file:
	// it lacks the file's MD5, or its reference on Z-Library.
	ErrInvalidRequest = errors.New("download: the request does not name a file")
	// ErrQueueFull is returned when too many files are already waiting.
	ErrQueueFull = errors.New("download: too many files waiting")
	// ErrUnknown is returned for a job the queue does not have.
	ErrUnknown = errors.New("download: no such job")
	// ErrInterrupted is why a job failed when the queue closed, or the
	// program stopped, while it was under way.
	ErrInterrupted = errors.New("download: interrupted by a restart")
	// ErrStalled is why a job failed when its transfer sent nothing for
	// too long.
	ErrStalled = errors.New("download: stalled, receiving nothing")
	// ErrCorrupt is why a job failed when the file received does not match
	// its MD5.
	ErrCorrupt = errors.New("download: the file received does not match its MD5")

	// errForgotten abandons the download of a job forgotten while under way.
	errForgotten = errors.New("download: forgotten")
)

// State is how far a job has got.
type State string

const (
	Queued      State = "queued"
	Resolving   State = "resolving" // asking Z-Library for the file
	Downloading State = "downloading"
	Complete    State = "complete"
	Failed      State = "failed"
)

// Request is a file to download, with the details it is named after. Jobs
// are told apart by MD5, which the file is checked against; Ref is how
// Z-Library knows it.
type Request struct {
	MD5    string
	Ref    string // a zlib.Book's Ref
	Title  string
	Author string
	Year   string
	Format string // the extension to use when the download does not carry one
}

// Job is a requested download and how far it has got.
type Job struct {
	Request
	State State
	Done  int64  // bytes received
	Size  int64  // bytes expected, or -1 when unknown
	File  string // the saved file's name, once complete
	Err   error  // why it failed
}

// Active reports whether the job is waiting or downloading.
func (j Job) Active() bool {
	return j.State == Queued || j.State == Resolving || j.State == Downloading
}

// Allowance is the account's downloads as Z-Library last counted them, on
// handing out a file, and when.
type Allowance struct {
	Left   int       // left at the time
	PerDay int       // given a day, or 0 when not known
	At     time.Time // when it counted; zero before it has
}

// Opener starts downloading the file a Request's Ref names; *zlib.Client is
// the real one.
type Opener interface {
	Open(ctx context.Context, ref string) (*zlib.File, error)
}

// Queue downloads requested files into a folder. It is safe for concurrent
// use.
type Queue struct {
	dir    string
	state  string // the state folder, or "" to keep jobs in memory only
	opener Opener

	ctx  context.Context
	stop context.CancelFunc
	next chan string // MD5s waiting for a worker
	wg   sync.WaitGroup

	dirty  chan struct{} // tells the keeper the jobs changed; nil without a state folder
	kept   chan struct{} // closed once the keeper has saved for the last time
	closed sync.Once

	mu        sync.Mutex
	jobs      map[string]*Job
	order     []string                         // MD5s, oldest first
	running   map[*Job]context.CancelCauseFunc // the jobs under way, and how to abandon each
	allowance Allowance

	placing sync.Mutex // held while picking a file name and taking it
}

// New starts a queue saving into dir. Partial files an earlier run left
// behind are removed.
//
// With a state folder, state, the queue picks up the jobs an earlier run kept
// there: those that were waiting are queued again, and those that were
// downloading failed with ErrInterrupted. An empty state keeps jobs in memory
// only.
func New(dir, state string, o Opener) (*Queue, error) {
	if err := CheckFolder(dir); err != nil {
		return nil, fmt.Errorf("download folder: %w", err)
	}
	removeParts(dir)

	ctx, stop := context.WithCancel(context.Background())
	q := &Queue{
		dir:     dir,
		state:   state,
		opener:  o,
		ctx:     ctx,
		stop:    stop,
		next:    make(chan string, maxPending),
		jobs:    map[string]*Job{},
		running: map[*Job]context.CancelCauseFunc{},
	}
	if state != "" {
		if err := CheckFolder(state); err != nil {
			stop()
			return nil, fmt.Errorf("state folder: %w", err)
		}
		removeParts(state)
		if err := q.load(); err != nil {
			stop()
			return nil, err
		}
		q.dirty, q.kept = make(chan struct{}, 1), make(chan struct{})
		go q.keep()
	}
	for range workers {
		q.wg.Go(q.work)
	}
	return q, nil
}

// CheckFolder reports why files cannot be saved in dir, if they cannot.
func CheckFolder(dir string) error {
	info, err := os.Stat(dir)
	if err != nil {
		return err
	}
	if !info.IsDir() {
		return fmt.Errorf("%s is not a folder", dir)
	}
	f, err := os.CreateTemp(dir, partPrefix+"*"+partSuffix)
	if err != nil {
		return fmt.Errorf("%s is not writable: %w", dir, err)
	}
	f.Close()
	return os.Remove(f.Name())
}

func removeParts(dir string) {
	entries, err := os.ReadDir(dir)
	if err != nil {
		return
	}
	for _, e := range entries {
		if name := e.Name(); strings.HasPrefix(name, partPrefix) && strings.HasSuffix(name, partSuffix) {
			os.Remove(filepath.Join(dir, name))
		}
	}
}

// Close abandons unfinished downloads, removing their partial files, waits
// for the workers to stop and, with a state folder, saves the jobs one last
// time.
func (q *Queue) Close() {
	q.closed.Do(func() {
		q.stop()
		q.wg.Wait()
		if q.dirty != nil {
			close(q.dirty)
			<-q.kept
		}
	})
}

// Launch queues r and returns its job. A file already queued, downloading or
// saved is not downloaded again: its existing job is returned instead. A
// failed one is queued afresh.
func (q *Queue) Launch(r Request) (Job, error) {
	return q.launch(r, false)
}

// Relaunch is Launch, except that a file already saved is downloaded again,
// under a numbered name if the first copy is still in the folder.
func (q *Queue) Relaunch(r Request) (Job, error) {
	return q.launch(r, true)
}

func (q *Queue) launch(r Request, again bool) (Job, error) {
	r = clean(r)
	if !isMD5(r.MD5) || !zlib.ValidRef(r.Ref) {
		return Job{}, ErrInvalidRequest
	}

	q.mu.Lock()
	defer q.mu.Unlock()
	old, seen := q.jobs[r.MD5]
	if seen && (old.Active() || old.State == Complete && !again) {
		return *old, nil
	}
	select {
	case q.next <- r.MD5:
	default:
		return Job{}, ErrQueueFull
	}

	j := &Job{Request: r, State: Queued, Size: -1}
	q.jobs[r.MD5] = j
	if seen {
		// A retry moves up to be the newest job.
		q.order = slices.DeleteFunc(q.order, func(m string) bool { return m == r.MD5 })
	}
	q.order = append(q.order, r.MD5)
	q.prune()
	q.changed()
	return *j, nil
}

// Retry launches the job for md5 again, with the details it was launched
// with, if it failed. Any other job is returned as it is.
func (q *Queue) Retry(md5 string) (Job, error) {
	q.mu.Lock()
	j := q.jobs[strings.ToLower(md5)]
	q.mu.Unlock()
	if j == nil {
		return Job{}, ErrUnknown
	}
	return q.launch(j.Request, false)
}

// Forget drops the job for md5, abandoning its download if it is under way,
// as though it had never been launched.
func (q *Queue) Forget(md5 string) {
	md5 = strings.ToLower(md5)
	q.mu.Lock()
	defer q.mu.Unlock()
	j := q.jobs[md5]
	if j == nil {
		return
	}
	if abandon := q.running[j]; abandon != nil {
		abandon(errForgotten)
	}
	delete(q.jobs, md5)
	q.order = slices.DeleteFunc(q.order, func(m string) bool { return m == md5 })
	q.changed()
}

// ForgetFinished drops every job that has landed or failed, keeping those
// waiting or under way.
func (q *Queue) ForgetFinished() {
	q.mu.Lock()
	defer q.mu.Unlock()
	q.order = slices.DeleteFunc(q.order, func(md5 string) bool {
		if q.jobs[md5].Active() {
			return false
		}
		delete(q.jobs, md5)
		return true
	})
	q.changed()
}

// prune forgets the oldest finished jobs beyond maxJobs.
func (q *Queue) prune() {
	for i := 0; len(q.order) > maxJobs && i < len(q.order); {
		md5 := q.order[i]
		if q.jobs[md5].Active() {
			i++
			continue
		}
		delete(q.jobs, md5)
		q.order = slices.Delete(q.order, i, i+1)
	}
}

// Allowance returns the account's downloads as Z-Library last counted them.
func (q *Queue) Allowance() Allowance {
	q.mu.Lock()
	defer q.mu.Unlock()
	return q.allowance
}

// counted keeps the account's allowance as Z-Library has just counted it. A
// count that leaves out the downloads a day keeps the one known.
func (q *Queue) counted(left, perDay int) {
	q.mu.Lock()
	defer q.mu.Unlock()
	if perDay == 0 {
		perDay = q.allowance.PerDay
	}
	q.allowance = Allowance{Left: left, PerDay: perDay, At: time.Now()}
	q.changed()
}

// Jobs returns every job, newest first.
func (q *Queue) Jobs() []Job {
	q.mu.Lock()
	defer q.mu.Unlock()
	jobs := make([]Job, 0, len(q.order))
	for i := len(q.order) - 1; i >= 0; i-- {
		jobs = append(jobs, *q.jobs[q.order[i]])
	}
	return jobs
}

func (q *Queue) work() {
	for {
		select {
		case <-q.ctx.Done():
			return
		case md5 := <-q.next:
			q.run(md5)
		}
	}
}

func (q *Queue) run(md5 string) {
	ctx, cancel := context.WithTimeout(q.ctx, timeout)
	defer cancel()
	// A transfer is given up on when its job is forgotten, and when it stops
	// sending, rather than holding the worker until the timeout.
	ctx, abandon := context.WithCancelCause(ctx)
	defer abandon(nil)

	j, r := q.claim(md5, abandon)
	if j == nil {
		return
	}
	defer q.release(j)
	idle := time.AfterFunc(stallTimeout, func() { abandon(ErrStalled) })
	defer idle.Stop()

	name, err := q.save(ctx, j, r, func() { idle.Reset(stallTimeout) })
	switch {
	case err == nil:
	case errors.Is(context.Cause(ctx), errForgotten):
		slog.Info("download abandoned", "md5", md5, "title", r.Title)
		return
	case q.ctx.Err() != nil:
		err = ErrInterrupted // the queue is closing, not the download failing
	case errors.Is(context.Cause(ctx), ErrStalled):
		err = ErrStalled
	case errors.Is(err, zlib.ErrNoDownloadsLeft):
		q.counted(0, 0)
	}

	q.update(j, func(j *Job) {
		if err != nil {
			j.State, j.Err = Failed, err
		} else {
			j.State, j.File = Complete, name
		}
	})
	if err != nil {
		slog.Error("download failed", "md5", md5, "title", r.Title, "err", err)
		return
	}
	slog.Info("downloaded", "md5", md5, "file", name)
}

// claim takes the queued job for md5 for a worker, which abandon stops should
// the job be forgotten. It returns nil when there is none waiting: the job
// was forgotten while it waited, or a worker took it on an earlier turn of
// the same MD5, which a forgotten job and its relaunch both queued.
func (q *Queue) claim(md5 string, abandon context.CancelCauseFunc) (*Job, Request) {
	q.mu.Lock()
	defer q.mu.Unlock()
	j := q.jobs[md5]
	if j == nil || j.State != Queued {
		return nil, Request{}
	}
	j.State = Resolving
	q.running[j] = abandon
	q.changed()
	return j, j.Request
}

// release takes j off the jobs under way.
func (q *Queue) release(j *Job) {
	q.mu.Lock()
	delete(q.running, j)
	q.mu.Unlock()
}

// save downloads r, the request of j, into the folder and returns the file's
// name there. It calls received whenever bytes arrive.
func (q *Queue) save(ctx context.Context, j *Job, r Request, received func()) (string, error) {
	f, err := q.opener.Open(ctx, r.Ref)
	if err != nil {
		return "", err
	}
	defer f.Body.Close()
	if a := f.Allowance; a != nil {
		q.counted(a.Left, a.PerDay)
	}
	q.update(j, func(j *Job) { j.State, j.Size = Downloading, f.Size })

	part, err := os.CreateTemp(q.dir, partPrefix+"*"+partSuffix)
	if err != nil {
		return "", fmt.Errorf("download: %w", err)
	}
	placed := false
	defer func() {
		if !placed {
			os.Remove(part.Name())
		}
	}()

	// Z-Library lists every file with its content's MD5, so a file that does
	// not match it was damaged or cut short on the way.
	sum := md5.New()
	_, err = io.Copy(io.MultiWriter(part, sum), &counter{f.Body, func(n int) {
		received()
		q.update(j, func(j *Job) { j.Done += int64(n) })
	}})
	if cerr := part.Close(); err == nil {
		err = cerr
	}
	if err != nil {
		return "", fmt.Errorf("download: %w", err)
	}
	if hex.EncodeToString(sum.Sum(nil)) != r.MD5 {
		return "", ErrCorrupt
	}
	// CreateTemp makes the file private to roketto; others read it too.
	if err := os.Chmod(part.Name(), 0o644); err != nil {
		return "", fmt.Errorf("download: %w", err)
	}

	name, err := q.place(part.Name(), fileName(r, extension(f.Name, r.Format)))
	if err != nil {
		return "", fmt.Errorf("download: %w", err)
	}
	placed = true
	return name, nil
}

// place renames the finished part file to name, or to "name (2)" and so on
// when a file already has the name.
func (q *Queue) place(part, name string) (string, error) {
	q.placing.Lock()
	defer q.placing.Unlock()

	ext := filepath.Ext(name)
	stem := strings.TrimSuffix(name, ext)
	for n := 1; n <= 1000; n++ {
		candidate := name
		if n > 1 {
			candidate = fmt.Sprintf("%s (%d)%s", stem, n, ext)
		}
		target := filepath.Join(q.dir, candidate)
		_, err := os.Lstat(target)
		if errors.Is(err, fs.ErrNotExist) {
			return candidate, os.Rename(part, target)
		}
		if err != nil {
			return "", err
		}
	}
	return "", fmt.Errorf("no free name for %q", name)
}

// update changes j, if it is still the queue's job for its file: not once it
// is forgotten, or launched afresh. Only a change of state is saved: bytes
// received are not worth keeping, since an interrupted download starts over.
func (q *Queue) update(j *Job, change func(*Job)) {
	q.mu.Lock()
	defer q.mu.Unlock()
	if q.jobs[j.MD5] != j {
		return
	}
	was := j.State
	change(j)
	if j.State != was {
		q.changed()
	}
}

// counter reports each read's byte count to add.
type counter struct {
	r   io.Reader
	add func(int)
}

func (c *counter) Read(p []byte) (int, error) {
	n, err := c.r.Read(p)
	if n > 0 {
		c.add(n)
	}
	return n, err
}
