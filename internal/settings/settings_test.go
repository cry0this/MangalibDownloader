package settings

import (
	"context"
	"testing"
	"time"
)

func TestFileStoreRoundTrip(t *testing.T) {
	dir := t.TempDir()
	store := NewFileStore(dir + "/settings.json")
	ctx := context.Background()

	// empty store -> ErrNotFound
	if _, err := store.Get(ctx); err != ErrNotFound {
		t.Fatalf("err = %v, want ErrNotFound", err)
	}

	want := Values{
		AuthToken:      "tok",
		AutoDownload:   true,
		Threads:        4,
		ChapterThreads: 2,
		MaxJobs:        2,
		Timeout:        10,
		RetryAttempts:  5,
		CacheMaxAge:    24 * time.Hour,
	}
	if err := store.Set(ctx, want); err != nil {
		t.Fatal(err)
	}
	got, err := store.Get(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if got != want {
		t.Errorf("got %+v, want %+v", got, want)
	}
}

func TestManagerLoadsDefaultsAndPersists(t *testing.T) {
	dir := t.TempDir()
	store := NewFileStore(dir + "/settings.json")
	ctx := context.Background()

	defaults := Values{Threads: 4, ChapterThreads: 2, MaxJobs: 2, Timeout: 5, RetryAttempts: 3, CacheMaxAge: time.Hour, AutoDownload: true}
	m, err := NewManager(ctx, store, defaults)
	if err != nil {
		t.Fatal(err)
	}
	if m.Values() != defaults {
		t.Errorf("values = %+v, want defaults", m.Values())
	}
	// defaults persisted on first start
	if _, err := store.Get(ctx); err != nil {
		t.Errorf("defaults not persisted: %v", err)
	}

	// update applies and persists
	updated := Values{Threads: 8, ChapterThreads: 3, MaxJobs: 3, Timeout: 15, RetryAttempts: 7, CacheMaxAge: 48 * time.Hour, AuthToken: "x"}
	if err := m.Set(ctx, updated); err != nil {
		t.Fatal(err)
	}
	if m.Values() != updated {
		t.Errorf("values = %+v, want updated", m.Values())
	}
	stored, _ := store.Get(ctx)
	if stored != updated {
		t.Errorf("stored = %+v, want updated", stored)
	}

	// invalid values are rejected and do not change state
	if err := m.Set(ctx, Values{Threads: 0, ChapterThreads: 1, MaxJobs: 1, Timeout: 1, RetryAttempts: 1, CacheMaxAge: time.Hour}); err == nil {
		t.Error("expected validation error")
	}
	if m.Values() != updated {
		t.Error("values changed after invalid Set")
	}
}

func TestValidate(t *testing.T) {
	good := Values{Threads: 1, ChapterThreads: 1, MaxJobs: 1, Timeout: 1, RetryAttempts: 1, CacheMaxAge: time.Second}
	if err := Validate(good); err != nil {
		t.Errorf("valid values rejected: %v", err)
	}
	bad := good
	bad.Threads = 0
	if err := Validate(bad); err == nil {
		t.Error("zero threads must be invalid")
	}
	bad = good
	bad.ChapterThreads = 0
	if err := Validate(bad); err == nil {
		t.Error("zero chapter threads must be invalid")
	}
}

func TestNormalizeToken(t *testing.T) {
	tests := []struct{ in, want string }{
		{"Bearer abc123", "abc123"},
		{"bearer abc123", "abc123"},
		{"  BEARER   abc123  ", "abc123"},
		{"abc123", "abc123"},
		{"", ""},
		{"Bearer ", ""},
		{"Bearer  ", ""},
		{"bearertoken", "bearertoken"},
	}
	for _, tt := range tests {
		if got := NormalizeToken(tt.in); got != tt.want {
			t.Errorf("NormalizeToken(%q) = %q, want %q", tt.in, got, tt.want)
		}
	}
}
