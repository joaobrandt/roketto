package main

import (
	"context"
	"slices"
	"strings"
	"testing"
)

// TestRunWithoutAccount checks that only signing in needs ZLIB_EMAIL,
// ZLIB_PASSWORD and ZLIB_URL: usage and help come without them.
func TestRunWithoutAccount(t *testing.T) {
	ctx := context.Background()
	for _, tc := range []struct {
		email, password, url string
		args                 []string
		want                 string // in the error, or "" for none
	}{
		{"", "", "", nil, "usage:"},
		{"", "", "", []string{"launch"}, `unknown command "launch"`},
		{"", "", "", []string{"search"}, "usage: roketto search"},
		{"", "", "", []string{"serve", "-h"}, ""},
		{"", "secret", "mirror.example", []string{"search", "dune"}, "ZLIB_EMAIL and ZLIB_PASSWORD must both be set"},
		{"me@example.com", "", "mirror.example", []string{"search", "dune"}, "ZLIB_EMAIL and ZLIB_PASSWORD must both be set"},
		{"me@example.com", "secret", "", []string{"search", "dune"}, "ZLIB_URL is not set"},
		{"me@example.com", "secret", " ; ", []string{"search", "dune"}, "ZLIB_URL is not set"},
	} {
		t.Setenv("ZLIB_EMAIL", tc.email)
		t.Setenv("ZLIB_PASSWORD", tc.password)
		t.Setenv("ZLIB_URL", tc.url)
		err := run(ctx, tc.args)
		switch {
		case tc.want == "" && err != nil:
			t.Errorf("run(%q) = %v, want nil", tc.args, err)
		case tc.want != "" && (err == nil || !strings.Contains(err.Error(), tc.want)):
			t.Errorf("run(%q) = %v, want an error with %q", tc.args, err, tc.want)
		}
	}
}

func TestMirrors(t *testing.T) {
	for _, tc := range []struct {
		setting string
		want    []string
	}{
		{"", nil},
		{" ; ", nil},
		{"mirror.example", []string{"https://mirror.example"}},
		{"mirror.example; http://localhost:8000/ ;other.example",
			[]string{"https://mirror.example", "http://localhost:8000/", "https://other.example"}},
	} {
		if got := mirrors(tc.setting); !slices.Equal(got, tc.want) {
			t.Errorf("mirrors(%q) = %q, want %q", tc.setting, got, tc.want)
		}
	}
}

func TestVersion(t *testing.T) {
	t.Setenv("ZLIB_EMAIL", "")
	t.Setenv("ZLIB_PASSWORD", "")
	t.Setenv("ZLIB_URL", "")
	if err := run(context.Background(), []string{"version"}); err != nil {
		t.Errorf("run(version) = %v, want nil without any setting", err)
	}

	defer func(was string) { version = was }(version)
	version = "1.2.0"
	if got := currentVersion(); got != "1.2.0" {
		t.Errorf("currentVersion() = %q, want the release it was built as, 1.2.0", got)
	}
	version = ""
	if got := currentVersion(); got == "" {
		t.Error("currentVersion() is empty for a build given no release")
	}
}
