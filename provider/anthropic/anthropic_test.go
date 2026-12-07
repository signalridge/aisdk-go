package anthropic_test

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/signalridge/aisdk-go"
	"github.com/signalridge/aisdk-go/internal/vcr"
	"github.com/signalridge/aisdk-go/provider/anthropic"
	"github.com/signalridge/aisdk-go/spec"
)

func cassettePath(name string) string {
	return filepath.Join("..", "..", "testdata", "cassettes", "anthropic", name)
}

func TestAnthropicGenerateThinkingPDFCachingVCR(t *testing.T) {
	rec, err := vcr.New(cassettePath("messages_thinking_pdf.json"), vcr.ModeReplay)
	if err != nil {
		t.Fatalf("vcr load: %v", err)
	}
	p := anthropic.New(
		anthropic.WithAPIKey("test-key"),
		anthropic.WithAPIVersion("2023-06-01"),
		anthropic.WithBeta("pdfs-2024-09-25", "prompt-caching-2024-07-31"),
		anthropic.WithHeaders(map[string]string{"X-Test": "1"}),
		anthropic.WithHTTPClient(rec.Client()),
	)
	m, err := p.LanguageModel("claude-sonnet-4-5")
	if err != nil {
		t.Fatalf("LanguageModel: %v", err)
	}
	if m.SpecVersion() != spec.SpecVersionV4 || p.ProviderID() != "anthropic" {
		t.Fatalf("unexpected spec/provider: %s %s", m.SpecVersion(), p.ProviderID())
	}

	sysMsg := spec.SystemMessage("Extract invoice total.")
	sysMsg.ProviderOptions = anthropic.WithProviderOptions(anthropic.CallOptions{
		CacheControl: &anthropic.CacheControl{Type: "ephemeral"},
	})

	res, err := aisdk.GenerateText(context.Background(), m,
		aisdk.WithMessages(
			sysMsg,
			spec.UserParts(
				spec.PDFBytes([]byte("%PDF-1.4"), "invoice.pdf"),
				spec.ImageBytes([]byte{0x89, 0x50}, "image/png"),
				spec.Text("What is the total?"),
			),
			spec.AssistantParts(
				spec.ReasoningPart{Text: "prev thought", Signature: "sig_prev"},
				spec.ReasoningPart{RedactedData: "redacted_blob"},
				spec.ToolCallPart{ToolCallID: "tu_0", ToolName: "calc", Input: json.RawMessage(`{"x":1}`)},
			),
			spec.ToolMessage(spec.ToolResultPart{ToolCallID: "tu_0", ToolName: "calc", Output: spec.ToolResultText("500")}),
		),
		aisdk.WithTemperature(0.2),
		aisdk.WithTopP(0.9),
		aisdk.WithTopK(40),
		aisdk.WithStopSequences("DONE"),
		aisdk.WithSeed(1), // unsupported warning
		aisdk.WithProviderOptions(anthropic.WithProviderOptions(anthropic.CallOptions{
			Thinking: &anthropic.Thinking{Type: "enabled", BudgetTokens: 2048},
			Metadata: map[string]any{"user_id": "u1"},
		})),
	)
	if err != nil {
		t.Fatalf("GenerateText failed: %v", err)
	}
	if res.Text != "The invoice total is $500." || res.Reasoning != "Check PDF contents carefully." {
		t.Fatalf("unexpected text/reasoning: %q / %q", res.Text, res.Reasoning)
	}
	if res.Usage.CacheCreationTokens != 100 || res.Usage.CacheReadTokens != 200 || res.Usage.InputTokens != 350 || res.Usage.OutputTokens != 25 {
		t.Fatalf("unexpected usage: %+v", res.Usage)
	}
	if len(res.Warnings) != 1 {
		t.Errorf("expected seed warning, got %+v", res.Warnings)
	}
	// Verify signature preserved on ReasoningPart for multi-turn round-tripping.
	rp, ok := res.Content[0].(spec.ReasoningPart)
	if !ok || rp.Signature != "sig_abc123" {
		t.Fatalf("expected signature sig_abc123, got %+v", res.Content[0])
	}
}

