package ollama_test

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/signalridge/aisdk-go"
	"github.com/signalridge/aisdk-go/internal/vcr"
	"github.com/signalridge/aisdk-go/provider/ollama"
	"github.com/signalridge/aisdk-go/spec"
)

func cassettePath(name string) string {
	return filepath.Join("..", "..", "testdata", "cassettes", "ollama", name)
}

func TestOllamaNativeFormatSchemaVCR(t *testing.T) {
	rec, err := vcr.New(cassettePath("chat_format_schema.json"), vcr.ModeReplay)
	if err != nil {
		t.Fatalf("vcr load: %v", err)
	}
	p := ollama.New(
		ollama.WithKeepAlive("10m"),
		ollama.WithHeaders(map[string]string{"X-Local": "1"}),
		ollama.WithHTTPClient(rec.Client()),
	)
	m, err := p.LanguageModel("qwen3:8b")
	if err != nil {
		t.Fatalf("LanguageModel: %v", err)
	}
	if m.SpecVersion() != spec.SpecVersionV4 || p.ProviderID() != "ollama" {
		t.Fatalf("unexpected spec/provider: %s %s", m.SpecVersion(), p.ProviderID())
	}

	type Person struct {
		Name string `json:"name"`
		Age  int    `json:"age"`
	}
	numCtx := 16384
	res, err := aisdk.GenerateObject[Person](context.Background(), m,
		aisdk.WithObjectSystem("Extract person"),
		aisdk.WithObjectMessages(
			spec.UserParts(
				spec.Text("Taro is 30"),
				spec.ImageBytes([]byte{0x89, 0x50}, "image/png"),
			),
		),
		aisdk.WithObjectMaxOutputTokens(128),
		aisdk.WithObjectTemperature(0.0),
		aisdk.WithObjectProviderOptions(ollama.WithProviderOptions(ollama.CallOptions{
			Think:     true, // combined with format -> emits compatibility warning
			KeepAlive: "5m",
			NumCtx:    &numCtx,
			Options:   map[string]any{"repeat_penalty": 1.1},
		})),
	)
	if err != nil {
		t.Fatalf("GenerateObject failed: %v", err)
	}
	if res.ModeUsed != aisdk.OutputModeNativeSchema || res.Object.Name != "Taro" || res.Object.Age != 30 {
		t.Fatalf("unexpected result: %+v", res)
	}
	// Verify native "format" JSON Schema was sent (not prompt injection).
	if !strings.Contains(string(res.Request.Body), `"format":{"properties"`) {
		t.Errorf("expected native format JSON schema in request body: %s", string(res.Request.Body))
	}
	if len(res.Warnings) != 1 || res.Warnings[0].Setting != "think" {
		t.Errorf("expected think+format warning, got %+v", res.Warnings)
	}
	if res.Usage.InputTokens != 25 || res.Usage.OutputTokens != 12 {
		t.Errorf("unexpected usage: %+v", res.Usage)
	}
}

func TestOllamaStreamNDJSONVCR(t *testing.T) {
	rec, err := vcr.New(cassettePath("chat_stream_ndjson.json"), vcr.ModeReplay, vcr.WithChunkSize(15))
	if err != nil {
		t.Fatalf("vcr load: %v", err)
	}
	p := ollama.New(
		ollama.WithTokenSource(func(context.Context) (string, error) { return "tok", nil }),
		ollama.WithHTTPClient(rec.Client()),
	)
	st, err := aisdk.StreamText(context.Background(), p.Chat("qwen3:8b"),
		aisdk.WithPrompt("Weather in Sapporo?"),
		aisdk.WithTools(aisdk.Tool{Name: "get_weather", Description: "weather", InputSchema: json.RawMessage(`{"type":"object"}`)}),
		aisdk.WithIncludeRawChunks(true),
	)
	if err != nil {
		t.Fatalf("StreamText: %v", err)
	}
	res, err := st.Result()
	if err != nil {
		t.Fatalf("Result: %v", err)
	}
	if res.Reasoning != "Need weather" || res.Text != "Looking up..." || len(res.ToolCalls) != 1 || res.ToolCalls[0].ToolName != "get_weather" || res.FinishReason != spec.FinishReasonToolCalls {
		t.Fatalf("unexpected stream result: %+v", res)
	}
	if res.Usage.InputTokens != 18 || res.Usage.OutputTokens != 11 {
		t.Errorf("unexpected usage: %+v", res.Usage)
	}
	if rec.BodiesOpened() != 1 || rec.BodiesClosed() != 1 {
		t.Errorf("body not closed")
	}
}

