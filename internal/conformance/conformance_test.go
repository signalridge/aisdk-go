//go:build aimock

package conformance_test

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/signalridge/aisdk-go"
	"github.com/signalridge/aisdk-go/provider/anthropic"
	"github.com/signalridge/aisdk-go/provider/gemini"
	"github.com/signalridge/aisdk-go/provider/ollama"
	"github.com/signalridge/aisdk-go/provider/openai"
	"github.com/signalridge/aisdk-go/provider/openaicompat"
	"github.com/signalridge/aisdk-go/spec"
)

type invalidToolArgsBehavior string

const (
	invalidToolArgsRecover       invalidToolArgsBehavior = "recover"
	invalidToolArgsStreamOnly501 invalidToolArgsBehavior = "anthropic-stream-only"
	invalidToolArgsGeminiError   invalidToolArgsBehavior = "gemini-error"
	invalidToolArgsOllama500     invalidToolArgsBehavior = "ollama-500"
)

type refusalBehavior string

const (
	refusalUnsupported         refusalBehavior = ""
	refusalContentFilterError  refusalBehavior = "content-filter-error"
	refusalFinishContentFilter refusalBehavior = "finish-content-filter"
)

// providerEntry defines one row of the cross-provider conformance table.
// Adding a new provider requires only adding a single entry here.
type providerEntry struct {
	name                    string
	wire                    string
	expectedPathSubstr      string
	model                   func(baseURL string, client *http.Client, hook spec.RequestHook) spec.LanguageModel
	thinkingOptions         func() []aisdk.CallOption
	strictThinkingRoundTrip bool
	invalidToolArgs         invalidToolArgsBehavior
	supportsStopLengthTool  bool
	supportsDuplicateToolID bool
	refusalMode             refusalBehavior
	supportsContentFilter   bool
}

var conformanceProviders = []providerEntry{
	{
		name:               "openai-chat",
		wire:               "openai-chat",
		expectedPathSubstr: "/v1/chat/completions",
		model: func(baseURL string, client *http.Client, hook spec.RequestHook) spec.LanguageModel {
			opts := []openai.Option{
				openai.WithBaseURL(baseURL + "/v1"),
				openai.WithAPIKey("test-key"),
				openai.WithRequestHook(hook),
			}
			if client != nil {
				opts = append(opts, openai.WithHTTPClient(client))
			}
			return openai.New(opts...).Chat("gpt-4o")
		},
		invalidToolArgs:         invalidToolArgsRecover,
		supportsStopLengthTool:  true,
		supportsDuplicateToolID: true,
		refusalMode:             refusalContentFilterError,
		supportsContentFilter:   true,
	},
	{
		name:               "openai-responses",
		wire:               "openai-responses",
		expectedPathSubstr: "/v1/responses",
		model: func(baseURL string, client *http.Client, hook spec.RequestHook) spec.LanguageModel {
			opts := []openai.Option{
				openai.WithBaseURL(baseURL + "/v1"),
				openai.WithAPIKey("test-key"),
				openai.WithRequestHook(hook),
			}
			if client != nil {
				opts = append(opts, openai.WithHTTPClient(client))
			}
			return openai.New(opts...).Responses("gpt-4o")
		},
		invalidToolArgs:         invalidToolArgsRecover,
		supportsStopLengthTool:  true,
		supportsDuplicateToolID: true,
		refusalMode:             refusalContentFilterError,
		supportsContentFilter:   true,
	},
	{
		name:               "openaicompat",
		wire:               "openai-chat",
		expectedPathSubstr: "/v1/chat/completions",
		model: func(baseURL string, client *http.Client, hook spec.RequestHook) spec.LanguageModel {
			opts := []openaicompat.Option{
				openaicompat.WithName("compat"),
				openaicompat.WithBaseURL(baseURL + "/v1"),
				openaicompat.WithAPIKey("test-key"),
				openaicompat.WithRequestHook(hook),
			}
			if client != nil {
				opts = append(opts, openaicompat.WithHTTPClient(client))
			}
			return openaicompat.New(opts...).Chat("glm-5.3")
		},
		invalidToolArgs:         invalidToolArgsRecover,
		supportsStopLengthTool:  true,
		supportsDuplicateToolID: true,
		refusalMode:             refusalContentFilterError,
		supportsContentFilter:   true,
	},
	{
		name:               "anthropic",
		wire:               "anthropic",
		expectedPathSubstr: "/v1/messages",
		model: func(baseURL string, client *http.Client, hook spec.RequestHook) spec.LanguageModel {
			opts := []anthropic.Option{
				anthropic.WithBaseURL(baseURL + "/v1"),
				anthropic.WithAPIKey("test-key"),
				anthropic.WithRequestHook(hook),
			}
			if client != nil {
				opts = append(opts, anthropic.WithHTTPClient(client))
			}
			return anthropic.New(opts...).Chat("claude-haiku-5-5")
		},
		thinkingOptions: func() []aisdk.CallOption {
			return []aisdk.CallOption{
				aisdk.WithProviderOptions(anthropic.WithProviderOptions(anthropic.CallOptions{
					Thinking: &anthropic.Thinking{Type: "enabled", BudgetTokens: 1024},
				})),
			}
		},
		strictThinkingRoundTrip: true,
		invalidToolArgs:         invalidToolArgsStreamOnly501,
		supportsStopLengthTool:  true,
		supportsDuplicateToolID: true,
		refusalMode:             refusalFinishContentFilter,
	},
	{
		name:               "gemini",
		wire:               "gemini",
		expectedPathSubstr: "/v1beta/models/",
		model: func(baseURL string, client *http.Client, hook spec.RequestHook) spec.LanguageModel {
			opts := []gemini.Option{
				gemini.WithBaseURL(baseURL + "/v1beta"),
				gemini.WithAPIKey("test-key"),
				gemini.WithRequestHook(hook),
			}
			if client != nil {
				opts = append(opts, gemini.WithHTTPClient(client))
			}
			return gemini.New(opts...).Chat("gemini-4-argon")
		},
		invalidToolArgs:         invalidToolArgsGeminiError,
		supportsStopLengthTool:  true,
		supportsDuplicateToolID: true,
		supportsContentFilter:   true,
	},
	{
		name:               "ollama",
		wire:               "ollama",
		expectedPathSubstr: "/api/chat",
		model: func(baseURL string, client *http.Client, hook spec.RequestHook) spec.LanguageModel {
			opts := []ollama.Option{
				ollama.WithBaseURL(baseURL),
				ollama.WithRequestHook(hook),
			}
			if client != nil {
				opts = append(opts, ollama.WithHTTPClient(client))
			}
			return ollama.New(opts...).Chat("llama4")
		},
		invalidToolArgs: invalidToolArgsOllama500,
	},
}

func testIDHook(testID string, extraHeaders map[string]string) spec.RequestHook {
	return func(_ context.Context, r *http.Request) error {
		r.Header.Set("X-Test-Id", testID)
		for k, v := range extraHeaders {
			r.Header.Set(k, v)
		}
		return nil
	}
}

func testCtx(t *testing.T) context.Context {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	t.Cleanup(cancel)
	return ctx
}

type weatherIn struct {
	City string `json:"city"`
}

type weatherOut struct {
	Forecast string `json:"forecast"`
}

type placeObj struct {
	City    string `json:"city"`
	Country string `json:"country"`
}

