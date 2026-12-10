package openaiwire_test

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/signalridge/aisdk-go/internal/httpx"
	"github.com/signalridge/aisdk-go/internal/openaiwire"
	"github.com/signalridge/aisdk-go/spec"
)

type rtFunc func(*http.Request) (*http.Response, error)

func (f rtFunc) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

func TestChatWireEncodingDecodingAndStreaming(t *testing.T) {
	var capturedBody string
	rt := rtFunc(func(r *http.Request) (*http.Response, error) {
		b, _ := io.ReadAll(r.Body)
		capturedBody = string(b)
		if strings.Contains(capturedBody, `"stream":true`) {
			sseBody := "data: {\"id\":\"s1\",\"created\":1700000000,\"model\":\"deepseek-r1\",\"choices\":[{\"index\":0,\"delta\":{\"reasoning_content\":\"step1\"},\"finish_reason\":null}]}\n\n" +
				"data: {\"id\":\"s1\",\"created\":1700000000,\"model\":\"deepseek-r1\",\"choices\":[{\"index\":0,\"delta\":{\"content\":\"ans\"},\"finish_reason\":\"length\"}]}\n\n" +
				"data: {\"id\":\"s1\",\"choices\":[],\"usage\":{\"prompt_tokens\":10,\"completion_tokens\":5,\"prompt_cache_hit_tokens\":3,\"completion_tokens_details\":{\"reasoning_tokens\":2}}}\n\n" +
				"data: [DONE]\n\n"
			return &http.Response{
				StatusCode: 200,
				Header:     http.Header{"Content-Type": {"text/event-stream"}},
				Body:       io.NopCloser(strings.NewReader(sseBody)),
			}, nil
		}
		respJSON := `{"id":"c1","created":1700000000,"model":"gpt-4o","choices":[{"index":0,"finish_reason":"content_filter","message":{"role":"assistant","reasoning_content":"hmm","content":"hi","tool_calls":[{"id":"tc1","type":"function","function":{"name":"f","arguments":"{\"x\":1}"}}]}}],"usage":{"prompt_tokens":10,"completion_tokens":5,"prompt_cache_hit_tokens":4}}`
		return &http.Response{
			StatusCode: 200,
			Header:     http.Header{"Content-Type": {"application/json"}},
			Body:       io.NopCloser(strings.NewReader(respJSON)),
		}, nil
	})

	client := httpx.NewClient(httpx.Config{HTTPClient: &http.Client{Transport: rt}, BaseURL: "https://api.example.com/v1"})
	strict := true
	maxTok := 100
	temp := 0.5
	topP := 0.9
	topK := 20
	pp := 0.1
	fp := 0.2
	seed := int64(9)

	m := openaiwire.NewChatModel(openaiwire.ChatConfig{
		ProviderName:       "test.chat",
		ProviderNamespace:  "test",
		ModelID:            "m1",
		Client:             client,
		IncludeStreamUsage: true,
		Capabilities: spec.ModelCapabilities{
			NativeJSONSchema: true,
			JSONObjectMode:   true,
			ToolCalling:      true,
			ForcedToolChoice: true,
			Vision:           true,
			PDF:              true,
			Reasoning:        true,
		},
		AuthHeaders: func(context.Context) (map[string]string, error) {
			return map[string]string{"Authorization": "Bearer k"}, nil
		},
	})

	callOpts := spec.CallOptions{
		Prompt: []spec.Message{
			spec.SystemMessage("sys"),
			spec.UserParts(
				spec.Text("hi"),
				spec.ImageBytes([]byte{1, 2}, "image/png"),
				spec.PDFBytes([]byte("%PDF"), "p.pdf"),
			),
			spec.AssistantParts(
				spec.Text("calling"),
				spec.ToolCallPart{ToolCallID: "tc0", ToolName: "f", Input: json.RawMessage(`{"a":1}`)},
			),
			spec.ToolMessage(spec.ToolResultPart{ToolCallID: "tc0", ToolName: "f", Output: spec.ToolResultText("done")}),
		},
		MaxOutputTokens:  &maxTok,
		Temperature:      &temp,
		TopP:             &topP,
		TopK:             &topK,
		PresencePenalty:  &pp,
		FrequencyPenalty: &fp,
		StopSequences:    []string{"STOP"},
		Seed:             &seed,
		Tools: []spec.ToolDefinition{{
			Name:        "f",
			Description: "fn",
			InputSchema: json.RawMessage(`{"type":"object","properties":{"a":{"type":"integer"}}}`),
			Strict:      &strict,
		}},
		ToolChoice: &spec.ToolChoice{Type: spec.ToolChoiceTool, ToolName: "f"},
		ResponseFormat: &spec.ResponseFormat{
			Type:        spec.ResponseFormatJSON,
			Name:        "out",
			Description: "desc",
			Schema:      json.RawMessage(`{"type":"object","properties":{"ok":{"type":"boolean"}}}`),
			Strict:      &strict,
		},
		ProviderOptions: spec.ProviderOptions{
			"test": {
				"reasoningEffort":   "high",
				"store":             false,
				"user":              "u",
				"parallelToolCalls": true,
				"enableThinking":    true,
				"extraBody":         map[string]any{"custom_key": 1},
			},
		},
		IncludeRawChunks: true,
	}

	res, err := m.DoGenerate(context.Background(), callOpts)
	if err != nil {
		t.Fatalf("DoGenerate failed: %v", err)
	}
	if res.FinishReason != spec.FinishReasonContentFilter || res.Reasoning() != "hmm" || res.Text() != "hi" || len(res.ToolCalls()) != 1 || res.Usage.CachedInputTokens != 4 {
		t.Fatalf("unexpected generate result: %+v", res)
	}
	for _, want := range []string{`"json_schema"`, `"custom_key":1`, `"reasoning_effort":"high"`, `"file_data"`} {
		if !strings.Contains(capturedBody, want) {
			t.Errorf("missing %s in request: %s", want, capturedBody)
		}
	}

	// Stream with reasoning_content + text + usage
	sr, err := m.DoStream(context.Background(), callOpts)
	if err != nil {
		t.Fatalf("DoStream failed: %v", err)
	}
	defer sr.Close()
	var gotReason, gotText string
	var gotFinish spec.FinishReason
	for part, sErr := range sr.Stream {
		if sErr != nil {
			t.Fatalf("stream error: %v", sErr)
		}
		switch part.Type {
		case spec.StreamPartReasoningDelta:
			gotReason += part.Delta
		case spec.StreamPartTextDelta:
			gotText += part.Delta
		case spec.StreamPartFinish:
			gotFinish = part.FinishReason
		}
	}
	if gotReason != "step1" || gotText != "ans" || gotFinish != spec.FinishReasonLength {
		t.Fatalf("unexpected stream output: reason=%q text=%q finish=%s", gotReason, gotText, gotFinish)
	}

	// PDF rejected when Capabilities.PDF is false.
	noPDF := openaiwire.NewChatModel(openaiwire.ChatConfig{
		ProviderName: "nopdf",
		ModelID:      "m",
		Client:       client,
		Capabilities: spec.ModelCapabilities{PDF: false},
	})
	_, err = noPDF.DoGenerate(context.Background(), spec.CallOptions{
		Prompt: []spec.Message{spec.UserParts(spec.PDFBytes([]byte("%PDF"), "a.pdf"))},
	})
	if !errors.Is(err, spec.ErrUnsupportedFeature) {
		t.Fatalf("expected ErrUnsupportedFeature for PDF, got %v", err)
	}

	// Tool-call streaming deltas + json_object mode + tool_choice variants
	rtTC := rtFunc(func(r *http.Request) (*http.Response, error) {
		sse := "data: {\"id\":\"s2\",\"model\":\"m\",\"choices\":[{\"index\":0,\"delta\":{\"tool_calls\":[{\"index\":0,\"id\":\"c1\",\"type\":\"function\",\"function\":{\"name\":\"add\",\"arguments\":\"{\\\"x\\\":\"}}]},\"finish_reason\":null}]}\n\n" +
			"data: {\"id\":\"s2\",\"model\":\"m\",\"choices\":[{\"index\":0,\"delta\":{\"tool_calls\":[{\"index\":0,\"function\":{\"arguments\":\"2}\"}}]},\"finish_reason\":\"tool_calls\"}]}\n\n" +
			"data: [DONE]\n\n"
		return &http.Response{StatusCode: 200, Header: http.Header{}, Body: io.NopCloser(strings.NewReader(sse))}, nil
	})
	tcClient := httpx.NewClient(httpx.Config{HTTPClient: &http.Client{Transport: rtTC}, BaseURL: "https://x"})
	tcModel := openaiwire.NewChatModel(openaiwire.ChatConfig{
		ProviderName: "p",
		ModelID:      "m",
		Client:       tcClient,
		Capabilities: spec.ModelCapabilities{JSONObjectMode: true},
	})
	for _, tc := range []spec.ToolChoiceType{spec.ToolChoiceAuto, spec.ToolChoiceNone, spec.ToolChoiceRequired} {
		sr2, err := tcModel.DoStream(context.Background(), spec.CallOptions{
			Prompt:         []spec.Message{spec.UserMessage("hi")},
			ToolChoice:     &spec.ToolChoice{Type: tc},
			ResponseFormat: &spec.ResponseFormat{Type: spec.ResponseFormatJSON},
		})
		if err != nil {
			t.Fatalf("DoStream(%s): %v", tc, err)
		}
		var sawToolCall bool
		for part, sErr := range sr2.Stream {
			if sErr != nil {
				t.Fatalf("stream err: %v", sErr)
			}
			if part.Type == spec.StreamPartToolCall && part.ToolName == "add" && string(part.ToolInput) == `{"x":2}` {
				sawToolCall = true
			}
		}
		if !sawToolCall {
			t.Fatalf("did not emit assembled tool call for %s", tc)
		}
	}

	// In-band HTTP 200 SSE error, refusal, and block-ordering regression tests:
	// 1. Mid-stream HTTP 200 SSE {"error":...} returns typed RateLimitError (not nil).
	rtSSEErr := rtFunc(func(r *http.Request) (*http.Response, error) {
		sse := "data: {\"error\":{\"message\":\"rate limited\",\"type\":\"rate_limit_error\"}}\n\n"
		return &http.Response{StatusCode: 200, Header: http.Header{}, Body: io.NopCloser(strings.NewReader(sse))}, nil
	})
	mErr := openaiwire.NewChatModel(openaiwire.ChatConfig{
		ProviderName: "openrouter",
		ModelID:      "m",
		Client:       httpx.NewClient(httpx.Config{HTTPClient: &http.Client{Transport: rtSSEErr}, BaseURL: "https://x"}),
	})
	srErr, err := mErr.DoStream(context.Background(), spec.CallOptions{Prompt: []spec.Message{spec.UserMessage("hi")}})
	if err != nil {
		t.Fatalf("DoStream init: %v", err)
	}
	var gotSSEErr error
	for _, sErr := range srErr.Stream {
		if sErr != nil {
			gotSSEErr = sErr
		}
	}
	if !errors.Is(gotSSEErr, spec.ErrRateLimit) {
		t.Fatalf("expected ErrRateLimit from in-band SSE error, got %v", gotSSEErr)
	}

	// 2. Refusal in DoGenerate returns ContentFilterError.
	rtRefusal := rtFunc(func(r *http.Request) (*http.Response, error) {
		return &http.Response{
			StatusCode: 200,
			Header:     http.Header{"Content-Type": {"application/json"}},
			Body:       io.NopCloser(strings.NewReader(`{"id":"c1","choices":[{"index":0,"finish_reason":"stop","message":{"role":"assistant","refusal":"Cannot comply"}}]}`)),
		}, nil
	})
	mRef := openaiwire.NewChatModel(openaiwire.ChatConfig{
		ProviderName: "openai.chat",
		ModelID:      "gpt-4o",
		Client:       httpx.NewClient(httpx.Config{HTTPClient: &http.Client{Transport: rtRefusal}, BaseURL: "https://x"}),
	})
	if _, err := mRef.DoGenerate(context.Background(), spec.CallOptions{Prompt: []spec.Message{spec.UserMessage("hi")}}); !errors.Is(err, spec.ErrContentFilter) {
		t.Fatalf("expected ErrContentFilter on refusal, got %v", err)
	}

	// 3. Stream closes reasoning/text blocks before tool-input-start and adopts late real tool ID.
	rtOrder := rtFunc(func(r *http.Request) (*http.Response, error) {
		sse := "data: {\"id\":\"s3\",\"choices\":[{\"index\":0,\"delta\":{\"reasoning_content\":\"think\"},\"finish_reason\":null}]}\n\n" +
			"data: {\"id\":\"s3\",\"choices\":[{\"index\":0,\"delta\":{\"content\":\"calling\"},\"finish_reason\":null}]}\n\n" +
			"data: {\"id\":\"s3\",\"choices\":[{\"index\":0,\"delta\":{\"tool_calls\":[{\"index\":0,\"type\":\"function\",\"function\":{\"name\":\"fn\",\"arguments\":\"{\\\"k\\\":\"}}]},\"finish_reason\":null}]}\n\n" +
			"data: {\"id\":\"s3\",\"choices\":[{\"index\":0,\"delta\":{\"tool_calls\":[{\"index\":0,\"id\":\"real_call_id\",\"function\":{\"arguments\":\"1}\"}}]},\"finish_reason\":\"tool_calls\"}]}\n\n" +
			"data: [DONE]\n\n"
		return &http.Response{StatusCode: 200, Header: http.Header{}, Body: io.NopCloser(strings.NewReader(sse))}, nil
	})
	mOrd := openaiwire.NewChatModel(openaiwire.ChatConfig{
		ProviderName: "deepseek",
		ModelID:      "r1",
		Client:       httpx.NewClient(httpx.Config{HTTPClient: &http.Client{Transport: rtOrder}, BaseURL: "https://x"}),
	})
	srOrd, err := mOrd.DoStream(context.Background(), spec.CallOptions{Prompt: []spec.Message{spec.UserMessage("hi")}})
	if err != nil {
		t.Fatalf("DoStream order: %v", err)
	}
	var types []spec.StreamPartType
	var finalToolID string
	for p, sErr := range srOrd.Stream {
		if sErr != nil {
			t.Fatalf("stream order err: %v", sErr)
		}
		types = append(types, p.Type)
		if p.Type == spec.StreamPartToolCall {
			finalToolID = p.ToolCallID
		}
	}
	textEndIdx, toolStartIdx := -1, -1
	for i, pt := range types {
		if pt == spec.StreamPartTextEnd {
			textEndIdx = i
		}
		if pt == spec.StreamPartToolInputStart && toolStartIdx < 0 {
			toolStartIdx = i
		}
	}
	if textEndIdx < 0 || toolStartIdx < 0 || textEndIdx > toolStartIdx {
		t.Fatalf("expected text-end before tool-input-start, got %v", types)
	}
	if finalToolID != "real_call_id" {
		t.Fatalf("expected late real tool call ID real_call_id, got %q", finalToolID)
	}

	// 4. Streaming refusal delta yields ContentFilterError.
	rtStreamRef := rtFunc(func(r *http.Request) (*http.Response, error) {
		sse := "data: {\"id\":\"s4\",\"choices\":[{\"index\":0,\"delta\":{\"refusal\":\"Policy violation\"},\"finish_reason\":null}]}\n\n" +
			"data: {\"id\":\"s4\",\"choices\":[{\"index\":0,\"delta\":{},\"finish_reason\":\"stop\"}]}\n\n" +
			"data: [DONE]\n\n"
		return &http.Response{StatusCode: 200, Header: http.Header{}, Body: io.NopCloser(strings.NewReader(sse))}, nil
	})
	mStreamRef := openaiwire.NewChatModel(openaiwire.ChatConfig{
		ProviderName: "openai.chat",
		ModelID:      "gpt-4o",
		Client:       httpx.NewClient(httpx.Config{HTTPClient: &http.Client{Transport: rtStreamRef}, BaseURL: "https://x"}),
	})
	srRef, err := mStreamRef.DoStream(context.Background(), spec.CallOptions{Prompt: []spec.Message{spec.UserMessage("hi")}})
	if err != nil {
		t.Fatalf("DoStream refusal: %v", err)
	}
	var gotRefErr error
	for _, sErr := range srRef.Stream {
		if sErr != nil {
			gotRefErr = sErr
		}
	}
	if !errors.Is(gotRefErr, spec.ErrContentFilter) {
		t.Fatalf("expected ErrContentFilter on streaming refusal, got %v", gotRefErr)
	}

	// 5. HTTP 200 in-band error body in DoGenerate returns typed error.
	rtGenErr := rtFunc(func(r *http.Request) (*http.Response, error) {
		return &http.Response{
			StatusCode: 200,
			Header:     http.Header{"Content-Type": {"application/json"}},
			Body:       io.NopCloser(strings.NewReader(`{"error":{"message":"invalid key","type":"authentication_error","code":"invalid_api_key"}}`)),
		}, nil
	})
	mGenErr := openaiwire.NewChatModel(openaiwire.ChatConfig{
		ProviderName: "openai.chat",
		ModelID:      "gpt-4o",
		Client:       httpx.NewClient(httpx.Config{HTTPClient: &http.Client{Transport: rtGenErr}, BaseURL: "https://x"}),
	})
	if _, err := mGenErr.DoGenerate(context.Background(), spec.CallOptions{Prompt: []spec.Message{spec.UserMessage("hi")}}); !errors.Is(err, spec.ErrAuth) {
		t.Fatalf("expected ErrAuth on HTTP 200 in-band error, got %v", err)
	}
}

