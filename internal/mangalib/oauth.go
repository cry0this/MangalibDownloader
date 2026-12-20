package mangalib

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"time"

	"github.com/sirupsen/logrus"
)

// OAuth endpoints of the mangalib/lib.social auth server. The flow mirrors
// what the mangalib web client does: PKCE authorization code grant with
// client_id "1" and automatic refresh-token rotation.
const (
	authBaseURL = "https://auth.lib.social"
	// apiBaseURL is where the OAuth token endpoint lives; the authorize
	// page is on the auth host, but token exchange/refresh goes through
	// the mangalib API host.
	apiBaseURL      = "https://api.cdnlibs.org/api"
	authorizePath   = "/auth/oauth/authorize"
	tokenPath       = "/auth/oauth/token"
	oauthClientID   = "1"
	oauthRedirectUR = "https://mangalib.me/ru/front/auth/oauth/callback"
	tokenRefreshGap = 5 * time.Minute
)

// TokenPair is a mangalib OAuth token pair.
type TokenPair struct {
	AccessToken  string `json:"access_token"`
	RefreshToken string `json:"refresh_token"`
	// ExpiresIn is the access token lifetime in seconds.
	ExpiresIn int `json:"expires_in"`
}

// TokenManager keeps the current access token and refreshes it from the
// refresh token when it is expired or about to expire. It is safe for
// concurrent use; the zero value is not usable, call NewTokenManager.
type TokenManager struct {
	logger  logrus.FieldLogger
	http    *http.Client
	baseURL string
	// apiBaseURL is where the OAuth token endpoint lives (the mangalib
	// API host), which is different from the auth host used for the
	// authorize page.
	apiBaseURL string

	mu              sync.Mutex
	refreshToken    string
	access          string
	expiresAt       time.Time
	pendingVerifier string
	pendingState    string
	// onRefresh, when set, is called after a successful token refresh so
	// the rotated refresh token can be persisted by the caller.
	onRefresh func(refreshToken string)
}

// NewTokenManager creates a manager starting from an optional refresh token.
func NewTokenManager(logger logrus.FieldLogger, refreshToken string) *TokenManager {
	return &TokenManager{
		logger:       logger,
		http:         &http.Client{Timeout: 15 * time.Second},
		baseURL:      authBaseURL,
		apiBaseURL:   apiBaseURL,
		refreshToken: strings.TrimSpace(refreshToken),
	}
}

// setBaseURL overrides the auth and API server URLs (used by tests).
func (m *TokenManager) setBaseURL(u string) {
	m.mu.Lock()
	m.baseURL = u
	m.apiBaseURL = u
	m.mu.Unlock()
}

// SetOnRefresh registers a callback invoked after a successful refresh with
// the newly rotated refresh token, so the caller can persist it.
func (m *TokenManager) SetOnRefresh(fn func(refreshToken string)) {
	m.mu.Lock()
	m.onRefresh = fn
	m.mu.Unlock()
}

// SetRefreshToken replaces the refresh token. The cached access token is
// kept: callers that need a clean slate (a fresh OAuth login) call
// ClearAccess explicitly.
func (m *TokenManager) SetRefreshToken(token string) {
	m.mu.Lock()
	m.refreshToken = strings.TrimSpace(token)
	m.mu.Unlock()
}

// ClearAccess drops the cached access token, forcing the next Token call to
// refresh from the refresh token.
func (m *TokenManager) ClearAccess() {
	m.mu.Lock()
	m.access = ""
	m.expiresAt = time.Time{}
	m.mu.Unlock()
}

// forceExpiry overrides the cached token expiry (used by tests).
func (m *TokenManager) forceExpiry(t time.Time) {
	m.mu.Lock()
	m.expiresAt = t
	m.mu.Unlock()
}

// RefreshToken returns the currently stored refresh token.
func (m *TokenManager) RefreshToken() string {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.refreshToken
}

// AccessToken returns the currently cached access token, if any.
func (m *TokenManager) AccessToken() string {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.access
}

// SetAccessToken seeds the cached access token (for example a manually
// pasted value from the settings). It is treated as valid until it expires
// or a refresh replaces it.
func (m *TokenManager) SetAccessToken(token string) {
	m.mu.Lock()
	m.access = strings.TrimSpace(token)
	// without a known expiry, treat the seeded token as valid for an hour
	if m.expiresAt.IsZero() && m.access != "" {
		m.expiresAt = time.Now().Add(time.Hour)
	}
	m.mu.Unlock()
}

// Token returns a valid access token, refreshing it when needed. When no
// refresh token is configured it returns the empty string, letting callers
// fall back to anonymous access.
func (m *TokenManager) Token(ctx context.Context) (string, error) {
	m.mu.Lock()
	if m.access != "" && time.Now().Before(m.expiresAt.Add(-tokenRefreshGap)) {
		access := m.access
		m.mu.Unlock()
		return access, nil
	}
	refresh := m.refreshToken
	m.mu.Unlock()

	if refresh == "" {
		return "", nil
	}

	pair, err := m.exchange(ctx, url.Values{
		"grant_type":    {"refresh_token"},
		"client_id":     {oauthClientID},
		"refresh_token": {refresh},
		"scope":         {""},
	})
	if err != nil {
		// the refresh token may have been rotated by another client; keep
		// serving the cached access token until it expires rather than
		// failing every request
		m.mu.Lock()
		cached := m.access
		m.mu.Unlock()
		if cached != "" {
			m.logger.WithError(err).Warn("mangalib token refresh failed, using cached access token")
			return cached, nil
		}
		return "", fmt.Errorf("refreshing mangalib token: %w", err)
	}

	m.mu.Lock()
	m.access = pair.AccessToken
	m.refreshToken = pair.RefreshToken
	m.expiresAt = time.Now().Add(time.Duration(pair.ExpiresIn) * time.Second)
	access, onRefresh := m.access, m.onRefresh
	m.mu.Unlock()

	// persist the rotated refresh token so it survives restarts
	if onRefresh != nil && pair.RefreshToken != "" {
		onRefresh(pair.RefreshToken)
	}

	m.logger.Info("mangalib access token refreshed")
	return access, nil
}