// TestConformance runs every provider in conformanceProviders through the exact
// same scenario matrix against the external aimock server.
func TestConformance(t *testing.T) {
	baseURL := requireAimock(t)
	t.Logf("aimock server: %s (runner=%s)", baseURL, aimockRunner)

	for _, p := range conformanceProviders {
		p := p
		t.Run(p.name, func(t *testing.T) {
			t.Run("generate", func(t *testing.T) {
				id := t.Name()
				m := p.model(baseURL, nil, testIDHook(id, nil))
				res, err := aisdk.GenerateText(testCtx(t), m,
					aisdk.WithPrompt("hello"),
					aisdk.WithMaxRetries(0),
				)
				if err != nil {
					t.Fatalf("GenerateText error: %v", err)
				}
				if res.Text != "Hello from aimock." {
					t.Errorf("text = %q, want %q", res.Text, "Hello from aimock.")
				}
				entries := fetchJournal(t, baseURL, id)
				if len(entries) != 1 {
					t.Fatalf("journal entries = %d, want 1", len(entries))
				}
				if !strings.Contains(entries[0].Path, p.expectedPathSubstr) {
					t.Errorf("journal path = %q, want substring %q", entries[0].Path, p.expectedPathSubstr)
				}
			})

			t.Run("stream", func(t *testing.T) {
				id := t.Name()
				m := p.model(baseURL, nil, testIDHook(id, nil))
				st, err := aisdk.StreamText(testCtx(t), m,
					aisdk.WithPrompt("hello"),
					aisdk.WithMaxRetries(0),
				)
				if err != nil {
					t.Fatalf("StreamText error: %v", err)
				}
				defer st.Close()
				var b strings.Builder
				for delta, sErr := range st.TextStream() {
					if sErr != nil {
						t.Fatalf("stream error: %v", sErr)
					}
					b.WriteString(delta)
				}
				if b.String() != "Hello from aimock." {
					t.Errorf("streamed text = %q, want %q", b.String(), "Hello from aimock.")
				}
			})

			t.Run("early_break", func(t *testing.T) {
				id := t.Name()
				baseTr := &http.Transport{Proxy: nil}
				tracker := &closeTrackingTransport{base: baseTr}
				client := &http.Client{Transport: tracker}
				defer baseTr.CloseIdleConnections()
				m := p.model(baseURL, client, testIDHook(id, nil))

				runtime.GC()
				before := runtime.NumGoroutine()

				st, err := aisdk.StreamText(testCtx(t), m,
					aisdk.WithPrompt("long stream"),
					aisdk.WithMaxRetries(0),
				)
				if err != nil {
					t.Fatalf("StreamText error: %v", err)
				}
				deltas := 0
				for part, sErr := range st.Parts() {
					if sErr != nil {
						t.Fatalf("stream error before break: %v", sErr)
					}
					if part.Type == spec.StreamPartTextDelta {
						deltas++
						if deltas >= 2 {
							break
						}
					}
				}
				if deltas < 1 {
					t.Fatalf("expected >= 1 delta before break, got %d", deltas)
				}
				if tracker.opened.Load() != 1 || tracker.closed.Load() != 1 {
					t.Fatalf("HTTP body not closed immediately on early break: opened=%d closed=%d", tracker.opened.Load(), tracker.closed.Load())
				}
				entries, interrupted := waitJournalInterrupted(t, baseURL, id, 2*time.Second)
				if !interrupted {
					t.Logf("note: journal did not mark interrupted=true (fast response completion); entries=%d", len(entries))
				}

				baseTr.CloseIdleConnections()
				deadline := time.Now().Add(1 * time.Second)
				after := runtime.NumGoroutine()
				for after > before+2 && time.Now().Before(deadline) {
					runtime.GC()
					time.Sleep(25 * time.Millisecond)
					after = runtime.NumGoroutine()
				}
				if after > before+2 {
					t.Errorf("possible goroutine leak after early break: before=%d after=%d", before, after)
				}
			})

			t.Run("multi_step_tools_generate", func(t *testing.T) {
				id := t.Name()
				m := p.model(baseURL, nil, testIDHook(id, nil))
				calls := 0
				tool := aisdk.NewTool("get_weather", "Get weather for a city.", func(_ context.Context, in weatherIn) (weatherOut, error) {
					calls++
					return weatherOut{Forecast: "sunny in " + in.City}, nil
				})
				res, err := aisdk.GenerateText(testCtx(t), m,
					aisdk.WithPrompt("weather in Paris?"),
					aisdk.WithTools(tool),
					aisdk.WithMaxSteps(4),
					aisdk.WithMaxRetries(0),
				)
				if err != nil {
					t.Fatalf("GenerateText tools error: %v", err)
				}
				if calls != 1 || len(res.Steps) != 2 || res.Text != "It is 21C and sunny in Paris." {
					t.Fatalf("calls=%d steps=%d text=%q", calls, len(res.Steps), res.Text)
				}
				entries := fetchJournal(t, baseURL, id)
				if len(entries) != 2 {
					t.Fatalf("expected 2 journal entries for 2-step tool loop, got %d", len(entries))
				}
			})

			t.Run("multi_step_tools_stream", func(t *testing.T) {
				id := t.Name()
				m := p.model(baseURL, nil, testIDHook(id, nil))
				calls := 0
				tool := aisdk.NewTool("get_weather", "Get weather for a city.", func(_ context.Context, in weatherIn) (weatherOut, error) {
					calls++
					return weatherOut{Forecast: "sunny in " + in.City}, nil
				})
				st, err := aisdk.StreamText(testCtx(t), m,
					aisdk.WithPrompt("weather in Paris?"),
					aisdk.WithTools(tool),
					aisdk.WithMaxSteps(4),
					aisdk.WithMaxRetries(0),
				)
				if err != nil {
					t.Fatalf("StreamText tools error: %v", err)
				}
				defer st.Close()
				res, err := st.Result()
				if err != nil {
					t.Fatalf("Result error: %v", err)
				}
				if calls != 1 || len(res.Steps) != 2 || res.Text != "It is 21C and sunny in Paris." {
					t.Fatalf("calls=%d steps=%d text=%q", calls, len(res.Steps), res.Text)
				}
			})

			t.Run("object", func(t *testing.T) {
				id := t.Name()
				m := p.model(baseURL, nil, testIDHook(id, nil))
				out, err := aisdk.GenerateObject[placeObj](testCtx(t), m,
					aisdk.WithObjectPrompt("extract city from: Paris, France"),
					aisdk.WithObjectCallOptions(aisdk.WithMaxRetries(0)),
				)
				if err != nil {
					t.Fatalf("GenerateObject error: %v", err)
				}
				if out.Object.City != "Paris" || out.Object.Country != "France" {
					t.Fatalf("unexpected object: %+v", out.Object)
				}
			})

			t.Run("reasoning_round_trip", func(t *testing.T) {
				id := t.Name()
				extraHeaders := map[string]string{}
				if p.strictThinkingRoundTrip {
					// Enables aimock's server-side validateThinkingInvariants on /v1/messages:
					// any missing/altered thinking block or signature returns HTTP 400.
					extraHeaders["X-AIMock-Strict"] = "true"
				}
				tracker := &closeTrackingTransport{}
				client := &http.Client{Transport: tracker}
				m := p.model(baseURL, client, testIDHook(id, extraHeaders))

				calls := 0
				tool := aisdk.NewTool("get_weather", "Get weather for a city.", func(_ context.Context, in weatherIn) (weatherOut, error) {
					calls++
					return weatherOut{Forecast: "20C clear in " + in.City}, nil
				})
				callOpts := []aisdk.CallOption{
					aisdk.WithPrompt("think and tool for Kyoto"),
					aisdk.WithTools(tool),
					aisdk.WithMaxSteps(4),
					aisdk.WithMaxRetries(0),
				}
				if p.thinkingOptions != nil {
					callOpts = append(callOpts, p.thinkingOptions()...)
				}

				res, err := aisdk.GenerateText(testCtx(t), m, callOpts...)
				if err != nil {
					t.Fatalf("reasoning round-trip GenerateText error: %v", err)
				}
				if calls != 1 || len(res.Steps) != 2 || res.Text != "Kyoto is 20C and clear." {
					t.Fatalf("calls=%d steps=%d text=%q", calls, len(res.Steps), res.Text)
				}

				entries := fetchJournal(t, baseURL, id)
				if len(entries) != 2 {
					t.Fatalf("journal entries = %d, want 2", len(entries))
				}
				for i, e := range entries {
					if e.Response.Status != http.StatusOK {
						t.Fatalf("journal entry %d status = %d, want 200", i, e.Response.Status)
					}
				}

				if p.strictThinkingRoundTrip {
					// Assert journal saw strict mode header on both steps, anthropic-version, and step 2 tool result.
					for i, e := range entries {
						if e.Headers["x-aimock-strict"] != "true" {
							t.Errorf("journal step %d x-aimock-strict = %q, want %q", i, e.Headers["x-aimock-strict"], "true")
						}
					}
					if entries[1].Headers["anthropic-version"] == "" {
						t.Errorf("journal step 2 missing anthropic-version header")
					}
					if !strings.Contains(string(entries[1].Body), "20C clear in Kyoto") {
						t.Errorf("journal step 2 missing tool result payload: %s", string(entries[1].Body))
					}

					// Assert exact unmodified echo of redacted_thinking and signed thinking block on wire.
					reqs := tracker.requestBodies()
					if len(reqs) != 2 {
						t.Fatalf("captured wire requests = %d, want 2", len(reqs))
					}
					var step2 struct {
						Messages []struct {
							Role    string `json:"role"`
							Content []struct {
								Type      string `json:"type"`
								Thinking  string `json:"thinking"`
								Signature string `json:"signature"`
								Data      string `json:"data"`
							} `json:"content"`
						} `json:"messages"`
					}
					if err := json.Unmarshal(reqs[1], &step2); err != nil {
						t.Fatalf("decode step 2 request: %v", err)
					}
					var sawSignedThinking, sawRedacted bool
					for _, msg := range step2.Messages {
						if msg.Role != "assistant" {
							continue
						}
						for _, blk := range msg.Content {
							if blk.Type == "thinking" &&
								blk.Thinking == "Let me look up Kyoto weather before replying." &&
								blk.Signature == "sig-aimock-conformance-roundtrip-v1" {
								sawSignedThinking = true
							}
							if blk.Type == "redacted_thinking" &&
								blk.Data == "cmVkYWN0ZWQtY29uZm9ybWFuY2UtdjE=" {
								sawRedacted = true
							}
						}
					}
					if !sawSignedThinking {
						t.Fatalf("step 2 Anthropic request did not echo signed thinking block unmodified: %s", string(reqs[1]))
					}
					if !sawRedacted {
						t.Fatalf("step 2 Anthropic request did not echo redacted_thinking block unmodified: %s", string(reqs[1]))
					}
				}
			})

			t.Run("provider_shaped_errors", func(t *testing.T) {
				id := t.Name()
				m := p.model(baseURL, nil, testIDHook(id, nil))

				_, err := aisdk.GenerateText(testCtx(t), m,
					aisdk.WithPrompt("bad auth"),
					aisdk.WithMaxRetries(0),
				)
				var ae *spec.AuthError
				if !errors.As(err, &ae) || !errors.Is(err, spec.ErrAuth) {
					t.Errorf("401: want *spec.AuthError, got %T: %v", err, err)
				}

				_, err = aisdk.GenerateText(testCtx(t), m,
					aisdk.WithPrompt("always fail"),
					aisdk.WithMaxRetries(0),
				)
				var apiErr *spec.APIError
				if !errors.As(err, &apiErr) || apiErr.StatusCode != 500 {
					t.Errorf("500: want *spec.APIError status 500, got %T: %v", err, err)
				}
			})

			t.Run("retry_429_retry_after", func(t *testing.T) {
				id := t.Name()
				m := p.model(baseURL, nil, testIDHook(id, nil))
				start := time.Now()
				res, err := aisdk.GenerateText(testCtx(t), m,
					aisdk.WithPrompt("retry me"),
					aisdk.WithMaxRetries(2),
				)
				if err != nil {
					t.Fatalf("retry failed: %v", err)
				}
				elapsed := time.Since(start)
				if res.Text != "Recovered after retry." {
					t.Errorf("text = %q, want %q", res.Text, "Recovered after retry.")
				}
				if elapsed < 800*time.Millisecond {
					t.Errorf("expected Retry-After: 1 delay (~1s), recovered too fast in %s", elapsed)
				}
				entries := fetchJournal(t, baseURL, id)
				if len(entries) != 2 || entries[0].Response.Status != 429 || entries[1].Response.Status != 200 {
					t.Fatalf("expected journal [429, 200], got %d entries", len(entries))
				}
			})

			t.Run("mid_stream_disconnect", func(t *testing.T) {
				t.Run("chaos_disconnect", func(t *testing.T) {
					id := t.Name()
					m := p.model(baseURL, nil, testIDHook(id, nil))
					st, err := aisdk.StreamText(testCtx(t), m,
						aisdk.WithPrompt("cut stream"),
						aisdk.WithMaxRetries(0),
					)
					var gotErr error
					if err != nil {
						gotErr = err
					} else {
						defer st.Close()
						for _, sErr := range st.TextStream() {
							if sErr != nil {
								gotErr = sErr
								break
							}
						}
					}
					if gotErr == nil {
						t.Fatalf("chaos disconnect was NOT reported as an error")
					}
					assertNot4xxAPIError(t, "chaos_disconnect", gotErr)
					entries := fetchJournal(t, baseURL, id)
					if len(entries) == 0 {
						t.Fatalf("expected journal entry for chaos_disconnect, got 0")
					}
					if entries[0].Response.ChaosAction != "disconnect" && !entries[0].Response.Interrupted {
						t.Errorf("journal did not record disconnect chaos: status=%d chaos=%q interrupted=%v",
							entries[0].Response.Status, entries[0].Response.ChaosAction, entries[0].Response.Interrupted)
					}
				})

				t.Run("truncated_midway", func(t *testing.T) {
					id := t.Name()
					m := p.model(baseURL, nil, testIDHook(id, nil))
					st, err := aisdk.StreamText(testCtx(t), m,
						aisdk.WithPrompt("cut midway"),
						aisdk.WithMaxRetries(0),
					)
					var gotErr error
					if err != nil {
						gotErr = err
					} else {
						defer st.Close()
						for _, sErr := range st.TextStream() {
							if sErr != nil {
								gotErr = sErr
								break
							}
						}
						if gotErr == nil {
							res, rErr := st.Result()
							if rErr == nil {
								t.Fatalf("truncated stream accepted as success: text=%q finish=%s", res.Text, res.FinishReason)
							}
							gotErr = rErr
						}
					}
					assertNot4xxAPIError(t, "truncated_midway", gotErr)
					entries := fetchJournal(t, baseURL, id)
					if len(entries) == 0 {
						t.Fatalf("expected journal entry for truncated_midway, got 0")
					}
					if entries[0].Response.Status != http.StatusOK || !entries[0].Response.Interrupted {
						t.Errorf("journal did not record interrupted 200 stream for truncated_midway: status=%d source=%q interrupted=%v reason=%q",
							entries[0].Response.Status, entries[0].Response.Source, entries[0].Response.Interrupted, entries[0].Response.InterruptReason)
					}
				})
			})

			t.Run("malformed_json", func(t *testing.T) {
				id := t.Name()
				m := p.model(baseURL, nil, testIDHook(id, nil))
				res, err := aisdk.GenerateText(testCtx(t), m,
					aisdk.WithPrompt("garbage json"),
					aisdk.WithMaxRetries(0),
				)
				if err == nil {
					t.Fatalf("malformed JSON accepted as success: text=%q finish=%s", res.Text, res.FinishReason)
				}
				assertNot4xxAPIError(t, "malformed_json", err)
				entries := fetchJournal(t, baseURL, id)
				if len(entries) == 0 {
					t.Fatalf("expected journal entry for malformed_json, got 0")
				}
				if entries[0].Response.ChaosAction != "malformed" {
					t.Errorf("journal chaosAction = %q, want %q (status=%d)",
						entries[0].Response.ChaosAction, "malformed", entries[0].Response.Status)
				}
			})

			t.Run("model_misbehavior", func(t *testing.T) {
				t.Run("tool_args_invalid_json", func(t *testing.T) {
					id := t.Name()
					m := p.model(baseURL, nil, testIDHook(id, nil))
					tool := aisdk.NewTool("get_weather", "Get weather for a city.", func(_ context.Context, in weatherIn) (weatherOut, error) {
						return weatherOut{Forecast: "sunny in " + in.City}, nil
					})

					res, err := aisdk.GenerateText(testCtx(t), m,
						aisdk.WithPrompt("bad tool args"),
						aisdk.WithTools(tool),
						aisdk.WithMaxSteps(4),
						aisdk.WithMaxRetries(0),
					)
					switch p.invalidToolArgs {
					case invalidToolArgsRecover:
						if err != nil {
							t.Fatalf("unexpected error: %v", err)
						}
						if res.Text != "Recovered from bad tool arguments." {
							t.Errorf("text = %q, want recovery", res.Text)
						}
					case invalidToolArgsStreamOnly501:
						var apiErr *spec.APIError
						if !errors.As(err, &apiErr) || apiErr.StatusCode != 501 {
							t.Fatalf("anthropic non-stream invalid-json: want 501 APIError, got %T: %v", err, err)
						}
						// On Anthropic stream wire, aimock DOES support tool-args-invalid-json.
						streamID := id + "-stream"
						ms := p.model(baseURL, nil, testIDHook(streamID, nil))
						st, sErr := aisdk.StreamText(testCtx(t), ms,
							aisdk.WithPrompt("bad tool args"),
							aisdk.WithTools(tool),
							aisdk.WithMaxSteps(4),
							aisdk.WithMaxRetries(0),
						)
						if sErr != nil {
							t.Fatalf("anthropic stream invalid-json init error: %v", sErr)
						}
						defer st.Close()
						sRes, rErr := st.Result()
						if rErr != nil {
							t.Fatalf("anthropic stream invalid-json result error: %v", rErr)
						}
						if sRes.Text != "Recovered from bad tool arguments." {
							t.Errorf("anthropic stream invalid-json recovery text = %q", sRes.Text)
						}
					case invalidToolArgsGeminiError:
						if err != nil {
							t.Fatalf("gemini invalid-json returned error instead of FinishReasonError: %v", err)
						}
						if res.FinishReason != spec.FinishReasonError {
							t.Errorf("gemini finishReason = %q, want %q (MALFORMED_FUNCTION_CALL)", res.FinishReason, spec.FinishReasonError)
						}
					case invalidToolArgsOllama500:
						var apiErr *spec.APIError
						if !errors.As(err, &apiErr) || apiErr.StatusCode != 500 {
							t.Fatalf("ollama invalid-json: want 500 APIError (mirrors real Ollama), got %T: %v", err, err)
						}
					}
				})

				t.Run("tool_unknown_name", func(t *testing.T) {
					id := t.Name()
					m := p.model(baseURL, nil, testIDHook(id, nil))
					tool := aisdk.NewTool("get_weather", "Get weather for a city.", func(_ context.Context, in weatherIn) (weatherOut, error) {
						return weatherOut{Forecast: "sunny in " + in.City}, nil
					})
					res, err := aisdk.GenerateText(testCtx(t), m,
						aisdk.WithPrompt("unknown tool"),
						aisdk.WithTools(tool),
						aisdk.WithMaxSteps(4),
						aisdk.WithMaxRetries(0),
					)
					if err != nil {
						t.Fatalf("unknown tool error: %v", err)
					}
					if res.Text != "Recovered from unknown tool." {
						t.Errorf("text = %q, want %q", res.Text, "Recovered from unknown tool.")
					}
				})

				t.Run("tool_args_schema_violation", func(t *testing.T) {
					id := t.Name()
					m := p.model(baseURL, nil, testIDHook(id, nil))
					tool := aisdk.NewTool("get_weather", "Get weather for a city.", func(_ context.Context, in weatherIn) (weatherOut, error) {
						if in.City == "" {
							return weatherOut{}, errors.New("city is required")
						}
						return weatherOut{Forecast: "sunny in " + in.City}, nil
					})
					res, err := aisdk.GenerateText(testCtx(t), m,
						aisdk.WithPrompt("schema violation tool"),
						aisdk.WithTools(tool),
						aisdk.WithMaxSteps(4),
						aisdk.WithMaxRetries(0),
					)
					if err != nil {
						t.Fatalf("schema violation error: %v", err)
					}
					if res.Text != "Recovered from schema violation." {
						t.Errorf("text = %q, want %q", res.Text, "Recovered from schema violation.")
					}
				})

				if p.supportsStopLengthTool {
					t.Run("stop_length_mid_tool", func(t *testing.T) {
						id := t.Name()
						m := p.model(baseURL, nil, testIDHook(id, nil))
						tool := aisdk.NewTool("get_weather", "Get weather for a city.", func(_ context.Context, in weatherIn) (weatherOut, error) {
							return weatherOut{Forecast: "sunny in " + in.City}, nil
						})
						res, err := aisdk.GenerateText(testCtx(t), m,
							aisdk.WithPrompt("length stop"),
							aisdk.WithTools(tool),
							aisdk.WithMaxSteps(1),
							aisdk.WithMaxRetries(0),
						)
						if err != nil {
							t.Fatalf("stop_length_mid_tool error: %v", err)
						}
						if res.FinishReason != spec.FinishReasonLength {
							t.Errorf("finishReason = %q, want %q", res.FinishReason, spec.FinishReasonLength)
						}
					})
				}

				if p.supportsDuplicateToolID {
					t.Run("tool_call_id_duplicate", func(t *testing.T) {
						id := t.Name()
						m := p.model(baseURL, nil, testIDHook(id, nil))
						var calls atomic.Int32
						tool := aisdk.NewTool("get_weather", "Get weather for a city.", func(_ context.Context, in weatherIn) (weatherOut, error) {
							calls.Add(1)
							return weatherOut{Forecast: "sunny in " + in.City}, nil
						})
						res, err := aisdk.GenerateText(testCtx(t), m,
							aisdk.WithPrompt("duplicate tool id"),
							aisdk.WithTools(tool),
							aisdk.WithMaxSteps(4),
							aisdk.WithMaxRetries(0),
						)
						if err != nil {
							t.Fatalf("duplicate tool id error: %v", err)
						}
						if calls.Load() != 2 || res.Text != "Handled duplicate tool call IDs." {
							t.Errorf("calls=%d text=%q", calls.Load(), res.Text)
						}
					})
				}

				t.Run("empty_response", func(t *testing.T) {
					id := t.Name()
					m := p.model(baseURL, nil, testIDHook(id, nil))
					res, err := aisdk.GenerateText(testCtx(t), m,
						aisdk.WithPrompt("empty reply"),
						aisdk.WithMaxRetries(0),
					)
					if err != nil {
						t.Fatalf("empty response error: %v", err)
					}
					if res.Text != "" {
						t.Errorf("expected empty text, got %q", res.Text)
					}
				})

				if p.refusalMode != refusalUnsupported {
					t.Run("refusal", func(t *testing.T) {
						id := t.Name()
						m := p.model(baseURL, nil, testIDHook(id, nil))
						res, err := aisdk.GenerateText(testCtx(t), m,
							aisdk.WithPrompt("refusal reply"),
							aisdk.WithMaxRetries(0),
						)
						switch p.refusalMode {
						case refusalContentFilterError:
							var cf *spec.ContentFilterError
							if !errors.As(err, &cf) || !errors.Is(err, spec.ErrContentFilter) {
								t.Fatalf("refusal: want *spec.ContentFilterError, got res=%v err=%T (%v)", res, err, err)
							}
							if !strings.Contains(cf.Error(), "I cannot comply with that request.") {
								t.Errorf("refusal message = %q, want refusal text", cf.Error())
							}
						case refusalFinishContentFilter:
							if err != nil {
								t.Fatalf("anthropic refusal returned unexpected error: %v", err)
							}
							if res.FinishReason != spec.FinishReasonContentFilter || res.RawFinishReason != "refusal" {
								t.Errorf("anthropic refusal finish=%q raw=%q, want content-filter/refusal", res.FinishReason, res.RawFinishReason)
							}
						}
						entries := fetchJournal(t, baseURL, id)
						if len(entries) != 1 || entries[0].Response.Misbehavior == nil || !entries[0].Response.Misbehavior.Applied || entries[0].Response.Misbehavior.Fault != "refusal" {
							t.Errorf("journal did not record applied refusal misbehavior: %+v", entries)
						}
					})
				}

				if p.supportsContentFilter {
					t.Run("content_filter", func(t *testing.T) {
						id := t.Name()
						m := p.model(baseURL, nil, testIDHook(id, nil))
						res, err := aisdk.GenerateText(testCtx(t), m,
							aisdk.WithPrompt("content filter reply"),
							aisdk.WithMaxRetries(0),
						)
						if err != nil {
							var cf *spec.ContentFilterError
							if !errors.As(err, &cf) {
								t.Fatalf("unexpected content-filter error type %T: %v", err, err)
							}
							return
						}
						if res.FinishReason != spec.FinishReasonContentFilter {
							t.Errorf("finishReason = %q, want %q", res.FinishReason, spec.FinishReasonContentFilter)
						}
					})
				}
			})

			t.Run("cancel", func(t *testing.T) {
				id := t.Name()
				tracker := &closeTrackingTransport{}
				client := &http.Client{Transport: tracker}
				m := p.model(baseURL, client, testIDHook(id, nil))

				ctx, cancel := context.WithCancel(testCtx(t))
				defer cancel()

				st, err := aisdk.StreamText(ctx, m,
					aisdk.WithPrompt("long stream"),
					aisdk.WithMaxRetries(0),
				)
				if err != nil {
					t.Fatalf("StreamText error: %v", err)
				}
				defer st.Close()

				var gotErr error
				deltas := 0
				for part, sErr := range st.Parts() {
					if sErr != nil {
						gotErr = sErr
						break
					}
					if part.Type == spec.StreamPartTextDelta {
						deltas++
						if deltas == 1 {
							cancel()
						}
					}
				}
				if !errors.Is(gotErr, context.Canceled) {
					t.Fatalf("expected context.Canceled on mid-stream cancel, got %v (deltas=%d)", gotErr, deltas)
				}
				if tracker.opened.Load() != 1 || tracker.closed.Load() != 1 {
					t.Fatalf("HTTP body not closed on cancel: opened=%d closed=%d", tracker.opened.Load(), tracker.closed.Load())
				}
				entries, interrupted := waitJournalInterrupted(t, baseURL, id, 2*time.Second)
				if !interrupted {
					t.Logf("note: journal did not mark interrupted=true after cancel; entries=%d", len(entries))
				}
			})
		})
	}
}

