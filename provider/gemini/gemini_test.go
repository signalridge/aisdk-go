package gemini_test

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
	"github.com/signalridge/aisdk-go/provider/gemini"
	"github.com/signalridge/aisdk-go/spec"
)

func cassettePath(name string) string {
	return filepath.Join("..", "..", "testdata", "cassettes", "gemini", name)
}

func TestGeminiGenerateThinkingSchemaAndMultimodalVCR(t *testing.T) {
	rec, err := vcr.New(cassettePath("generate_thinking_schema.json"), vcr.ModeReplay)
	if err != nil {
		t.Fatalf("vcr load: %v", err)
	}
	p := gemini.New(
		gemini.WithAPIKey("test-key"),
		gemini.WithHeaders(map[string]string{"X-Test": "1"}),
		gemini.WithHTTPClient(rec.Client()),
	)
	m, err := p.LanguageModel("gemini-2.5-flash")
	if err != nil {
		t.Fatalf("LanguageModel: %v", err)
	}
	if m.SpecVersion() != spec.SpecVersionV4 || p.ProviderID() != "gemini" {
		t.Fatalf("unexpected spec/provider: %s %s", m.SpecVersion(), p.ProviderID())
	}

	type DocInfo struct {
		Title string  `json:"title"`
		Pages int     `json:"pages"`
		Note  *string `json:"note,omitempty"`
	}
	budget := 1024
	incThoughts := true
	res, err := aisdk.GenerateObject[DocInfo](context.Background(), m,
		aisdk.WithObjectSystem("Extract doc info."),
		aisdk.WithObjectMessages(
			spec.UserParts(
				spec.Text("Inspect"),
				spec.ImageBytes([]byte{1, 2}, "image/png"),
				spec.PDFBytes([]byte("%PDF-1.4"), "p.pdf"),
			),
			spec.AssistantParts(
				spec.ReasoningPart{Text: "prev", Signature: "s0"},
				spec.ToolCallPart{ToolCallID: "c0", ToolName: "meta", Input: json.RawMessage(`{"k":1}`)},
			),
			spec.ToolMessage(spec.ToolResultPart{ToolCallID: "c0", ToolName: "meta", Output: spec.ToolResultJSON(json.RawMessage(`{"ok":true}`))}),
		),
		aisdk.WithObjectMaxOutputTokens(256),
		aisdk.WithObjectTemperature(0.1),
		aisdk.WithObjectProviderOptions(gemini.WithProviderOptions(gemini.CallOptions{
			ThinkingConfig: &gemini.ThinkingConfig{ThinkingBudget: &budget, IncludeThoughts: &incThoughts},
			SafetySettings: []gemini.SafetySetting{{Category: "HARM_CATEGORY_HATE_SPEECH", Threshold: "BLOCK_MEDIUM_AND_ABOVE"}},
		})),
	)
	if err != nil {
		t.Fatalf("GenerateObject failed: %v", err)
	}
	if res.ModeUsed != aisdk.OutputModeNativeSchema || res.Object.Title != "Paper" || res.Object.Pages != 8 {
		t.Fatalf("unexpected result: %+v", res)
	}
	if res.Usage.ReasoningTokens != 25 || res.Usage.CachedInputTokens != 40 || res.Usage.TotalTokens != 160 {
		t.Errorf("unexpected usage: %+v", res.Usage)
	}
}

func TestGeminiStreamThinkingAndToolsVCR(t *testing.T) {
	rec, err := vcr.New(cassettePath("stream_thinking_tools.json"), vcr.ModeReplay, vcr.WithChunkSize(13))
	if err != nil {
		t.Fatalf("vcr load: %v", err)
	}
	p := gemini.New(
		gemini.WithTokenSource(func(context.Context) (string, error) { return "k", nil }),
		gemini.WithHTTPClient(rec.Client()),
	)
	st, err := aisdk.StreamText(context.Background(), p.Chat("gemini-2.5-flash"),
		aisdk.WithPrompt("search go"),
		aisdk.WithIncludeRawChunks(true),
	)
	if err != nil {
		t.Fatalf("StreamText: %v", err)
	}
	res, err := st.Result()
	if err != nil {
		t.Fatalf("Result: %v", err)
	}
	if res.Reasoning != "Checking tool" || res.Text != "Calling..." || len(res.ToolCalls) != 1 || res.ToolCalls[0].ToolName != "search" || res.FinishReason != spec.FinishReasonToolCalls {
		t.Fatalf("unexpected stream result: %+v", res)
	}
	if res.Usage.ReasoningTokens != 5 || res.Usage.TotalTokens != 35 {
		t.Errorf("unexpected usage: %+v", res.Usage)
	}
	if rec.BodiesOpened() != 1 || rec.BodiesClosed() != 1 {
		t.Errorf("body not closed")
	}
}

