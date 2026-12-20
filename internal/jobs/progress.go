package jobs

import (
	"os"
	"sync"
	"time"
)

// progressMu guards the chapter records while chapters of a job download
// in parallel: the executor's workers update Status/Pages/PageDone/File,
// while Store.Save and the SSE broadcast read the same records concurrently.
var progressMu sync.Mutex

// withJobChapters runs fn with the job's chapter records locked for writing.
func withJobChapters(j *Job, fn func()) {
	progressMu.Lock()
	defer progressMu.Unlock()
	fn()
}

// startPagePoll counts files in the chapter cache directory and updates
// ch.PageDone periodically while the chapter downloads. It returns a
// function that stops the poller; call it via defer right after Download.
// Chapter writes happen under progressMu so parallel chapter downloads and
// Store.Save never race on the record.
func startPagePoll(j *Job, idx int, cacheDir string, emit func()) func() {
	done := make(chan struct{})
	go func() {
		t := time.NewTicker(500 * time.Millisecond)
		defer t.Stop()
		for {
			select {
			case <-done:
				return
			case <-t.C:
				entries, err := os.ReadDir(cacheDir)
				if err != nil {
					continue
				}
				count := len(entries)
				progressMu.Lock()
				if idx >= 0 && idx < len(j.Chapters) && j.Chapters[idx].PageDone != count {
					j.Chapters[idx].PageDone = count
					progressMu.Unlock()
					emit()
					continue
				}
				progressMu.Unlock()
			}
		}
	}()
	return func() { close(done) }
}
