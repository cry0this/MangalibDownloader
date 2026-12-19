package downloader

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/sirupsen/logrus"
)

// TestFailedDownloadLeavesNoFile verifies that a page whose download fails
// mid-stream does not leave a partial file on disk.
func TestFailedDownloadLeavesNoFile(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "image/jpeg")
		w.Header().Set("Content-Length", "1000")
		// write a few bytes then abort the connection
		w.Write([]byte("partial"))
		if f, ok := w.(http.Flusher); ok {
			f.Flush()
		}
		panic("simulate connection drop")
	}))
	defer srv.Close()

	l := logrus.New()
	l.SetOutput(io.Discard)

	d := NewDownloader(DownloaderOpts{
		Logger:        l,
		RetryAttempts: 1,
		RetryDelay:    10,
		Timeout:       5,
		ThreadsLimit:  1,
	})

	dir := t.TempDir()
	urls := map[int64]string{1: srv.URL + "/page"}

	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()

	_ = d.Download(ctx, dir, urls)

	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	if len(entries) != 0 {
		t.Errorf("expected no files after failed download, got %d: %v", len(entries), entries)
	}
}

// TestSuccessfulDownloadKeepsFile is the counterpart: a successful download
// must leave the file on disk.
func TestSuccessfulDownloadKeepsFile(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "image/jpeg")
		w.Write([]byte("full-image-data"))
	}))
	defer srv.Close()

	l := logrus.New()
	l.SetOutput(io.Discard)

	d := NewDownloader(DownloaderOpts{
		Logger:        l,
		RetryAttempts: 2,
		RetryDelay:    10,
		Timeout:       5,
		ThreadsLimit:  1,
	})

	dir := t.TempDir()
	urls := map[int64]string{1: srv.URL + "/page"}

	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()

	if err := d.Download(ctx, dir, urls); err != nil {
		t.Fatal(err)
	}

	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	if len(entries) != 1 {
		t.Fatalf("expected 1 file, got %d", len(entries))
	}
	if entries[0].Name() != "1.jpg" {
		t.Errorf("file name = %q, want 1.jpg", entries[0].Name())
	}

	data, err := os.ReadFile(filepath.Join(dir, "1.jpg"))
	if err != nil {
		t.Fatal(err)
	}
	if string(data) != "full-image-data" {
		t.Errorf("file content = %q, want full-image-data", data)
	}
}
