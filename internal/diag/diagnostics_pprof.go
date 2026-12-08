package diag

import (
	"context"
	"fmt"
	"io"
	"net"
	"net/http"
	httppprof "net/http/pprof"
	"time"
)

const DefaultPprofAddr = "127.0.0.1:6060"

// StartPprof serves the Go pprof endpoints on a loopback address so a running
// process can be profiled without having planned for it:
//
//	go tool pprof http://127.0.0.1:6060/debug/pprof/profile?seconds=15
//	curl http://127.0.0.1:6060/debug/pprof/goroutine?debug=2
//
// If addr is busy (e.g. another twisty process already holds it) it falls back
// to a free loopback port rather than failing. addr "off" disables the server.
// Non-loopback addresses are rejected: pprof exposes process internals.
// It returns the address actually bound ("" when disabled) and a stop func.
func StartPprof(addr string, stderr io.Writer) (string, func(), error) {
	noop := func() {}
	if addr == "off" {
		return "", noop, nil
	}
	if err := RequireLoopback(addr); err != nil {
		return "", noop, err
	}

	ln, err := net.Listen("tcp", addr)
	if err != nil {
		fmt.Fprintf(stderr, "pprof: %s unavailable (%v); using a free loopback port\n", addr, err)
		ln, err = net.Listen("tcp", "127.0.0.1:0")
		if err != nil {
			return "", noop, fmt.Errorf("pprof: listen: %w", err)
		}
	}

	// No write timeout: /debug/pprof/profile?seconds=N legitimately streams for N seconds.
	srv := &http.Server{Handler: PprofHandler(), ReadHeaderTimeout: 10 * time.Second}
	go srv.Serve(ln)

	bound := ln.Addr().String()
	fmt.Fprintf(stderr, "pprof listening on http://%s/debug/pprof/\n", bound)
	return bound, func() {
		ctx, cancel := context.WithTimeout(context.Background(), time.Second)
		defer cancel()
		srv.Shutdown(ctx)
	}, nil
}

// PprofHandler serves the pprof endpoints under /debug/pprof/. Callers own the
// listener, so they must keep it private.
func PprofHandler() http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("/debug/pprof/", httppprof.Index)
	mux.HandleFunc("/debug/pprof/cmdline", httppprof.Cmdline)
	mux.HandleFunc("/debug/pprof/profile", httppprof.Profile)
	mux.HandleFunc("/debug/pprof/symbol", httppprof.Symbol)
	mux.HandleFunc("/debug/pprof/trace", httppprof.Trace)
	return mux
}

func RequireLoopback(addr string) error {
	host, _, err := net.SplitHostPort(addr)
	if err != nil {
		return fmt.Errorf("invalid pprof address %q: %w", addr, err)
	}
	if host == "localhost" {
		return nil
	}
	if ip := net.ParseIP(host); ip != nil && ip.IsLoopback() {
		return nil
	}
	return fmt.Errorf("pprof address %q must be a loopback address (e.g. 127.0.0.1:6060)", addr)
}
