package openai_test

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/signalridge/aisdk-go"
	"github.com/signalridge/aisdk-go/internal/vcr"
	"github.com/signalridge/aisdk-go/provider/openai"
	"github.com/signalridge/aisdk-go/spec"
)

func cassettePath(name string) string {
	return filepath.Join("..", "..", "testdata", "cassettes", "openai", name)
}

func TestOpenAIChatGenerateVCR(t *testing.T) {
	rec, err := vcr.New(cassettePath("chat_generate.json"), vcr.ModeReplay)
	if err != nil {
		t.Fatalf("vcr load: %v", err)
	}
	p := openai.New(
		openai.WithAPIKey("test-key"),
		openai.WithOrganization("org-1"),
		openai.WithProject("proj-1"),
		openai.WithHeaders(map[string]string{"X-Custom": "1"}),
		openai.WithHTTPClient(rec.Client()),
	)
	m, err := p.LanguageModel("gpt-4o")
	if err != nil {
		t.Fatalf("LanguageModel: %v", err)
	}
	if m.SpecVersion() != spec.SpecVersionV4 || p.ProviderID() != "openai" {
		t.Fatalf("unexpected spec/provider: %s %s", m.SpecVersion(), p.ProviderID())
	}

	store := false
	res, err := aisdk.GenerateText(context.Background(), m,
		aisdk.WithSystem("Be brief."),
		aisdk.WithMessages(
			spec.UserParts(
				spec.Text("Describe this image and PDF"),
				spec.ImageBytes([]byte{0x89, 0x50}, "image/png"),
				spec.PDFBytes([]byte("%PDF-1.4"), "doc.pdf"),
			),
		),
		aisdk.WithMaxOutputTokens(64),
		aisdk.WithTemperature(0.3),
		aisdk.WithTopP(0.9),
		aisdk.WithTopK(10), // triggers unsupported-setting warning
		aisdk.WithPresencePenalty(0.1),
		aisdk.WithFrequencyPenalty(0.1),
		aisdk.WithStopSequences("END"),
		aisdk.WithSeed(7),
		aisdk.WithProviderOptions(openai.WithProviderOptions(openai.CallOptions{
			ReasoningEffort: "low",
			Store:           &store,
			User:            "u1",
		})),
	)
	if err != nil {
		t.Fatalf("GenerateText failed: %v", err)
	}
	if res.Text != "Paris is the capital of France." {
		t.Errorf("text=%q", res.Text)
	}
	if res.FinishReason != spec.FinishReasonStop || res.Usage.CachedInputTokens != 4 || res.Usage.TotalTokens != 22 {
		t.Errorf("unexpected finish/usage: %s %+v", res.FinishReason, res.Usage)
	}
	if len(res.Warnings) != 1 {
		t.Errorf("expected topK warning, got %+v", res.Warnings)
	}
	if rec.BodiesOpened() != rec.BodiesClosed() || rec.Remaining() != 0 {
		t.Errorf("vcr body/cursor mismatch: opened=%d closed=%d rem=%d", rec.BodiesOpened(), rec.BodiesClosed(), rec.Remaining())
	}
}

