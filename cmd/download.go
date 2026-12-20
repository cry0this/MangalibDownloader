package cmd

import (
	"archive/zip"
	"bufio"
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"log"
	"os"
	"os/signal"
	"path/filepath"
	"slices"
	"strings"
	"syscall"

	"github.com/sirupsen/logrus"
	"github.com/spf13/cobra"

	"github.com/cry0this/MangalibDownloader/internal/console"
	"github.com/cry0this/MangalibDownloader/internal/downloader"
	"github.com/cry0this/MangalibDownloader/internal/logger"
	"github.com/cry0this/MangalibDownloader/internal/mangalib"
	"github.com/cry0this/MangalibDownloader/internal/mangalib/api"
)

const (
	defaultRetryAttempts = 10
	defaultRetryDelay    = 1000
	defaultTimeout       = 5
	defaultThreads       = 2
	defaultDownloadsDir  = "downloads"
	defaultTokenFile     = "auth-token.txt"
	defaultLogFile       = "mangalib-downloader.log"

	namespace = "main"
)

var (
	flagDebug         bool
	flagRetryAttempts uint
	flagRetryDelay    uint
	flagTimeout       uint
	flagThreads       uint
	flagDownloadsDir  string
	flagTokenFile     string
	flagLogFile       string
)

var downloadCmd = &cobra.Command{
	Use:   "download [url]",
	Short: "Download manga from mangalib.me",
	Long:  `Download manga from mangalib.me`,
	Args:  cobra.RangeArgs(1, 1),
	RunE:  runDownload,
}

func init() {
	downloadCmd.Flags().BoolVar(&flagDebug, "debug", false, "print debug info")
	downloadCmd.Flags().UintVarP(&flagRetryAttempts, "retry-attempts", "a", defaultRetryAttempts, "retry attempts")
	downloadCmd.Flags().UintVarP(&flagRetryDelay, "retry-delay", "d", defaultRetryDelay, "retry delay in milliseconds")
	downloadCmd.Flags().UintVarP(&flagTimeout, "timeout", "t", defaultTimeout, "timeout for http requests in seconds")
	downloadCmd.Flags().UintVarP(&flagThreads, "threads", "c", defaultThreads, "concurrent threads count for downloading")
	downloadCmd.Flags().StringVarP(&flagDownloadsDir, "downloads-dir", "p", defaultDownloadsDir, "path to downloads directory")
	downloadCmd.Flags().StringVarP(&flagTokenFile, "auth-token-file", "f", defaultTokenFile, "path to auth token file")
	downloadCmd.Flags().StringVarP(&flagLogFile, "log-file", "l", defaultLogFile, "path to log file")
}

func runDownload(cmd *cobra.Command, args []string) error {
	log.SetOutput(io.Discard)

	flagURL := args[0]

	logFile, err := logger.NewLogger(flagDebug, flagLogFile)
	if err != nil {
		return err
	}

	fmt.Printf("Writing log to: %s\n", flagLogFile)

	log := logFile.WithField("namespace", namespace)
	log.Info("starting Mangalib Downloader")

	// cancel all work on Ctrl+C / SIGTERM
	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGINT, syscall.SIGTERM)
	defer stop()

	log.Debug("trying to read auth token file")
	authToken, err := readAuthToken(flagTokenFile)
	if err != nil {
		log.WithError(err).Debug("failed to read auth token file")
	}

	log.Debug("building api client...")
	apiClient := api.NewClient(api.ClientOpts{
		Logger:        log,
		RetryAttempts: flagRetryAttempts,
		RetryDelay:    flagRetryDelay,
		Timeout:       flagTimeout,
		AuthToken:     authToken,
	})

	log.Debug("building manga fetcher...")
	manga := mangalib.NewManga(mangalib.MangaOpts{
		Client: apiClient,
		Logger: log,
	})

	if err := manga.Build(ctx, flagURL); err != nil {
		return fmt.Errorf("failed to get manga info: %w", err)
	}

	branches, err := manga.GetBranches()
	if err != nil {
		return err
	}
	if len(branches) == 0 {
		log.Error("no translations found")
		return errors.New("no translations found")
	}

	branchIDs := make([]int64, 0, len(branches))
	for id := range branches {
		branchIDs = append(branchIDs, id)
	}
	slices.Sort(branchIDs)

	chaptersByBranchID, err := getChaptersByBranchID(ctx, manga, branchIDs, log)
	if err != nil {
		return err
	}

	chaptersLenByBranchID := make(map[int64]int64, len(chaptersByBranchID))
	for id, chapters := range chaptersByBranchID {
		chaptersLenByBranchID[id] = int64(len(chapters))
	}

	names, err := manga.GetNames()
	if err != nil {
		return err
	}

	mangaName := names[0]
	if mangaName == "" {
		mangaName = names[1]
	}

	console.RenderMangaTable(flagURL, strings.Join(names, " / "))
	console.RenderTranslationsTable(branchIDs, branches, chaptersLenByBranchID)

	branchID, err := selectBranch(branchIDs, branches, chaptersLenByBranchID, log)
	if err != nil {
		return err
	}

	chapters := chaptersByBranchID[branchID]
	console.RenderChaptersTable(chapters)

	downloadFrom, err := selectDownloadFrom(chapters, log)
	if err != nil {
		return err
	}

	downloaderClient := downloader.NewDownloader(downloader.DownloaderOpts{
		Logger:        log,
		RetryAttempts: flagRetryAttempts,
		RetryDelay:    flagRetryDelay,
		Timeout:       flagTimeout,
		ThreadsLimit:  flagThreads,
		ShowProgress:  true,
	})

	mangaDir := filepath.Join(flagDownloadsDir, mangaName)
	if err := os.MkdirAll(mangaDir, 0700); err != nil {
		return fmt.Errorf("failed to create manga directory: %w", err)
	}

	cacheDir := filepath.Join(flagDownloadsDir, "__cache", mangaName)

	for i, c := range chapters {
		if i < int(downloadFrom) {
			continue
		}

		if err := downloadChapter(ctx, manga, downloaderClient, cacheDir, mangaDir, c, branchID, log); err != nil {
			return err
		}
	}

	log.Info("exit")
	fmt.Println("Done")

	return nil
}