// exchange posts the token request and stores the rotated pair.
func (m *TokenManager) exchange(ctx context.Context, form url.Values) (TokenPair, error) {
	m.mu.Lock()
	apiBase := m.apiBaseURL
	m.mu.Unlock()

	req, err := http.NewRequestWithContext(ctx, http.MethodPost, apiBase+tokenPath,
		strings.NewReader(form.Encode()))
	if err != nil {
		return TokenPair{}, err
	}
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	req.Header.Set("Accept", "application/json")

	resp, err := m.http.Do(req)
	if err != nil {
		return TokenPair{}, err
	}
	defer resp.Body.Close()

	body, err := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	if err != nil {
		return TokenPair{}, err
	}
	if resp.StatusCode != http.StatusOK {
		return TokenPair{}, fmt.Errorf("token endpoint: status %d: %s", resp.StatusCode, strings.TrimSpace(string(body)))
	}

	var pair TokenPair
	if err := json.Unmarshal(body, &pair); err != nil {
		return TokenPair{}, fmt.Errorf("parsing token response: %w", err)
	}
	if pair.AccessToken == "" {
		return TokenPair{}, fmt.Errorf("token response has no access_token")
	}
	if pair.RefreshToken == "" {
		// the server may keep the same refresh token; keep the old one
		m.mu.Lock()
		pair.RefreshToken = m.refreshToken
		m.mu.Unlock()
	}
	if pair.ExpiresIn <= 0 {
		pair.ExpiresIn = 3600
	}
	return pair, nil
}

// AuthorizeURL builds the PKCE authorization URL the user must open to log
// in. The verifier is kept inside the manager and used by Callback.
//
// The mangalib OAuth client is registered with a fixed redirect_uri on
// mangalib.me, so the authorization code first lands on mangalib, not on
// this service. To bring the code back, the service callback URL is encoded
// into the OAuth state parameter: mangalib echoes the state back on its
// callback page, and the mangalib-side relay (or the user) can then hand the
// code and state to the service callback. callbackURL may be empty.
func (m *TokenManager) AuthorizeURL(state, callbackURL string) (string, error) {
	verifier, challenge, err := pkcePair()
	if err != nil {
		return "", err
	}

	// encode the service callback into the state so it survives the
	// mangalib round-trip
	fullState := state
	if callbackURL != "" {
		fullState = state + "|" + callbackURL
	}

	m.mu.Lock()
	m.pendingVerifier = verifier
	m.pendingState = state
	base := m.baseURL
	m.mu.Unlock()

	q := url.Values{
		"scope":                 {""},
		"client_id":             {oauthClientID},
		"response_type":         {"code"},
		"redirect_uri":          {oauthRedirectUR},
		"state":                 {fullState},
		"code_challenge":        {challenge},
		"code_challenge_method": {"S256"},
		"prompt":                {"consent"},
	}
	return base + authorizePath + "?" + q.Encode(), nil
}

// Callback completes the OAuth flow with the authorization code from the
// redirect and stores the resulting token pair.
func (m *TokenManager) Callback(ctx context.Context, code, state string) error {
	m.mu.Lock()
	verifier, wantState := m.pendingVerifier, m.pendingState
	m.pendingVerifier, m.pendingState = "", ""
	m.mu.Unlock()

	// the state may carry the service callback URL after a "|" separator
	// (see AuthorizeURL); only the nonce part is validated
	if i := strings.Index(state, "|"); i >= 0 {
		state = state[:i]
	}

	if wantState != "" && state != wantState {
		return fmt.Errorf("oauth state mismatch")
	}
	if verifier == "" {
		return fmt.Errorf("no pending authorization request")
	}

	pair, err := m.exchange(ctx, url.Values{
		"grant_type":    {"authorization_code"},
		"client_id":     {oauthClientID},
		"redirect_uri":  {oauthRedirectUR},
		"code_verifier": {verifier},
		"code":          {code},
	})
	if err != nil {
		return err
	}

	m.mu.Lock()
	m.access = pair.AccessToken
	m.refreshToken = pair.RefreshToken
	m.expiresAt = time.Now().Add(time.Duration(pair.ExpiresIn) * time.Second)
	m.mu.Unlock()

	m.logger.Info("mangalib oauth login completed, token stored")
	return nil
}

// pkcePair generates a PKCE verifier and its S256 challenge.
func pkcePair() (verifier, challenge string, err error) {
	buf := make([]byte, 32)
	if _, err = rand.Read(buf); err != nil {
		return "", "", err
	}
	verifier = base64.RawURLEncoding.EncodeToString(buf)
	sum := sha256.Sum256([]byte(verifier))
	challenge = base64.RawURLEncoding.EncodeToString(sum[:])
	return verifier, challenge, nil
}