func TestAnthropicStreamThinkingAndToolsVCR(t *testing.T) {
	rec, err := vcr.New(cassettePath("stream_thinking_tools.json"), vcr.ModeReplay, vcr.WithChunkSize(13))
	if err != nil {
		t.Fatalf("vcr load: %v", err)
	}
	p := anthropic.New(
		anthropic.WithTokenSource(func(context.Context) (string, error) { return "k", nil }),
		anthropic.WithHTTPClient(rec.Client()),
	)
	st, err := aisdk.StreamText(context.Background(), p.Chat("claude-sonnet-4-5"),
		aisdk.WithPrompt("Weather in Kyoto?"),
		aisdk.WithIncludeRawChunks(true),
	)
	if err != nil {
		t.Fatalf("StreamText: %v", err)
	}
	res, err := st.Result()
	if err != nil {
		t.Fatalf("Result: %v", err)
	}
	if res.Reasoning != "Need weather." || res.Text != "Checking..." || len(res.ToolCalls) != 1 || res.ToolCalls[0].ToolName != "get_weather" || res.FinishReason != spec.FinishReasonToolCalls {
		t.Fatalf("unexpected stream result: %+v", res)
	}
	if string(res.ToolCalls[0].Input) != `{"city":"Kyoto"}` {
		t.Errorf("tool input=%s", string(res.ToolCalls[0].Input))
	}
	if res.Usage.InputTokens != 40 || res.Usage.OutputTokens != 22 {
		t.Errorf("unexpected usage: %+v", res.Usage)
	}
	if rec.BodiesOpened() != 1 || rec.BodiesClosed() != 1 {
		t.Errorf("body not closed: opened=%d closed=%d", rec.BodiesOpened(), rec.BodiesClosed())
	}
}

type rtFunc func(*http.Request) (*http.Response, error)

func (f rtFunc) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

