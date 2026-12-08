package routebuild

import (
	"bufio"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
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

// An idle stream must outlive ReadTimeout, which would otherwise cancel it.
func TestPublicServerStreamSurvivesReadTimeout(t *testing.T) {
	srv := newStreamTestServer(t)
	srv.streamRecheck = 20 * time.Millisecond
	srv.sessionCheck = func(*http.Request) error { return nil }

	ts := httptest.NewUnstartedServer(nil)
	ts.Config = newPublicServer(http.HandlerFunc(srv.handleSegmentsStream))
	ts.Config.ReadTimeout = 100 * time.Millisecond
	ts.Start()
	defer ts.Close()

	resp, err := http.Get(ts.URL + "/api/segments/stream")
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	time.Sleep(300 * time.Millisecond) // three ReadTimeouts
	line, err := bufio.NewReader(resp.Body).ReadString('\n')
	if err != nil || !strings.HasPrefix(line, ":") {
		t.Fatalf("stream died after ReadTimeout: %q (%v)", line, err)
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