func TestOllamaEmbedWithTruncateAndDimensionsVCR(t *testing.T) {
	rec, err := vcr.New(cassettePath("embed.json"), vcr.ModeReplay)
	if err != nil {
		t.Fatalf("vcr load: %v", err)
	}
	p := ollama.New(ollama.WithKeepAlive("5m"), ollama.WithHTTPClient(rec.Client()))
	em, err := p.EmbeddingModel("nomic-embed-text")
	if err != nil {
		t.Fatalf("EmbeddingModel: %v", err)
	}
	res, err := aisdk.EmbedMany(context.Background(), em, []string{"a", "b"},
		aisdk.WithEmbedDimensions(2),
		aisdk.WithEmbedTruncate(true),
		aisdk.WithEmbedProviderOptions(ollama.WithProviderOptions(ollama.CallOptions{KeepAlive: "1m"})),
	)
	if err != nil || len(res.Embeddings) != 2 || res.Usage.Tokens != 9 {
		t.Fatalf("EmbedMany failed: %+v err=%v", res, err)
	}
}

type rtFunc func(*http.Request) (*http.Response, error)

func (f rtFunc) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

func TestOllamaUnsupportedPDFRemoteImageAndEdgeCases(t *testing.T) {
	p := ollama.New(
		ollama.WithAPIKey("k"),
		ollama.WithBaseURL("http://127.0.0.1:11434"),
		ollama.WithRequestHook(func(context.Context, *http.Request) error { return nil }),
	)
	if _, err := aisdk.GenerateText(context.Background(), p.Chat("qwen3"),
		aisdk.WithMessages(spec.UserParts(spec.PDFBytes([]byte("%PDF"), "a.pdf"))),
	); !errors.Is(err, spec.ErrUnsupportedFeature) {
		t.Fatalf("expected ErrUnsupportedFeature for PDF, got %v", err)
	}
	if _, err := aisdk.GenerateText(context.Background(), p.Chat("qwen3"),
		aisdk.WithMessages(spec.UserParts(spec.ImageURL("https://example.com/a.png", "image/png"))),
	); !errors.Is(err, spec.ErrUnsupportedFeature) {
		t.Fatalf("expected ErrUnsupportedFeature for remote image URL, got %v", err)
	}

	// Stream error chunk + assistant tool history + data URL image + json object mode
	rt := rtFunc(func(r *http.Request) (*http.Response, error) {
		b, _ := io.ReadAll(r.Body)
		if strings.Contains(string(b), `"stream":true`) {
			return &http.Response{StatusCode: 200, Header: http.Header{}, Body: io.NopCloser(strings.NewReader("{\"error\":\"model crashed\"}\n"))}, nil
		}
		return &http.Response{
			StatusCode: 200,
			Header:     http.Header{"Content-Type": {"application/json"}},
			Body:       io.NopCloser(strings.NewReader(`{"model":"qwen3","message":{"role":"assistant","thinking":"t","content":"ok","tool_calls":[{"function":{"name":"f","arguments":{"a":1}}}]},"done":true,"done_reason":"length"}`)),
		}, nil
	})
	pe := ollama.New(ollama.WithHTTPClient(&http.Client{Transport: rt}))
	res, err := aisdk.GenerateText(context.Background(), pe.Chat("qwen3"),
		aisdk.WithMessages(
			spec.UserParts(spec.ImageURL("data:image/png;base64,AA==", "image/png"), spec.Text("go")),
			spec.AssistantParts(spec.ReasoningPart{Text: "th"}, spec.ToolCallPart{ToolCallID: "c1", ToolName: "f", Input: json.RawMessage(`{"x":1}`)}),
			spec.ToolMessage(spec.ToolResultPart{ToolCallID: "c1", ToolName: "f", Output: spec.ToolResultText("res")}),
		),
		aisdk.WithTopP(0.9),
		aisdk.WithTopK(40),
		aisdk.WithPresencePenalty(0.1),
		aisdk.WithFrequencyPenalty(0.1),
		aisdk.WithStopSequences("END"),
		aisdk.WithSeed(42),
		aisdk.WithResponseFormat(spec.ResponseFormat{Type: spec.ResponseFormatJSON}),
	)
	if err != nil || res.FinishReason != spec.FinishReasonLength || res.Reasoning != "t" {
		t.Fatalf("edge generate failed: %+v err=%v", res, err)
	}
	st, err := aisdk.StreamText(context.Background(), pe.Chat("qwen3"), aisdk.WithPrompt("hi"))
	if err != nil {
		t.Fatalf("stream init: %v", err)
	}
	if _, err := st.Result(); !errors.Is(err, spec.ErrAPI) {
		t.Fatalf("expected ErrAPI on ndjson error chunk, got %v", err)
	}

	// Unsupported modalities
	if _, err := p.RerankingModel("r"); !errors.Is(err, spec.ErrUnsupportedFeature) {
		t.Error("expected ErrUnsupportedFeature for rerank")
	}
	if _, err := p.ImageModel("i"); !errors.Is(err, spec.ErrUnsupportedFeature) {
		t.Error("expected ErrUnsupportedFeature for image")
	}
	if _, err := p.SpeechModel("s"); !errors.Is(err, spec.ErrUnsupportedFeature) {
		t.Error("expected ErrUnsupportedFeature for speech")
	}
	if _, err := p.TranscriptionModel("t"); !errors.Is(err, spec.ErrUnsupportedFeature) {
		t.Error("expected ErrUnsupportedFeature for transcription")
	}

	// Regression: Ollama DoGenerate HTTP-200 {"error":"model ... not found"} returns ErrModelNotFound + multi-turn tool loop.
	rtErr200 := rtFunc(func(r *http.Request) (*http.Response, error) {
		return &http.Response{
			StatusCode: 200,
			Header:     http.Header{"Content-Type": {"application/json"}},
			Body:       io.NopCloser(strings.NewReader(`{"error":"model 'ghost' not found"}`)),
		}, nil
	})
	pErr200 := ollama.New(ollama.WithHTTPClient(&http.Client{Transport: rtErr200}))
	if _, err := aisdk.GenerateText(context.Background(), pErr200.Chat("ghost"), aisdk.WithPrompt("hi")); !errors.Is(err, spec.ErrModelNotFound) {
		t.Fatalf("expected ErrModelNotFound on Ollama HTTP-200 error, got %v", err)
	}

	type In struct {
		A int `json:"a"`
	}
	step := 0
	rtMulti := rtFunc(func(r *http.Request) (*http.Response, error) {
		step++
		if step == 1 {
			return &http.Response{
				StatusCode: 200,
				Header:     http.Header{"Content-Type": {"application/json"}},
				Body:       io.NopCloser(strings.NewReader(`{"model":"qwen3","message":{"role":"assistant","thinking":"check","tool_calls":[{"function":{"name":"id","arguments":{"a":7}}}]},"done":true,"done_reason":"stop"}`)),
			}, nil
		}
		return &http.Response{
			StatusCode: 200,
			Header:     http.Header{"Content-Type": {"application/json"}},
			Body:       io.NopCloser(strings.NewReader(`{"model":"qwen3","message":{"role":"assistant","content":"7"},"done":true,"done_reason":"stop"}`)),
		}, nil
	})
	pMulti := ollama.New(ollama.WithHTTPClient(&http.Client{Transport: rtMulti}))
	idTool := aisdk.NewTool("id", "identity", func(_ context.Context, in In) (int, error) { return in.A, nil })
	mRes, err := aisdk.GenerateText(context.Background(), pMulti.Chat("qwen3"),
		aisdk.WithPrompt("7"),
		aisdk.WithTools(idTool),
		aisdk.WithMaxSteps(3),
	)
	if err != nil || mRes.Text != "7" || step != 2 {
		t.Fatalf("Ollama multi-turn failed: res=%+v step=%d err=%v", mRes, step, err)
	}
}

