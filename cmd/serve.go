package cmd

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"os"
	"os/signal"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"time"

	"github.com/redis/go-redis/v9"
	"github.com/spf13/cobra"

	"github.com/cry0this/MangalibDownloader/internal/jobs"
	"github.com/cry0this/MangalibDownloader/internal/logger"
	"github.com/cry0this/MangalibDownloader/internal/mangalib"
	"github.com/cry0this/MangalibDownloader/internal/settings"
	"github.com/cry0this/MangalibDownloader/internal/webserver"
)

const (
	defaultAddr           = ":8080"
	defaultDataDir        = "data"
	defaultJobsFile       = "jobs.json"
	defaultMaxJobs        = 2
	defaultServePages     = 5
	defaultChapterThreads = 2
)

var (
	flagAddr           string
	flagBaseURL        string
	flagDataDir        string
	flagPassword       string
	flagAuthToken      string
	flagServeThreads   uint
	flagChapterThreads uint
	flagMaxJobs        uint
	flagCacheMaxAge    time.Duration
	flagValkeyAddr     string
)

var serveCmd = &cobra.Command{
	Use:   "serve",
	Short: "Run the web admin server",
	Long:  `Run MangalibDownloader as a web service with a job queue and admin UI`,
	RunE:  runServe,
}

func init() {
	serveCmd.Flags().StringVar(&flagAddr, "addr", envOr("MD_ADDR", defaultAddr), "listen address (host:port)")
	serveCmd.Flags().StringVar(&flagBaseURL, "base-url", os.Getenv("MD_BASE_URL"), "externally reachable base URL of this service (for the OAuth callback; empty = request host)")
	serveCmd.Flags().StringVar(&flagDataDir, "data-dir", envOr("MD_DATA_DIR", defaultDataDir), "directory for downloads and job state")
	serveCmd.Flags().StringVar(&flagPassword, "password", os.Getenv("MD_PASSWORD"), "web UI password (empty disables auth)")
	serveCmd.Flags().StringVar(&flagAuthToken, "auth-token", os.Getenv("MD_AUTH_TOKEN"), "mangalib auth token")
	serveCmd.Flags().UintVar(&flagServeThreads, "threads", uintEnvOr("MD_THREADS", defaultServePages), "concurrent page downloads per chapter")
	serveCmd.Flags().UintVar(&flagChapterThreads, "chapter-threads", uintEnvOr("MD_CHAPTER_THREADS", defaultChapterThreads), "concurrent chapter downloads per job")
	serveCmd.Flags().UintVar(&flagMaxJobs, "max-jobs", uintEnvOr("MD_MAX_JOBS", defaultMaxJobs), "concurrent manga jobs")
	serveCmd.Flags().DurationVar(&flagCacheMaxAge, "cache-max-age", durationEnvOr("MD_CACHE_MAX_AGE", 24*time.Hour), "finished downloads older than this are removable via cache cleanup")
	serveCmd.Flags().BoolVar(&flagDebug, "debug", envBoolOr("MD_DEBUG", false), "enable debug logging")
	serveCmd.Flags().StringVar(&flagValkeyAddr, "valkey-addr", os.Getenv("MD_VALKEY_ADDR"), "valkey/redis address for tasks and settings storage (empty = JSON file fallback)")
	rootCmd.AddCommand(serveCmd)
}

