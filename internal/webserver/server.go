package webserver

import (
	"context"
	"crypto/rand"
	"crypto/subtle"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"html/template"
	"io"
	"mime"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/sirupsen/logrus"

	"github.com/cry0this/MangalibDownloader/internal/jobs"
	"github.com/cry0this/MangalibDownloader/internal/mangalib"
	"github.com/cry0this/MangalibDownloader/internal/mangalib/api"
	"github.com/cry0this/MangalibDownloader/internal/settings"
)

// Options configures the web server.
type Options struct {
	Addr string
	// BaseURL is the externally reachable base URL of this service
	// (e.g. "http://localhost:8080"); used to build the OAuth callback
	// URL. When empty, the request host is used as a fallback.
	BaseURL      string
	DownloadsDir string
	Password     string // empty = no auth
	Logger       logrus.FieldLogger
	// PreviewOpts builds API clients for manga previews (manga page).
	// Required for the /manga page to work.
	PreviewOpts PreviewOptions
	// RemoveJob deletes files and history of a finished job; used by the
	// cache cleanup endpoint.
	RemoveJob func(job *jobs.Job) error
	// CacheMaxAge limits how old finished jobs may be before the cleanup
	// endpoint removes them (default 24h). Ignored when Settings is set.
	CacheMaxAge time.Duration
	// Settings provides the runtime-editable settings shown on the
	// settings page; when set, live values override static options.
	Settings *settings.Manager
	// Tokens manages the mangalib OAuth access token: it refreshes the
	// access token from the refresh token and completes the OAuth login
	// flow. When nil, the static AuthToken is used as-is.
	Tokens *mangalib.TokenManager
}

// PreviewOptions configures API clients used by the preview endpoint.
type PreviewOptions struct {
	RetryAttempts uint
	RetryDelay    uint
	Timeout       uint
	AuthToken     string
	// DownloadsDir is used to mark already downloaded chapters in previews.
	DownloadsDir string
}

// Server is the web admin server.
type Server struct {
	opts     Options
	store    *jobs.Store
	tmpl     *template.Template
	sessions *sessionStore
	mu       sync.Mutex
	sseMu    sync.Mutex
	sseChans map[chan []byte]struct{}
}

// NewServer creates the web server.
func NewServer(opts Options, store *jobs.Store) (*Server, error) {
	funcMap := template.FuncMap{
		"formatDur": func(d time.Duration) string { return d.String() },
	}
	// i18n.js.html is a shared JS partial, not a page: every page includes
	// it with {{template "i18n.js.html" .}}
	tmpl, err := template.New("").Funcs(funcMap).ParseFS(templateFS, "templates/*.html")
	if err != nil {
		return nil, fmt.Errorf("parsing templates: %w", err)
	}

	s := &Server{
		opts:     opts,
		store:    store,
		tmpl:     tmpl,
		sessions: newSessionStore(),
		sseChans: map[chan []byte]struct{}{},
	}

	return s, nil
}

// Handler returns the HTTP handler.
func (s *Server) Handler() http.Handler {
	mux := http.NewServeMux()

	mux.HandleFunc("/login", s.handleLogin)
	mux.HandleFunc("/logout", s.handleLogout)

	mux.HandleFunc("/", s.auth(s.handleIndex))
	mux.HandleFunc("/manga", s.auth(s.handleMangaPage))
	mux.HandleFunc("/api/manga/preview", s.auth(s.handleMangaPreview))
	mux.HandleFunc("/api/jobs", s.auth(s.handleJobs))
	mux.HandleFunc("/api/jobs/cancel", s.auth(s.handleCancelJob))
	mux.HandleFunc("/api/jobs/delete", s.auth(s.handleDeleteJob))
	mux.HandleFunc("/api/cache/cleanup", s.auth(s.handleCacheCleanup))
	mux.HandleFunc("/api/settings", s.auth(s.handleSettingsAPI))
	mux.HandleFunc("/auth/login", s.auth(s.handleOAuthLogin))
	mux.HandleFunc("/auth/callback", s.handleOAuthCallback)
	mux.HandleFunc("/api/events", s.auth(s.handleEvents))
	mux.HandleFunc("/files/", s.auth(s.handleFiles))
	mux.HandleFunc("/settings", s.auth(s.handleSettings))

	return mux
}

// --- auth ---

type sessionStore struct {
	mu     sync.Mutex
	tokens map[string]time.Time
}

func newSessionStore() *sessionStore {
	return &sessionStore{tokens: map[string]time.Time{}}
}

const sessionTTL = 24 * time.Hour

func (ss *sessionStore) add() string {
	b := make([]byte, 32)
	_, _ = rand.Read(b)
	token := hex.EncodeToString(b)

	ss.mu.Lock()
	ss.tokens[token] = time.Now().Add(sessionTTL)
	ss.mu.Unlock()

	return token
}

