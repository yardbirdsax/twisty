package routebuild

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"
	"time"

	"github.com/yardbirdsax/twisty/internal/quality"
)

// startStream runs handleSegmentsStream in the background. The returned
// channel closes when the handler returns; cancel ends it from the client side.
func startStream(t *testing.T, srv *buildServer) (done <-chan struct{}, cancel context.CancelFunc) {
	t.Helper()
	ctx, cancelFn := context.WithCancel(context.Background())
	req := httptest.NewRequest("GET", "/api/segments/stream", nil).WithContext(ctx)
	w := httptest.NewRecorder()
	ch := make(chan struct{})
	go func() {
		srv.handleSegmentsStream(w, req)
		close(ch)
	}()
	t.Cleanup(cancelFn)
	return ch, cancelFn
}

func newStreamTestServer(t *testing.T) *buildServer {
	t.Helper()
	broker := newSSEBroker()
	go broker.run()
	return &buildServer{
		cacheDir:    t.TempDir(),
		tileSize:    0.1,
		overpassURL: "http://127.0.0.1:1",
		tileReady:   make(chan quality.Tile, 64),
		broker:      broker,
	}
}

// TestSegmentsStream_closesWhenSessionEnds covers expiry: once the session
// check fails (the clock passed exp), the stream closes within one re-check.
func TestSegmentsStream_closesWhenSessionEnds(t *testing.T) {
	srv := newStreamTestServer(t)
	srv.streamRecheck = 5 * time.Millisecond
	var expired atomic.Bool
	srv.sessionCheck = func(*http.Request) error {
		if expired.Load() {
			return errors.New("session expired")
		}
		return nil
	}

	done, _ := startStream(t, srv)
	select {
	case <-done:
		t.Fatal("stream closed while the session was still valid")
	case <-time.After(30 * time.Millisecond):
	}

	expired.Store(true)
	select {
	case <-done:
	case <-time.After(time.Second):
		t.Fatal("stream stayed open after the session expired")
	}
}

// TestSegmentsStream_closesOnRevocation covers allowlist removal or an epoch
// bump: the session check starts failing mid-stream and the stream closes.
func TestSegmentsStream_closesOnRevocation(t *testing.T) {
	srv := newStreamTestServer(t)
	srv.streamRecheck = 5 * time.Millisecond
	var revoked atomic.Bool
	srv.sessionCheck = func(*http.Request) error {
		if revoked.Load() {
			return errors.New("session revoked")
		}
		return nil
	}

	done, _ := startStream(t, srv)
	revoked.Store(true)
	select {
	case <-done:
	case <-time.After(time.Second):
		t.Fatal("stream stayed open after access was revoked")
	}
}

// TestSegmentsStream_localModeNeverRechecks keeps local `twisty build` as it
// was: with no session check, the stream stays open past several intervals.
func TestSegmentsStream_localModeNeverRechecks(t *testing.T) {
	srv := newStreamTestServer(t)
	srv.streamRecheck = 5 * time.Millisecond

	done, cancel := startStream(t, srv)
	select {
	case <-done:
		t.Fatal("local stream closed without a session check")
	case <-time.After(50 * time.Millisecond):
	}
	cancel()
	<-done
}