func TestAnthropicStructuredOutputNativeAndToolFallbackAndStreamError(t *testing.T) {
	type Invoice struct {
		Total float64 `json:"total" jsonschema:"minimum=0"`
	}

	// Native output_config.format json_schema
	var captured string
	rtNative := rtFunc(func(r *http.Request) (*http.Response, error) {
		b, _ := io.ReadAll(r.Body)
		captured = string(b)
		return &http.Response{
			StatusCode: 200,
			Header:     http.Header{"Content-Type": {"application/json"}},
			Body:       io.NopCloser(strings.NewReader(`{"id":"m1","model":"claude-sonnet-4-5","stop_reason":"end_turn","content":[{"type":"text","text":"{\"total\":99.5}"}],"usage":{"input_tokens":10,"output_tokens":5}}`)),
		}, nil
	})
	pNative := anthropic.New(
		anthropic.WithAPIKey("k"),
		anthropic.WithBaseURL("https://anthropic.test/v1"),
		anthropic.WithRequestHook(func(context.Context, *http.Request) error { return nil }),
		anthropic.WithHTTPClient(&http.Client{Transport: rtNative}),
	)
	res, err := aisdk.GenerateObject[Invoice](context.Background(), pNative.Chat("claude-sonnet-4-5"), aisdk.WithObjectPrompt("extract"))
	if err != nil || res.ModeUsed != aisdk.OutputModeNativeSchema || res.Object.Total != 99.5 {
		t.Fatalf("native object failed: res=%+v err=%v", res, err)
	}
	if !strings.Contains(captured, `"output_config"`) || !strings.Contains(captured, `"json_schema"`) {
		t.Errorf("expected output_config json_schema in request: %s", captured)
	}

	// Legacy model with WithDisableNativeJSONSchema(true) -> Auto chooses ToolCall
	rtTool := rtFunc(func(r *http.Request) (*http.Response, error) {
		b, _ := io.ReadAll(r.Body)
		if !strings.Contains(string(b), `"tool_choice":{"name":"__structured_output__","type":"tool"}`) {
			t.Errorf("expected forced tool_choice: %s", string(b))
		}
		return &http.Response{
			StatusCode: 200,
			Header:     http.Header{"Content-Type": {"application/json"}},
			Body:       io.NopCloser(strings.NewReader(`{"id":"m2","model":"claude-3-haiku","stop_reason":"tool_use","content":[{"type":"tool_use","id":"tu_1","name":"__structured_output__","input":{"total":42}}],"usage":{"input_tokens":10,"output_tokens":5}}`)),
		}, nil
	})
	pLegacy := anthropic.New(
		anthropic.WithAPIKey("k"),
		anthropic.WithDisableNativeJSONSchema(true),
		anthropic.WithHTTPClient(&http.Client{Transport: rtTool}),
	)
	res2, err := aisdk.GenerateObject[Invoice](context.Background(), pLegacy.Chat("claude-3-haiku"), aisdk.WithObjectPrompt("extract"))
	if err != nil || res2.ModeUsed != aisdk.OutputModeToolCall || res2.Object.Total != 42 {
		t.Fatalf("tool fallback failed: res=%+v err=%v", res2, err)
	}

	// Mid-stream overloaded_error event
	rtOver := rtFunc(func(r *http.Request) (*http.Response, error) {
		sse := "event: error\ndata: {\"type\":\"error\",\"error\":{\"type\":\"overloaded_error\",\"message\":\"Overloaded\"}}\n\n"
		return &http.Response{StatusCode: 200, Header: http.Header{}, Body: io.NopCloser(strings.NewReader(sse))}, nil
	})
	pOver := anthropic.New(anthropic.WithAPIKey("k"), anthropic.WithHTTPClient(&http.Client{Transport: rtOver}))
	st, err := aisdk.StreamText(context.Background(), pOver.Chat("claude-sonnet-4-5"), aisdk.WithPrompt("hi"))
	if err != nil {
		t.Fatalf("StreamText init: %v", err)
	}
	if _, err := st.Result(); !errors.Is(err, spec.ErrOverloaded) {
		t.Fatalf("expected ErrOverloaded on SSE error event, got %v", err)
	}

	// Unsupported modalities
	if _, err := pNative.EmbeddingModel("e"); !errors.Is(err, spec.ErrUnsupportedFeature) {
		t.Error("expected ErrUnsupportedFeature for embedding")
	}
	if _, err := pNative.RerankingModel("r"); !errors.Is(err, spec.ErrUnsupportedFeature) {
		t.Error("expected ErrUnsupportedFeature for rerank")
	}
	if _, err := pNative.ImageModel("i"); !errors.Is(err, spec.ErrUnsupportedFeature) {
		t.Error("expected ErrUnsupportedFeature for image")
	}
	if _, err := pNative.SpeechModel("s"); !errors.Is(err, spec.ErrUnsupportedFeature) {
		t.Error("expected ErrUnsupportedFeature for speech")
	}
	if _, err := pNative.TranscriptionModel("t"); !errors.Is(err, spec.ErrUnsupportedFeature) {
		t.Error("expected ErrUnsupportedFeature for transcription")
	}

	// Additional edge cases: URL image/PDF, redacted_thinking stream, tool_choice variants, refusal finish_reason
	rtEdge := rtFunc(func(r *http.Request) (*http.Response, error) {
		b, _ := io.ReadAll(r.Body)
		if strings.Contains(string(b), `"stream":true`) {
			sse := "event: content_block_start\ndata: {\"type\":\"content_block_start\",\"index\":0,\"content_block\":{\"type\":\"redacted_thinking\",\"data\":\"enc_blob\"}}\n\n" +
				"event: content_block_stop\ndata: {\"type\":\"content_block_stop\",\"index\":0}\n\n" +
				"event: message_delta\ndata: {\"type\":\"message_delta\",\"delta\":{\"stop_reason\":\"refusal\"},\"usage\":{\"output_tokens\":2}}\n\n" +
				"event: message_stop\ndata: {\"type\":\"message_stop\"}\n\n"
			return &http.Response{StatusCode: 200, Header: http.Header{}, Body: io.NopCloser(strings.NewReader(sse))}, nil
		}
		return &http.Response{
			StatusCode: 200,
			Header:     http.Header{"Content-Type": {"application/json"}},
			Body:       io.NopCloser(strings.NewReader(`{"id":"m3","model":"claude-sonnet-4-5","stop_reason":"max_tokens","content":[{"type":"redacted_thinking","data":"blob"},{"type":"text","text":"cut"}],"usage":{"input_tokens":5,"output_tokens":5}}`)),
		}, nil
	})
	pe := anthropic.New(anthropic.WithAPIKey("k"), anthropic.WithHTTPClient(&http.Client{Transport: rtEdge}))
	resEdge, err := aisdk.GenerateText(context.Background(), pe.Chat("claude-sonnet-4-5"),
		aisdk.WithMessages(spec.UserParts(
			spec.ImageURL("https://img/a.png", "image/png"),
			spec.PDFURL("https://doc/a.pdf", "a.pdf"),
		)),
		aisdk.WithToolChoice(spec.ToolChoice{Type: spec.ToolChoiceRequired}),
		aisdk.WithProviderOptions(anthropic.WithProviderOptions(anthropic.CallOptions{
			Thinking: &anthropic.Thinking{Type: "enabled", BudgetTokens: 5000},
		})),
	)
	if err != nil || resEdge.FinishReason != spec.FinishReasonLength {
		t.Fatalf("edge generate failed: %+v err=%v", resEdge, err)
	}
	stEdge, err := aisdk.StreamText(context.Background(), pe.Chat("claude-sonnet-4-5"),
		aisdk.WithPrompt("hi"),
		aisdk.WithToolChoice(spec.ToolChoice{Type: spec.ToolChoiceNone}),
	)
	if err != nil {
		t.Fatalf("edge stream init: %v", err)
	}
	edgeStreamRes, err := stEdge.Result()
	if err != nil || edgeStreamRes.FinishReason != spec.FinishReasonContentFilter {
		t.Fatalf("expected FinishReasonContentFilter, got %+v err=%v", edgeStreamRes, err)
	}

	// Regression: Anthropic SSE error classification (rate_limit_error -> RateLimitError) & multi-turn thinking signature preservation.
	rtRL := rtFunc(func(r *http.Request) (*http.Response, error) {
		sse := "event: error\ndata: {\"type\":\"error\",\"error\":{\"type\":\"rate_limit_error\",\"message\":\"rate limit exceeded\"}}\n\n"
		return &http.Response{StatusCode: 200, Header: http.Header{}, Body: io.NopCloser(strings.NewReader(sse))}, nil
	})
	pRL := anthropic.New(anthropic.WithAPIKey("k"), anthropic.WithHTTPClient(&http.Client{Transport: rtRL}))
	stRL, err := aisdk.StreamText(context.Background(), pRL.Chat("claude-sonnet-4-5"), aisdk.WithPrompt("hi"))
	if err != nil {
		t.Fatalf("StreamText init: %v", err)
	}
	if _, err := stRL.Result(); !errors.Is(err, spec.ErrRateLimit) {
		t.Fatalf("expected ErrRateLimit on Anthropic SSE rate_limit_error, got %v", err)
	}

	type ToolIn struct {
		N int `json:"n"`
	}
	var antBodies []string
	rtMulti := rtFunc(func(r *http.Request) (*http.Response, error) {
		b, _ := io.ReadAll(r.Body)
		antBodies = append(antBodies, string(b))
		if len(antBodies) == 1 {
			return &http.Response{
				StatusCode: 200,
				Header:     http.Header{"Content-Type": {"application/json"}},
				Body:       io.NopCloser(strings.NewReader(`{"id":"m1","model":"claude-sonnet-4-5","stop_reason":"tool_use","content":[{"type":"thinking","thinking":"plan","signature":"ant_sig_1"},{"type":"tool_use","id":"tu_1","name":"sq","input":{"n":3}}],"usage":{"input_tokens":10,"output_tokens":8}}`)),
			}, nil
		}
		return &http.Response{
			StatusCode: 200,
			Header:     http.Header{"Content-Type": {"application/json"}},
			Body:       io.NopCloser(strings.NewReader(`{"id":"m2","model":"claude-sonnet-4-5","stop_reason":"end_turn","content":[{"type":"text","text":"9"}],"usage":{"input_tokens":20,"output_tokens":4}}`)),
		}, nil
	})
	pMulti := anthropic.New(anthropic.WithAPIKey("k"), anthropic.WithHTTPClient(&http.Client{Transport: rtMulti}))
	sqTool := aisdk.NewTool("sq", "square", func(_ context.Context, in ToolIn) (int, error) { return in.N * in.N, nil })
	mRes, err := aisdk.GenerateText(context.Background(), pMulti.Chat("claude-sonnet-4-5"),
		aisdk.WithPrompt("square 3"),
		aisdk.WithTools(sqTool),
		aisdk.WithMaxSteps(3),
	)
	if err != nil || mRes.Text != "9" {
		t.Fatalf("Anthropic multi-turn failed: res=%+v err=%v", mRes, err)
	}
	if len(antBodies) != 2 || !strings.Contains(antBodies[1], `"signature":"ant_sig_1"`) {
		t.Fatalf("Anthropic step 2 dropped thinking signature: %v", antBodies)
	}
}