func (ss *sessionStore) valid(token string) bool {
	ss.mu.Lock()
	defer ss.mu.Unlock()

	exp, ok := ss.tokens[token]
	if !ok {
		return false
	}
	if time.Now().After(exp) {
		delete(ss.tokens, token)
		return false
	}
	return true
}

func (s *Server) auth(next http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if s.opts.Password == "" {
			next(w, r)
			return
		}

		cookie, err := r.Cookie("session")
		if err != nil || !s.sessions.valid(cookie.Value) {
			if wantsJSON(r) {
				http.Error(w, `{"error":"unauthorized"}`, http.StatusUnauthorized)
				return
			}
			http.Redirect(w, r, "/login", http.StatusSeeOther)
			return
		}

		next(w, r)
	}
}

func wantsJSON(r *http.Request) bool {
	return strings.HasPrefix(r.Header.Get("Accept"), "application/json") ||
		strings.HasPrefix(r.URL.Path, "/api/")
}

func (s *Server) handleLogin(w http.ResponseWriter, r *http.Request) {
	if s.opts.Password == "" {
		http.Redirect(w, r, "/", http.StatusSeeOther)
		return
	}

	if r.Method != http.MethodPost {
		s.render(w, "login.html", map[string]any{"Error": ""})
		return
	}

	if err := r.ParseForm(); err != nil {
		s.render(w, "login.html", map[string]any{"Error": "bad request"})
		return
	}

	given := r.FormValue("password")
	if subtle.ConstantTimeCompare([]byte(given), []byte(s.opts.Password)) != 1 {
		s.render(w, "login.html", map[string]any{"Error": "invalid password"})
		return
	}

	token := s.sessions.add()
	http.SetCookie(w, &http.Cookie{
		Name:     "session",
		Value:    token,
		Path:     "/",
		HttpOnly: true,
		SameSite: http.SameSiteLaxMode,
		Expires:  time.Now().Add(sessionTTL),
	})
	http.Redirect(w, r, "/", http.StatusSeeOther)
}

func (s *Server) handleLogout(w http.ResponseWriter, r *http.Request) {
	if c, err := r.Cookie("session"); err == nil {
		s.sessions.mu.Lock()
		delete(s.sessions.tokens, c.Value)
		s.sessions.mu.Unlock()
	}
	http.SetCookie(w, &http.Cookie{Name: "session", Value: "", Path: "/", MaxAge: -1})
	http.Redirect(w, r, "/login", http.StatusSeeOther)
}

// --- pages ---

func (s *Server) handleIndex(w http.ResponseWriter, r *http.Request) {
	if r.URL.Path != "/" {
		http.NotFound(w, r)
		return
	}
	maxAge := s.opts.CacheMaxAge
	if s.opts.Settings != nil {
		maxAge = s.opts.Settings.Values().CacheMaxAge
	}
	if maxAge <= 0 {
		maxAge = 24 * time.Hour
	}
	autoDownload := true
	if s.opts.Settings != nil {
		autoDownload = s.opts.Settings.Values().AutoDownload
	}
	s.render(w, "index.html", map[string]any{
		"Jobs":           s.store.List(),
		"AuthOn":         s.opts.Password != "",
		"CacheMaxAge":    maxAge.String(),
		"CacheMaxAgeSec": int(maxAge.Seconds()),
		"AutoDownload":   autoDownload,
	})
}

func (s *Server) handleSettings(w http.ResponseWriter, r *http.Request) {
	data := map[string]any{"AuthOn": s.opts.Password != ""}
	if s.opts.Settings != nil {
		data["Settings"] = s.opts.Settings.Values()
	}
	s.render(w, "settings.html", data)
}

// settingsForm is the POST body of the settings API.
type settingsForm struct {
	AuthToken      string `json:"auth_token"`
	RefreshToken   string `json:"refresh_token"`
	AutoDownload   *bool  `json:"auto_download"`
	Threads        uint   `json:"threads"`
	ChapterThreads uint   `json:"chapter_threads"`
	MaxJobs        uint   `json:"max_jobs"`
	Timeout        uint   `json:"timeout"`
	RetryAttempts  uint   `json:"retry_attempts"`
	CacheMaxAge    string `json:"cache_max_age"` // duration string like "24h"
}