// TestOllamaUniqueToolCallIDsAcrossSteps verifies that Ollama generates
// unique tool-call IDs across separate steps in both GenerateText and StreamText.
func TestOllamaUniqueToolCallIDsAcrossSteps(t *testing.T) {
	type In struct {
		A int `json:"a"`
	}
	idTool := aisdk.NewTool("id", "identity", func(_ context.Context, in In) (int, error) { return in.A, nil })

	// 1. GenerateText
	genCall := 0
	rtGen := rtFunc(func(r *http.Request) (*http.Response, error) {
		genCall++
		switch genCall {
		case 1:
			return &http.Response{
				StatusCode: 200,
				Header:     http.Header{"Content-Type": {"application/json"}},
				Body:       io.NopCloser(strings.NewReader(`{"model":"qwen3","message":{"role":"assistant","tool_calls":[{"function":{"name":"id","arguments":{"a":1}}}]},"done":true,"done_reason":"stop"}`)),
			}, nil
		case 2:
			return &http.Response{
				StatusCode: 200,
				Header:     http.Header{"Content-Type": {"application/json"}},
				Body:       io.NopCloser(strings.NewReader(`{"model":"qwen3","message":{"role":"assistant","tool_calls":[{"function":{"name":"id","arguments":{"a":2}}}]},"done":true,"done_reason":"stop"}`)),
			}, nil
		default:
			return &http.Response{
				StatusCode: 200,
				Header:     http.Header{"Content-Type": {"application/json"}},
				Body:       io.NopCloser(strings.NewReader(`{"model":"qwen3","message":{"role":"assistant","content":"done"},"done":true,"done_reason":"stop"}`)),
			}, nil
		}
	})
	pGen := ollama.New(ollama.WithHTTPClient(&http.Client{Transport: rtGen}))
	gRes, err := aisdk.GenerateText(context.Background(), pGen.Chat("qwen3"),
		aisdk.WithPrompt("run"),
		aisdk.WithTools(idTool),
		aisdk.WithMaxSteps(4),
	)
	if err != nil || len(gRes.Steps) != 3 {
		t.Fatalf("Ollama GenerateText failed: res=%+v err=%v", gRes, err)
	}
	id0 := gRes.Steps[0].ToolCalls[0].ToolCallID
	id1 := gRes.Steps[1].ToolCalls[0].ToolCallID
	if id0 == "" || id1 == "" || id0 == id1 {
		t.Fatalf("Ollama GenerateText reused tool-call ID across steps: step0=%q step1=%q", id0, id1)
	}

	// 2. StreamText
	streamCall := 0
	rtStream := rtFunc(func(r *http.Request) (*http.Response, error) {
		streamCall++
		var nd string
		switch streamCall {
		case 1:
			nd = "{\"model\":\"qwen3\",\"message\":{\"role\":\"assistant\",\"tool_calls\":[{\"function\":{\"name\":\"id\",\"arguments\":{\"a\":1}}}]},\"done\":true,\"done_reason\":\"stop\"}\n"
		case 2:
			nd = "{\"model\":\"qwen3\",\"message\":{\"role\":\"assistant\",\"tool_calls\":[{\"function\":{\"name\":\"id\",\"arguments\":{\"a\":2}}}]},\"done\":true,\"done_reason\":\"stop\"}\n"
		default:
			nd = "{\"model\":\"qwen3\",\"message\":{\"role\":\"assistant\",\"content\":\"done\"},\"done\":true,\"done_reason\":\"stop\"}\n"
		}
		return &http.Response{
			StatusCode: 200,
			Header:     http.Header{"Content-Type": {"application/x-ndjson"}},
			Body:       io.NopCloser(strings.NewReader(nd)),
		}, nil
	})
	pStream := ollama.New(ollama.WithHTTPClient(&http.Client{Transport: rtStream}))
	st, err := aisdk.StreamText(context.Background(), pStream.Chat("qwen3"),
		aisdk.WithPrompt("run"),
		aisdk.WithTools(idTool),
		aisdk.WithMaxSteps(4),
	)
	if err != nil {
		t.Fatalf("Ollama StreamText init: %v", err)
	}
	sRes, err := st.Result()
	if err != nil || len(sRes.Steps) != 3 {
		t.Fatalf("Ollama StreamText failed: res=%+v err=%v", sRes, err)
	}
	sid0 := sRes.Steps[0].ToolCalls[0].ToolCallID
	sid1 := sRes.Steps[1].ToolCalls[0].ToolCallID
	if sid0 == "" || sid1 == "" || sid0 == sid1 {
		t.Fatalf("Ollama StreamText reused tool-call ID across steps: step0=%q step1=%q", sid0, sid1)
	}
}