func TestChatStreamSilentTruncationAndNonSSE200(t *testing.T) {
	// 1. Clean EOF without finish_reason or [DONE] -> *spec.InvalidResponseError.
	rtTrunc := rtFunc(func(r *http.Request) (*http.Response, error) {
		sse := "data: {\"id\":\"s1\",\"choices\":[{\"index\":0,\"delta\":{\"content\":\"hel\"},\"finish_reason\":null}]}\n\n"
		return &http.Response{
			StatusCode: 200,
			Header:     http.Header{"Content-Type": {"text/event-stream"}},
			Body:       io.NopCloser(strings.NewReader(sse)),
		}, nil
	})
	mTrunc := openaiwire.NewChatModel(openaiwire.ChatConfig{
		ProviderName: "openai.chat",
		ModelID:      "gpt-4o",
		Client:       httpx.NewClient(httpx.Config{HTTPClient: &http.Client{Transport: rtTrunc}, BaseURL: "https://x"}),
	})
	sr, err := mTrunc.DoStream(context.Background(), spec.CallOptions{Prompt: []spec.Message{spec.UserMessage("hi")}})
	if err != nil {
		t.Fatalf("DoStream init: %v", err)
	}
	var gotErr error
	for _, sErr := range sr.Stream {
		if sErr != nil {
			gotErr = sErr
		}
	}
	var invErr *spec.InvalidResponseError
	if !errors.Is(gotErr, spec.ErrInvalidResponse) || !errors.As(gotErr, &invErr) {
		t.Fatalf("expected InvalidResponseError on silent EOF truncation, got %T: %v", gotErr, gotErr)
	}

	// 2. Non-SSE HTTP 200 body (e.g. held-open text/html error page) -> prompt *spec.InvalidResponseError & closed body.
	pr, pw := io.Pipe()
	defer pw.Close()
	rtHTML := rtFunc(func(r *http.Request) (*http.Response, error) {
		return &http.Response{
			StatusCode: 200,
			Header:     http.Header{"Content-Type": {"text/html; charset=utf-8"}},
			Body:       pr,
		}, nil
	})
	mHTML := openaiwire.NewChatModel(openaiwire.ChatConfig{
		ProviderName: "openai.chat",
		ModelID:      "gpt-4o",
		Client:       httpx.NewClient(httpx.Config{HTTPClient: &http.Client{Transport: rtHTML}, BaseURL: "https://x"}),
	})
	done := make(chan error, 1)
	go func() {
		_, dErr := mHTML.DoStream(context.Background(), spec.CallOptions{Prompt: []spec.Message{spec.UserMessage("hi")}})
		done <- dErr
	}()
	select {
	case err = <-done:
		if !errors.Is(err, spec.ErrInvalidResponse) || !errors.As(err, &invErr) {
			t.Fatalf("expected InvalidResponseError on held-open text/html 200 body, got %T: %v", err, err)
		}
		if _, wErr := pw.Write([]byte("x")); !errors.Is(wErr, io.ErrClosedPipe) {
			t.Fatalf("expected response body to be closed immediately, write err=%v", wErr)
		}
	case <-time.After(200 * time.Millisecond):
		t.Fatal("DoStream blocked on held-open text/html response body")
	}

	// 3. Valid SSE labelled application/json, text/plain, application/octet-stream, or missing Content-Type works.
	for _, ct := range []string{"application/json", "text/plain", "application/octet-stream", ""} {
		rtGeneric := rtFunc(func(r *http.Request) (*http.Response, error) {
			h := http.Header{}
			if ct != "" {
				h.Set("Content-Type", ct)
			}
			sse := "retry: 500\n\ndata: {\"id\":\"s1\",\"choices\":[{\"index\":0,\"delta\":{\"content\":\"ok\"},\"finish_reason\":\"stop\"}]}\n\ndata: [DONE]\n\n"
			return &http.Response{StatusCode: 200, Header: h, Body: io.NopCloser(strings.NewReader(sse))}, nil
		})
		mGen := openaiwire.NewChatModel(openaiwire.ChatConfig{
			ProviderName: "openai.chat",
			ModelID:      "gpt-4o",
			Client:       httpx.NewClient(httpx.Config{HTTPClient: &http.Client{Transport: rtGeneric}, BaseURL: "https://x"}),
		})
		srGen, err := mGen.DoStream(context.Background(), spec.CallOptions{Prompt: []spec.Message{spec.UserMessage("hi")}})
		if err != nil {
			t.Fatalf("ct=%q DoStream init failed: %v", ct, err)
		}
		var text strings.Builder
		for part, sErr := range srGen.Stream {
			if sErr != nil {
				t.Fatalf("ct=%q stream failed: %v", ct, sErr)
			}
			if part.Type == spec.StreamPartTextDelta {
				text.WriteString(part.Delta)
			}
		}
		if text.String() != "ok" {
			t.Fatalf("ct=%q got %q, want ok", ct, text.String())
		}
	}

	// 4. Non-SSE body labelled text/plain fails with *spec.InvalidResponseError when consumed.
	rtPlainHTML := rtFunc(func(r *http.Request) (*http.Response, error) {
		return &http.Response{
			StatusCode: 200,
			Header:     http.Header{"Content-Type": {"text/plain"}},
			Body:       io.NopCloser(strings.NewReader("<html><body>Gateway Error</body></html>\n")),
		}, nil
	})
	mPlainHTML := openaiwire.NewChatModel(openaiwire.ChatConfig{
		ProviderName: "openai.chat",
		ModelID:      "gpt-4o",
		Client:       httpx.NewClient(httpx.Config{HTTPClient: &http.Client{Transport: rtPlainHTML}, BaseURL: "https://x"}),
	})
	srPlain, err := mPlainHTML.DoStream(context.Background(), spec.CallOptions{Prompt: []spec.Message{spec.UserMessage("hi")}})
	if err != nil {
		t.Fatalf("DoStream init: %v", err)
	}
	var plainErr error
	for _, sErr := range srPlain.Stream {
		if sErr != nil {
			plainErr = sErr
		}
	}
	if !errors.Is(plainErr, spec.ErrInvalidResponse) {
		t.Fatalf("expected ErrInvalidResponse on non-SSE text/plain body, got %v", plainErr)
	}
}