// handleSettingsAPI serves the runtime settings: GET returns the current
// values, POST validates and applies new ones.
func (s *Server) handleSettingsAPI(w http.ResponseWriter, r *http.Request) {
	if s.opts.Settings == nil {
		http.Error(w, "settings are not configured", http.StatusNotImplemented)
		return
	}

	switch r.Method {
	case http.MethodGet:
		writeJSON(w, http.StatusOK, s.opts.Settings.Values())
	case http.MethodPost:
		var form settingsForm
		body, err := io.ReadAll(io.LimitReader(r.Body, 1<<20))
		if err != nil {
			http.Error(w, "bad body", http.StatusBadRequest)
			return
		}
		if err := json.Unmarshal(body, &form); err != nil {
			http.Error(w, "bad json", http.StatusBadRequest)
			return
		}
		maxAge, err := time.ParseDuration(form.CacheMaxAge)
		if err != nil {
			http.Error(w, "invalid cache_max_age: "+err.Error(), http.StatusBadRequest)
			return
		}
		autoDownload := true
		if form.AutoDownload != nil {
			autoDownload = *form.AutoDownload
		}
		v := settings.Values{
			AuthToken:      settings.NormalizeToken(form.AuthToken),
			RefreshToken:   settings.NormalizeToken(form.RefreshToken),
			AutoDownload:   autoDownload,
			Threads:        form.Threads,
			ChapterThreads: form.ChapterThreads,
			MaxJobs:        form.MaxJobs,
			Timeout:        form.Timeout,
			RetryAttempts:  form.RetryAttempts,
			CacheMaxAge:    maxAge,
		}
		if err := s.opts.Settings.Set(r.Context(), v); err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		s.opts.Logger.WithFields(logrus.Fields{
			"threads": v.Threads, "max_jobs": v.MaxJobs,
		}).Info("settings updated")
		writeJSON(w, http.StatusOK, map[string]string{"status": "ok"})
	default:
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
	}
}

func (s *Server) handleMangaPage(w http.ResponseWriter, r *http.Request) {
	s.render(w, "manga.html", map[string]any{"AuthOn": s.opts.Password != ""})
}

// handleMangaPreview returns manga info with the chapter list for the
// manga page. Data is proxied through the server so the browser does not
// talk to the mangalib API directly (CORS).
func (s *Server) handleMangaPreview(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}

	rawURL := r.URL.Query().Get("url")
	if rawURL == "" {
		http.Error(w, "url is required", http.StatusBadRequest)
		return
	}

	// optional translation filter: downloaded status is per-team
	branchID, _ := strconv.ParseInt(r.URL.Query().Get("branch_id"), 10, 64)

	ctx, cancel := context.WithTimeout(r.Context(), 30*time.Second)
	defer cancel()

	retryAttempts, timeout, authToken := s.opts.PreviewOpts.RetryAttempts, s.opts.PreviewOpts.Timeout, s.opts.PreviewOpts.AuthToken
	if s.opts.Settings != nil {
		v := s.opts.Settings.Values()
		retryAttempts, timeout, authToken = v.RetryAttempts, v.Timeout, v.AuthToken
	}
	// a managed token takes precedence: it is refreshed automatically
	if s.opts.Tokens != nil {
		if tok, err := s.opts.Tokens.Token(r.Context()); err == nil && tok != "" {
			authToken = tok
		} else if err != nil {
			s.opts.Logger.WithError(err).Warn("mangalib token refresh failed, using stored token")
		}
	}
	client := api.NewClient(api.ClientOpts{
		Logger:        s.opts.Logger,
		RetryAttempts: retryAttempts,
		RetryDelay:    s.opts.PreviewOpts.RetryDelay,
		Timeout:       timeout,
		AuthToken:     authToken,
	})

	preview, err := mangalib.Preview(ctx, client, rawURL)
	if err != nil {
		// a missing manga or slug is a client error, not a gateway
		// failure; anything else (timeouts, API hiccups) stays 502
		code := http.StatusBadGateway
		msg := err.Error()
		if errors.Is(err, api.ErrMangaNotFound) || isSlugNotFound(err) {
			code = http.StatusNotFound
		}
		http.Error(w, msg, code)
		return
	}

	// mark chapters whose CBZ already exists on disk. The status is
	// per-translation: downloads of a translation live in a
	// "<manga>/<team>" subdirectory, and the team is taken from the
	// download history (the branch may be unset, meaning the default
	// translation), falling back to the requested branch name.
	if s.opts.PreviewOpts.DownloadsDir != "" {
		downloaded := s.downloadedChapterNames(preview)
		teamName := s.historyTeamName(downloaded.mangaDir, branchID, preview.Branches)
		teamDir := ""
		if teamName != "" {
			teamDir = sanitizeDirName(teamName)
		}
		// download history from finished jobs of the same manga: chapters
		// cleared by cache cleanup are marked too
		cleared := s.clearedChapterNames(downloaded.mangaDir, teamName)

		for i := range preview.Chapters {
			c := &preview.Chapters[i]
			name := api.ChapterFileName(api.Chapter{
				Volume: c.Volume,
				Number: c.Number,
				Name:   c.Name,
			})
			dir := filepath.Join(s.opts.PreviewOpts.DownloadsDir, downloaded.mangaDir, teamDir)
			if _, err := os.Stat(filepath.Join(dir, name+".cbz")); err == nil {
				c.Downloaded = true
			} else if cleared[name] {
				c.Cleared = true
			}
		}
	}

	writeJSON(w, http.StatusOK, preview)
}

// isSlugNotFound reports whether an error means the manga slug does not
// exist on mangalib: the API answers an unknown slug with an HTML page and
// a 404 status instead of JSON, which surfaces as a parse error.
func isSlugNotFound(err error) bool {
	var jsonErr *json.SyntaxError
	return errors.As(err, &jsonErr) || strings.Contains(err.Error(), "status code: 404")
}