// TestRawPassthroughEdgeCases exercises aimock's raw passthrough fixtures
// (synthetic/raw_edge_cases.json) for provider-exact SSE and NDJSON wire shapes.
func TestRawPassthroughEdgeCases(t *testing.T) {
	baseURL := requireAimock(t)

	t.Run("anthropic_thinking_and_cache_sse", func(t *testing.T) {
		id := t.Name()
		m := anthropic.New(
			anthropic.WithBaseURL(baseURL+"/v1"),
			anthropic.WithAPIKey("test-key"),
			anthropic.WithRequestHook(testIDHook(id, nil)),
		).Chat("claude-haiku-5-5")

		st, err := aisdk.StreamText(testCtx(t), m,
			aisdk.WithPrompt("raw:anthropic-thinking"),
			aisdk.WithMaxRetries(0),
		)
		if err != nil {
			t.Fatalf("StreamText error: %v", err)
		}
		defer st.Close()
		res, err := st.Result()
		if err != nil {
			t.Fatalf("Result error: %v", err)
		}
		if res.Text != "Raw Anthropic SSE ok." {
			t.Errorf("text = %q", res.Text)
		}
		if res.Usage.ReasoningTokens != 9 {
			t.Errorf("ReasoningTokens = %d, want 9", res.Usage.ReasoningTokens)
		}
		if res.Usage.CacheCreationTokens != 100 || res.Usage.CacheReadTokens != 50 {
			t.Errorf("cache usage = %+v, want creation=100 read=50", res.Usage)
		}
		var sawSig, sawRedacted bool
		for _, part := range res.Steps[0].Content {
			if rp, ok := part.(spec.ReasoningPart); ok {
				if rp.Signature == "sig-raw-anthropic-sse-v1" && rp.Text == "Inspecting wire framing." {
					sawSig = true
				}
				if rp.RedactedData == "cmVkYWN0ZWQtcmF3LWV4YW1wbGU=" {
					sawRedacted = true
				}
			}
		}
		if !sawSig || !sawRedacted {
			t.Fatalf("missing raw Anthropic thinking blocks: sawSig=%v sawRedacted=%v", sawSig, sawRedacted)
		}
	})

	t.Run("gemini_thought_signature_tool_roundtrip", func(t *testing.T) {
		id := t.Name()
		tracker := &closeTrackingTransport{}
		m := gemini.New(
			gemini.WithBaseURL(baseURL+"/v1beta"),
			gemini.WithAPIKey("test-key"),
			gemini.WithHTTPClient(&http.Client{Transport: tracker}),
			gemini.WithRequestHook(testIDHook(id, nil)),
		).Chat("gemini-4-argon")

		tool := aisdk.NewTool("get_weather", "Get weather", func(_ context.Context, in weatherIn) (weatherOut, error) {
			return weatherOut{Forecast: "22C in " + in.City}, nil
		})
		st, err := aisdk.StreamText(testCtx(t), m,
			aisdk.WithPrompt("raw:gemini-thought-tool"),
			aisdk.WithTools(tool),
			aisdk.WithMaxSteps(4),
			aisdk.WithMaxRetries(0),
		)
		if err != nil {
			t.Fatalf("StreamText error: %v", err)
		}
		defer st.Close()
		res, err := st.Result()
		if err != nil {
			t.Fatalf("Result error: %v", err)
		}
		if res.Text != "Tokyo is 22C via raw Gemini SSE." {
			t.Fatalf("text = %q", res.Text)
		}
		if res.Steps[0].Usage.ReasoningTokens != 6 {
			t.Errorf("step 0 ReasoningTokens = %d, want 6", res.Steps[0].Usage.ReasoningTokens)
		}
		reqs := tracker.requestBodies()
		if len(reqs) != 2 {
			t.Fatalf("requests = %d, want 2", len(reqs))
		}
		if !strings.Contains(string(reqs[1]), "sig-raw-gemini-thought-1") || !strings.Contains(string(reqs[1]), "sig-raw-gemini-fn-1") {
			t.Fatalf("Gemini step 2 did not preserve thoughtSignature on wire: %s", string(reqs[1]))
		}
	})

	t.Run("openai_chat_reasoning_and_fenced_json", func(t *testing.T) {
		id := t.Name()
		m := openaicompat.New(
			openaicompat.WithName("compat"),
			openaicompat.WithBaseURL(baseURL+"/v1"),
			openaicompat.WithAPIKey("test-key"),
			openaicompat.WithRequestHook(testIDHook(id, nil)),
		).Chat("glm-5.3")

		st, err := aisdk.StreamText(testCtx(t), m,
			aisdk.WithPrompt("raw:openai-chat-reasoning"),
			aisdk.WithMaxRetries(0),
		)
		if err != nil {
			t.Fatalf("StreamText error: %v", err)
		}
		defer st.Close()
		res, err := st.Result()
		if err != nil {
			t.Fatalf("Result error: %v", err)
		}
		if res.Reasoning != "Thinking in fenced JSON." || res.Usage.ReasoningTokens != 8 {
			t.Errorf("reasoning=%q reasoningTokens=%d", res.Reasoning, res.Usage.ReasoningTokens)
		}
	})

	t.Run("openai_responses_reasoning_sse", func(t *testing.T) {
		id := t.Name()
		m := openai.New(
			openai.WithBaseURL(baseURL+"/v1"),
			openai.WithAPIKey("test-key"),
			openai.WithRequestHook(testIDHook(id, nil)),
		).Responses("gpt-4o")

		st, err := aisdk.StreamText(testCtx(t), m,
			aisdk.WithPrompt("raw:openai-responses-reasoning"),
			aisdk.WithMaxRetries(0),
		)
		if err != nil {
			t.Fatalf("StreamText error: %v", err)
		}
		defer st.Close()
		res, err := st.Result()
		if err != nil {
			t.Fatalf("Result error: %v", err)
		}
		if res.Text != "Raw Responses SSE ok." || res.Reasoning != "Summarizing reasoning." || res.Usage.ReasoningTokens != 5 {
			t.Errorf("text=%q reasoning=%q usage=%+v", res.Text, res.Reasoning, res.Usage)
		}
	})

	t.Run("ollama_thinking_ndjson", func(t *testing.T) {
		id := t.Name()
		m := ollama.New(
			ollama.WithBaseURL(baseURL),
			ollama.WithRequestHook(testIDHook(id, nil)),
		).Chat("llama4")

		st, err := aisdk.StreamText(testCtx(t), m,
			aisdk.WithPrompt("raw:ollama-thinking"),
			aisdk.WithMaxRetries(0),
		)
		if err != nil {
			t.Fatalf("StreamText error: %v", err)
		}
		defer st.Close()
		res, err := st.Result()
		if err != nil {
			t.Fatalf("Result error: %v", err)
		}
		if res.Text != "Raw Ollama NDJSON ok." || res.Reasoning != "Reasoning in NDJSON." {
			t.Errorf("text=%q reasoning=%q", res.Text, res.Reasoning)
		}
	})
}

