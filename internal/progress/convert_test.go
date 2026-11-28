package progress

import (
	"bytes"
	"os"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/yardbirdsax/twisty/internal/osmconv"
)

func TestTermProgressBarStatsString(t *testing.T) {
	tests := []struct {
		name        string
		bar         *TileBar
		wantContain []string
		wantAbsent  []string
	}{
		{
			name:        "no retries no fetches",
			bar:         &TileBar{cached: 2, fetched: 3},
			wantContain: []string{"2 cached", "3 fetched"},
			wantAbsent:  []string{"retry", "last:", "avg:"},
		},
		{
			name:        "one retry singular",
			bar:         &TileBar{cached: 0, fetched: 1, retries: 1},
			wantContain: []string{"1 retry"},
			wantAbsent:  []string{"retries"},
		},
		{
			name:        "multiple retries plural",
			bar:         &TileBar{cached: 0, fetched: 1, retries: 3},
			wantContain: []string{"3 retries"},
			wantAbsent:  []string{"3 retry"},
		},
		{
			name: "one fetch duration",
			bar: &TileBar{
				cached:             0,
				fetched:            1,
				fetchCount:         1,
				lastFetchDuration:  8300 * time.Millisecond,
				totalFetchDuration: 8300 * time.Millisecond,
			},
			wantContain: []string{"last: 8.3s", "avg: 8.3s"},
		},
		{
			name: "multiple fetch durations averages correctly",
			bar: &TileBar{
				cached:             0,
				fetched:            2,
				fetchCount:         2,
				lastFetchDuration:  4000 * time.Millisecond,
				totalFetchDuration: 10000 * time.Millisecond,
			},
			wantContain: []string{"last: 4.0s", "avg: 5.0s"},
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			got := tc.bar.statsString()
			for _, want := range tc.wantContain {
				if !strings.Contains(got, want) {
					t.Errorf("statsString() = %q, want it to contain %q", got, want)
				}
			}
			for _, absent := range tc.wantAbsent {
				if strings.Contains(got, absent) {
					t.Errorf("statsString() = %q, want it NOT to contain %q", got, absent)
				}
			}
		})
	}
}

func TestTermProgressBarRetryRendersImmediately(t *testing.T) {
	var buf bytes.Buffer
	b := &TileBar{w: &buf, total: 5, current: 2, cached: 1, fetched: 1}
	b.Retry()
	if b.retries != 1 {
		t.Errorf("Retry() retries = %d, want 1", b.retries)
	}
	out := buf.String()
	if !strings.Contains(out, "1 retry") {
		t.Errorf("Retry() rendered output %q, want it to contain \"1 retry\"", out)
	}
}

func TestTermProgressBarFetchDurationAccumulates(t *testing.T) {
	b := &TileBar{}
	b.FetchDuration(5 * time.Second)
	b.FetchDuration(3 * time.Second)
	if b.fetchCount != 2 {
		t.Errorf("fetchCount = %d, want 2", b.fetchCount)
	}
	if b.lastFetchDuration != 3*time.Second {
		t.Errorf("lastFetchDuration = %v, want 3s", b.lastFetchDuration)
	}
	if b.totalFetchDuration != 8*time.Second {
		t.Errorf("totalFetchDuration = %v, want 8s", b.totalFetchDuration)
	}
}

func TestTermConvertBar(t *testing.T) {
	t.Run("SetFiles stores sizes and computes totalSize", func(t *testing.T) {
		var buf bytes.Buffer
		b := &TermConvertBar{w: &buf}
		b.SetFiles([]string{"a.pbf", "b.pbf"}, []int64{100, 200})
		b.mu.Lock()
		defer b.mu.Unlock()
		if b.totalSize != 300 {
			t.Errorf("totalSize = %d, want 300", b.totalSize)
		}
		if len(b.bytesRead) != 2 {
			t.Errorf("len(bytesRead) = %d, want 2", len(b.bytesRead))
		}
	})

	t.Run("BytesRead updates totals", func(t *testing.T) {
		var buf bytes.Buffer
		b := &TermConvertBar{w: &buf}
		b.SetFiles([]string{"a.pbf"}, []int64{1000})
		// Force lastRender to zero so render is triggered.
		b.mu.Lock()
		b.lastRender = time.Time{}
		b.mu.Unlock()
		b.BytesRead(0, 500)
		b.mu.Lock()
		defer b.mu.Unlock()
		if b.totalRead != 500 {
			t.Errorf("totalRead = %d, want 500", b.totalRead)
		}
		if b.bytesRead[0] != 500 {
			t.Errorf("bytesRead[0] = %d, want 500", b.bytesRead[0])
		}
	})

	t.Run("Done outputs Conversion complete with object count", func(t *testing.T) {
		var buf bytes.Buffer
		b := &TermConvertBar{w: &buf}
		b.SetFiles([]string{"a.pbf"}, []int64{100})
		b.mu.Lock()
		b.objectCount = 1234567
		b.mu.Unlock()
		b.Done()
		got := buf.String()
		if !strings.Contains(got, "Conversion complete") {
			t.Errorf("Done() output %q missing 'Conversion complete'", got)
		}
		if !strings.Contains(got, "1,234,567") {
			t.Errorf("Done() output %q missing formatted object count '1,234,567'", got)
		}
	})

	t.Run("BytesRead rate-limits rendering", func(t *testing.T) {
		var buf bytes.Buffer
		b := &TermConvertBar{w: &buf}
		b.SetFiles([]string{"a.pbf"}, []int64{1000})
		b.BytesRead(0, 100) // first call renders (lastRender is zero)
		buf.Reset()
		b.BytesRead(0, 100) // immediate second call must be throttled
		if buf.Len() != 0 {
			t.Error("expected second BytesRead within 100ms to be throttled")
		}
	})

	// Compile-time check that TermConvertBar implements osmconv.ConvertProgress.
	var _ osmconv.ConvertProgress = &TermConvertBar{}
}