// TestAnthropicStreamMultiThinkingAndRedactedRoundTrip verifies that
// StreamText keeps every thinking and redacted_thinking block separately with its
// own signature and round-trips all blocks unmodified to step 2 (mirroring GenerateText).
func TestAnthropicStreamMultiThinkingAndRedactedRoundTrip(t *testing.T) {
	type ToolIn struct {
		N int `json:"n"`
	}
	sqTool := aisdk.NewTool("sq", "square", func(_ context.Context, in ToolIn) (int, error) {
		return in.N * in.N, nil
	})

	var stepBodies []string
	rt := rtFunc(func(r *http.Request) (*http.Response, error) {
		b, _ := io.ReadAll(r.Body)
		stepBodies = append(stepBodies, string(b))
		if len(stepBodies) == 1 {
			sse := strings.Join([]string{
				`event: message_start`,
				`data: {"type":"message_start","message":{"id":"m1","model":"claude-sonnet-4-5","usage":{"input_tokens":10,"output_tokens":0}}}`,
				``,
				`event: content_block_start`,
				`data: {"type":"content_block_start","index":0,"content_block":{"type":"thinking","thinking":""}}`,
				``,
				`event: content_block_delta`,
				`data: {"type":"content_block_delta","index":0,"delta":{"type":"thinking_delta","thinking":"first thought"}}`,
				``,
				`event: content_block_delta`,
				`data: {"type":"content_block_delta","index":0,"delta":{"type":"signature_delta","signature":"sig_1a"}}`,
				``,
				`event: content_block_delta`,
				`data: {"type":"content_block_delta","index":0,"delta":{"type":"signature_delta","signature":"_1b"}}`,
				``,
				`event: content_block_stop`,
				`data: {"type":"content_block_stop","index":0}`,
				``,
				`event: content_block_start`,
				`data: {"type":"content_block_start","index":1,"content_block":{"type":"redacted_thinking","data":"enc_redacted_blob"}}`,
				``,
				`event: content_block_stop`,
				`data: {"type":"content_block_stop","index":1}`,
				``,
				`event: content_block_start`,
				`data: {"type":"content_block_start","index":2,"content_block":{"type":"thinking","thinking":""}}`,
				``,
				`event: content_block_delta`,
				`data: {"type":"content_block_delta","index":2,"delta":{"type":"thinking_delta","thinking":"second thought"}}`,
				``,
				`event: content_block_delta`,
				`data: {"type":"content_block_delta","index":2,"delta":{"type":"signature_delta","signature":"sig_2"}}`,
				``,
				`event: content_block_stop`,
				`data: {"type":"content_block_stop","index":2}`,
				``,
				`event: content_block_start`,
				`data: {"type":"content_block_start","index":3,"content_block":{"type":"tool_use","id":"tu_1","name":"sq","input":{}}}`,
				``,
				`event: content_block_delta`,
				`data: {"type":"content_block_delta","index":3,"delta":{"type":"input_json_delta","partial_json":"{\"n\":4}"}}`,
				``,
				`event: content_block_stop`,
				`data: {"type":"content_block_stop","index":3}`,
				``,
				`event: message_delta`,
				`data: {"type":"message_delta","delta":{"stop_reason":"tool_use"},"usage":{"output_tokens":20}}`,
				``,
				`event: message_stop`,
				`data: {"type":"message_stop"}`,
				``,
				``,
			}, "\n")
			return &http.Response{
				StatusCode: 200,
				Header:     http.Header{"Content-Type": {"text/event-stream"}},
				Body:       io.NopCloser(strings.NewReader(sse)),
			}, nil
		}
		sse2 := strings.Join([]string{
			`event: message_start`,
			`data: {"type":"message_start","message":{"id":"m2","model":"claude-sonnet-4-5","usage":{"input_tokens":30,"output_tokens":0}}}`,
			``,
			`event: content_block_start`,
			`data: {"type":"content_block_start","index":0,"content_block":{"type":"text","text":""}}`,
			``,
			`event: content_block_delta`,
			`data: {"type":"content_block_delta","index":0,"delta":{"type":"text_delta","text":"16"}}`,
			``,
			`event: content_block_stop`,
			`data: {"type":"content_block_stop","index":0}`,
			``,
			`event: message_delta`,
			`data: {"type":"message_delta","delta":{"stop_reason":"end_turn"},"usage":{"output_tokens":5}}`,
			``,
			`event: message_stop`,
			`data: {"type":"message_stop"}`,
			``,
			``,
		}, "\n")
		return &http.Response{
			StatusCode: 200,
			Header:     http.Header{"Content-Type": {"text/event-stream"}},
			Body:       io.NopCloser(strings.NewReader(sse2)),
		}, nil
	})

	p := anthropic.New(anthropic.WithAPIKey("k"), anthropic.WithHTTPClient(&http.Client{Transport: rt}))
	st, err := aisdk.StreamText(context.Background(), p.Chat("claude-sonnet-4-5"),
		aisdk.WithPrompt("square 4"),
		aisdk.WithTools(sqTool),
		aisdk.WithMaxSteps(3),
	)
	if err != nil {
		t.Fatalf("StreamText init: %v", err)
	}
	res, err := st.Result()
	if err != nil {
		t.Fatalf("StreamText Result: %v", err)
	}
	if len(res.Steps) != 2 || res.Text != "16" {
		t.Fatalf("unexpected result: steps=%d text=%q", len(res.Steps), res.Text)
	}
	if len(stepBodies) != 2 {
		t.Fatalf("expected 2 requests, got %d", len(stepBodies))
	}

	var req2 struct {
		Messages []struct {
			Role    string `json:"role"`
			Content []struct {
				Type      string `json:"type"`
				Thinking  string `json:"thinking"`
				Signature string `json:"signature"`
				Data      string `json:"data"`
				ID        string `json:"id"`
			} `json:"content"`
		} `json:"messages"`
	}
	if err := json.Unmarshal([]byte(stepBodies[1]), &req2); err != nil {
		t.Fatalf("decode step 2 request: %v", err)
	}
	if len(req2.Messages) < 2 || req2.Messages[1].Role != "assistant" {
		t.Fatalf("expected assistant message at index 1, got %+v", req2.Messages)
	}
	blocks := req2.Messages[1].Content
	if len(blocks) != 4 {
		t.Fatalf("expected 4 assistant blocks (thinking, redacted_thinking, thinking, tool_use), got %d: %+v", len(blocks), blocks)
	}
	if blocks[0].Type != "thinking" || blocks[0].Thinking != "first thought" || blocks[0].Signature != "sig_1a_1b" {
		t.Fatalf("block[0] mismatch: %+v", blocks[0])
	}
	if blocks[1].Type != "redacted_thinking" || blocks[1].Data != "enc_redacted_blob" {
		t.Fatalf("block[1] mismatch: %+v", blocks[1])
	}
	if blocks[2].Type != "thinking" || blocks[2].Thinking != "second thought" || blocks[2].Signature != "sig_2" {
		t.Fatalf("block[2] mismatch: %+v", blocks[2])
	}
	if blocks[3].Type != "tool_use" || blocks[3].ID != "tu_1" {
		t.Fatalf("block[3] mismatch: %+v", blocks[3])
	}
}

