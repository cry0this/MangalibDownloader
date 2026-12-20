package jobs

import (
	"archive/zip"
	"context"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"sync"

	"github.com/sirupsen/logrus"

	"github.com/cry0this/MangalibDownloader/internal/downloader"
	"github.com/cry0this/MangalibDownloader/internal/mangalib"
	"github.com/cry0this/MangalibDownloader/internal/mangalib/api"
)

// ExecutorOptions configures the download executor.
type ExecutorOptions struct {
	DownloadsDir  string
	Logger        logrus.FieldLogger
	RetryAttempts uint
	RetryDelay    uint
	Timeout       uint
	ThreadsLimit  uint
	AuthToken     string
	// TokenFn, when set, resolves the mangalib access token for the run
	// (refreshing it when needed); it takes precedence over AuthToken.
	TokenFn func(ctx context.Context) (string, error)
	// ChapterThreads limits how many chapters of one job download in
	// parallel; pages within a chapter are downloaded concurrently by
	// ThreadsLimit on top of that. 0 or 1 keeps chapters sequential.
	ChapterThreads int
	// MaxChapters limits how many chapters to download per job (0 = all
	// from FromChapter). Useful as a safety valve in the web UI.
	MaxChapters int
}

// Executor runs jobs using the existing mangalib/downloader stack.
type Executor struct {
	opts ExecutorOptions
	// optsFn, when set, overrides opts on every Run so runtime settings
	// changes apply to subsequently started jobs.
	optsFn func() ExecutorOptions
}

// NewExecutor creates an executor with fixed options.
func NewExecutor(opts ExecutorOptions) *Executor {
	return &Executor{opts: opts}
}

// NewExecutorFunc creates an executor that resolves its options on every
// Run, allowing runtime updates (e.g. from a settings page).
func NewExecutorFunc(fn func() ExecutorOptions) *Executor {
	return &Executor{optsFn: fn}
}

// options returns the options for the current run.
func (e *Executor) options() ExecutorOptions {
	if e.optsFn != nil {
		return e.optsFn()
	}
	return e.opts
}

// Run executes a single job, updating its progress in place.
// emit is called after progress changes so the web layer can refresh.
func (e *Executor) Run(ctx context.Context, job *Job, emit func()) error {
	opts := e.options()

	authToken := opts.AuthToken
	if opts.TokenFn != nil {
		if tok, err := opts.TokenFn(ctx); err == nil && tok != "" {
			authToken = tok
		} else if err != nil {
			opts.Logger.WithError(err).Warn("mangalib token refresh failed, using stored token")
		}
	}

	apiClient := api.NewClient(api.ClientOpts{
		Logger:        opts.Logger,
		RetryAttempts: opts.RetryAttempts,
		RetryDelay:    opts.RetryDelay,
		Timeout:       opts.Timeout,
		AuthToken:     authToken,
	})

	manga := mangalib.NewManga(mangalib.MangaOpts{
		Client: apiClient,
		Logger: opts.Logger,
	})

	if err := manga.Build(ctx, job.URL); err != nil {
		return fmt.Errorf("failed to get manga info: %w", err)
	}

	names, err := manga.GetNames()
	if err != nil {
		return err
	}
	mangaName := names[0]
	if mangaName == "" {
		mangaName = names[1]
	}

	branches, err := manga.GetBranches()
	if err != nil {
		return err
	}
	if len(branches) == 0 {
		return fmt.Errorf("no translations found")
	}

	// pick the translation: the job's BranchID when set, otherwise the
	// branch with the most chapters (CLI default behavior)
	branchIDs := make([]int64, 0, len(branches))
	for id := range branches {
		branchIDs = append(branchIDs, id)
	}

	var branchID int64
	if job.BranchID != 0 {
		if _, ok := branches[job.BranchID]; !ok {
			return fmt.Errorf("translation branch %d not found", job.BranchID)
		}
		branchID = job.BranchID
	} else {
		bestCount := -1
		for _, id := range branchIDs {
			chapters, err := manga.GetChaptersByBranchID(ctx, id)
			if err != nil {
				return fmt.Errorf("failed to get chapters: %w", err)
			}
			if len(chapters) > bestCount {
				bestCount = len(chapters)
				branchID = id
			}
		}
	}

	chapters, err := manga.GetChaptersByBranchID(ctx, branchID)
	if err != nil {
		return fmt.Errorf("failed to get chapters: %w", err)
	}
	if len(chapters) == 0 {
		return fmt.Errorf("no chapters found")
	}

	// the translation team whose chapters this job downloads; recorded on
	// every chapter so the history keeps the same chapter numbers of
	// different translations apart
	teamName := ""
	if job.BranchID != 0 {
		teamName = branchTeamNames(branches)[job.BranchID]
	} else if names, ok := branchTeamNames(branches)[branchID]; ok {
		teamName = names
	}

	job.MangaName = mangaName
	job.Chapters = make([]JobChapter, 0, len(chapters))
	for i, c := range chapters {
		if uint(i) < job.FromChapter {
			continue
		}
		if job.ChapterCount > 0 && uint(len(job.Chapters)) >= job.ChapterCount {
			break
		}
		job.Chapters = append(job.Chapters, JobChapter{
			Name:   api.ChapterFileName(c),
			Status: "pending",
			Job:    job.ID,
			Team:   teamName,
		})
	}
	emit()

	downloaderClient := downloader.NewDownloader(downloader.DownloaderOpts{
		Logger:        opts.Logger,
		RetryAttempts: opts.RetryAttempts,
		RetryDelay:    opts.RetryDelay,
		Timeout:       opts.Timeout,
		ThreadsLimit:  opts.ThreadsLimit,
	})

	mangaDir := filepath.Join(opts.DownloadsDir, mangaName)
	// keep translations of the same manga separate: chapters of a
	// translation go into a "<manga>/<team>" subdir
	if teamName != "" {
		mangaDir = filepath.Join(mangaDir, sanitizeDirName(teamName))
	}
	if err := os.MkdirAll(mangaDir, 0700); err != nil {
		return fmt.Errorf("failed to create manga directory: %w", err)
	}

	// fetch the page count of every chapter up front so the overall
	// progress bar shows the real total from the start; chapters already
	// on disk get Pages = -1 (skipped) and are excluded from the total
	e.prefetchPageCounts(ctx, job, manga, chapters, branchID, mangaDir, emit)
	cacheDir := filepath.Join(opts.DownloadsDir, "__cache", mangaName)

	return e.runChapters(ctx, job, manga, downloaderClient, cacheDir, mangaDir, opts.DownloadsDir, chapters, branchID, opts.ChapterThreads, emit)
}

