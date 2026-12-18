package download

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"log/slog"
	"os"
	"path/filepath"
	"time"

	"github.com/joaobrandt/roketto/internal/zlib"
)

// stateFile holds the jobs in the state folder.
const stateFile = "launches.json"

// saved is the state file's content.
type saved struct {
	Launches  []savedJob      `json:"launches"` // oldest first
	Allowance *savedAllowance `json:"allowance,omitempty"`
}

type savedAllowance struct {
	Left   int       `json:"left"`
	PerDay int       `json:"perDay,omitempty"`
	At     time.Time `json:"at"`
}

type savedJob struct {
	MD5    string `json:"md5"`
	Ref    string `json:"ref,omitempty"`
	Title  string `json:"title,omitempty"`
	Author string `json:"author,omitempty"`
	Year   string `json:"year,omitempty"`
	Format string `json:"format,omitempty"`
	State  State  `json:"state"`
	Size   int64  `json:"size"`
	File   string `json:"file,omitempty"`
	Err    string `json:"error,omitempty"`
	Cause  string `json:"cause,omitempty"` // the known error behind Err, if any
}

// known are the errors a failed job keeps after a restart, for the page to
// word; any other comes back as its message alone.
var known = []error{
	zlib.ErrNoDownloadsLeft,
	zlib.ErrLoginRejected,
	context.DeadlineExceeded,
	ErrInterrupted,
	ErrStalled,
	ErrCorrupt,
}

// savedError is a failed job's error read back from the state file.
type savedError struct {
	msg   string
	cause error // one of known, or nil
}

func (e *savedError) Error() string { return e.msg }
func (e *savedError) Unwrap() error { return e.cause }

func toSaved(j Job) savedJob {
	s := savedJob{
		MD5: j.MD5, Ref: j.Ref, Title: j.Title, Author: j.Author, Year: j.Year, Format: j.Format,
		State: j.State, Size: j.Size, File: j.File,
	}
	if j.Err != nil {
		s.Err = j.Err.Error()
		for _, k := range known {
			if errors.Is(j.Err, k) {
				s.Cause = k.Error()
				break
			}
		}
	}
	return s
}

func (s savedJob) job() Job {
	j := Job{
		Request: Request{MD5: s.MD5, Ref: s.Ref, Title: s.Title, Author: s.Author, Year: s.Year, Format: s.Format},
		State:   s.State, Size: s.Size, File: s.File,
	}
	if j.State == Complete {
		j.Done = j.Size
	}
	if s.Err != "" || j.State == Failed {
		e := &savedError{msg: s.Err}
		for _, k := range known {
			if k.Error() == s.Cause {
				e.cause = k
				break
			}
		}
		j.Err = e
	}
	return j
}

// load picks up the jobs an earlier run kept. Those that were waiting are
// queued again; those that were under way failed with ErrInterrupted, as
// their partial files are gone. A job that does not name a file is dropped.
// A state file that cannot be understood is left to be overwritten, the
// queue starting without its jobs.
func (q *Queue) load() error {
	path := filepath.Join(q.state, stateFile)
	data, err := os.ReadFile(path)
	if errors.Is(err, fs.ErrNotExist) {
		return nil
	}
	if err != nil {
		return fmt.Errorf("state folder: %w", err)
	}
	var s saved
	if err := json.Unmarshal(data, &s); err != nil {
		slog.Warn("launches not understood; starting without them", "file", path, "err", err)
		return nil
	}

	for _, sj := range s.Launches {
		j := sj.job()
		if !isMD5(j.MD5) || !zlib.ValidRef(j.Ref) || q.jobs[j.MD5] != nil {
			continue
		}
		switch j.State {
		case Queued:
			select {
			case q.next <- j.MD5:
			default:
				j.State, j.Err = Failed, ErrInterrupted
			}
		case Resolving, Downloading:
			j.State, j.Done, j.Err = Failed, 0, ErrInterrupted
		case Complete, Failed:
		default:
			continue
		}
		q.jobs[j.MD5] = &j
		q.order = append(q.order, j.MD5)
	}
	q.prune()
	if a := s.Allowance; a != nil {
		q.allowance = Allowance{Left: a.Left, PerDay: a.PerDay, At: a.At}
	}
	return nil
}

// changed tells the keeper the jobs changed, if there is one. It is called
// with q.mu held, and never waits: a change the keeper has yet to see is
// saved along with this one.
func (q *Queue) changed() {
	select {
	case q.dirty <- struct{}{}:
	default:
	}
}

// keep saves the jobs whenever they change, until Close.
func (q *Queue) keep() {
	defer close(q.kept)
	for range q.dirty {
		if err := q.writeState(); err != nil {
			slog.Error("save launches", "err", err)
		}
	}
}

// writeState writes every job to the state file. The file is written under a
// temporary name and renamed over the old one, so that a crash leaves one or
// the other whole.
func (q *Queue) writeState() error {
	q.mu.Lock()
	s := saved{Launches: make([]savedJob, 0, len(q.order))}
	for _, md5 := range q.order {
		s.Launches = append(s.Launches, toSaved(*q.jobs[md5]))
	}
	if a := q.allowance; !a.At.IsZero() {
		s.Allowance = &savedAllowance{Left: a.Left, PerDay: a.PerDay, At: a.At}
	}
	q.mu.Unlock()

	data, err := json.MarshalIndent(s, "", "  ")
	if err != nil {
		return err
	}
	f, err := os.CreateTemp(q.state, partPrefix+"*"+partSuffix)
	if err != nil {
		return err
	}
	_, err = f.Write(append(data, '\n'))
	if err == nil {
		err = f.Sync()
	}
	if cerr := f.Close(); err == nil {
		err = cerr
	}
	if err == nil {
		err = os.Rename(f.Name(), filepath.Join(q.state, stateFile))
	}
	if err != nil {
		os.Remove(f.Name())
	}
	return err
}
