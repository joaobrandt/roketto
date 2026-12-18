package zlib

import (
	"encoding/json"
	"errors"
	"io/fs"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
)

// Account is who a Client signs in as.
type Account struct {
	Email    string
	Password string

	// SessionFile, when set, keeps the session between runs, so that a
	// restart need not sign in again: Z-Library allows only a few sign-ins an
	// hour from one address. Login uses a session saved there for the same
	// email, as long as Z-Library still accepts it, and every sign-in saves
	// its session there, readable by its owner alone. The session is as good
	// as the password for the API, so the file needs keeping as safe.
	SessionFile string
}

// session is a signed-in account, as the API's cookies carry it.
type session struct{ userID, key string }

func (s session) cookie() string { return "remix_userid=" + s.userID + "; remix_userkey=" + s.key }

// savedSession is the session file's content: the session, and the email it
// belongs to.
type savedSession struct {
	Email  string `json:"email"`
	UserID string `json:"user_id"`
	Key    string `json:"key"`
}

// loadSession returns the session saved at path for email, if there is one.
// A file that is missing, cannot be read, or belongs to another account is
// as good as none: signing in replaces it.
func loadSession(path, email string) (session, bool) {
	if path == "" {
		return session{}, false
	}
	data, err := os.ReadFile(path)
	if err != nil {
		if !errors.Is(err, fs.ErrNotExist) {
			slog.Warn("Z-Library session not read; signing in", "file", path, "err", err)
		}
		return session{}, false
	}
	var s savedSession
	if err := json.Unmarshal(data, &s); err != nil {
		slog.Warn("Z-Library session not understood; signing in", "file", path, "err", err)
		return session{}, false
	}
	if !sameEmail(s.Email, email) || s.UserID == "" || s.Key == "" {
		return session{}, false
	}
	return session{userID: s.UserID, key: s.Key}, true
}

func sameEmail(a, b string) bool {
	return strings.EqualFold(strings.TrimSpace(a), strings.TrimSpace(b))
}

// saveSession writes s to path for email, replacing the file whole so that a
// reader never finds half of it. The file is readable by its owner alone.
func saveSession(path, email string, s session) error {
	data, err := json.Marshal(savedSession{Email: email, UserID: s.userID, Key: s.key})
	if err != nil {
		return err
	}
	// CreateTemp makes the file with mode 0600, which the rename keeps.
	f, err := os.CreateTemp(filepath.Dir(path), "."+filepath.Base(path)+"-*.tmp")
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
		err = os.Rename(f.Name(), path)
	}
	if err != nil {
		os.Remove(f.Name())
	}
	return err
}
