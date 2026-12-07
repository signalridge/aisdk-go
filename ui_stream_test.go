package aisdk_test

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"os/exec"
	"strings"
	"testing"

	"github.com/signalridge/aisdk-go"
	"github.com/signalridge/aisdk-go/spec"
)

// TestUIMessageStreamConformanceSSE verifies UI Message Stream v1 SSE framing and chunk schemas.
func TestUIMessageStreamConformanceSSE(t *testing.T) {
	type CityIn struct {
		City string `json:"city"`
	}
	type CityOut struct {
		City    string `json:"city"`
		Weather string `json:"weather"`
	}

	model := &mockLanguageModel{
		provider: "mock",
		modelID:  "m1",
		streamFn: func(_ context.Context, step int, _ spec.CallOptions) (*spec.StreamResult, error) {
			if step == 0 {
				seq := func(yield func(spec.StreamPart, error) bool) {
					parts := []spec.StreamPart{
						{Type: spec.StreamPartStreamStart},
						{Type: spec.StreamPartReasoningStart, ID: "r1"},
						{Type: spec.StreamPartReasoningDelta, ID: "r1", Delta: "Checking weather"},
						{Type: spec.StreamPartReasoningEnd, ID: "r1"},
						{Type: spec.StreamPartToolInputStart, ToolCallID: "call_1", ToolName: "get_weather"},
						{Type: spec.StreamPartToolInputDelta, ToolCallID: "call_1", Delta: `{"city":"Tokyo"}`},
						{Type: spec.StreamPartToolCall, ToolCallID: "call_1", ToolName: "get_weather", ToolInput: json.RawMessage(`{"city":"Tokyo"}`)},
						{Type: spec.StreamPartFinish, FinishReason: spec.FinishReasonToolCalls},
					}
					for _, p := range parts {
						if !yield(p, nil) {
							return
						}
					}
				}
				return spec.NewStreamResult(seq, spec.RequestMetadata{}, spec.ResponseMetadata{}, nil), nil
			}
			seq := func(yield func(spec.StreamPart, error) bool) {
				parts := []spec.StreamPart{
					{Type: spec.StreamPartStreamStart},
					{Type: spec.StreamPartSource, Source: &spec.SourcePart{SourceType: "url", ID: "src_1", URL: "https://weather.example", Title: "Weather"}},
					{Type: spec.StreamPartTextStart, ID: "txt_1"},
					{Type: spec.StreamPartTextDelta, ID: "txt_1", Delta: "Sunny in Tokyo"},
					{Type: spec.StreamPartTextEnd, ID: "txt_1"},
					{Type: spec.StreamPartFinish, FinishReason: spec.FinishReasonStop},
				}
				for _, p := range parts {
					if !yield(p, nil) {
						return
					}
				}
			}
			return spec.NewStreamResult(seq, spec.RequestMetadata{}, spec.ResponseMetadata{}, nil), nil
		},
	}

	weatherTool := aisdk.NewTool("get_weather", "weather", func(_ context.Context, in CityIn) (CityOut, error) {
		return CityOut{City: in.City, Weather: "sunny"}, nil
	})

	stream, err := aisdk.StreamText(context.Background(), model,
		aisdk.WithPrompt("Weather in Tokyo?"),
		aisdk.WithTools(weatherTool),
		aisdk.WithMaxSteps(3),
	)
	if err != nil {
		t.Fatalf("StreamText failed: %v", err)
	}

	rec := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodPost, "/api/chat", nil)
	stream.ToUIMessageStreamHandler(
		aisdk.WithUIMessageID("msg_1"),
		aisdk.WithUISendSources(true),
	).ServeHTTP(rec, req)

	if rec.Code != http.StatusOK {
		t.Fatalf("status=%d, want 200", rec.Code)
	}
	if got := rec.Header().Get(aisdk.UIStreamHeaderName); got != aisdk.UIStreamHeaderVersion {
		t.Fatalf("header %s=%q, want %q", aisdk.UIStreamHeaderName, got, aisdk.UIStreamHeaderVersion)
	}
	if got := rec.Header().Get("Content-Type"); got != "text/event-stream" {
		t.Fatalf("Content-Type=%q, want text/event-stream", got)
	}
	if got := rec.Header().Get("x-accel-buffering"); got != "no" {
		t.Fatalf("x-accel-buffering=%q, want no", got)
	}

	want := strings.Join([]string{
		`data: {"type":"start","messageId":"msg_1"}`,
		`data: {"type":"start-step"}`,
		`data: {"type":"reasoning-start","id":"r1"}`,
		`data: {"type":"reasoning-delta","id":"r1","delta":"Checking weather"}`,
		`data: {"type":"reasoning-end","id":"r1"}`,
		`data: {"type":"tool-input-start","toolCallId":"call_1","toolName":"get_weather"}`,
		`data: {"type":"tool-input-delta","toolCallId":"call_1","inputTextDelta":"{\"city\":\"Tokyo\"}"}`,
		`data: {"type":"tool-input-available","toolCallId":"call_1","toolName":"get_weather","input":{"city":"Tokyo"}}`,
		`data: {"type":"tool-output-available","toolCallId":"call_1","output":{"city":"Tokyo","weather":"sunny"}}`,
		`data: {"type":"finish-step"}`,
		`data: {"type":"start-step"}`,
		`data: {"type":"source-url","sourceId":"src_1","url":"https://weather.example","title":"Weather"}`,
		`data: {"type":"text-start","id":"txt_1"}`,
		`data: {"type":"text-delta","id":"txt_1","delta":"Sunny in Tokyo"}`,
		`data: {"type":"text-end","id":"txt_1"}`,
		`data: {"type":"finish-step"}`,
		`data: {"type":"finish","finishReason":"stop"}`,
		`data: [DONE]`,
	}, "\n\n") + "\n\n"

	if rec.Body.String() != want {
		t.Fatalf("SSE mismatch:\ngot:\n%s\nwant:\n%s", rec.Body.String(), want)
	}

	// Cross-runtime JS validation using bun if available offline.
	if bunPath, err := exec.LookPath("bun"); err == nil {
		cmd := exec.Command(bunPath, "testdata/conformance/verify_uistream.mjs")
		cmd.Stdin = strings.NewReader(rec.Body.String())
		out, runErr := cmd.CombinedOutput()
		if runErr != nil || !strings.HasPrefix(strings.TrimSpace(string(out)), "OK:17") {
			t.Fatalf("bun conformance check failed: out=%q err=%v", string(out), runErr)
		}
	}
}

