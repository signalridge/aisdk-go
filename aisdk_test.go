package aisdk_test

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"runtime"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/signalridge/aisdk-go"
	"github.com/signalridge/aisdk-go/spec"
)

// mockLanguageModel is a deterministic in-memory spec.LanguageModel for unit tests.
type mockLanguageModel struct {
	provider   string
	modelID    string
	caps       spec.ModelCapabilities
	mu         sync.Mutex
	calls      []spec.CallOptions
	genFn      func(ctx context.Context, callIdx int, opts spec.CallOptions) (*spec.GenerateResult, error)
	streamFn   func(ctx context.Context, callIdx int, opts spec.CallOptions) (*spec.StreamResult, error)
	bodyClosed atomic.Int32
}

func (m *mockLanguageModel) SpecVersion() string                  { return spec.SpecVersionV4 }
func (m *mockLanguageModel) Provider() string                     { return m.provider }
func (m *mockLanguageModel) ModelID() string                      { return m.modelID }
func (m *mockLanguageModel) Capabilities() spec.ModelCapabilities { return m.caps }

func (m *mockLanguageModel) DoGenerate(ctx context.Context, opts spec.CallOptions) (*spec.GenerateResult, error) {
	m.mu.Lock()
	idx := len(m.calls)
	m.calls = append(m.calls, opts)
	m.mu.Unlock()
	return m.genFn(ctx, idx, opts)
}

func (m *mockLanguageModel) DoStream(ctx context.Context, opts spec.CallOptions) (*spec.StreamResult, error) {
	m.mu.Lock()
	idx := len(m.calls)
	m.calls = append(m.calls, opts)
	m.mu.Unlock()
	return m.streamFn(ctx, idx, opts)
}

func TestGenerateTextMultiStepToolsAndCost(t *testing.T) {
	type WeatherIn struct {
		City string `json:"city"`
	}
	type WeatherOut struct {
		City string `json:"city"`
		Temp int    `json:"temp"`
	}

	model := &mockLanguageModel{
		provider: "mock",
		modelID:  "m1",
		caps:     spec.ModelCapabilities{ToolCalling: true},
		genFn: func(_ context.Context, idx int, opts spec.CallOptions) (*spec.GenerateResult, error) {
			if idx == 0 {
				return &spec.GenerateResult{
					Content: spec.ContentParts{
						spec.ToolCallPart{ToolCallID: "c1", ToolName: "weather", Input: json.RawMessage(`{"city":"Tokyo"}`)},
						spec.ToolCallPart{ToolCallID: "c2", ToolName: "weather", Input: json.RawMessage(`{"city":"Osaka"}`)},
					},
					FinishReason: spec.FinishReasonToolCalls,
					Usage:        spec.Usage{InputTokens: 100, OutputTokens: 30, TotalTokens: 130},
				}, nil
			}
			// Verify tool results preserved deterministic order (c1 then c2).
			lastMsg := opts.Prompt[len(opts.Prompt)-1]
			if lastMsg.Role != spec.RoleTool || len(lastMsg.Content) != 2 {
				t.Fatalf("expected RoleTool with 2 results, got %+v", lastMsg)
			}
			r0 := lastMsg.Content[0].(spec.ToolResultPart)
			r1 := lastMsg.Content[1].(spec.ToolResultPart)
			if r0.ToolCallID != "c1" || r1.ToolCallID != "c2" {
				t.Fatalf("tool result order broken: %s, %s", r0.ToolCallID, r1.ToolCallID)
			}
			return &spec.GenerateResult{
				Content:      spec.ContentParts{spec.Text("Tokyo is 22C, Osaka is 24C.")},
				FinishReason: spec.FinishReasonStop,
				Usage:        spec.Usage{InputTokens: 200, OutputTokens: 20, TotalTokens: 220, CachedInputTokens: 50},
			}, nil
		},
	}

	weatherTool := aisdk.NewTool("weather", "Get city weather", func(_ context.Context, in WeatherIn) (WeatherOut, error) {
		temps := map[string]int{"Tokyo": 22, "Osaka": 24}
		return WeatherOut{City: in.City, Temp: temps[in.City]}, nil
	})

	var stepCount int
	var finished bool
	res, err := aisdk.GenerateText(context.Background(), model,
		aisdk.WithSystem("You are concise."),
		aisdk.WithPrompt("Weather in Tokyo and Osaka?"),
		aisdk.WithTools(weatherTool),
		aisdk.WithMaxSteps(4),
		aisdk.WithToolConcurrency(2),
		aisdk.WithOnStepFinish(func(aisdk.StepResult) { stepCount++ }),
		aisdk.WithOnFinish(func(*aisdk.GenerateTextResult) { finished = true }),
	)
	if err != nil {
		t.Fatalf("GenerateText error: %v", err)
	}
	if res.Text != "Tokyo is 22C, Osaka is 24C." {
		t.Errorf("unexpected text: %q", res.Text)
	}
	if len(res.Steps) != 2 || stepCount != 2 || !finished {
		t.Errorf("unexpected steps=%d stepCount=%d finished=%v", len(res.Steps), stepCount, finished)
	}
	if res.TotalUsage.InputTokens != 300 || res.TotalUsage.OutputTokens != 50 || res.TotalUsage.TotalTokens != 350 {
		t.Errorf("unexpected TotalUsage: %+v", res.TotalUsage)
	}

	cost := aisdk.CalculateCost(res.TotalUsage, aisdk.Pricing{
		InputPerMillion:       2.0,
		CachedInputPerMillion: 0.5,
		OutputPerMillion:      8.0,
	})
	if cost.TotalCost <= 0 {
		t.Errorf("expected positive cost, got %+v", cost)
	}
}

func TestStreamTextEarlyBreakClosesBodyAndNoGoroutineLeak(t *testing.T) {
	// Stabilize goroutine baseline.
	runtime.GC()
	time.Sleep(10 * time.Millisecond)
	before := runtime.NumGoroutine()

	model := &mockLanguageModel{
		provider: "mock",
		modelID:  "m1",
	}
	model.streamFn = func(_ context.Context, _ int, _ spec.CallOptions) (*spec.StreamResult, error) {
		seq := func(yield func(spec.StreamPart, error) bool) {
			parts := []spec.StreamPart{
				{Type: spec.StreamPartStreamStart},
				{Type: spec.StreamPartTextStart, ID: "t1"},
				{Type: spec.StreamPartTextDelta, ID: "t1", Delta: "chunk1"},
				{Type: spec.StreamPartTextDelta, ID: "t1", Delta: "chunk2"},
				{Type: spec.StreamPartTextDelta, ID: "t1", Delta: "chunk3"},
				{Type: spec.StreamPartTextEnd, ID: "t1"},
				{Type: spec.StreamPartFinish, FinishReason: spec.FinishReasonStop},
			}
			for _, p := range parts {
				if !yield(p, nil) {
					return
				}
			}
		}
		return spec.NewStreamResult(seq, spec.RequestMetadata{}, spec.ResponseMetadata{}, func() error {
			model.bodyClosed.Add(1)
			return nil
		}), nil
	}

	stream, err := aisdk.StreamText(context.Background(), model, aisdk.WithPrompt("hello"))
	if err != nil {
		t.Fatalf("StreamText failed: %v", err)
	}

	var got []string
	for delta, err := range stream.TextStream() {
		if err != nil {
			t.Fatalf("stream error: %v", err)
		}
		got = append(got, delta)
		break // early break!
	}

	if len(got) != 1 || got[0] != "chunk1" {
		t.Fatalf("unexpected chunks: %v", got)
	}
	if model.bodyClosed.Load() != 1 {
		t.Fatalf("expected underlying stream body to be closed immediately on early break, closes=%d", model.bodyClosed.Load())
	}

	runtime.GC()
	time.Sleep(10 * time.Millisecond)
	after := runtime.NumGoroutine()
	if after > before+1 {
		t.Fatalf("goroutine leak detected: before=%d after=%d", before, after)
	}
}

