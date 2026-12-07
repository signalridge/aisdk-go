package openaicompat_test

import (
	"context"
	"strings"
	"testing"

	"github.com/signalridge/aisdk-go"
	"github.com/signalridge/aisdk-go/internal/vcr"
	"github.com/signalridge/aisdk-go/provider/openaicompat"
	"github.com/signalridge/aisdk-go/spec"
)

func TestOpenCodeGoLiveCassetteGenerateReplay(t *testing.T) {
	rec, err := vcr.New(cassettePath("live_opencodego_generate.json"), vcr.ModeReplay)
	if err != nil {
		t.Fatalf("vcr load: %v", err)
	}
	p := openaicompat.OpenCodeGo(
		openaicompat.WithAPIKey("redacted-test-key"),
		openaicompat.WithUserAgent("aisdk-go-live-test/"+aisdk.Version),
		openaicompat.WithHTTPClient(rec.Client()),
	)

	res, err := aisdk.GenerateText(context.Background(), p.Chat(openaicompat.OpenCodeGoModelDeepSeekV41Flash),
		aisdk.WithPrompt("Reply with exactly the single word: PONG"),
		aisdk.WithMaxOutputTokens(512),
	)
	if err != nil {
		t.Fatalf("GenerateText replay failed: %v", err)
	}
	if res.Text != "PONG" {
		t.Errorf("text=%q, want PONG", res.Text)
	}
	if res.Reasoning == "" || res.Usage.ReasoningTokens != 11 || res.Usage.TotalTokens != 54 {
		t.Errorf("unexpected reasoning/usage: reasoning=%q usage=%+v", res.Reasoning, res.Usage)
	}
	if rec.BodiesOpened() != 1 || rec.BodiesClosed() != 1 || rec.Remaining() != 0 {
		t.Errorf("vcr stats: opened=%d closed=%d rem=%d", rec.BodiesOpened(), rec.BodiesClosed(), rec.Remaining())
	}
}

