package progress

import (
	"fmt"
	"io"
	"os"
	"path/filepath"
	"sync"
	"time"
)

// FileDownloadProgress reports progress for a single in-flight PBF download.
// Each call to DownloadProgress.StartFile returns one of these.
type FileDownloadProgress interface {
	BytesDownloaded(n int64)
	FileComplete()
}

// DownloadProgress manages progress across all PBF file downloads.
type DownloadProgress interface {
	// StartFile begins tracking a new file download and returns a
	// FileDownloadProgress the caller uses to report bytes and completion.
	// totalBytes is Content-Length (-1 if unknown). fileIndex is 0-based.
	StartFile(name string, fileIndex int, totalFiles int, totalBytes int64) FileDownloadProgress

	// Done signals that all downloads are complete.
	Done()
}

// NoopFileDownloadProgress is a FileDownloadProgress that does nothing.
type NoopFileDownloadProgress struct{}

func (NoopFileDownloadProgress) BytesDownloaded(int64) {}
func (NoopFileDownloadProgress) FileComplete()         {}

var _ FileDownloadProgress = NoopFileDownloadProgress{}

// NoopDownloadProgress is a DownloadProgress that does nothing.
type NoopDownloadProgress struct{}

func (NoopDownloadProgress) StartFile(string, int, int, int64) FileDownloadProgress {
	return NoopFileDownloadProgress{}
}
func (NoopDownloadProgress) Done() {}

var _ DownloadProgress = NoopDownloadProgress{}

// termFileBar is the per-file handle returned by termDownloadBar.StartFile.
type termFileBar struct {
	parent *termDownloadBar
}

func (f *termFileBar) BytesDownloaded(n int64) {
	f.parent.mu.Lock()
	defer f.parent.mu.Unlock()
	f.parent.totalDownloaded += n
	f.parent.fileDownloaded += n
	if time.Since(f.parent.lastRender) >= 100*time.Millisecond {
		f.parent.render()
	}
}

func (f *termFileBar) FileComplete() {
	f.parent.mu.Lock()
	defer f.parent.mu.Unlock()
	f.parent.completedFiles++
	if f.parent.sequential {
		// Keep the finished file on screen as its own line, so the bar that
		// follows (or a failure) cannot make it look like more got done.
		const mb = 1024 * 1024
		fmt.Fprintf(f.parent.w, "\rDownloaded %s: %.1f MB | %d/%d files\n",
			f.parent.fileName, float64(f.parent.fileDownloaded)/mb, f.parent.fileIndex+1, f.parent.totalFiles)
		return
	}
	f.parent.render()
}

var _ FileDownloadProgress = &termFileBar{}

// termDownloadBar is an in-place terminal progress bar for PBF file downloads.
// It implements DownloadProgress.
//
// With sequential set, files are fetched one at a time (as `update` does), so
// the bar shows the file in flight: its name, its position among the files and
// how far through its own size it is. Otherwise files download in parallel and
// the bar shows the combined bytes and how many files are done.
type termDownloadBar struct {
	mu              sync.Mutex
	w               io.Writer
	sequential      bool
	totalFiles      int
	completedFiles  int
	totalDownloaded int64
	startTime       time.Time
	lastRender      time.Time

	// The file in flight (sequential mode).
	fileName       string
	fileIndex      int
	fileBytes      int64 // its size, -1 when unknown
	fileDownloaded int64
}

func (b *termDownloadBar) StartFile(name string, fileIndex int, totalFiles int, totalBytes int64) FileDownloadProgress {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.totalFiles = totalFiles
	b.fileName, b.fileIndex, b.fileBytes, b.fileDownloaded = filepath.Base(name), fileIndex, totalBytes, 0
	if b.startTime.IsZero() {
		b.startTime = time.Now()
	}
	return &termFileBar{parent: b}
}

func (b *termDownloadBar) Done() {
	b.mu.Lock()
	defer b.mu.Unlock()
	elapsed := time.Since(b.startTime)
	fmt.Fprintf(b.w, "\rDownloads complete: %d files, %.1f MB, %s\n",
		b.totalFiles, float64(b.totalDownloaded)/(1024*1024), formatElapsed(elapsed))
}