func TestGeminiEmbeddingsVCR(t *testing.T) {
	rec, err := vcr.New(cassettePath("embeddings.json"), vcr.ModeReplay)
	if err != nil {
		t.Fatalf("vcr load: %v", err)
	}
	p := gemini.New(gemini.WithAPIKey("k"), gemini.WithHTTPClient(rec.Client()))
	em, err := p.EmbeddingModel("text-embedding-004")
	if err != nil {
		t.Fatalf("EmbeddingModel: %v", err)
	}
	r1, err := aisdk.Embed(context.Background(), em, "hello", aisdk.WithEmbedDimensions(3), aisdk.WithEmbedTaskType("RETRIEVAL_QUERY"))
	if err != nil || len(r1.Embedding) != 3 {
		t.Fatalf("Embed single failed: %+v err=%v", r1, err)
	}
	r2, err := aisdk.EmbedMany(context.Background(), em, []string{"a", "b"}, aisdk.WithEmbedDimensions(2), aisdk.WithEmbedTaskType("RETRIEVAL_DOCUMENT"))
	if err != nil || len(r2.Embeddings) != 2 || r2.Embeddings[1][1] != 0.7 {
		t.Fatalf("EmbedMany batch failed: %+v err=%v", r2, err)
	}
}

type rtFunc func(*http.Request) (*http.Response, error)

func (f rtFunc) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