func TestGenerateObjectModesAndRepair(t *testing.T) {
	type Item struct {
		Name  string `json:"name"`
		Count int    `json:"count"`
	}

	t.Run("native schema auto", func(t *testing.T) {
		m := &mockLanguageModel{
			provider: "openai",
			modelID:  "gpt-4o",
			caps:     spec.ModelCapabilities{NativeJSONSchema: true},
			genFn: func(_ context.Context, _ int, opts spec.CallOptions) (*spec.GenerateResult, error) {
				if opts.ResponseFormat == nil || len(opts.ResponseFormat.Schema) == 0 {
					t.Fatal("expected ResponseFormat.Schema in NativeSchema mode")
				}
				return &spec.GenerateResult{
					Content:      spec.ContentParts{spec.Text(`{"name":"apple","count":3}`)},
					FinishReason: spec.FinishReasonStop,
				}, nil
			},
		}
		res, err := aisdk.GenerateObject[Item](context.Background(), m, aisdk.WithObjectPrompt("give item"))
		if err != nil {
			t.Fatalf("GenerateObject failed: %v", err)
		}
		if res.ModeUsed != aisdk.OutputModeNativeSchema || res.Object.Name != "apple" || res.Object.Count != 3 {
			t.Fatalf("unexpected result: %+v", res)
		}
	})

	t.Run("tool call fallback", func(t *testing.T) {
		m := &mockLanguageModel{
			provider: "anthropic",
			modelID:  "claude-3-5",
			caps:     spec.ModelCapabilities{ForcedToolChoice: true},
			genFn: func(_ context.Context, _ int, opts spec.CallOptions) (*spec.GenerateResult, error) {
				if opts.ToolChoice == nil || opts.ToolChoice.Type != spec.ToolChoiceTool {
					t.Fatal("expected forced ToolChoice in ToolCall mode")
				}
				return &spec.GenerateResult{
					Content: spec.ContentParts{
						spec.ToolCallPart{ToolCallID: "t1", ToolName: opts.ToolChoice.ToolName, Input: json.RawMessage(`{"name":"pear","count":2}`)},
					},
					FinishReason: spec.FinishReasonToolCalls,
				}, nil
			},
		}
		res, err := aisdk.GenerateObject[Item](context.Background(), m, aisdk.WithObjectPrompt("give item"))
		if err != nil {
			t.Fatalf("GenerateObject failed: %v", err)
		}
		if res.ModeUsed != aisdk.OutputModeToolCall || res.Object.Name != "pear" {
			t.Fatalf("unexpected result: %+v", res)
		}
	})

	t.Run("prompt json + jsonrepair when capabilities empty", func(t *testing.T) {
		m := &mockLanguageModel{
			provider: "custom",
			modelID:  "local",
			caps:     spec.ModelCapabilities{},
			genFn: func(_ context.Context, _ int, _ spec.CallOptions) (*spec.GenerateResult, error) {
				// Return fenced, malformed JSON with trailing comma & single quotes.
				return &spec.GenerateResult{
					Content:      spec.ContentParts{spec.Text("Sure!\n```json\n{name: 'banana', count: 5,}\n```")},
					FinishReason: spec.FinishReasonStop,
				}, nil
			},
		}
		res, err := aisdk.GenerateObject[Item](context.Background(), m, aisdk.WithObjectPrompt("give item"))
		if err != nil {
			t.Fatalf("GenerateObject failed: %v", err)
		}
		if res.ModeUsed != aisdk.OutputModePromptJSON || res.Object.Name != "banana" || res.Object.Count != 5 {
			t.Fatalf("unexpected result: %+v", res)
		}
	})

	t.Run("anthropic thinking avoids forced tool choice", func(t *testing.T) {
		m := &mockLanguageModel{
			provider: "anthropic",
			modelID:  "claude-3-7",
			caps:     spec.ModelCapabilities{ForcedToolChoice: true},
			genFn: func(_ context.Context, _ int, opts spec.CallOptions) (*spec.GenerateResult, error) {
				if opts.ToolChoice != nil {
					t.Fatal("must not use forced ToolChoice when Anthropic thinking is enabled")
				}
				return &spec.GenerateResult{
					Content:      spec.ContentParts{spec.Text(`{"name":"fig","count":1}`)},
					FinishReason: spec.FinishReasonStop,
				}, nil
			},
		}
		res, err := aisdk.GenerateObject[Item](context.Background(), m,
			aisdk.WithObjectPrompt("give item"),
			aisdk.WithObjectProviderOptions(spec.ProviderOptions{"anthropic": {"thinking": map[string]any{"type": "enabled"}}}),
		)
		if err != nil {
			t.Fatalf("GenerateObject failed: %v", err)
		}
		if res.ModeUsed != aisdk.OutputModePromptJSON {
			t.Fatalf("expected PromptJSON, got %s", res.ModeUsed)
		}
	})
}

func TestStreamObjectPartials(t *testing.T) {
	type Book struct {
		Title  string   `json:"title"`
		Topics []string `json:"topics"`
	}
	m := &mockLanguageModel{
		provider: "openai",
		modelID:  "gpt-4o",
		caps:     spec.ModelCapabilities{NativeJSONSchema: true},
		streamFn: func(_ context.Context, _ int, _ spec.CallOptions) (*spec.StreamResult, error) {
			seq := func(yield func(spec.StreamPart, error) bool) {
				deltas := []string{
					`{"title":"Go `,
					`Design","topics":["concur`,
					`rency","net"]}`,
				}
				for _, d := range deltas {
					if !yield(spec.StreamPart{Type: spec.StreamPartTextDelta, ID: "t1", Delta: d}, nil) {
						return
					}
				}
				yield(spec.StreamPart{Type: spec.StreamPartFinish, FinishReason: spec.FinishReasonStop}, nil)
			}
			return spec.NewStreamResult(seq, spec.RequestMetadata{}, spec.ResponseMetadata{}, nil), nil
		},
	}

	so, err := aisdk.StreamObject[Book](context.Background(), m, aisdk.WithObjectPrompt("book"))
	if err != nil {
		t.Fatalf("StreamObject failed: %v", err)
	}
	defer so.Close()

	var partials []*Book
	for p, err := range so.Partials() {
		if err != nil {
			t.Fatalf("partial error: %v", err)
		}
		partials = append(partials, p)
	}
	if len(partials) < 2 {
		t.Fatalf("expected incremental partials, got %d", len(partials))
	}
	final, err := so.Object()
	if err != nil {
		t.Fatalf("Object() failed: %v", err)
	}
	if final.Object.Title != "Go Design" || len(final.Object.Topics) != 2 {
		t.Fatalf("unexpected final object: %+v", final.Object)
	}
}

