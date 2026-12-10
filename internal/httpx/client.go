package httpx

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"strings"
	"time"

	"github.com/signalridge/aisdk-go/spec"
)

// RequestHook and TokenSource alias the public spec transport hook types.
type (
	RequestHook = spec.RequestHook
	TokenSource = spec.TokenSource
)

// DefaultHTTPClient returns a new private *http.Client without modifying http.DefaultClient.
// Transport.Proxy is explicitly nil so library code never reads HTTP_PROXY/HTTPS_PROXY
// environment variables; callers who want proxy support should inject a custom *http.Client.
// Client.Timeout is 0 so streaming and long-running generations are bounded by ctx.
func DefaultHTTPClient() *http.Client {
	tr := &http.Transport{
		Proxy: nil,
		DialContext: (&net.Dialer{
			Timeout:   30 * time.Second,
			KeepAlive: 30 * time.Second,
		}).DialContext,
		ForceAttemptHTTP2:     true,
		MaxIdleConns:          100,
		IdleConnTimeout:       90 * time.Second,
		TLSHandshakeTimeout:   10 * time.Second,
		ExpectContinueTimeout: 1 * time.Second,
	}
	return &http.Client{
		Transport:     tr,
		CheckRedirect: defaultCheckRedirect,
		Timeout:       0,
	}
}

func defaultCheckRedirect(req *http.Request, via []*http.Request) error {
	if hasCrossOriginHop(req, via) {
		stripSensitiveHeaders(req.Header)
		return fmt.Errorf("httpx: cross-origin redirect to %s refused: %w", req.URL.Host, spec.ErrInvalidRequest)
	}
	if len(via) >= 10 {
		return errors.New("stopped after 10 redirects")
	}
	return nil
}

// hasCrossOriginHop reports whether any hop in the redirect chain (compared against the
// original request via[0]) left the original origin, keeping credential stripping sticky
// across subsequent hops even if a later hop stays on the secondary origin or bounces back.
func hasCrossOriginHop(req *http.Request, via []*http.Request) bool {
	if len(via) == 0 {
		return false
	}
	orig := via[0].URL
	for _, prev := range via[1:] {
		if !sameOrigin(orig, prev.URL) {
			return true
		}
	}
	return !sameOrigin(orig, req.URL)
}

func sameOrigin(a, b *url.URL) bool {
	if a == nil || b == nil {
		return false
	}
	return strings.EqualFold(a.Scheme, b.Scheme) && strings.EqualFold(canonicalHost(a), canonicalHost(b))
}

func canonicalHost(u *url.URL) string {
	host := strings.ToLower(u.Host)
	h, p, err := net.SplitHostPort(host)
	if err != nil {
		return host
	}
	if (strings.EqualFold(u.Scheme, "http") && p == "80") || (strings.EqualFold(u.Scheme, "https") && p == "443") {
		return h
	}
	return host
}

func stripSensitiveHeaders(h http.Header) {
	for k := range h {
		if sensitiveHeaders[strings.ToLower(k)] {
			delete(h, k)
		}
	}
}

type hookedTransport struct {
	base http.RoundTripper
	hook RequestHook
}

func (t *hookedTransport) RoundTrip(req *http.Request) (*http.Response, error) {
	r := req.Clone(req.Context())
	if err := t.hook(r.Context(), r); err != nil {
		return nil, err
	}
	return t.base.RoundTrip(r)
}

// Version and DefaultUserAgent identify aisdk-go on outbound HTTP requests
// unless overridden via provider WithUserAgent(...) or per-call headers.
const (
	Version          = "0.1.0" // x-release-please-version
	DefaultUserAgent = "aisdk-go/" + Version
)

// Config holds shared HTTP transport configuration for a provider.
type Config struct {
	HTTPClient                *http.Client
	BaseURL                   string
	UserAgent                 string
	Headers                   map[string]string
	RequestHook               RequestHook
	AllowCrossOriginRedirects bool
	MaxStreamLineBytes        int
	// MaxResponseBytes caps a successful non-stream response body read by DoJSON
	// (<= 0 uses DefaultMaxResponseBytes).
	MaxResponseBytes int64
}