func TestOpenAIChatStreamAndEarlyBreakVCR(t *testing.T) {
	// Full stream replay with tiny chunk size to test split SSE lines.
	rec, err := vcr.New(cassettePath("chat_stream_tools.json"), vcr.ModeReplay, vcr.WithChunkSize(11))
	if err != nil {
		t.Fatalf("vcr load: %v", err)
	}
	p := openai.New(
		openai.WithTokenSource(func(context.Context) (string, error) { return "tok", nil }),
		openai.WithHTTPClient(rec.Client()),
	)
	st, err := aisdk.StreamText(context.Background(), p.Chat("gpt-4o"),
		aisdk.WithPrompt("hello"),
		aisdk.WithIncludeRawChunks(true),
	)
	if err != nil {
		t.Fatalf("StreamText: %v", err)
	}
	res, err := st.Result()
	if err != nil {
		t.Fatalf("Result: %v", err)
	}
	if res.Text != "Hello world!" || len(res.ToolCalls) != 1 || res.ToolCalls[0].ToolName != "get_weather" || res.FinishReason != spec.FinishReasonToolCalls {
		t.Fatalf("unexpected stream result: %+v", res)
	}
	if res.Usage.TotalTokens != 32 {
		t.Errorf("expected usage 32, got %+v", res.Usage)
	}

	// Early break test: assert HTTP body closed & zero goroutine leak.
	runtime.GC()
	time.Sleep(10 * time.Millisecond)
	before := runtime.NumGoroutine()

	rec2, err := vcr.New(cassettePath("chat_stream_tools.json"), vcr.ModeReplay, vcr.WithChunkSize(7))
	if err != nil {
		t.Fatalf("vcr2 load: %v", err)
	}
	p2 := openai.New(openai.WithAPIKey("k"), openai.WithHTTPClient(rec2.Client()))
	st2, err := aisdk.StreamText(context.Background(), p2.Chat("gpt-4o"), aisdk.WithPrompt("hello"))
	if err != nil {
		t.Fatalf("StreamText2: %v", err)
	}
	for delta, sErr := range st2.TextStream() {
		if sErr != nil {
			t.Fatalf("stream2 err: %v", sErr)
		}
		if delta != "Hello " {
			t.Fatalf("unexpected first delta: %q", delta)
		}
		break
	}
	if rec2.BodiesOpened() != 1 || rec2.BodiesClosed() != 1 {
		t.Fatalf("early break did not close HTTP body: opened=%d closed=%d", rec2.BodiesOpened(), rec2.BodiesClosed())
	}
	runtime.GC()
	time.Sleep(10 * time.Millisecond)
	after := runtime.NumGoroutine()
	if after > before+1 {
		t.Fatalf("goroutine leak after early break: before=%d after=%d", before, after)
	}
}

func TestOpenAIResponsesGenerateAndStreamVCR(t *testing.T) {
	rec, err := vcr.New(cassettePath("responses_generate.json"), vcr.ModeReplay)
	if err != nil {
		t.Fatalf("vcr load: %v", err)
	}
	p := openai.New(
		openai.WithAPIKey("k"),
		openai.WithDefaultResponsesAPI(true),
		openai.WithHTTPClient(rec.Client()),
	)
	m, err := p.LanguageModel("gpt-5-mini")
	if err != nil {
		t.Fatalf("LanguageModel: %v", err)
	}

	type Note struct {
		ID int `json:"id"`
	}
	res, err := aisdk.GenerateText(context.Background(), m,
		aisdk.WithSystem("Analyze PDF"),
		aisdk.WithMessages(
			spec.UserParts(spec.Text("Read"), spec.PDFBytes([]byte("%PDF-1.4"), "a.pdf"), spec.ImageURL("https://img/1.png", "image/png")),
			spec.AssistantParts(spec.Text("Calling tool"), spec.ToolCallPart{ToolCallID: "prev_1", ToolName: "save_note", Input: json.RawMessage(`{"id":0}`)}),
			spec.ToolMessage(spec.ToolResultPart{ToolCallID: "prev_1", ToolName: "save_note", Output: spec.ToolResultText("ok")}),
		),
		aisdk.WithTools(aisdk.NewTool("save_note", "Save note", func(context.Context, Note) (string, error) { return "ok", nil })),
		aisdk.WithToolChoice(spec.ToolChoice{Type: spec.ToolChoiceAuto}),
		aisdk.WithProviderOptions(openai.WithProviderOptions(openai.CallOptions{
			ReasoningEffort:    "medium",
			ReasoningSummary:   "concise",
			PreviousResponseID: "resp_000",
		})),
	)
	if err != nil {
		t.Fatalf("Responses GenerateText: %v", err)
	}
	if res.Reasoning != "Analyzed PDF." || res.Text != "Summary complete." || len(res.ToolCalls) != 1 || res.FinishReason != spec.FinishReasonToolCalls {
		t.Fatalf("unexpected Responses result: %+v", res)
	}
	if res.Usage.ReasoningTokens != 15 || res.Usage.CachedInputTokens != 20 {
		t.Errorf("unexpected Responses usage: %+v", res.Usage)
	}
	if rid, _ := res.ProviderMetadata.Get("openai", "responseId"); rid != "resp_001" {
		t.Errorf("expected responseId=resp_001, got %v", rid)
	}

	// Responses Streaming
	recS, err := vcr.New(cassettePath("responses_stream.json"), vcr.ModeReplay, vcr.WithChunkSize(13))
	if err != nil {
		t.Fatalf("vcr stream load: %v", err)
	}
	ps := openai.New(openai.WithAPIKey("k"), openai.WithHTTPClient(recS.Client()))
	st, err := aisdk.StreamText(context.Background(), ps.Responses("gpt-5-mini"),
		aisdk.WithPrompt("hi"),
		aisdk.WithIncludeRawChunks(true),
	)
	if err != nil {
		t.Fatalf("Responses StreamText: %v", err)
	}
	sRes, err := st.Result()
	if err != nil {
		t.Fatalf("Responses stream Result: %v", err)
	}
	if sRes.Reasoning != "Thinking..." || sRes.Text != "Hi there!" || len(sRes.ToolCalls) != 1 || sRes.ToolCalls[0].ToolName != "lookup" {
		t.Fatalf("unexpected Responses stream result: %+v", sRes)
	}
	if sRes.Usage.ReasoningTokens != 6 || sRes.Usage.TotalTokens != 48 {
		t.Errorf("unexpected Responses stream usage: %+v", sRes.Usage)
	}
}

