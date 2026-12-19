package downloader

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strconv"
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

	done := make(chan error, 1)
	go func() {
		done <- d.Download(ctx, dir, urls)
	}()

	select {
	case err := <-done:
		if err != nil {
			t.Fatalf("Download returned error: %v", err)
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

	done := make(chan error, 1)
	go func() {
		done <- d.Download(ctx, dir, urls)
	}()

	select {
	case err := <-done:
		if err == nil {
			t.Fatal("Download: want error on 404 pages, got nil")
		}
	case <-ctx.Done():
		t.Fatal("Download deadlocked on error path")
	}

	// no partial files should remain
	if _, err := os.Stat(filepath.Join(dir, "1.jpg")); err == nil {
		t.Log("warning: partial file left on disk")
	}
}
