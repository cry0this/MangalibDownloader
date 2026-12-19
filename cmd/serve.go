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

	"github.com/spf13/cobra"

	"github.com/cry0this/MangalibDownloader/internal/jobs"
	"github.com/cry0this/MangalibDownloader/internal/logger"
	"github.com/cry0this/MangalibDownloader/internal/webserver"
)

const (
	defaultAddr       = ":8080"
	defaultDataDir    = "data"
	defaultJobsFile   = "jobs.json"
	defaultMaxJobs    = 2
	defaultServePages = 4
)

var (
	flagAddr         string
	flagDataDir      string
	flagPassword     string
	flagAuthToken    string
	flagServeThreads uint
	flagMaxJobs      uint
	flagCacheMaxAge  time.Duration
)

var serveCmd = &cobra.Command{
	Use:   "serve",
	Short: "Run the web admin server",
	Long:  `Run MangalibDownloader as a web service with a job queue and admin UI`,
	RunE:  runServe,
}

func init() {
	serveCmd.Flags().StringVar(&flagAddr, "addr", envOr("MD_ADDR", defaultAddr), "listen address (host:port)")
	serveCmd.Flags().StringVar(&flagDataDir, "data-dir", envOr("MD_DATA_DIR", defaultDataDir), "directory for downloads and job state")
	serveCmd.Flags().StringVar(&flagPassword, "password", os.Getenv("MD_PASSWORD"), "web UI password (empty disables auth)")
	serveCmd.Flags().StringVar(&flagAuthToken, "auth-token", os.Getenv("MD_AUTH_TOKEN"), "mangalib auth token")
	serveCmd.Flags().UintVar(&flagServeThreads, "threads", uintEnvOr("MD_THREADS", defaultServePages), "concurrent page downloads per chapter")
	serveCmd.Flags().UintVar(&flagMaxJobs, "max-jobs", uintEnvOr("MD_MAX_JOBS", defaultMaxJobs), "concurrent manga jobs")
	serveCmd.Flags().DurationVar(&flagCacheMaxAge, "cache-max-age", durationEnvOr("MD_CACHE_MAX_AGE", 24*time.Hour), "finished downloads older than this are removable via cache cleanup")
	serveCmd.Flags().BoolVar(&flagDebug, "debug", envBoolOr("MD_DEBUG", false), "enable debug logging")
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

	executor := jobs.NewExecutor(jobs.ExecutorOptions{
		DownloadsDir:  downloadsDir,
		Logger:        log,
		RetryAttempts: flagRetryAttempts,
		RetryDelay:    flagRetryDelay,
		Timeout:       flagTimeout,
		ThreadsLimit:  flagServeThreads,
		AuthToken:     flagAuthToken,
	})

	jobsFile := filepath.Join(flagDataDir, defaultJobsFile)
	store, err := jobs.NewStore(jobs.StoreOpts{
		Load: func() ([]*jobs.Job, error) {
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
		},
		Persist: func(list []*jobs.Job) error {
			data, err := json.MarshalIndent(list, "", "  ")
			if err != nil {
				return err
			}
			tmp := jobsFile + ".tmp"
			if err := os.WriteFile(tmp, data, 0600); err != nil {
				return err
			}
			return os.Rename(tmp, jobsFile)
		},
		Run:     executor.Run,
		MaxConc: int(flagMaxJobs),
	})
	if err != nil {
		return err
	}

	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGINT, syscall.SIGTERM)
	defer stop()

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
		DownloadsDir: downloadsDir,
		Password:     flagPassword,
		Logger:       log,
		RemoveJob: func(job *jobs.Job) error {
			return removeJobFiles(downloadsDir, job)
		},
		CacheMaxAge: flagCacheMaxAge,
		PreviewOpts: webserver.PreviewOptions{
			RetryAttempts: flagRetryAttempts,
			RetryDelay:    flagRetryDelay,
			Timeout:       flagTimeout,
			AuthToken:     flagAuthToken,
			DownloadsDir:  downloadsDir,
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
