package main

import (
	"context"
	"net"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"
)

func TestHealth(t *testing.T) {
	t.Setenv("URL_BASE", "/roketto/")
	var status atomic.Int32
	status.Store(http.StatusOK)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/roketto/healthz" {
			http.NotFound(w, r)
			return
		}
		w.WriteHeader(int(status.Load()))
	}))
	addr := srv.Listener.Addr().String()
	_, port, _ := net.SplitHostPort(addr)
	ctx := context.Background()

	// ":port" is how the image's server listens.
	for _, a := range []string{addr, ":" + port} {
		if err := health(ctx, []string{"-addr", a}); err != nil {
			t.Errorf("health -addr %s = %v, want nil", a, err)
		}
	}

	status.Store(http.StatusServiceUnavailable)
	if err := health(ctx, []string{"-addr", addr}); err == nil {
		t.Error("health passed a server answering 503")
	}

	srv.Close()
	if err := health(ctx, []string{"-addr", addr}); err == nil {
		t.Error("health passed with no server listening")
	}
}
