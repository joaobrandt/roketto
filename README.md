# roketto

roketto searches [Z-Library][zlib] from a web page and downloads books straight
into a folder. Point it at your library's import folder, such as Calibre-Web
Automated's, and a book found is a book on the shelf.

It signs in with your Z-Library account and uses the JSON API of Z-Library's
Android app: no captchas, and as many books a day as the account allows.

[zlib]: https://en.wikipedia.org/wiki/Z-Library

## Features

- One search box for title, author or ISBN, narrowed by language and format,
  with covers and a page of results at a time.
- Downloads in the background, three at a time, followed live in a panel with
  Cancel, Retry and the downloads left today.
- Every file is checked against its MD5 before it lands in the folder as
  `Author - Title (Year).ext`. Whatever watches the folder never sees a partial
  file.
- Launches and the Z-Library session survive a restart.
- Several domains, moving on to the next when one stops answering.
- Works without JavaScript.

## Running it

With Docker Compose:

```yaml
services:
  roketto:
    image: ghcr.io/joaobrandt/roketto:latest
    restart: unless-stopped
    ports:
      - "8080:8080"
    environment:
      ZLIB_URL: z-lib.example
      ZLIB_EMAIL: you@example.com
      ZLIB_PASSWORD: your-password
      DOWNLOAD_FOLDER: /downloads
      STATE_FOLDER: /state
    volumes:
      - /srv/books/import:/downloads
      - /srv/roketto:/state
```

The page is then at <http://localhost:8080/>. Images are published for amd64,
arm64 and 32-bit ARM, and run as UID 65532: make both folders writable by it,
or set `user:` to the folders' owner.

Without Docker, build it with Go 1.25 or later:

```sh
go build -o roketto .
ZLIB_URL=z-lib.example ZLIB_EMAIL=you@example.com ZLIB_PASSWORD=your-password \
  DOWNLOAD_FOLDER=~/books ./roketto serve
```

**Choosing a domain.** roketto sends your password to the domains in
`ZLIB_URL`, so take them only from Z-Library's official announcements, never
from a search engine or a list of mirrors. Look-alike phishing sites are
common, and a mirror run by someone else sees everything sent to it. Give
roketto a password you use for Z-Library alone. The domains change often, so
roketto has none built in. Pick one that answers
`https://<domain>/eapi/info/domains` with JSON: roketto does not try to pass
the browser check some of them show instead.

**Keep it private.** roketto has no login of its own, and anyone who reaches
the page downloads as your account. Keep it on a private network, or behind a
reverse proxy that signs visitors in, such as Authelia or oauth2-proxy. To serve
it under a path, set `URL_BASE=/roketto` and have the proxy forward the path
unchanged.

## Settings

| Variable | | |
| --- | --- | --- |
| `ZLIB_URL` | required | Domains separated by `;`, such as `z-lib.example;https://other.example`. A bare domain means https. |
| `ZLIB_EMAIL` | required | The Z-Library account's email address. |
| `ZLIB_PASSWORD` | required | The account's password. |
| `DOWNLOAD_FOLDER` | required to serve | Where books are saved. |
| `STATE_FOLDER` | optional | Where the launches and the Z-Library session are kept across restarts. Without it, both live in memory. |
| `URL_BASE` | the root | The path the page is served under, such as `/roketto`. |
| `SEARCH_DEFAULT_LANGUAGES` | none | Languages ticked on a fresh search: `en`, `es`, `fr`, `de`, `it`, `pt`, `ru`, `zh`, `ja`, `ko`. |
| `SEARCH_DEFAULT_FORMATS` | none | Formats ticked on a fresh search: `pdf`, `epub`, `mobi`, `azw3`, `azw`, `fb2`, `djvu`, `cbz`, `txt`, `rtf`. With none ticked, every format is searched. |

Set `STATE_FOLDER`. Z-Library allows only a few sign-ins an hour from one
address, and with it roketto signs in once and keeps the session. The session
is as good as the password, so keep the folder as private as the settings.

## Commands

```
roketto search <query>          print matching books as a table
roketto serve [-addr address]   serve the page (default localhost:8080)
roketto health [-addr address]  check that a running server answers
roketto version                 print the version
```

## Development

```sh
mise run serve                  # build and serve, with settings from .env
mise run run search jane austen # build and run any command
go test -race ./...
```

roketto talks to Z-Library's `/eapi`, the API its Android app uses. The search
answers only requests that say they come from the app, so roketto sends the
header `source: android`. The tests run against a fake of the API and never
reach the site.

To release, push a version tag such as `v1.0.0`. The release workflow runs the
tests, publishes the image to `ghcr.io/joaobrandt/roketto` and creates the
GitHub release.

## Disclaimer

roketto is an unofficial client, not affiliated with Z-Library. It hosts,
stores and distributes nothing: it downloads with your own account into your
own folder. It is meant for works you have the right to download, such as
those in the public domain or under an open license. What that covers depends
on the laws where you live and on Z-Library's terms, and you are responsible
for what you download.

## License

[GNU Affero General Public License v3.0 or later](LICENSE).
