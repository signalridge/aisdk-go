package spec_test

import (
	"encoding/json"
	"errors"
	"net/http"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/signalridge/aisdk-go/spec"
)

func TestContentPartsJSONRoundTrip(t *testing.T) {
	orig := spec.ContentParts{
		spec.Text("hello"),
		spec.ImageURL("https://example.com/a.png", "image/png"),
		spec.ImageBytes([]byte{1, 2, 3}, "image/jpeg"),
		spec.PDFBytes([]byte("%PDF-1.4"), "paper.pdf"),
		spec.PDFURL("https://example.com/p.pdf", "p.pdf"),
		spec.ReasoningPart{Text: "let me think", Signature: "sig-1"},
		spec.ToolCallPart{ToolCallID: "call_1", ToolName: "weather", Input: json.RawMessage(`{"city":"Tokyo"}`)},
		spec.ToolResultPart{ToolCallID: "call_1", ToolName: "weather", Output: spec.ToolResultJSON(json.RawMessage(`{"temp":22}`))},
		spec.SourcePart{SourceType: "url", ID: "s1", URL: "https://arxiv.org/abs/2401.00001", Title: "Paper"},
	}

	b, err := json.Marshal(orig)
	if err != nil {
		t.Fatalf("marshal failed: %v", err)
	}

	// Verify camelCase discriminators in serialized JSON.
	s := string(b)
	for _, want := range []string{
		`"type":"text"`,
		`"type":"image"`,
		`"type":"file"`,
		`"type":"reasoning"`,
		`"type":"tool-call"`,
		`"toolCallId":"call_1"`,
		`"toolName":"weather"`,
		`"type":"tool-result"`,
		`"type":"source"`,
		`"mediaType":"application/pdf"`,
	} {
		if !strings.Contains(s, want) {
			t.Errorf("expected %s in serialized JSON: %s", want, s)
		}
	}

	var decoded spec.ContentParts
	if err := json.Unmarshal(b, &decoded); err != nil {
		t.Fatalf("unmarshal failed: %v", err)
	}
	if len(decoded) != len(orig) {
		t.Fatalf("len mismatch: got %d, want %d", len(decoded), len(orig))
	}
	for i := range orig {
		if decoded[i].PartType() != orig[i].PartType() {
			t.Errorf("part %d type: got %s, want %s", i, decoded[i].PartType(), orig[i].PartType())
		}
	}

	// Unknown part type returns error.
	var bad spec.ContentParts
	if err := json.Unmarshal([]byte(`[{"type":"mystery"}]`), &bad); err == nil {
		t.Fatal("expected error for unknown part type")
	}

	// Nil slice marshals to null.
	var nilParts spec.ContentParts
	nb, err := json.Marshal(nilParts)
	if err != nil || string(nb) != "null" {
		t.Fatalf("expected null for nil ContentParts, got %q, err=%v", string(nb), err)
	}
}