func TestStreamObjectPartialsWithFenceInString(t *testing.T) {
	type Ans struct {
		Answer string `json:"answer"`
		Title  string `json:"title"`
	}
	m := &mockLanguageModel{
		provider: "openai",
		modelID:  "gpt-4o",
		caps:     spec.ModelCapabilities{NativeJSONSchema: true},
		streamFn: func(_ context.Context, _ int, _ spec.CallOptions) (*spec.StreamResult, error) {
			seq := func(yield func(spec.StreamPart, error) bool) {
				deltas := []string{
					"{\"answer\":\"Use:\\n```go\\nfmt.",
					"Println(1)\\n```\\ndone\",",
					"\"title\":\"x\"}",
				}
				for _, d := range deltas {
					if !yield(spec.StreamPart{Type: spec.StreamPartTextDelta, ID: "t1", Delta: d}, nil) {
						return
					}
				}
				yield(spec.StreamPart{Type: spec.StreamPartFinish, FinishReason: spec.FinishReasonStop}, nil)
			}
			return spec.NewStreamResult(seq, spec.RequestMetadata{}, spec.ResponseMetadata{}, nil), nil
		},
	}
	so, err := aisdk.StreamObject[Ans](context.Background(), m, aisdk.WithObjectPrompt("a"))
	if err != nil {
		t.Fatal(err)
	}
	defer so.Close()
	var partials []*Ans
	for p, err := range so.Partials() {
		if err != nil {
			t.Fatalf("partial error: %v", err)
		}
		partials = append(partials, p)
	}
	if len(partials) < 3 {
		t.Fatalf("expected a partial per delta, got %d", len(partials))
	}
	if got := partials[0].Answer; got != "Use:\n```go\nfmt." {
		t.Fatalf("first partial corrupted: %q", got)
	}
	final, err := so.Object()
	if err != nil {
		t.Fatal(err)
	}
	if final.Object.Title != "x" {
		t.Fatalf("final: %+v", final.Object)
	}
}

func TestRetryPolicyBehavior(t *testing.T) {
	attempts := 0
	var delays []time.Duration

	m := &mockLanguageModel{
		provider: "openai",
		modelID:  "gpt-4o",
		genFn: func(_ context.Context, _ int, _ spec.CallOptions) (*spec.GenerateResult, error) {
			attempts++
			if attempts == 1 {
				return nil, &spec.RateLimitError{
					APIError:   &spec.APIError{Provider: "openai", StatusCode: 429, Retryable: true, Err: spec.ErrRateLimit},
					RetryAfter: 2 * time.Millisecond,
				}
			}
			if attempts == 2 {
				return nil, &spec.APIError{Provider: "openai", StatusCode: 503, Retryable: true, Err: spec.ErrOverloaded}
			}
			return &spec.GenerateResult{Content: spec.ContentParts{spec.Text("ok")}, FinishReason: spec.FinishReasonStop}, nil
		},
	}

	policy := aisdk.RetryPolicy{
		MaxRetries:      3,
		InitialDelay:    1 * time.Millisecond,
		MaxDelay:        10 * time.Millisecond,
		Multiplier:      2.0,
		Jitter:          false,
		HonorRetryAfter: true,
		OnRetry: func(ev aisdk.RetryEvent) {
			delays = append(delays, ev.Delay)
		},
	}

	res, err := aisdk.GenerateText(context.Background(), m, aisdk.WithPrompt("hi"), aisdk.WithRetryPolicy(policy))
	if err != nil {
		t.Fatalf("expected retry success, got %v", err)
	}
	if res.Text != "ok" || attempts != 3 || len(delays) != 2 {
		t.Fatalf("unexpected attempts=%d delays=%v text=%q", attempts, delays, res.Text)
	}
	if delays[0] != 2*time.Millisecond {
		t.Errorf("expected first delay to honor Retry-After=2ms, got %s", delays[0])
	}

	// Non-retryable AuthError fails immediately on attempt 1.
	authAttempts := 0
	authModel := &mockLanguageModel{
		provider: "openai",
		modelID:  "gpt-4o",
		genFn: func(_ context.Context, _ int, _ spec.CallOptions) (*spec.GenerateResult, error) {
			authAttempts++
			return nil, &spec.AuthError{APIError: &spec.APIError{StatusCode: 401, Err: spec.ErrAuth}}
		},
	}
	_, err = aisdk.GenerateText(context.Background(), authModel, aisdk.WithPrompt("hi"), aisdk.WithRetryPolicy(policy))
	if !errors.Is(err, spec.ErrAuth) || authAttempts != 1 {
		t.Fatalf("expected immediate AuthError after 1 attempt, got err=%v attempts=%d", err, authAttempts)
	}

	// Absurd Retry-After (> MaxRetryAfter) falls back to exponential backoff instead of clamping to MaxRetryAfter.
	var fallbackDelays []time.Duration
	bigAttempts := 0
	bigRAModel := &mockLanguageModel{
		provider: "openai",
		modelID:  "gpt-4o",
		genFn: func(_ context.Context, _ int, _ spec.CallOptions) (*spec.GenerateResult, error) {
			bigAttempts++
			if bigAttempts == 1 {
				return nil, &spec.RateLimitError{
					APIError:   &spec.APIError{Provider: "openai", StatusCode: 429, Retryable: true, Err: spec.ErrRateLimit},
					RetryAfter: 3600 * time.Second,
				}
			}
			return &spec.GenerateResult{Content: spec.ContentParts{spec.Text("recovered")}, FinishReason: spec.FinishReasonStop}, nil
		},
	}
	fallbackPolicy := aisdk.RetryPolicy{
		MaxRetries:      2,
		InitialDelay:    1 * time.Millisecond,
		MaxDelay:        10 * time.Millisecond,
		Multiplier:      2.0,
		Jitter:          false,
		HonorRetryAfter: true,
		MaxRetryAfter:   60 * time.Second,
		OnRetry: func(ev aisdk.RetryEvent) {
			fallbackDelays = append(fallbackDelays, ev.Delay)
		},
	}
	res2, err := aisdk.GenerateText(context.Background(), bigRAModel, aisdk.WithPrompt("hi"), aisdk.WithRetryPolicy(fallbackPolicy))
	if err != nil || res2.Text != "recovered" {
		t.Fatalf("expected fallback retry success, got res=%+v err=%v", res2, err)
	}
	if len(fallbackDelays) != 1 || fallbackDelays[0] != 1*time.Millisecond {
		t.Fatalf("expected Retry-After > MaxRetryAfter to fall back to InitialDelay (1ms), got %v", fallbackDelays)
	}
}

