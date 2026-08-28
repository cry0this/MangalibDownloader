package downloader

import (
	"context"
	"errors"
	"fmt"
	"io"
	"mime"
	"net/http"
	"os"
	"time"

	"github.com/avast/retry-go/v4"
	"github.com/schollz/progressbar/v3"
	"github.com/sirupsen/logrus"
)

const (
	referer = "https://mangalib.me"

	namespace = "mangalib.downloader"
)

type DownloaderOpts struct {
	Logger        logrus.FieldLogger
	RetryDelay    uint
	RetryAttempts uint
	Timeout       uint
	ThreadsLimit  uint
	AuthToken     string
}

type Downloader struct {
	logger        logrus.FieldLogger
	retryDelay    time.Duration
	retryAttempts uint
	timeout       time.Duration
	threadsLimit  uint
	authToken     string
}

func NewDownloader(opts DownloaderOpts) *Downloader {
	return &Downloader{
		logger:        opts.Logger.WithField("namespace", fmt.Sprintf("%s.Downloader", namespace)),
		retryDelay:    time.Duration(opts.RetryDelay) * time.Millisecond,
		retryAttempts: opts.RetryAttempts,
		timeout:       time.Duration(opts.Timeout) * time.Second,
		threadsLimit:  opts.ThreadsLimit,
		authToken:     opts.AuthToken,
	}
}

func (d Downloader) Download(ctx context.Context, directory string, urls map[int64]string) error {
	guard := make(chan int, d.threadsLimit)
	defer close(guard)

	bar := progressbar.Default(int64(len(urls)))

	errors := make(chan error, len(urls))
	defer close(errors)
	for k, v := range urls {
		guard <- 0
		go func() {
			err := d.download(ctx, v, fmt.Sprintf("%s/%d", directory, k))
			if err != nil {
				d.logger.WithError(err).Error("download failed")
			}
			bar.Add(1)
			errors <- err
			<-guard
		}()
	}

	var resultError error = nil

	for i := 0; i < len(urls); i++ {
		err := <-errors
		if err != nil {
			resultError = fmt.Errorf("failed to download some of the urls")
		}
	}

	return resultError
}

func (d Downloader) download(ctx context.Context, url, filePrefix string) error {
	// do HEAD request
	headReq, err := d.buildRequest(url, http.MethodHead)
	if err != nil {
		d.logger.WithError(err).WithField("url", url).Error("failed to build HEAD request")
		return err
	}

	headResp, _, err := d.doRequestWithRetry(ctx, headReq)
	if err != nil {
		d.logger.WithError(err).WithField("url", url).Error("failed to do HEAD request")
		return err
	}

	contentType := headResp.Header.Get("Content-Type")

	extensions, err := mime.ExtensionsByType(contentType)
	if err != nil {
		d.logger.WithError(err).WithField("url", url).Error("failed to get file extension from content type")
		return err
	}

	fileExt := extensions[len(extensions)-1]
	// little hack
	if contentType == "image/png" {
		fileExt = ".png"
	} else if contentType == "image/jpeg" {
		fileExt = ".jpg"
	}

	contentLength := headResp.ContentLength
	d.logger.WithField("url", url).Debugf("content length is %d bytes", contentLength)

	fileName := fmt.Sprintf("%s%s", filePrefix, fileExt)

	if fileInfo, err := os.Stat(fileName); err == nil {
		if fileInfo.Size() == contentLength {
			d.logger.WithFields(logrus.Fields{
				"file": fileName,
				"url":  url,
			}).Info("file already exists")
			return nil
		}
	}

	file, err := os.Create(fileName)
	if err != nil {
		d.logger.WithFields(logrus.Fields{
			"file": fileName,
		}).WithError(err).Error("failed to create file")
		return err
	}
	defer file.Close()

	getReq, err := d.buildRequest(url, http.MethodGet)
	if err != nil {
		d.logger.WithFields(logrus.Fields{
			"file": fileName,
			"url":  url,
		}).WithError(err).Error("failed to build GET request")
		return err
	}

	_, data, err := d.doRequestWithRetry(ctx, getReq)
	if err != nil {
		d.logger.WithFields(logrus.Fields{
			"url": url,
		}).WithError(err).Error("failed to download")
		return err
	}

	n, err := file.Write(data)
	if err != nil {
		d.logger.WithFields(logrus.Fields{
			"file": fileName,
		}).WithError(err).Error("failed to write data to file")
		return err
	}

	d.logger.WithFields(logrus.Fields{
		"file": fileName,
		"size": n,
	}).Debug("written data to file")

	if err := file.Sync(); err != nil {
		d.logger.WithFields(logrus.Fields{
			"file": fileName,
		}).WithError(err).Error("failed to sync file")
		return err
	}

	d.logger.WithFields(logrus.Fields{
		"file": fileName,
		"url":  url,
	}).Info("file downloaded")

	return nil
}

func (d Downloader) buildRequest(url, method string) (*http.Request, error) {
	req, err := http.NewRequest(method, url, nil)
	if err != nil {
		return nil, err
	}

	req.Header.Set("Referer", referer)

	if d.authToken != "" {
		req.Header.Set("Authorization", fmt.Sprintf("Bearer %s", d.authToken))
	}

	return req, nil
}

func (d Downloader) doRequestWithRetry(ctx context.Context, req *http.Request) (*http.Response, []byte, error) {
	d.logger.WithFields(logrus.Fields{
		"method": req.Method,
		"url":    req.URL.String(),
	}).Debug("do request with retry")

	var resp *http.Response
	body := []byte{}

	err := retry.Do(
		func() error {
			c, cancel := context.WithTimeout(ctx, d.timeout)
			defer cancel()

			r := req.WithContext(c)
			var err error

			resp, err = http.DefaultClient.Do(r)
			if err != nil {
				return err
			}
			defer resp.Body.Close()

			if resp.StatusCode != http.StatusOK {
				return fmt.Errorf("status code: %d", resp.StatusCode)
			}

			body, err = io.ReadAll(resp.Body)
			if err != nil {
				return err
			}

			return nil
		},
		retry.Attempts(d.retryAttempts),
		retry.Delay(d.retryDelay),
		retry.LastErrorOnly(true),
		retry.OnRetry(func(n uint, err error) {
			log := d.logger.WithFields(logrus.Fields{
				"attempt": n + 1,
				"url":     req.URL.String(),
			})

			if errors.Is(err, context.DeadlineExceeded) {
				log.Warn("request timed out")
				return
			}

			log.WithError(err).Warn("failed to fetch data, will retry")
		}),
	)

	if err != nil {
		d.logger.WithFields(logrus.Fields{
			"method": req.Method,
			"url":    req.URL.String(),
		}).WithError(err).Error("failed to do request")

		return nil, nil, err
	}

	return resp, body, nil
}
