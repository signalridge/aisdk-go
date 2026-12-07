package vcr

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"sync"
	"sync/atomic"

	"github.com/signalridge/aisdk-go/internal/httpx"
)

// Mode selects replay (default, offline) or record (live upstream + save cassette).
type Mode int

const (
	ModeReplay Mode = iota
	ModeRecord
)

// Cassette is the on-disk JSON representation of recorded HTTP interactions.
type Cassette struct {
	Version      int           `json:"version"`
	Interactions []Interaction `json:"interactions"`
}

// Interaction pairs a single HTTP request with its HTTP response.
type Interaction struct {
	Request  RecordedRequest  `json:"request"`
	Response RecordedResponse `json:"response"`
}

// RecordedRequest stores the redacted HTTP request.
type RecordedRequest struct {
	Method  string          `json:"method"`
	URL     string          `json:"url"`
	Headers http.Header     `json:"headers,omitempty"`
	Body    json.RawMessage `json:"body,omitempty"`
}

// RecordedResponse stores the redacted HTTP response.
type RecordedResponse struct {
	Status  int         `json:"status"`
	Headers http.Header `json:"headers,omitempty"`
	Body    string      `json:"body"`
}

// Recorder implements http.RoundTripper for deterministic record/replay testing.
type Recorder struct {
	mu           sync.Mutex
	path         string
	mode         Mode
	real         http.RoundTripper
	cassette     Cassette
	cursor       int
	chunkSize    int // Optional simulated chunk size when replaying streaming bodies
	bodiesOpened atomic.Int64
	bodiesClosed atomic.Int64
}

// Option customizes a Recorder.
type Option func(*Recorder)

// WithChunkSize splits replayed response body reads into at most n bytes per Read
// call, useful for exercising split-boundary SSE/NDJSON parsers.
func WithChunkSize(n int) Option {
	return func(r *Recorder) { r.chunkSize = n }
}

// WithRealTransport sets the upstream RoundTripper used in ModeRecord.
func WithRealTransport(rt http.RoundTripper) Option {
	return func(r *Recorder) { r.real = rt }
}

// New creates a VCR Recorder for cassettePath. In ModeReplay the cassette is loaded
// immediately and fails fast if absent.
func New(cassettePath string, mode Mode, opts ...Option) (*Recorder, error) {
	r := &Recorder{
		path:     cassettePath,
		mode:     mode,
		real:     http.DefaultTransport,
		cassette: Cassette{Version: 1},
	}
	for _, opt := range opts {
		opt(r)
	}
	if mode == ModeReplay {
		data, err := os.ReadFile(cassettePath)
		if err != nil {
			return nil, fmt.Errorf("vcr: read cassette %s: %w", cassettePath, err)
		}
		if err := json.Unmarshal(data, &r.cassette); err != nil {
			return nil, fmt.Errorf("vcr: decode cassette %s: %w", cassettePath, err)
		}
	}
	return r, nil
}

// Client returns an *http.Client backed by this VCR transport.
func (r *Recorder) Client() *http.Client {
	return &http.Client{Transport: r}
}

// RoundTrip implements http.RoundTripper.
func (r *Recorder) RoundTrip(req *http.Request) (*http.Response, error) {
	if r.mode == ModeRecord {
		return r.record(req)
	}
	return r.replay(req)
}

