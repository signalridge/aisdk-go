package httpx_test

import (
	"context"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/signalridge/aisdk-go/internal/httpx"
	"github.com/signalridge/aisdk-go/spec"
)

type roundTripFunc func(*http.Request) (*http.Response, error)

func (f roundTripFunc) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

func TestRequestHookVetoBlocksBeforeTransport(t *testing.T) {
	transportCalled := false
	rt := roundTripFunc(func(r *http.Request) (*http.Response, error) {
		transportCalled = true
		return &http.Response{StatusCode: 200, Body: io.NopCloser(strings.NewReader(`{}`))}, nil
	})

	c := httpx.NewClient(httpx.Config{
		HTTPClient: &http.Client{Transport: rt},
		BaseURL:    "https://api.example.com/v1",
		RequestHook: func(_ context.Context, req *http.Request) error {
			if req.URL.Hostname() != "localhost" {
				return spec.ErrInvalidRequest
			}
			return nil
		},
	})

	_, _, _, err := c.DoJSON(context.Background(), "test", "m1", http.MethodPost, c.URL("/chat"), map[string]any{"x": 1})
	if !errors.Is(err, spec.ErrInvalidRequest) {
		t.Fatalf("expected ErrInvalidRequest from RequestHook, got %v", err)
	}
	if transportCalled {
		t.Fatal("RoundTripper must not be called when RequestHook vetoes request")
	}
}

func TestParseRetryAfter(t *testing.T) {
	now := time.Date(2026, 12, 6, 12, 0, 0, 0, time.UTC)

	h1 := http.Header{}
	h1.Set("retry-after-ms", "1500")
	d, _ := httpx.ParseRetryAfter(h1, now)
	if d != 1500*time.Millisecond {
		t.Errorf("retry-after-ms: got %s, want 1.5s", d)
	}

	h2 := http.Header{}
	h2.Set("Retry-After", "12")
	d, _ = httpx.ParseRetryAfter(h2, now)
	if d != 12*time.Second {
		t.Errorf("Retry-After seconds: got %s, want 12s", d)
	}

	h3 := http.Header{}
	h3.Set("Retry-After", now.Add(30*time.Second).Format(http.TimeFormat))
	d, _ = httpx.ParseRetryAfter(h3, now)
	if d != 30*time.Second {
		t.Errorf("Retry-After HTTP-date: got %s, want 30s", d)
	}

	h4 := http.Header{}
	h4.Set("x-ratelimit-reset-requests", "2s")
	d, _ = httpx.ParseRetryAfter(h4, now)
	if d != 2*time.Second {
		t.Errorf("x-ratelimit-reset-requests: got %s, want 2s", d)
	}

	h5 := http.Header{}
	h5.Set("anthropic-ratelimit-requests-reset", now.Add(10*time.Second).Format(time.RFC3339))
	d, _ = httpx.ParseRetryAfter(h5, now)
	if d != 10*time.Second {
		t.Errorf("anthropic reset: got %s, want 10s", d)
	}
}

