package dir3

import (
	"context"
	"crypto/tls"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"strings"
	"time"
)

const (
	defaultRetryDelay = 400 * time.Millisecond
	maxRedirects      = 4

	maxPageBytes     = 4 << 20  // the downloads page
	maxWorkbookBytes = 16 << 20 // one compressed workbook

	cacheTTL      = 30 * time.Minute
	cacheMaxItems = 12
	cacheMaxBytes = 32 << 20

	// maxParallelWorkbooks bounds the memory and CPU used by concurrent tool calls.
	maxParallelWorkbooks = 3
)

// nonRetryableError marks failures raised inside the HTTP transport or redirect guard
// so that their message survives http.Client wrapping.
type nonRetryableError struct{ err error }

func (e *nonRetryableError) Error() string { return e.err.Error() }
func (e *nonRetryableError) Unwrap() error { return e.err }

// Client is a hardened read-only HTTP client for the DIR3 downloads of the PAE.
type Client struct {
	baseURL    string
	configErr  error
	httpClient *http.Client
	retryDelay time.Duration
	now        func() time.Time
	cache      *bodyCache
	slots      chan struct{}
}

// ClientOption configures a Client.
type ClientOption func(*Client)

// WithBaseURL points the client at a loopback server. Any other value makes every
// request fail with a ValidationError.
func WithBaseURL(raw string) ClientOption {
	return func(c *Client) { c.baseURL, c.configErr = ValidateLoopbackBaseURL(raw) }
}

// WithRetryDelay overrides the default wait before the single HTTP 503 retry.
func WithRetryDelay(d time.Duration) ClientOption {
	return func(c *Client) { c.retryDelay = max(d, 0) }
}

// WithNowFunc overrides the clock used for cache expiry and Retry-After dates.
func WithNowFunc(fn func() time.Time) ClientOption {
	return func(c *Client) { c.now = fn }
}

// NewClient constructs a hardened read-only client for the official origin, unless
// WithBaseURL selects a loopback server.
func NewClient(opts ...ClientOption) *Client {
	c := &Client{
		baseURL:    DefaultBaseURL,
		retryDelay: defaultRetryDelay,
		now:        time.Now,
		slots:      make(chan struct{}, maxParallelWorkbooks),
	}
	for _, opt := range opts {
		opt(c)
	}
	c.cache = newBodyCache(cacheTTL, cacheMaxItems, cacheMaxBytes, func() time.Time { return c.now() })

	tr := http.DefaultTransport.(*http.Transport).Clone()
	// Reused connections and HTTP/2 streams can be replayed silently by net/http, and
	// implicit gzip would bypass the decompression cap.
	tr.DisableKeepAlives = true
	tr.ForceAttemptHTTP2 = false
	tr.TLSNextProto = map[string]func(string, *tls.Conn) http.RoundTripper{}
	// The cloned configuration still offers "h2", and a server that accepts it would
	// answer with frames that an HTTP/1.1 transport cannot read.
	tr.TLSClientConfig = &tls.Config{MinVersion: tls.VersionTLS12, NextProtos: []string{"http/1.1"}}
	tr.DisableCompression = true
	if c.Loopback() {
		tr.Proxy = nil
		tr.DialContext = makeLoopbackDialContext(tr.DialContext)
	}
	c.httpClient = &http.Client{Transport: tr, CheckRedirect: makeRedirectChecker(c.baseURL)}
	return c
}

// Loopback reports whether the client uses a loopback override instead of the official origin.
func (c *Client) Loopback() bool { return c.baseURL != DefaultBaseURL }

// open performs a GET and returns a 200 response whose body the caller must close. It
// retries once, and only after an HTTP 503 with an acceptable Retry-After.
func (c *Client) open(ctx context.Context, pathAndQuery, label string) (*http.Response, error) {
	if c.configErr != nil {
		return nil, c.configErr
	}
	for attempt := 0; ; attempt++ {
		resp, err := c.send(ctx, pathAndQuery, label)
		if err != nil {
			return nil, err
		}
		if resp.StatusCode == http.StatusOK {
			return resp, nil
		}
		hint, wait, ok, present := parseRetryAfterHeaders(resp.Header.Values("Retry-After"), c.now())
		resp.Body.Close()
		if resp.StatusCode != http.StatusServiceUnavailable || !ok || attempt > 0 {
			return nil, statusError(resp.StatusCode, hint, label)
		}
		if !present {
			wait = c.retryDelay
		}
		if dl, has := ctx.Deadline(); has && time.Until(dl) <= wait {
			return nil, statusError(resp.StatusCode, hint, label)
		}
		timer := time.NewTimer(wait)
		select {
		case <-timer.C:
		case <-ctx.Done():
			timer.Stop()
			return nil, ctx.Err()
		}
	}
}