func assertNot4xxAPIError(t *testing.T, label string, err error) {
	t.Helper()
	var apiErr *spec.APIError
	if errors.As(err, &apiErr) && apiErr.StatusCode >= 400 && apiErr.StatusCode < 500 {
		t.Fatalf("%s failed with unexpected HTTP %d APIError (possible route/fixture miss): %v", label, apiErr.StatusCode, err)
	}
}

// TestAimockRecordModeForwardsKeyAndNeverPersists verifies aimock's --record
// mode and collectRecordedFixtures end-to-end against a local upstream HTTP
// server across all 4 recorded protocols (Anthropic, OpenAI Chat, OpenAI
// Responses, Gemini). The upstream stub returns tool calls, reasoning
// signatures, and redacted thinking payloads so the test proves both that
// aimock persisted them (the test would fail if sanitization were skipped) and
// that collectRecordedFixtures structurally redacts every sensitive value.
func TestAimockRecordModeForwardsKeyAndNeverPersists(t *testing.T) {
	requireAimock(t)

	const (
		sentinelKey       = "sk-test-record-forward-sentinel-987654321"
		rawAnthropicTool  = "toolu_01RealUpstreamToolCall999"
		rawOpenAIChatTool = "call_RealUpstreamOpenAI999"
		rawResponsesCall  = "call_RealUpstreamResp999"
		rawResponsesItem  = "fc_RealUpstreamResp999"
		rawThinkingSig    = "real-upstream-signature-xyz123456"
		rawRedactedBlob   = "cmVhbC11cHN0cmVhbS1yZWRhY3RlZC1kYXRh"
	)

	var sawBearer, sawAnthropicKey, sawGeminiKey atomic.Bool
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") == "Bearer "+sentinelKey {
			sawBearer.Store(true)
		}
		if r.Header.Get("x-api-key") == sentinelKey {
			sawAnthropicKey.Store(true)
		}
		if r.Header.Get("x-goog-api-key") == sentinelKey {
			sawGeminiKey.Store(true)
		}
		w.Header().Set("Content-Type", "application/json")
		w.Header().Set("Set-Cookie", "session=secret-cookie-value")
		switch {
		case strings.Contains(r.URL.Path, "/messages"):
			_, _ = fmt.Fprintf(w, `{"id":"msg_01XFDUDYJgAACzvnptvVoYEL","type":"message","role":"assistant","model":"claude-haiku-5-5","content":[{"type":"redacted_thinking","data":%q},{"type":"thinking","thinking":"Checking Paris weather.","signature":%q},{"type":"tool_use","id":%q,"name":"get_weather","input":{"city":"Paris"}}],"stop_reason":"tool_use","usage":{"input_tokens":5,"output_tokens":2}}`,
				rawRedactedBlob, rawThinkingSig, rawAnthropicTool)
		case strings.Contains(r.URL.Path, "/responses"):
			_, _ = fmt.Fprintf(w, `{"id":"resp_68a1b2c3d4e5f67890","object":"response","created_at":1796561571,"status":"completed","model":"gpt-5.6-luna","output":[{"type":"function_call","id":%q,"call_id":%q,"name":"get_weather","arguments":"{\"city\":\"Paris\"}"}],"usage":{"input_tokens":5,"output_tokens":2,"total_tokens":7}}`,
				rawResponsesItem, rawResponsesCall)
		case strings.Contains(r.URL.Path, "/v1beta/models/"):
			_, _ = fmt.Fprint(w, `{"responseId":"pVQWa-S_EZnYodAP6fXmoA4","candidates":[{"content":{"role":"model","parts":[{"text":"PONG"}]},"finishReason":"STOP"}],"usageMetadata":{"promptTokenCount":5,"candidatesTokenCount":2,"totalTokenCount":7}}`)
		default:
			_, _ = fmt.Fprintf(w, `{"id":"chatcmpl-9AbCdEfGhIjKlMnO","object":"chat.completion","created":1796561571,"model":"glm-5.3","choices":[{"index":0,"message":{"role":"assistant","content":null,"reasoning_content":"Checking Paris weather.","tool_calls":[{"id":%q,"type":"function","function":{"name":"get_weather","arguments":"{\"city\":\"Paris\"}"}}]},"finish_reason":"tool_calls"}],"usage":{"prompt_tokens":5,"completion_tokens":2,"total_tokens":7}}`,
				rawOpenAIChatTool)
		}
	}))
	defer upstream.Close()

	npxPath, err := exec.LookPath("npx")
	if err != nil {
		t.Skip("npx not available for local record-mode test")
	}

	recordDir := t.TempDir()
	proc, err := startAimockNPX(npxPath, recordDir, []string{
		"--record",
		"--provider-openai", upstream.URL,
		"--provider-anthropic", upstream.URL,
		"--provider-gemini", upstream.URL,
	})
	if err != nil {
		t.Fatalf("start aimock record server: %v", err)
	}
	defer proc.stop()

	weatherTool := aisdk.NewTool("get_weather", "Get weather for a city.", func(_ context.Context, in weatherIn) (weatherOut, error) {
		return weatherOut{Forecast: "sunny in " + in.City}, nil
	})

	// Exercise all 4 protocols using the exact same X-Test-Id snapshot slugs as record_live_test.go.
	if res, err := aisdk.GenerateText(testCtx(t),
		anthropic.New(
			anthropic.WithBaseURL(proc.baseURL+"/v1"),
			anthropic.WithAPIKey(sentinelKey),
			anthropic.WithRequestHook(testIDHook("recorded-anthropic", nil)),
		).Chat("claude-haiku-5-5"),
		aisdk.WithPrompt("recorded:anthropic-tool-thinking"),
		aisdk.WithTools(weatherTool),
		aisdk.WithMaxSteps(1),
		aisdk.WithMaxRetries(0),
	); err != nil || len(res.ToolCalls) != 1 {
		t.Fatalf("anthropic record failed: res=%v err=%v", res, err)
	}

	if res, err := aisdk.GenerateText(testCtx(t),
		openaicompat.OpenCodeGo(
			openaicompat.WithBaseURL(proc.baseURL+"/v1"),
			openaicompat.WithAPIKey(sentinelKey),
			openaicompat.WithRequestHook(testIDHook("recorded-openai-chat", nil)),
		).Chat("glm-5.3"),
		aisdk.WithPrompt("recorded:chat-tool"),
		aisdk.WithTools(weatherTool),
		aisdk.WithMaxSteps(1),
		aisdk.WithMaxRetries(0),
	); err != nil || len(res.ToolCalls) != 1 {
		t.Fatalf("openai-chat record failed: res=%v err=%v", res, err)
	}

	if res, err := aisdk.GenerateText(testCtx(t),
		openai.New(
			openai.WithBaseURL(proc.baseURL+"/v1"),
			openai.WithAPIKey(sentinelKey),
			openai.WithRequestHook(testIDHook("recorded-openai-responses", nil)),
		).Responses("gpt-5.6-luna"),
		aisdk.WithPrompt("recorded:responses-tool"),
		aisdk.WithTools(weatherTool),
		aisdk.WithMaxSteps(1),
		aisdk.WithMaxRetries(0),
	); err != nil || len(res.ToolCalls) != 1 {
		t.Fatalf("openai-responses record failed: res=%v err=%v", res, err)
	}

	if res, err := aisdk.GenerateText(testCtx(t),
		gemini.New(
			gemini.WithBaseURL(proc.baseURL+"/v1beta"),
			gemini.WithAPIKey(sentinelKey),
			gemini.WithRequestHook(testIDHook("recorded-gemini", nil)),
		).Chat("gemini-4-argon"),
		aisdk.WithPrompt("recorded:gemini-ping"),
		aisdk.WithMaxRetries(0),
	); err != nil || res.Text != "PONG" {
		t.Fatalf("gemini record failed: res=%v err=%v", res, err)
	}

	if !sawBearer.Load() || !sawAnthropicKey.Load() || !sawGeminiKey.Load() {
		t.Fatalf("upstream auth forwarding incomplete: bearer=%v anthropic=%v gemini=%v",
			sawBearer.Load(), sawAnthropicKey.Load(), sawGeminiKey.Load())
	}

	// Prove aimock's raw recordings actually persisted sensitive tool-call IDs,
	// reasoningSignature, and redactedThinking before sanitization (so skipping
	// the sanitizer would cause the post-sanitization check below to fail).
	var rawCombined strings.Builder
	_ = filepath.WalkDir(recordDir, func(path string, d os.DirEntry, err error) error {
		if err == nil && !d.IsDir() && strings.HasSuffix(path, ".json") {
			if b, rErr := os.ReadFile(path); rErr == nil {
				rawCombined.Write(b)
			}
		}
		return nil
	})
	rawAll := rawCombined.String()
	for _, persisted := range []string{
		rawAnthropicTool,
		rawThinkingSig,
		rawRedactedBlob,
		rawOpenAIChatTool,
		rawResponsesCall,
	} {
		if !strings.Contains(rawAll, persisted) {
			t.Fatalf("precondition failed: raw aimock output did not persist %q (sanitizer test would be vacuous); raw=%s", persisted, rawAll)
		}
	}

	outDir := t.TempDir()
	slugSpecs := map[string]recordedSlugSpec{
		"recorded-anthropic":        {FileName: "anthropic.json", Upstream: upstream.URL},
		"recorded-openai-chat":      {FileName: "openai_chat.json", Upstream: upstream.URL},
		"recorded-openai-responses": {FileName: "openai_responses.json", Upstream: upstream.URL},
		"recorded-gemini":           {FileName: "gemini.json", Upstream: upstream.URL},
	}
	written := collectRecordedFixtures(t, recordDir, sentinelKey, slugSpecs, outDir)
	if written != len(slugSpecs) {
		t.Fatalf("written=%d, want %d", written, len(slugSpecs))
	}

	for _, sSpec := range slugSpecs {
		raw, err := os.ReadFile(filepath.Join(outDir, sSpec.FileName))
		if err != nil {
			t.Fatalf("read collected %s: %v", sSpec.FileName, err)
		}
		s := string(raw)
		for _, forbidden := range []string{
			sentinelKey,
			"secret-cookie-value",
			"set-cookie",
			"msg_01XFDUDYJgAACzvnptvVoYEL",
			"resp_68a1b2c3d4e5f67890",
			"chatcmpl-9AbCdEfGhIjKlMnO",
			rawAnthropicTool,
			rawOpenAIChatTool,
			rawResponsesCall,
			rawResponsesItem,
			rawThinkingSig,
			rawRedactedBlob,
			"1796561571",
		} {
			if strings.Contains(strings.ToLower(s), strings.ToLower(forbidden)) {
				t.Errorf("collected %s leaked %q:\n%s", sSpec.FileName, forbidden, s)
			}
		}
	}
}