func TestMiddlewareExtractReasoningAndComposition(t *testing.T) {
	var order []string
	m1 := aisdk.LanguageModelMiddleware{
		Name: "m1",
		TransformParams: func(_ context.Context, _ aisdk.CallType, opts spec.CallOptions, _ spec.LanguageModel) (spec.CallOptions, error) {
			order = append(order, "m1")
			return opts, nil
		},
	}
	m2 := aisdk.LanguageModelMiddleware{
		Name: "m2",
		TransformParams: func(_ context.Context, _ aisdk.CallType, opts spec.CallOptions, _ spec.LanguageModel) (spec.CallOptions, error) {
			order = append(order, "m2")
			return opts, nil
		},
	}

	base := &mockLanguageModel{
		provider: "deepseek",
		modelID:  "r1",
		genFn: func(_ context.Context, _ int, opts spec.CallOptions) (*spec.GenerateResult, error) {
			if opts.Temperature == nil || *opts.Temperature != 0.2 {
				t.Errorf("DefaultSettingsMiddleware did not apply temperature=0.2")
			}
			return &spec.GenerateResult{
				Content:      spec.ContentParts{spec.Text("<think>step 1</think>Final answer.")},
				FinishReason: spec.FinishReasonStop,
			}, nil
		},
		streamFn: func(_ context.Context, _ int, _ spec.CallOptions) (*spec.StreamResult, error) {
			// Split <think> and </think> across tiny chunks to verify streaming tag state machine.
			raw := "<think>plan here</think>Hello!"
			seq := func(yield func(spec.StreamPart, error) bool) {
				yield(spec.StreamPart{Type: spec.StreamPartTextStart, ID: "t1"}, nil)
				for i := 0; i < len(raw); i += 2 {
					end := min(i+2, len(raw))
					if !yield(spec.StreamPart{Type: spec.StreamPartTextDelta, ID: "t1", Delta: raw[i:end]}, nil) {
						return
					}
				}
				yield(spec.StreamPart{Type: spec.StreamPartTextEnd, ID: "t1"}, nil)
				yield(spec.StreamPart{Type: spec.StreamPartFinish, FinishReason: spec.FinishReasonStop}, nil)
			}
			return spec.NewStreamResult(seq, spec.RequestMetadata{}, spec.ResponseMetadata{}, nil), nil
		},
	}

	temp := 0.2
	wrapped := aisdk.WrapLanguageModel(
		base,
		m1,
		m2,
		aisdk.DefaultSettingsMiddleware(spec.CallOptions{Temperature: &temp}),
		aisdk.ExtractReasoningMiddleware("think"),
	)

	res, err := aisdk.GenerateText(context.Background(), wrapped, aisdk.WithPrompt("hi"))
	if err != nil {
		t.Fatalf("GenerateText failed: %v", err)
	}
	if strings.Join(order, ",") != "m1,m2" {
		t.Errorf("unexpected middleware order: %v", order)
	}
	if res.Reasoning != "step 1" || res.Text != "Final answer." {
		t.Errorf("unexpected extracted reasoning=%q text=%q", res.Reasoning, res.Text)
	}

	sr, err := aisdk.StreamText(context.Background(), wrapped, aisdk.WithPrompt("hi"))
	if err != nil {
		t.Fatalf("StreamText failed: %v", err)
	}
	streamRes, err := sr.Result()
	if err != nil {
		t.Fatalf("stream Result failed: %v", err)
	}
	if streamRes.Reasoning != "plan here" || streamRes.Text != "Hello!" {
		t.Errorf("unexpected streamed reasoning=%q text=%q", streamRes.Reasoning, streamRes.Text)
	}

	// SimulateStreamingMiddleware
	sim := aisdk.WrapLanguageModel(base, aisdk.DefaultSettingsMiddleware(spec.CallOptions{Temperature: &temp}), aisdk.SimulateStreamingMiddleware())
	simStream, err := aisdk.StreamText(context.Background(), sim, aisdk.WithPrompt("hi"))
	if err != nil {
		t.Fatalf("simulated stream failed: %v", err)
	}
	simRes, err := simStream.Result()
	if err != nil || simRes.Text != "<think>step 1</think>Final answer." {
		t.Fatalf("unexpected simulated stream result: %+v err=%v", simRes, err)
	}
}

type mockEmbedModel struct {
	maxBatch int
	parallel bool
	calls    atomic.Int32
	fn       func(context.Context, spec.EmbedOptions) (*spec.EmbedResult, error)
}

func (m *mockEmbedModel) SpecVersion() string         { return spec.SpecVersionV4 }
func (m *mockEmbedModel) Provider() string            { return "mock" }
func (m *mockEmbedModel) ModelID() string             { return "embed-1" }
func (m *mockEmbedModel) MaxEmbeddingsPerCall() int   { return m.maxBatch }
func (m *mockEmbedModel) SupportsParallelCalls() bool { return m.parallel }
func (m *mockEmbedModel) DoEmbed(ctx context.Context, opts spec.EmbedOptions) (*spec.EmbedResult, error) {
	m.calls.Add(1)
	if m.fn != nil {
		return m.fn(ctx, opts)
	}
	embs := make([][]float64, len(opts.Values))
	for i, v := range opts.Values {
		embs[i] = []float64{float64(len(v))}
	}
	return &spec.EmbedResult{Embeddings: embs, Usage: spec.EmbedUsage{Tokens: len(opts.Values) * 2}}, nil
}

type mockRerankModel struct {
	fn func(context.Context, spec.RerankOptions) (*spec.RerankResult, error)
}

func (mockRerankModel) SpecVersion() string { return spec.SpecVersionV4 }
func (mockRerankModel) Provider() string    { return "mock" }
func (mockRerankModel) ModelID() string     { return "rerank-1" }
func (m mockRerankModel) DoRerank(ctx context.Context, opts spec.RerankOptions) (*spec.RerankResult, error) {
	if m.fn != nil {
		return m.fn(ctx, opts)
	}
	// Deliberately return unsorted scores to verify aisdk.Rerank sorts descending and populates documents.
	return &spec.RerankResult{
		Ranking: []spec.RankedResult{
			{Index: 0, RelevanceScore: 0.2},
			{Index: 1, RelevanceScore: 0.9},
		},
		Usage: spec.RerankUsage{TotalTokens: 12},
	}, nil
}

func TestEmbedManyBatchingAndRerank(t *testing.T) {
	em := &mockEmbedModel{maxBatch: 2, parallel: true}
	single, err := aisdk.Embed(context.Background(), em, "hello")
	if err != nil || len(single.Embedding) != 1 || single.Embedding[0] != 5 {
		t.Fatalf("Embed failed: %+v err=%v", single, err)
	}

	em.calls.Store(0)
	many, err := aisdk.EmbedMany(context.Background(), em, []string{"a", "bb", "ccc", "dddd", "eeeee"})
	if err != nil {
		t.Fatalf("EmbedMany failed: %v", err)
	}
	if em.calls.Load() != 3 || len(many.Embeddings) != 5 || many.Embeddings[4][0] != 5 || many.Usage.Tokens != 10 {
		t.Fatalf("unexpected EmbedMany: calls=%d len=%d usage=%+v", em.calls.Load(), len(many.Embeddings), many.Usage)
	}

	rr, err := aisdk.RerankStrings(context.Background(), mockRerankModel{}, "capital", []string{"carrots", "Paris"})
	if err != nil {
		t.Fatalf("RerankStrings failed: %v", err)
	}
	if len(rr.Ranking) != 2 || rr.Ranking[0].Index != 1 || rr.RerankedDocuments[0].Text != "Paris" {
		t.Fatalf("unexpected rerank result: %+v", rr)
	}
}

type mockProvider struct{ id string }

func (p mockProvider) ProviderID() string { return p.id }
func (p mockProvider) LanguageModel(id string) (spec.LanguageModel, error) {
	return &mockLanguageModel{provider: p.id, modelID: id}, nil
}
func (p mockProvider) EmbeddingModel(id string) (spec.EmbeddingModel, error) {
	return &mockEmbedModel{}, nil
}
func (p mockProvider) RerankingModel(id string) (spec.RerankingModel, error) {
	return mockRerankModel{}, nil
}
func (p mockProvider) ImageModel(id string) (spec.ImageModel, error) {
	return nil, &spec.UnsupportedFeatureError{Provider: p.id, Feature: "image"}
}
func (p mockProvider) SpeechModel(id string) (spec.SpeechModel, error) {
	return nil, &spec.UnsupportedFeatureError{Provider: p.id, Feature: "speech"}
}
func (p mockProvider) TranscriptionModel(id string) (spec.TranscriptionModel, error) {
	return nil, &spec.UnsupportedFeatureError{Provider: p.id, Feature: "transcription"}
}

