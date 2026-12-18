package download

import (
	"path"
	"regexp"
	"strings"
	"unicode"
	"unicode/utf8"
)

const (
	maxField = 300 // runes kept of each request field
	maxName  = 200 // bytes in a file name before its number and extension
)

var (
	md5Pattern  = regexp.MustCompile(`^[0-9a-f]{32}$`)
	extPattern  = regexp.MustCompile(`^[a-z0-9]{1,5}$`)
	yearPattern = regexp.MustCompile(`^[0-9]{1,4}$`)
)

func isMD5(s string) bool { return md5Pattern.MatchString(s) }

// clean tidies a request as submitted: the details come from a form, so they
// are trimmed, bounded, and dropped when they are not what they claim to be.
func clean(r Request) Request {
	field := func(s string) string {
		s = strings.TrimSpace(s)
		if utf8.RuneCountInString(s) > maxField {
			s = string([]rune(s)[:maxField])
		}
		return s
	}
	r.MD5 = strings.ToLower(field(r.MD5))
	r.Ref = field(r.Ref)
	r.Title = field(r.Title)
	r.Author = field(r.Author)
	if r.Year = field(r.Year); !yearPattern.MatchString(r.Year) {
		r.Year = ""
	}
	if r.Format = strings.ToLower(field(r.Format)); !extPattern.MatchString(r.Format) {
		r.Format = ""
	}
	return r
}

// fileName names a download as Shelfmark does: "Author - Title (Year).ext",
// leaving out whatever is unknown.
func fileName(r Request, ext string) string {
	name := r.Title
	if author := firstAuthor(r.Author); author != "" {
		name = author + " - " + name
	}
	if r.Year != "" {
		name += " (" + r.Year + ")"
	}
	if name = sanitize(name); name == "" {
		name = r.MD5
	}
	if ext != "" {
		name += "." + ext
	}
	return name
}

// firstAuthor keeps the first of several authors, when they are separated
// with semicolons.
func firstAuthor(authors string) string {
	first, _, _ := strings.Cut(authors, ";")
	return strings.TrimSpace(first)
}

// extension picks the file's extension: the one in the name Z-Library gives
// the download, or else the format the search reported.
func extension(downloadName, format string) string {
	if ext := strings.ToLower(strings.TrimPrefix(path.Ext(downloadName), ".")); extPattern.MatchString(ext) {
		return ext
	}
	return format
}

// sanitize makes s safe as a file name on any filesystem the folder may be
// shared over: no path separators or other characters Windows forbids, no
// control characters, no leading dot to hide the file, and short enough to
// leave room for a number and an extension.
func sanitize(s string) string {
	s = strings.Map(func(r rune) rune {
		switch {
		case strings.ContainsRune(`\/:*?"<>|`, r):
			return '_'
		case unicode.IsControl(r):
			return ' '
		}
		return r
	}, s)
	s = strings.Join(strings.Fields(s), " ")
	if len(s) > maxName {
		cut := maxName
		for !utf8.RuneStart(s[cut]) {
			cut--
		}
		s = s[:cut]
	}
	return strings.Trim(s, ". ")
}
