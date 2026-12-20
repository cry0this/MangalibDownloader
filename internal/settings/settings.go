// Package settings holds runtime-configurable server settings with
// optional persistence to a key-value store (valkey/redis) or a JSON
// file fallback.
package settings

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"strconv"
	"strings"
	"sync"
	"time"
)

// Values are the runtime-editable settings. MD_PASSWORD, MD_DEBUG,
// MD_ADDR and MD_DATA_DIR are intentionally absent: they come from the
// environment only and are not editable or persisted.
type Values struct {
	AuthToken string `json:"auth_token"`
	// RefreshToken is the mangalib OAuth refresh token; when set, the
	// server exchanges it for a fresh access token automatically.
	RefreshToken string `json:"refresh_token,omitempty"`
	// AutoDownload enables the browser-side trigger that saves finished
	// chapters of a completed job into the browser's downloads folder.
	AutoDownload bool `json:"auto_download"`
	Threads        uint          `json:"threads"`
	ChapterThreads uint          `json:"chapter_threads"`
	MaxJobs        uint          `json:"max_jobs"`
	Timeout        uint          `json:"timeout"`
	RetryAttempts  uint          `json:"retry_attempts"`
	CacheMaxAge    time.Duration `json:"cache_max_age"`
}

// ErrNotFound is returned when the store has no settings yet.
var ErrNotFound = errors.New("settings not found")

// Store reads and writes settings.
type Store interface {
	Get(ctx context.Context) (Values, error)
	Set(ctx context.Context, v Values) error
}

// Manager keeps the current values in memory and persists changes.
type Manager struct {
	mu     sync.RWMutex
	store  Store
	values Values
	// onChange is called after every successful Set.
	onChange func(Values)
}

// NewManager creates a manager with the initial values loaded from the
// store (falling back to the given defaults when the store is empty).
func NewManager(ctx context.Context, store Store, defaults Values) (*Manager, error) {
	m := &Manager{store: store, values: defaults}
	if store != nil {
		v, err := store.Get(ctx)
		switch {
		case err == nil:
			m.values = v
		case errors.Is(err, ErrNotFound):
			// first start: keep defaults, persist them so the file/key exists
			if serr := m.store.Set(ctx, m.values); serr != nil {
				return nil, fmt.Errorf("persisting default settings: %w", serr)
			}
		default:
			return nil, fmt.Errorf("loading settings: %w", err)
		}
	}
	return m, nil
}

// Values returns the current settings.
func (m *Manager) Values() Values {
	m.mu.RLock()
	defer m.mu.RUnlock()
	return m.values
}

// Set validates, stores and applies new values; on store failure the
// previous values are restored.
func (m *Manager) Set(ctx context.Context, v Values) error {
	if err := Validate(v); err != nil {
		return err
	}
	m.mu.Lock()
	prev := m.values
	m.values = v
	m.mu.Unlock()

	if m.store != nil {
		if err := m.store.Set(ctx, v); err != nil {
			m.mu.Lock()
			m.values = prev
			m.mu.Unlock()
			return err
		}
	}
	if m.onChange != nil {
		m.onChange(v)
	}
	return nil
}

// OnChange registers a callback invoked after settings change.
func (m *Manager) OnChange(fn func(Values)) {
	m.onChange = fn
}

// Validate checks the value ranges.
func Validate(v Values) error {
	if v.Threads == 0 {
		return errors.New("threads must be at least 1")
	}
	if v.ChapterThreads == 0 {
		return errors.New("chapter threads must be at least 1")
	}
	if v.MaxJobs == 0 {
		return errors.New("max jobs must be at least 1")
	}
	if v.Timeout == 0 {
		return errors.New("timeout must be at least 1 second")
	}
	if v.RetryAttempts == 0 {
		return errors.New("retry attempts must be at least 1")
	}
	if v.CacheMaxAge <= 0 {
		return errors.New("cache max age must be positive")
	}
	return nil
}

// FileStore persists settings as a JSON file.
type FileStore struct {
	mu   sync.Mutex
	path string
}

// NewFileStore creates a JSON file store.
func NewFileStore(path string) *FileStore {
	return &FileStore{path: path}
}

// Get loads the settings from the file.
func (s *FileStore) Get(ctx context.Context) (Values, error) {
	s.mu.Lock()
	defer s.mu.Unlock()

	data, err := os.ReadFile(s.path)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return Values{}, ErrNotFound
		}
		return Values{}, err
	}
	var v Values
	if err := json.Unmarshal(data, &v); err != nil {
		return Values{}, fmt.Errorf("parsing settings: %w", err)
	}
	return v, nil
}

// Set writes the settings to the file atomically.
func (s *FileStore) Set(ctx context.Context, v Values) error {
	s.mu.Lock()
	defer s.mu.Unlock()

	data, err := json.MarshalIndent(v, "", "  ")
	if err != nil {
		return err
	}
	tmp := s.path + ".tmp"
	if err := os.WriteFile(tmp, data, 0600); err != nil {
		return err
	}
	return os.Rename(tmp, s.path)
}

// NormalizeToken strips a leading "Bearer " (case-insensitive) prefix and
// surrounding whitespace from a pasted token value, so the full value can be
// copied from the browser (DevTools, request headers) as-is.
func NormalizeToken(s string) string {
	// strip the "Bearer " scheme prefix (case-insensitive) and any
	// surrounding whitespace, so a full value copied from the browser
	// (DevTools, request headers) can be pasted as-is
	s = strings.TrimSpace(s)
	if lower := strings.ToLower(s); strings.HasPrefix(lower, "bearer ") {
		s = strings.TrimSpace(s[len("bearer "):])
	}
	// a value that is only the scheme word ("Bearer") is not a token
	if strings.EqualFold(s, "bearer") {
		return ""
	}
	return s
}

// ParseUint is a helper for form parsing.
func ParseUint(s string) (uint, error) {
	n, err := strconv.ParseUint(s, 10, 32)
	return uint(n), err
}