func TestGeminiSafetyBlocksLegacySchemaAndModalities(t *testing.T) {
	// Prompt block -> ContentFilterError
	rtBlock := rtFunc(func(r *http.Request) (*http.Response, error) {
		return &http.Response{
			StatusCode: 200,
			Header:     http.Header{"Content-Type": {"application/json"}},
			Body:       io.NopCloser(strings.NewReader(`{"promptFeedback":{"blockReason":"SAFETY"}}`)),
		}, nil
	})
	pb := gemini.New(gemini.WithAPIKey("k"), gemini.WithHTTPClient(&http.Client{Transport: rtBlock}))
	var cfErr *spec.ContentFilterError
	_, err := aisdk.GenerateText(context.Background(), pb.Chat("gemini-2.5-flash"), aisdk.WithPrompt("bad"))
	if !errors.Is(err, spec.ErrContentFilter) || !errors.As(err, &cfErr) || cfErr.Category != "SAFETY" {
		t.Fatalf("expected ContentFilterError(SAFETY), got %v", err)
	}

	// Candidate SAFETY finish with empty content -> ContentFilterError (both generate & stream)
	rtCandBlock := rtFunc(func(r *http.Request) (*http.Response, error) {
		if strings.Contains(r.URL.Path, "streamGenerateContent") {
			return &http.Response{
				StatusCode: 200,
				Header:     http.Header{"Content-Type": {"text/event-stream"}},
				Body:       io.NopCloser(strings.NewReader("data: {\"candidates\":[{\"finishReason\":\"PROHIBITED_CONTENT\"}]}\n\n")),
			}, nil
		}
		return &http.Response{
			StatusCode: 200,
			Header:     http.Header{"Content-Type": {"application/json"}},
			Body:       io.NopCloser(strings.NewReader(`{"candidates":[{"finishReason":"SAFETY"}]}`)),
		}, nil
	})
	pcb := gemini.New(
		gemini.WithAPIKey("k"),
		gemini.WithBaseURL("https://gemini.test/v1beta"),
		gemini.WithUseLegacyResponseSchema(true),
		gemini.WithRequestHook(func(context.Context, *http.Request) error { return nil }),
		gemini.WithHTTPClient(&http.Client{Transport: rtCandBlock}),
	)
	if _, err := aisdk.GenerateText(context.Background(), pcb.Chat("models/gemini-2.5-flash"),
		aisdk.WithMessages(spec.UserParts(spec.ImageURL("https://x/a.png", "image/png"), spec.PDFURL("https://x/a.pdf", "a.pdf"))),
		aisdk.WithToolChoice(spec.ToolChoice{Type: spec.ToolChoiceTool, ToolName: "fn"}),
		aisdk.WithTools(aisdk.Tool{Name: "fn", Description: "d", InputSchema: json.RawMessage(`{"type":"object"}`)}),
		aisdk.WithResponseFormat(spec.ResponseFormat{Type: spec.ResponseFormatJSON, Schema: json.RawMessage(`{"type":"object"}`)}),
	); !errors.Is(err, spec.ErrContentFilter) {
		t.Fatalf("expected ContentFilterError on candidate SAFETY, got %v", err)
	}
	st, err := aisdk.StreamText(context.Background(), pcb.Chat("gemini-2.5-flash"), aisdk.WithPrompt("bad"))
	if err != nil {
		t.Fatalf("StreamText init: %v", err)
	}
	if _, err := st.Result(); !errors.Is(err, spec.ErrContentFilter) {
		t.Fatalf("expected ContentFilterError on streamed PROHIBITED_CONTENT, got %v", err)
	}

	// Unsupported modalities
	if _, err := pb.RerankingModel("r"); !errors.Is(err, spec.ErrUnsupportedFeature) {
		t.Error("expected ErrUnsupportedFeature for rerank")
	}
	if _, err := pb.ImageModel("i"); !errors.Is(err, spec.ErrUnsupportedFeature) {
		t.Error("expected ErrUnsupportedFeature for image")
	}
	if _, err := pb.SpeechModel("s"); !errors.Is(err, spec.ErrUnsupportedFeature) {
		t.Error("expected ErrUnsupportedFeature for speech")
	}
	if _, err := pb.TranscriptionModel("t"); !errors.Is(err, spec.ErrUnsupportedFeature) {
		t.Error("expected ErrUnsupportedFeature for transcription")
	}

	// Stream promptFeedback block + generationConfig fields + MAX_TOKENS
	rtMisc := rtFunc(func(r *http.Request) (*http.Response, error) {
		if strings.Contains(r.URL.Path, "streamGenerateContent") {
			return &http.Response{
				StatusCode: 200,
				Header:     http.Header{"Content-Type": {"text/event-stream"}},
				Body:       io.NopCloser(strings.NewReader("data: {\"promptFeedback\":{\"blockReason\":\"SAFETY\"}}\n\n")),
			}, nil
		}
		return &http.Response{
			StatusCode: 200,
			Header:     http.Header{"Content-Type": {"application/json"}},
			Body:       io.NopCloser(strings.NewReader(`{"candidates":[{"finishReason":"MAX_TOKENS","content":{"role":"model","parts":[{"text":"cut"}]}}]}`)),
		}, nil
	})
	pm := gemini.New(gemini.WithAPIKey("k"), gemini.WithHTTPClient(&http.Client{Transport: rtMisc}))
	maxRes, err := aisdk.GenerateText(context.Background(), pm.Chat("gemini-2.5-flash"),
		aisdk.WithPrompt("hi"),
		aisdk.WithTopP(0.9),
		aisdk.WithTopK(32),
		aisdk.WithPresencePenalty(0.1),
		aisdk.WithFrequencyPenalty(0.1),
		aisdk.WithStopSequences("END"),
		aisdk.WithSeed(123),
		aisdk.WithToolChoice(spec.ToolChoice{Type: spec.ToolChoiceAuto}),
		aisdk.WithProviderOptions(gemini.WithProviderOptions(gemini.CallOptions{CachedContent: "cachedContents/1"})),
	)
	if err != nil || maxRes.FinishReason != spec.FinishReasonLength {
		t.Fatalf("expected FinishReasonLength, got %+v err=%v", maxRes, err)
	}
	stBlock, err := aisdk.StreamText(context.Background(), pm.Chat("gemini-2.5-flash"), aisdk.WithPrompt("blocked"))
	if err != nil {
		t.Fatalf("StreamText init: %v", err)
	}
	if _, err := stBlock.Result(); !errors.Is(err, spec.ErrContentFilter) {
		t.Fatalf("expected ContentFilterError on streamed promptFeedback block, got %v", err)
	}

	// Regression: Gemini 2.5/3 multi-turn tool loop preserves thoughtSignature on functionCall part.
	type LookupIn struct {
		Q string `json:"q"`
	}
	var gemBodies []string
	rtMulti := rtFunc(func(r *http.Request) (*http.Response, error) {
		b, _ := io.ReadAll(r.Body)
		gemBodies = append(gemBodies, string(b))
		if len(gemBodies) == 1 {
			return &http.Response{
				StatusCode: 200,
				Header:     http.Header{"Content-Type": {"application/json"}},
				Body:       io.NopCloser(strings.NewReader(`{"candidates":[{"finishReason":"STOP","content":{"role":"model","parts":[{"functionCall":{"id":"fc_1","name":"lookup","args":{"q":"go"}},"thoughtSignature":"gem_sig_999"}]}}]}`)),
			}, nil
		}
		return &http.Response{
			StatusCode: 200,
			Header:     http.Header{"Content-Type": {"application/json"}},
			Body:       io.NopCloser(strings.NewReader(`{"candidates":[{"finishReason":"STOP","content":{"role":"model","parts":[{"text":"Go 1.27"}]}}]}`)),
		}, nil
	})
	pMulti := gemini.New(gemini.WithAPIKey("k"), gemini.WithHTTPClient(&http.Client{Transport: rtMulti}))
	lookupTool := aisdk.NewTool("lookup", "lookup", func(_ context.Context, _ LookupIn) (string, error) { return "1.27", nil })
	mRes, err := aisdk.GenerateText(context.Background(), pMulti.Chat("gemini-2.5-flash"),
		aisdk.WithPrompt("go version"),
		aisdk.WithTools(lookupTool),
		aisdk.WithMaxSteps(3),
	)
	if err != nil || mRes.Text != "Go 1.27" {
		t.Fatalf("Gemini multi-turn failed: res=%+v err=%v", mRes, err)
	}
	if len(gemBodies) != 2 || !strings.Contains(gemBodies[1], `"thoughtSignature":"gem_sig_999"`) {
		t.Fatalf("Gemini step 2 dropped functionCall thoughtSignature: %v", gemBodies)
	}
}