func getChaptersByBranchID(ctx context.Context, manga *mangalib.Manga, branchIDs []int64, log logrus.FieldLogger) (map[int64][]api.Chapter, error) {
	chaptersByBranchID := make(map[int64][]api.Chapter, len(branchIDs))

	for _, id := range branchIDs {
		chapters, err := manga.GetChaptersByBranchID(ctx, id)
		if err != nil {
			return nil, fmt.Errorf("failed to get chapters: %w", err)
		}

		if len(chapters) == 0 {
			log.WithField("branchID", id).Error("no chapters found")
			return nil, fmt.Errorf("no chapters found for branch %d", id)
		}

		chaptersByBranchID[id] = chapters
	}

	return chaptersByBranchID, nil
}

// defaultBranchID returns the branch with the most chapters.
func defaultBranchID(branchIDs []int64, chaptersLen map[int64]int64) int64 {
	best := branchIDs[0]
	for _, id := range branchIDs {
		if chaptersLen[id] > chaptersLen[best] {
			best = id
		}
	}
	return best
}

func selectBranch(branchIDs []int64, branches map[int64][]string, chaptersLen map[int64]int64, log logrus.FieldLogger) (int64, error) {
	def := defaultBranchID(branchIDs, chaptersLen)

	var branchID int64
	for {
		err := console.SelectWithDefaultValue(&branchID, "Select translation ID", def)
		if err != nil {
			log.WithError(err).Error("failed to get ID")
			if !console.Confirm("Failed to get ID. Retry?", true) {
				log.Info("exit")
				return 0, errors.New("failed to get translation ID")
			}
			continue
		}

		if _, ok := branches[branchID]; !ok {
			log.Error("invalid ID")
			if !console.Confirm("Invalid ID. Retry?", true) {
				log.Info("exit")
				return 0, errors.New("invalid translation ID")
			}
			continue
		}

		return branchID, nil
	}
}

func selectDownloadFrom(chapters []api.Chapter, log logrus.FieldLogger) (uint, error) {
	var downloadFrom uint
	for {
		err := console.SelectWithDefaultValue(&downloadFrom, "Which chapter download from?", 0)
		if err != nil {
			log.WithError(err).Error("failed to select chapter")
			if !console.Confirm("Failed to select chapter. Retry?", true) {
				log.Info("exit")
				return 0, errors.New("failed to select chapter")
			}
			continue
		}

		if int(downloadFrom) >= len(chapters) {
			log.WithField("chapter", downloadFrom).Error("chapter not found")
			if !console.Confirm("Chapter not found. Retry?", true) {
				log.Info("exit")
				return 0, errors.New("chapter not found")
			}
			continue
		}

		return downloadFrom, nil
	}
}

func downloadChapter(ctx context.Context, manga *mangalib.Manga, downloaderClient *downloader.Downloader, cacheDir, mangaDir string, c api.Chapter, branchID int64, log logrus.FieldLogger) error {
	chapterName := api.ChapterFileName(c)

	cbzFileName := filepath.Join(mangaDir, fmt.Sprintf("%s.cbz", chapterName))
	if _, err := os.Stat(cbzFileName); err == nil {
		log.WithField("file", cbzFileName).Info("chapter already exists, skipping")
		fmt.Printf("Already downloaded: %s\n", chapterName)
		return nil
	}

	chapterCacheDir := filepath.Join(cacheDir, chapterName)
	if err := os.MkdirAll(chapterCacheDir, 0700); err != nil {
		return fmt.Errorf("failed to create cache directory: %w", err)
	}

	pages, err := manga.GetChapterPagesURLs(ctx, c, branchID)
	if err != nil {
		return fmt.Errorf("failed to get chapter pages: %w", err)
	}

	fmt.Printf("Downloading: %s\n", chapterName)
	files, err := downloaderClient.Download(ctx, chapterCacheDir, pages)
	if err != nil {
		return fmt.Errorf("failed to download chapter: %w", err)
	}

	// refuse to pack a chapter with missing pages into the CBZ, otherwise
	// the archive would look complete but skip already downloaded pages
	if files < len(pages) {
		return fmt.Errorf("chapter is incomplete: %d of %d pages downloaded", files, len(pages))
	}

	if err := packToCBZ(chapterCacheDir, cbzFileName); err != nil {
		return fmt.Errorf("failed to pack to cbz: %w", err)
	}

	log.WithField("file", cbzFileName).Info("chapter downloaded")

	if err := os.RemoveAll(chapterCacheDir); err != nil {
		return fmt.Errorf("failed to remove chapter cache dir: %w", err)
	}

	return nil
}

func readAuthToken(fileName string) (string, error) {
	file, err := os.Open(fileName)
	if err != nil {
		return "", err
	}
	defer file.Close()

	scanner := bufio.NewScanner(file)
	if !scanner.Scan() {
		if err := scanner.Err(); err != nil {
			return "", err
		}
		return "", nil
	}

	return strings.TrimSpace(scanner.Text()), nil
}

func packToCBZ(directory, fileName string) error {
	zipFile, err := os.Create(fileName)
	if err != nil {
		return err
	}
	defer zipFile.Close()

	zipWriter := zip.NewWriter(zipFile)
	// close the writer explicitly so zip errors are not lost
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
