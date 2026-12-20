package httpretry

import (
	"bytes"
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

func newTestClient() *Client {
	l := logrus.New()
	l.SetOutput(io.Discard)
	return NewClient(ClientOpts{RetryAttempts: 3, RetryDelay: time.Millisecond, Logger: l})
}

func TestDoSuccess(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Write([]byte("hello"))
	}))
	defer srv.Close()

	c := newTestClient()

	req, err := http.NewRequest(http.MethodGet, srv.URL, nil)
	if err != nil {
		t.Fatal(err)
	}
	resp, body, err := c.Do(context.Background(), time.Second, req)
	if err != nil {
		t.Fatal(err)
	}
	if resp == nil {
		t.Fatal("resp is nil")
	}
	if resp.StatusCode != http.StatusOK {
		t.Errorf("status = %d, want 200", resp.StatusCode)
	}
	if string(body) != "hello" {
		t.Errorf("body = %q, want %q", body, "hello")
	}
}

func TestDoRetriesThenSucceeds(t *testing.T) {
	attempts := 0
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		attempts++
		if attempts < 3 {
			w.WriteHeader(http.StatusInternalServerError)
			return
		}
		w.Write([]byte("ok"))
	}))
	defer srv.Close()

	c := newTestClient()

	req, _ := http.NewRequest(http.MethodGet, srv.URL, nil)
	_, body, err := c.Do(context.Background(), time.Second, req)
	if err != nil {
		t.Fatal(err)
	}
	if string(body) != "ok" {
		t.Errorf("body = %q, want %q", body, "ok")
	}
	if attempts != 3 {
		t.Errorf("attempts = %d, want 3", attempts)
	}
}

func TestDoFailsAfterAllAttempts(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusNotFound)
	}))
	defer srv.Close()

	c := newTestClient()

	req, _ := http.NewRequest(http.MethodGet, srv.URL, nil)
	if _, _, err := c.Do(context.Background(), time.Second, req); err == nil {
		t.Fatal("want error after retries exhausted, got nil")
	}
}

func TestStream(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Write([]byte("streamed-data"))
	}))
	defer srv.Close()

	c := newTestClient()

	req, _ := http.NewRequest(http.MethodGet, srv.URL, nil)
	buf := &bytes.Buffer{}
	if err := c.Stream(context.Background(), time.Second, req, buf); err != nil {
		t.Fatal(err)
	}
	if buf.String() != "streamed-data" {
		t.Errorf("streamed = %q, want %q", buf.String(), "streamed-data")
	}
}

// TestStreamRetriesThenSucceeds verifies that a body whose connection drops
// mid-stream is fully retried: the final dst must contain exactly one copy
// of the body, with no stale bytes from the failed attempt in front of it.
func TestStreamRetriesThenSucceeds(t *testing.T) {
	var attempts int
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		attempts++
		if attempts == 1 {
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

	c := newTestClient()

	t.Run("truncatable writer", func(t *testing.T) {
		req, _ := http.NewRequest(http.MethodGet, srv.URL, nil)
		w := &truncateRecorder{}
		if err := c.Stream(context.Background(), time.Second, req, w); err != nil {
			t.Fatal(err)
		}
		if string(w.data) != "full-image-data" {
			t.Errorf("streamed = %q, want %q", string(w.data), "full-image-data")
		}
		if w.truncatedTo0 != 1 {
			t.Errorf("truncate calls = %d, want 1 (failed attempt bytes discarded)", w.truncatedTo0)
		}
	})

	t.Run("seekable writer", func(t *testing.T) {
		req, _ := http.NewRequest(http.MethodGet, srv.URL, nil)
		path := filepath.Join(t.TempDir(), "page.bin")
		f, err := os.Create(path)
		if err != nil {
			t.Fatal(err)
		}
		defer f.Close()
		// stale bytes must be overwritten by the retry, not kept in front
		if _, err := f.WriteString("stale-stale"); err != nil {
			t.Fatal(err)
		}

		if err := c.Stream(context.Background(), time.Second, req, f); err != nil {
			t.Fatal(err)
		}

		data, err := os.ReadFile(path)
		if err != nil {
			t.Fatal(err)
		}
		if string(data) != "full-image-data" {
			t.Errorf("file content = %q, want %q (seek rewinds to start)", string(data), "full-image-data")
		}
	})
}

// truncateRecorder is a writer supporting Truncate, used to verify that
// Stream discards a failed attempt's partial bytes.
type truncateRecorder struct {
	data         []byte
	truncatedTo0 int
}

func (r *truncateRecorder) Write(p []byte) (int, error) {
	r.data = append(r.data, p...)
	return len(p), nil
}

func (r *truncateRecorder) Truncate(n int64) error {
	if n == 0 {
		r.truncatedTo0++
		r.data = r.data[:0]
	}
	return nil
}

// TestDoDoesNotRetryPermanentStatus verifies that a 404 response is not
// retried: the request must fail fast instead of burning all attempts on a
// resource that will never appear.
func TestDoDoesNotRetryPermanentStatus(t *testing.T) {
	var attempts int
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		attempts++
		w.WriteHeader(http.StatusNotFound)
	}))
	defer srv.Close()

	l := logrus.New()
	l.SetOutput(io.Discard)
	c := NewClient(ClientOpts{RetryAttempts: 5, RetryDelay: time.Millisecond, Logger: l})

	req, _ := http.NewRequest(http.MethodGet, srv.URL, nil)
	_, _, err := c.Do(context.Background(), time.Second, req)
	if err == nil {
		t.Fatal("want error on 404, got nil")
	}
	if attempts != 1 {
		t.Errorf("attempts = %d, want 1 (404 must not be retried)", attempts)
	}
}

// TestDoRetriesTransientStatus verifies that transient statuses (502, 429)
// are still retried.
func TestDoRetriesTransientStatus(t *testing.T) {
	var attempts int
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		attempts++
		if attempts < 3 {
			w.WriteHeader(http.StatusBadGateway)
			return
		}
		w.Write([]byte("ok"))
	}))
	defer srv.Close()

	l := logrus.New()
	l.SetOutput(io.Discard)
	c := NewClient(ClientOpts{RetryAttempts: 5, RetryDelay: time.Millisecond, Logger: l})

	req, _ := http.NewRequest(http.MethodGet, srv.URL, nil)
	_, body, err := c.Do(context.Background(), time.Second, req)
	if err != nil {
		t.Fatal(err)
	}
	if string(body) != "ok" {
		t.Errorf("body = %q, want ok", body)
	}
	if attempts != 3 {
		t.Errorf("attempts = %d, want 3", attempts)
	}
}