// TestGeminiUniqueToolCallIDsAcrossSteps verifies that Gemini generates
// unique tool-call IDs across separate steps (and calls) when
// the server omits functionCall.id, in both GenerateText and StreamText.
func TestGeminiUniqueToolCallIDsAcrossSteps(t *testing.T) {
	type In struct {
		City string `json:"city"`
	}
	wTool := aisdk.NewTool("get_weather", "weather", func(_ context.Context, in In) (string, error) {
		return "sunny " + in.City, nil
	})

	// 1. GenerateText: 2 tool-call steps + final stop
	genCall := 0
	rtGen := rtFunc(func(r *http.Request) (*http.Response, error) {
		genCall++
		switch genCall {
		case 1:
			return &http.Response{
				StatusCode: 200,
				Header:     http.Header{"Content-Type": {"application/json"}},
				Body:       io.NopCloser(strings.NewReader(`{"candidates":[{"finishReason":"STOP","content":{"role":"model","parts":[{"functionCall":{"name":"get_weather","args":{"city":"Tokyo"}}}]}}]}`)),
			}, nil
		case 2:
			return &http.Response{
				StatusCode: 200,
				Header:     http.Header{"Content-Type": {"application/json"}},
				Body:       io.NopCloser(strings.NewReader(`{"candidates":[{"finishReason":"STOP","content":{"role":"model","parts":[{"functionCall":{"name":"get_weather","args":{"city":"Osaka"}}}]}}]}`)),
			}, nil
		default:
			return &http.Response{
				StatusCode: 200,
				Header:     http.Header{"Content-Type": {"application/json"}},
				Body:       io.NopCloser(strings.NewReader(`{"candidates":[{"finishReason":"STOP","content":{"role":"model","parts":[{"text":"both sunny"}]}}]}`)),
			}, nil
		}
	})
	pGen := gemini.New(gemini.WithAPIKey("k"), gemini.WithHTTPClient(&http.Client{Transport: rtGen}))
	gRes, err := aisdk.GenerateText(context.Background(), pGen.Chat("gemini-2.5-flash"),
		aisdk.WithPrompt("weather"),
		aisdk.WithTools(wTool),
		aisdk.WithMaxSteps(4),
	)
	if err != nil || len(gRes.Steps) != 3 {
		t.Fatalf("GenerateText failed: res=%+v err=%v", gRes, err)
	}
	id0 := gRes.Steps[0].ToolCalls[0].ToolCallID
	id1 := gRes.Steps[1].ToolCalls[0].ToolCallID
	if id0 == "" || id1 == "" || id0 == id1 {
		t.Fatalf("Gemini GenerateText reused tool-call ID across steps: step0=%q step1=%q", id0, id1)
	}

	// 2. StreamText: 2 tool-call steps + final stop
	streamCall := 0
	rtStream := rtFunc(func(r *http.Request) (*http.Response, error) {
		streamCall++
		var sse string
		switch streamCall {
		case 1:
			sse = "data: {\"candidates\":[{\"finishReason\":\"STOP\",\"content\":{\"role\":\"model\",\"parts\":[{\"functionCall\":{\"name\":\"get_weather\",\"args\":{\"city\":\"Tokyo\"}}}]}}]}\n\n"
		case 2:
			sse = "data: {\"candidates\":[{\"finishReason\":\"STOP\",\"content\":{\"role\":\"model\",\"parts\":[{\"functionCall\":{\"name\":\"get_weather\",\"args\":{\"city\":\"Osaka\"}}}]}}]}\n\n"
		default:
			sse = "data: {\"candidates\":[{\"finishReason\":\"STOP\",\"content\":{\"role\":\"model\",\"parts\":[{\"text\":\"both sunny\"}]}}]}\n\n"
		}
		return &http.Response{
			StatusCode: 200,
			Header:     http.Header{"Content-Type": {"text/event-stream"}},
			Body:       io.NopCloser(strings.NewReader(sse)),
		}, nil
	})
	pStream := gemini.New(gemini.WithAPIKey("k"), gemini.WithHTTPClient(&http.Client{Transport: rtStream}))
	st, err := aisdk.StreamText(context.Background(), pStream.Chat("gemini-2.5-flash"),
		aisdk.WithPrompt("weather"),
		aisdk.WithTools(wTool),
		aisdk.WithMaxSteps(4),
	)
	if err != nil {
		t.Fatalf("StreamText init: %v", err)
	}
	sRes, err := st.Result()
	if err != nil || len(sRes.Steps) != 3 {
		t.Fatalf("StreamText failed: res=%+v err=%v", sRes, err)
	}
	sid0 := sRes.Steps[0].ToolCalls[0].ToolCallID
	sid1 := sRes.Steps[1].ToolCalls[0].ToolCallID
	if sid0 == "" || sid1 == "" || sid0 == sid1 {
		t.Fatalf("Gemini StreamText reused tool-call ID across steps: step0=%q step1=%q", sid0, sid1)
	}
}

