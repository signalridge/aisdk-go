//go:build live

package openai_test

import (
	"context"
	"errors"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/signalridge/aisdk-go"
	"github.com/signalridge/aisdk-go/internal/uuidv7"
	"github.com/signalridge/aisdk-go/internal/vcr"
	"github.com/signalridge/aisdk-go/provider/openai"
	"github.com/signalridge/aisdk-go/spec"
)

const (
	openCodeGoResponsesBaseURL = "https://opencode.ai/inference/go/openai/v1"
	openCodeGoResponsesModel   = "gpt-5.6-luna"
)

func requireOpenCodeGoKey(t *testing.T) string {
	t.Helper()
	apiKey := strings.TrimSpace(os.Getenv("OPENCODE_GO_API_KEY"))
	if apiKey == "" {
		t.Skip("OPENCODE_GO_API_KEY not set; skipping live OpenCode Go Responses test")
	}
	return apiKey
}

func liveResponsesSetup(t *testing.T, cassetteName string, sendSession bool, extraOpts ...openai.Option) (*openai.Provider, func()) {
	t.Helper()
	apiKey := requireOpenCodeGoKey(t)

	opts := []openai.Option{
		openai.WithBaseURL(openCodeGoResponsesBaseURL),
		openai.WithAPIKey(apiKey),
		openai.WithUserAgent("aisdk-go-live-test/" + aisdk.Version),
	}
	if sendSession {
		opts = append(opts, openai.WithSessionHeader("x-opencode-session"))
	}

	cleanup := func() {}
	if os.Getenv("RECORD_CASSETTES") == "1" && cassetteName != "" {
		path := filepath.Join("..", "..", "testdata", "cassettes", "openai", cassetteName)
		rec, err := vcr.New(path, vcr.ModeRecord)
		if err != nil {
			t.Fatalf("vcr record init: %v", err)
		}
		opts = append(opts, openai.WithHTTPClient(rec.Client()))
		cleanup = func() {
			if err := rec.Save(); err != nil {
				t.Errorf("save cassette %s: %v", path, err)
			}
		}
	} else {
		opts = append(opts, openai.WithHTTPClient(&http.Client{}))
	}
	opts = append(opts, extraOpts...)
	return openai.New(opts...), cleanup
}

type closeTrackingTransport struct {
	base   http.RoundTripper
	opened atomic.Int64
	closed atomic.Int64
}

func (tr *closeTrackingTransport) RoundTrip(req *http.Request) (*http.Response, error) {
	base := tr.base
	if base == nil {
		base = http.DefaultTransport
	}
	resp, err := base.RoundTrip(req)
	if err != nil {
		return nil, err
	}
	tr.opened.Add(1)
	resp.Body = &trackedReadCloser{
		ReadCloser: resp.Body,
		onClose:    func() { tr.closed.Add(1) },
	}
	return resp, nil
}

type trackedReadCloser struct {
	io.ReadCloser
	once    sync.Once
	onClose func()
}

func (tc *trackedReadCloser) Close() error {
	err := tc.ReadCloser.Close()
	tc.once.Do(func() {
		if tc.onClose != nil {
			tc.onClose()
		}
	})
	return err
}

func logOpenAIAPIError(t *testing.T, label string, err error) {
	t.Helper()
	var apiErr *spec.APIError
	if errors.As(err, &apiErr) {
		t.Logf("%s APIError: status=%d code=%q type=%q msg=%q raw=%q", label, apiErr.StatusCode, apiErr.Code, apiErr.Type, apiErr.Message, apiErr.RawBody)
	}
}