func TestOpenAIEmbeddingsAndStructuredOutputAndErrors(t *testing.T) {
	rec, err := vcr.New(cassettePath("embeddings.json"), vcr.ModeReplay)
	if err != nil {
		t.Fatalf("vcr embeddings: %v", err)
	}
	p := openai.New(openai.WithAPIKey("k"), openai.WithHTTPClient(rec.Client()))
	em, err := p.EmbeddingModel("text-embedding-3-small")
	if err != nil {
		t.Fatalf("EmbeddingModel: %v", err)
	}
	res, err := aisdk.EmbedMany(context.Background(), em, []string{"first", "second"}, aisdk.WithEmbedDimensions(2))
	if err != nil {
		t.Fatalf("EmbedMany: %v", err)
	}
	// Verify out-of-order response indices [1, 0] were sorted back to [0, 1].
	if len(res.Embeddings) != 2 || res.Embeddings[0][0] != 0.1 || res.Embeddings[1][0] != 0.3 || res.Usage.Tokens != 6 {
		t.Fatalf("unexpected embeddings: %+v", res)
	}

	// Unsupported Phase 2 modalities return ErrUnsupportedFeature.
	if _, err := p.RerankingModel("x"); !errors.Is(err, spec.ErrUnsupportedFeature) {
		t.Error("expected ErrUnsupportedFeature for rerank")
	}
	if _, err := p.ImageModel("x"); !errors.Is(err, spec.ErrUnsupportedFeature) {
		t.Error("expected ErrUnsupportedFeature for image")
	}
	if _, err := p.SpeechModel("x"); !errors.Is(err, spec.ErrUnsupportedFeature) {
		t.Error("expected ErrUnsupportedFeature for speech")
	}
	if _, err := p.TranscriptionModel("x"); !errors.Is(err, spec.ErrUnsupportedFeature) {
		t.Error("expected ErrUnsupportedFeature for transcription")
	}

	// Responses structured output + refusal -> ContentFilterError
	type Answer struct {
		OK bool `json:"ok"`
	}
	rt := roundTripFunc(func(r *http.Request) (*http.Response, error) {
		body, _ := io.ReadAll(r.Body)
		if !strings.Contains(string(body), `"json_schema"`) {
			t.Errorf("expected json_schema in Responses body: %s", string(body))
		}
		return &http.Response{
			StatusCode: 200,
			Header:     http.Header{"Content-Type": {"application/json"}},
			Body:       io.NopCloser(strings.NewReader(`{"id":"r2","status":"completed","output":[{"type":"message","content":[{"type":"output_text","text":"{\"ok\":true}"}]}]}`)),
		}, nil
	})
	po := openai.New(openai.WithAPIKey("k"), openai.WithHTTPClient(&http.Client{Transport: rt}))
	obj, err := aisdk.GenerateObject[Answer](context.Background(), po.Responses("gpt-4o"), aisdk.WithObjectPrompt("answer"))
	if err != nil || !obj.Object.OK {
		t.Fatalf("Responses GenerateObject failed: %+v err=%v", obj, err)
	}

	rtRefusal := roundTripFunc(func(r *http.Request) (*http.Response, error) {
		return &http.Response{
			StatusCode: 200,
			Header:     http.Header{"Content-Type": {"application/json"}},
			Body:       io.NopCloser(strings.NewReader(`{"id":"r3","status":"completed","output":[{"type":"message","content":[{"type":"refusal","refusal":"Cannot assist"}]}]}`)),
		}, nil
	})
	pr := openai.New(openai.WithAPIKey("k"), openai.WithHTTPClient(&http.Client{Transport: rtRefusal}))
	if _, err := aisdk.GenerateText(context.Background(), pr.Responses("gpt-4o"), aisdk.WithPrompt("bad")); !errors.Is(err, spec.ErrContentFilter) {
		t.Fatalf("expected ContentFilterError on refusal, got %v", err)
	}

	// Responses incomplete (max_output_tokens -> FinishReasonLength) + stream error event + WithBaseURL + WithRequestHook
	rtInc := roundTripFunc(func(r *http.Request) (*http.Response, error) {
		body, _ := io.ReadAll(r.Body)
		if strings.Contains(string(body), `"stream":true`) {
			return &http.Response{
				StatusCode: 200,
				Header:     http.Header{"Content-Type": {"text/event-stream"}},
				Body:       io.NopCloser(strings.NewReader("event: response.failed\ndata: {\"type\":\"response.failed\",\"response\":{\"error\":{\"message\":\"boom\"}}}\n\n")),
			}, nil
		}
		return &http.Response{
			StatusCode: 200,
			Header:     http.Header{"Content-Type": {"application/json"}},
			Body:       io.NopCloser(strings.NewReader(`{"id":"r4","status":"incomplete","incomplete_details":{"reason":"max_output_tokens"},"output":[{"type":"message","content":[{"type":"output_text","text":"cut"}]}]}`)),
		}, nil
	})
	store := true
	ptc := false
	pInc := openai.New(
		openai.WithAPIKey("k"),
		openai.WithBaseURL("https://custom.openai.test/v1"),
		openai.WithRequestHook(func(context.Context, *http.Request) error { return nil }),
		openai.WithHTTPClient(&http.Client{Transport: rtInc}),
	)
	incRes, err := aisdk.GenerateText(context.Background(), pInc.Responses("gpt-4o"),
		aisdk.WithPrompt("hi"),
		aisdk.WithMaxOutputTokens(10),
		aisdk.WithTemperature(0.2),
		aisdk.WithTopP(0.8),
		aisdk.WithTopK(5),
		aisdk.WithToolChoice(spec.ToolChoice{Type: spec.ToolChoiceRequired}),
		aisdk.WithResponseFormat(spec.ResponseFormat{Type: spec.ResponseFormatJSON}),
		aisdk.WithProviderOptions(openai.WithProviderOptions(openai.CallOptions{
			Store:             &store,
			ParallelToolCalls: &ptc,
			ExtraBody:         map[string]any{"x": 1},
		})),
	)
	if err != nil || incRes.FinishReason != spec.FinishReasonLength {
		t.Fatalf("expected FinishReasonLength, got res=%+v err=%v", incRes, err)
	}
	stFail, err := aisdk.StreamText(context.Background(), pInc.Responses("gpt-4o"), aisdk.WithPrompt("hi"))
	if err != nil {
		t.Fatalf("StreamText init: %v", err)
	}
	if _, err := stFail.Result(); !errors.Is(err, spec.ErrAPI) {
		t.Fatalf("expected ErrAPI on response.failed SSE, got %v", err)
	}

	// Regression: Responses HTTP-200 failed response & SSE rate_limit_exceeded classify cleanly + multi-turn tool loop.
	rtErrs := roundTripFunc(func(r *http.Request) (*http.Response, error) {
		body, _ := io.ReadAll(r.Body)
		if strings.Contains(string(body), `"stream":true`) {
			sse := "event: response.failed\ndata: {\"type\":\"response.failed\",\"response\":{\"status\":\"failed\",\"error\":{\"code\":\"rate_limit_exceeded\",\"message\":\"too many requests\"}}}\n\n"
			return &http.Response{StatusCode: 200, Header: http.Header{}, Body: io.NopCloser(strings.NewReader(sse))}, nil
		}
		return &http.Response{
			StatusCode: 200,
			Header:     http.Header{"Content-Type": {"application/json"}},
			Body:       io.NopCloser(strings.NewReader(`{"id":"r5","status":"failed","error":{"code":"context_length_exceeded","message":"maximum context length exceeded"}}`)),
		}, nil
	})
	pErrs := openai.New(openai.WithAPIKey("k"), openai.WithHTTPClient(&http.Client{Transport: rtErrs}))
	if _, err := aisdk.GenerateText(context.Background(), pErrs.Responses("gpt-5-mini"), aisdk.WithPrompt("hi")); !errors.Is(err, spec.ErrContextLength) {
		t.Fatalf("expected ErrContextLength on HTTP-200 failed Responses, got %v", err)
	}
	stRL, err := aisdk.StreamText(context.Background(), pErrs.Responses("gpt-5-mini"), aisdk.WithPrompt("hi"))
	if err != nil {
		t.Fatalf("StreamText init: %v", err)
	}
	if _, err := stRL.Result(); !errors.Is(err, spec.ErrRateLimit) {
		t.Fatalf("expected ErrRateLimit on Responses SSE rate_limit_exceeded, got %v", err)
	}
}