func TestUIMessageStreamErrorAndCustomDataAndTextStream(t *testing.T) {
	// Test error frame
	errModel := &mockLanguageModel{
		provider: "mock",
		modelID:  "m1",
		streamFn: func(_ context.Context, _ int, _ spec.CallOptions) (*spec.StreamResult, error) {
			seq := func(yield func(spec.StreamPart, error) bool) {
				yield(spec.StreamPart{Type: spec.StreamPartError, Err: errors.New("upstream failed")}, errors.New("upstream failed"))
			}
			return spec.NewStreamResult(seq, spec.RequestMetadata{}, spec.ResponseMetadata{}, nil), nil
		},
	}
	st, err := aisdk.StreamText(context.Background(), errModel, aisdk.WithPrompt("hi"))
	if err != nil {
		t.Fatalf("StreamText init failed: %v", err)
	}
	var buf bytes.Buffer
	if err := st.WriteUIMessageStream(&buf, aisdk.WithUIOnError(func(e error) string { return "masked: " + e.Error() })); err != nil {
		t.Fatalf("WriteUIMessageStream failed: %v", err)
	}
	if !strings.Contains(buf.String(), `data: {"type":"error","errorText":"masked: upstream failed"}`) ||
		!strings.HasSuffix(buf.String(), "data: [DONE]\n\n") {
		t.Fatalf("unexpected error SSE: %s", buf.String())
	}

	// Test UIMessageStreamWriter custom data-* and source-document/file/abort
	var wbuf bytes.Buffer
	sw := aisdk.NewUIMessageStreamWriter(&wbuf)
	_ = sw.WriteData("progress", "p1", map[string]any{"pct": 50}, true)
	_ = sw.WriteChunk(aisdk.UIMessageChunk{Type: "source-document", SourceID: "d1", MediaType: "application/pdf", Title: "Paper", Filename: "p.pdf"})
	_ = sw.WriteChunk(aisdk.UIMessageChunk{Type: "file", URL: "data:image/png;base64,AA==", MediaType: "image/png"})
	_ = sw.WriteChunk(aisdk.UIMessageChunk{Type: "abort", Reason: "cancelled"})
	_ = sw.WriteDone()
	for _, want := range []string{
		`data: {"type":"data-progress","id":"p1","data":{"pct":50},"transient":true}`,
		`data: {"type":"source-document","sourceId":"d1","mediaType":"application/pdf","title":"Paper","filename":"p.pdf"}`,
		`data: {"type":"file","url":"data:image/png;base64,AA==","mediaType":"image/png"}`,
		`data: {"type":"abort","reason":"cancelled"}`,
		`data: [DONE]`,
	} {
		if !strings.Contains(wbuf.String(), want) {
			t.Errorf("missing %s in:\n%s", want, wbuf.String())
		}
	}

	// Test PipeTextStreamToResponse
	txtModel := &mockLanguageModel{
		provider: "mock",
		modelID:  "m1",
		streamFn: func(_ context.Context, _ int, _ spec.CallOptions) (*spec.StreamResult, error) {
			seq := func(yield func(spec.StreamPart, error) bool) {
				yield(spec.StreamPart{Type: spec.StreamPartTextDelta, Delta: "Hello "}, nil)
				yield(spec.StreamPart{Type: spec.StreamPartTextDelta, Delta: "world"}, nil)
				yield(spec.StreamPart{Type: spec.StreamPartFinish, FinishReason: spec.FinishReasonStop}, nil)
			}
			return spec.NewStreamResult(seq, spec.RequestMetadata{}, spec.ResponseMetadata{}, nil), nil
		},
	}
	ts, err := aisdk.StreamText(context.Background(), txtModel, aisdk.WithPrompt("hi"))
	if err != nil {
		t.Fatalf("StreamText failed: %v", err)
	}
	rec := httptest.NewRecorder()
	ts.ToTextStreamHandler().ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/", nil))
	if rec.Body.String() != "Hello world" || !strings.HasPrefix(rec.Header().Get("Content-Type"), "text/plain") {
		t.Fatalf("unexpected text stream response: body=%q ct=%q", rec.Body.String(), rec.Header().Get("Content-Type"))
	}
}