func TestGeminiFinishReasonMappings(t *testing.T) {
	rt := rtFunc(func(r *http.Request) (*http.Response, error) {
		return &http.Response{
			StatusCode: 200,
			Header:     http.Header{"Content-Type": {"application/json"}},
			Body:       io.NopCloser(strings.NewReader(`{"candidates":[{"finishReason":"MALFORMED_FUNCTION_CALL","content":{"role":"model","parts":[{"text":""}]}}]}`)),
		}, nil
	})
	p := gemini.New(gemini.WithAPIKey("k"), gemini.WithHTTPClient(&http.Client{Transport: rt}))
	res, err := aisdk.GenerateText(context.Background(), p.Chat("gemini-2.5-flash"), aisdk.WithPrompt("hi"))
	if err != nil {
		t.Fatalf("GenerateText failed: %v", err)
	}
	if res.FinishReason != spec.FinishReasonError {
		t.Fatalf("MALFORMED_FUNCTION_CALL mapped to %q, want %q", res.FinishReason, spec.FinishReasonError)
	}
}

func TestGeminiStreamSilentTruncationAndNonSSE200(t *testing.T) {
	rtTrunc := rtFunc(func(r *http.Request) (*http.Response, error) {
		sse := "data: {\"candidates\":[{\"content\":{\"role\":\"model\",\"parts\":[{\"text\":\"cut\"}]}}]}\n\n"
		return &http.Response{
			StatusCode: 200,
			Header:     http.Header{"Content-Type": {"text/event-stream"}},
			Body:       io.NopCloser(strings.NewReader(sse)),
		}, nil
	})
	pTrunc := gemini.New(gemini.WithAPIKey("k"), gemini.WithHTTPClient(&http.Client{Transport: rtTrunc}))
	st, err := aisdk.StreamText(context.Background(), pTrunc.Chat("gemini-2.5-flash"), aisdk.WithPrompt("hi"))
	if err != nil {
		t.Fatalf("StreamText init: %v", err)
	}
	if _, err := st.Result(); !errors.Is(err, spec.ErrInvalidResponse) {
		t.Fatalf("expected ErrInvalidResponse on truncated Gemini stream, got %v", err)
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
	pHTML := gemini.New(gemini.WithAPIKey("k"), gemini.WithHTTPClient(&http.Client{Transport: rtHTML}))
	done := make(chan error, 1)
	go func() {
		_, dErr := aisdk.StreamText(context.Background(), pHTML.Chat("gemini-2.5-flash"), aisdk.WithPrompt("hi"))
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
		t.Fatal("Gemini StreamText blocked on held-open text/html body")
	}

	// Valid SSE labelled application/json works on Gemini wire.
	rtJSONSSE := rtFunc(func(r *http.Request) (*http.Response, error) {
		sse := "data: {\"candidates\":[{\"finishReason\":\"STOP\",\"content\":{\"role\":\"model\",\"parts\":[{\"text\":\"hi\"}]}}]}\n\n"
		return &http.Response{
			StatusCode: 200,
			Header:     http.Header{"Content-Type": {"application/json"}},
			Body:       io.NopCloser(strings.NewReader(sse)),
		}, nil
	})
	pJSONSSE := gemini.New(gemini.WithAPIKey("k"), gemini.WithHTTPClient(&http.Client{Transport: rtJSONSSE}))
	stJSON, err := aisdk.StreamText(context.Background(), pJSONSSE.Chat("gemini-2.5-flash"), aisdk.WithPrompt("hi"))
	if err != nil {
		t.Fatalf("Gemini StreamText with application/json SSE failed: %v", err)
	}
	if resJSON, err := stJSON.Result(); err != nil || resJSON.Text != "hi" {
		t.Fatalf("expected text hi from application/json SSE, got res=%+v err=%v", resJSON, err)
	}
}

func TestGeminiConfigurableMaxStreamLineBytes(t *testing.T) {
	payload := strings.Repeat("g", 1024)
	sse := "data: {\"candidates\":[{\"finishReason\":\"STOP\",\"content\":{\"role\":\"model\",\"parts\":[{\"text\":\"" + payload + "\"}]}}]}\n\n"
	rt := rtFunc(func(r *http.Request) (*http.Response, error) {
		return &http.Response{
			StatusCode: 200,
			Header:     http.Header{"Content-Type": {"text/event-stream"}},
			Body:       io.NopCloser(strings.NewReader(sse)),
		}, nil
	})
	pTight := gemini.New(gemini.WithAPIKey("k"), gemini.WithMaxStreamLineBytes(256), gemini.WithHTTPClient(&http.Client{Transport: rt}))
	st, err := aisdk.StreamText(context.Background(), pTight.Chat("gemini-2.5-flash"), aisdk.WithPrompt("hi"))
	if err != nil {
		t.Fatalf("StreamText init: %v", err)
	}
	if _, err := st.Result(); !errors.Is(err, spec.ErrInvalidResponse) || !strings.Contains(err.Error(), "exceeds maximum length") || !strings.Contains(err.Error(), "WithMaxStreamLineBytes") {
		t.Fatalf("expected InvalidResponseError naming WithMaxStreamLineBytes with 256-byte limit, got %v", err)
	}
	stOK, err := aisdk.StreamText(context.Background(), pTight.Chat("gemini-2.5-flash"), aisdk.WithPrompt("hi"), aisdk.WithMaxStreamLineBytes(4096))
	if err != nil {
		t.Fatalf("StreamText override init: %v", err)
	}
	if res, err := stOK.Result(); err != nil || res.Text != payload {
		t.Fatalf("expected call override to succeed: err=%v", err)
	}
}