func (r *Recorder) replay(req *http.Request) (*http.Response, error) {
	var reqBody []byte
	if req.Body != nil {
		var err error
		reqBody, err = io.ReadAll(req.Body)
		_ = req.Body.Close()
		if err != nil {
			return nil, fmt.Errorf("vcr: read request body: %w", err)
		}
	}

	r.mu.Lock()
	if r.cursor >= len(r.cassette.Interactions) {
		r.mu.Unlock()
		return nil, fmt.Errorf("vcr: unexpected request #%d (%s %s); cassette %s only has %d interactions",
			r.cursor+1, req.Method, redactURL(req.URL.String()), r.path, len(r.cassette.Interactions))
	}
	inter := r.cassette.Interactions[r.cursor]
	r.cursor++
	chunkSize := r.chunkSize
	r.mu.Unlock()

	gotURL := redactURL(req.URL.String())
	if inter.Request.Method != req.Method || inter.Request.URL != gotURL {
		return nil, fmt.Errorf("vcr: request mismatch in %s:\n  want: %s %s\n  got:  %s %s",
			r.path, inter.Request.Method, inter.Request.URL, req.Method, gotURL)
	}
	if len(inter.Request.Body) > 0 && len(reqBody) > 0 {
		if !jsonEqual(inter.Request.Body, reqBody) {
			return nil, fmt.Errorf("vcr: request body mismatch in %s:\n  want: %s\n  got:  %s",
				r.path, string(inter.Request.Body), string(reqBody))
		}
	}

	hdr := make(http.Header, len(inter.Response.Headers))
	for k, v := range inter.Response.Headers {
		cp := make([]string, len(v))
		copy(cp, v)
		hdr[k] = cp
	}

	r.bodiesOpened.Add(1)
	body := &trackingBody{
		data:      []byte(inter.Response.Body),
		chunkSize: chunkSize,
		onClose:   func() { r.bodiesClosed.Add(1) },
	}
	return &http.Response{
		StatusCode: inter.Response.Status,
		Status:     fmt.Sprintf("%d %s", inter.Response.Status, http.StatusText(inter.Response.Status)),
		Header:     hdr,
		Body:       body,
		Request:    req,
	}, nil
}

func (r *Recorder) record(req *http.Request) (*http.Response, error) {
	var reqBody []byte
	if req.Body != nil {
		var err error
		reqBody, err = io.ReadAll(req.Body)
		_ = req.Body.Close()
		if err != nil {
			return nil, err
		}
		req.Body = io.NopCloser(bytes.NewReader(reqBody))
	}

	resp, err := r.real.RoundTrip(req)
	if err != nil {
		return nil, err
	}
	respBody, err := io.ReadAll(resp.Body)
	_ = resp.Body.Close()
	if err != nil {
		return nil, err
	}

	var jsonBody json.RawMessage
	if len(reqBody) > 0 && json.Valid(reqBody) {
		var buf bytes.Buffer
		if json.Compact(&buf, reqBody) == nil {
			jsonBody = buf.Bytes()
		}
	}

	inter := Interaction{
		Request: RecordedRequest{
			Method:  req.Method,
			URL:     redactURL(req.URL.String()),
			Headers: redactCassetteHeaders(req.Header),
			Body:    jsonBody,
		},
		Response: RecordedResponse{
			Status:  resp.StatusCode,
			Headers: redactCassetteHeaders(resp.Header),
			Body:    redactCassetteBody(string(respBody)),
		},
	}

	r.mu.Lock()
	r.cassette.Interactions = append(r.cassette.Interactions, inter)
	r.mu.Unlock()

	r.bodiesOpened.Add(1)
	resp.Body = &trackingBody{
		data:    respBody,
		onClose: func() { r.bodiesClosed.Add(1) },
	}
	return resp, nil
}