func TestLiveOpenCodeGoResponsesGenerate(t *testing.T) {
	requireOpenCodeGoKey(t)

	cassette := "live_opencodego_responses_gpt-5.6-luna_generate.json"
	p, done := liveResponsesSetup(t, cassette, false)

	ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
	defer cancel()

	res, err := aisdk.GenerateText(ctx, p.Responses(openCodeGoResponsesModel),
		aisdk.WithPrompt("Reply with exactly the single word: PONG"),
		aisdk.WithMaxOutputTokens(1024),
		aisdk.WithMaxRetries(0),
	)
	if err != nil && errors.Is(err, spec.ErrMissingSession) {
		t.Logf("PROBE %s without x-opencode-session => ErrMissingSession (session header REQUIRED on %s/responses)", openCodeGoResponsesModel, openCodeGoResponsesBaseURL)
		p, done = liveResponsesSetup(t, cassette, true)
		res, err = aisdk.GenerateText(ctx, p.Responses(openCodeGoResponsesModel),
			aisdk.WithPrompt("Reply with exactly the single word: PONG"),
			aisdk.WithMaxOutputTokens(1024),
		)
	} else if err == nil {
		t.Logf("PROBE %s without x-opencode-session => ACCEPTED (session header NOT required on %s/responses)", openCodeGoResponsesModel, openCodeGoResponsesBaseURL)
	}
	if err != nil {
		logOpenAIAPIError(t, "responses generate", err)
		t.Fatalf("Responses GenerateText(%s) failed: %v", openCodeGoResponsesModel, err)
	}
	done()

	if !strings.Contains(strings.ToUpper(res.Text), "PONG") {
		t.Fatalf("expected PONG in response, got %q (reasoning=%q finish=%s)", res.Text, res.Reasoning, res.FinishReason)
	}
	t.Logf("model=%s text=%q reasoning_len=%d finish=%s usage=%+v meta=%+v",
		openCodeGoResponsesModel, res.Text, len(res.Reasoning), res.FinishReason, res.TotalUsage, res.ProviderMetadata)
}

func TestLiveOpenCodeGoResponsesStream(t *testing.T) {
	requireOpenCodeGoKey(t)

	cassette := "live_opencodego_responses_gpt-5.6-luna_stream.json"
	p, done := liveResponsesSetup(t, cassette, true)
	defer done()

	ctx, cancel := context.WithTimeout(context.Background(), 90*time.Second)
	defer cancel()

	st, err := aisdk.StreamText(ctx, p.Responses(openCodeGoResponsesModel),
		aisdk.WithPrompt("Count from 1 to 5 separated by commas."),
		aisdk.WithMaxOutputTokens(1024),
	)
	if err != nil {
		logOpenAIAPIError(t, "responses stream init", err)
		t.Fatalf("Responses StreamText init failed: %v", err)
	}
	var textDeltas, reasoningDeltas int
	for part, sErr := range st.Parts() {
		if sErr != nil {
			logOpenAIAPIError(t, "responses stream", sErr)
			t.Fatalf("Responses StreamText error: %v", sErr)
		}
		switch part.Type {
		case spec.StreamPartTextDelta:
			textDeltas++
		case spec.StreamPartReasoningDelta:
			reasoningDeltas++
		}
	}
	res, err := st.Result()
	if err != nil {
		t.Fatalf("Responses StreamText Result failed: %v", err)
	}
	if textDeltas+reasoningDeltas == 0 || strings.TrimSpace(res.Text) == "" {
		t.Fatalf("expected streamed deltas and non-empty text: textDeltas=%d reasoningDeltas=%d text=%q", textDeltas, reasoningDeltas, res.Text)
	}
	t.Logf("model=%s textDeltas=%d reasoningDeltas=%d text=%q finish=%s usage=%+v",
		openCodeGoResponsesModel, textDeltas, reasoningDeltas, res.Text, res.FinishReason, res.TotalUsage)

	t.Run("early_break", func(t *testing.T) {
		tracker := &closeTrackingTransport{}
		p2, _ := liveResponsesSetup(t, "", true, openai.WithHTTPClient(&http.Client{Transport: tracker}))

		runtime.GC()
		time.Sleep(20 * time.Millisecond)
		before := runtime.NumGoroutine()

		ctx2, cancel2 := context.WithTimeout(context.Background(), 60*time.Second)
		defer cancel2()

		st2, err := aisdk.StreamText(ctx2, p2.Responses(openCodeGoResponsesModel),
			aisdk.WithPrompt("Write a 150 word summary about Go concurrency."),
			aisdk.WithMaxOutputTokens(512),
		)
		if err != nil {
			logOpenAIAPIError(t, "responses early_break init", err)
			t.Fatalf("Responses early_break init failed: %v", err)
		}
		deltas := 0
		for part, sErr := range st2.Parts() {
			if sErr != nil {
				t.Fatalf("early_break error: %v", sErr)
			}
			if part.Type == spec.StreamPartTextDelta || part.Type == spec.StreamPartReasoningDelta {
				deltas++
				if deltas >= 2 {
					break
				}
			}
		}
		if deltas < 1 {
			t.Fatal("expected at least 1 stream delta before early break")
		}
		if tracker.opened.Load() != 1 || tracker.closed.Load() != 1 {
			t.Fatalf("expected HTTP body closed immediately on early break: opened=%d closed=%d", tracker.opened.Load(), tracker.closed.Load())
		}
		runtime.GC()
		time.Sleep(50 * time.Millisecond)
		after := runtime.NumGoroutine()
		t.Logf("early break deltas=%d bodyClosed=%d goroutines before=%d after=%d", deltas, tracker.closed.Load(), before, after)
	})
}

