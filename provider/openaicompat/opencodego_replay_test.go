package openaicompat_test

import (
	"context"
	"errors"
	"slices"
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

func TestOpenCodeGoInferenceLiveCassettesReplay(t *testing.T) {
	models := []string{"glm-5.3", "kimi-k3", "deepseek-v4-pro", "minimax-m3.1-flash"}

	newProv := func(rec *vcr.Recorder) *openaicompat.Provider {
		return openaicompat.OpenCodeGoInference(
			openaicompat.WithAPIKey("redacted-test-key"),
			openaicompat.WithUserAgent("aisdk-go-live-test/"+aisdk.Version),
			openaicompat.WithHTTPClient(rec.Client()),
		)
	}

	for _, modelID := range models {
		t.Run("generate/"+modelID, func(t *testing.T) {
			rec, err := vcr.New(cassettePath("live_opencodego_inference_"+modelID+"_generate.json"), vcr.ModeReplay)
			if err != nil {
				t.Fatalf("vcr load: %v", err)
			}
			p := newProv(rec)
			res, err := aisdk.GenerateText(context.Background(), p.Chat(modelID),
				aisdk.WithPrompt("Reply with exactly the single word: PONG"),
				aisdk.WithMaxOutputTokens(2048),
			)
			if err != nil || !strings.Contains(strings.ToUpper(res.Text), "PONG") {
				t.Fatalf("generate replay(%s) failed: res=%+v err=%v", modelID, res, err)
			}
			if res.Reasoning == "" || res.Usage.ReasoningTokens <= 0 {
				t.Errorf("expected reasoning on %s, got len=%d usage=%+v", modelID, len(res.Reasoning), res.Usage)
			}
			if rec.BodiesOpened() != 1 || rec.BodiesClosed() != 1 || rec.Remaining() != 0 {
				t.Errorf("vcr stats: opened=%d closed=%d rem=%d", rec.BodiesOpened(), rec.BodiesClosed(), rec.Remaining())
			}
		})

		t.Run("stream/"+modelID, func(t *testing.T) {
			rec, err := vcr.New(cassettePath("live_opencodego_inference_"+modelID+"_stream.json"), vcr.ModeReplay, vcr.WithChunkSize(19))
			if err != nil {
				t.Fatalf("vcr load: %v", err)
			}
			p := newProv(rec)
			st, err := aisdk.StreamText(context.Background(), p.Chat(modelID),
				aisdk.WithPrompt("Count from 1 to 5 separated by commas."),
				aisdk.WithMaxOutputTokens(2048),
			)
			if err != nil {
				t.Fatalf("StreamText(%s): %v", modelID, err)
			}
			res, err := st.Result()
			if err != nil || !strings.Contains(res.Text, "5") {
				t.Fatalf("stream replay(%s) failed: res=%+v err=%v", modelID, res, err)
			}
			if rec.BodiesOpened() != 1 || rec.BodiesClosed() != 1 || rec.Remaining() != 0 {
				t.Errorf("vcr stats: opened=%d closed=%d rem=%d", rec.BodiesOpened(), rec.BodiesClosed(), rec.Remaining())
			}
		})

		t.Run("tools/"+modelID, func(t *testing.T) {
			type AddIn struct {
				A int `json:"a"`
				B int `json:"b"`
			}
			type AddOut struct {
				Sum int `json:"sum"`
			}
			rec, err := vcr.New(cassettePath("live_opencodego_inference_"+modelID+"_tools.json"), vcr.ModeReplay)
			if err != nil {
				t.Fatalf("vcr load: %v", err)
			}
			p := newProv(rec)
			called := false
			addTool := aisdk.NewTool("add_numbers", "Add two integers a and b and return their exact sum.", func(_ context.Context, in AddIn) (AddOut, error) {
				called = true
				return AddOut{Sum: in.A + in.B}, nil
			})
			res, err := aisdk.GenerateText(context.Background(), p.Chat(modelID),
				aisdk.WithSystem("Always call the add_numbers tool for arithmetic."),
				aisdk.WithPrompt("What is 347 + 589? Use add_numbers and report the result."),
				aisdk.WithTools(addTool),
				aisdk.WithMaxSteps(4),
				aisdk.WithMaxOutputTokens(2048),
			)
			if err != nil || !called || len(res.Steps) != 2 || !strings.Contains(res.Text, "936") {
				t.Fatalf("tools replay(%s) failed: called=%v res=%+v err=%v", modelID, called, res, err)
			}
			if rec.BodiesOpened() != 2 || rec.BodiesClosed() != 2 || rec.Remaining() != 0 {
				t.Errorf("vcr stats: opened=%d closed=%d rem=%d", rec.BodiesOpened(), rec.BodiesClosed(), rec.Remaining())
			}
		})
	}

	// Early break against recorded glm-5.3 inference SSE stream closes body immediately.
	t.Run("stream/early_break/glm-5.3", func(t *testing.T) {
		rec, err := vcr.New(cassettePath("live_opencodego_inference_glm-5.3_stream.json"), vcr.ModeReplay, vcr.WithChunkSize(11))
		if err != nil {
			t.Fatalf("vcr load: %v", err)
		}
		p := newProv(rec)
		st, err := aisdk.StreamText(context.Background(), p.Chat("glm-5.3"),
			aisdk.WithPrompt("Count from 1 to 5 separated by commas."),
			aisdk.WithMaxOutputTokens(2048),
		)
		if err != nil {
			t.Fatalf("StreamText: %v", err)
		}
		deltas := 0
		for part, sErr := range st.Parts() {
			if sErr != nil {
				t.Fatalf("stream error: %v", sErr)
			}
			if part.Type == spec.StreamPartReasoningDelta || part.Type == spec.StreamPartTextDelta {
				deltas++
				if deltas >= 2 {
					break
				}
			}
		}
		if deltas != 2 || rec.BodiesOpened() != 1 || rec.BodiesClosed() != 1 {
			t.Fatalf("early break failed: deltas=%d opened=%d closed=%d", deltas, rec.BodiesOpened(), rec.BodiesClosed())
		}
	})

	// Structured outputs: native-schema models + minimax-m3.1-flash prompt-json & native silent-ignore.
	type CapitalInfo struct {
		City    string `json:"city" jsonschema:"description=Capital city name"`
		Country string `json:"country" jsonschema:"description=Country name"`
	}
	for _, modelID := range []string{"glm-5.3", "kimi-k3", "deepseek-v4-pro"} {
		t.Run("object/native/"+modelID, func(t *testing.T) {
			rec, err := vcr.New(cassettePath("live_opencodego_inference_"+modelID+"_object.json"), vcr.ModeReplay)
			if err != nil {
				t.Fatalf("vcr load: %v", err)
			}
			p := newProv(rec)
			res, err := aisdk.GenerateObject[CapitalInfo](context.Background(), p.Chat(modelID),
				aisdk.WithObjectPrompt("Return the capital city of Japan."),
				aisdk.WithObjectMaxOutputTokens(4096),
			)
			if err != nil || res.ModeUsed != aisdk.OutputModeNativeSchema || res.Object.City != "Tokyo" || res.Object.Country != "Japan" {
				t.Fatalf("object native(%s) failed: res=%+v err=%v", modelID, res, err)
			}
		})
	}
	t.Run("object/prompt_json/minimax-m3.1-flash", func(t *testing.T) {
		rec, err := vcr.New(cassettePath("live_opencodego_inference_minimax-m3.1-flash_object_prompt.json"), vcr.ModeReplay)
		if err != nil {
			t.Fatalf("vcr load: %v", err)
		}
		// Using OpenCodeGoChatCapabilities automatically selects PromptJSON for minimax-m3.1-flash.
		mmCaps, ok := openaicompat.OpenCodeGoChatCapabilities("minimax-m3.1-flash")
		if !ok {
			t.Fatal("expected minimax-m3.1-flash to be a cataloged chat-completions model")
		}
		p := openaicompat.OpenCodeGoInference(
			openaicompat.WithAPIKey("redacted-test-key"),
			openaicompat.WithUserAgent("aisdk-go-live-test/"+aisdk.Version),
			openaicompat.WithCapabilities(mmCaps),
			openaicompat.WithHTTPClient(rec.Client()),
		)
		res, err := aisdk.GenerateObject[CapitalInfo](context.Background(), p.Chat("minimax-m3.1-flash"),
			aisdk.WithObjectPrompt("Return the capital city of Japan."),
			aisdk.WithObjectMaxOutputTokens(4096),
		)
		if err != nil || res.ModeUsed != aisdk.OutputModePromptJSON || res.Object.City != "Tokyo" || res.Object.Country != "Japan" {
			t.Fatalf("object prompt_json(minimax-m3.1-flash) failed: res=%+v err=%v", res, err)
		}
	})
	t.Run("object/native_ignored/minimax-m3.1-flash", func(t *testing.T) {
		rec, err := vcr.New(cassettePath("live_opencodego_inference_minimax-m3.1-flash_object.json"), vcr.ModeReplay)
		if err != nil {
			t.Fatalf("vcr load: %v", err)
		}
		p := newProv(rec)
		_, err = aisdk.GenerateObject[CapitalInfo](context.Background(), p.Chat("minimax-m3.1-flash"),
			aisdk.WithObjectPrompt("Return the capital city of Japan."),
			aisdk.WithObjectMaxOutputTokens(4096),
		)
		if !errors.Is(err, spec.ErrNoObjectGenerated) {
			t.Fatalf("expected ErrNoObjectGenerated when minimax-m3.1-flash ignores json_schema, got %v", err)
		}
	})
}

func TestOpenCodeGoCatalogAndInferenceHelper(t *testing.T) {
	ids := openaicompat.OpenCodeGoModelIDs()
	if len(ids) < 35 {
		t.Fatalf("expected full catalog snapshot, got %d entries", len(ids))
	}
	if !slices.IsSorted(ids) {
		t.Fatalf("expected OpenCodeGoModelIDs to return sorted slice, got %v", ids)
	}
	// Mutating returned IDs slice must not affect subsequent calls.
	origFirst := ids[0]
	ids[0] = "tampered"
	if again := openaicompat.OpenCodeGoModelIDs(); again[0] != origFirst {
		t.Fatalf("OpenCodeGoModelIDs leaked mutable slice: got %q, want %q", again[0], origFirst)
	}

	cases := []struct {
		id       string
		proto    openaicompat.OpenCodeGoProtocol
		url      string
		structOK bool
	}{
		{"claude-haiku-5-5", openaicompat.OpenCodeGoProtocolMessages, openaicompat.OpenCodeGoAnthropicBaseURL, true},
		{"qwen3.8-flash", openaicompat.OpenCodeGoProtocolMessages, openaicompat.OpenCodeGoAnthropicBaseURL, true},
		{"minimax-m3", openaicompat.OpenCodeGoProtocolMessages, openaicompat.OpenCodeGoAnthropicBaseURL, false},
		{"glm-5.3", openaicompat.OpenCodeGoProtocolChatCompletions, openaicompat.OpenCodeGoOpenAIBaseURL, true},
		{"kimi-k3", openaicompat.OpenCodeGoProtocolChatCompletions, openaicompat.OpenCodeGoOpenAIBaseURL, true},
		{"deepseek-v4-pro", openaicompat.OpenCodeGoProtocolChatCompletions, openaicompat.OpenCodeGoOpenAIBaseURL, true},
		{"minimax-m3.1-flash", openaicompat.OpenCodeGoProtocolChatCompletions, openaicompat.OpenCodeGoOpenAIBaseURL, false},
		{"gpt-5.6-luna", openaicompat.OpenCodeGoProtocolResponses, openaicompat.OpenCodeGoOpenAIBaseURL, true},
		{"gemini-4-argon", openaicompat.OpenCodeGoProtocolGenerateContent, openaicompat.OpenCodeGoGoogleBaseURL, true},
	}
	for _, tc := range cases {
		m, ok := openaicompat.LookupOpenCodeGoModel(tc.id)
		if !ok {
			t.Fatalf("LookupOpenCodeGoModel(%q) not found", tc.id)
		}
		if m.Protocol != tc.proto || m.BaseURL != tc.url || m.StructuredOutput != tc.structOK {
			t.Errorf("model %s: got proto=%s url=%s struct=%v, want proto=%s url=%s struct=%v",
				tc.id, m.Protocol, m.BaseURL, m.StructuredOutput, tc.proto, tc.url, tc.structOK)
		}
	}
	if _, ok := openaicompat.LookupOpenCodeGoModel("nonexistent-model"); ok {
		t.Error("expected LookupOpenCodeGoModel(nonexistent) to return false")
	}
	// Mutating returned slices must not mutate catalog.
	m1, _ := openaicompat.LookupOpenCodeGoModel("claude-haiku-5-5")
	m1.ReasoningEffort[0] = "tampered"
	m2, _ := openaicompat.LookupOpenCodeGoModel("claude-haiku-5-5")
	if m2.ReasoningEffort[0] == "tampered" {
		t.Error("LookupOpenCodeGoModel leaked mutable slice reference")
	}

	pInf := openaicompat.OpenCodeGoInference(openaicompat.WithAPIKey("k"))
	if pInf.BaseURL() != openaicompat.OpenCodeGoOpenAIBaseURL {
		t.Errorf("OpenCodeGoInference BaseURL=%q, want %q", pInf.BaseURL(), openaicompat.OpenCodeGoOpenAIBaseURL)
	}
	caps, ok := openaicompat.OpenCodeGoChatCapabilities("minimax-m3.1-flash")
	if !ok || caps.NativeJSONSchema {
		t.Errorf("expected (NativeJSONSchema=false, true) for minimax-m3.1-flash, got (%+v, %v)", caps, ok)
	}
	capsGLM, ok := openaicompat.OpenCodeGoChatCapabilities("glm-5.3")
	if !ok || !capsGLM.NativeJSONSchema {
		t.Errorf("expected (NativeJSONSchema=true, true) for glm-5.3, got (%+v, %v)", capsGLM, ok)
	}
	// Non-chat-completions protocols, non-chat models, and unlisted IDs must report ok=false.
	for _, nonChat := range []string{"claude-haiku-5-5", "minimax-m3", "gpt-5.6-luna", "text-embedding-3-small", "jev-1.14", "nonexistent"} {
		if _, ok := openaicompat.OpenCodeGoChatCapabilities(nonChat); ok {
			t.Errorf("expected OpenCodeGoChatCapabilities(%q) ok=false", nonChat)
		}
	}
}
