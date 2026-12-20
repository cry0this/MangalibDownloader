package mangalib

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/sirupsen/logrus"
)

func testLogger() logrus.FieldLogger {
	l := logrus.New()
	l.SetOutput(io.Discard)
	return l
}

// TestTokenManagerRefresh verifies that an expired access token is
// refreshed from the refresh token and the new pair is used afterwards.
func TestTokenManagerRefresh(t *testing.T) {
	var refreshCalls int
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/auth/oauth/token" {
			http.NotFound(w, r)
			return
		}
		refreshCalls++
		w.Header().Set("Content-Type", "application/json")
		json.NewEncoder(w).Encode(map[string]any{
			"access_token":  "access-" + strings.Repeat("x", refreshCalls),
			"refresh_token": "refresh-new",
			"expires_in":    3600,
		})
	}))
	defer srv.Close()

	m := NewTokenManager(testLogger(), "refresh-old")
	// point the manager at the test server
	m.setBaseURL(srv.URL)

	tok, err := m.Token(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if tok != "access-x" {
		t.Errorf("token = %q, want access-x", tok)
	}
	if refreshCalls != 1 {
		t.Errorf("refresh calls = %d, want 1", refreshCalls)
	}
	if m.RefreshToken() != "refresh-new" {
		t.Errorf("refresh token not rotated: %q", m.RefreshToken())
	}

	// a second call must use the cached access token without a request
	tok2, err := m.Token(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if tok2 != "access-x" || refreshCalls != 1 {
		t.Errorf("cached token not reused: tok=%q calls=%d", tok2, refreshCalls)
	}
}

// TestTokenManagerNoRefreshToken verifies that without a refresh token the
// manager returns an empty token instead of erroring (anonymous access).
func TestTokenManagerNoRefreshToken(t *testing.T) {
	m := NewTokenManager(testLogger(), "")
	tok, err := m.Token(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if tok != "" {
		t.Errorf("token = %q, want empty", tok)
	}
}

// TestAuthorizeURL verifies the PKCE authorize URL is well-formed.
func TestAuthorizeURL(t *testing.T) {
	m := NewTokenManager(testLogger(), "")
	u, err := m.AuthorizeURL("state123", "")
	if err != nil {
		t.Fatal(err)
	}
	q, err := url.Parse(u)
	if err != nil {
		t.Fatal(err)
	}
	vals := q.Query()
	if vals.Get("client_id") != oauthClientID {
		t.Errorf("client_id = %q", vals.Get("client_id"))
	}
	if vals.Get("code_challenge_method") != "S256" {
		t.Errorf("challenge method = %q", vals.Get("code_challenge_method"))
	}
	if vals.Get("state") != "state123" {
		t.Errorf("state = %q", vals.Get("state"))
	}
	if m.pendingVerifier == "" {
		t.Error("verifier not stored")
	}
}

// TestTokenManagerRefreshFailureFallsBackToCache verifies that a failed
// refresh (for example a revoked refresh token) does not break requests
// while a cached access token is still available.
func TestTokenManagerRefreshFailureFallsBackToCache(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusBadRequest)
		w.Write([]byte(`{"error":"invalid_request","error_description":"The refresh token is invalid."}`))
	}))
	defer srv.Close()

	m := NewTokenManager(testLogger(), "revoked-token")
	m.setBaseURL(srv.URL)
	// seed a cached access token as if it were pasted from settings
	m.SetAccessToken("cached-access")

	tok, err := m.Token(context.Background())
	if err != nil {
		t.Fatalf("refresh failure must not error when a cached token exists: %v", err)
	}
	if tok != "cached-access" {
		t.Errorf("token = %q, want the cached access token", tok)
	}
}

// TestTokenManagerRefreshesNearExpiry verifies that an access token close to
// expiry is refreshed from the refresh token, and the rotated refresh token is
// reported through the onRefresh callback.
func TestTokenManagerRefreshesNearExpiry(t *testing.T) {
	var calls int
	var gotRefresh string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls++
		r.ParseForm()
		gotRefresh = r.FormValue("refresh_token")
		w.Header().Set("Content-Type", "application/json")
		json.NewEncoder(w).Encode(map[string]any{
			"access_token":  "new-access",
			"refresh_token": "rotated-refresh",
			"expires_in":    3600,
		})
	}))
	defer srv.Close()

	m := NewTokenManager(testLogger(), "old-refresh")
	m.setBaseURL(srv.URL)
	m.SetAccessToken("expiring-access")
	// force the cached token to be near expiry
	m.forceExpiry(time.Now().Add(time.Minute))

	var rotated string
	m.SetOnRefresh(func(rt string) { rotated = rt })

	tok, err := m.Token(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if tok != "new-access" {
		t.Errorf("token = %q, want new-access", tok)
	}
	if calls != 1 {
		t.Errorf("refresh calls = %d, want 1", calls)
	}
	if gotRefresh != "old-refresh" {
		t.Errorf("sent refresh = %q, want old-refresh", gotRefresh)
	}
	if rotated != "rotated-refresh" {
		t.Errorf("onRefresh got %q, want rotated-refresh", rotated)
	}
	if m.RefreshToken() != "rotated-refresh" {
		t.Errorf("stored refresh = %q, want rotated-refresh", m.RefreshToken())
	}
}