func TestAnthropicFinishReasonContextWindowExceeded(t *testing.T) {
	rt := rtFunc(func(r *http.Request) (*http.Response, error) {
		return &http.Response{
			StatusCode: 200,
			Header:     http.Header{"Content-Type": {"application/json"}},
			Body:       io.NopCloser(strings.NewReader(`{"id":"m1","model":"claude-sonnet-4-5","stop_reason":"model_context_window_exceeded","content":[{"type":"text","text":"truncated"}],"usage":{"input_tokens":10,"output_tokens":2}}`)),
		}, nil
	})
	p := anthropic.New(anthropic.WithAPIKey("k"), anthropic.WithHTTPClient(&http.Client{Transport: rt}))
	res, err := aisdk.GenerateText(context.Background(), p.Chat("claude-sonnet-4-5"), aisdk.WithPrompt("hi"))
	if err != nil {
		t.Fatalf("GenerateText failed: %v", err)
	}
	if res.FinishReason != spec.FinishReasonLength {
		t.Fatalf("model_context_window_exceeded mapped to %q, want %q", res.FinishReason, spec.FinishReasonLength)
	}
}

func TestAnthropicStreamSilentTruncationAndNonSSE200(t *testing.T) {
	rtTrunc := rtFunc(func(r *http.Request) (*http.Response, error) {
		sse := "event: content_block_start\ndata: {\"type\":\"content_block_start\",\"index\":0,\"content_block\":{\"type\":\"text\",\"text\":\"\"}}\n\n" +
			"event: content_block_delta\ndata: {\"type\":\"content_block_delta\",\"index\":0,\"delta\":{\"type\":\"text_delta\",\"text\":\"cut\"}}\n\n"
		return &http.Response{
			StatusCode: 200,
			Header:     http.Header{"Content-Type": {"text/event-stream"}},
			Body:       io.NopCloser(strings.NewReader(sse)),
		}, nil
	})
	pTrunc := anthropic.New(anthropic.WithAPIKey("k"), anthropic.WithHTTPClient(&http.Client{Transport: rtTrunc}))
	st, err := aisdk.StreamText(context.Background(), pTrunc.Chat("claude-sonnet-4-5"), aisdk.WithPrompt("hi"))
	if err != nil {
		t.Fatalf("StreamText init: %v", err)
	}
	if _, err := st.Result(); !errors.Is(err, spec.ErrInvalidResponse) {
		t.Fatalf("expected ErrInvalidResponse on truncated Anthropic stream, got %v", err)
	}

	pr, pw := io.Pipe()
	defer pw.Close()
	rtHTML := rtFunc(func(r *http.Request) (*http.Response, error) {
		return &http.Response{
			StatusCode: 200,
			Header:     http.Header{"Content-Type": {"text/html"}},
			Body:       pr,
		}, nil
	})
	pHTML := anthropic.New(anthropic.WithAPIKey("k"), anthropic.WithHTTPClient(&http.Client{Transport: rtHTML}))
	done := make(chan error, 1)
	go func() {
		_, dErr := aisdk.StreamText(context.Background(), pHTML.Chat("claude-sonnet-4-5"), aisdk.WithPrompt("hi"))
		done <- dErr
	}()
	select {
	case err = <-done:
		if !errors.Is(err, spec.ErrInvalidResponse) {
			t.Fatalf("expected ErrInvalidResponse on held-open text/html 200 body, got %v", err)
		}
		if _, wErr := pw.Write([]byte("x")); !errors.Is(wErr, io.ErrClosedPipe) {
			t.Fatalf("expected response body to be closed immediately, write err=%v", wErr)
		}
	case <-time.After(200 * time.Millisecond):
		t.Fatal("Anthropic StreamText blocked on held-open text/html body")
	}

	// Valid SSE labelled application/json works on Anthropic wire.
	rtJSONSSE := rtFunc(func(r *http.Request) (*http.Response, error) {
		sse := "event: content_block_start\ndata: {\"type\":\"content_block_start\",\"index\":0,\"content_block\":{\"type\":\"text\",\"text\":\"\"}}\n\n" +
			"event: content_block_delta\ndata: {\"type\":\"content_block_delta\",\"index\":0,\"delta\":{\"type\":\"text_delta\",\"text\":\"hi\"}}\n\n" +
			"event: content_block_stop\ndata: {\"type\":\"content_block_stop\",\"index\":0}\n\n" +
			"event: message_delta\ndata: {\"type\":\"message_delta\",\"delta\":{\"stop_reason\":\"end_turn\"}}\n\n" +
			"event: message_stop\ndata: {\"type\":\"message_stop\"}\n\n"
		return &http.Response{
			StatusCode: 200,
			Header:     http.Header{"Content-Type": {"application/json"}},
			Body:       io.NopCloser(strings.NewReader(sse)),
		}, nil
	})
	pJSONSSE := anthropic.New(anthropic.WithAPIKey("k"), anthropic.WithHTTPClient(&http.Client{Transport: rtJSONSSE}))
	stJSON, err := aisdk.StreamText(context.Background(), pJSONSSE.Chat("claude-sonnet-4-5"), aisdk.WithPrompt("hi"))
	if err != nil {
		t.Fatalf("Anthropic StreamText with application/json SSE failed: %v", err)
	}
	if resJSON, err := stJSON.Result(); err != nil || resJSON.Text != "hi" {
		t.Fatalf("expected text hi from application/json SSE, got res=%+v err=%v", resJSON, err)
	}
}

