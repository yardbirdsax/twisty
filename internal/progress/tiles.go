package progress

import (
	"fmt"
	"io"
	"strings"
	"sync"
	"time"
)

// TileBar renders a progress bar to w using carriage-return overwriting.
// It implements quality.ProgressReporter.
//
// All exported methods are safe for concurrent use; an internal mutex serializes
// state updates and rendering. This is required because TileBar may be
// passed into processTilesConcurrently, which calls Tick from its collector
// goroutine while SetTotal and Done are called from the calling goroutine.
type TileBar struct {
	mu                 sync.Mutex
	w                  io.Writer
	label              string
	total              int
	current            int
	cached             int
	fetched            int
	retries            int
	lastFetchDuration  time.Duration
	totalFetchDuration time.Duration
	fetchCount         int
}

func (b *TileBar) SetTotal(n int) {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.total = n
	b.render()
}

func (b *TileBar) Tick(cached bool) {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.current++
	if cached {
		b.cached++
	} else {
		b.fetched++
	}
	b.render()
}

func (b *TileBar) Done() {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.render()
	fmt.Fprintln(b.w)
}

func (b *TileBar) Retry() {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.retries++
	b.render()
}

func (b *TileBar) FetchDuration(d time.Duration) {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.lastFetchDuration = d
	b.totalFetchDuration += d
	b.fetchCount++
}

func (b *TileBar) render() {
	const width = 30
	filled := 0
	if b.total > 0 {
		filled = width * b.current / b.total
	}
	var bar string
	if filled == 0 {
		bar = strings.Repeat(" ", width)
	} else {
		bar = strings.Repeat("=", filled-1) + ">" + strings.Repeat(" ", width-filled)
	}
	fmt.Fprintf(b.w, "\r%s [%s] %d/%d (%s)",
		b.label, bar, b.current, b.total, b.statsString())
}

func (b *TileBar) statsString() string {
	parts := []string{
		fmt.Sprintf("%d cached", b.cached),
		fmt.Sprintf("%d fetched", b.fetched),
	}
	if b.retries > 0 {
		noun := "retries"
		if b.retries == 1 {
			noun = "retry"
		}
		parts = append(parts, fmt.Sprintf("%d %s", b.retries, noun))
	}
	if b.fetchCount > 0 {
		avg := time.Duration(int64(b.totalFetchDuration) / int64(b.fetchCount))
		parts = append(parts, fmt.Sprintf("last: %.1fs", b.lastFetchDuration.Seconds()))
		parts = append(parts, fmt.Sprintf("avg: %.1fs", avg.Seconds()))
	}
	return strings.Join(parts, ", ")
}

// NewTileBar returns a progress bar that renders to w with the given label.
func NewTileBar(w io.Writer, label string) *TileBar {
	return &TileBar{w: w, label: label}
}