func TestEmbedWire(t *testing.T) {
	rt := rtFunc(func(r *http.Request) (*http.Response, error) {
		return &http.Response{
			StatusCode: 200,
			Header:     http.Header{"Content-Type": {"application/json"}},
			Body:       io.NopCloser(strings.NewReader(`{"model":"e1","data":[{"index":0,"embedding":[1,2]}],"usage":{"total_tokens":3}}`)),
		}, nil
	})
	client := httpx.NewClient(httpx.Config{HTTPClient: &http.Client{Transport: rt}, BaseURL: "https://api.example.com/v1"})
	em := openaiwire.NewEmbeddingModel(openaiwire.EmbedConfig{
		ProviderName:          "test.embed",
		ModelID:               "e1",
		Client:                client,
		SupportsParallelCalls: true,
		AuthHeaders: func(context.Context) (map[string]string, error) {
			return map[string]string{"Authorization": "Bearer k"}, nil
		},
	})
	dims := 2
	res, err := em.DoEmbed(context.Background(), spec.EmbedOptions{Values: []string{"hi"}, Dimensions: &dims})
	if err != nil || len(res.Embeddings) != 1 || res.Usage.Tokens != 3 || em.SpecVersion() != spec.SpecVersionV4 || em.MaxEmbeddingsPerCall() != 2048 || !em.SupportsParallelCalls() {
		t.Fatalf("unexpected embed result: %+v err=%v", res, err)
	}
}