func runServe(cmd *cobra.Command, args []string) error {
	if err := os.MkdirAll(flagDataDir, 0700); err != nil {
		return fmt.Errorf("creating data dir: %w", err)
	}

	logger, err := logger.NewConsoleLogger(flagDebug)
	if err != nil {
		return err
	}

	log := logger.WithField("namespace", namespace)
	log.Info("starting web server")

	downloadsDir := filepath.Join(flagDataDir, "downloads")
	if err := os.MkdirAll(downloadsDir, 0700); err != nil {
		return fmt.Errorf("creating downloads dir: %w", err)
	}

	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGINT, syscall.SIGTERM)
	defer stop()

	// settings store: valkey when an address is given, JSON file otherwise
	settingsStore, err := openSettingsStore(ctx, flagValkeyAddr, flagDataDir)
	if err != nil {
		return err
	}

	settingsMgr, err := settings.NewManager(ctx, settingsStore, settings.Values{
		AuthToken:      flagAuthToken,
		Threads:        flagServeThreads,
		ChapterThreads: flagChapterThreads,
		MaxJobs:        flagMaxJobs,
		Timeout:        flagTimeout,
		RetryAttempts:  flagRetryAttempts,
		CacheMaxAge:    flagCacheMaxAge,
	})
	if err != nil {
		return err
	}
	// token manager keeps the mangalib access token fresh: it refreshes
	// from the refresh token automatically. The initial access token comes
	// from the settings (a manually pasted value), so restricted manga work
	// immediately after pasting without waiting for a refresh.
	tokens := mangalib.NewTokenManager(log, settingsMgr.Values().RefreshToken)
	if initial := settingsMgr.Values().AuthToken; initial != "" {
		tokens.SetAccessToken(initial)
	}
	// persist rotated refresh tokens back to settings so they survive
	// restarts and stay valid (the token is single-use)
	tokens.SetOnRefresh(func(rt string) {
		v := settingsMgr.Values()
		if v.RefreshToken == rt {
			return
		}
		v.RefreshToken = rt
		if err := settingsMgr.Set(context.Background(), v); err != nil {
			log.WithError(err).Warn("persisting rotated refresh token")
		}
	})
	settingsMgr.OnChange(func(v settings.Values) {
		if v.RefreshToken != tokens.RefreshToken() {
			tokens.SetRefreshToken(v.RefreshToken)
		}
		// keep the cached access token in sync with manual edits
		if v.AuthToken != "" && v.AuthToken != tokens.AccessToken() {
			tokens.SetAccessToken(v.AuthToken)
		}
	})

	// executor reads its options through the settings manager so runtime
	// changes on the settings page apply immediately
	executor := jobs.NewExecutorFunc(func() jobs.ExecutorOptions {
		v := settingsMgr.Values()
		return jobs.ExecutorOptions{
			DownloadsDir:   downloadsDir,
			Logger:         log,
			RetryAttempts:  v.RetryAttempts,
			RetryDelay:     flagRetryDelay,
			Timeout:        v.Timeout,
			ThreadsLimit:   v.Threads,
			ChapterThreads: int(v.ChapterThreads),
			AuthToken:      v.AuthToken,
			TokenFn:        tokens.Token,
		}
	})

	// job store: valkey when configured (no JSON writes), file otherwise
	jobStoreOpts := jobs.StoreOpts{Run: executor.Run}
	if valkeyBacked {
		jobStoreOpts.Load = func() ([]*jobs.Job, error) { return valkeyLoad(ctx) }
		jobStoreOpts.Persist = func(list []*jobs.Job) error { return valkeySave(ctx, list) }
	} else {
		jobsFile := filepath.Join(flagDataDir, defaultJobsFile)
		jobStoreOpts.Load = func() ([]*jobs.Job, error) {
			data, err := os.ReadFile(jobsFile)
			if errors.Is(err, os.ErrNotExist) {
				return nil, nil
			}
			if err != nil {
				return nil, err
			}
			var list []*jobs.Job
			if err := json.Unmarshal(data, &list); err != nil {
				return nil, err
			}
			return list, nil
		}
		jobStoreOpts.Persist = func(list []*jobs.Job) error {
			data, err := json.MarshalIndent(list, "", "  ")
			if err != nil {
				return err
			}
			tmp := jobsFile + ".tmp"
			if err := os.WriteFile(tmp, data, 0600); err != nil {
				return err
			}
			return os.Rename(tmp, jobsFile)
		}
	}

	jobStoreOpts.MaxConc = int(settingsMgr.Values().MaxJobs)
	store, err := jobs.NewStore(jobStoreOpts)
	if err != nil {
		return err
	}
	// runtime max-jobs changes go through the store
	settingsMgr.OnChange(func(v settings.Values) {
		store.SetMaxConc(int(v.MaxJobs))
	})

	// jobs run under a detached context: SIGINT/SIGTERM must not cancel
	// them mid-download (a canceled chapter would leave a partial cache
	// dir and corrupt the next resume). Shutdown waits for them to finish.
	jobsCtx, stopJobs := context.WithCancel(context.Background())
	defer stopJobs()

	schedulerDone := make(chan struct{})
	go func() {
		defer close(schedulerDone)
		store.Schedule(jobsCtx)
	}()

	srv, err := webserver.NewServer(webserver.Options{
		Addr:         flagAddr,
		BaseURL:      flagBaseURL,
		DownloadsDir: downloadsDir,
		Password:     flagPassword,
		Logger:       log,
		RemoveJob: func(job *jobs.Job) error {
			return removeJobFiles(downloadsDir, job)
		},
		// settings are read live so edits on the settings page apply at once
		Settings: settingsMgr,
		Tokens:   tokens,
		PreviewOpts: webserver.PreviewOptions{
			RetryDelay:   flagRetryDelay,
			DownloadsDir: downloadsDir,
		},
	}, store)
	if err != nil {
		return err
	}

	httpServer := &http.Server{
		Addr:              flagAddr,
		Handler:           srv.Handler(),
		ReadHeaderTimeout: 10 * time.Second,
	}

	errCh := make(chan error, 1)
	go func() {
		log.WithField("addr", flagAddr).Info("listening")
		errCh <- httpServer.ListenAndServe()
	}()

	select {
	case <-ctx.Done():
		log.Info("shutting down")

		// stop accepting new HTTP connections and wait for in-flight ones
		shutdownCtx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		if err := httpServer.Shutdown(shutdownCtx); err != nil {
			log.WithError(err).Warn("http shutdown")
		}

		// stop queueing new jobs; running ones keep their detached
		// context so a shutdown never corrupts an in-progress download
		stopJobs()

		// wait for running jobs to finish, then exit promptly instead of
		// waiting for the supervisor timeout (e.g. docker stop -t)
		log.Info("waiting for running jobs to finish")
		<-schedulerDone
		log.Info("shutdown complete")
		return nil
	case err := <-errCh:
		if errors.Is(err, http.ErrServerClosed) {
			return nil
		}
		return err
	}
}