func TestOpenCodeGoLiveCassetteStreamReplay(t *testing.T) {
	rec, err := vcr.New(cassettePath("live_opencodego_stream.json"), vcr.ModeReplay, vcr.WithChunkSize(19))
	if err != nil {
		t.Fatalf("vcr load: %v", err)
	}
	p := openaicompat.OpenCodeGo(
		openaicompat.WithAPIKey("redacted-test-key"),
		openaicompat.WithUserAgent("aisdk-go-live-test/"+aisdk.Version),
		openaicompat.WithHTTPClient(rec.Client()),
	)

	st, err := aisdk.StreamText(context.Background(), p.Chat(openaicompat.OpenCodeGoModelDeepSeekV41Flash),
		aisdk.WithPrompt("Count from 1 to 10 separated by commas."),
		aisdk.WithMaxOutputTokens(512),
	)
	if err != nil {
		t.Fatalf("StreamText replay failed: %v", err)
	}
	var textDeltas, reasoningDeltas int
	for part, sErr := range st.Parts() {
		if sErr != nil {
			t.Fatalf("stream error: %v", sErr)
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
		t.Fatalf("Result failed: %v", err)
	}
	if textDeltas == 0 || !strings.Contains(res.Text, "10") {
		t.Fatalf("unexpected streamed output: textDeltas=%d reasoningDeltas=%d text=%q", textDeltas, reasoningDeltas, res.Text)
	}
	if rec.BodiesOpened() != 1 || rec.BodiesClosed() != 1 || rec.Remaining() != 0 {
		t.Errorf("vcr stats: opened=%d closed=%d rem=%d", rec.BodiesOpened(), rec.BodiesClosed(), rec.Remaining())
	}

	// Early break against the recorded live SSE stream closes body immediately.
	rec2, err := vcr.New(cassettePath("live_opencodego_stream.json"), vcr.ModeReplay, vcr.WithChunkSize(11))
	if err != nil {
		t.Fatalf("vcr2 load: %v", err)
	}
	p2 := openaicompat.OpenCodeGo(openaicompat.WithAPIKey("redacted"), openaicompat.WithHTTPClient(rec2.Client()))
	st2, err := aisdk.StreamText(context.Background(), p2.Chat(openaicompat.OpenCodeGoModelDeepSeekV41Flash),
		aisdk.WithPrompt("Count from 1 to 10 separated by commas."),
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
		if part.Type == spec.StreamPartReasoningDelta || part.Type == spec.StreamPartTextDelta {
			deltas++
			if deltas >= 2 {
				break
			}
		}
	}
	if deltas < 1 || rec2.BodiesOpened() != 1 || rec2.BodiesClosed() != 1 {
		t.Fatalf("early break body close check failed: deltas=%d opened=%d closed=%d", deltas, rec2.BodiesOpened(), rec2.BodiesClosed())
	}
}

func TestOpenCodeGoLiveCassetteObjectReplay(t *testing.T) {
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

	rec, err := vcr.New(cassettePath("live_opencodego_object.json"), vcr.ModeReplay)
	if err != nil {
		t.Fatalf("vcr load: %v", err)
	}
	p := openaicompat.OpenCodeGo(
		openaicompat.WithAPIKey("redacted-test-key"),
		openaicompat.WithUserAgent("aisdk-go-live-test/"+aisdk.Version),
		openaicompat.WithHTTPClient(rec.Client()),
	)

	res, err := aisdk.GenerateObject[PaperExtraction](context.Background(), p.Chat(openaicompat.OpenCodeGoModelDeepSeekV41Flash),
		aisdk.WithObjectPrompt("Extract structured metadata from this paper abstract:\n\n"+abstract),
		aisdk.WithObjectMaxOutputTokens(1024),
	)
	if err != nil {
		t.Fatalf("GenerateObject replay failed: %v", err)
	}
	if res.ModeUsed != aisdk.OutputModeNativeSchema {
		t.Errorf("ModeUsed=%s, want %s", res.ModeUsed, aisdk.OutputModeNativeSchema)
	}
	if !strings.Contains(res.Object.Title, "Sparse-Route Indexing") || len(res.Object.Methods) < 2 || len(res.Object.Metrics) < 3 {
		t.Fatalf("unexpected extracted object: %+v", res.Object)
	}
	if res.Usage.ReasoningTokens != 571 || res.Usage.TotalTokens != 908 {
		t.Errorf("unexpected usage: %+v", res.Usage)
	}
	if rec.BodiesOpened() != 1 || rec.BodiesClosed() != 1 || rec.Remaining() != 0 {
		t.Errorf("vcr stats: opened=%d closed=%d rem=%d", rec.BodiesOpened(), rec.BodiesClosed(), rec.Remaining())
	}
}

func TestOpenCodeGoLiveCassetteToolsReplay(t *testing.T) {
	type AddIn struct {
		A int `json:"a"`
		B int `json:"b"`
	}
	type AddOut struct {
		Sum int `json:"sum"`
	}

	rec, err := vcr.New(cassettePath("live_opencodego_tools.json"), vcr.ModeReplay)
	if err != nil {
		t.Fatalf("vcr load: %v", err)
	}
	p := openaicompat.OpenCodeGo(
		openaicompat.WithAPIKey("redacted-test-key"),
		openaicompat.WithUserAgent("aisdk-go-live-test/"+aisdk.Version),
		openaicompat.WithHTTPClient(rec.Client()),
	)

	toolCalled := false
	addTool := aisdk.NewTool("add_numbers", "Add two integers a and b and return their exact sum.", func(_ context.Context, in AddIn) (AddOut, error) {
		toolCalled = true
		return AddOut{Sum: in.A + in.B}, nil
	})

	res, err := aisdk.GenerateText(context.Background(), p.Chat(openaicompat.OpenCodeGoModelDeepSeekV41Flash),
		aisdk.WithSystem("Always call the add_numbers tool for arithmetic."),
		aisdk.WithPrompt("What is 347 + 589? Use add_numbers and report the result."),
		aisdk.WithTools(addTool),
		aisdk.WithMaxSteps(4),
	)
	if err != nil {
		t.Fatalf("multi-step tools replay failed: %v", err)
	}
	if !toolCalled || len(res.Steps) != 2 || !strings.Contains(res.Text, "936") {
		t.Fatalf("unexpected multi-step tool result: toolCalled=%v steps=%d text=%q", toolCalled, len(res.Steps), res.Text)
	}
	if rec.BodiesOpened() != 2 || rec.BodiesClosed() != 2 || rec.Remaining() != 0 {
		t.Errorf("vcr stats: opened=%d closed=%d rem=%d", rec.BodiesOpened(), rec.BodiesClosed(), rec.Remaining())
	}
}