// Client wraps an injected or private *http.Client with JSON & streaming helpers.
type Client struct {
	httpClient         *http.Client
	baseURL            string
	userAgent          string
	headers            map[string]string
	requestHook        RequestHook
	maxStreamLineBytes int
	maxResponseBytes   int64
}

// NewClient constructs a Client. If cfg.HTTPClient is nil, a private default client is created.
// Caller-injected *http.Client values are shallow-copied and never mutated; both default and
// caller-injected clients refuse cross-origin redirects unless cfg.AllowCrossOriginRedirects
// is true (in which case sensitive auth headers are stripped stickily across all subsequent
// hops relative to the original request) and invoke cfg.RequestHook exactly once per hop.
func NewClient(cfg Config) *Client {
	var hc *http.Client
	var origCheckRedirect func(*http.Request, []*http.Request) error
	if cfg.HTTPClient == nil {
		hc = DefaultHTTPClient()
	} else {
		cp := *cfg.HTTPClient
		hc = &cp
		origCheckRedirect = hc.CheckRedirect
	}

	hook := cfg.RequestHook
	allowCrossOrigin := cfg.AllowCrossOriginRedirects
	hc.CheckRedirect = func(req *http.Request, via []*http.Request) error {
		if hasCrossOriginHop(req, via) {
			stripSensitiveHeaders(req.Header)
			if !allowCrossOrigin {
				return fmt.Errorf("httpx: cross-origin redirect to %s refused: %w", req.URL.Host, spec.ErrInvalidRequest)
			}
		}
		if origCheckRedirect != nil {
			if err := origCheckRedirect(req, via); err != nil {
				return err
			}
		} else if len(via) >= 10 {
			return errors.New("stopped after 10 redirects")
		}
		return nil
	}

	if hook != nil {
		base := hc.Transport
		if base == nil {
			base = http.DefaultTransport
		}
		hc.Transport = &hookedTransport{base: base, hook: hook}
	}

	ua := strings.TrimSpace(cfg.UserAgent)
	if ua == "" {
		ua = DefaultUserAgent
	}
	headers := make(map[string]string, len(cfg.Headers))
	for k, v := range cfg.Headers {
		headers[k] = v
	}
	return &Client{
		httpClient:         hc,
		baseURL:            strings.TrimRight(cfg.BaseURL, "/"),
		userAgent:          ua,
		headers:            headers,
		requestHook:        hook,
		maxStreamLineBytes: cfg.MaxStreamLineBytes,
		maxResponseBytes:   cfg.MaxResponseBytes,
	}
}

// MaxStreamLineBytes returns the configured provider-level SSE/NDJSON max line
// length in bytes (0 means use the 8 MiB scanner default).
func (c *Client) MaxStreamLineBytes() int {
	if c == nil {
		return 0
	}
	return c.maxStreamLineBytes
}

// ResolveStreamLineLimit returns the effective max line length in bytes,
// preferring a positive per-call override over the provider-level limit
// (0 falls back to the scanner's 8 MiB default).
func ResolveStreamLineLimit(callLimit, clientLimit int) int {
	if callLimit > 0 {
		return callLimit
	}
	if clientLimit > 0 {
		return clientLimit
	}
	return 0
}

// HasHeader reports whether the client's default headers contain key (case-insensitive).
func (c *Client) HasHeader(key string) bool {
	for k := range c.headers {
		if strings.EqualFold(k, key) {
			return true
		}
	}
	return false
}

// BaseURL returns the normalized base URL (without trailing slash).
func (c *Client) BaseURL() string {
	return c.baseURL
}

// URL joins path onto the client's base URL.
func (c *Client) URL(path string) string {
	if strings.HasPrefix(path, "http://") || strings.HasPrefix(path, "https://") {
		return path
	}
	if !strings.HasPrefix(path, "/") {
		path = "/" + path
	}
	return c.baseURL + path
}

// DefaultMaxResponseBytes is the default cap on a successful non-stream response
// body (64 MiB; embedding batches can be large).
const DefaultMaxResponseBytes int64 = 64 << 20

