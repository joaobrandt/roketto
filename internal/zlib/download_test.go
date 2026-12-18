package zlib

import (
	"errors"
	"io"
	"strings"
	"testing"
)

func TestOpen(t *testing.T) {
	f := &fakeZlib{file: "the whole book", limit: 10, today: 3}
	file, err := signedIn(t, f).Open(t.Context(), "7/abc")
	if err != nil {
		t.Fatalf("Open returned error: %v", err)
	}
	defer file.Body.Close()
	body, _ := io.ReadAll(file.Body)

	const name = "Dune (Frank Herbert) (z-lib.example).epub"
	if file.Name != name || file.Size != int64(len(f.file)) || string(body) != f.file {
		t.Errorf("opened %q (%d bytes) reading %q, want %q (%d bytes) reading %q",
			file.Name, file.Size, body, name, len(f.file), f.file)
	}
	// Asking for the file counted it, so 6 of 10 are left.
	if a := file.Allowance; a == nil || *a != (Allowance{Left: 6, PerDay: 10}) {
		t.Errorf("allowance = %+v, want 6 of 10 left", a)
	}
	if f.fileCookie {
		t.Error("the session was sent to the file host")
	}
}

func TestOpenRefused(t *testing.T) {
	for _, tc := range []struct {
		name   string
		fake   *fakeZlib
		want   error
		reason string
	}{
		{"limit reached", &fakeZlib{limit: 10, today: 10, refuse: "Daily limit reached"}, ErrNoDownloadsLeft, ""},
		{"other refusal", &fakeZlib{limit: 10, today: 2, refuse: "File not found"}, nil, "File not found"},
		{"no link", &fakeZlib{limit: 10, today: 2, noLink: true}, nil, "no download link"},
		{"no link, limit reached", &fakeZlib{limit: 10, today: 10, noLink: true}, ErrNoDownloadsLeft, ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			_, err := signedIn(t, tc.fake).Open(t.Context(), "7/abc")
			switch {
			case err == nil:
				t.Fatal("Open succeeded, want a refusal")
			case tc.want != nil && !errors.Is(err, tc.want):
				t.Errorf("Open = %v, want %v", err, tc.want)
			case tc.want == nil && (errors.Is(err, ErrNoDownloadsLeft) || !strings.Contains(err.Error(), tc.reason)):
				t.Errorf("Open = %v, want a refusal naming %q", err, tc.reason)
			}
		})
	}
}

// A link that cannot be fetched is kept out of the error, which is logged and
// shown on the page: it may carry a token.
func TestOpenUnusableLink(t *testing.T) {
	const link = "ftp://files.example/7?token=s3cret"
	_, err := signedIn(t, &fakeZlib{limit: 10, link: link}).Open(t.Context(), "7/abc")
	if err == nil || strings.Contains(err.Error(), "s3cret") {
		t.Errorf("Open = %v, want an error that leaves out the link", err)
	}
}

func TestOpenInvalidRef(t *testing.T) {
	f := &fakeZlib{}
	c := signedIn(t, f)
	before, _ := f.counts()
	for _, ref := range []string{"", "7", "7/", "/abc", "7/../../x", "x/abc", "7/abc/file"} {
		if _, err := c.Open(t.Context(), ref); !errors.Is(err, ErrInvalidRef) {
			t.Errorf("Open(%q) = %v, want ErrInvalidRef", ref, err)
		}
	}
	if after, _ := f.counts(); after != before {
		t.Error("an invalid reference was sent to Z-Library")
	}
}

func TestAllowance(t *testing.T) {
	f := &fakeZlib{limit: 15, today: 4}
	a, err := signedIn(t, f).Allowance(t.Context())
	if err != nil || a == nil || *a != (Allowance{Left: 11, PerDay: 15}) {
		t.Errorf("Allowance() = %+v, %v; want 11 of 15 left", a, err)
	}
}

func TestFormatBytes(t *testing.T) {
	for n, want := range map[int64]string{0: "0 B", 999: "999 B", 1000: "1.0 kB", 1234567: "1.2 MB", 5e9: "5.0 GB"} {
		if got := FormatBytes(n); got != want {
			t.Errorf("FormatBytes(%d) = %q, want %q", n, got, want)
		}
	}
}