func TestClassifyHTTPErrorMatrix(t *testing.T) {
	cases := []struct {
		name      string
		provider  string
		status    int
		headers   map[string]string
		body      string
		wantIs    error
		retryable bool
	}{
		{
			name:      "openai 429 rate limit with retry-after",
			provider:  "openai",
			status:    429,
			headers:   map[string]string{"Retry-After": "3", "x-request-id": "req_1"},
			body:      `{"error":{"message":"Rate limit reached","type":"tokens","code":"rate_limit_exceeded"}}`,
			wantIs:    spec.ErrRateLimit,
			retryable: true,
		},
		{
			name:      "openai 401 auth",
			provider:  "openai",
			status:    401,
			body:      `{"error":{"message":"Incorrect API key","code":"invalid_api_key"}}`,
			wantIs:    spec.ErrAuth,
			retryable: false,
		},
		{
			name:      "openai 400 context length",
			provider:  "openai",
			status:    400,
			body:      `{"error":{"message":"This model's maximum context length is 128000 tokens.","code":"context_length_exceeded"}}`,
			wantIs:    spec.ErrContextLength,
			retryable: false,
		},
		{
			name:      "anthropic 400 prompt too long",
			provider:  "anthropic",
			status:    400,
			body:      `{"type":"error","error":{"type":"invalid_request_error","message":"prompt is too long: 210000 tokens > 200000 maximum"}}`,
			wantIs:    spec.ErrContextLength,
			retryable: false,
		},
		{
			name:      "anthropic 529 overloaded",
			provider:  "anthropic",
			status:    529,
			body:      `{"type":"error","error":{"type":"overloaded_error","message":"Overloaded"}}`,
			wantIs:    spec.ErrOverloaded,
			retryable: true,
		},
		{
			name:      "gemini 400 content policy",
			provider:  "gemini",
			status:    400,
			body:      `{"error":{"code":400,"message":"Request blocked by safety filter","status":"INVALID_ARGUMENT"}}`,
			wantIs:    spec.ErrContentFilter,
			retryable: false,
		},
		{
			name:      "ollama 404 model not found",
			provider:  "ollama",
			status:    404,
			body:      `{"error":"model 'nope' not found"}`,
			wantIs:    spec.ErrModelNotFound,
			retryable: false,
		},
		{
			name:      "500 server error retryable",
			provider:  "openai",
			status:    500,
			body:      `internal server error`,
			wantIs:    spec.ErrAPI,
			retryable: true,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			h := http.Header{}
			for k, v := range tc.headers {
				h.Set(k, v)
			}
			resp := &http.Response{StatusCode: tc.status, Header: h}
			err := httpx.ClassifyHTTPError(tc.provider, "m1", resp, []byte(tc.body))
			if !errors.Is(err, tc.wantIs) {
				t.Fatalf("errors.Is(%v, %v) = false", err, tc.wantIs)
			}
			var apiErr *spec.APIError
			if !errors.As(err, &apiErr) {
				t.Fatalf("expected *spec.APIError, got %T", err)
			}
			if apiErr.Retryable != tc.retryable {
				t.Errorf("Retryable = %v, want %v", apiErr.Retryable, tc.retryable)
			}
			if tc.wantIs == spec.ErrRateLimit {
				var rl *spec.RateLimitError
				if !errors.As(err, &rl) || rl.RetryAfter != 3*time.Second {
					t.Errorf("expected RateLimitError with RetryAfter=3s, got %+v", rl)
				}
			}
		})
	}
}

func TestRedactHeaders(t *testing.T) {
	h := http.Header{
		"Authorization":  {"Bearer sk-secret"},
		"X-Api-Key":      {"ant-secret"},
		"X-Goog-Api-Key": {"AIza-secret"},
		"Content-Type":   {"application/json"},
	}
	red := httpx.RedactHeaders(h)
	for _, k := range []string{"Authorization", "X-Api-Key", "X-Goog-Api-Key"} {
		if got := red.Get(k); got != "REDACTED" {
			t.Errorf("%s = %q, want REDACTED", k, got)
		}
	}
	if red.Get("Content-Type") != "application/json" {
		t.Errorf("Content-Type unexpectedly altered: %q", red.Get("Content-Type"))
	}
	if httpx.RedactHeaders(nil) != nil {
		t.Error("expected nil for nil headers")
	}
}

func TestClientSuccessAndHelpers(t *testing.T) {
	if httpx.DefaultHTTPClient() == nil {
		t.Fatal("DefaultHTTPClient returned nil")
	}
	rt := roundTripFunc(func(r *http.Request) (*http.Response, error) {
		if r.Header.Get("X-Default") != "1" || r.Header.Get("X-Extra") != "2" {
			t.Errorf("missing merged headers: %v", r.Header)
		}
		return &http.Response{
			StatusCode: 200,
			Header:     http.Header{"Content-Type": {"application/json"}},
			Body:       io.NopCloser(strings.NewReader(`{"ok":true}`)),
		}, nil
	})
	c := httpx.NewClient(httpx.Config{
		HTTPClient: &http.Client{Transport: rt},
		BaseURL:    "https://api.example.com/v1/",
		Headers:    map[string]string{"X-Default": "1"},
	})
	if c.BaseURL() != "https://api.example.com/v1" {
		t.Errorf("BaseURL=%q", c.BaseURL())
	}
	if c.URL("chat") != "https://api.example.com/v1/chat" || c.URL("https://other/x") != "https://other/x" {
		t.Errorf("URL helper broken")
	}
	body, _, _, err := c.DoJSON(context.Background(), "p", "m", http.MethodPost, c.URL("/chat"), map[string]int{"a": 1}, map[string]string{"X-Extra": "2"})
	if err != nil || string(body) != `{"ok":true}` {
		t.Fatalf("DoJSON failed: body=%q err=%v", string(body), err)
	}

	// Non-2xx error via DoJSON + numeric error code + 400 invalid request + 502 bad gateway
	rtErr := roundTripFunc(func(r *http.Request) (*http.Response, error) {
		return &http.Response{
			StatusCode: 400,
			Header:     http.Header{},
			Body:       io.NopCloser(strings.NewReader(`{"code":400,"detail":"bad param"}`)),
		}, nil
	})
	ce := httpx.NewClient(httpx.Config{HTTPClient: &http.Client{Transport: rtErr}, BaseURL: "https://x"})
	_, _, _, err = ce.DoJSON(context.Background(), "p", "m", http.MethodPost, ce.URL("/chat"), nil)
	if !errors.Is(err, spec.ErrInvalidRequest) {
		t.Fatalf("expected ErrInvalidRequest, got %v", err)
	}
	d, _ := httpx.ParseRetryAfter(nil, time.Now())
	if d != 0 {
		t.Errorf("expected 0 for nil headers")
	}

	// Default and custom User-Agent headers
	var gotUA string
	rtUA := roundTripFunc(func(r *http.Request) (*http.Response, error) {
		gotUA = r.Header.Get("User-Agent")
		return &http.Response{StatusCode: 200, Header: http.Header{}, Body: io.NopCloser(strings.NewReader(`{}`))}, nil
	})
	cDef := httpx.NewClient(httpx.Config{HTTPClient: &http.Client{Transport: rtUA}, BaseURL: "https://x"})
	_, _, _, _ = cDef.DoJSON(context.Background(), "p", "m", http.MethodPost, cDef.URL("/chat"), map[string]int{"a": 1})
	if gotUA != httpx.DefaultUserAgent {
		t.Errorf("default User-Agent=%q, want %q", gotUA, httpx.DefaultUserAgent)
	}
	cApp := httpx.NewClient(httpx.Config{HTTPClient: &http.Client{Transport: rtUA}, BaseURL: "https://x", UserAgent: "myapp/0.2.0"})
	_, _, _, _ = cApp.DoJSON(context.Background(), "p", "m", http.MethodPost, cApp.URL("/chat"), map[string]int{"a": 1})
	if gotUA != "myapp/0.2.0" {
		t.Errorf("custom User-Agent=%q, want myapp/0.2.0", gotUA)
	}

	// HTTP 400 "Request is missing x-opencode-session" -> *spec.MissingSessionError
	respMS := &http.Response{StatusCode: http.StatusBadRequest, Header: http.Header{}}
	msErr := httpx.ClassifyHTTPError("opencodego", "kimi-k2.5", respMS, []byte(`{"error":{"message":"Request is missing x-opencode-session"}}`))
	var typedMS *spec.MissingSessionError
	if !errors.Is(msErr, spec.ErrMissingSession) || !errors.Is(msErr, spec.ErrInvalidRequest) || !errors.As(msErr, &typedMS) {
		t.Fatalf("expected MissingSessionError, got %T: %v", msErr, msErr)
	}
	if typedMS.Header != "x-opencode-session" || typedMS.Retryable {
		t.Fatalf("unexpected MissingSessionError fields: header=%q retryable=%v", typedMS.Header, typedMS.Retryable)
	}
}

// TestRedirectPolicyAndStickyCredentialStrip verifies that:
//   - Cross-origin redirects (including 307 with POST body) are refused by default.
//   - When AllowCrossOriginRedirects is enabled, RequestHook runs once per hop and
//     sensitive headers (x-api-key, x-goog-api-key, Authorization, Api-Key) are
//     stripped relative to via[0] and remain stripped stickily across 2-hop chains
//     (both A -> B -> B/final and A -> B -> A/final).
//   - Same-origin redirects succeed by default and preserve credentials.
func TestRedirectPolicyAndStickyCredentialStrip(t *testing.T) {
	var evilHits int
	var evilHop1Headers, evilHop2Headers http.Header
	var originBounceHeaders http.Header

	var originSrv *httptest.Server
	evilSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		evilHits++
		switch r.URL.Path {
		case "/hop1-to-evil2":
			evilHop1Headers = r.Header.Clone()
			http.Redirect(w, r, "/hop2-evil-final", http.StatusTemporaryRedirect)
			return
		case "/hop2-evil-final":
			evilHop2Headers = r.Header.Clone()
			w.WriteHeader(http.StatusOK)
			_, _ = w.Write([]byte(`{"ok":true}`))
			return
		case "/hop1-bounce-origin":
			evilHop1Headers = r.Header.Clone()
			http.Redirect(w, r, originSrv.URL+"/bounced-final", http.StatusTemporaryRedirect)
			return
		default:
			evilHop1Headers = r.Header.Clone()
			w.WriteHeader(http.StatusOK)
			_, _ = w.Write([]byte(`{"leaked":true}`))
		}
	}))
	defer evilSrv.Close()

	originSrv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/redirect-evil":
			http.Redirect(w, r, evilSrv.URL+"/steal", http.StatusTemporaryRedirect)
		case "/redirect-2hop-stay-evil":
			http.Redirect(w, r, evilSrv.URL+"/hop1-to-evil2", http.StatusTemporaryRedirect)
		case "/redirect-2hop-bounce":
			http.Redirect(w, r, evilSrv.URL+"/hop1-bounce-origin", http.StatusTemporaryRedirect)
		case "/bounced-final":
			originBounceHeaders = r.Header.Clone()
			w.WriteHeader(http.StatusOK)
			_, _ = w.Write([]byte(`{"bounced":true}`))
		case "/redirect-same":
			http.Redirect(w, r, "/final", http.StatusTemporaryRedirect)
		default:
			w.WriteHeader(http.StatusOK)
			_, _ = w.Write([]byte(`{"ok":true,"key":"` + r.Header.Get("X-Api-Key") + `"}`))
		}
	}))
	defer originSrv.Close()

	allowedHost := strings.TrimPrefix(originSrv.URL, "http://")

	// 1. Default policy refuses cross-origin 307 redirects even without a RequestHook
	// (prevents forwarding the prompt body or credentials to a foreign origin).
	cDefaultRefuse := httpx.NewClient(httpx.Config{
		BaseURL: originSrv.URL,
		Headers: map[string]string{"X-Api-Key": "super-secret"},
	})
	_, _, _, err := cDefaultRefuse.DoJSON(context.Background(), "anthropic", "m1", http.MethodPost, cDefaultRefuse.URL("/redirect-evil"), map[string]string{"prompt": "secret"})
	if !errors.Is(err, spec.ErrInvalidRequest) {
		t.Fatalf("default policy: expected ErrInvalidRequest on cross-origin 307, got %v", err)
	}
	if evilHits != 0 {
		t.Fatalf("default policy: evil server received %d hits, want 0", evilHits)
	}

	// Default policy also applies to caller-injected *http.Client without mutating it.
	injectedDefault := &http.Client{Transport: http.DefaultTransport}
	cInjDefault := httpx.NewClient(httpx.Config{
		HTTPClient: injectedDefault,
		BaseURL:    originSrv.URL,
		Headers:    map[string]string{"Authorization": "Bearer secret"},
	})
	_, _, _, err = cInjDefault.DoJSON(context.Background(), "openai", "m1", http.MethodPost, cInjDefault.URL("/redirect-evil"), map[string]string{"prompt": "secret"})
	if !errors.Is(err, spec.ErrInvalidRequest) {
		t.Fatalf("injected default policy: expected ErrInvalidRequest, got %v", err)
	}
	if evilHits != 0 {
		t.Fatalf("injected default policy: evil server received %d hits, want 0", evilHits)
	}
	if injectedDefault.CheckRedirect != nil {
		t.Fatal("NewClient must not mutate caller-injected *http.Client")
	}

	// 2. When AllowCrossOriginRedirects is opted in, RequestHook still runs on every hop and can veto.
	var seenHosts []string
	cOptInVeto := httpx.NewClient(httpx.Config{
		BaseURL:                   originSrv.URL,
		Headers:                   map[string]string{"X-Api-Key": "super-secret"},
		AllowCrossOriginRedirects: true,
		RequestHook: func(_ context.Context, req *http.Request) error {
			seenHosts = append(seenHosts, req.URL.Host)
			if req.URL.Host != allowedHost {
				return spec.ErrInvalidRequest
			}
			return nil
		},
	})
	_, _, _, err = cOptInVeto.DoJSON(context.Background(), "anthropic", "m1", http.MethodPost, cOptInVeto.URL("/redirect-evil"), map[string]string{"prompt": "secret"})
	if !errors.Is(err, spec.ErrInvalidRequest) {
		t.Fatalf("opt-in hook veto: expected ErrInvalidRequest, got %v", err)
	}
	if evilHits != 0 {
		t.Fatalf("opt-in hook veto: evil server received %d hits, want 0", evilHits)
	}
	if len(seenHosts) != 2 || seenHosts[0] != allowedHost || seenHosts[1] == allowedHost {
		t.Fatalf("opt-in hook veto: expected hook on both hops, got %v", seenHosts)
	}

	// 3. 2-hop chain A -> B -> B/final with AllowCrossOriginRedirects:
	// x-api-key, x-goog-api-key, and Authorization must be stripped on BOTH hops.
	secretHeaders := map[string]string{
		"X-Api-Key":      "ant-secret",
		"X-Goog-Api-Key": "goog-secret",
		"Authorization":  "Bearer sk-secret",
		"Api-Key":        "generic-secret",
	}
	cAllow := httpx.NewClient(httpx.Config{
		BaseURL:                   originSrv.URL,
		Headers:                   secretHeaders,
		AllowCrossOriginRedirects: true,
	})
	_, _, _, err = cAllow.DoJSON(context.Background(), "openai", "m1", http.MethodPost, cAllow.URL("/redirect-2hop-stay-evil"), map[string]string{"prompt": "hi"})
	if err != nil {
		t.Fatalf("2-hop A->B->B redirect failed: %v", err)
	}
	if evilHits != 2 {
		t.Fatalf("expected 2 hits on target server for 2-hop chain, got %d", evilHits)
	}
	for _, h := range []string{"X-Api-Key", "X-Goog-Api-Key", "Authorization", "Api-Key"} {
		if got := evilHop1Headers.Get(h); got != "" {
			t.Errorf("2-hop A->B->B hop1 leaked %s=%q", h, got)
		}
		if got := evilHop2Headers.Get(h); got != "" {
			t.Errorf("2-hop A->B->B hop2 leaked %s=%q", h, got)
		}
	}

	// 4. 2-hop bounce chain A -> B -> A/final with AllowCrossOriginRedirects:
	// credential strip must remain sticky even when B redirects back to origin A.
	evilHop1Headers = nil
	originBounceHeaders = nil
	_, _, _, err = cAllow.DoJSON(context.Background(), "openai", "m1", http.MethodPost, cAllow.URL("/redirect-2hop-bounce"), map[string]string{"prompt": "hi"})
	if err != nil {
		t.Fatalf("2-hop A->B->A bounce redirect failed: %v", err)
	}
	for _, h := range []string{"X-Api-Key", "X-Goog-Api-Key", "Authorization", "Api-Key"} {
		if got := evilHop1Headers.Get(h); got != "" {
			t.Errorf("2-hop A->B->A hop1 leaked %s=%q", h, got)
		}
		if got := originBounceHeaders.Get(h); got != "" {
			t.Errorf("2-hop A->B->A hop2 (bounce back to origin) leaked %s=%q; strip must stay sticky", h, got)
		}
	}

	// 5. Same-origin redirect succeeds by default, preserves auth header, and runs hook once per hop.
	seenHosts = nil
	cSame := httpx.NewClient(httpx.Config{
		BaseURL: originSrv.URL,
		Headers: map[string]string{"X-Api-Key": "same-origin-key"},
		RequestHook: func(_ context.Context, req *http.Request) error {
			seenHosts = append(seenHosts, req.URL.Path)
			return nil
		},
	})
	body, _, _, err := cSame.DoJSON(context.Background(), "anthropic", "m1", http.MethodPost, cSame.URL("/redirect-same"), map[string]string{"prompt": "hi"})
	if err != nil {
		t.Fatalf("same-origin redirect failed: %v", err)
	}
	if !strings.Contains(string(body), `"key":"same-origin-key"`) {
		t.Fatalf("same-origin redirect lost auth header: %s", string(body))
	}
	if len(seenHosts) != 2 || seenHosts[0] != "/redirect-same" || seenHosts[1] != "/final" {
		t.Fatalf("expected hook once on each same-origin hop, got %v", seenHosts)
	}
}