// sanitizeDirName makes a team name safe for use as a directory name.
func sanitizeDirName(s string) string {
	var b strings.Builder
	for _, r := range s {
		switch r {
		case '/', '\\', ':', '*', '?', '"', '<', '>', '|':
			b.WriteRune('_')
		default:
			b.WriteRune(r)
		}
	}
	return strings.TrimSpace(b.String())
}

type downloadedInfo struct {
	mangaDir string
}

// clearedChapterNames returns the set of chapter file names that appear in
// the job history of the manga directory with status "cleared" (file was
// removed by cache cleanup). When team is not empty, only records of that
// translation are considered.
func (s *Server) clearedChapterNames(mangaDir, team string) map[string]bool {
	out := map[string]bool{}
	if mangaDir == "" {
		return out
	}
	for _, g := range s.groupJobs() {
		if sanitizeDirName(g.MangaName) != mangaDir {
			continue
		}
		for _, c := range g.Chapters {
			if c.Status != "cleared" {
				continue
			}
			if team != "" && c.Team != team {
				continue
			}
			out[c.Name] = true
		}
	}
	return out
}

// historyTeamName resolves the translation team used for the manga
// directory: the team recorded in the download history of the most recent
// job of this manga, falling back to the requested branch when there is no
// history yet. This keeps the preview status correct for the default
// translation (jobs created without an explicit branch) and for teams
// downloaded via an explicit branch.
func (s *Server) historyTeamName(mangaDir string, branchID int64, branches []mangalib.PreviewBranch) string {
	if mangaDir == "" {
		return ""
	}
	// the team of the requested branch, when one is given
	branchTeam := ""
	if branchID != 0 {
		for _, b := range branches {
			if b.BranchID == branchID {
				branchTeam = b.TeamName
				break
			}
		}
	}

	for _, g := range s.groupJobs() {
		if sanitizeDirName(g.MangaName) != mangaDir {
			continue
		}
		for _, c := range g.Chapters {
			if c.Team == "" {
				continue
			}
			// with a branch filter only that branch's team matches;
			// without one the first recorded team wins
			if branchTeam != "" && c.Team != branchTeam {
				continue
			}
			return c.Team
		}
	}
	if branchTeam != "" {
		return branchTeam
	}
	return ""
}

// downloadedChapterNames resolves the manga directory inside DownloadsDir
// for the previewed manga (best effort: matches by preview names).
func (s *Server) downloadedChapterNames(preview *mangalib.PreviewInfo) downloadedInfo {
	info := downloadedInfo{}

	entries, err := os.ReadDir(s.opts.PreviewOpts.DownloadsDir)
	if err != nil {
		return info
	}

	names := []string{}
	if preview.RusName != "" {
		names = append(names, preview.RusName)
	}
	if preview.Name != "" {
		names = append(names, preview.Name)
	}

	for _, e := range entries {
		if !e.IsDir() || e.Name() == "__cache" {
			continue
		}
		for _, n := range names {
			if e.Name() == n {
				info.mangaDir = e.Name()
				return info
			}
		}
	}

	return info
}

func (s *Server) render(w http.ResponseWriter, name string, data any) {
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	if err := s.tmpl.ExecuteTemplate(w, name, data); err != nil {
		s.opts.Logger.WithError(err).Error("render template")
	}
}

// --- jobs API ---

func (s *Server) handleJobs(w http.ResponseWriter, r *http.Request) {
	switch r.Method {
	case http.MethodGet:
		writeJSON(w, http.StatusOK, s.groupJobs())
	case http.MethodPost:
		s.handleAddJob(w, r)
	default:
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
	}
}

func (s *Server) handleAddJob(w http.ResponseWriter, r *http.Request) {
	var req struct {
		URL         string `json:"url"`
		FromChapter uint   `json:"from_chapter"`
		Count       uint   `json:"count"`
		BranchID    int64  `json:"branch_id"`
		Force       bool   `json:"force"`
	}

	body, err := io.ReadAll(io.LimitReader(r.Body, 1<<20))
	if err != nil {
		http.Error(w, "bad body", http.StatusBadRequest)
		return
	}
	if err := json.Unmarshal(body, &req); err != nil {
		http.Error(w, "bad json", http.StatusBadRequest)
		return
	}

	s.opts.Logger.WithFields(logrus.Fields{
		"url":    req.URL,
		"from":   req.FromChapter,
		"count":  req.Count,
		"branch": req.BranchID,
		"force":  req.Force,
	}).Info("adding job")

	job, err := s.store.Add(strings.TrimSpace(req.URL), req.FromChapter, req.Count, req.BranchID, req.Force)
	if err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}

	writeJSON(w, http.StatusAccepted, job)
}

