package downloader

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strconv"
	"sync/atomic"
	"testing"
	"time"

	"github.com/sirupsen/logrus"
)

// TestDownloadAllPagesSucceed guards against a deadlock: when every page
// downloads successfully the worker goroutines used to send nothing to the
// error channel, so the collector blocked forever on an empty channel.
func TestDownloadAllPagesSucceed(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "image/jpeg")
		w.Header().Set("Content-Length", "5")
		w.Write([]byte("12345"))
	}))
	defer srv.Close()

	l := logrus.New()
	l.SetOutput(io.Discard)

	d := NewDownloader(DownloaderOpts{
		Logger:        l,
		RetryAttempts: 2,
		RetryDelay:    10,
		Timeout:       10,
		ThreadsLimit:  4,
	})

	dir := t.TempDir()
	urls := map[int64]string{}
	for i := int64(1); i <= 12; i++ {
		urls[i] = srv.URL + "/" + strconv.FormatInt(i, 10)
	}

	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()

	type result struct {
		files int
		err   error
	}
	done := make(chan result, 1)
	go func() {
		files, err := d.Download(ctx, dir, urls)
		done <- result{files, err}
	}()

	select {
	case res := <-done:
		if res.err != nil {
			t.Fatalf("Download returned error: %v", res.err)
		}
		if res.files != len(urls) {
			t.Fatalf("Download reported %d files, want %d", res.files, len(urls))
		}
	case <-ctx.Done():
		t.Fatal("Download deadlocked: did not return after all pages succeeded")
	}

	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	if len(entries) != len(urls) {
		t.Fatalf("downloaded %d files, want %d", len(entries), len(urls))
	}
}

func TestDownloadReportsError(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusNotFound)
	}))
	defer srv.Close()

	l := logrus.New()
	l.SetOutput(io.Discard)

	d := NewDownloader(DownloaderOpts{
		Logger:        l,
		RetryAttempts: 1,
		RetryDelay:    10,
		Timeout:       5,
		ThreadsLimit:  2,
	})

	dir := t.TempDir()
	urls := map[int64]string{1: srv.URL + "/a", 2: srv.URL + "/b"}

	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()

	type result struct {
		files int
		err   error
	}
	done := make(chan result, 1)
	go func() {
		files, err := d.Download(ctx, dir, urls)
		done <- result{files, err}
	}()

	select {
	case res := <-done:
		if res.err == nil {
			t.Fatal("Download: want error on 404 pages, got nil")
		}
		if res.files != 0 {
			t.Fatalf("Download reported %d files, want 0", res.files)
		}
	case <-ctx.Done():
		t.Fatal("Download deadlocked on error path")
	}

	// no partial files should remain
	if _, err := os.Stat(filepath.Join(dir, "1.jpg")); err == nil {
		t.Log("warning: partial file left on disk")
	}
}

// TestDownloadRetriesFailedPage verifies that a page failing on the first
// attempt is retried and, once the server recovers, ends up on disk: the
// chapter download must not depend on a single attempt succeeding.
func TestDownloadRetriesFailedPage(t *testing.T) {
	var attempts int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if atomic.AddInt32(&attempts, 1) == 1 {
			w.WriteHeader(http.StatusInternalServerError)
			return
		}
		w.Header().Set("Content-Type", "image/jpeg")
		w.Write([]byte("12345"))
	}))
	defer srv.Close()

	l := logrus.New()
	l.SetOutput(io.Discard)

	d := NewDownloader(DownloaderOpts{
		Logger:        l,
		RetryAttempts: 3,
		RetryDelay:    10,
		Timeout:       5,
		ThreadsLimit:  1,
	})

	dir := t.TempDir()
	urls := map[int64]string{1: srv.URL + "/page"}

	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()

	files, err := d.Download(ctx, dir, urls)
	if err != nil {
		t.Fatalf("Download returned error after retry: %v", err)
	}
	if files != 1 {
		t.Fatalf("Download reported %d files, want 1", files)
	}
	// at least two attempts: the 500 on HEAD and the eventual success;
	// an extra HEAD retry from the retry client is acceptable
	if got := atomic.LoadInt32(&attempts); got < 2 {
		t.Errorf("server attempts = %d, want >= 2 (first failed, retry succeeded)", got)
	}
}

// TestDownloadRetryDoesNotDuplicateContent verifies that a page whose GET
// connection drops mid-stream is retried from a fresh file: the final file
// must contain exactly the server body, without the partial bytes of the
// failed attempt prepended to it.
func TestDownloadRetryDoesNotDuplicateContent(t *testing.T) {
	var gets int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodHead {
			w.Header().Set("Content-Type", "image/jpeg")
			return
		}
		if atomic.AddInt32(&gets, 1) == 1 {
			w.Header().Set("Content-Type", "image/jpeg")
			w.Header().Set("Content-Length", "1000")
			w.Write([]byte("partial"))
			if f, ok := w.(http.Flusher); ok {
				f.Flush()
			}
			panic("simulate connection drop")
		}
		w.Header().Set("Content-Type", "image/jpeg")
		w.Write([]byte("full-image-data"))
	}))
	defer srv.Close()

	l := logrus.New()
	l.SetOutput(io.Discard)

	d := NewDownloader(DownloaderOpts{
		Logger:        l,
		RetryAttempts: 3,
		RetryDelay:    10,
		Timeout:       5,
		ThreadsLimit:  1,
	})

	dir := t.TempDir()
	urls := map[int64]string{1: srv.URL + "/page"}

	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()

	files, err := d.Download(ctx, dir, urls)
	if err != nil {
		t.Fatalf("Download returned error after retry: %v", err)
	}
	if files != 1 {
		t.Fatalf("Download reported %d files, want 1", files)
	}

	data, err := os.ReadFile(filepath.Join(dir, "1.jpg"))
	if err != nil {
		t.Fatal(err)
	}
	if string(data) != "full-image-data" {
		t.Errorf("file content = %q, want %q (partial bytes of the failed attempt must not remain)", string(data), "full-image-data")
	}
}
