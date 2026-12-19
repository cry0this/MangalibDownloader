package httpretry

import (
	"bytes"
	"context"
	"io"
	"net/http"
	"net/http/httptest"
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