// Save writes the recorded cassette to disk (ModeRecord only).
func (r *Recorder) Save() error {
	if r.mode != ModeRecord {
		return nil
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	if err := os.MkdirAll(filepath.Dir(r.path), 0o755); err != nil {
		return err
	}
	b, err := json.MarshalIndent(r.cassette, "", "  ")
	if err != nil {
		return err
	}
	b = append(b, '\n')
	return os.WriteFile(r.path, b, 0o644)
}

// BodiesOpened returns how many HTTP response bodies were returned.
func (r *Recorder) BodiesOpened() int64 { return r.bodiesOpened.Load() }

// BodiesClosed returns how many returned HTTP response bodies were closed.
func (r *Recorder) BodiesClosed() int64 { return r.bodiesClosed.Load() }

// Remaining returns how many unconsumed interactions remain in replay mode.
func (r *Recorder) Remaining() int {
	r.mu.Lock()
	defer r.mu.Unlock()
	return len(r.cassette.Interactions) - r.cursor
}

type trackingBody struct {
	mu        sync.Mutex
	data      []byte
	pos       int
	chunkSize int
	closed    bool
	onClose   func()
}

func (b *trackingBody) Read(p []byte) (int, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.closed {
		return 0, io.ErrClosedPipe
	}
	if b.pos >= len(b.data) {
		return 0, io.EOF
	}
	n := len(b.data) - b.pos
	if n > len(p) {
		n = len(p)
	}
	if b.chunkSize > 0 && n > b.chunkSize {
		n = b.chunkSize
	}
	copy(p, b.data[b.pos:b.pos+n])
	b.pos += n
	return n, nil
}

// cassetteTraceHeaders lists lowercase request/response headers carrying
// account-traceable request, session, organization, or edge trace identifiers
// scrubbed when recording VCR cassettes.
var cassetteTraceHeaders = map[string]bool{
	"cf-ray":                    true,
	"cf-placement":              true,
	"date":                      true,
	"x-opencode-log-id":         true,
	"x-opencode-session":        true,
	"x-request-id":              true,
	"request-id":                true,
	"x-trace-id":                true,
	"traceparent":               true,
	"tracestate":                true,
	"x-amzn-requestid":          true,
	"x-amz-request-id":          true,
	"x-cloud-trace-context":     true,
	"x-correlation-id":          true,
	"anthropic-organization-id": true,
	"openai-organization":       true,
	"openai-project":            true,
}

func redactCassetteHeaders(h http.Header) http.Header {
	out := httpx.RedactHeaders(h)
	for k := range out {
		if cassetteTraceHeaders[strings.ToLower(k)] {
			out[k] = []string{"REDACTED"}
		}
	}
	return out
}

var (
	cassetteBodyIDRe         = regexp.MustCompile(`\b(?:gw-[A-Za-z0-9_-]{6,}|chatcmpl-[A-Za-z0-9_-]{8,}|msg_[A-Za-z0-9_-]{8,}|resp_[A-Za-z0-9_-]{8,})\b`)
	cassetteBodyHexIDRe      = regexp.MustCompile(`"id"\s*:\s*"[0-9a-f]{24,}"`)
	cassetteBodyResponseIDRe = regexp.MustCompile(`"responseId"\s*:\s*"[A-Za-z0-9_-]{12,}"`)
	cassetteBodyCreatedRe    = regexp.MustCompile(`"(created(?:_at)?|completed_at)"\s*:\s*[0-9]{9,}`)
	cassetteBodyCreateTimeRe = regexp.MustCompile(`"createTime"\s*:\s*"[0-9]{4}-[0-9]{2}-[0-9]{2}T[^"]+"`)
)

func redactCassetteBody(body string) string {
	s := cassetteBodyIDRe.ReplaceAllString(body, "REDACTED")
	s = cassetteBodyHexIDRe.ReplaceAllString(s, `"id":"REDACTED"`)
	s = cassetteBodyResponseIDRe.ReplaceAllString(s, `"responseId":"REDACTED"`)
	s = cassetteBodyCreatedRe.ReplaceAllString(s, `"$1":0`)
	s = cassetteBodyCreateTimeRe.ReplaceAllString(s, `"createTime":"1970-01-01T00:00:00Z"`)
	return s
}

func (b *trackingBody) Close() error {
	b.mu.Lock()
	already := b.closed
	b.closed = true
	b.mu.Unlock()
	if !already && b.onClose != nil {
		b.onClose()
	}
	return nil
}

var sensitiveQueryParams = map[string]bool{
	"key":     true,
	"api_key": true,
	"apikey":  true,
	"token":   true,
}

func redactURL(raw string) string {
	u, err := url.Parse(raw)
	if err != nil {
		return raw
	}
	q := u.Query()
	changed := false
	for k := range q {
		if sensitiveQueryParams[strings.ToLower(k)] {
			q.Set(k, "REDACTED")
			changed = true
		}
	}
	if changed {
		u.RawQuery = q.Encode()
	}
	return u.String()
}

func jsonEqual(a, b []byte) bool {
	var va, vb any
	if err := json.Unmarshal(a, &va); err != nil {
		return bytes.Equal(bytes.TrimSpace(a), bytes.TrimSpace(b))
	}
	if err := json.Unmarshal(b, &vb); err != nil {
		return false
	}
	ca, _ := json.Marshal(va)
	cb, _ := json.Marshal(vb)
	return bytes.Equal(ca, cb)
}
