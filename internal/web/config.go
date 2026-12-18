package web

import (
	"fmt"
	"path"
	"slices"
	"strings"
)

// Config is how the page is served.
type Config struct {
	// Base is the path the page is served under, such as "/roketto", for a
	// reverse proxy that forwards that prefix unchanged. Empty serves the
	// page at the root.
	Base     string
	Defaults Defaults
}

// Validate reports a setting the page cannot be served with.
func (c Config) Validate() error {
	if c.Base != "" && (!strings.HasPrefix(c.Base, "/") || strings.HasSuffix(c.Base, "/") ||
		path.Clean(c.Base) != c.Base || strings.ContainsAny(c.Base, "?#")) {
		return fmt.Errorf("base path %q is not a URL path such as /roketto", c.Base)
	}
	return c.Defaults.Validate()
}

// Defaults are the search options ticked on a fresh search form. They are
// only a starting point: each search still runs with whatever the form had
// ticked when it was submitted, including nothing at all.
type Defaults struct {
	Languages []string // language codes, such as "en"
	Formats   []string // file extensions, such as "epub"
}

// Validate reports a default the search form does not offer. Such a value
// could never be shown ticked, nor submitted, so it is a configuration mistake.
func (d Defaults) Validate() error {
	if err := offered("language", d.Languages, languages); err != nil {
		return err
	}
	return offered("format", d.Formats, formats)
}

func offered(kind string, values []string, opts []option) error {
	for _, v := range values {
		if slices.ContainsFunc(opts, func(o option) bool { return o.Value == v }) {
			continue
		}
		valid := make([]string, len(opts))
		for i, o := range opts {
			valid[i] = o.Value
		}
		return fmt.Errorf("default %s %q is not offered by the search form (choose from %s)",
			kind, v, strings.Join(valid, ", "))
	}
	return nil
}

// sameSet reports whether a and b hold the same values, in any order.
func sameSet(a, b []string) bool {
	if len(a) != len(b) {
		return false
	}
	for _, v := range a {
		if !slices.Contains(b, v) {
			return false
		}
	}
	return true
}
