package httpretry

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"time"

	"github.com/avast/retry-go/v4"
	"github.com/sirupsen/logrus"
)

type Client struct {
	httpClient    *http.Client
	retryAttempts uint
	retryDelay    time.Duration
	logger        logrus.FieldLogger
}

type ClientOpts struct {
	HTTPClient    *http.Client
	RetryAttempts uint
	RetryDelay    time.Duration
	Logger        logrus.FieldLogger
}

func NewClient(opts ClientOpts) *Client {
	httpClient := opts.HTTPClient
	if httpClient == nil {
		httpClient = http.DefaultClient
	}

	return &Client{
		httpClient:    httpClient,
		retryAttempts: opts.RetryAttempts,
		retryDelay:    opts.RetryDelay,
		logger:        opts.Logger,
	}
}

// Do performs a request with retries. The response body is fully read into
// memory before returning, so the response is safe to use after return.
func (c *Client) Do(ctx context.Context, timeout time.Duration, req *http.Request) (*http.Response, []byte, error) {
	c.logger.WithFields(logrus.Fields{
		"method": req.Method,
		"url":    req.URL.String(),
	}).Debug("do request with retry")

	var (
		resp *http.Response
		body []byte
	)

	err := retry.Do(
		func() error {
			ctx, cancel := context.WithTimeout(ctx, timeout)
			defer cancel()

			r := req.WithContext(ctx)

			res, err := c.httpClient.Do(r)
			if err != nil {
				return err
			}
			defer res.Body.Close()

			if res.StatusCode != http.StatusOK {
				return fmt.Errorf("status code: %d", res.StatusCode)
			}

			body, err = io.ReadAll(res.Body)
			if err != nil {
				return err
			}

			resp = res

			return nil
		},
		retry.Attempts(c.retryAttempts),
		retry.Delay(c.retryDelay),
		retry.LastErrorOnly(true),
		retry.OnRetry(func(n uint, err error) {
			log := c.logger.WithFields(logrus.Fields{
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
		c.logger.WithFields(logrus.Fields{
			"method": req.Method,
			"url":    req.URL.String(),
		}).WithError(err).Error("failed to do request")

		return nil, nil, err
	}

	return resp, body, nil
}

// Stream performs a request with retries and streams the response body into
// dst instead of buffering it in memory. The caller remains responsible for
// closing the response body.
func (c *Client) Stream(ctx context.Context, timeout time.Duration, req *http.Request, dst io.Writer) error {
	c.logger.WithFields(logrus.Fields{
		"method": req.Method,
		"url":    req.URL.String(),
	}).Debug("do streaming request with retry")

	return retry.Do(
		func() error {
			ctx, cancel := context.WithTimeout(ctx, timeout)
			defer cancel()

			r := req.WithContext(ctx)

			resp, err := c.httpClient.Do(r)
			if err != nil {
				return err
			}
			defer resp.Body.Close()

			if resp.StatusCode != http.StatusOK {
				return fmt.Errorf("status code: %d", resp.StatusCode)
			}

			if _, err := io.Copy(dst, resp.Body); err != nil {
				return err
			}

			return nil
		},
		retry.Attempts(c.retryAttempts),
		retry.Delay(c.retryDelay),
		retry.LastErrorOnly(true),
		retry.OnRetry(func(n uint, err error) {
			log := c.logger.WithFields(logrus.Fields{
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
}
