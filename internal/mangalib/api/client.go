package api

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"strconv"
	"time"

	"github.com/sirupsen/logrus"

	"github.com/cry0this/MangalibDownloader/internal/httpretry"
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
	logger    logrus.FieldLogger
	http      *httpretry.Client
	timeout   time.Duration
	authToken string
}

func NewClient(opts ClientOpts) *Client {
	return &Client{
		logger:    opts.Logger.WithField("namespace", fmt.Sprintf("%s.Client", namespace)),
		http:      httpretry.NewClient(httpretry.ClientOpts{RetryAttempts: opts.RetryAttempts, RetryDelay: time.Duration(opts.RetryDelay) * time.Millisecond, Logger: opts.Logger}),
		timeout:   time.Duration(opts.Timeout) * time.Second,
		authToken: opts.AuthToken,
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

	if err := c.fetchData(ctx, &resp, req); err != nil {
		return Manga{}, err
	}

	// the API signals "manga does not exist" with a toast instead of data
	if resp.Data.Toast != nil {
		if resp.Data.Toast.Message != "" {
			return Manga{}, fmt.Errorf("%w: %s", ErrMangaNotFound, resp.Data.Toast.Message)
		}
		return Manga{}, ErrMangaNotFound
	}

	return resp.Data.Manga, nil
}

func (c *Client) GetChapters(ctx context.Context, slugURL string) ([]Chapter, error) {
	path := fmt.Sprintf("manga/%s/chapters", slugURL)

	req, err := c.buildRequest(path, map[string]string{})
	if err != nil {
		return nil, err
	}

	resp := ChaptersResponse{}
	if err := c.fetchData(ctx, &resp, req); err != nil {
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
	if err := c.fetchData(ctx, &resp, req); err != nil {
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
	if err := c.fetchData(ctx, &resp, req); err != nil {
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

func (c *Client) fetchData(ctx context.Context, data any, req *http.Request) error {
	c.logger.WithField("url", req.URL.String()).Debug("fetching data")

	_, body, err := c.http.Do(ctx, c.timeout, req)
	if err != nil {
		return err
	}

	return json.Unmarshal(body, data)
}