// valkeyBacked is true when the valkey address is configured; the job
// store then persists to valkey instead of the JSON file.
var valkeyBacked bool

var (
	valkeyClient  *redis.Client
	valkeyJobsKey = "mangalibdownloader:jobs"
)

// openSettingsStore builds the settings store: valkey when addr is set,
// a JSON file inside dataDir otherwise.
func openSettingsStore(ctx context.Context, addr, dataDir string) (settings.Store, error) {
	if addr == "" {
		return settings.NewFileStore(filepath.Join(dataDir, "settings.json")), nil
	}

	client := redis.NewClient(&redis.Options{Addr: addr})
	pingCtx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	if err := client.Ping(pingCtx).Err(); err != nil {
		return nil, fmt.Errorf("connecting to valkey at %s: %w", addr, err)
	}
	valkeyClient = client
	valkeyBacked = true
	return settings.NewRedisStore(client), nil
}

// valkeyLoad reads the job list from valkey.
func valkeyLoad(ctx context.Context) ([]*jobs.Job, error) {
	data, err := valkeyClient.Get(ctx, valkeyJobsKey).Bytes()
	if err != nil {
		if err == redis.Nil {
			return nil, nil
		}
		return nil, err
	}
	var list []*jobs.Job
	if err := json.Unmarshal(data, &list); err != nil {
		return nil, err
	}
	return list, nil
}

// valkeySave writes the job list to valkey.
func valkeySave(ctx context.Context, list []*jobs.Job) error {
	data, err := json.Marshal(list)
	if err != nil {
		return err
	}
	return valkeyClient.Set(ctx, valkeyJobsKey, data, 0).Err()
}

// removeJobFiles deletes the CBZ files of a finished job from the downloads
// directory so the chapters can be downloaded again.
func removeJobFiles(downloadsDir string, job *jobs.Job) error {
	for _, ch := range job.Chapters {
		if ch.File == "" {
			continue
		}
		full := filepath.Join(downloadsDir, filepath.FromSlash(ch.File))
		// never touch anything outside the downloads directory
		if !strings.HasPrefix(full, filepath.Clean(downloadsDir)+string(os.PathSeparator)) {
			continue
		}
		if err := os.Remove(full); err != nil && !errors.Is(err, os.ErrNotExist) {
			return fmt.Errorf("removing %s: %w", ch.File, err)
		}
	}
	return nil
}

func envOr(key, def string) string {
	if v := os.Getenv(key); v != "" {
		return v
	}
	return def
}

// envBoolOr parses a boolean from the environment ("1", "true", "yes",
// "on", case-insensitive), falling back to def.
func envBoolOr(key string, def bool) bool {
	if v := os.Getenv(key); v != "" {
		if b, err := strconv.ParseBool(v); err == nil {
			return b
		}
	}
	return def
}

// durationEnvOr parses a Go duration string (e.g. "24h", "90m", "30s")
// from the environment, falling back to def.
func durationEnvOr(key string, def time.Duration) time.Duration {
	if v := os.Getenv(key); v != "" {
		if d, err := time.ParseDuration(v); err == nil {
			return d
		}
	}
	return def
}

func uintEnvOr(key string, def uint) uint {
	if v := os.Getenv(key); v != "" {
		var n uint
		if _, err := fmt.Sscanf(v, "%d", &n); err == nil {
			return n
		}
	}
	return def
}