func (b *termDownloadBar) render() {
	elapsed := time.Since(b.startTime)
	if b.sequential {
		const mb = 1024 * 1024
		size := fmt.Sprintf("%.1f MB", float64(b.fileDownloaded)/mb)
		if b.fileBytes > 0 {
			size = fmt.Sprintf("%.1f / %.1f MB", float64(b.fileDownloaded)/mb, float64(b.fileBytes)/mb)
		}
		fmt.Fprintf(b.w, "\rDownloading %s: %s | %d/%d files | %s",
			b.fileName, size, b.fileIndex+1, b.totalFiles, formatElapsed(elapsed))
		b.lastRender = time.Now()
		return
	}
	downloadedMB := float64(b.totalDownloaded) / (1024 * 1024)
	fmt.Fprintf(b.w, "\rDownloading: %.1f MB | %d/%d files | %s",
		downloadedMB, b.completedFiles, b.totalFiles, formatElapsed(elapsed))
	b.lastRender = time.Now()
}

var _ DownloadProgress = &termDownloadBar{}

// logFileBar is the per-file handle returned by logDownloadProgress.StartFile.
type logFileBar struct {
	parent     *logDownloadProgress
	name       string
	totalBytes int64
	downloaded int64
	lastReport int64
}

func (f *logFileBar) BytesDownloaded(n int64) {
	f.parent.mu.Lock()
	defer f.parent.mu.Unlock()
	f.downloaded += n
	f.parent.totalDownloaded += n
	const tenMB = 10 * 1024 * 1024
	if f.downloaded-f.lastReport >= tenMB {
		f.lastReport = f.downloaded
		downloadedMB := float64(f.downloaded) / (1024 * 1024)
		if f.totalBytes > 0 {
			totalMB := float64(f.totalBytes) / (1024 * 1024)
			pct := int(f.downloaded * 100 / f.totalBytes)
			fmt.Fprintf(f.parent.w, "  %s: downloaded %.1f MB / %.1f MB (%d%%)\n", f.name, downloadedMB, totalMB, pct)
		} else {
			fmt.Fprintf(f.parent.w, "  %s: downloaded %.1f MB\n", f.name, downloadedMB)
		}
	}
}

func (f *logFileBar) FileComplete() {
	f.parent.mu.Lock()
	defer f.parent.mu.Unlock()
	downloadedMB := float64(f.downloaded) / (1024 * 1024)
	fmt.Fprintf(f.parent.w, "  %s: done (%.1f MB)\n", f.name, downloadedMB)
}

var _ FileDownloadProgress = &logFileBar{}

// logDownloadProgress is a fallback DownloadProgress for non-terminal stderr that
// prints a line every 10 MB per file.
//
// With sequential set, files are fetched one at a time (as `update` does), so
// each start line says which file of how many this is and its size.
type logDownloadProgress struct {
	mu              sync.Mutex
	w               io.Writer
	sequential      bool
	totalDownloaded int64
	totalFiles      int
	startTime       time.Time
}

func (p *logDownloadProgress) StartFile(name string, fileIndex int, totalFiles int, totalBytes int64) FileDownloadProgress {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.totalFiles = totalFiles
	if p.startTime.IsZero() {
		p.startTime = time.Now()
	}
	if p.sequential {
		size := ""
		if totalBytes > 0 {
			size = fmt.Sprintf(" (%.1f MB)", float64(totalBytes)/(1024*1024))
		}
		fmt.Fprintf(p.w, "Downloading %s [%d/%d]%s\n", name, fileIndex+1, totalFiles, size)
	} else {
		fmt.Fprintf(p.w, "Downloading %s\n", name)
	}
	return &logFileBar{parent: p, name: name, totalBytes: totalBytes}
}

func (p *logDownloadProgress) Done() {
	p.mu.Lock()
	defer p.mu.Unlock()
	elapsed := time.Since(p.startTime)
	fmt.Fprintf(p.w, "Downloads complete: %d files, %.1f MB, %s\n",
		p.totalFiles, float64(p.totalDownloaded)/(1024*1024), formatElapsed(elapsed))
}

var _ DownloadProgress = &logDownloadProgress{}

// NewDownloadProgress returns a terminal progress bar if w is a terminal,
// otherwise a log-line fallback.
func NewDownloadProgress(w *os.File) DownloadProgress {
	if IsTerminal(w) {
		return &termDownloadBar{w: w}
	}
	return &logDownloadProgress{w: w}
}