func TestStreamPartMarshalJSON(t *testing.T) {
	ts := time.Date(2026, 12, 6, 10, 0, 0, 0, time.UTC)
	cases := []struct {
		name string
		part spec.StreamPart
		want string
	}{
		{
			name: "stream-start",
			part: spec.StreamPart{Type: spec.StreamPartStreamStart},
			want: `{"type":"stream-start","warnings":[]}`,
		},
		{
			name: "response-metadata",
			part: spec.StreamPart{Type: spec.StreamPartResponseMetadata, Response: &spec.ResponseMetadata{ID: "resp_1", ModelID: "gpt-4o", Timestamp: ts}},
			want: `{"type":"response-metadata","id":"resp_1","timestamp":"2026-12-06T10:00:00Z","modelId":"gpt-4o"}`,
		},
		{
			name: "text-delta",
			part: spec.StreamPart{Type: spec.StreamPartTextDelta, ID: "t1", Delta: "hi"},
			want: `{"type":"text-delta","id":"t1","delta":"hi"}`,
		},
		{
			name: "tool-input-delta",
			part: spec.StreamPart{Type: spec.StreamPartToolInputDelta, ToolCallID: "c1", Delta: `{"a":1}`},
			want: `{"type":"tool-input-delta","id":"c1","delta":"{\"a\":1}"}`,
		},
		{
			name: "tool-call",
			part: spec.StreamPart{Type: spec.StreamPartToolCall, ToolCallID: "c1", ToolName: "sum", ToolInput: json.RawMessage(`{"x":1}`)},
			want: `{"type":"tool-call","toolCallId":"c1","toolName":"sum","input":"{\"x\":1}"}`,
		},
		{
			name: "tool-result",
			part: spec.StreamPart{
				Type:       spec.StreamPartToolResult,
				ToolCallID: "c1",
				ToolName:   "sum",
				ToolResult: &spec.ToolResultPart{ToolCallID: "c1", ToolName: "sum", Output: spec.ToolResultJSON(json.RawMessage(`{"y":2}`))},
			},
			want: `{"type":"tool-result","toolCallId":"c1","toolName":"sum","result":{"y":2}}`,
		},
		{
			name: "finish",
			part: spec.StreamPart{
				Type:         spec.StreamPartFinish,
				FinishReason: spec.FinishReasonStop,
				Usage:        &spec.Usage{InputTokens: 10, OutputTokens: 5, TotalTokens: 15},
			},
			want: `{"type":"finish","finishReason":"stop","usage":{"inputTokens":10,"outputTokens":5,"totalTokens":15}}`,
		},
		{
			name: "error",
			part: spec.StreamPart{Type: spec.StreamPartError, Err: errors.New("boom")},
			want: `{"type":"error","error":"boom"}`,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			b, err := json.Marshal(tc.part)
			if err != nil {
				t.Fatalf("marshal error: %v", err)
			}
			if string(b) != tc.want {
				t.Errorf("got  %s\nwant %s", string(b), tc.want)
			}
		})
	}
}

func TestHelpersAndUsage(t *testing.T) {
	u1 := spec.Usage{InputTokens: 10, OutputTokens: 5, CachedInputTokens: 2}
	u2 := spec.Usage{InputTokens: 20, OutputTokens: 15, ReasoningTokens: 7}
	sum := u1.Add(u2)
	if sum.InputTokens != 30 || sum.OutputTokens != 20 || sum.TotalTokens != 50 || sum.ReasoningTokens != 7 || sum.CachedInputTokens != 2 {
		t.Fatalf("unexpected usage sum: %+v", sum)
	}

	res := &spec.GenerateResult{
		Content: spec.ContentParts{
			spec.ReasoningPart{Text: "plan"},
			spec.Text("hello "),
			spec.Text("world"),
			spec.ToolCallPart{ToolCallID: "c1", ToolName: "fn"},
		},
	}
	if res.Text() != "hello world" {
		t.Errorf("Text() = %q", res.Text())
	}
	if res.Reasoning() != "plan" {
		t.Errorf("Reasoning() = %q", res.Reasoning())
	}
	if len(res.ToolCalls()) != 1 {
		t.Errorf("ToolCalls() = %d", len(res.ToolCalls()))
	}

	er := &spec.EmbedResult{Embeddings: [][]float64{{0.5, -0.25}}}
	f32 := er.Float32()
	if len(f32) != 1 || f32[0][0] != 0.5 || f32[0][1] != -0.25 {
		t.Fatalf("unexpected float32 embeddings: %v", f32)
	}

	docJSON := spec.RerankDocument{JSON: json.RawMessage(`{"title":"Go"}`)}
	if docJSON.String() != `{"title":"Go"}` {
		t.Errorf("RerankDocument.String() = %q", docJSON.String())
	}

	var opts spec.ProviderOptions
	opts.Set("openai", "reasoningEffort", "high")
	cp := opts.Clone()
	cp.Set("openai", "reasoningEffort", "low")
	if v, _ := opts.Get("openai", "reasoningEffort"); v != "high" {
		t.Fatalf("Clone mutated original: %v", v)
	}
	opts.Merge(spec.ProviderOptions{"anthropic": {"thinking": true}})
	if v, ok := opts.Get("anthropic", "thinking"); !ok || v != true {
		t.Fatalf("Merge failed: %v %v", v, ok)
	}

	var closes atomic.Int32
	sr := spec.NewStreamResult(nil, spec.RequestMetadata{}, spec.ResponseMetadata{}, func() error {
		closes.Add(1)
		return nil
	})
	_ = sr.Close()
	_ = sr.Close()
	if closes.Load() != 1 {
		t.Fatalf("expected idempotent Close once, got %d", closes.Load())
	}
}

func TestTypedErrors(t *testing.T) {
	base := &spec.APIError{
		Provider:   "openai",
		ModelID:    "gpt-4o",
		StatusCode: http.StatusTooManyRequests,
		Code:       "rate_limit_exceeded",
		Message:    "slow down",
		Retryable:  true,
		Err:        spec.ErrRateLimit,
	}
	rl := &spec.RateLimitError{APIError: base, RetryAfter: 5 * time.Second}
	if !errors.Is(rl, spec.ErrRateLimit) || !errors.Is(rl, spec.ErrAPI) {
		t.Fatalf("RateLimitError Is failed")
	}
	var gotRL *spec.RateLimitError
	var gotAPI *spec.APIError
	if !errors.As(rl, &gotRL) || !errors.As(rl, &gotAPI) {
		t.Fatalf("RateLimitError As failed")
	}
	if !strings.Contains(rl.Error(), "retry after 5s") {
		t.Errorf("unexpected error string: %s", rl.Error())
	}

	auth := &spec.AuthError{APIError: &spec.APIError{Provider: "anthropic", StatusCode: 401, Message: "bad key", Err: spec.ErrAuth}}
	if !errors.Is(auth, spec.ErrAuth) || !errors.Is(auth, spec.ErrAPI) {
		t.Fatal("AuthError Is failed")
	}

	ms := &spec.MissingSessionError{APIError: &spec.APIError{Provider: "opencodego", StatusCode: 400, Message: "Request is missing x-opencode-session", Err: spec.ErrMissingSession}, Header: "x-opencode-session"}
	if !errors.Is(ms, spec.ErrMissingSession) || !errors.Is(ms, spec.ErrInvalidRequest) || !errors.Is(ms, spec.ErrAPI) || errors.Unwrap(ms) == nil {
		t.Fatal("MissingSessionError Is/Unwrap failed")
	}
	var nilMS *spec.MissingSessionError
	if nilMS.Unwrap() != nil {
		t.Fatal("nil MissingSessionError Unwrap failed")
	}

	cl := &spec.ContextLengthError{APIError: &spec.APIError{Provider: "openai", StatusCode: 400, Message: "too long", Err: spec.ErrContextLength}}
	if !errors.Is(cl, spec.ErrContextLength) || !errors.Is(cl, spec.ErrAPI) {
		t.Fatal("ContextLengthError Is failed")
	}

	cf := &spec.ContentFilterError{APIError: &spec.APIError{Provider: "gemini", Message: "blocked", Err: spec.ErrContentFilter}, Category: "SAFETY"}
	if !errors.Is(cf, spec.ErrContentFilter) || !errors.Is(cf, spec.ErrAPI) {
		t.Fatal("ContentFilterError Is failed")
	}

	noObj := &spec.NoObjectGeneratedError{Message: "bad json", Cause: errors.New("eof")}
	if !errors.Is(noObj, spec.ErrNoObjectGenerated) {
		t.Fatal("NoObjectGeneratedError Is failed")
	}

	sv := &spec.SchemaValidationError{Path: "$.items", Message: "invalid"}
	if !errors.Is(sv, spec.ErrSchemaValidation) {
		t.Fatal("SchemaValidationError Is failed")
	}

	uf := &spec.UnsupportedFeatureError{Provider: "ollama", Feature: "pdf"}
	if !errors.Is(uf, spec.ErrUnsupportedFeature) {
		t.Fatal("UnsupportedFeatureError Is failed")
	}
	if !strings.Contains(uf.Error(), "pdf") {
		t.Errorf("unexpected error: %s", uf.Error())
	}
	ufMsg := &spec.UnsupportedFeatureError{Provider: "ollama", Feature: "pdf", Message: "not supported"}
	if !strings.Contains(ufMsg.Error(), "not supported") {
		t.Errorf("unexpected error: %s", ufMsg.Error())
	}

	// Exercise Error()/Unwrap() on all error types and nil receivers.
	_ = auth.Error()
	_ = cl.Error()
	_ = cf.Error()
	_ = (&spec.ContentFilterError{Reason: "policy"}).Error()
	_ = (&spec.ContentFilterError{Category: "SAFETY"}).Error()
	_ = (&spec.ContentFilterError{}).Error()
	_ = noObj.Error()
	_ = (&spec.NoObjectGeneratedError{Message: "empty"}).Error()
	_ = sv.Error()
	_ = (&spec.SchemaValidationError{Message: "bad"}).Error()
	_ = (&spec.APIError{Provider: "p", Code: "c", Message: "m"}).Error()
	_ = (&spec.APIError{Provider: "p", StatusCode: 500, Message: "m"}).Error()
	_ = (&spec.APIError{Message: "m"}).Error()
	_ = (&spec.APIError{Provider: "p"}).Unwrap()
	_ = errors.Unwrap(auth)
	_ = errors.Unwrap(cl)
	_ = errors.Unwrap(cf)
	_ = errors.Unwrap(noObj)
	_ = errors.Unwrap(sv)
	var nilAPI *spec.APIError
	var nilRL *spec.RateLimitError
	var nilAuth *spec.AuthError
	var nilCL *spec.ContextLengthError
	var nilCF *spec.ContentFilterError
	var nilNo *spec.NoObjectGeneratedError
	var nilSV *spec.SchemaValidationError
	var nilUF *spec.UnsupportedFeatureError
	if nilAPI.Error() != "<nil>" || nilRL.Error() != "<nil>" || nilCF.Error() != "<nil>" ||
		nilNo.Error() != "<nil>" || nilSV.Error() != "<nil>" || nilUF.Error() != "<nil>" {
		t.Fatal("nil error formatting failed")
	}
	if nilAPI.Unwrap() != nil || nilRL.Unwrap() != nil || nilAuth.Unwrap() != nil ||
		nilCL.Unwrap() != nil || nilCF.Unwrap() != nil || nilNo.Unwrap() != nil || nilSV.Unwrap() != nil {
		t.Fatal("nil error unwrap failed")
	}
}