func TestResponsesStreamSilentTruncationAndNonSSE200(t *testing.T) {
	rtTrunc := roundTripFunc(func(r *http.Request) (*http.Response, error) {
		sse := "event: response.output_text.delta\ndata: {\"type\":\"response.output_text.delta\",\"delta\":\"partial\"}\n\n"
		return &http.Response{
			StatusCode: 200,
			Header:     http.Header{"Content-Type": {"text/event-stream"}},
			Body:       io.NopCloser(strings.NewReader(sse)),
		}, nil
	})
	pTrunc := openai.New(openai.WithAPIKey("k"), openai.WithHTTPClient(&http.Client{Transport: rtTrunc}))
	st, err := aisdk.StreamText(context.Background(), pTrunc.Responses("gpt-5-mini"), aisdk.WithPrompt("hi"))
	if err != nil {
		t.Fatalf("StreamText init: %v", err)
	}
	if _, err := st.Result(); !errors.Is(err, spec.ErrInvalidResponse) {
		t.Fatalf("expected ErrInvalidResponse on truncated Responses stream, got %v", err)
	}

	pr, pw := io.Pipe()
	defer pw.Close()
	rtHTML := roundTripFunc(func(r *http.Request) (*http.Response, error) {
		return &http.Response{
			StatusCode: 200,
			Header:     http.Header{"Content-Type": {"text/xml"}},
			Body:       pr,
		}, nil
	})
	pHTML := openai.New(openai.WithAPIKey("k"), openai.WithHTTPClient(&http.Client{Transport: rtHTML}))
	done := make(chan error, 1)
	go func() {
		_, dErr := aisdk.StreamText(context.Background(), pHTML.Responses("gpt-5-mini"), aisdk.WithPrompt("hi"))
		done <- dErr
	}()
	select {
	case err = <-done:
		if !errors.Is(err, spec.ErrInvalidResponse) {
			t.Fatalf("expected ErrInvalidResponse on held-open text/xml 200 body, got %v", err)
		}
		if _, wErr := pw.Write([]byte("x")); !errors.Is(wErr, io.ErrClosedPipe) {
			t.Fatalf("expected response body to be closed immediately, write err=%v", wErr)
		}
	case <-time.After(200 * time.Millisecond):
		t.Fatal("Responses StreamText blocked on held-open text/xml body")
	}

	// Valid SSE labelled application/json works on Responses wire.
	rtJSONSSE := roundTripFunc(func(r *http.Request) (*http.Response, error) {
		sse := "event: response.output_text.delta\ndata: {\"type\":\"response.output_text.delta\",\"delta\":\"hi\"}\n\n" +
			"event: response.completed\ndata: {\"type\":\"response.completed\",\"response\":{\"id\":\"r1\",\"status\":\"completed\"}}\n\n"
		return &http.Response{
			StatusCode: 200,
			Header:     http.Header{"Content-Type": {"application/json"}},
			Body:       io.NopCloser(strings.NewReader(sse)),
		}, nil
	})
	pJSONSSE := openai.New(openai.WithAPIKey("k"), openai.WithHTTPClient(&http.Client{Transport: rtJSONSSE}))
	stJSON, err := aisdk.StreamText(context.Background(), pJSONSSE.Responses("gpt-5-mini"), aisdk.WithPrompt("hi"))
	if err != nil {
		t.Fatalf("Responses StreamText with application/json SSE failed: %v", err)
	}
	if resJSON, err := stJSON.Result(); err != nil || resJSON.Text != "hi" {
		t.Fatalf("expected text hi from application/json SSE, got res=%+v err=%v", resJSON, err)
	}
}