func TestLiveOpenCodeGoResponsesTools(t *testing.T) {
	requireOpenCodeGoKey(t)

	type AddIn struct {
		A int `json:"a"`
		B int `json:"b"`
	}
	type AddOut struct {
		Sum int `json:"sum"`
	}

	cassette := "live_opencodego_responses_gpt-5.6-luna_tools.json"
	p, done := liveResponsesSetup(t, cassette, true)
	defer done()

	toolCalled := false
	addTool := aisdk.NewTool("add_numbers", "Add two integers a and b and return their exact sum.", func(_ context.Context, in AddIn) (AddOut, error) {
		toolCalled = true
		return AddOut{Sum: in.A + in.B}, nil
	})

	ctx, cancel := context.WithTimeout(context.Background(), 90*time.Second)
	defer cancel()

	res, err := aisdk.GenerateText(ctx, p.Responses(openCodeGoResponsesModel),
		aisdk.WithSystem("Always call the add_numbers tool for arithmetic."),
		aisdk.WithPrompt("What is 347 + 589? Use add_numbers and report the result."),
		aisdk.WithTools(addTool),
		aisdk.WithMaxSteps(4),
		aisdk.WithMaxOutputTokens(1024),
	)
	if err != nil {
		logOpenAIAPIError(t, "responses tools", err)
		t.Fatalf("Responses tools failed: %v", err)
	}
	if !toolCalled {
		t.Fatalf("expected add_numbers tool to be called (text=%q)", res.Text)
	}
	if !strings.Contains(res.Text, "936") {
		t.Fatalf("expected 936 in final answer, got %q", res.Text)
	}
	t.Logf("model=%s steps=%d final=%q usage=%+v", openCodeGoResponsesModel, len(res.Steps), res.Text, res.TotalUsage)
}

func TestLiveOpenCodeGoResponsesObject(t *testing.T) {
	requireOpenCodeGoKey(t)

	type CapitalInfo struct {
		City    string `json:"city" jsonschema:"description=Capital city name"`
		Country string `json:"country" jsonschema:"description=Country name"`
	}

	cassette := "live_opencodego_responses_gpt-5.6-luna_object.json"
	p, done := liveResponsesSetup(t, cassette, true)
	defer done()

	ctx, cancel := context.WithTimeout(context.Background(), 90*time.Second)
	defer cancel()

	res, err := aisdk.GenerateObject[CapitalInfo](ctx, p.Responses(openCodeGoResponsesModel),
		aisdk.WithObjectPrompt("Return the capital city of Japan."),
		aisdk.WithObjectMaxOutputTokens(2048),
	)
	if err != nil {
		logOpenAIAPIError(t, "responses object", err)
		t.Fatalf("Responses GenerateObject failed: %v", err)
	}
	if !strings.EqualFold(res.Object.City, "Tokyo") || !strings.EqualFold(res.Object.Country, "Japan") {
		t.Fatalf("unexpected object: %+v (mode=%s raw=%q)", res.Object, res.ModeUsed, res.RawText)
	}
	t.Logf("model=%s mode=%s warnings=%+v obj=%+v usage=%+v", openCodeGoResponsesModel, res.ModeUsed, res.Warnings, res.Object, res.Usage)
}

func TestLiveOpenCodeGoResponsesBadKeyAuthError(t *testing.T) {
	requireOpenCodeGoKey(t)

	p := openai.New(
		openai.WithBaseURL(openCodeGoResponsesBaseURL),
		openai.WithAPIKey("invalid-key-for-auth-test"),
		openai.WithUserAgent("aisdk-go-live-test/"+aisdk.Version),
		openai.WithHeaders(map[string]string{"x-opencode-session": uuidv7.New()}),
	)

	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()

	_, err := aisdk.GenerateText(ctx, p.Responses(openCodeGoResponsesModel),
		aisdk.WithPrompt("hi"),
		aisdk.WithMaxOutputTokens(16),
		aisdk.WithMaxRetries(0),
	)
	if err == nil {
		t.Fatal("expected auth error with invalid key, got nil")
	}
	logOpenAIAPIError(t, "responses bad key", err)
	var authErr *spec.AuthError
	if !errors.Is(err, spec.ErrAuth) || !errors.As(err, &authErr) {
		t.Fatalf("expected AuthError (ErrAuth), got %T: %v", err, err)
	}
	t.Logf("responses bad key mapped cleanly to AuthError: status=%d msg=%q", authErr.StatusCode, authErr.Message)
}