func TestPointerPartsAndAllStreamPartJSON(t *testing.T) {
	// Pointer ContentPart variants + message constructors + ToolResultOutput.String()
	parts := spec.ContentParts{
		&spec.TextPart{Text: "a"},
		&spec.ImagePart{URL: "https://x/a.png", MediaType: "image/png"},
		&spec.FilePart{Data: []byte("pdf"), MediaType: "application/pdf"},
		&spec.ReasoningPart{Text: "r"},
		&spec.ToolCallPart{ToolCallID: "c1", ToolName: "fn", Input: json.RawMessage(`{}`)},
		&spec.ToolResultPart{ToolCallID: "c1", ToolName: "fn", Output: spec.ToolResultText("ok")},
		&spec.SourcePart{SourceType: "document", ID: "d1", Title: "doc"},
		nil,
	}
	b, err := json.Marshal(parts)
	if err != nil {
		t.Fatalf("marshal pointer parts failed: %v", err)
	}
	if len(b) == 0 {
		t.Fatal("empty marshal output")
	}

	_ = spec.SystemMessage("sys")
	_ = spec.UserMessage("u")
	_ = spec.UserParts(spec.Text("u"))
	_ = spec.AssistantMessage("a")
	_ = spec.AssistantParts(spec.Text("a"))
	_ = spec.ToolMessage(spec.ToolResultPart{ToolCallID: "1", Output: spec.ToolResultError("err")})
	_ = spec.FileBytes([]byte("x"), "text/plain", "a.txt")
	_ = spec.FileURL("https://x/a.txt", "text/plain", "a.txt")

	res := &spec.GenerateResult{Content: parts}
	if res.Text() != "a" || res.Reasoning() != "r" || len(res.ToolCalls()) != 1 {
		t.Fatalf("pointer helpers failed: text=%q reason=%q calls=%d", res.Text(), res.Reasoning(), len(res.ToolCalls()))
	}
	var nilRes *spec.GenerateResult
	if nilRes.Text() != "" || nilRes.Reasoning() != "" || nilRes.ToolCalls() != nil {
		t.Fatal("nil GenerateResult helpers failed")
	}

	// ToolResultOutput.String() cases
	if (spec.ToolResultOutput{Type: "content", Parts: spec.ContentParts{spec.Text("hi")}}).String() == "" {
		t.Error("content output String() empty")
	}
	if (spec.ToolResultOutput{JSON: json.RawMessage(`{"k":1}`)}).String() != `{"k":1}` {
		t.Error("fallback json String() failed")
	}
	if (spec.ToolResultOutput{}).String() != "" {
		t.Error("empty output String() should be empty")
	}

	// ProviderMetadata helpers
	pm := spec.ProviderMetadata{"openai": {"id": "1"}}
	if v, ok := pm.Get("openai", "id"); !ok || v != "1" {
		t.Fatalf("ProviderMetadata.Get failed: %v %v", v, ok)
	}
	if _, ok := (spec.ProviderMetadata(nil)).Get("openai", "id"); ok {
		t.Fatal("nil ProviderMetadata.Get should be false")
	}
	if _, ok := (spec.ProviderOptions(nil)).Get("openai", "x"); ok {
		t.Fatal("nil ProviderOptions.Get should be false")
	}
	if (spec.ProviderOptions(nil)).Clone() != nil {
		t.Fatal("nil ProviderOptions.Clone should be nil")
	}
	var nilER *spec.EmbedResult
	if nilER.Float32() != nil {
		t.Fatal("nil EmbedResult.Float32 should be nil")
	}
	if (spec.RerankDocument{Text: "hello"}).String() != "hello" || (spec.RerankDocument{}).String() != "" {
		t.Fatal("RerankDocument.String failed")
	}

	// Remaining StreamPart.MarshalJSON variants
	extraParts := []spec.StreamPart{
		{Type: spec.StreamPartTextStart, ID: "t1"},
		{Type: spec.StreamPartTextEnd, ID: "t1"},
		{Type: spec.StreamPartReasoningStart, ID: "r1"},
		{Type: spec.StreamPartReasoningDelta, ID: "r1", Delta: "x"},
		{Type: spec.StreamPartReasoningEnd, ID: "r1"},
		{Type: spec.StreamPartToolInputStart, ID: "c1", ToolName: "fn"},
		{Type: spec.StreamPartToolInputEnd, ID: "c1"},
		{Type: spec.StreamPartSource, Source: &spec.SourcePart{SourceType: "url", URL: "https://x"}},
		{Type: spec.StreamPartSource},
		{Type: spec.StreamPartFile, File: &spec.FilePart{MediaType: "image/png", URL: "https://x/a.png"}},
		{Type: spec.StreamPartFile},
		{Type: spec.StreamPartRaw, RawValue: json.RawMessage(`{"raw":1}`)},
		{Type: spec.StreamPartStepStart, StepIndex: 1},
	}
	for _, p := range extraParts {
		if _, err := json.Marshal(p); err != nil {
			t.Errorf("marshal %s failed: %v", p.Type, err)
		}
	}
}