func TestOpenAIConfigurableMaxStreamLineBytes(t *testing.T) {
	payload := strings.Repeat("a", 1024)
	chatSSE := "data: {\"id\":\"s1\",\"choices\":[{\"index\":0,\"delta\":{\"content\":\"" + payload + "\"},\"finish_reason\":\"stop\"}]}\n\ndata: [DONE]\n\n"
	rtChat := roundTripFunc(func(r *http.Request) (*http.Response, error) {
		return &http.Response{
			StatusCode: 200,
			Header:     http.Header{"Content-Type": {"text/event-stream"}},
			Body:       io.NopCloser(strings.NewReader(chatSSE)),
		}, nil
	})

	// Tight provider limit rejects the 1 KiB SSE line.
	pTight := openai.New(openai.WithAPIKey("k"), openai.WithMaxStreamLineBytes(256), openai.WithHTTPClient(&http.Client{Transport: rtChat}))
	st, err := aisdk.StreamText(context.Background(), pTight.Chat("gpt-4o"), aisdk.WithPrompt("hi"))
	if err != nil {
		t.Fatalf("StreamText init: %v", err)
	}
	if _, err := st.Result(); !errors.Is(err, spec.ErrInvalidResponse) || !strings.Contains(err.Error(), "exceeds maximum length") || !strings.Contains(err.Error(), "WithMaxStreamLineBytes") {
		t.Fatalf("expected InvalidResponseError naming WithMaxStreamLineBytes with 256-byte provider limit, got %v", err)
	}

	// Per-call override raises the limit and succeeds.
	stOverride, err := aisdk.StreamText(context.Background(), pTight.Chat("gpt-4o"),
		aisdk.WithPrompt("hi"),
		aisdk.WithMaxStreamLineBytes(4096),
	)
	if err != nil {
		t.Fatalf("StreamText override init: %v", err)
	}
	res, err := stOverride.Result()
	if err != nil || res.Text != payload {
		t.Fatalf("expected call override to succeed: len=%d err=%v", len(res.Text), err)
	}

	// Default 8 MiB limit succeeds without explicit option.
	pDef := openai.New(openai.WithAPIKey("k"), openai.WithHTTPClient(&http.Client{Transport: rtChat}))
	stDef, err := aisdk.StreamText(context.Background(), pDef.Chat("gpt-4o"), aisdk.WithPrompt("hi"))
	if err != nil {
		t.Fatalf("StreamText default init: %v", err)
	}
	if resDef, err := stDef.Result(); err != nil || resDef.Text != payload {
		t.Fatalf("default 8 MiB limit failed: err=%v", err)
	}

	// Responses API also honors WithMaxStreamLineBytes.
	respSSE := "event: response.output_text.delta\ndata: {\"type\":\"response.output_text.delta\",\"delta\":\"" + payload + "\"}\n\n" +
		"event: response.completed\ndata: {\"type\":\"response.completed\",\"response\":{\"id\":\"r1\",\"status\":\"completed\"}}\n\n"
	rtResp := roundTripFunc(func(r *http.Request) (*http.Response, error) {
		return &http.Response{
			StatusCode: 200,
			Header:     http.Header{"Content-Type": {"text/event-stream"}},
			Body:       io.NopCloser(strings.NewReader(respSSE)),
		}, nil
	})
	pRespTight := openai.New(openai.WithAPIKey("k"), openai.WithMaxStreamLineBytes(256), openai.WithHTTPClient(&http.Client{Transport: rtResp}))
	stResp, err := aisdk.StreamText(context.Background(), pRespTight.Responses("gpt-5-mini"), aisdk.WithPrompt("hi"))
	if err != nil {
		t.Fatalf("Responses StreamText init: %v", err)
	}
	if _, err := stResp.Result(); !errors.Is(err, spec.ErrInvalidResponse) || !strings.Contains(err.Error(), "exceeds maximum length") || !strings.Contains(err.Error(), "WithMaxStreamLineBytes") {
		t.Fatalf("expected InvalidResponseError naming WithMaxStreamLineBytes on Responses stream with 256-byte limit, got %v", err)
	}
}

type roundTripFunc func(*http.Request) (*http.Response, error)

func (f roundTripFunc) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }
