package routebuild

import (
	"bufio"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/yardbirdsax/twisty/internal/geocode"
)

func TestHostedStreamHeartbeatAndNoBuffering(t *testing.T) {
	srv := newStreamTestServer(t)
	srv.streamRecheck = 5 * time.Millisecond
	srv.sessionCheck = func(*http.Request) error { return nil }

	ts := httptest.NewServer(http.HandlerFunc(srv.handleSegmentsStream))
	defer ts.Close()
	resp, err := http.Get(ts.URL)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	if got := resp.Header.Get("X-Accel-Buffering"); got != "no" {
		t.Fatalf("X-Accel-Buffering = %q", got)
	}
	line, err := bufio.NewReader(resp.Body).ReadString('\n')
	if err != nil || !strings.HasPrefix(line, ":") {
		t.Fatalf("want an SSE comment heartbeat, got %q (%v)", line, err)
	}
}

func TestStreamEndsOnShutdown(t *testing.T) {
	srv := newStreamTestServer(t)
	srv.shutdown = make(chan struct{})
	done, _ := startStream(t, srv)
	close(srv.shutdown)
	select {
	case <-done:
	case <-time.After(2 * time.Second):
		t.Fatal("stream still open after shutdown began")
	}
}

// readHeartbeats reads SSE lines from body until d has passed, failing if the
// stream ends first. Heartbeats seen only after d prove the stream was alive.
func readHeartbeats(t *testing.T, body io.Reader, d time.Duration) {
	t.Helper()
	lines := make(chan error, 1)
	go func() {
		r := bufio.NewReader(body)
		for {
			if _, err := r.ReadString('\n'); err != nil {
				lines <- err
				return
			}
		}
	}()
	select {
	case err := <-lines:
		t.Fatalf("stream ended after less than %v: %v", d, err)
	case <-time.After(d):
	}
}

// The stream route must be exempt from the per-request write deadline.
// Removing the exemption in limitRequests makes this fail.
func TestPublicServerStreamExemptFromWriteDeadline(t *testing.T) {
	old := writeTimeout
	writeTimeout = 100 * time.Millisecond
	defer func() { writeTimeout = old }()

	srv := newStreamTestServer(t)
	srv.streamRecheck = 20 * time.Millisecond
	srv.sessionCheck = func(*http.Request) error { return nil }
	ts := httptest.NewUnstartedServer(nil)
	ts.Config = newPublicServer(http.HandlerFunc(srv.handleSegmentsStream))
	ts.Start()
	defer ts.Close()

	resp, err := http.Get(ts.URL + "/api/segments/stream")
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	readHeartbeats(t, resp.Body, 500*time.Millisecond) // five write timeouts
}

// idleTimeoutProxy mimics a buffering proxy (nginx proxy_read_timeout): it
// drops the connection when upstream sends nothing for idle.
func idleTimeoutProxy(upstream string, idle time.Duration) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		resp, err := http.Get(upstream + r.URL.Path)
		if err != nil {
			http.Error(w, err.Error(), http.StatusBadGateway)
			return
		}
		defer resp.Body.Close()
		w.Header().Set("Content-Type", resp.Header.Get("Content-Type"))
		w.WriteHeader(resp.StatusCode)
		w.(http.Flusher).Flush()
		chunks := make(chan []byte)
		go func() {
			defer close(chunks)
			buf := make([]byte, 4096)
			for {
				n, err := resp.Body.Read(buf)
				if n > 0 {
					chunks <- append([]byte(nil), buf[:n]...)
				}
				if err != nil {
					return
				}
			}
		}()
		for {
			select {
			case c, ok := <-chunks:
				if !ok {
					return
				}
				w.Write(c) //nolint:errcheck
				w.(http.Flusher).Flush()
			case <-time.After(idle):
				return
			case <-r.Context().Done():
				return
			}
		}
	})
}

// TestStreamSurvivesTwoMinutesBehindProxy runs the real timeouts and heartbeat
// through a proxy that drops a connection idle for 60 s. It fails without the
// write-deadline exemption (cut at 2 m) or without the heartbeat (cut at 60 s).
// It takes over two minutes, so it runs only with TWISTY_LONG_TESTS=1.
func TestStreamSurvivesTwoMinutesBehindProxy(t *testing.T) {
	if os.Getenv("TWISTY_LONG_TESTS") == "" {
		t.Skip("set TWISTY_LONG_TESTS=1 to run the 2+ minute proxy test")
	}
	srv := newStreamTestServer(t)
	srv.sessionCheck = func(*http.Request) error { return nil }
	up := httptest.NewUnstartedServer(nil)
	up.Config = newPublicServer(http.HandlerFunc(srv.handleSegmentsStream))
	up.Start()
	defer up.Close()
	proxy := httptest.NewServer(idleTimeoutProxy(up.URL, 60*time.Second))
	defer proxy.Close()

	resp, err := http.Get(proxy.URL + "/api/segments/stream")
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	readHeartbeats(t, resp.Body, 130*time.Second)
}

func TestHostedStreamSessionCheckEverySecondTick(t *testing.T) {
	srv := newStreamTestServer(t)
	srv.streamRecheck = 10 * time.Millisecond
	var checks atomic.Int32
	srv.sessionCheck = func(*http.Request) error { checks.Add(1); return nil }

	done, cancel := startStream(t, srv)
	time.Sleep(205 * time.Millisecond) // about 20 ticks
	cancel()
	<-done
	if n := checks.Load(); n < 5 || n > 12 {
		t.Fatalf("session checks = %d over ~20 ticks, want about half", n)
	}
}

// Slowloris: a client that dribbles headers is cut off.
func TestPublicServerCutsOffSlowHeaders(t *testing.T) {
	old := readHeaderTimeout
	readHeaderTimeout = 100 * time.Millisecond
	defer func() { readHeaderTimeout = old }()

	ts := httptest.NewUnstartedServer(nil)
	ts.Config = newPublicServer(http.NotFoundHandler())
	ts.Start()
	defer ts.Close()

	conn, err := net.Dial("tcp", ts.Listener.Addr().String())
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	conn.Write([]byte("GET / HTTP/1.1\r\nHost: x\r\n")) // never finishes the header block
	conn.SetReadDeadline(time.Now().Add(2 * time.Second))
	if _, err := io.ReadAll(conn); err != nil {
		t.Fatalf("connection not closed by the server: %v", err)
	}
}

func TestLimitRequestsCapsPostBody(t *testing.T) {
	var readErr error
	h := limitRequests(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, readErr = io.Copy(io.Discard, r.Body)
	}))
	body := strings.NewReader(strings.Repeat("x", maxBodyBytes+1))
	h.ServeHTTP(httptest.NewRecorder(), httptest.NewRequest("POST", "/api/export", body))
	if readErr == nil {
		t.Fatal("oversized POST body was read in full")
	}
}

func TestGeocodeQuietPrintsNothing(t *testing.T) {
	nom := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Write([]byte(`[{"lat":"1","lon":"2","display_name":"Result Place"}]`))
	}))
	defer nom.Close()

	geocode.Quiet = true
	defer func() { geocode.Quiet = false }()
	out := captureStdout(t, func() {
		if _, err := geocode.GeocodeWithURL("secret query text", "Waypoint", nom.URL); err != nil {
			t.Fatal(err)
		}
	})
	if out != "" {
		t.Fatalf("quiet geocode wrote to stdout: %q", out)
	}
}

func captureStdout(t *testing.T, fn func()) string {
	t.Helper()
	r, w, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	orig := os.Stdout
	os.Stdout = w
	fn()
	os.Stdout = orig
	w.Close()
	b, _ := io.ReadAll(r)
	return string(b)
}

func TestResolveQuietPrintsNothingForCoordinates(t *testing.T) {
	geocode.Quiet = true
	defer func() { geocode.Quiet = false }()
	out := captureStdout(t, func() {
		if _, err := geocode.Resolve("40.1, -75.2", "Origin"); err != nil {
			t.Fatal(err)
		}
	})
	if out != "" {
		t.Fatalf("quiet Resolve wrote to stdout: %q", out)
	}
}
