package api

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strconv"
	"time"

	"github.com/avast/retry-go/v4"
	"github.com/sirupsen/logrus"
)

const (
	apiUrl      = "https://api.cdnlibs.org/api"
	contentType = "application/json"
	referer     = "https://mangalib.me/"
	namespace   = "mangalib.api"
	siteID      = 1
)

type ClientOpts struct {
	Logger        logrus.FieldLogger
	RetryDelay    uint
	RetryAttempts uint
	Timeout       uint
	AuthToken     string
}

type Client struct {
	logger        logrus.FieldLogger
	retryDelay    time.Duration
	retryAttempts uint
	timeout       time.Duration
	authToken     string
}

func NewClient(opts ClientOpts) *Client {
	return &Client{
		logger:        opts.Logger.WithField("namespace", fmt.Sprintf("%s.Client", namespace)),
		retryDelay:    time.Duration(opts.RetryDelay) * time.Millisecond,
		retryAttempts: opts.RetryAttempts,
		timeout:       time.Duration(opts.Timeout) * time.Second,
		authToken:     opts.AuthToken,
	}
}

func (c *Client) GetManga(ctx context.Context, slug string) (Manga, error) {
	path := fmt.Sprintf("manga/%s", slug)
	queryParams := map[string]string{
		"fields[]": "teams",
	}

	req, err := c.buildRequest(path, queryParams)
	if err != nil {
		return Manga{}, err
	}

	resp := MangaResponse{}

	if err := fetchData(ctx, &resp, req, c.retryAttempts, c.retryDelay, c.timeout, c.logger); err != nil {
		return Manga{}, err
	}

	return resp.Data, nil
}

func (c *Client) GetChapters(ctx context.Context, slugURL string) ([]Chapter, error) {
	path := fmt.Sprintf("manga/%s/chapters", slugURL)

	req, err := c.buildRequest(path, map[string]string{})
	if err != nil {
		return nil, err
	}

	resp := ChaptersResponse{}
	if err := fetchData(ctx, &resp, req, c.retryAttempts, c.retryDelay, c.timeout, c.logger); err != nil {
		return nil, err
	}

	return resp.Data, nil
}

func (c *Client) GetImageServers(ctx context.Context) ([]ImageServer, error) {
	path := "constants"
	queryParams := map[string]string{
		"fields[]": "imageServers",
	}

	req, err := c.buildRequest(path, queryParams)
	if err != nil {
		return nil, err
	}

	resp := ImageServersResponse{}
	if err := fetchData(ctx, &resp, req, c.retryAttempts, c.retryDelay, c.timeout, c.logger); err != nil {
		return nil, err
	}

	return resp.Data.Data, nil
}

func (c *Client) GetChapterPages(ctx context.Context, slugURL string, chapter Chapter, branchID int64) (ChapterPages, error) {
	path := fmt.Sprintf("manga/%s/chapter", slugURL)
	queryParams := map[string]string{
		"volume":    chapter.Volume,
		"number":    chapter.Number,
		"branch_id": strconv.FormatInt(branchID, 10),
	}

	req, err := c.buildRequest(path, queryParams)
	if err != nil {
		return ChapterPages{}, err
	}

	resp := ChapterPagesResponse{}
	if err := fetchData(ctx, &resp, req, c.retryAttempts, c.retryDelay, c.timeout, c.logger); err != nil {
		return ChapterPages{}, err
	}

	return resp.Data, nil
}

func (c *Client) buildRequest(path string, queryParams map[string]string) (*http.Request, error) {
	c.logger.WithFields(logrus.Fields{
		"path":  path,
		"query": queryParams,
	}).Debug("building new request")

	url := fmt.Sprintf("%s/%s", apiUrl, path)

	req, err := http.NewRequest(http.MethodGet, url, nil)
	if err != nil {
		return nil, err
	}

	req.Header.Set("Site-Id", strconv.Itoa(siteID))
	req.Header.Set("Content-Type", contentType)
	req.Header.Set("Referer", referer)

	if c.authToken != "" {
		req.Header.Set("Authorization", fmt.Sprintf("Bearer %s", c.authToken))
	}

	q := req.URL.Query()
	for k, v := range queryParams {
		q.Add(k, v)
	}

	req.URL.RawQuery = q.Encode()

	return req, nil
}

func fetchData[T any](ctx context.Context, data *T, req *http.Request, retryAttempts uint, retryDelay time.Duration, timeout time.Duration, logger logrus.FieldLogger) error {
	logger.WithField("url", req.URL.String()).Debug("fetching data")

	var body []byte

	err := retry.Do(
		func() error {
			c, cancel := context.WithTimeout(ctx, timeout)
			defer cancel()

			r := req.WithContext(c)

			resp, err := http.DefaultClient.Do(r)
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
		retry.Attempts(retryAttempts),
		retry.Delay(retryDelay),
		retry.LastErrorOnly(true),
		retry.OnRetry(func(n uint, err error) {
			log := logger.WithFields(logrus.Fields{
				"attempt": n + 1,
				"timeout": timeout.Seconds(),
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
		return err
	}

	return json.Unmarshal(body, data)
}