// runChapters downloads the job's chapters, at most chapterThreads of them
// in parallel, updating each chapter record in place. On the first failure
// no new chapters are started and Run returns an error; chapters already
// running finish first.
func (e *Executor) runChapters(ctx context.Context, job *Job, manga *mangalib.Manga, dl *downloader.Downloader, cacheDir, mangaDir, downloadsDir string, chapters []api.Chapter, branchID int64, chapterThreads int, emit func()) error {
	threads := chapterThreads
	if threads < 1 {
		threads = 1
	}

	var (
		mu    sync.Mutex
		next  = 0
		fail  error
		wg    sync.WaitGroup
		guard = make(chan struct{}, threads)
	)

	worker := func() {
		defer wg.Done()
		for {
			mu.Lock()
			if fail != nil || next >= len(job.Chapters) {
				mu.Unlock()
				return
			}
			chIdx := next
			next++
			mu.Unlock()

			c := chapters[chIdx+int(job.FromChapter)]

			withJobChapters(job, func() { job.Chapters[chIdx].Status = "running" })
			emit()

			// the page-level guard throttles concurrent page downloads
			// across all chapter workers
			guard <- struct{}{}
			err := e.downloadChapter(ctx, job, chIdx, manga, dl, cacheDir, mangaDir, downloadsDir, c, branchID, job.Force, emit)
			<-guard

			mu.Lock()
			if err != nil && fail == nil {
				fail = err
			}
			mu.Unlock()

			withJobChapters(job, func() {
				if err != nil {
					job.Chapters[chIdx].Status = "failed"
					job.Chapters[chIdx].Error = err.Error()
				} else {
					job.Chapters[chIdx].Status = "done"
					job.Chapters[chIdx].Error = ""
				}
			})
			emit()

		}
	}

	for i := 0; i < threads; i++ {
		wg.Add(1)
		go worker()
	}

	wg.Wait()

	// report the first failure in chapter order
	for _, c := range job.Chapters {
		if c.Status == "failed" {
			return fmt.Errorf("chapter %q: %s", c.Name, c.Error)
		}
	}
	return nil
}

// downloadChapter downloads one chapter into its CBZ, updating the job's
// chapter record at idx in place. The record is guarded by progressMu
// because chapters of a job may download in parallel.

// prefetchPageCounts fills Pages/PagesKnown for every chapter of the job so
// the overall progress bar can show the real total page count immediately.
// Chapters whose CBZ already exists get Pages = -1 (they will be skipped,
// the UI excludes them from the total). Failures are logged and left
// unknown: downloadChapter fetches the count again when the chapter starts.
func (e *Executor) prefetchPageCounts(ctx context.Context, job *Job, manga *mangalib.Manga, chapters []api.Chapter, branchID int64, mangaDir string, emit func()) {
	var wg sync.WaitGroup

	for i := range job.Chapters {
		idx := i
		wg.Add(1)
		go func() {
			defer wg.Done()

			c := chapters[idx+int(job.FromChapter)]
			cbzFileName := filepath.Join(mangaDir, fmt.Sprintf("%s.cbz", job.Chapters[idx].Name))
			if _, err := os.Stat(cbzFileName); err == nil {
				progressMu.Lock()
				job.Chapters[idx].Pages = -1
				job.Chapters[idx].PagesKnown = true
				progressMu.Unlock()
				return
			}

			pages, err := manga.GetChapterPagesURLs(ctx, c, branchID)
			if err != nil {
				e.opts.Logger.WithError(err).WithField("chapter", job.Chapters[idx].Name).Warn("prefetch page count failed")
				return
			}

			progressMu.Lock()
			job.Chapters[idx].Pages = len(pages)
			job.Chapters[idx].PagesKnown = true
			progressMu.Unlock()
			emit()
		}()
	}

	wg.Wait()
}