// PreResponseError marks a transport failure that happened before any response
// byte was received (dial, TLS, stale keep-alive connection, reset while
// waiting for headers). Nothing of the response was consumed, so callers may
// safely retry the request. Error() and the unwrap chain are those of Err.
type PreResponseError struct{ Err error }

func (e *PreResponseError) Error() string { return e.Err.Error() }

// Unwrap returns the underlying transport error.
func (e *PreResponseError) Unwrap() error { return e.Err }

// DoJSON sends a JSON request, reads the full response body, classifies HTTP errors,
// and returns the raw response body, redacted headers, and serialized request body.
func (c *Client) DoJSON(
	ctx context.Context,
	provider, modelID, method, url string,
	payload any,
	headers ...map[string]string,
) (respBody []byte, respHeaders http.Header, reqBody []byte, err error) {
	resp, reqRaw, err := c.DoStream(ctx, provider, modelID, method, url, payload, headers...)
	if err != nil {
		return nil, nil, reqRaw, err
	}
	defer resp.Body.Close()

	limit := c.maxResponseBytes
	if limit <= 0 {
		limit = DefaultMaxResponseBytes
	}
	body, readErr := io.ReadAll(io.LimitReader(resp.Body, limit+1))
	if readErr != nil {
		return nil, RedactHeaders(resp.Header), reqRaw, fmt.Errorf("%s: read response body: %w", provider, readErr)
	}
	if int64(len(body)) > limit {
		return nil, RedactHeaders(resp.Header), reqRaw, &spec.InvalidResponseError{
			Provider:   provider,
			ModelID:    modelID,
			StatusCode: resp.StatusCode,
			Message:    fmt.Sprintf("response body exceeds %d bytes (configure WithMaxResponseBytes to increase)", limit),
		}
	}
	return body, RedactHeaders(resp.Header), reqRaw, nil
}

// DoStream sends a JSON request and returns the open *http.Response for streaming
// when status is 2xx. On non-2xx status, it reads and closes resp.Body and returns
// a classified error from spec.
func (c *Client) DoStream(
	ctx context.Context,
	provider, modelID, method, url string,
	payload any,
	headers ...map[string]string,
) (*http.Response, []byte, error) {
	var reqBody []byte
	var bodyReader io.Reader
	if payload != nil {
		b, err := json.Marshal(payload)
		if err != nil {
			return nil, nil, fmt.Errorf("%s: marshal request: %w", provider, err)
		}
		reqBody = b
		bodyReader = bytes.NewReader(b)
	}

	req, err := http.NewRequestWithContext(ctx, method, url, bodyReader)
	if err != nil {
		return nil, reqBody, fmt.Errorf("%s: build request: %w", provider, err)
	}
	if payload != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	if c.userAgent != "" {
		req.Header.Set("User-Agent", c.userAgent)
	}
	for k, v := range c.headers {
		req.Header.Set(k, v)
	}
	for _, hm := range headers {
		for k, v := range hm {
			req.Header.Set(k, v)
		}
	}

	resp, err := c.httpClient.Do(req)
	if err != nil {
		if ctx.Err() != nil {
			return nil, reqBody, err
		}
		return nil, reqBody, &PreResponseError{Err: err}
	}

	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		body, _ := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
		_ = resp.Body.Close()
		return nil, reqBody, ClassifyHTTPError(provider, modelID, resp, body)
	}
	return resp, reqBody, nil
}

// SensitiveHeaders lists lowercase header names scrubbed from captured errors and cassettes.
var sensitiveHeaders = map[string]bool{
	"authorization":       true,
	"proxy-authorization": true,
	"x-api-key":           true,
	"x-goog-api-key":      true,
	"api-key":             true,
	"cookie":              true,
	"set-cookie":          true,
}

// RedactHeaders returns a copy of h with sensitive credential headers replaced by "REDACTED".
func RedactHeaders(h http.Header) http.Header {
	if h == nil {
		return nil
	}
	out := make(http.Header, len(h))
	for k, vals := range h {
		if sensitiveHeaders[strings.ToLower(k)] {
			out[k] = []string{"REDACTED"}
			continue
		}
		cp := make([]string, len(vals))
		copy(cp, vals)
		out[k] = cp
	}
	return out
}
