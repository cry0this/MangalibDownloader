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
	"time"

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
	apiClient := api.NewClient(api.ClientOpts{
		Logger:        opts.Logger,
		RetryAttempts: opts.RetryAttempts,
		RetryDelay:    opts.RetryDelay,
		Timeout:       opts.Timeout,
		AuthToken:     opts.AuthToken,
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
	// keep translations of the same manga separate: when a specific
	// branch is requested, chapters go into a "<manga>/<team>" subdir
	if job.BranchID != 0 {
		if team, ok := branchTeamNames(branches)[job.BranchID]; ok {
			mangaDir = filepath.Join(mangaDir, sanitizeDirName(team))
		}
	}
	if err := os.MkdirAll(mangaDir, 0700); err != nil {
		return fmt.Errorf("failed to create manga directory: %w", err)
	}
	cacheDir := filepath.Join(opts.DownloadsDir, "__cache", mangaName)

	for i := range job.Chapters {
		if err := ctx.Err(); err != nil {
			return err
		}

		ch := &job.Chapters[i]
		ch.Status = "running"
		emit()

		if err := e.downloadChapter(ctx, manga, downloaderClient, cacheDir, mangaDir, opts.DownloadsDir, chapters[i+int(job.FromChapter)], branchID, ch, job.Force, emit); err != nil {
			ch.Status = "failed"
			ch.Error = err.Error()
			emit()
			return fmt.Errorf("chapter %q: %w", ch.Name, err)
		}

		ch.Status = "done"
		ch.Error = ""
		emit()
	}

	return nil
}

func (e *Executor) downloadChapter(ctx context.Context, manga *mangalib.Manga, dl *downloader.Downloader, cacheDir, mangaDir, downloadsDir string, c api.Chapter, branchID int64, ch *JobChapter, force bool, emit func()) error {
	cbzFileName := filepath.Join(mangaDir, fmt.Sprintf("%s.cbz", ch.Name))
	if !force {
		if _, err := os.Stat(cbzFileName); err == nil {
			// already downloaded; record the file path for the UI
			if rel, err := filepath.Rel(downloadsDir, cbzFileName); err == nil {
				ch.File = filepath.ToSlash(rel)
			}
			ch.Pages = -1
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

	pages, err := manga.GetChapterPagesURLs(ctx, c, branchID)
	if err != nil {
		return fmt.Errorf("failed to get chapter pages: %w", err)
	}

	ch.Pages = len(pages)
	emit()

	// poll the cache directory while downloading so the UI shows live
	// per-chapter progress; stops when Download returns
	stopPoll := startPagePoll(chapterCacheDir, ch, emit)
	defer stopPoll()

	if err := dl.Download(ctx, chapterCacheDir, pages); err != nil {
		return fmt.Errorf("failed to download chapter: %w", err)
	}

	// reflect final downloaded page count
	entries, _ := os.ReadDir(chapterCacheDir)
	ch.PageDone = len(entries)
	emit()

	if err := packToCBZ(chapterCacheDir, cbzFileName); err != nil {
		return fmt.Errorf("failed to pack to cbz: %w", err)
	}

	success = true

	// record the CBZ path relative to the downloads dir for the UI
	if rel, err := filepath.Rel(downloadsDir, cbzFileName); err == nil {
		ch.File = filepath.ToSlash(rel)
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

// startPagePoll counts files in the chapter cache directory and updates
// ch.PageDone periodically while the chapter downloads. It returns a
// function that stops the poller; call it via defer right after Download.
func startPagePoll(cacheDir string, ch *JobChapter, emit func()) func() {
	done := make(chan struct{})
	go func() {
		t := time.NewTicker(500 * time.Millisecond)
		defer t.Stop()
		for {
			select {
			case <-done:
				return
			case <-t.C:
				entries, err := os.ReadDir(cacheDir)
				if err != nil {
					continue
				}
				if len(entries) != ch.PageDone {
					ch.PageDone = len(entries)
					emit()
				}
			}
		}
	}()
	return func() { close(done) }
}