func (e *Executor) downloadChapter(ctx context.Context, job *Job, idx int, manga *mangalib.Manga, dl *downloader.Downloader, cacheDir, mangaDir, downloadsDir string, c api.Chapter, branchID int64, force bool, emit func()) error {
	ch := job.Chapters[idx]
	cbzFileName := filepath.Join(mangaDir, fmt.Sprintf("%s.cbz", ch.Name))
	if !force {
		if _, err := os.Stat(cbzFileName); err == nil {
			// already downloaded; record the file path for the UI
			if rel, err := filepath.Rel(downloadsDir, cbzFileName); err == nil {
				progressMu.Lock()
				job.Chapters[idx].File = filepath.ToSlash(rel)
				job.Chapters[idx].Pages = -1
				progressMu.Unlock()
			}
			return nil
		}
	}

	chapterCacheDir := filepath.Join(cacheDir, ch.Name)
	if err := os.MkdirAll(chapterCacheDir, 0700); err != nil {
		return fmt.Errorf("failed to create cache directory: %w", err)
	}

	// clean up partial cache on any failure so a failed chapter leaves
	// no files on disk
	success := false
	defer func() {
		if !success {
			os.RemoveAll(chapterCacheDir)
		}
	}()

	// the page count is usually known from the prefetch; fetch it again
	// only when it is still unknown (prefetch failed)
	prefetched := false
	progressMu.Lock()
	if job.Chapters[idx].PagesKnown && job.Chapters[idx].Pages > 0 {
		prefetched = true
	}
	progressMu.Unlock()

	pages, err := manga.GetChapterPagesURLs(ctx, c, branchID)
	if err != nil {
		return fmt.Errorf("failed to get chapter pages: %w", err)
	}

	if !prefetched {
		progressMu.Lock()
		job.Chapters[idx].Pages = len(pages)
		job.Chapters[idx].PagesKnown = true
		progressMu.Unlock()
		emit()
	}

	// poll the cache directory while downloading so the UI shows live
	// per-chapter progress; stops when Download returns
	stopPoll := startPagePoll(job, idx, chapterCacheDir, emit)
	defer stopPoll()

	files, err := dl.Download(ctx, chapterCacheDir, pages)
	if err != nil {
		return fmt.Errorf("failed to download chapter: %w", err)
	}

	// never pack an incomplete chapter into the CBZ: a missing page file
	// would leave a permanently corrupt archive that looks downloaded
	if files < len(pages) {
		return fmt.Errorf("chapter is incomplete: %d of %d pages downloaded", files, len(pages))
	}

	if err := packToCBZ(chapterCacheDir, cbzFileName); err != nil {
		return fmt.Errorf("failed to pack to cbz: %w", err)
	}

	success = true

	// record the CBZ path relative to the downloads dir for the UI
	if rel, err := filepath.Rel(downloadsDir, cbzFileName); err == nil {
		progressMu.Lock()
		job.Chapters[idx].PageDone = files
		job.Chapters[idx].File = filepath.ToSlash(rel)
		progressMu.Unlock()
	}

	if err := os.RemoveAll(chapterCacheDir); err != nil {
		return fmt.Errorf("failed to remove chapter cache dir: %w", err)
	}

	return nil
}

func packToCBZ(directory, fileName string) error {
	zipFile, err := os.Create(fileName)
	if err != nil {
		return err
	}
	defer zipFile.Close()

	zipWriter := zip.NewWriter(zipFile)
	defer zipWriter.Close()

	err = filepath.WalkDir(directory, func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if d.IsDir() {
			return nil
		}

		info, err := d.Info()
		if err != nil {
			return err
		}

		rel, err := filepath.Rel(directory, p)
		if err != nil {
			return err
		}

		header, err := zip.FileInfoHeader(info)
		if err != nil {
			return err
		}
		header.Name = filepath.ToSlash(rel)
		header.Method = zip.Store

		writer, err := zipWriter.CreateHeader(header)
		if err != nil {
			return err
		}

		file, err := os.Open(p)
		if err != nil {
			return err
		}
		defer file.Close()

		_, err = io.Copy(writer, file)
		return err
	})
	if err != nil {
		return err
	}

	return zipWriter.Close()
}

// branchTeamNames maps branch IDs to translation team names.
func branchTeamNames(branches map[int64][]string) map[int64]string {
	out := make(map[int64]string, len(branches))
	for id, names := range branches {
		if len(names) > 0 {
			out[id] = names[0]
		}
	}
	return out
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
