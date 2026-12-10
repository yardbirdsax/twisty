package replay

import (
	"bufio"
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"os"
	"sort"
	"strings"
	"sync"
	"time"
)

// Options configures Run.
type Options struct {
	File        string
	BaseURL     string
	Timed       bool // keep the recorded gaps between requests; otherwise run as fast as possible
	Concurrency int  // parallel requests when not Timed
	Out         io.Writer
}

// Stats summarises one endpoint.
type Stats struct {
	Count     int
	Errors    int // transport failures and non-2xx responses
	Durations []time.Duration
}

// Load reads a recording.
func Load(path string) ([]Entry, error) {
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	var entries []Entry
	sc := bufio.NewScanner(f)
	sc.Buffer(make([]byte, 0, 64*1024), maxBodyBytes*2)
	for sc.Scan() {
		var e Entry
		if err := json.Unmarshal(sc.Bytes(), &e); err != nil {
			return nil, fmt.Errorf("bad recording line: %w", err)
		}
		entries = append(entries, e)
	}
	return entries, sc.Err()
}

// Run replays the recording and prints a per-endpoint latency table.
func Run(o Options) error {
	entries, err := Load(o.File)
	if err != nil {
		return err
	}
	if o.Concurrency < 1 {
		o.Concurrency = 1
	}
	base := strings.TrimRight(o.BaseURL, "/")
	client := &http.Client{Timeout: 5 * time.Minute}

	var mu sync.Mutex
	results := map[string]*Stats{}
	send := func(e Entry) {
		start := time.Now()
		ok := do(client, base, e)
		d := time.Since(start)

		key := e.Method + " " + endpoint(e.URI)
		mu.Lock()
		defer mu.Unlock()
		s := results[key]
		if s == nil {
			s = &Stats{}
			results[key] = s
		}
		s.Count++
		s.Durations = append(s.Durations, d)
		if !ok {
			s.Errors++
		}
	}

	begin := time.Now()
	var wg sync.WaitGroup
	if o.Timed {
		for _, e := range entries {
			time.Sleep(time.Until(begin.Add(time.Duration(e.OffsetMS) * time.Millisecond)))
			wg.Add(1)
			go func(e Entry) {
				defer wg.Done()
				send(e)
			}(e)
		}
	} else {
		jobs := make(chan Entry)
		for i := 0; i < o.Concurrency; i++ {
			wg.Add(1)
			go func() {
				defer wg.Done()
				for e := range jobs {
					send(e)
				}
			}()
		}
		for _, e := range entries {
			jobs <- e
		}
		close(jobs)
	}
	wg.Wait()

	report(o.Out, results, len(entries), time.Since(begin))
	return nil
}

// do sends one request, reads the whole response, and reports whether it succeeded.
func do(client *http.Client, base string, e Entry) bool {
	req, err := http.NewRequest(e.Method, base+e.URI, bytes.NewReader([]byte(e.Body)))
	if err != nil {
		return false
	}
	if e.Body != "" {
		req.Header.Set("Content-Type", "application/json")
	}
	resp, err := client.Do(req)
	if err != nil {
		return false
	}
	defer resp.Body.Close()
	io.Copy(io.Discard, resp.Body)
	return resp.StatusCode >= 200 && resp.StatusCode < 300
}

func endpoint(uri string) string {
	path, _, _ := strings.Cut(uri, "?")
	return path
}

func percentile(sorted []time.Duration, p float64) time.Duration {
	i := int(float64(len(sorted)-1) * p)
	return sorted[i]
}

func report(w io.Writer, results map[string]*Stats, total int, elapsed time.Duration) {
	keys := make([]string, 0, len(results))
	for k := range results {
		keys = append(keys, k)
	}
	sort.Strings(keys)

	fmt.Fprintf(w, "%-34s %6s %6s %9s %9s %9s\n", "endpoint", "count", "errors", "p50", "p95", "p99")
	for _, k := range keys {
		s := results[k]
		d := s.Durations
		sort.Slice(d, func(i, j int) bool { return d[i] < d[j] })
		fmt.Fprintf(w, "%-34s %6d %6d %9s %9s %9s\n", k, s.Count, s.Errors,
			percentile(d, 0.50).Round(time.Millisecond),
			percentile(d, 0.95).Round(time.Millisecond),
			percentile(d, 0.99).Round(time.Millisecond))
	}
	fmt.Fprintf(w, "\n%d requests in %s\n", total, elapsed.Round(time.Millisecond))
}