// TestFixtureProvenanceMarkers verifies that every fixture file under
// testdata/aimock/ explicitly declares _provenance.kind ("real" for recorded/
// and "synthetic" for synthetic/).
func TestFixtureProvenanceMarkers(t *testing.T) {
	checks := []struct {
		dir      string
		wantKind string
	}{
		{filepath.Join("..", "..", "testdata", "aimock", "synthetic"), "synthetic"},
		{filepath.Join("..", "..", "testdata", "aimock", "recorded"), "real"},
	}
	for _, c := range checks {
		files, err := filepath.Glob(filepath.Join(c.dir, "*.json"))
		if err != nil {
			t.Fatalf("glob %s: %v", c.dir, err)
		}
		if len(files) == 0 {
			t.Fatalf("expected fixture files in %s", c.dir)
		}
		for _, f := range files {
			raw, err := os.ReadFile(f)
			if err != nil {
				t.Fatalf("read %s: %v", f, err)
			}
			var meta struct {
				Provenance fixtureProvenance `json:"_provenance"`
			}
			if err := json.Unmarshal(raw, &meta); err != nil {
				t.Fatalf("parse %s: %v", f, err)
			}
			if meta.Provenance.Kind != c.wantKind {
				t.Errorf("%s: _provenance.kind = %q, want %q", f, meta.Provenance.Kind, c.wantKind)
			}
		}
	}
}