func TestChatStreamToolCallIDStableWhenIDArrivesLate(t *testing.T) {
	rt := rtFunc(func(r *http.Request) (*http.Response, error) {
		sse := "data: {\"id\":\"s1\",\"choices\":[{\"index\":0,\"delta\":{\"tool_calls\":[{\"index\":0,\"function\":{\"name\":\"get_weather\",\"arguments\":\"{\\\"c\"}}]}}]}\n\n" +
			"data: {\"id\":\"s1\",\"choices\":[{\"index\":0,\"delta\":{\"tool_calls\":[{\"index\":0,\"id\":\"call_real\",\"function\":{\"arguments\":\"ity\\\":\\\"x\\\"}\"}}]}}]}\n\n" +
			"data: {\"id\":\"s1\",\"choices\":[{\"index\":0,\"delta\":{},\"finish_reason\":\"tool_calls\"}]}\n\ndata: [DONE]\n\n"
		return &http.Response{StatusCode: 200, Header: http.Header{"Content-Type": {"text/event-stream"}}, Body: io.NopCloser(strings.NewReader(sse))}, nil
	})
	m := openaiwire.NewChatModel(openaiwire.ChatConfig{
		ProviderName: "openai.chat",
		ModelID:      "gpt-4o",
		Client:       httpx.NewClient(httpx.Config{HTTPClient: &http.Client{Transport: rt}, BaseURL: "https://x"}),
	})
	sr, err := m.DoStream(context.Background(), spec.CallOptions{Prompt: []spec.Message{spec.UserMessage("hi")}})
	if err != nil {
		t.Fatal(err)
	}
	ids := map[string]bool{}
	var final string
	for p, sErr := range sr.Stream {
		if sErr != nil {
			t.Fatal(sErr)
		}
		switch p.Type {
		case spec.StreamPartToolInputStart, spec.StreamPartToolInputDelta, spec.StreamPartToolInputEnd, spec.StreamPartToolCall:
			ids[p.ToolCallID] = true
			if p.Type == spec.StreamPartToolCall {
				final = string(p.ToolInput)
			}
		}
	}
	if len(ids) != 1 {
		t.Fatalf("tool call id changed mid-stream: %v", ids)
	}
	if final != `{"city":"x"}` {
		t.Fatalf("final input = %q", final)
	}
}