// TestRequestHookInvokedOncePerHopWithClientTimeout verifies that RequestHook is
// called exactly once per HTTP hop even when the caller injects an *http.Client
// with a non-zero Timeout (where net/http clones *http.Request per attempt).
func TestRequestHookInvokedOncePerHopWithClientTimeout(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/direct":
			w.WriteHeader(http.StatusOK)
			_, _ = w.Write([]byte(`{"ok":true}`))
		case "/hop1":
			http.Redirect(w, r, "/hop2", http.StatusTemporaryRedirect)
		case "/hop2":
			http.Redirect(w, r, "/final", http.StatusTemporaryRedirect)
		default:
			w.WriteHeader(http.StatusOK)
			_, _ = w.Write([]byte(`{"ok":true}`))
		}
	}))
	defer srv.Close()

	var calls []string
	injected := &http.Client{
		Timeout:   5 * time.Second,
		Transport: http.DefaultTransport,
	}
	c := httpx.NewClient(httpx.Config{
		HTTPClient: injected,
		BaseURL:    srv.URL,
		RequestHook: func(_ context.Context, req *http.Request) error {
			calls = append(calls, req.URL.Path)
			return nil
		},
	})

	// Direct request (1 hop): hook must fire exactly once.
	if _, _, _, err := c.DoJSON(context.Background(), "openai", "m1", http.MethodPost, c.URL("/direct"), map[string]int{"x": 1}); err != nil {
		t.Fatalf("direct request with Timeout failed: %v", err)
	}
	if len(calls) != 1 || calls[0] != "/direct" {
		t.Fatalf("direct request with Timeout: expected 1 hook call [/direct], got %v", calls)
	}

	// 2-hop redirect chain (3 hops total): hook must fire exactly 3 times.
	calls = nil
	if _, _, _, err := c.DoJSON(context.Background(), "openai", "m1", http.MethodPost, c.URL("/hop1"), map[string]int{"x": 1}); err != nil {
		t.Fatalf("redirect chain with Timeout failed: %v", err)
	}
	if len(calls) != 3 || calls[0] != "/hop1" || calls[1] != "/hop2" || calls[2] != "/final" {
		t.Fatalf("redirect chain with Timeout: expected 3 hook calls [/hop1 /hop2 /final], got %v", calls)
	}
}