func TestLogConvertProgress(t *testing.T) {
	t.Run("prints at 100000 object intervals", func(t *testing.T) {
		var buf bytes.Buffer
		p := &LogConvertProgress{w: &buf}
		p.ObjectsWritten(99999)
		if buf.Len() != 0 {
			t.Errorf("expected no output before 100000, got %q", buf.String())
		}
		p.ObjectsWritten(1)
		if !strings.Contains(buf.String(), "100,000") {
			t.Errorf("expected output containing '100,000' after crossing boundary, got %q", buf.String())
		}
		buf.Reset()
		p.ObjectsWritten(100000)
		if !strings.Contains(buf.String(), "200,000") {
			t.Errorf("expected output containing '200,000', got %q", buf.String())
		}
	})

	t.Run("Done prints final count", func(t *testing.T) {
		var buf bytes.Buffer
		p := &LogConvertProgress{w: &buf}
		p.ObjectsWritten(42)
		buf.Reset()
		p.Done()
		got := buf.String()
		if !strings.Contains(got, "42") {
			t.Errorf("Done() output %q missing count '42'", got)
		}
	})

	// Compile-time check that LogConvertProgress implements osmconv.ConvertProgress.
	var _ osmconv.ConvertProgress = &LogConvertProgress{}
}

func TestFormatInt(t *testing.T) {
	tests := []struct {
		n    int
		want string
	}{
		{0, "0"},
		{999, "999"},
		{1000, "1,000"},
		{1234567, "1,234,567"},
		{100000, "100,000"},
	}
	for _, tc := range tests {
		got := formatInt(tc.n)
		if got != tc.want {
			t.Errorf("formatInt(%d) = %q, want %q", tc.n, got, tc.want)
		}
	}
}

func TestFormatElapsed(t *testing.T) {
	tests := []struct {
		d    time.Duration
		want string
	}{
		{5 * time.Second, "5s"},
		{65 * time.Second, "1m5s"},
		{492 * time.Second, "8m12s"},
	}
	for _, tc := range tests {
		got := formatElapsed(tc.d)
		if got != tc.want {
			t.Errorf("formatElapsed(%v) = %q, want %q", tc.d, got, tc.want)
		}
	}
}

// TestScoreClearCacheFlag verifies that --clear-cache empties both the tile cache
// and score cache directories before running. Geocoding is bypassed by passing

func TestNewConvertProgressNonTerminal(t *testing.T) {
	// os.Stderr in a test environment is not a terminal, so we get LogConvertProgress.
	f, err := os.CreateTemp("", "test-progress-*")
	if err != nil {
		t.Fatal(err)
	}
	defer os.Remove(f.Name())
	defer f.Close()

	p := NewConvertProgress(f)
	if _, ok := p.(*LogConvertProgress); !ok {
		t.Errorf("NewConvertProgress(non-terminal) returned %T, want *LogConvertProgress", p)
	}
}

func TestTermConvertBar_ShowsSeveralRegionsAtOnce(t *testing.T) {
	var buf bytes.Buffer
	bar := &TermConvertBar{w: &buf}
	a := bar.StartRegion("europe/a", 1000)
	b := bar.StartRegion("europe/b", 2000)
	c := bar.StartRegion("europe/c", 1000)
	buf.Reset()

	a.BytesRead(0, 500)
	bar.mu.Lock()
	bar.lastRender = time.Time{}
	bar.mu.Unlock()
	b.BytesRead(0, 500)
	bar.mu.Lock()
	bar.lastRender = time.Time{}
	bar.mu.Unlock()
	c.BytesRead(0, 100)

	out := buf.String()
	last := out[strings.LastIndex(out, "\r"):]
	for _, name := range []string{"europe/a", "europe/b", "europe/c"} {
		if !strings.Contains(last, name) {
			t.Errorf("latest render %q does not show %s", last, name)
		}
	}
	if !strings.Contains(last, "3 regions") {
		t.Errorf("latest render %q should say how many regions are converting", last)
	}

	a.Done()
	bar.mu.Lock()
	n := len(bar.regions)
	bar.mu.Unlock()
	if n != 2 {
		t.Errorf("active regions after one finished = %d, want 2", n)
	}
}

func TestLogConvertProgress_StartRegionIsConcurrencySafe(t *testing.T) {
	var buf bytes.Buffer
	p := &LogConvertProgress{w: &buf}
	var wg sync.WaitGroup
	for i := 0; i < 4; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			h := p.StartRegion("r", 10)
			h.ObjectsWritten(1000)
			h.Done()
		}()
	}
	wg.Wait()
}