func TestRegistryResolutionAndAliases(t *testing.T) {
	reg := aisdk.NewRegistry(
		aisdk.WithProvider(mockProvider{id: "openai"}),
		aisdk.WithProvider(mockProvider{id: "ollama"}),
		aisdk.WithAliases(map[string]string{
			"fast":  "openai:gpt-4o-mini",
			"loopA": "loopB",
			"loopB": "loopA",
		}),
	)

	m1, err := reg.LanguageModel("ollama:qwen3:8b")
	if err != nil || m1.Provider() != "ollama" || m1.ModelID() != "qwen3:8b" {
		t.Fatalf("multi-colon Ollama ID failed: m=%v err=%v", m1, err)
	}

	m2, err := reg.LanguageModel("fast")
	if err != nil || m2.Provider() != "openai" || m2.ModelID() != "gpt-4o-mini" {
		t.Fatalf("alias resolution failed: m=%v err=%v", m2, err)
	}

	if _, err := reg.LanguageModel("loopA"); !errors.Is(err, spec.ErrInvalidRequest) {
		t.Fatalf("expected cyclic alias error, got %v", err)
	}
	if _, err := reg.LanguageModel("missing:m1"); !errors.Is(err, spec.ErrModelNotFound) {
		t.Fatalf("expected ErrModelNotFound, got %v", err)
	}
	if _, err := reg.ImageModel("openai:dall-e-3"); !errors.Is(err, spec.ErrUnsupportedFeature) {
		t.Fatalf("expected ErrUnsupportedFeature, got %v", err)
	}
	if _, err := reg.EmbeddingModel("openai:e1"); err != nil {
		t.Fatalf("EmbeddingModel failed: %v", err)
	}
	if _, err := reg.RerankingModel("openai:r1"); err != nil {
		t.Fatalf("RerankingModel failed: %v", err)
	}
	if _, err := reg.SpeechModel("openai:s1"); !errors.Is(err, spec.ErrUnsupportedFeature) {
		t.Fatalf("expected ErrUnsupportedFeature, got %v", err)
	}
	if _, err := reg.TranscriptionModel("openai:t1"); !errors.Is(err, spec.ErrUnsupportedFeature) {
		t.Fatalf("expected ErrUnsupportedFeature, got %v", err)
	}
	reg.Register("custom", mockProvider{id: "custom"})
	reg.RegisterAlias("alias1", "custom:m1")
	if m, err := reg.LanguageModel("alias1"); err != nil || m.ModelID() != "m1" {
		t.Fatalf("Register/RegisterAlias failed: %v %v", m, err)
	}
}

type mockMediaModels struct{}

func (mockMediaModels) SpecVersion() string   { return spec.SpecVersionV4 }
func (mockMediaModels) Provider() string      { return "mock" }
func (mockMediaModels) ModelID() string       { return "media-1" }
func (mockMediaModels) MaxImagesPerCall() int { return 4 }
func (mockMediaModels) DoGenerateImage(_ context.Context, opts spec.ImageOptions) (*spec.ImageResult, error) {
	return &spec.ImageResult{Images: []spec.GeneratedImage{{Data: []byte(opts.Prompt), MediaType: "image/png"}}}, nil
}
func (mockMediaModels) DoGenerateSpeech(_ context.Context, opts spec.SpeechOptions) (*spec.SpeechResult, error) {
	return &spec.SpeechResult{Audio: []byte(opts.Text), MediaType: "audio/mpeg"}, nil
}
func (mockMediaModels) DoTranscribe(_ context.Context, opts spec.TranscriptionOptions) (*spec.TranscriptionResult, error) {
	return &spec.TranscriptionResult{Text: string(opts.Audio), Language: opts.Language}, nil
}

func TestMediaWrappersObserveAndPrepareStep(t *testing.T) {
	mm := mockMediaModels{}
	imgRes, err := aisdk.GenerateImage(context.Background(), mm, "cat", aisdk.WithImageCount(1), aisdk.WithImageSize("512x512"), aisdk.WithImageAspectRatio("1:1"), aisdk.WithImageSeed(7))
	if err != nil || len(imgRes.Images) != 1 || string(imgRes.Images[0].Data) != "cat" {
		t.Fatalf("GenerateImage failed: %+v err=%v", imgRes, err)
	}
	spRes, err := aisdk.GenerateSpeech(context.Background(), mm, "hello", aisdk.WithSpeechVoice("alloy"), aisdk.WithSpeechOutputFormat("mp3"), aisdk.WithSpeechSpeed(1.0), aisdk.WithSpeechLanguage("en"))
	if err != nil || string(spRes.Audio) != "hello" {
		t.Fatalf("GenerateSpeech failed: %+v err=%v", spRes, err)
	}
	trRes, err := aisdk.Transcribe(context.Background(), mm, []byte("spoken"), "audio/wav", aisdk.WithTranscriptionFilename("a.wav"), aisdk.WithTranscriptionLanguage("en"), aisdk.WithTranscriptionPrompt("ctx"))
	if err != nil || trRes.Text != "spoken" {
		t.Fatalf("Transcribe failed: %+v err=%v", trRes, err)
	}

	// ObserveMiddleware + PrepareStep + StopWhen(HasToolCall / StepCountIs)
	var beforeCalls, afterCalls, streamParts int
	base := &mockLanguageModel{
		provider: "mock",
		modelID:  "m1",
		genFn: func(_ context.Context, _ int, opts spec.CallOptions) (*spec.GenerateResult, error) {
			return &spec.GenerateResult{
				Content:      spec.ContentParts{spec.Text("ok")},
				FinishReason: spec.FinishReasonStop,
			}, nil
		},
		streamFn: func(_ context.Context, _ int, _ spec.CallOptions) (*spec.StreamResult, error) {
			seq := func(yield func(spec.StreamPart, error) bool) {
				yield(spec.StreamPart{Type: spec.StreamPartTextDelta, Delta: "hi"}, nil)
				yield(spec.StreamPart{Type: spec.StreamPartFinish, FinishReason: spec.FinishReasonStop}, nil)
			}
			return spec.NewStreamResult(seq, spec.RequestMetadata{}, spec.ResponseMetadata{}, nil), nil
		},
	}
	obs := aisdk.WrapLanguageModel(base, aisdk.ObserveMiddleware(aisdk.ObserveHooks{
		BeforeCall:    func(context.Context, aisdk.CallType, spec.LanguageModel, spec.CallOptions) { beforeCalls++ },
		AfterGenerate: func(context.Context, spec.LanguageModel, *spec.GenerateResult, error) { afterCalls++ },
		OnStreamPart:  func(context.Context, spec.LanguageModel, spec.StreamPart) { streamParts++ },
	}))
	_, err = aisdk.GenerateText(context.Background(), obs,
		aisdk.WithPrompt("p"),
		aisdk.WithMaxOutputTokens(64),
		aisdk.WithTemperature(0.5),
		aisdk.WithTopP(0.9),
		aisdk.WithTopK(40),
		aisdk.WithPresencePenalty(0.1),
		aisdk.WithFrequencyPenalty(0.1),
		aisdk.WithStopSequences("END"),
		aisdk.WithSeed(42),
		aisdk.WithHeaders(map[string]string{"X-Test": "1"}),
		aisdk.WithPrepareStep(func(_ context.Context, sc aisdk.StepContext) (*aisdk.StepOverride, error) {
			return &aisdk.StepOverride{Messages: sc.Messages}, nil
		}),
		aisdk.WithStopWhen(aisdk.StepCountIs(1), aisdk.HasToolCall("never")),
	)
	if err != nil {
		t.Fatalf("Observe GenerateText failed: %v", err)
	}
	st, err := aisdk.StreamText(context.Background(), obs, aisdk.WithPrompt("p"))
	if err != nil {
		t.Fatalf("Observe StreamText failed: %v", err)
	}
	if _, err := st.Result(); err != nil {
		t.Fatalf("Observe StreamText Result failed: %v", err)
	}
	if beforeCalls != 2 || afterCalls != 1 || streamParts < 2 {
		t.Fatalf("unexpected observe counts: before=%d after=%d parts=%d", beforeCalls, afterCalls, streamParts)
	}
}

