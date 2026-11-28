package progress

import (
	"fmt"
	"io"
	"os"
	"strings"
	"sync"
	"time"

	"github.com/yardbirdsax/twisty/internal/osmconv"
)

// TermConvertBar is an in-place terminal progress bar for PBF-to-BZ2 conversion.
// It implements osmconv.ConvertProgress.
type TermConvertBar struct {
	mu          sync.Mutex
	w           io.Writer
	fileNames   []string
	fileSizes   []int64
	bytesRead   []int64
	totalSize   int64
	totalRead   int64
	objectCount int
	startTime   time.Time
	lastRender  time.Time
	currentFile int

	// regions are the per-region conversions in flight, in start order. While
	// any exist the bar shows them instead of the file-list view.
	regions []*termRegionBar
}

// termRegionBar is the handle for one region converting alongside others.
type termRegionBar struct {
	parent *TermConvertBar
	name   string
	size   int64
	read   int64
}

func (r *termRegionBar) SetFiles([]string, []int64) {}

func (r *termRegionBar) BytesRead(_ int, n int64) {
	b := r.parent
	b.mu.Lock()
	defer b.mu.Unlock()
	r.read += n
	if time.Since(b.lastRender) >= 100*time.Millisecond {
		b.render()
	}
}

func (r *termRegionBar) ObjectsWritten(n int) {
	r.parent.mu.Lock()
	defer r.parent.mu.Unlock()
	r.parent.objectCount += n
}

// Done drops the region from the display. The overall summary is not printed:
// other regions are still converting.
func (r *termRegionBar) Done() {
	b := r.parent
	b.mu.Lock()
	defer b.mu.Unlock()
	for i, x := range b.regions {
		if x == r {
			b.regions = append(b.regions[:i], b.regions[i+1:]...)
			break
		}
	}
}

// StartRegion registers a region that converts concurrently with others.
func (b *TermConvertBar) StartRegion(name string, size int64) osmconv.ConvertProgress {
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.startTime.IsZero() {
		b.startTime = time.Now()
	}
	r := &termRegionBar{parent: b, name: name, size: size}
	b.regions = append(b.regions, r)
	return r
}

// renderRegions draws one line with each converting region and its percentage.
func (b *TermConvertBar) renderRegions() {
	parts := make([]string, len(b.regions))
	for i, r := range b.regions {
		pct := 0
		if r.size > 0 {
			pct = int(min(r.read*100/r.size, 100))
		}
		parts[i] = fmt.Sprintf("%s %d%%", r.name, pct)
	}
	fmt.Fprintf(b.w, "\rConverting %d %s: %s | %s objects | %s",
		len(b.regions), plural(len(b.regions), "region", "regions"), strings.Join(parts, ", "),
		formatInt(b.objectCount), formatElapsed(time.Since(b.startTime)))
	b.lastRender = time.Now()
}

func (b *TermConvertBar) SetFiles(names []string, sizes []int64) {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.fileNames = names
	b.fileSizes = sizes
	b.bytesRead = make([]int64, len(sizes))
	b.totalSize = 0
	for _, s := range sizes {
		b.totalSize += s
	}
	b.startTime = time.Now()
}

func (b *TermConvertBar) BytesRead(fileIndex int, n int64) {
	b.mu.Lock()
	defer b.mu.Unlock()
	if fileIndex >= 0 && fileIndex < len(b.bytesRead) {
		b.bytesRead[fileIndex] += n
		b.currentFile = fileIndex
		b.totalRead += n
	}
	if time.Since(b.lastRender) >= 100*time.Millisecond {
		b.render()
	}
}

func (b *TermConvertBar) ObjectsWritten(n int) {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.objectCount += n
}

func (b *TermConvertBar) Done() {
	b.mu.Lock()
	defer b.mu.Unlock()
	elapsed := time.Since(b.startTime)
	fmt.Fprintf(b.w, "\rConversion complete: %s objects written, %s\n",
		formatInt(b.objectCount), formatElapsed(elapsed))
}

func (b *TermConvertBar) render() {
	if len(b.regions) > 0 {
		b.renderRegions()
		return
	}
	const width = 30
	var pct int
	if b.totalSize > 0 {
		pct = int(b.totalRead * 100 / b.totalSize)
		if pct > 100 {
			pct = 100
		}
	}
	filled := width * pct / 100
	var bar string
	if filled == 0 {
		bar = strings.Repeat(" ", width)
	} else {
		bar = strings.Repeat("=", filled-1) + ">" + strings.Repeat(" ", width-filled)
	}

	label := ""
	total := len(b.fileNames)
	if total > 0 && b.currentFile < total {
		label = fmt.Sprintf("%s (%d/%d)", b.fileNames[b.currentFile], b.currentFile+1, total)
	}

	elapsed := time.Since(b.startTime)
	fmt.Fprintf(b.w, "\rConverting %s: [%s] %d%% | %s objects | %s",
		label, bar, pct, formatInt(b.objectCount), formatElapsed(elapsed))
	b.lastRender = time.Now()
}

// LogConvertProgress is a fallback ConvertProgress for non-terminal stderr that
// prints a line every 100,000 objects.
type LogConvertProgress struct {
	mu          sync.Mutex
	w           io.Writer
	objectCount int
	lastReport  int
}

// StartRegion returns a handle whose objects count toward the shared total;
// regions converting at once share one line of output.
func (p *LogConvertProgress) StartRegion(string, int64) osmconv.ConvertProgress {
	return logRegionProgress{p}
}

type logRegionProgress struct{ parent *LogConvertProgress }

func (logRegionProgress) SetFiles([]string, []int64) {}
func (logRegionProgress) BytesRead(int, int64)       {}
func (r logRegionProgress) ObjectsWritten(n int)     { r.parent.ObjectsWritten(n) }
func (logRegionProgress) Done()                      {}

func (p *LogConvertProgress) SetFiles([]string, []int64) {}
func (p *LogConvertProgress) BytesRead(int, int64)       {}

func (p *LogConvertProgress) ObjectsWritten(n int) {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.objectCount += n
	if p.objectCount-p.lastReport >= 100000 {
		fmt.Fprintf(p.w, "  %s objects written\n", formatInt(p.objectCount))
		p.lastReport = p.objectCount
	}
}

func (p *LogConvertProgress) Done() {
	p.mu.Lock()
	defer p.mu.Unlock()
	fmt.Fprintf(p.w, "  %s objects written\n", formatInt(p.objectCount))
}

// NewConvertProgress returns a terminal progress bar if w is a terminal,
// otherwise a log-line fallback.
func NewConvertProgress(w *os.File) osmconv.ConvertProgress {
	if IsTerminal(w) {
		return &TermConvertBar{w: w}
	}
	return &LogConvertProgress{w: w}
}

// NewTermConvertBar returns a terminal convert bar that renders to w.
func NewTermConvertBar(w io.Writer) *TermConvertBar {
	return &TermConvertBar{w: w}
}

// NewLogConvertProgress returns a line-based convert progress that writes to w.
func NewLogConvertProgress(w io.Writer) *LogConvertProgress {
	return &LogConvertProgress{w: w}
}

// ActiveRegions reports how many regions the bar currently shows as converting.
func (b *TermConvertBar) ActiveRegions() int {
	b.mu.Lock()
	defer b.mu.Unlock()
	return len(b.regions)
}
