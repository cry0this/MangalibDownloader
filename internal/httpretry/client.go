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
// permanentStatusError marks HTTP status codes that will not change on
// retry (a missing resource), so retry.Do stops immediately instead of
// burning all attempts on a response that can never succeed.
type permanentStatusError struct {
	code int
}

func (e *permanentStatusError) Error() string {
	return fmt.Sprintf("status code: %d", e.code)
}

// retryableStatus reports whether a non-200 status is worth retrying.
func retryableStatus(code int) bool {
	switch code {
	case http.StatusTooManyRequests,
		http.StatusInternalServerError,
		http.StatusBadGateway,
		http.StatusServiceUnavailable,
		http.StatusGatewayTimeout:
		return true
	}
	return false
}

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
				if !retryableStatus(res.StatusCode) {
					return &permanentStatusError{code: res.StatusCode}
				}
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
		// permanent errors (a 404 will not become a 200 on retry) stop
		// the loop immediately
		retry.RetryIf(func(err error) bool {
			var pe *permanentStatusError
			return !errors.As(err, &pe)
		}),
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

// trackingWriter counts the bytes written to the underlying writer. When the
// underlying writer supports Truncate, Stream calls reset() after a failed
// attempt so the partial bytes are discarded instead of being left in front
// of the retried body.
type trackingWriter struct {
	w io.Writer
	n int64
}

func (t *trackingWriter) Write(p []byte) (int, error) {
	n, err := t.w.Write(p)
	t.n += int64(n)
	return n, err
}

// reset removes the bytes written so far, when the underlying writer supports
// truncation. It is a no-op for writers without Truncate: there a retried
// body may still overlap stale bytes, but the downloader's output file is
// recreated by its own per-attempt logic (see downloader.download).
func (t *trackingWriter) reset() {
	if tr, ok := t.w.(interface{ Truncate(int64) error }); ok {
		_ = tr.Truncate(0)
	}
	t.n = 0
}

// Stream performs a request with retries and streams the response body into
// dst instead of buffering it in memory. The caller remains responsible for
// closing the response body.
//
// A retry never appends to a partially written body of a failed attempt:
// when dst implements io.Seeker it is rewound to the start, and when it
// implements Truncate the partial bytes are removed after a failed attempt.
// For writers without either (e.g. bytes.Buffer) a retried body appends to
// whatever the failed attempt left behind.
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
				if !retryableStatus(resp.StatusCode) {
					return &permanentStatusError{code: resp.StatusCode}
				}
				return fmt.Errorf("status code: %d", resp.StatusCode)
			}

			// rewind a seekable dst to the start so a failed attempt never
			// leaves stale bytes behind a retried body
			if s, ok := dst.(io.WriteSeeker); ok {
				if _, err := s.Seek(0, io.SeekStart); err != nil {
					return err
				}
			}

			// for a plain writer, route the body through a tracker that
			// removes bytes written by a failed attempt before the next
			// attempt starts
			var tw *trackingWriter
			var w io.Writer = dst
			if _, seekable := dst.(io.WriteSeeker); !seekable {
				tw = &trackingWriter{w: dst}
				w = tw
			}

			if _, err := io.Copy(w, resp.Body); err != nil {
				// discard the partial bytes so the next attempt starts clean
				if tw != nil {
					tw.reset()
				}
				return err
			}
			return nil
		},
		retry.Attempts(c.retryAttempts),
		retry.Delay(c.retryDelay),
		retry.LastErrorOnly(true),
		retry.RetryIf(func(err error) bool {
			var pe *permanentStatusError
			return !errors.As(err, &pe)
		}),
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