func TestEdgePathsAndErrorCoverage(t *testing.T) {
	// GenerateObject with RepairText hook and failure -> NoObjectGeneratedError
	type Box struct {
		Val int `json:"val"`
	}
	badModel := &mockLanguageModel{
		provider: "mock",
		modelID:  "m1",
		caps:     spec.ModelCapabilities{NativeJSONSchema: true},
		genFn: func(_ context.Context, _ int, _ spec.CallOptions) (*spec.GenerateResult, error) {
			return &spec.GenerateResult{Content: spec.ContentParts{spec.Text("not json at all")}, FinishReason: spec.FinishReasonStop}, nil
		},
	}
	res, err := aisdk.GenerateObject[Box](context.Background(), badModel,
		aisdk.WithObjectPrompt("box"),
		aisdk.WithSchemaName("box"),
		aisdk.WithSchemaDescription("a box"),
		aisdk.WithStrictSchema(true),
		aisdk.WithRepairJSON(true),
		aisdk.WithRepairText(func(_ context.Context, _ string, _ error) (string, error) {
			return `{"val":42}`, nil
		}),
	)
	if err != nil || res.Object.Val != 42 {
		t.Fatalf("RepairText hook failed: res=%+v err=%v", res, err)
	}

	_, err = aisdk.GenerateObject[Box](context.Background(), badModel,
		aisdk.WithObjectPrompt("box"),
		aisdk.WithRepairJSON(false),
	)
	if !errors.Is(err, spec.ErrNoObjectGenerated) {
		t.Fatalf("expected ErrNoObjectGenerated, got %v", err)
	}

	// StreamObject in ToolCall mode
	tcStreamModel := &mockLanguageModel{
		provider: "anthropic",
		modelID:  "c",
		caps:     spec.ModelCapabilities{ForcedToolChoice: true},
		streamFn: func(_ context.Context, _ int, _ spec.CallOptions) (*spec.StreamResult, error) {
			seq := func(yield func(spec.StreamPart, error) bool) {
				yield(spec.StreamPart{Type: spec.StreamPartToolInputStart, ToolCallID: "t1", ToolName: "out"}, nil)
				yield(spec.StreamPart{Type: spec.StreamPartToolInputDelta, ToolCallID: "t1", Delta: `{"val":`}, nil)
				yield(spec.StreamPart{Type: spec.StreamPartToolInputDelta, ToolCallID: "t1", Delta: `9}`}, nil)
				yield(spec.StreamPart{Type: spec.StreamPartFinish, FinishReason: spec.FinishReasonToolCalls}, nil)
			}
			return spec.NewStreamResult(seq, spec.RequestMetadata{}, spec.ResponseMetadata{}, nil), nil
		},
	}
	so, err := aisdk.StreamObject[Box](context.Background(), tcStreamModel,
		aisdk.WithObjectPrompt("box"),
		aisdk.WithOutputMode(aisdk.OutputModeToolCall),
		aisdk.WithObjectToolName("out"),
	)
	if err != nil {
		t.Fatalf("StreamObject ToolCall failed: %v", err)
	}
	objRes, err := so.Object()
	if err != nil || objRes.Object.Val != 9 {
		t.Fatalf("StreamObject Object() failed: res=%+v err=%v", objRes, err)
	}

	// Retry deadline short-circuit
	dctx, cancel := context.WithTimeout(context.Background(), 5*time.Millisecond)
	defer cancel()
	rlModel := &mockLanguageModel{
		provider: "openai",
		modelID:  "m",
		genFn: func(_ context.Context, _ int, _ spec.CallOptions) (*spec.GenerateResult, error) {
			return nil, &spec.RateLimitError{
				APIError:   &spec.APIError{StatusCode: 429, Retryable: true, Err: spec.ErrRateLimit},
				RetryAfter: 10 * time.Second,
			}
		},
	}
	start := time.Now()
	_, err = aisdk.GenerateText(dctx, rlModel, aisdk.WithPrompt("hi"), aisdk.WithMaxRetries(2))
	if !errors.Is(err, spec.ErrRateLimit) || time.Since(start) > 100*time.Millisecond {
		t.Fatalf("expected fast fail on RetryAfter > deadline, err=%v elapsed=%s", err, time.Since(start))
	}

	// Nil model validation errors
	if _, err := aisdk.GenerateText(context.Background(), nil); !errors.Is(err, spec.ErrInvalidRequest) {
		t.Error("expected ErrInvalidRequest for nil LanguageModel")
	}
	if _, err := aisdk.StreamText(context.Background(), nil); !errors.Is(err, spec.ErrInvalidRequest) {
		t.Error("expected ErrInvalidRequest for nil StreamText model")
	}
	if _, err := aisdk.GenerateObject[Box](context.Background(), nil); !errors.Is(err, spec.ErrInvalidRequest) {
		t.Error("expected ErrInvalidRequest for nil GenerateObject model")
	}
	if _, err := aisdk.StreamObject[Box](context.Background(), nil); !errors.Is(err, spec.ErrInvalidRequest) {
		t.Error("expected ErrInvalidRequest for nil StreamObject model")
	}
	if _, err := aisdk.Embed(context.Background(), nil, "x"); !errors.Is(err, spec.ErrInvalidRequest) {
		t.Error("expected ErrInvalidRequest for nil Embed model")
	}
	if _, err := aisdk.EmbedMany(context.Background(), nil, []string{"x"}); !errors.Is(err, spec.ErrInvalidRequest) {
		t.Error("expected ErrInvalidRequest for nil EmbedMany model")
	}
	if _, err := aisdk.RerankStrings(context.Background(), nil, "q", []string{"d"}); !errors.Is(err, spec.ErrInvalidRequest) {
		t.Error("expected ErrInvalidRequest for nil Rerank model")
	}
	if _, err := aisdk.GenerateImage(context.Background(), nil, "p"); !errors.Is(err, spec.ErrInvalidRequest) {
		t.Error("expected ErrInvalidRequest for nil Image model")
	}
	if _, err := aisdk.GenerateSpeech(context.Background(), nil, "t"); !errors.Is(err, spec.ErrInvalidRequest) {
		t.Error("expected ErrInvalidRequest for nil Speech model")
	}
	if _, err := aisdk.Transcribe(context.Background(), nil, []byte("a"), "audio/wav"); !errors.Is(err, spec.ErrInvalidRequest) {
		t.Error("expected ErrInvalidRequest for nil Transcription model")
	}

	// Tool error fed back to model in GenerateText
	errTool := aisdk.NewTool("failer", "fails", func(_ context.Context, _ struct{}) (string, error) {
		return "", errors.New("tool exploded")
	})
	toolErrModel := &mockLanguageModel{
		provider: "mock",
		modelID:  "m",
		genFn: func(_ context.Context, idx int, opts spec.CallOptions) (*spec.GenerateResult, error) {
			if idx == 0 {
				return &spec.GenerateResult{
					Content:      spec.ContentParts{spec.ToolCallPart{ToolCallID: "tc1", ToolName: "failer", Input: json.RawMessage(`{}`)}},
					FinishReason: spec.FinishReasonToolCalls,
				}, nil
			}
			last := opts.Prompt[len(opts.Prompt)-1]
			tr := last.Content[0].(spec.ToolResultPart)
			if !tr.IsError {
				t.Error("expected tool error IsError=true")
			}
			return &spec.GenerateResult{Content: spec.ContentParts{spec.Text("recovered")}, FinishReason: spec.FinishReasonStop}, nil
		},
	}
	recRes, err := aisdk.GenerateText(context.Background(), toolErrModel,
		aisdk.WithPrompt("run"),
		aisdk.WithTools(errTool),
		aisdk.WithMaxSteps(3),
	)
	if err != nil || recRes.Text != "recovered" {
		t.Fatalf("tool error recovery failed: res=%+v err=%v", recRes, err)
	}
}

