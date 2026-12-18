// Command roketto searches Z-Library, from the terminal or a web page.
//
// Usage:
//
//	roketto search <query>          print matching books as a table
//	roketto serve [-addr address]   serve the search page
//	roketto health [-addr address]  check that the search page is served
//	roketto version                 print roketto's version
//
// Search and serve sign in to Z-Library with ZLIB_EMAIL and ZLIB_PASSWORD,
// the account's. ZLIB_URL lists the domains to use, separated by semicolons,
// such as "z-lib.example;https://other.example": roketto keeps to the first
// that answers, and moves on to the next when that one fails. A bare domain
// means https. It has no default: the site's domains change too often, as they
// are seized and blocked, for roketto to name one.
//
// The search page also reads SEARCH_DEFAULT_LANGUAGES and
// SEARCH_DEFAULT_FORMATS, comma-separated lists such as "en,pt" and
// "epub,pdf", and starts its search form with those ticked. URL_BASE, such as
// "/roketto", serves it under that path, for a reverse proxy that forwards the
// path unchanged. Its launch buttons download books in the background, as
// many a day as the account allows, into DOWNLOAD_FOLDER, which it requires. With
// STATE_FOLDER set, it keeps its launches there, in launches.json, so that a
// restart does not forget which books have landed.
//
// With STATE_FOLDER set, search and serve also keep the Z-Library session
// there, in zlib-session.json, readable by its owner alone, and sign in again
// only once Z-Library ends it: the site allows only a few sign-ins an hour.
//
// Health asks the server at its address, under URL_BASE, whether it is up,
// for a container's health check.
//
// Version prints the release a build is of, such as "roketto 1.2.0".
package main

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"github.com/joaobrandt/roketto/internal/zlib"
)

const usage = `usage:
  roketto search <query>          print matching books as a table
  roketto serve [-addr address]   serve the search page
  roketto health [-addr address]  check that the search page is served
  roketto version                 print roketto's version`

func main() {
	if err := run(context.Background(), os.Args[1:]); err != nil {
		fmt.Fprintln(os.Stderr, "roketto:", err)
		os.Exit(1)
	}
}

func run(ctx context.Context, args []string) error {
	if len(args) == 0 {
		return errors.New(usage)
	}
	acct := account{
		mirrors:  mirrors(os.Getenv("ZLIB_URL")),
		email:    os.Getenv("ZLIB_EMAIL"),
		password: os.Getenv("ZLIB_PASSWORD"),
	}
	if state := os.Getenv("STATE_FOLDER"); state != "" {
		acct.sessionFile = filepath.Join(state, sessionFile)
	}

	switch cmd, args := args[0], args[1:]; cmd {
	case "search":
		return search(ctx, acct, args)
	case "serve":
		return serve(ctx, acct, args)
	case "health":
		return health(ctx, args)
	case "version":
		fmt.Println("roketto", currentVersion())
		return nil
	default:
		return fmt.Errorf("unknown command %q\n%s", cmd, usage)
	}
}

// sessionFile keeps the Z-Library session in STATE_FOLDER.
const sessionFile = "zlib-session.json"

// account is the Z-Library domains and the account roketto signs in to them
// with.
type account struct {
	mirrors     []string
	email       string
	password    string
	sessionFile string // where the session is kept, if anywhere
}

// mirrors splits ZLIB_URL, such as "z-lib.example; https://other.example",
// into the mirrors' base URLs, in order. A bare domain means https. No mirror
// at all leaves it empty, for login to report.
func mirrors(setting string) []string {
	var urls []string
	for m := range strings.SplitSeq(setting, ";") {
		if m = strings.TrimSpace(m); m == "" {
			continue
		}
		if !strings.Contains(m, "://") {
			m = "https://" + m
		}
		urls = append(urls, m)
	}
	return urls
}

// login signs in. The account and the domains are only asked for here, so
// that usage, -h and mistakes in other settings are reported without them.
func (a account) login(ctx context.Context) (*zlib.Client, error) {
	if a.email == "" || a.password == "" {
		return nil, errors.New("ZLIB_EMAIL and ZLIB_PASSWORD must both be set: the Z-Library account to sign in with")
	}
	if len(a.mirrors) == 0 {
		return nil, errors.New("ZLIB_URL is not set: name the Z-Library domains to use, separated by ';'")
	}
	return zlib.Login(ctx, a.mirrors, zlib.Account{Email: a.email, Password: a.password, SessionFile: a.sessionFile})
}