func TestOllamaStreamSilentTruncationAndNonNDJSON200(t *testing.T) {
	rtTrunc := rtFunc(func(r *http.Request) (*http.Response, error) {
		nd := `{"model":"qwen3","message":{"role":"assistant","content":"cut"},"done":false}` + "\n"
		return &http.Response{
			StatusCode: 200,
			Header:     http.Header{"Content-Type": {"application/x-ndjson"}},
			Body:       io.NopCloser(strings.NewReader(nd)),
		}, nil
	})
	pTrunc := ollama.New(ollama.WithHTTPClient(&http.Client{Transport: rtTrunc}))
	st, err := aisdk.StreamText(context.Background(), pTrunc.Chat("qwen3"), aisdk.WithPrompt("hi"))
	if err != nil {
		t.Fatalf("StreamText init: %v", err)
	}
	if _, err := st.Result(); !errors.Is(err, spec.ErrInvalidResponse) {
		t.Fatalf("expected ErrInvalidResponse on truncated Ollama stream, got %v", err)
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
	pHTML := ollama.New(ollama.WithHTTPClient(&http.Client{Transport: rtHTML}))
	done := make(chan error, 1)
	go func() {
		_, dErr := aisdk.StreamText(context.Background(), pHTML.Chat("qwen3"), aisdk.WithPrompt("hi"))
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
		t.Fatal("Ollama StreamText blocked on held-open text/html body")
	}

	// Valid NDJSON labelled text/plain works.
	rtPlain := rtFunc(func(r *http.Request) (*http.Response, error) {
		nd := `{"model":"qwen3","message":{"role":"assistant","content":"hi"},"done":true,"done_reason":"stop"}` + "\n"
		return &http.Response{
			StatusCode: 200,
			Header:     http.Header{"Content-Type": {"text/plain"}},
			Body:       io.NopCloser(strings.NewReader(nd)),
		}, nil
	})
	pPlain := ollama.New(ollama.WithHTTPClient(&http.Client{Transport: rtPlain}))
	stPlain, err := aisdk.StreamText(context.Background(), pPlain.Chat("qwen3"), aisdk.WithPrompt("hi"))
	if err != nil {
		t.Fatalf("Ollama text/plain NDJSON StreamText failed: %v", err)
	}
	if resPlain, err := stPlain.Result(); err != nil || resPlain.Text != "hi" {
		t.Fatalf("expected text hi from text/plain NDJSON, got res=%+v err=%v", resPlain, err)
	}

	// Real Go HTTP handler that sets no Content-Type header (net/http sniffs text/plain; charset=utf-8).
	srvNoCT := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte(`{"model":"qwen3","message":{"role":"assistant","content":"from-handler"},"done":true,"done_reason":"stop"}` + "\n"))
	}))
	defer srvNoCT.Close()
	pNoCT := ollama.New(ollama.WithBaseURL(srvNoCT.URL))
	stNoCT, err := aisdk.StreamText(context.Background(), pNoCT.Chat("qwen3"), aisdk.WithPrompt("hi"))
	if err != nil {
		t.Fatalf("Ollama Go handler without Content-Type failed: %v", err)
	}
	if resNoCT, err := stNoCT.Result(); err != nil || resNoCT.Text != "from-handler" {
		t.Fatalf("expected text from-handler, got res=%+v err=%v", resNoCT, err)
	}

	// Non-NDJSON body labelled text/plain fails with *spec.InvalidResponseError.
	rtBadPlain := rtFunc(func(r *http.Request) (*http.Response, error) {
		return &http.Response{
			StatusCode: 200,
			Header:     http.Header{"Content-Type": {"text/plain"}},
			Body:       io.NopCloser(strings.NewReader("<html>error</html>\n")),
		}, nil
	})
	pBadPlain := ollama.New(ollama.WithHTTPClient(&http.Client{Transport: rtBadPlain}))
	stBadPlain, err := aisdk.StreamText(context.Background(), pBadPlain.Chat("qwen3"), aisdk.WithPrompt("hi"))
	if err != nil {
		t.Fatalf("StreamText init: %v", err)
	}
	if _, err := stBadPlain.Result(); !errors.Is(err, spec.ErrInvalidResponse) {
		t.Fatalf("expected ErrInvalidResponse on non-NDJSON text/plain body, got %v", err)
	}

	// Malformed NDJSON chunk decode error becomes *spec.InvalidResponseError.
	rtBadJSON := rtFunc(func(r *http.Request) (*http.Response, error) {
		return &http.Response{
			StatusCode: 200,
			Header:     http.Header{"Content-Type": {"application/x-ndjson"}},
			Body:       io.NopCloser(strings.NewReader("{bad json\n")),
		}, nil
	})
	pBadJSON := ollama.New(ollama.WithHTTPClient(&http.Client{Transport: rtBadJSON}))
	stBadJSON, err := aisdk.StreamText(context.Background(), pBadJSON.Chat("qwen3"), aisdk.WithPrompt("hi"))
	if err != nil {
		t.Fatalf("StreamText init: %v", err)
	}
	if _, err := stBadJSON.Result(); !errors.Is(err, spec.ErrInvalidResponse) {
		t.Fatalf("expected ErrInvalidResponse on malformed NDJSON chunk, got %v", err)
	}
}