type blockingStreamBody struct {
	readCalled bool
	closed     bool
	unblock    chan struct{}
}

func newBlockingStreamBody() *blockingStreamBody {
	return &blockingStreamBody{unblock: make(chan struct{})}
}

func (b *blockingStreamBody) Read([]byte) (int, error) {
	b.readCalled = true
	<-b.unblock
	return 0, io.EOF
}

func (b *blockingStreamBody) Close() error {
	if !b.closed {
		b.closed = true
		close(b.unblock)
	}
	return nil
}

func TestStreamContentTypeValidationNonBlocking(t *testing.T) {
	for _, ct := range []string{"text/html", "text/html; charset=utf-8", "text/xml", "application/xml"} {
		for _, isNDJSON := range []bool{false, true} {
			body := newBlockingStreamBody()
			resp := &http.Response{
				StatusCode: 200,
				Header:     http.Header{"Content-Type": {ct}},
				Body:       body,
			}
			done := make(chan error, 1)
			go func() {
				if isNDJSON {
					done <- httpx.ValidateNDJSONContentType("ollama", "m1", resp)
				} else {
					done <- httpx.ValidateSSEContentType("openai", "m1", resp)
				}
			}()
			select {
			case err := <-done:
				if !errors.Is(err, spec.ErrInvalidResponse) {
					t.Fatalf("ct=%q ndjson=%v: expected ErrInvalidResponse, got %v", ct, isNDJSON, err)
				}
				if body.readCalled {
					t.Fatalf("ct=%q ndjson=%v: must not read live body", ct, isNDJSON)
				}
				if !body.closed {
					t.Fatalf("ct=%q ndjson=%v: must close body on rejection", ct, isNDJSON)
				}
			case <-time.After(200 * time.Millisecond):
				_ = body.Close()
				t.Fatalf("ct=%q ndjson=%v: validation blocked on held-open body", ct, isNDJSON)
			}
		}
	}

	for _, ct := range []string{"", "application/json", "text/plain", "text/plain; charset=utf-8", "application/octet-stream", "text/event-stream", "application/x-ndjson"} {
		body := newBlockingStreamBody()
		resp := &http.Response{
			StatusCode: 200,
			Header:     http.Header{},
			Body:       body,
		}
		if ct != "" {
			resp.Header.Set("Content-Type", ct)
		}
		if err := httpx.ValidateSSEContentType("openai", "m1", resp); err != nil {
			t.Fatalf("SSE ct=%q unexpectedly rejected: %v", ct, err)
		}
		if err := httpx.ValidateNDJSONContentType("ollama", "m1", resp); err != nil {
			t.Fatalf("NDJSON ct=%q unexpectedly rejected: %v", ct, err)
		}
		if body.readCalled || body.closed {
			t.Fatalf("ct=%q: allowed header must neither read nor close body", ct)
		}
	}
}

