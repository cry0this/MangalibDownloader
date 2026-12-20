package downloader

import (
	"context"
	"fmt"
	"mime"
	"net/http"
	"os"
	"slices"
	"strings"
	"time"

	"github.com/schollz/progressbar/v3"
	"github.com/sirupsen/logrus"

	"github.com/cry0this/MangalibDownloader/internal/httpretry"
)

const (
	referer = "https://mangalib.me"

	namespace = "mangalib.downloader"
)

// extensionByContentType maps image content types to file extensions.
// mime.ExtensionsByType is unreliable here: it can return nil (panic on index)
// and often returns several extensions for a single type.
var extensionByContentType = map[string]string{
	"image/jpeg": ".jpg",
	"image/jpg":  ".jpg",
	"image/png":  ".png",
	"image/gif":  ".gif",
	"image/webp": ".webp",
	"image/avif": ".avif",
	"image/bmp":  ".bmp",
}

type DownloaderOpts struct {
	Logger        logrus.FieldLogger
	RetryDelay    uint
	RetryAttempts uint
	Timeout       uint
	ThreadsLimit  uint
	// ShowProgress enables the terminal progress bar. The web server
	// leaves it off so its stdout stays clean for docker logs.
	ShowProgress bool
}

type Downloader struct {
	logger       logrus.FieldLogger
	http         *httpretry.Client
	timeout      time.Duration
	threadsLimit uint
	showProgress bool
}

func NewDownloader(opts DownloaderOpts) *Downloader {
	return &Downloader{
		logger:       opts.Logger.WithField("namespace", fmt.Sprintf("%s.Downloader", namespace)),
		http:         httpretry.NewClient(httpretry.ClientOpts{RetryAttempts: opts.RetryAttempts, RetryDelay: time.Duration(opts.RetryDelay) * time.Millisecond, Logger: opts.Logger}),
		timeout:      time.Duration(opts.Timeout) * time.Second,
		threadsLimit: opts.ThreadsLimit,
		showProgress: opts.ShowProgress,
	}
}

// Download downloads all pages into directory and reports how many files
// actually ended up on disk. A nil error means every page was downloaded or
// was already present; callers can compare the count with len(urls) to
// detect missing pages (e.g. an unknown content type saved as .jpg while
// another file with the same stem already existed).
func (d Downloader) Download(ctx context.Context, directory string, urls map[int64]string) (int, error) {
	guard := make(chan struct{}, d.threadsLimit)

	var bar *progressbar.ProgressBar
	if d.showProgress {
		bar = progressbar.Default(int64(len(urls)))
	}

	// Every worker sends exactly one result (nil on success), so the
	// result count always matches the number of URLs. The previous version
	// only sent on errors and the collector deadlocked when all downloads
	// succeeded.
	results := make(chan error, len(urls))
	for _, k := range sortedKeys(urls) {
		guard <- struct{}{}
		go func(pageID int64) {
			defer func() {
				<-guard
				if bar != nil {
					bar.Add(1)
				}
			}()

			err := d.download(ctx, urls[pageID], fmt.Sprintf("%s/%d", directory, pageID))
			if err != nil {
				d.logger.WithError(err).Error("download failed")
			}
			results <- err
		}(k)
	}

	var resultError error
	for range urls {
		if err := <-results; err != nil {
			resultError = fmt.Errorf("failed to download some of the urls")
		}
	}

	entries, err := os.ReadDir(directory)
	if err != nil {
		return 0, fmt.Errorf("failed to read download directory: %w", err)
	}

	// count only regular files: subdirectories must not mask missing pages
	files := 0
	for _, e := range entries {
		if !e.IsDir() {
			files++
		}
	}

	return files, resultError
}

func sortedKeys(m map[int64]string) []int64 {
	keys := make([]int64, 0, len(m))
	for k := range m {
		keys = append(keys, k)
	}
	slices.Sort(keys)
	return keys
}

func (d Downloader) download(ctx context.Context, url, filePrefix string) error {
	// do HEAD request to determine the file extension
	headReq, err := d.buildRequest(url, http.MethodHead)
	if err != nil {
		d.logger.WithError(err).WithField("url", url).Error("failed to build HEAD request")
		return err
	}

	headResp, _, err := d.http.Do(ctx, d.timeout, headReq)
	if err != nil {
		d.logger.WithError(err).WithField("url", url).Error("failed to do HEAD request")
		return err
	}

	contentType := strings.TrimSpace(strings.Split(headResp.Header.Get("Content-Type"), ";")[0])

	fileExt, ok := extensionByContentType[contentType]
	if !ok {
		// fall back to mime database for unknown image types
		extensions, _ := mime.ExtensionsByType(contentType)
		if len(extensions) == 0 {
			d.logger.WithFields(logrus.Fields{
				"url":          url,
				"content_type": contentType,
			}).Warn("unknown content type, using .jpg extension")
			fileExt = ".jpg"
		} else {
			fileExt = extensions[0]
		}
	}

	contentLength := headResp.ContentLength
	d.logger.WithField("url", url).Debugf("content length is %d bytes", contentLength)

	fileName := fmt.Sprintf("%s%s", filePrefix, fileExt)

	if fileInfo, err := os.Stat(fileName); err == nil {
		if contentLength >= 0 && fileInfo.Size() == contentLength {
			d.logger.WithFields(logrus.Fields{
				"file": fileName,
				"url":  url,
			}).Info("file already exists")
			return nil
		}
	}

	getReq, err := d.buildRequest(url, http.MethodGet)
	if err != nil {
		d.logger.WithFields(logrus.Fields{
			"file": fileName,
		}).WithError(err).Error("failed to build GET request")
		return err
	}

	// stream the response body straight to the file instead of buffering it
	if err := d.streamToFile(ctx, fileName, getReq); err != nil {
		// remove the partial file so a failed download leaves nothing behind
		os.Remove(fileName)
		d.logger.WithFields(logrus.Fields{
			"url": url,
		}).WithError(err).Error("failed to download")
		return err
	}

	d.logger.WithFields(logrus.Fields{
		"file": fileName,
		"url":  url,
	}).Info("file downloaded")

	return nil
}

// streamToFile streams the request body into the named file, opening it with
// O_TRUNC so every Stream retry rewrites the file from the start and a
// partially written body from a failed attempt never remains in front of the
// retried one.
func (d Downloader) streamToFile(ctx context.Context, fileName string, req *http.Request) error {
	file, err := os.OpenFile(fileName, os.O_WRONLY|os.O_CREATE|os.O_TRUNC, 0600)
	if err != nil {
		return err
	}

	// stream the response body straight to the file
	streamErr := d.http.Stream(ctx, d.timeout, req, file)

	syncErr := file.Sync()
	closeErr := file.Close()

	if streamErr != nil {
		return streamErr
	}
	if syncErr != nil {
		return syncErr
	}
	return closeErr
}

func (d Downloader) buildRequest(url, method string) (*http.Request, error) {
	req, err := http.NewRequest(method, url, nil)
	if err != nil {
		return nil, err
	}

	req.Header.Set("Referer", referer)

	return req, nil
}