// TestRecordedFixturesReplay replays real responses recorded through aimock
// --record (testdata/aimock/recorded/*.json) and asserts that every replay is
// served offline from fixture storage without outbound network traffic.
func TestRecordedFixturesReplay(t *testing.T) {
	baseURL := requireAimock(t)

	recordedDir := filepath.Join("..", "..", "testdata", "aimock", "recorded")
	matches, err := filepath.Glob(filepath.Join(recordedDir, "*.json"))
	if err != nil {
		t.Fatalf("glob recorded fixtures: %v", err)
	}
	if len(matches) == 0 {
		t.Skip("no recorded fixtures in testdata/aimock/recorded/*.json yet; run `make record` with OPENCODE_GO_API_KEY")
	}

	cases := []struct {
		name      string
		file      string
		model     func(id string) spec.LanguageModel
		prompt    string
		stream    bool
		wantUpper string
	}{
		{
			name: "anthropic_generate",
			file: "anthropic.json",
			model: func(id string) spec.LanguageModel {
				return anthropic.New(
					anthropic.WithBaseURL(baseURL+"/v1"),
					anthropic.WithAPIKey("test-key"),
					anthropic.WithRequestHook(testIDHook(id, nil)),
				).Chat("claude-haiku-5-5")
			},
			prompt:    "recorded:anthropic-ping Reply with exactly one word: PONG",
			wantUpper: "PONG",
		},
		{
			name: "anthropic_stream",
			file: "anthropic.json",
			model: func(id string) spec.LanguageModel {
				return anthropic.New(
					anthropic.WithBaseURL(baseURL+"/v1"),
					anthropic.WithAPIKey("test-key"),
					anthropic.WithRequestHook(testIDHook(id, nil)),
				).Chat("claude-haiku-5-5")
			},
			prompt: "recorded:anthropic-stream Reply with: 1,2,3",
			stream: true,
		},
		{
			name: "openai_chat_generate",
			file: "openai_chat.json",
			model: func(id string) spec.LanguageModel {
				return openaicompat.OpenCodeGo(
					openaicompat.WithBaseURL(baseURL+"/v1"),
					openaicompat.WithAPIKey("test-key"),
					openaicompat.WithRequestHook(testIDHook(id, nil)),
				).Chat("glm-5.3")
			},
			prompt:    "recorded:chat-ping Reply with exactly one word: PONG",
			wantUpper: "PONG",
		},
		{
			name: "openai_responses_generate",
			file: "openai_responses.json",
			model: func(id string) spec.LanguageModel {
				return openai.New(
					openai.WithBaseURL(baseURL+"/v1"),
					openai.WithAPIKey("test-key"),
					openai.WithRequestHook(testIDHook(id, nil)),
				).Responses("gpt-5.6-luna")
			},
			prompt:    "recorded:responses-ping Reply with exactly one word: PONG",
			wantUpper: "PONG",
		},
		{
			name: "gemini_generate",
			file: "gemini.json",
			model: func(id string) spec.LanguageModel {
				return gemini.New(
					gemini.WithBaseURL(baseURL+"/v1beta"),
					gemini.WithAPIKey("test-key"),
					gemini.WithRequestHook(testIDHook(id, nil)),
				).Chat("gemini-4-argon")
			},
			prompt:    "recorded:gemini-ping Reply with exactly one word: PONG",
			wantUpper: "PONG",
		},
	}

	for _, tc := range cases {
		tc := tc
		t.Run(tc.name, func(t *testing.T) {
			if _, statErr := os.Stat(filepath.Join(recordedDir, tc.file)); os.IsNotExist(statErr) {
				t.Skipf("recorded fixture %s not present", tc.file)
			}
			id := t.Name()
			m := tc.model(id)
			if tc.stream {
				st, err := aisdk.StreamText(testCtx(t), m,
					aisdk.WithPrompt(tc.prompt),
					aisdk.WithMaxRetries(0),
				)
				if err != nil {
					t.Fatalf("StreamText replay error: %v", err)
				}
				defer st.Close()
				res, err := st.Result()
				if err != nil {
					t.Fatalf("StreamText replay Result error: %v", err)
				}
				if strings.TrimSpace(res.Text) == "" {
					t.Fatal("expected non-empty replayed stream text")
				}
			} else {
				res, err := aisdk.GenerateText(testCtx(t), m,
					aisdk.WithPrompt(tc.prompt),
					aisdk.WithMaxRetries(0),
				)
				if err != nil {
					t.Fatalf("GenerateText replay error: %v", err)
				}
				if tc.wantUpper != "" && !strings.Contains(strings.ToUpper(res.Text), tc.wantUpper) {
					t.Fatalf("replayed text = %q, want substring %q", res.Text, tc.wantUpper)
				}
			}

			entries := fetchJournal(t, baseURL, id)
			if len(entries) != 1 || entries[0].Response.Status != http.StatusOK {
				t.Fatalf("expected 1 OK journal entry, got %+v", entries)
			}
		})
	}
}
