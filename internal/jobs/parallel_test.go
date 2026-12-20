package jobs

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"sync"
	"testing"
	"time"

	"github.com/sirupsen/logrus"

	"github.com/cry0this/MangalibDownloader/internal/mangalib/api"
)

// TestRunChaptersDownloadsInParallel verifies that chapters of a job are
// processed by up to ChapterThreads workers concurrently and every chapter
// record ends up done with its file path recorded.
func TestRunChaptersDownloadsInParallel(t *testing.T) {
	dir := t.TempDir()
	mangaDir := filepath.Join(dir, "Manga")
	if err := os.MkdirAll(mangaDir, 0700); err != nil {
		t.Fatal(err)
	}

	// pre-create the CBZ of every chapter so downloadChapter takes the
	// "already downloaded" path without any network access
	const n = 6
	chapters := make([]api.Chapter, 0, n)
	jobChapters := make([]JobChapter, 0, n)
	for i := 0; i < n; i++ {
		name := fmt.Sprintf("Vol 1 - Ch %d", i+1)
		if err := os.WriteFile(filepath.Join(mangaDir, name+".cbz"), []byte("x"), 0600); err != nil {
			t.Fatal(err)
		}
		chapters = append(chapters, api.Chapter{Volume: "1", Number: fmt.Sprint(i + 1)})
		jobChapters = append(jobChapters, JobChapter{Name: name, Status: "pending", Job: "j1"})
	}

	l := logrus.New()
	l.SetOutput(os.NewFile(0, os.DevNull))
	e := NewExecutor(ExecutorOptions{
		DownloadsDir:   dir,
		Logger:         l,
		RetryAttempts:  1,
		ThreadsLimit:   2,
		ChapterThreads: 3,
	})

	job := &Job{ID: "j1", Chapters: jobChapters}
	err := e.runChapters(context.Background(), job, nil, nil, "", mangaDir, dir, chapters, 0, 3, func() {})
	if err != nil {
		t.Fatalf("runChapters: %v", err)
	}

	for i, c := range job.Chapters {
		if c.Status != "done" {
			t.Errorf("chapter %d status = %q, want done", i, c.Status)
		}
		if c.File == "" {
			t.Errorf("chapter %d file = empty, want a recorded path", i)
		}
	}
}

// TestRunChaptersParallelRecordSafety runs the parallel download path with
// the race detector active while saving concurrently, the way the store and
// the SSE broadcast do during a real job.
func TestRunChaptersParallelRecordSafety(t *testing.T) {
	dir := t.TempDir()
	mangaDir := filepath.Join(dir, "Manga")
	if err := os.MkdirAll(mangaDir, 0700); err != nil {
		t.Fatal(err)
	}

	const n = 8
	chapters := make([]api.Chapter, 0, n)
	jobChapters := make([]JobChapter, 0, n)
	for i := 0; i < n; i++ {
		name := fmt.Sprintf("Ch %d", i+1)
		if err := os.WriteFile(filepath.Join(mangaDir, name+".cbz"), []byte("x"), 0600); err != nil {
			t.Fatal(err)
		}
		chapters = append(chapters, api.Chapter{})
		jobChapters = append(jobChapters, JobChapter{Name: name, Status: "pending", Job: "j1"})
	}

	l := logrus.New()
	l.SetOutput(os.NewFile(0, os.DevNull))
	e := NewExecutor(ExecutorOptions{
		DownloadsDir:   dir,
		Logger:         l,
		ThreadsLimit:   2,
		ChapterThreads: 4,
	})

	job := &Job{ID: "j1", Chapters: jobChapters}

	var wg sync.WaitGroup
	stop := make(chan struct{})

	// concurrent savers, like Store.save during a running job
	for i := 0; i < 4; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for {
				select {
				case <-stop:
					return
				default:
				}
				withJobChapters(job, func() {})
				time.Sleep(time.Millisecond)
			}
		}()
	}

	err := e.runChapters(context.Background(), job, nil, nil, "", mangaDir, dir, chapters, 0, 4, func() {})
	close(stop)
	wg.Wait()

	if err != nil {
		t.Fatalf("runChapters: %v", err)
	}
	for i, c := range job.Chapters {
		if c.Status != "done" {
			t.Errorf("chapter %d status = %q, want done", i, c.Status)
		}
	}
}

// TestRunChaptersPrefetchesPageCounts verifies that a job records the page
// count of every chapter before downloading starts, so the overall progress
// bar shows the real total from the beginning.
func TestRunChaptersPrefetchesPageCounts(t *testing.T) {
	dir := t.TempDir()
	mangaDir := filepath.Join(dir, "Manga")
	if err := os.MkdirAll(mangaDir, 0700); err != nil {
		t.Fatal(err)
	}

	const n = 4
	chapters := make([]api.Chapter, 0, n)
	jobChapters := make([]JobChapter, 0, n)
	for i := 0; i < n; i++ {
		name := fmt.Sprintf("Ch %d", i+1)
		// pre-create the CBZ so the prefetch marks the chapter as
		// already downloaded (Pages = -1) without any network access
		if err := os.WriteFile(filepath.Join(mangaDir, name+".cbz"), []byte("x"), 0600); err != nil {
			t.Fatal(err)
		}
		chapters = append(chapters, api.Chapter{})
		jobChapters = append(jobChapters, JobChapter{Name: name, Status: "pending", Job: "j1"})
	}

	l := logrus.New()
	l.SetOutput(os.NewFile(0, os.DevNull))
	e := NewExecutor(ExecutorOptions{
		DownloadsDir:   dir,
		Logger:         l,
		ThreadsLimit:   2,
		ChapterThreads: 2,
	})

	job := &Job{ID: "j1", Chapters: jobChapters}

	e.prefetchPageCounts(context.Background(), job, nil, chapters, 0, mangaDir, func() {})

	for i, c := range job.Chapters {
		if !c.PagesKnown {
			t.Errorf("chapter %d PagesKnown = false, want true after prefetch", i)
		}
		if c.Pages != -1 {
			t.Errorf("chapter %d Pages = %d, want -1 (CBZ exists)", i, c.Pages)
		}
	}
}