func TestAnthropicConfigurableMaxStreamLineBytes(t *testing.T) {
	payload := strings.Repeat("c", 1024)
	sse := "event: content_block_start\ndata: {\"type\":\"content_block_start\",\"index\":0,\"content_block\":{\"type\":\"text\",\"text\":\"\"}}\n\n" +
		"event: content_block_delta\ndata: {\"type\":\"content_block_delta\",\"index\":0,\"delta\":{\"type\":\"text_delta\",\"text\":\"" + payload + "\"}}\n\n" +
		"event: content_block_stop\ndata: {\"type\":\"content_block_stop\",\"index\":0}\n\n" +
		"event: message_delta\ndata: {\"type\":\"message_delta\",\"delta\":{\"stop_reason\":\"end_turn\"}}\n\n" +
		"event: message_stop\ndata: {\"type\":\"message_stop\"}\n\n"
	rt := rtFunc(func(r *http.Request) (*http.Response, error) {
		return &http.Response{
			StatusCode: 200,
			Header:     http.Header{"Content-Type": {"text/event-stream"}},
			Body:       io.NopCloser(strings.NewReader(sse)),
		}, nil
	})
	pTight := anthropic.New(anthropic.WithAPIKey("k"), anthropic.WithMaxStreamLineBytes(256), anthropic.WithHTTPClient(&http.Client{Transport: rt}))
	st, err := aisdk.StreamText(context.Background(), pTight.Chat("claude-sonnet-4-5"), aisdk.WithPrompt("hi"))
	if err != nil {
		t.Fatalf("StreamText init: %v", err)
	}
	if _, err := st.Result(); !errors.Is(err, spec.ErrInvalidResponse) || !strings.Contains(err.Error(), "exceeds maximum length") || !strings.Contains(err.Error(), "WithMaxStreamLineBytes") {
		t.Fatalf("expected InvalidResponseError naming WithMaxStreamLineBytes with 256-byte limit, got %v", err)
	}
	stOK, err := aisdk.StreamText(context.Background(), pTight.Chat("claude-sonnet-4-5"), aisdk.WithPrompt("hi"), aisdk.WithMaxStreamLineBytes(4096))
	if err != nil {
		t.Fatalf("StreamText override init: %v", err)
	}
	if res, err := stOK.Result(); err != nil || res.Text != payload {
		t.Fatalf("expected call override to succeed: err=%v", err)
	}
}