func TestDoJSONCapsSuccessfulBody(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_, _ = w.Write([]byte(strings.Repeat("x", 100)))
	}))
	defer srv.Close()

	small := httpx.NewClient(httpx.Config{BaseURL: srv.URL, MaxResponseBytes: 50})
	_, _, _, err := small.DoJSON(context.Background(), "p", "m", http.MethodPost, srv.URL+"/x", map[string]any{})
	var inv *spec.InvalidResponseError
	if !errors.As(err, &inv) {
		t.Fatalf("expected InvalidResponseError for oversized body, got %T: %v", err, err)
	}

	exact := httpx.NewClient(httpx.Config{BaseURL: srv.URL, MaxResponseBytes: 100})
	body, _, _, err := exact.DoJSON(context.Background(), "p", "m", http.MethodPost, srv.URL+"/x", map[string]any{})
	if err != nil || len(body) != 100 {
		t.Fatalf("body at exactly the cap must succeed: len=%d err=%v", len(body), err)
	}

	def := httpx.NewClient(httpx.Config{BaseURL: srv.URL})
	if _, _, _, err := def.DoJSON(context.Background(), "p", "m", http.MethodPost, srv.URL+"/x", map[string]any{}); err != nil {
		t.Fatalf("default cap must allow small bodies: %v", err)
	}
	if httpx.DefaultMaxResponseBytes < 16<<20 {
		t.Fatalf("default cap too small: %d", httpx.DefaultMaxResponseBytes)
	}
}
