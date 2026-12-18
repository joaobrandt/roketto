package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"log/slog"
	"net/http"
	"os"
	"os/signal"
	"strings"
	"syscall"
	"time"

	"github.com/joaobrandt/roketto/internal/download"
	"github.com/joaobrandt/roketto/internal/web"
)

// serve signs in and serves the search page until interrupted.
func serve(ctx context.Context, acct account, args []string) error {
	flags := flag.NewFlagSet("serve", flag.ContinueOnError)
	// Loopback by default: the page searches and downloads as the account,
	// and has no login of its own.
	addr := flags.String("addr", "localhost:8080", "address to listen on")
	if err := flags.Parse(args); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			return nil
		}
		return err
	}

	cfg := web.Config{
		Base: urlBase(),
		Defaults: web.Defaults{
			Languages: list(os.Getenv("SEARCH_DEFAULT_LANGUAGES")),
			Formats:   list(os.Getenv("SEARCH_DEFAULT_FORMATS")),
		},
	}
	folder := os.Getenv("DOWNLOAD_FOLDER")
	if folder == "" {
		return errors.New("DOWNLOAD_FOLDER is not set")
	}
	state := os.Getenv("STATE_FOLDER") // optional: launches are kept in memory without it
	// These are checked again later, but here they fail before signing in.
	if err := cfg.Validate(); err != nil {
		return err
	}
	if err := download.CheckFolder(folder); err != nil {
		return fmt.Errorf("DOWNLOAD_FOLDER: %w", err)
	}
	if state != "" {
		if err := download.CheckFolder(state); err != nil {
			return fmt.Errorf("STATE_FOLDER: %w", err)
		}
	}

	ctx, stop := signal.NotifyContext(ctx, os.Interrupt, syscall.SIGTERM)
	defer stop()

	// Signing in up front means a wrong password stops the server from
	// starting, rather than surfacing on the first search.
	client, err := acct.login(ctx)
	if err != nil {
		return err
	}

	queue, err := download.New(folder, state, client)
	if err != nil {
		return err
	}
	// Deferred after the server's shutdown below, so a launch request in
	// flight still finds the queue open.
	defer queue.Close()

	handler, err := web.New(client, queue, cfg)
	if err != nil {
		return err
	}
	srv := &http.Server{
		Addr:              *addr,
		Handler:           handler,
		ReadHeaderTimeout: 10 * time.Second,
	}

	errc := make(chan error, 1)
	go func() { errc <- srv.ListenAndServe() }()
	slog.Info("serving", "url", "http://"+*addr+cfg.Base+"/", "version", currentVersion())

	select {
	case err := <-errc:
		return err
	case <-ctx.Done():
	}

	slog.Info("shutting down")
	shutdownCtx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	return srv.Shutdown(shutdownCtx)
}

// urlBase is the path the page is served under, from URL_BASE, where
// "/roketto/" and "/" work too.
func urlBase() string {
	return strings.TrimRight(os.Getenv("URL_BASE"), "/")
}

// list splits a comma-separated setting such as "en, pt", ignoring case,
// spaces and empty items.
func list(setting string) []string {
	var items []string
	for item := range strings.SplitSeq(setting, ",") {
		if item = strings.ToLower(strings.TrimSpace(item)); item != "" {
			items = append(items, item)
		}
	}
	return items
}
