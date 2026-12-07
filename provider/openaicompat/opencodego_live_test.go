//go:build live

package openaicompat_test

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
	"github.com/signalridge/aisdk-go/internal/vcr"
	"github.com/signalridge/aisdk-go/provider/openaicompat"
	"github.com/signalridge/aisdk-go/spec"
)

func liveOpenCodeGoSetup(t *testing.T, cassetteName string, extraOpts ...openaicompat.Option) (*openaicompat.Provider, string, func()) {
	t.Helper()
	apiKey := strings.TrimSpace(os.Getenv("OPENCODE_GO_API_KEY"))
	if apiKey == "" {
		t.Skip("OPENCODE_GO_API_KEY not set; skipping live OpenCode Go test")
	}
	modelID := strings.TrimSpace(os.Getenv("OPENCODE_GO_MODEL"))
	if modelID == "" {
		modelID = openaicompat.OpenCodeGoModelDeepSeekV41Flash
	}

	opts := []openaicompat.Option{
		openaicompat.WithAPIKey(apiKey),
		openaicompat.WithUserAgent("aisdk-go-live-test/" + aisdk.Version),
	}
	cleanup := func() {}

	if os.Getenv("RECORD_CASSETTES") == "1" && cassetteName != "" {
		path := filepath.Join("..", "..", "testdata", "cassettes", "openaicompat", cassetteName)
		rec, err := vcr.New(path, vcr.ModeRecord)
		if err != nil {
			t.Fatalf("vcr record init: %v", err)
		}
		opts = append(opts, openaicompat.WithHTTPClient(rec.Client()))
		cleanup = func() {
			if err := rec.Save(); err != nil {
				t.Errorf("save cassette %s: %v", path, err)
			}
		}
	} else {
		opts = append(opts, openaicompat.WithHTTPClient(&http.Client{}))
	}
	opts = append(opts, extraOpts...)

	return openaicompat.OpenCodeGo(opts...), modelID, cleanup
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

func TestLiveOpenCodeGoGenerateText(t *testing.T) {
	p, modelID, done := liveOpenCodeGoSetup(t, "live_opencodego_generate.json")
	defer done()

	ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
	defer cancel()

	res, err := aisdk.GenerateText(ctx, p.Chat(modelID),
		aisdk.WithPrompt("Reply with exactly the single word: PONG"),
		aisdk.WithMaxOutputTokens(512),
	)
	if err != nil {
		t.Fatalf("GenerateText failed: %v", err)
	}
	if !strings.Contains(strings.ToUpper(res.Text), "PONG") {
		t.Fatalf("expected PONG in response, got %q (reasoning=%q)", res.Text, res.Reasoning)
	}
	t.Logf("model=%s text=%q reasoning_len=%d usage=%+v", modelID, res.Text, len(res.Reasoning), res.TotalUsage)
}

func TestLiveOpenCodeGoStreamTextAndEarlyBreak(t *testing.T) {
	p, modelID, done := liveOpenCodeGoSetup(t, "live_opencodego_stream.json")
	defer done()

	// Stream 1: full stream with dedicated timeout, tracking both reasoning-delta and text-delta.
	ctx1, cancel1 := context.WithTimeout(context.Background(), 90*time.Second)
	defer cancel1()

	st, err := aisdk.StreamText(ctx1, p.Chat(modelID),
		aisdk.WithPrompt("Count from 1 to 10 separated by commas."),
		aisdk.WithMaxOutputTokens(512),
	)
	if err != nil {
		t.Fatalf("StreamText failed: %v", err)
	}
	var textDeltas, reasoningDeltas int
	for part, sErr := range st.Parts() {
		if sErr != nil {
			t.Fatalf("stream1 error: %v", sErr)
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
		t.Fatalf("StreamText Result failed: %v", err)
	}
	if textDeltas+reasoningDeltas == 0 || strings.TrimSpace(res.Text) == "" {
		t.Fatalf("expected streamed deltas and non-empty text: textDeltas=%d reasoningDeltas=%d text=%q", textDeltas, reasoningDeltas, res.Text)
	}
	t.Logf("model=%s textDeltas=%d reasoningDeltas=%d text=%q usage=%+v", modelID, textDeltas, reasoningDeltas, res.Text, res.TotalUsage)

	// Stream 2: early break test with fresh timeout + tracked HTTP response body closure.
	tracker := &closeTrackingTransport{}
	p2, _, _ := liveOpenCodeGoSetup(t, "", openaicompat.WithHTTPClient(&http.Client{Transport: tracker}))

	runtime.GC()
	time.Sleep(20 * time.Millisecond)
	before := runtime.NumGoroutine()

	ctx2, cancel2 := context.WithTimeout(context.Background(), 60*time.Second)
	defer cancel2()

	st2, err := aisdk.StreamText(ctx2, p2.Chat(modelID),
		aisdk.WithPrompt("Write a 200 word essay about Go concurrency."),
		aisdk.WithMaxOutputTokens(512),
	)
	if err != nil {
		t.Fatalf("StreamText2 failed: %v", err)
	}
	deltas := 0
	for part, sErr := range st2.Parts() {
		if sErr != nil {
			t.Fatalf("stream2 error: %v", sErr)
		}
		if part.Type == spec.StreamPartTextDelta || part.Type == spec.StreamPartReasoningDelta {
			deltas++
			if deltas >= 2 {
				break
			}
		}
	}
	if deltas < 1 {
		t.Fatal("expected at least 1 stream delta part before early break")
	}
	if tracker.opened.Load() != 1 || tracker.closed.Load() != 1 {
		t.Fatalf("expected HTTP body closed immediately on early break: opened=%d closed=%d", tracker.opened.Load(), tracker.closed.Load())
	}
	runtime.GC()
	time.Sleep(50 * time.Millisecond)
	after := runtime.NumGoroutine()
	t.Logf("early break deltas=%d bodyClosed=%d goroutines before=%d after=%d", deltas, tracker.closed.Load(), before, after)
}

func TestLiveOpenCodeGoGenerateObjectNestedArxiv(t *testing.T) {
	p, modelID, done := liveOpenCodeGoSetup(t, "live_opencodego_object.json")
	defer done()

	type Metric struct {
		Name  string `json:"name" jsonschema:"description=Benchmark or metric name"`
		Value string `json:"value" jsonschema:"description=Reported numeric score or speedup"`
	}
	type PaperExtraction struct {
		Title   string   `json:"title" jsonschema:"description=Short title"`
		Domain  string   `json:"domain" jsonschema:"description=Research subfield"`
		Methods []string `json:"methods" jsonschema:"description=Key techniques introduced"`
		Metrics []Metric `json:"metrics" jsonschema:"description=Quantitative results mentioned"`
	}

	abstract := `Title: Sparse-Route Indexing for Sub-Millisecond Multi-Vector Retrieval (arXiv:2604.01982)
Abstract: Modern retrieval-augmented systems increasingly represent each document with dozens of token-level embeddings, causing memory bandwidth bottlenecks during late-interaction scoring. We introduce Sparse-Route Indexing (SRI), a two-stage hybrid layout combining learned term-routing gates with product-quantized residual blocks. Across three multilingual retrieval benchmarks, SRI achieves 98.4% recall@10 while reducing median query latency by 4.3x and cutting index RAM footprint by 62% compared to uncompressed multi-vector baselines.`

	ctx, cancel := context.WithTimeout(context.Background(), 90*time.Second)
	defer cancel()

	res, err := aisdk.GenerateObject[PaperExtraction](ctx, p.Chat(modelID),
		aisdk.WithObjectPrompt("Extract structured metadata from this paper abstract:\n\n"+abstract),
		aisdk.WithObjectMaxOutputTokens(4096),
	)
	if err != nil {
		t.Fatalf("GenerateObject failed: %v", err)
	}
	if res.Object.Title == "" || len(res.Object.Methods) == 0 || len(res.Object.Metrics) == 0 {
		t.Fatalf("incomplete structured extraction: %+v", res.Object)
	}
	t.Logf("mode=%s extracted=%+v", res.ModeUsed, res.Object)
}

func TestLiveOpenCodeGoProbeResponseFormat(t *testing.T) {
	type ProbeOut struct {
		City    string `json:"city" jsonschema:"description=Capital city name"`
		Country string `json:"country" jsonschema:"description=Country name"`
	}

	// Probe 1: response_format: json_schema
	capsSchema := openaicompat.PresetSpecs["opencodego"].Capabilities
	capsSchema.NativeJSONSchema = true
	pSchema, modelID, _ := liveOpenCodeGoSetup(t, "", openaicompat.WithCapabilities(capsSchema))

	ctx1, cancel1 := context.WithTimeout(context.Background(), 60*time.Second)
	defer cancel1()
	resSchema, errSchema := aisdk.GenerateObject[ProbeOut](ctx1, pSchema.Chat(modelID),
		aisdk.WithObjectPrompt("Return the capital city of Japan."),
		aisdk.WithOutputMode(aisdk.OutputModeNativeSchema),
		aisdk.WithObjectMaxOutputTokens(2048),
		aisdk.WithObjectRetryPolicy(aisdk.RetryPolicy{MaxRetries: 0}),
	)
	if errSchema != nil {
		t.Logf("PROBE model=%s response_format=json_schema => REJECTED/FAILED: %v", modelID, errSchema)
	} else {
		t.Logf("PROBE model=%s response_format=json_schema => ACCEPTED: obj=%+v raw=%q", modelID, resSchema.Object, resSchema.RawText)
	}

	// Probe 2: response_format: json_object
	pObj, _, _ := liveOpenCodeGoSetup(t, "")
	ctx2, cancel2 := context.WithTimeout(context.Background(), 60*time.Second)
	defer cancel2()
	resObj, errObj := aisdk.GenerateObject[ProbeOut](ctx2, pObj.Chat(modelID),
		aisdk.WithObjectPrompt("Return the capital city of Japan."),
		aisdk.WithOutputMode(aisdk.OutputModePromptJSON),
		aisdk.WithObjectMaxOutputTokens(2048),
		aisdk.WithObjectRetryPolicy(aisdk.RetryPolicy{MaxRetries: 0}),
	)
	if errObj != nil {
		t.Logf("PROBE model=%s response_format=json_object => REJECTED/FAILED: %v", modelID, errObj)
	} else {
		t.Logf("PROBE model=%s response_format=json_object => ACCEPTED: obj=%+v raw=%q", modelID, resObj.Object, resObj.RawText)
	}

	if errSchema != nil && errObj != nil {
		t.Fatalf("both json_schema and json_object failed: schema=%v object=%v", errSchema, errObj)
	}
}

func TestLiveOpenCodeGoToolCallMultiStep(t *testing.T) {
	p, modelID, done := liveOpenCodeGoSetup(t, "live_opencodego_tools.json")
	defer done()

	type AddIn struct {
		A int `json:"a"`
		B int `json:"b"`
	}
	type AddOut struct {
		Sum int `json:"sum"`
	}

	toolCalled := false
	addTool := aisdk.NewTool("add_numbers", "Add two integers a and b and return their exact sum.", func(_ context.Context, in AddIn) (AddOut, error) {
		toolCalled = true
		return AddOut{Sum: in.A + in.B}, nil
	})

	ctx, cancel := context.WithTimeout(context.Background(), 90*time.Second)
	defer cancel()

	res, err := aisdk.GenerateText(ctx, p.Chat(modelID),
		aisdk.WithSystem("Always call the add_numbers tool for arithmetic."),
		aisdk.WithPrompt("What is 347 + 589? Use add_numbers and report the result."),
		aisdk.WithTools(addTool),
		aisdk.WithMaxSteps(4),
	)
	if err != nil {
		t.Fatalf("multi-step GenerateText failed: %v", err)
	}
	if !toolCalled {
		t.Fatal("expected add_numbers tool to be executed")
	}
	if !strings.Contains(res.Text, "936") {
		t.Fatalf("expected 936 in final answer, got %q", res.Text)
	}
	t.Logf("steps=%d final=%q", len(res.Steps), res.Text)
}

func TestLiveOpenCodeGoBadKeyAuthError(t *testing.T) {
	if strings.TrimSpace(os.Getenv("OPENCODE_GO_API_KEY")) == "" {
		t.Skip("OPENCODE_GO_API_KEY not set; skipping live OpenCode Go test")
	}
	p := openaicompat.OpenCodeGo(
		openaicompat.WithAPIKey("invalid-key-for-auth-test"),
		openaicompat.WithUserAgent("aisdk-go-live-test/"+aisdk.Version),
	)
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()

	_, err := aisdk.GenerateText(ctx, p.Chat(openaicompat.OpenCodeGoModelDeepSeekV41Flash),
		aisdk.WithPrompt("hello"),
		aisdk.WithMaxRetries(0),
	)
	if err == nil {
		t.Fatal("expected auth error with invalid key, got nil")
	}
	var authErr *spec.AuthError
	if !errors.Is(err, spec.ErrAuth) || !errors.As(err, &authErr) {
		t.Fatalf("expected AuthError (ErrAuth), got %T: %v", err, err)
	}
}
