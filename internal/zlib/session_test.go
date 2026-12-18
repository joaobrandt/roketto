package zlib

import (
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"testing"
)

// readSaved reads the session file at path, checking that only its owner can
// read it and that no temporary file was left beside it.
func readSaved(t *testing.T, path string) savedSession {
	t.Helper()
	info, err := os.Stat(path)
	if err != nil {
		t.Fatalf("session file: %v", err)
	}
	if perm := info.Mode().Perm(); perm != 0o600 {
		t.Errorf("session file mode = %v, want 0600", perm)
	}
	if entries, _ := os.ReadDir(filepath.Dir(path)); len(entries) != 1 {
		t.Errorf("session folder holds %v, want only the session file", entries)
	}
	data, _ := os.ReadFile(path)
	var s savedSession
	if err := json.Unmarshal(data, &s); err != nil {
		t.Fatalf("session file %s: %v", data, err)
	}
	return s
}

func TestSessionKept(t *testing.T) {
	f := &fakeZlib{books: `[]`}
	mirrors := serve(t, f)
	path := filepath.Join(t.TempDir(), "zlib-session.json")
	acct := Account{Email: testEmail, Password: testPassword, SessionFile: path}

	if _, err := Login(t.Context(), mirrors, acct); err != nil {
		t.Fatalf("Login: %v", err)
	}
	if s := readSaved(t, path); s != (savedSession{Email: testEmail, UserID: testUserID, Key: "key-1"}) {
		t.Errorf("saved %+v, want the first session for %s", s, testEmail)
	}

	// A restart takes up the saved session, and does not sign in, whatever
	// the email's case.
	shouting := acct
	shouting.Email = "READER@example.com"
	if _, err := Login(t.Context(), mirrors, shouting); err != nil {
		t.Fatalf("Login with a saved session: %v", err)
	}
	acct.Email = " " + testEmail + " "
	c, err := Login(t.Context(), mirrors, acct)
	if err != nil {
		t.Fatalf("Login with a saved session: %v", err)
	}
	if _, err := c.Search(t.Context(), Query{Text: "dune"}); err != nil {
		t.Fatalf("Search with the saved session: %v", err)
	}
	if _, logins := f.counts(); logins != 1 {
		t.Errorf("logins = %d, want 1: the saved session is used", logins)
	}

	// A session that ends while in use is renewed, and the new one saved.
	f.expire()
	if _, err := c.Search(t.Context(), Query{Text: "dune"}); err != nil {
		t.Fatalf("Search once the session ends: %v", err)
	}
	if s := readSaved(t, path); s != (savedSession{Email: testEmail, UserID: testUserID, Key: "key-2"}) {
		t.Errorf("saved %+v after renewing, want the second session for %s", s, testEmail)
	}

	// So is one that ended between runs.
	f.expire()
	if _, err := Login(t.Context(), mirrors, acct); err != nil {
		t.Fatalf("Login with an ended session: %v", err)
	}
	if s := readSaved(t, path); s.Key != "key-3" {
		t.Errorf("saved key %q after signing in again, want key-3", s.Key)
	}
}

// TestSessionOfAnotherAccount checks that a session saved for one email is
// not used for another: that one signs in, here with a password the fake
// refuses.
func TestSessionOfAnotherAccount(t *testing.T) {
	f := &fakeZlib{}
	mirrors := serve(t, f)
	path := filepath.Join(t.TempDir(), "zlib-session.json")
	if _, err := Login(t.Context(), mirrors, Account{Email: testEmail, Password: testPassword, SessionFile: path}); err != nil {
		t.Fatalf("Login: %v", err)
	}

	_, err := Login(t.Context(), mirrors, Account{Email: "other@example.com", Password: testPassword, SessionFile: path})
	if !errors.Is(err, ErrLoginRejected) {
		t.Errorf("Login as another account = %v, want it to sign in and be refused", err)
	}
	if s := readSaved(t, path); s.Email != testEmail {
		t.Errorf("saved session is for %q after a refused sign-in, want it still %s's", s.Email, testEmail)
	}
}

func TestUnusableSessionFile(t *testing.T) {
	f := &fakeZlib{}
	mirrors := serve(t, f)
	path := filepath.Join(t.TempDir(), "zlib-session.json")
	if err := os.WriteFile(path, []byte("{not json"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := Login(t.Context(), mirrors, Account{Email: testEmail, Password: testPassword, SessionFile: path}); err != nil {
		t.Fatalf("Login over an unreadable session file: %v", err)
	}
	if s := readSaved(t, path); s.Key != "key-1" {
		t.Errorf("saved key %q, want the new session's", s.Key)
	}

	// A file that cannot be written only costs the next start a sign-in.
	missing := filepath.Join(t.TempDir(), "missing", "zlib-session.json")
	if _, err := Login(t.Context(), mirrors, Account{Email: testEmail, Password: testPassword, SessionFile: missing}); err != nil {
		t.Errorf("Login with nowhere to save the session = %v, want it signed in", err)
	}
}
