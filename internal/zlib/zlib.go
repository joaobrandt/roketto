// Package zlib searches Z-Library and downloads from it as a signed-in
// account, through the JSON API that Z-Library's Android app uses.
//
// The website itself sits behind a bot wall that turns away anything but a
// browser, but on some of Z-Library's domains the API answers plain HTTP. A
// Client signs in there with the account's email and password, and presents
// the session it gets on every request. The session works on any of the
// domains, so a Client can move to another when one fails.
//
// Every account gets a daily allowance of downloads, which donating raises.
// Asking for a file's link counts against it, but asking again for a file
// already downloaded that day does not.
package zlib

import (
	"errors"
	"regexp"
	"strings"
)

// ErrLoginRejected is returned when Z-Library refuses to sign in, such as for
// a wrong email or password. The error carries Z-Library's reason.
var ErrLoginRejected = errors.New("zlib: Z-Library refused the sign-in")

// ErrNoDownloadsLeft is returned when the account has used up the day's
// downloads.
var ErrNoDownloadsLeft = errors.New("zlib: no downloads left today")

// ErrEmptyQuery is returned by a search with nothing to look for.
var ErrEmptyQuery = errors.New("zlib: query has no text")

// ErrInvalidRef is returned for a reference that does not name a file.
var ErrInvalidRef = errors.New("zlib: not a file reference")

// Query describes a search.
type Query struct {
	Text string // matched against the title, the author, the ISBN and more

	Languages []string // as Z-Library names them, such as "english"; empty means any
	Formats   []string // file extensions, such as "epub"; empty means any
	Sort      string   // one of Z-Library's orders, such as "year"; empty means most popular
	Page      int      // of the results, from 1; 0 also means the first
}

// Results is one page of a search's hits.
type Results struct {
	Books []Book
	More  bool // a further page holds more
}

// Book is one search hit. Only MD5, Ref, Title and Format are guaranteed: the
// catalogue routinely leaves the rest of the metadata empty.
type Book struct {
	MD5       string // of the file, which a download is checked against
	Ref       string // the file, for Open
	URL       string // the book's page on Z-Library
	Title     string
	Author    string // as the catalogue has it, possibly several comma-separated
	Publisher string
	Year      string
	Language  string // such as "English"
	Size      string // human-readable file size, e.g. "5.2 MB"
	Format    string // file extension, e.g. "epub"
	Cover     string // cover image URL
}

// refPattern is a file's reference: its ID and hash, as in its API path.
var refPattern = regexp.MustCompile(`^[0-9]{1,20}/[0-9A-Za-z]{1,64}$`)

// ValidRef reports whether ref names a file, as a Book's Ref does.
func ValidRef(ref string) bool { return refPattern.MatchString(ref) }

func newRef(id, hash string) string { return id + "/" + hash }

func splitRef(ref string) (id, hash string) {
	id, hash, _ = strings.Cut(ref, "/")
	return id, hash
}