func (s *Server) handleCancelJob(w http.ResponseWriter, r *http.Request) {
	id := r.URL.Query().Get("id")
	if err := s.store.Cancel(id); err != nil {
		if errors.Is(err, jobs.ErrNotFound) {
			http.Error(w, "not found", http.StatusNotFound)
			return
		}
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	writeJSON(w, http.StatusOK, map[string]string{"status": "canceled"})
}

func (s *Server) handleDeleteJob(w http.ResponseWriter, r *http.Request) {
	id := r.URL.Query().Get("id")
	if err := s.store.Delete(id); err != nil {
		if errors.Is(err, jobs.ErrNotFound) {
			http.Error(w, "not found", http.StatusNotFound)
			return
		}
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	writeJSON(w, http.StatusOK, map[string]string{"status": "deleted"})
}

// handleCacheCleanup removes finished jobs older than CacheMaxAge together
// with their CBZ files, so they can be downloaded again later.
func (s *Server) handleCacheCleanup(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}

	maxAge := s.opts.CacheMaxAge
	if s.opts.Settings != nil {
		maxAge = s.opts.Settings.Values().CacheMaxAge
	}
	if maxAge <= 0 {
		maxAge = 24 * time.Hour
	}
	cutoff := time.Now().UTC().Add(-maxAge)
	s.opts.Logger.WithField("cutoff", cutoff.Format(time.RFC3339)).Info("cache cleanup")

	// delete files first, then mark the chapters as cleared in history so
	// they remain listed and can be downloaded again
	cleared := 0
	for _, j := range s.store.JobsFinishedBefore(cutoff) {
		if s.opts.RemoveJob != nil {
			if err := s.opts.RemoveJob(j); err != nil {
				s.opts.Logger.WithError(err).WithField("job", j.ID).Warn("removing job files")
			}
		}
		cleared++
	}
	chapters := s.store.ClearFilesBefore(cutoff)

	s.opts.Logger.WithField("jobs", cleared).WithField("chapters", chapters).Info("cache cleanup")
	writeJSON(w, http.StatusOK, map[string]any{"status": "cleaned", "removed": cleared, "chapters": chapters})
}

// --- SSE progress ---

func (s *Server) handleEvents(w http.ResponseWriter, r *http.Request) {
	flusher, ok := w.(http.Flusher)
	if !ok {
		http.Error(w, "streaming unsupported", http.StatusInternalServerError)
		return
	}

	w.Header().Set("Content-Type", "text/event-stream")
	w.Header().Set("Cache-Control", "no-cache")
	w.Header().Set("Connection", "keep-alive")

	ch := make(chan []byte, 4)
	s.sseMu.Lock()
	s.sseChans[ch] = struct{}{}
	s.sseMu.Unlock()

	defer func() {
		s.sseMu.Lock()
		delete(s.sseChans, ch)
		s.sseMu.Unlock()
	}()

	ctx := r.Context()
	t := time.NewTicker(2 * time.Second)
	defer t.Stop()

	for {
		select {
		case <-ctx.Done():
			return
		case <-t.C:
			data, err := json.Marshal(s.groupJobs())
			if err != nil {
				continue
			}
			fmt.Fprintf(w, "data: %s\n\n", data)
			flusher.Flush()
		case data := <-ch:
			fmt.Fprintf(w, "data: %s\n\n", data)
			flusher.Flush()
		}
	}
}

// --- file downloads ---

func (s *Server) handleFiles(w http.ResponseWriter, r *http.Request) {
	rel := strings.TrimPrefix(r.URL.Path, "/files/")
	if rel == "" {
		http.NotFound(w, r)
		return
	}

	// prevent path traversal
	clean := filepath.Clean("/" + rel)
	full := filepath.Join(s.opts.DownloadsDir, clean)
	if !strings.HasPrefix(full, filepath.Clean(s.opts.DownloadsDir)+string(os.PathSeparator)) {
		http.Error(w, "forbidden", http.StatusForbidden)
		return
	}

	info, err := os.Stat(full)
	if err != nil || info.IsDir() {
		http.NotFound(w, r)
		return
	}

	// prefix the download name with the manga directory so files from
	// different manga do not collide in the browser's download folder
	base := filepath.Base(full)
	if rel, err := filepath.Rel(s.opts.DownloadsDir, full); err == nil {
		if parts := strings.SplitN(filepath.ToSlash(rel), "/", 2); len(parts) > 1 {
			base = parts[0] + " - " + base
		}
	}

	w.Header().Set("Content-Disposition", fmt.Sprintf("attachment; filename*=UTF-8''%s", url.PathEscape(base)))
	if ext := filepath.Ext(full); ext != "" {
		if types := mime.TypeByExtension(ext); types != "" {
			w.Header().Set("Content-Type", types)
		}
	}
	http.ServeFile(w, r, full)
}

// MangaGroup aggregates jobs of the same manga (by normalized URL) into
// a single list entry with a combined chapter history.
type MangaGroup struct {
	URL         string   `json:"url"`
	MangaName   string   `json:"manga_name"`
	Status      string   `json:"status"` // worst active status or last finished
	ActiveJobID string   `json:"active_job_id,omitempty"`
	Errors      []string `json:"errors,omitempty"`
	// JobError is the error of a failed job without chapter records (for
	// example a job interrupted by a server restart).
	JobError  string          `json:"job_error,omitempty"`
	CreatedAt time.Time       `json:"created_at"`
	UpdatedAt time.Time       `json:"updated_at"`
	Chapters  []ChapterRecord `json:"chapters"`
	// Teams lists the distinct translation teams present in the history,
	// so the UI can group chapter chips by team.
	Teams []string `json:"teams,omitempty"`
}

// ChapterRecord is one downloaded chapter in the manga history.
type ChapterRecord struct {
	Name string `json:"name"`
	// Team is the translation team the chapter belongs to; downloads of
	// the same chapter number from different teams are separate records.
	Team string `json:"team,omitempty"`
	// Status: done, failed, pending, running, cleared (file deleted by
	// cache cleanup, can be downloaded again).
	Status    string `json:"status"`
	Error     string `json:"error,omitempty"`
	Pages     int    `json:"pages"`
	PageDone  int    `json:"page_done"`
	File      string `json:"file,omitempty"`
	UpdatedAt string `json:"updated_at"`
	// Job is the ID of the job this record came from; empty for records
	// created before the field existed.
	Job string `json:"job,omitempty"`
}

// GroupJobs groups jobs by manga URL, newest state first.
func GroupJobs(list []*jobs.Job) []MangaGroup {
	type entry struct {
		group    MangaGroup
		chapters map[string]ChapterRecord
	}

	entries := map[string]*entry{}
	order := []string{}

	// the merge below lets later records overwrite earlier ones, so the
	// list must be processed oldest-first; Store.List returns newest-first
	sorted := make([]*jobs.Job, len(list))
	copy(sorted, list)
	sort.SliceStable(sorted, func(i, k int) bool {
		return sorted[i].Updated.Before(sorted[k].Updated)
	})

	for _, j := range sorted {
		key := normalizeURL(j.URL)

		e, ok := entries[key]
		if !ok {
			e = &entry{
				group: MangaGroup{
					URL:       j.URL,
					CreatedAt: j.CreatedAt,
				},
				chapters: map[string]ChapterRecord{},
			}
			entries[key] = e
			order = append(order, key)
		}

		if j.MangaName != "" {
			e.group.MangaName = j.MangaName
		}
		if j.Updated.After(e.group.UpdatedAt) {
			e.group.UpdatedAt = j.Updated
		}

		if j.Status == jobs.StatusRunning || j.Status == jobs.StatusPending {
			e.group.ActiveJobID = j.ID
		}
		// a job-level failure (for example "interrupted by server
		// restart") has no chapter records; remember it so the group
		// does not show as done
		if j.Status == jobs.StatusFailed && j.Error != "" {
			e.group.JobError = j.Error
		}

		for _, c := range j.Chapters {
			if c.Team != "" && !slices.Contains(e.group.Teams, c.Team) {
				e.group.Teams = append(e.group.Teams, c.Team)
			}
			// chapters may be stored under several names ("Ch 15" and
			// "Vol 1 - Ch 15" across jobs); merge by chapter number and
			// translation team, so the same chapter of a different team
			// is a separate record
			key := chapterMergeKey(c.Name, c.Team)

			rec := ChapterRecord{
				Name:      c.Name,
				Team:      c.Team,
				Status:    c.Status,
				Pages:     c.Pages,
				PageDone:  c.PageDone,
				File:      c.File,
				UpdatedAt: j.Updated.Format(time.RFC3339),
				Job:       c.Job,
			}

			prev, hadPrev := e.chapters[key]

			// the newest job wins, except an in-progress (pending/running)
			// record never overwrites a finished one
			if hadPrev && (prev.Status == "done" || prev.Status == "failed") &&
				(c.Status == "pending" || c.Status == "running") {
				continue
			}
			e.chapters[key] = rec

			// collect per-chapter errors only for the record that is
			// current for this chapter: a failed chapter contributes its
			// error, and a later successful record removes it
			if c.Status == "failed" {
				msg := c.Error
				if msg == "" {
					// older jobs did not store the chapter error; fall
					// back to the job-level message when it matches
					msg = j.Error
				}
				e.group.Errors = appendUnique(e.group.Errors, c.Name+": "+msg)
			} else if hadPrev && prev.Status == "failed" {
				e.group.Errors = removePrefix(e.group.Errors, prev.Name+": ")
			}
		}
	}

	out := make([]MangaGroup, 0, len(order))
	for _, key := range order {
		e := entries[key]

		chapters := make([]ChapterRecord, 0, len(e.chapters))
		for _, c := range e.chapters {
			chapters = append(chapters, c)
		}
		// sort by chapter number, then team, then name: the order must be
		// deterministic, otherwise the UI re-renders the list in a
		// different order on every update and interactive state (like the
		// expanded chapter list) appears to collapse on its own
		sort.Slice(chapters, func(i, j int) bool {
			if c := lessChapter(chapters[i].Name, chapters[j].Name); c {
				return true
			}
			if lessChapter(chapters[j].Name, chapters[i].Name) {
				return false
			}
			if chapters[i].Team != chapters[j].Team {
				return chapters[i].Team < chapters[j].Team
			}
			return chapters[i].Name < chapters[j].Name
		})
		e.group.Chapters = chapters

		switch {
		case e.group.ActiveJobID != "":
			e.group.Status = "running"
		case len(e.group.Errors) > 0 || e.group.JobError != "":
			// a failed chapter or job keeps the group in the failed state
			// so interrupted jobs stay visible after a restart
			e.group.Status = "failed"
		default:
			e.group.Status = "done"
		}

		out = append(out, e.group)
	}

	// newest activity first
	sort.Slice(out, func(i, j int) bool {
		return out[i].UpdatedAt.After(out[j].UpdatedAt)
	})

	return out
}

// chapterMergeKey maps a chapter name and translation team to the key used
// for deduplication in a manga group: chapter names may differ in format
// between jobs ("Ch 15", "Vol 1 - Ch 15"), but the chapter number is the
// same. The team is part of the key so the same chapter downloaded from a
// different translation stays a separate record. Names without a chapter
// number fall back to the normalized name itself.
func chapterMergeKey(name, team string) string {
	team = strings.ToLower(strings.TrimSpace(team))
	if m := chapterNumberRE.FindStringSubmatch(name); m != nil {
		return "ch:" + m[1] + "|" + team
	}
	return "name:" + strings.ToLower(strings.TrimSpace(name)) + "|" + team
}

// chapterNumberRE matches the chapter number in names like
// "Vol 1 - Ch 15" or "Ch 12.5".
var chapterNumberRE = regexp.MustCompile(`(?i)Ch\s+([0-9.]+)`)

// lessChapter orders chapter names by their chapter number ("Ch 2" before
// "Ch 11"). Names without a chapter number sort after numbered ones,
// alphabetically among themselves.
func lessChapter(a, b string) bool {
	am, bm := chapterNumberRE.FindStringSubmatch(a), chapterNumberRE.FindStringSubmatch(b)
	switch {
	case am != nil && bm != nil:
		af, bf := parseFloatOrZero(am[1]), parseFloatOrZero(bm[1])
		if af != bf {
			return af < bf
		}
		return a < b
	case am != nil:
		return true
	case bm != nil:
		return false
	default:
		return a < b
	}
}

// parseFloatOrZero parses a chapter number like "12.5", falling back to 0.
func parseFloatOrZero(s string) float64 {
	f, err := strconv.ParseFloat(s, 64)
	if err != nil {
		return 0
	}
	return f
}

// normalizeURL extracts the manga slug (last path segment) for grouping:
// scheme, host, locale and intermediate path segments are irrelevant.
func normalizeURL(raw string) string {
	u := strings.ToLower(strings.TrimSpace(raw))
	// strip query string and fragment
	if i := strings.IndexAny(u, "?#"); i >= 0 {
		u = u[:i]
	}
	// take everything after the host
	if i := strings.Index(u, "://"); i >= 0 {
		if j := strings.Index(u[i+3:], "/"); j >= 0 {
			u = u[i+3+j:]
		} else {
			u = ""
		}
	}
	// the slug is the last non-empty path segment
	segments := strings.Split(strings.Trim(u, "/"), "/")
	for i := len(segments) - 1; i >= 0; i-- {
		if segments[i] != "" {
			return segments[i]
		}
	}
	return ""
}

// GroupJobsWithFiles returns grouped jobs with CBZ file paths backfilled for
// records created before the File field existed.
func GroupJobsWithFiles(list []*jobs.Job, downloadsDir string) []MangaGroup {
	groups := GroupJobs(list)
	backfillChapterFiles(groups, downloadsDir)
	return groups
}

// groupJobs returns grouped jobs with CBZ file paths backfilled for records
// that were created before the File field existed.
func (s *Server) groupJobs() []MangaGroup {
	groups := GroupJobs(s.store.List())
	s.backfillChapterFiles(groups)
	return groups
}

// backfillChapterFiles sets the File field for done chapters that have no
// recorded file path (legacy history entries) when the CBZ file actually
// exists on disk in the manga directory.
func (s *Server) backfillChapterFiles(groups []MangaGroup) {
	backfillChapterFiles(groups, s.opts.DownloadsDir)
}

func backfillChapterFiles(groups []MangaGroup, downloadsDir string) {
	if downloadsDir == "" {
		return
	}
	for i := range groups {
		g := &groups[i]
		for j := range g.Chapters {
			c := &g.Chapters[j]
			if c.Status != "done" || c.File != "" {
				continue
			}
			rel := findChapterFile(downloadsDir, g.MangaName, c.Name)
			if rel != "" {
				c.File = rel
			}
		}
	}
}

// findChapterFile locates the CBZ file for a chapter inside the downloads
// directory and returns its path relative to DownloadsDir. It checks the
// manga directory root and one level of team subdirectories.
func findChapterFile(downloadsDir, mangaName, chapterName string) string {
	mangaDir := filepath.Join(downloadsDir, sanitizeDirName(mangaName))
	base := chapterName + ".cbz"

	if _, err := os.Stat(filepath.Join(mangaDir, base)); err == nil {
		return filepath.Join(sanitizeDirName(mangaName), base)
	}
	subdirs, err := os.ReadDir(mangaDir)
	if err != nil {
		return ""
	}
	for _, sub := range subdirs {
		if !sub.IsDir() {
			continue
		}
		if _, err := os.Stat(filepath.Join(mangaDir, sub.Name(), base)); err == nil {
			return filepath.Join(sanitizeDirName(mangaName), sub.Name(), base)
		}
	}
	return ""
}

// handleOAuthLogin starts the mangalib OAuth login: generates a PKCE pair,
// stores the verifier and redirects the browser to the authorize page.
func (s *Server) handleOAuthLogin(w http.ResponseWriter, r *http.Request) {
	if s.opts.Tokens == nil {
		http.Error(w, "oauth is not configured", http.StatusNotImplemented)
		return
	}

	stateBytes := make([]byte, 16)
	if _, err := rand.Read(stateBytes); err != nil {
		http.Error(w, "generating state: "+err.Error(), http.StatusInternalServerError)
		return
	}
	state := hex.EncodeToString(stateBytes)

	// the authorization code lands on mangalib first (their OAuth client
	// has a fixed redirect_uri); encode our callback URL into the state so
	// the code can be handed back to this service
	base := s.opts.BaseURL
	if base == "" {
		base = "http://" + r.Host
	}
	callbackURL := strings.TrimRight(base, "/") + "/auth/callback"

	url, err := s.opts.Tokens.AuthorizeURL(state, callbackURL)
	if err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}

	http.Redirect(w, r, url, http.StatusSeeOther)
}