func TestOllamaConfigurableMaxStreamLineBytes(t *testing.T) {
	payload := strings.Repeat("b", 1024)
	nd := `{"model":"qwen3","message":{"role":"assistant","content":"` + payload + `"},"done":true,"done_reason":"stop"}` + "\n"
	rt := rtFunc(func(r *http.Request) (*http.Response, error) {
		return &http.Response{
			StatusCode: 200,
			Header:     http.Header{"Content-Type": {"application/x-ndjson"}},
			Body:       io.NopCloser(strings.NewReader(nd)),
		}, nil
	})

	pTight := ollama.New(ollama.WithMaxStreamLineBytes(256), ollama.WithHTTPClient(&http.Client{Transport: rt}))
	st, err := aisdk.StreamText(context.Background(), pTight.Chat("qwen3"), aisdk.WithPrompt("hi"))
	if err != nil {
		t.Fatalf("StreamText init: %v", err)
	}
	if _, err := st.Result(); !errors.Is(err, spec.ErrInvalidResponse) || !strings.Contains(err.Error(), "exceeds maximum length") || !strings.Contains(err.Error(), "WithMaxStreamLineBytes") {
		t.Fatalf("expected NDJSON InvalidResponseError naming WithMaxStreamLineBytes with 256-byte limit, got %v", err)
	}

	stOverride, err := aisdk.StreamText(context.Background(), pTight.Chat("qwen3"),
		aisdk.WithPrompt("hi"),
		aisdk.WithMaxStreamLineBytes(4096),
	)
	if err != nil {
		t.Fatalf("StreamText override init: %v", err)
	}
	if res, err := stOverride.Result(); err != nil || res.Text != payload {
		t.Fatalf("expected call override to succeed on Ollama NDJSON: err=%v", err)
	}
}