func TestStopWhenWithoutMaxStepsSingleStepToolsAndMixedTools(t *testing.T) {
	type In struct {
		X int `json:"x"`
	}
	type Out struct {
		Y int `json:"y"`
	}

	// 1. WithStopWhen(StepCountIs(3)) works WITHOUT WithMaxSteps (both GenerateText and StreamText).
	var executed int
	doubleTool := aisdk.NewTool("double", "double x", func(_ context.Context, in In) (Out, error) {
		executed++
		return Out{Y: in.X * 2}, nil
	})
	mStopWhen := &mockLanguageModel{
		provider: "mock",
		modelID:  "m",
		genFn: func(_ context.Context, idx int, _ spec.CallOptions) (*spec.GenerateResult, error) {
			if idx == 0 {
				return &spec.GenerateResult{
					Content:      spec.ContentParts{spec.ToolCallPart{ToolCallID: "c1", ToolName: "double", Input: json.RawMessage(`{"x":5}`)}},
					FinishReason: spec.FinishReasonToolCalls,
				}, nil
			}
			return &spec.GenerateResult{
				Content:      spec.ContentParts{spec.Text("result is 10")},
				FinishReason: spec.FinishReasonStop,
			}, nil
		},
		streamFn: func(_ context.Context, idx int, _ spec.CallOptions) (*spec.StreamResult, error) {
			seq := func(yield func(spec.StreamPart, error) bool) {
				if idx == 0 {
					yield(spec.StreamPart{Type: spec.StreamPartToolCall, ToolCallID: "c1", ToolName: "double", ToolInput: json.RawMessage(`{"x":6}`)}, nil)
					yield(spec.StreamPart{Type: spec.StreamPartFinish, FinishReason: spec.FinishReasonToolCalls}, nil)
					return
				}
				yield(spec.StreamPart{Type: spec.StreamPartTextDelta, ID: "t0", Delta: "result is 12"}, nil)
				yield(spec.StreamPart{Type: spec.StreamPartFinish, FinishReason: spec.FinishReasonStop}, nil)
			}
			return spec.NewStreamResult(seq, spec.RequestMetadata{}, spec.ResponseMetadata{}, nil), nil
		},
	}

	res, err := aisdk.GenerateText(context.Background(), mStopWhen,
		aisdk.WithPrompt("double 5"),
		aisdk.WithTools(doubleTool),
		aisdk.WithStopWhen(aisdk.StepCountIs(3)),
	)
	if err != nil {
		t.Fatalf("GenerateText with StopWhen only failed: %v", err)
	}
	if len(res.Steps) != 2 || executed != 1 || res.Text != "result is 10" {
		t.Fatalf("StopWhen without MaxSteps broken: steps=%d executed=%d text=%q", len(res.Steps), executed, res.Text)
	}

	mStopWhen.calls = nil
	executed = 0
	st, err := aisdk.StreamText(context.Background(), mStopWhen,
		aisdk.WithPrompt("double 6"),
		aisdk.WithTools(doubleTool),
		aisdk.WithStopWhen(aisdk.StepCountIs(3)),
	)
	if err != nil {
		t.Fatalf("StreamText with StopWhen only failed: %v", err)
	}
	sRes, err := st.Result()
	if err != nil || len(sRes.Steps) != 2 || executed != 1 || sRes.Text != "result is 12" {
		t.Fatalf("StreamText StopWhen without MaxSteps broken: steps=%d executed=%d text=%q err=%v", len(sRes.Steps), executed, sRes.Text, err)
	}

	// 2. Default 1-step call executes client tools on step 0 and does NOT invoke step 1.
	executed = 0
	mStopWhen.calls = nil
	res1, err := aisdk.GenerateText(context.Background(), mStopWhen,
		aisdk.WithPrompt("double 5"),
		aisdk.WithTools(doubleTool),
	)
	if err != nil {
		t.Fatalf("1-step GenerateText failed: %v", err)
	}
	if len(res1.Steps) != 1 || executed != 1 || len(res1.ToolResults) != 1 {
		t.Fatalf("default 1-step call must execute client tools: steps=%d executed=%d results=%d", len(res1.Steps), executed, len(res1.ToolResults))
	}
	if len(res1.ResponseMessages) != 2 || res1.ResponseMessages[1].Role != spec.RoleTool {
		t.Fatalf("expected RoleAssistant + RoleTool response messages, got %+v", res1.ResponseMessages)
	}

	// 3. Mixed executable (Execute != nil) + client-handled (Execute == nil) tool calls:
	// executes server tool, records its result, and HALTS before starting step 2.
	step2Called := false
	executed = 0
	mMixed := &mockLanguageModel{
		provider: "mock",
		modelID:  "m",
		genFn: func(_ context.Context, idx int, _ spec.CallOptions) (*spec.GenerateResult, error) {
			if idx > 0 {
				step2Called = true
			}
			return &spec.GenerateResult{
				Content: spec.ContentParts{
					spec.ToolCallPart{ToolCallID: "c_exec", ToolName: "double", Input: json.RawMessage(`{"x":3}`)},
					spec.ToolCallPart{ToolCallID: "c_client", ToolName: "ask_user", Input: json.RawMessage(`{"q":"ok?"}`)},
				},
				FinishReason: spec.FinishReasonToolCalls,
			}, nil
		},
		streamFn: func(_ context.Context, idx int, _ spec.CallOptions) (*spec.StreamResult, error) {
			if idx > 0 {
				step2Called = true
			}
			seq := func(yield func(spec.StreamPart, error) bool) {
				yield(spec.StreamPart{Type: spec.StreamPartToolCall, ToolCallID: "c_exec", ToolName: "double", ToolInput: json.RawMessage(`{"x":3}`)}, nil)
				yield(spec.StreamPart{Type: spec.StreamPartToolCall, ToolCallID: "c_client", ToolName: "ask_user", ToolInput: json.RawMessage(`{"q":"ok?"}`)}, nil)
				yield(spec.StreamPart{Type: spec.StreamPartFinish, FinishReason: spec.FinishReasonToolCalls}, nil)
			}
			return spec.NewStreamResult(seq, spec.RequestMetadata{}, spec.ResponseMetadata{}, nil), nil
		},
	}
	clientOnlyTool := aisdk.Tool{Name: "ask_user", Description: "ask client", InputSchema: json.RawMessage(`{"type":"object"}`)}
	mixedRes, err := aisdk.GenerateText(context.Background(), mMixed,
		aisdk.WithPrompt("mixed"),
		aisdk.WithTools(doubleTool, clientOnlyTool),
		aisdk.WithMaxSteps(5),
	)
	if err != nil {
		t.Fatalf("mixed GenerateText failed: %v", err)
	}
	if step2Called || len(mixedRes.Steps) != 1 || executed != 1 || len(mixedRes.ToolResults) != 1 {
		t.Fatalf("mixed tools must execute runnable tool and halt before step 2: step2Called=%v steps=%d exec=%d results=%d",
			step2Called, len(mixedRes.Steps), executed, len(mixedRes.ToolResults))
	}

	step2Called = false
	executed = 0
	mMixed.calls = nil
	mixedStream, err := aisdk.StreamText(context.Background(), mMixed,
		aisdk.WithPrompt("mixed"),
		aisdk.WithTools(doubleTool, clientOnlyTool),
		aisdk.WithMaxSteps(5),
	)
	if err != nil {
		t.Fatalf("mixed StreamText failed: %v", err)
	}
	mixedSRes, err := mixedStream.Result()
	if err != nil || step2Called || len(mixedSRes.Steps) != 1 || executed != 1 || len(mixedSRes.ToolResults) != 1 {
		t.Fatalf("mixed StreamText must halt before step 2: step2Called=%v steps=%d exec=%d results=%d err=%v",
			step2Called, len(mixedSRes.Steps), executed, len(mixedSRes.ToolResults), err)
	}
}

