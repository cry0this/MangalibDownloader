package cmd

import (
	"archive/zip"
	"bufio"
	"context"
	"fmt"
	"io"
	"log"
	"os"
	"path"
	"path/filepath"
	"sort"
	"strings"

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

var rootCmd = &cobra.Command{
	Use:   "MangalibDownloader [url]",
	Short: "Download manga from mangalib.me",
	Long:  `Download manga from mangalib.me`,
	RunE:  run,
}

func Execute() {
	err := rootCmd.Execute()
	if err != nil {
		os.Exit(1)
	}
}

func init() {
	rootCmd.PersistentFlags().BoolVar(&flagDebug, "debug", false, "print debug info")
	rootCmd.PersistentFlags().UintVarP(&flagRetryAttempts, "retry-attempts", "a", defaultRetryAttempts, "retry attempts")
	rootCmd.PersistentFlags().UintVarP(&flagRetryDelay, "retry-delay", "d", defaultRetryDelay, "retry delay in milliseconds")
	rootCmd.PersistentFlags().UintVarP(&flagTimeout, "timeout", "t", defaultTimeout, "timeout for http requests in seconds")
	rootCmd.PersistentFlags().UintVarP(&flagThreads, "threads", "c", defaultThreads, "concurrent threads count for downloading")
	rootCmd.PersistentFlags().StringVarP(&flagDownloadsDir, "downloads-dir", "p", defaultDownloadsDir, "path to downloads directory")
	rootCmd.PersistentFlags().StringVarP(&flagTokenFile, "auth-token-file", "f", defaultTokenFile, "path to auth token file")
	rootCmd.PersistentFlags().StringVarP(&flagLogFile, "log-file", "l", defaultLogFile, "path to log file")
}

func validateArgs(args []string) error {
	if len(args) == 0 {
		return fmt.Errorf("url is required")
	}

	if len(args) > 1 {
		return fmt.Errorf("too many positional arguments")
	}

	return nil
}

func run(cmd *cobra.Command, args []string) error {
	if err := validateArgs(args); err != nil {
		return err
	}

	log.SetOutput(io.Discard)

	flagURL := args[0]

	logger, err := logger.NewLogger(flagDebug, flagLogFile)
	if err != nil {
		return err
	}

	fmt.Printf("Writing log to: %s\n", flagLogFile)

	log := logger.WithField("namespace", namespace)
	log.Info("starting Mangalib Downloader")

	log.Debug("trying to read auth token file")
	authToken, err := readAuthToken(flagTokenFile)
	if err != nil {
		log.WithError(err).Debug("failed to read auth token file")
	}

	log.Debug("building api client...")
	apiClient := api.NewClient(api.ClientOpts{
		Logger:        logger,
		RetryAttempts: flagRetryAttempts,
		RetryDelay:    flagRetryDelay,
		Timeout:       flagTimeout,
		AuthToken:     authToken,
	})

	ctx := context.Background()

	log.Debug("building manga fetcher...")
	manga := mangalib.NewManga(mangalib.MangaOpts{
		Client: apiClient,
		Logger: logger,
	})

	if err := manga.Build(ctx, flagURL); err != nil {
		fmt.Printf("ERROR: failed to get manga info: %v\n", err)
		log.WithError(err).WithField("url", flagURL).Fatal("failed to build manga fetcher")
	}

	branches := manga.GetBranches()
	if len(branches) == 0 {
		fmt.Printf("ERROR: no translations found\n")
		log.Fatal("no translations found")
	}

	branchesIdArray := []int64{}
	for id := range branches {
		branchesIdArray = append(branchesIdArray, id)
	}
	sort.Slice(branchesIdArray, func(i, j int) bool {
		return branchesIdArray[i] < branchesIdArray[j]
	})

	chaptersByBranchID := map[int64][]api.Chapter{}
	for _, id := range branchesIdArray {
		chapters, err := manga.GetChaptersByBranchID(ctx, id)
		if err != nil {
			fmt.Printf("ERROR: failed to get chapters: %v\n", err)
			log.WithError(err).WithField("branchID", id).Fatal("failed to get chapters")
		}

		if len(chapters) == 0 {
			fmt.Printf("ERROR: no chapters found\n")
			log.WithField("branchID", id).Fatal("no chapters found")
		}

		chaptersByBranchID[id] = chapters
	}

	chaptersLenByBranchID := map[int64]int64{}
	for id, chapters := range chaptersByBranchID {
		chaptersLenByBranchID[id] = int64(len(chapters))
	}

	var defaultBranchID int64
	for k := range branches {
		if _, ok := chaptersLenByBranchID[defaultBranchID]; !ok {
			defaultBranchID = k
		}
		if chaptersLenByBranchID[k] > chaptersLenByBranchID[defaultBranchID] {
			defaultBranchID = k
		}
	}

	console.RenderMangaTable(flagURL, strings.Join(manga.GetNames(), " / "))
	console.RenderTranslationsTable(branchesIdArray, branches, chaptersLenByBranchID)

	var branchID int64
	for {
		err = console.SelectWithDefaultValue(&branchID, "Select translation ID", defaultBranchID)

		if err != nil {
			log.WithError(err).Error("failed to get ID")
			if !console.Confirm("Failed to get ID. Retry?", true) {
				log.Info("exit")
				return nil
			}
			continue
		}

		_, ok := branches[branchID]
		if !ok {
			log.Error("invalid ID")
			if !console.Confirm("Invalid ID. Retry?", true) {
				log.Info("exit")
				return nil
			}
			continue
		}

		break
	}

	chapters := chaptersByBranchID[branchID]
	console.RenderChaptersTable(chapters)

	var downloadFrom uint
	for {
		err = console.SelectWithDefaultValue(&downloadFrom, "Which chapter download from?", 0)
		if err != nil {
			log.WithError(err).Error("failed to select chapter")
			if !console.Confirm("Failed to select chapter. Retry?", true) {
				log.Info("exit")
				return nil
			}
			continue
		}

		if downloadFrom > uint(len(chapters)) {
			log.WithField("chapter", downloadFrom).Error("chapter not found")
			if !console.Confirm("Chapter not found. Retry?", true) {
				log.Info("exit")
				return nil
			}
			continue
		}

		break
	}

	downloaderClient := downloader.NewDownloader(downloader.DownloaderOpts{
		Logger:        logger,
		RetryAttempts: flagRetryAttempts,
		RetryDelay:    flagRetryDelay,
		Timeout:       flagTimeout,
		ThreadsLimit:  flagThreads,
		AuthToken:     authToken,
	})

	mangaDir := path.Join(flagDownloadsDir, manga.GetNames()[0])
	err = os.MkdirAll(mangaDir, 0700)
	if err != nil {
		fmt.Printf("ERROR: failed to create manga directory: %v\n", err)
		log.WithError(err).WithField("directory", mangaDir).Fatal("failed to create manga directory")
	}

	cacheDir := path.Join(flagDownloadsDir, "__cache", manga.GetNames()[0])

	for i, c := range chapters {
		if i < int(downloadFrom) {
			continue
		}

		chapterName := fmt.Sprintf("%s - %s", c.Number, c.Name)

		cbzFileName := path.Join(mangaDir, fmt.Sprintf("%s.cbz", chapterName))
		if _, err := os.Stat(cbzFileName); err == nil {
			log.WithField("file", cbzFileName).Info("chapter already exists, skipping")
			fmt.Printf("Already downloaded: %s\n", chapterName)
			continue
		}

		chapterCacheDir := path.Join(cacheDir, chapterName)
		err := os.MkdirAll(chapterCacheDir, 0700)
		if err != nil {
			fmt.Printf("ERROR: failed to create cache directory: %v\n", err)
			log.WithError(err).WithField("directory", chapterCacheDir).Fatal("failed to create cache directory")
		}

		pages, err := manga.GetChapterPagesURLs(ctx, c, branchID)
		if err != nil {
			fmt.Printf("ERROR: failed to get chapter pages: %v\n", err)
			log.WithError(err).Fatal("failed to get chapter pages")
		}

		fmt.Printf("Downloading: %s\n", chapterName)
		if err := downloaderClient.Download(ctx, chapterCacheDir, pages); err != nil {
			fmt.Printf("ERROR: failed to download chapter: %v\n", err)
			log.WithError(err).Fatal("failed to download chapter")
		}

		err = packToCBZ(chapterCacheDir, cbzFileName)
		if err != nil {
			fmt.Printf("ERROR: failed to pack to cbz: %v\n", err)
			log.WithFields(logrus.Fields{
				"file": cbzFileName,
			}).WithError(err).Fatal("failed to pack to cbz")
		}

		log.WithFields(logrus.Fields{
			"file": cbzFileName,
		}).Info("chapter downloaded")

		err = os.RemoveAll(chapterCacheDir)
		if err != nil {
			fmt.Printf("ERROR: failed to remove chapter cache dir: %v\n", err)
			log.WithError(err).Fatal("failed to remove chapter cache dir")
		}
	}

	log.Info("exit")
	fmt.Println("Done")

	return nil
}

func readAuthToken(fileName string) (string, error) {
	file, err := os.Open(fileName)
	if err != nil {
		return "", err
	}
	defer file.Close()

	scanner := bufio.NewScanner(file)
	for scanner.Scan() {
		token := scanner.Text()
		token = strings.Trim(token, "\n ")
		return token, nil
	}

	return "", nil
}

func packToCBZ(cacheDir, fileName string) error {
	// Create a new zip file
	zipFile, err := os.Create(fileName)
	if err != nil {
		return err
	}
	defer zipFile.Close()

	// Create a new zip writer
	zipWriter := zip.NewWriter(zipFile)
	defer zipWriter.Close()

	// Add the cache directory to the zip file
	err = filepath.Walk(cacheDir, func(path string, info os.FileInfo, err error) error {
		if err != nil {
			return err
		}
		if info.IsDir() {
			return nil
		}

		// Create a new zip file header
		header, err := zip.FileInfoHeader(info)
		if err != nil {
			return err
		}

		// Set the file name
		header.Name = path[len(cacheDir)+1:]

		// Add the file to the zip writer
		writer, err := zipWriter.CreateHeader(header)
		if err != nil {
			return err
		}

		// Open the file
		file, err := os.Open(path)
		if err != nil {
			return err
		}

		// Copy the file to the zip writer
		_, err = io.Copy(writer, file)
		if err != nil {
			return err
		}

		// Close the file
		file.Close()

		return nil
	})

	if err != nil {
		return err
	}

	return nil
}