func statusError(status int, retryAfter, label string) error {
	e := &UpstreamError{StatusCode: status}
	switch status {
	case http.StatusNotFound:
		e.Message = "the PAE returned HTTP 404 for " + label
	case http.StatusForbidden, http.StatusTooManyRequests:
		e.Blocked, e.RetryAfter = true, retryAfter
		e.Message = fmt.Sprintf("the PAE blocked or rate-limited %s (HTTP %d)", label, status)
	case http.StatusServiceUnavailable:
		e.RetryAfter = retryAfter
		e.Message = "the PAE is unavailable for " + label + " (HTTP 503)"
	default:
		e.Message = fmt.Sprintf("the PAE returned unexpected HTTP %d for %s", status, label)
	}
	return e
}

func (c *Client) send(ctx context.Context, pathAndQuery, label string) (*http.Response, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, c.baseURL+pathAndQuery, nil)
	if err != nil {
		return nil, &UpstreamError{Message: "failed to build the request for " + label}
	}
	req.Header.Set("User-Agent", UserAgent)
	req.Header.Set("Accept", "*/*")
	req.Header.Set("Accept-Encoding", "identity")
	resp, err := c.httpClient.Do(req)
	if err == nil {
		return resp, nil
	}
	if ctx.Err() != nil {
		return nil, ctx.Err()
	}
	var guard *nonRetryableError
	var netErr net.Error
	switch {
	case errors.As(err, &guard):
		return nil, guard.err
	case isMalformedRedirectError(err):
		return nil, &UpstreamError{Message: "upstream returned a malformed redirect target for " + label}
	case isPermanentTLSError(err):
		return nil, &UpstreamError{Message: "TLS verification failed fetching " + label}
	case errors.As(err, &netErr) && netErr.Timeout():
		return nil, context.DeadlineExceeded
	}
	return nil, &UpstreamError{Message: "network error fetching " + label}
}

// fetch returns a bounded body through the in-process cache. A body is cached only if
// check accepts it.
func (c *Client) fetch(ctx context.Context, target, label string, limit int64, check func([]byte) error) (payload, bool, error) {
	return c.cache.get(ctx, target, func(ctx context.Context) (payload, error) {
		resp, err := c.open(ctx, target, label)
		if err != nil {
			return payload{}, err
		}
		defer resp.Body.Close()
		if enc := resp.Header.Get("Content-Encoding"); enc != "" && !strings.EqualFold(enc, "identity") {
			return payload{}, &UpstreamError{Message: "the PAE returned an unexpected content encoding for " + label}
		}
		body, err := readAllCapped(resp.Body, resp.ContentLength, limit)
		if err != nil {
			return payload{}, readError(ctx, err, label)
		}
		if err := check(body); err != nil {
			return payload{}, readError(ctx, err, label)
		}
		return payload{body: body, fetchedAt: c.now()}, nil
	})
}

var errBodyTooLarge = errors.New("body exceeds the safety limit")

// cappedReader fails with errBodyTooLarge, instead of a silent EOF, once the source
// yields more than the cap.
type cappedReader struct{ lr *io.LimitedReader }

func newCappedReader(r io.Reader, limit int64) *cappedReader {
	return &cappedReader{lr: io.LimitReader(r, limit+1).(*io.LimitedReader)}
}

func (r *cappedReader) Read(p []byte) (int, error) {
	n, err := r.lr.Read(p)
	if r.lr.N <= 0 {
		return 0, errBodyTooLarge
	}
	return n, err
}

func readAllCapped(r io.Reader, contentLength, limit int64) ([]byte, error) {
	if contentLength > limit {
		return nil, errBodyTooLarge
	}
	return io.ReadAll(newCappedReader(r, limit))
}

// readError maps a body-reading failure to a public error without echoing its details.
func readError(ctx context.Context, err error, label string) error {
	if ctx.Err() != nil {
		return ctx.Err()
	}
	var up *UpstreamError
	var bad *formatError
	switch {
	case errors.As(err, &up):
		return up
	case errors.As(err, &bad):
		return &UpstreamError{Message: fmt.Sprintf("unexpected format in %s: %s", label, bad.msg)}
	case errors.Is(err, errBodyTooLarge):
		return &UpstreamError{Message: "the PAE response exceeded the size safety limit for " + label}
	}
	return &UpstreamError{Message: "truncated or interrupted response reading " + label}
}

func withDefaultTimeout(ctx context.Context) (context.Context, context.CancelFunc) {
	if _, ok := ctx.Deadline(); ok {
		return ctx, func() {}
	}
	return context.WithTimeout(ctx, DefaultTimeout)
}