func TestExtractReasoningMiddlewareLifecycleAndMultiBlock(t *testing.T) {
	// 1. Leading <think>...</think> must NOT emit premature text-start before reasoning-start;
	// 2. Second <think>...</think> block must get its own balanced reasoning-start/delta/end (reasoning-1).
	raw := "<think>first</think>mid<think>second</think>tail"
	base := &mockLanguageModel{
		provider: "mock",
		modelID:  "m",
		streamFn: func(_ context.Context, _ int, _ spec.CallOptions) (*spec.StreamResult, error) {
			seq := func(yield func(spec.StreamPart, error) bool) {
				yield(spec.StreamPart{Type: spec.StreamPartTextStart, ID: "t0"}, nil)
				for i := 0; i < len(raw); i += 3 {
					end := min(i+3, len(raw))
					if !yield(spec.StreamPart{Type: spec.StreamPartTextDelta, ID: "t0", Delta: raw[i:end]}, nil) {
						return
					}
				}
				yield(spec.StreamPart{Type: spec.StreamPartTextEnd, ID: "t0"}, nil)
				yield(spec.StreamPart{Type: spec.StreamPartFinish, FinishReason: spec.FinishReasonStop}, nil)
			}
			return spec.NewStreamResult(seq, spec.RequestMetadata{}, spec.ResponseMetadata{}, nil), nil
		},
	}

	wrapped := aisdk.WrapLanguageModel(base, aisdk.ExtractReasoningMiddleware("think"))
	st, err := aisdk.StreamText(context.Background(), wrapped, aisdk.WithPrompt("hi"))
	if err != nil {
		t.Fatalf("StreamText failed: %v", err)
	}

	var events []string
	for p, sErr := range st.Parts() {
		if sErr != nil {
			t.Fatalf("stream err: %v", sErr)
		}
		switch p.Type {
		case spec.StreamPartReasoningStart, spec.StreamPartReasoningEnd, spec.StreamPartTextStart, spec.StreamPartTextEnd:
			events = append(events, string(p.Type)+":"+p.ID)
		}
	}
	want := []string{
		"reasoning-start:reasoning-0",
		"reasoning-end:reasoning-0",
		"text-start:t0",
		"text-end:t0",
		"reasoning-start:reasoning-1",
		"reasoning-end:reasoning-1",
		"text-start:text-1",
		"text-end:text-1",
	}
	if strings.Join(events, ",") != strings.Join(want, ",") {
		t.Fatalf("unbalanced ExtractReasoningMiddleware lifecycle:\ngot:  %v\nwant: %v", events, want)
	}

	// 3. Think-only stream followed by tool call must emit zero text-start/text-end events.
	thinkOnly := &mockLanguageModel{
		provider: "mock",
		modelID:  "m",
		streamFn: func(_ context.Context, _ int, _ spec.CallOptions) (*spec.StreamResult, error) {
			seq := func(yield func(spec.StreamPart, error) bool) {
				yield(spec.StreamPart{Type: spec.StreamPartTextStart, ID: "t0"}, nil)
				yield(spec.StreamPart{Type: spec.StreamPartTextDelta, ID: "t0", Delta: "<think>only thought</think>"}, nil)
				yield(spec.StreamPart{Type: spec.StreamPartTextEnd, ID: "t0"}, nil)
				yield(spec.StreamPart{Type: spec.StreamPartToolCall, ToolCallID: "c1", ToolName: "fn", ToolInput: json.RawMessage(`{}`)}, nil)
				yield(spec.StreamPart{Type: spec.StreamPartFinish, FinishReason: spec.FinishReasonToolCalls}, nil)
			}
			return spec.NewStreamResult(seq, spec.RequestMetadata{}, spec.ResponseMetadata{}, nil), nil
		},
	}
	st2, err := aisdk.StreamText(context.Background(), aisdk.WrapLanguageModel(thinkOnly, aisdk.ExtractReasoningMiddleware("think")), aisdk.WithPrompt("hi"))
	if err != nil {
		t.Fatalf("StreamText2 failed: %v", err)
	}
	for p, sErr := range st2.Parts() {
		if sErr != nil {
			t.Fatalf("stream2 err: %v", sErr)
		}
		if p.Type == spec.StreamPartTextStart || p.Type == spec.StreamPartTextEnd {
			t.Fatalf("think-only stream must not emit empty %s", p.Type)
		}
	}
}

func TestRerankAndEmbedManyValidation(t *testing.T) {
	// 1. Rerank must reject out-of-bounds indices with *spec.APIError.
	badRerank := &mockRerankModel{
		fn: func(_ context.Context, _ spec.RerankOptions) (*spec.RerankResult, error) {
			return &spec.RerankResult{
				Ranking: []spec.RankedResult{{Index: 99, RelevanceScore: 0.9}},
			}, nil
		},
	}
	_, err := aisdk.RerankStrings(context.Background(), badRerank, "q", []string{"only one doc"})
	if !errors.Is(err, spec.ErrAPI) {
		t.Fatalf("expected spec.ErrAPI on out-of-bounds rerank index, got %v", err)
	}
	var apiErr *spec.APIError
	if !errors.As(err, &apiErr) {
		t.Fatalf("expected *spec.APIError, got %T", err)
	}

	// 2. EmbedMany single-batch count mismatch returns *spec.APIError.
	badSingle := &mockEmbedModel{
		maxBatch: 10,
		fn: func(_ context.Context, _ spec.EmbedOptions) (*spec.EmbedResult, error) {
			return &spec.EmbedResult{Embeddings: [][]float64{{1.0}}}, nil
		},
	}
	_, err = aisdk.EmbedMany(context.Background(), badSingle, []string{"a", "b"})
	if !errors.Is(err, spec.ErrAPI) {
		t.Fatalf("expected spec.ErrAPI on single-batch embedding count mismatch, got %v", err)
	}

	// 3. EmbedMany multi-batch count mismatch returns *spec.APIError.
	badMulti := &mockEmbedModel{
		maxBatch: 2,
		parallel: true,
		fn: func(_ context.Context, opts spec.EmbedOptions) (*spec.EmbedResult, error) {
			return &spec.EmbedResult{Embeddings: [][]float64{{1.0}}}, nil
		},
	}
	_, err = aisdk.EmbedMany(context.Background(), badMulti, []string{"a", "b", "c"})
	if !errors.Is(err, spec.ErrAPI) {
		t.Fatalf("expected spec.ErrAPI on multi-batch embedding count mismatch, got %v", err)
	}

	// 4. EmbedMany merges ProviderMetadata per namespace across all batches.
	metaIdx := 0
	metaModel := &mockEmbedModel{
		maxBatch: 1,
		parallel: false,
		fn: func(_ context.Context, opts spec.EmbedOptions) (*spec.EmbedResult, error) {
			metaIdx++
			key := fmt.Sprintf("batch_%d", metaIdx)
			return &spec.EmbedResult{
				Embeddings: [][]float64{{float64(metaIdx)}},
				ProviderMetadata: spec.ProviderMetadata{
					"mock": {key: true},
				},
			}, nil
		},
	}
	res, err := aisdk.EmbedMany(context.Background(), metaModel, []string{"a", "b"})
	if err != nil {
		t.Fatalf("EmbedMany metadata merge failed: %v", err)
	}
	if !res.ProviderMetadata["mock"]["batch_1"].(bool) || !res.ProviderMetadata["mock"]["batch_2"].(bool) {
		t.Fatalf("expected merged ProviderMetadata across batches, got %+v", res.ProviderMetadata)
	}
}