func TestUIMessageStreamRegressionFixes(t *testing.T) {
	// 1. Default onError masks raw internal error strings (never leaks secret-internal-db-host:5432).
	errModel := &mockLanguageModel{
		provider: "mock",
		modelID:  "m1",
		streamFn: func(_ context.Context, _ int, _ spec.CallOptions) (*spec.StreamResult, error) {
			seq := func(yield func(spec.StreamPart, error) bool) {
				yield(spec.StreamPart{Type: spec.StreamPartTextStart, ID: "t1"}, nil)
				yield(spec.StreamPart{Type: spec.StreamPartTextDelta, ID: "t1", Delta: "partial"}, nil)
				yield(spec.StreamPart{Type: spec.StreamPartError, Err: errors.New("secret-internal-db-host:5432")}, errors.New("secret-internal-db-host:5432"))
			}
			return spec.NewStreamResult(seq, spec.RequestMetadata{}, spec.ResponseMetadata{}, nil), nil
		},
	}
	stErr, err := aisdk.StreamText(context.Background(), errModel, aisdk.WithPrompt("hi"))
	if err != nil {
		t.Fatalf("StreamText init: %v", err)
	}
	recErr := httptest.NewRecorder()
	if err := stErr.PipeUIMessageStreamToResponse(recErr); err != nil {
		t.Fatalf("PipeUIMessageStreamToResponse: %v", err)
	}
	bodyErr := recErr.Body.String()
	if strings.Contains(bodyErr, "secret-internal-db-host:5432") {
		t.Fatalf("leaked raw internal error over SSE: %s", bodyErr)
	}
	if !strings.Contains(bodyErr, `data: {"type":"text-end","id":"t1"}`) ||
		!strings.Contains(bodyErr, `data: {"type":"error","errorText":"An error occurred."}`) ||
		!strings.HasSuffix(bodyErr, "data: [DONE]\n\n") {
		t.Fatalf("unexpected default error SSE: %s", bodyErr)
	}

	// 2. Unrecognized finishReason omits finishReason; sendSources defaults to false; message-metadata emitted.
	unkModel := &mockLanguageModel{
		provider: "mock",
		modelID:  "m1",
		streamFn: func(_ context.Context, _ int, _ spec.CallOptions) (*spec.StreamResult, error) {
			seq := func(yield func(spec.StreamPart, error) bool) {
				yield(spec.StreamPart{Type: spec.StreamPartSource, Source: &spec.SourcePart{SourceType: "url", ID: "s1", URL: "https://example.com"}}, nil)
				yield(spec.StreamPart{Type: spec.StreamPartTextDelta, ID: "t1", Delta: "ok"}, nil)
				yield(spec.StreamPart{Type: spec.StreamPartFinish, FinishReason: spec.FinishReason("unknown")}, nil)
			}
			return spec.NewStreamResult(seq, spec.RequestMetadata{}, spec.ResponseMetadata{}, nil), nil
		},
	}
	stUnk, err := aisdk.StreamText(context.Background(), unkModel, aisdk.WithPrompt("hi"))
	if err != nil {
		t.Fatalf("StreamText init: %v", err)
	}
	var unkBuf bytes.Buffer
	if err := stUnk.WriteUIMessageStream(&unkBuf, aisdk.WithUIMessageMetadata(func(p spec.StreamPart) any {
		if p.Type == spec.StreamPartStepFinish {
			return map[string]any{"step": p.StepIndex}
		}
		return nil
	})); err != nil {
		t.Fatalf("WriteUIMessageStream: %v", err)
	}
	unkOut := unkBuf.String()
	if strings.Contains(unkOut, `"finishReason":"unknown"`) {
		t.Fatalf("invalid finishReason=unknown emitted: %s", unkOut)
	}
	if !strings.Contains(unkOut, `data: {"type":"finish"}`) {
		t.Fatalf("expected finish without unknown finishReason: %s", unkOut)
	}
	if strings.Contains(unkOut, `"source-url"`) {
		t.Fatalf("sendSources should default to false: %s", unkOut)
	}
	if !strings.Contains(unkOut, `data: {"type":"message-metadata","messageMetadata":{"step":0}}`) {
		t.Fatalf("expected intermediate message-metadata chunk: %s", unkOut)
	}
	if bunPath, err := exec.LookPath("bun"); err == nil {
		cmd := exec.Command(bunPath, "testdata/conformance/verify_uistream.mjs")
		cmd.Stdin = strings.NewReader(unkOut)
		if out, runErr := cmd.CombinedOutput(); runErr != nil {
			t.Fatalf("bun schema check failed: %s (%v)", string(out), runErr)
		}
	}

	// 3. Truncated/malformed tool JSON emits tool-input-error cleanly with [DONE] (never crashes MarshalJSON).
	truncModel := &mockLanguageModel{
		provider: "mock",
		modelID:  "m1",
		streamFn: func(_ context.Context, _ int, _ spec.CallOptions) (*spec.StreamResult, error) {
			seq := func(yield func(spec.StreamPart, error) bool) {
				yield(spec.StreamPart{Type: spec.StreamPartTextStart, ID: "t1"}, nil)
				yield(spec.StreamPart{Type: spec.StreamPartTextDelta, ID: "t1", Delta: "Calling"}, nil)
				yield(spec.StreamPart{Type: spec.StreamPartToolInputStart, ToolCallID: "call_bad", ToolName: "fn"}, nil)
				yield(spec.StreamPart{Type: spec.StreamPartToolInputDelta, ToolCallID: "call_bad", Delta: `{"x":`}, nil)
				yield(spec.StreamPart{Type: spec.StreamPartToolCall, ToolCallID: "call_bad", ToolName: "fn", ToolInput: json.RawMessage(`{"x":`)}, nil)
				yield(spec.StreamPart{Type: spec.StreamPartFinish, FinishReason: spec.FinishReasonLength}, nil)
			}
			return spec.NewStreamResult(seq, spec.RequestMetadata{}, spec.ResponseMetadata{}, nil), nil
		},
	}
	stTrunc, err := aisdk.StreamText(context.Background(), truncModel, aisdk.WithPrompt("hi"))
	if err != nil {
		t.Fatalf("StreamText init: %v", err)
	}
	var truncBuf bytes.Buffer
	if err := stTrunc.WriteUIMessageStream(&truncBuf); err != nil {
		t.Fatalf("WriteUIMessageStream crashed on truncated tool JSON: %v", err)
	}
	truncOut := truncBuf.String()
	// Text block must close before tool-input-start, tool-input-error emitted, and [DONE] present.
	if strings.Index(truncOut, `"type":"text-end"`) > strings.Index(truncOut, `"type":"tool-input-start"`) {
		t.Fatalf("text-end must precede tool-input-start: %s", truncOut)
	}
	if !strings.Contains(truncOut, `"type":"tool-input-error"`) || !strings.HasSuffix(truncOut, "data: [DONE]\n\n") {
		t.Fatalf("expected tool-input-error and [DONE]: %s", truncOut)
	}
	if bunPath, err := exec.LookPath("bun"); err == nil {
		cmd := exec.Command(bunPath, "testdata/conformance/verify_uistream.mjs")
		cmd.Stdin = strings.NewReader(truncOut)
		if out, runErr := cmd.CombinedOutput(); runErr != nil {
			t.Fatalf("bun schema check failed on tool-input-error: %s (%v)", string(out), runErr)
		}
	}

	// 4. WithRepairToolCall repairs malformed JSON cleanly into tool-input-available.
	stRep, err := aisdk.StreamText(context.Background(), truncModel,
		aisdk.WithPrompt("hi"),
		aisdk.WithRepairToolCall(func(_ context.Context, tc spec.ToolCallPart, _ []aisdk.Tool, _ error) (spec.ToolCallPart, error) {
			tc.Input = json.RawMessage(`{"x":1}`)
			return tc, nil
		}),
	)
	if err != nil {
		t.Fatalf("StreamText repair init: %v", err)
	}
	var repBuf bytes.Buffer
	if err := stRep.WriteUIMessageStream(&repBuf); err != nil {
		t.Fatalf("WriteUIMessageStream repair failed: %v", err)
	}
	if !strings.Contains(repBuf.String(), `data: {"type":"tool-input-available","toolCallId":"call_bad","toolName":"fn","input":{"x":1}}`) {
		t.Fatalf("expected repaired tool-input-available: %s", repBuf.String())
	}
}