// handleOAuthCallback completes the OAuth login: mangalib redirects here
// with the authorization code, the manager exchanges it for tokens.
func (s *Server) handleOAuthCallback(w http.ResponseWriter, r *http.Request) {
	if s.opts.Tokens == nil {
		http.Error(w, "oauth is not configured", http.StatusNotImplemented)
		return
	}

	q := r.URL.Query()
	if e := q.Get("error"); e != "" {
		http.Error(w, "mangalib login failed: "+e, http.StatusBadRequest)
		return
	}
	code := q.Get("code")
	if code == "" {
		http.Error(w, "missing code", http.StatusBadRequest)
		return
	}

	ctx, cancel := context.WithTimeout(r.Context(), 15*time.Second)
	defer cancel()

	if err := s.opts.Tokens.Callback(ctx, code, q.Get("state")); err != nil {
		http.Error(w, err.Error(), http.StatusBadGateway)
		return
	}

	// persist the new refresh token through the settings manager so it
	// survives restarts; the access token stays in memory only
	if s.opts.Settings != nil {
		v := s.opts.Settings.Values()
		v.AuthToken = s.opts.Tokens.AccessToken()
		v.RefreshToken = s.opts.Tokens.RefreshToken()
		if err := s.opts.Settings.Set(r.Context(), v); err != nil {
			s.opts.Logger.WithError(err).Warn("persisting oauth tokens")
		}
	}

	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	fmt.Fprint(w, "<html><body style='font-family:system-ui;background:#111;color:#eee;padding:2rem'><h2>Mangalib login complete</h2><p>You can close this window.</p></body></html>")
}

func writeJSON(w http.ResponseWriter, code int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(code)
	_ = json.NewEncoder(w).Encode(v)
}

// listFiles lists CBZ files for the files page.
func listFiles(dir string) []fileEntry {
	var out []fileEntry

	entries, err := os.ReadDir(dir)
	if err != nil {
		return out
	}

	for _, e := range entries {
		if e.IsDir() || !strings.HasSuffix(e.Name(), ".cbz") {
			continue
		}
		info, err := e.Info()
		if err != nil {
			continue
		}
		out = append(out, fileEntry{
			Name: e.Name(),
			Size: info.Size(),
			Mod:  info.ModTime().Format(time.RFC3339),
		})
	}

	return out
}

type fileEntry struct {
	Name string
	Size int64
	Mod  string
}

// appendUnique appends s to list unless it is already present.
func appendUnique(list []string, s string) []string {
	for _, v := range list {
		if v == s {
			return list
		}
	}
	return append(list, s)
}

// removePrefix removes all entries from list that start with prefix.
func removePrefix(list []string, prefix string) []string {
	out := list[:0]
	for _, v := range list {
		if !strings.HasPrefix(v, prefix) {
			out = append(out, v)
		}
	}
	return out
}
