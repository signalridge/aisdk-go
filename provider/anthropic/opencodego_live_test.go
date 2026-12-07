//go:build live

package anthropic_test

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/signalridge/aisdk-go"
	"github.com/signalridge/aisdk-go/internal/uuidv7"
	"github.com/signalridge/aisdk-go/internal/vcr"
	"github.com/signalridge/aisdk-go/provider/anthropic"
	"github.com/signalridge/aisdk-go/spec"
)

const openCodeGoAnthropicBaseURL = "https://opencode.ai/inference/go/anthropic/v1"

var openCodeGoAnthropicModels = []string{
	"claude-haiku-5-5",
	"qwen3.8-flash",
	"minimax-m3",
}

func requireOpenCodeGoKey(t *testing.T) string {
	t.Helper()
	apiKey := strings.TrimSpace(os.Getenv("OPENCODE_GO_API_KEY"))
	if apiKey == "" {
		t.Skip("OPENCODE_GO_API_KEY not set; skipping live OpenCode Go Anthropic test")
	}
	return apiKey
}

func liveAnthropicSetup(t *testing.T, cassetteName string, sendSession bool, extraOpts ...anthropic.Option) (*anthropic.Provider, func()) {
	t.Helper()
	apiKey := requireOpenCodeGoKey(t)

	opts := []anthropic.Option{
		anthropic.WithBaseURL(openCodeGoAnthropicBaseURL),
		anthropic.WithAPIKey(apiKey),
		anthropic.WithUserAgent("aisdk-go-live-test/" + aisdk.Version),
	}
	if sendSession {
		opts = append(opts, anthropic.WithSessionHeader("x-opencode-session"))
	}

	cleanup := func() {}
	if os.Getenv("RECORD_CASSETTES") == "1" && cassetteName != "" {
		path := filepath.Join("..", "..", "testdata", "cassettes", "anthropic", cassetteName)
		rec, err := vcr.New(path, vcr.ModeRecord)
		if err != nil {
			t.Fatalf("vcr record init: %v", err)
		}
		opts = append(opts, anthropic.WithHTTPClient(rec.Client()))
		cleanup = func() {
			if err := rec.Save(); err != nil {
				t.Errorf("save cassette %s: %v", path, err)
			}
		}
	} else {
		opts = append(opts, anthropic.WithHTTPClient(&http.Client{}))
	}
	opts = append(opts, extraOpts...)
	return anthropic.New(opts...), cleanup
}

type closeTrackingTransport struct {
	base   http.RoundTripper
	opened atomic.Int64
	closed atomic.Int64
}

func (tr *closeTrackingTransport) RoundTrip(req *http.Request) (*http.Response, error) {
	base := tr.base
	if base == nil {
		base = http.DefaultTransport
	}
	resp, err := base.RoundTrip(req)
	if err != nil {
		return nil, err
	}
	tr.opened.Add(1)
	resp.Body = &trackedReadCloser{
		ReadCloser: resp.Body,
		onClose:    func() { tr.closed.Add(1) },
	}
	return resp, nil
}

type trackedReadCloser struct {
	io.ReadCloser
	once    sync.Once
	onClose func()
}

func (tc *trackedReadCloser) Close() error {
	err := tc.ReadCloser.Close()
	tc.once.Do(func() {
		if tc.onClose != nil {
			tc.onClose()
		}
	})
	return err
}

func logAPIErrorDetails(t *testing.T, label string, err error) {
	t.Helper()
	var apiErr *spec.APIError
	if errors.As(err, &apiErr) {
		t.Logf("%s APIError: status=%d code=%q type=%q msg=%q raw=%q", label, apiErr.StatusCode, apiErr.Code, apiErr.Type, apiErr.Message, apiErr.RawBody)
	}
}

func TestLiveOpenCodeGoAnthropicGenerate(t *testing.T) {
	requireOpenCodeGoKey(t)

	for _, modelID := range openCodeGoAnthropicModels {
		t.Run(modelID, func(t *testing.T) {
			cassette := "live_opencodego_anthropic_" + modelID + "_generate.json"
			// Probe first model without x-opencode-session to test gateway session header requirement.
			sendSession := modelID != openCodeGoAnthropicModels[0]
			p, done := liveAnthropicSetup(t, cassette, sendSession)

			ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
			defer cancel()

			res, err := aisdk.GenerateText(ctx, p.Chat(modelID),
				aisdk.WithPrompt("Reply with exactly the single word: PONG"),
				aisdk.WithMaxOutputTokens(1024),
				aisdk.WithMaxRetries(0),
			)
			if err != nil && !sendSession && errors.Is(err, spec.ErrMissingSession) {
				t.Logf("PROBE %s without x-opencode-session => ErrMissingSession (session header REQUIRED on %s)", modelID, openCodeGoAnthropicBaseURL)
				p, done = liveAnthropicSetup(t, cassette, true)
				res, err = aisdk.GenerateText(ctx, p.Chat(modelID),
					aisdk.WithPrompt("Reply with exactly the single word: PONG"),
					aisdk.WithMaxOutputTokens(1024),
				)
			} else if err == nil && !sendSession {
				t.Logf("PROBE %s without x-opencode-session => ACCEPTED (session header NOT required on %s)", modelID, openCodeGoAnthropicBaseURL)
			}
			if err != nil {
				logAPIErrorDetails(t, modelID+" generate", err)
				t.Fatalf("GenerateText(%s) failed: %v", modelID, err)
			}
			done()

			if !strings.Contains(strings.ToUpper(res.Text), "PONG") {
				t.Fatalf("expected PONG in response for %s, got %q (reasoning=%q)", modelID, res.Text, res.Reasoning)
			}
			if res.Usage.InputTokens <= 0 || res.Usage.OutputTokens <= 0 {
				t.Errorf("expected non-zero usage for %s, got %+v", modelID, res.Usage)
			}
			t.Logf("model=%s text=%q reasoning_len=%d finish=%s(%s) usage=%+v meta=%+v",
				modelID, res.Text, len(res.Reasoning), res.FinishReason, res.RawFinishReason, res.TotalUsage, res.ProviderMetadata)
		})
	}
}

func TestLiveOpenCodeGoAnthropicStream(t *testing.T) {
	requireOpenCodeGoKey(t)

	for _, modelID := range openCodeGoAnthropicModels {
		t.Run(modelID, func(t *testing.T) {
			cassette := "live_opencodego_anthropic_" + modelID + "_stream.json"
			p, done := liveAnthropicSetup(t, cassette, true)
			defer done()

			ctx, cancel := context.WithTimeout(context.Background(), 90*time.Second)
			defer cancel()

			st, err := aisdk.StreamText(ctx, p.Chat(modelID),
				aisdk.WithPrompt("Count from 1 to 5 separated by commas."),
				aisdk.WithMaxOutputTokens(1024),
			)
			if err != nil {
				logAPIErrorDetails(t, modelID+" stream init", err)
				t.Fatalf("StreamText(%s) init failed: %v", modelID, err)
			}

			var textDeltas, reasoningDeltas int
			for part, sErr := range st.Parts() {
				if sErr != nil {
					logAPIErrorDetails(t, modelID+" stream", sErr)
					t.Fatalf("StreamText(%s) error: %v", modelID, sErr)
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
				t.Fatalf("StreamText(%s) Result failed: %v", modelID, err)
			}
			if textDeltas+reasoningDeltas == 0 || strings.TrimSpace(res.Text) == "" {
				t.Fatalf("expected streamed deltas and non-empty text for %s: textDeltas=%d reasoningDeltas=%d text=%q",
					modelID, textDeltas, reasoningDeltas, res.Text)
			}
			t.Logf("model=%s textDeltas=%d reasoningDeltas=%d text=%q finish=%s usage=%+v meta=%+v",
				modelID, textDeltas, reasoningDeltas, res.Text, res.FinishReason, res.TotalUsage, res.ProviderMetadata)
		})
	}

	t.Run("claude-haiku-5-5/early_break", func(t *testing.T) {
		tracker := &closeTrackingTransport{}
		p, _ := liveAnthropicSetup(t, "", true, anthropic.WithHTTPClient(&http.Client{Transport: tracker}))

		runtime.GC()
		time.Sleep(20 * time.Millisecond)
		before := runtime.NumGoroutine()

		ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
		defer cancel()

		st, err := aisdk.StreamText(ctx, p.Chat("claude-haiku-5-5"),
			aisdk.WithPrompt("Write a 150 word summary about Go concurrency."),
			aisdk.WithMaxOutputTokens(512),
		)
		if err != nil {
			logAPIErrorDetails(t, "early_break init", err)
			t.Fatalf("StreamText early_break init failed: %v", err)
		}
		deltas := 0
		for part, sErr := range st.Parts() {
			if sErr != nil {
				t.Fatalf("early_break stream error: %v", sErr)
			}
			if part.Type == spec.StreamPartTextDelta || part.Type == spec.StreamPartReasoningDelta {
				deltas++
				if deltas >= 2 {
					break
				}
			}
		}
		if deltas < 1 {
			t.Fatal("expected at least 1 stream delta before early break")
		}
		if tracker.opened.Load() != 1 || tracker.closed.Load() != 1 {
			t.Fatalf("expected HTTP body closed immediately on early break: opened=%d closed=%d", tracker.opened.Load(), tracker.closed.Load())
		}
		runtime.GC()
		time.Sleep(50 * time.Millisecond)
		after := runtime.NumGoroutine()
		t.Logf("early break deltas=%d bodyClosed=%d goroutines before=%d after=%d", deltas, tracker.closed.Load(), before, after)
	})
}

func TestLiveOpenCodeGoAnthropicTools(t *testing.T) {
	requireOpenCodeGoKey(t)

	type AddIn struct {
		A int `json:"a"`
		B int `json:"b"`
	}
	type AddOut struct {
		Sum int `json:"sum"`
	}

	for _, modelID := range openCodeGoAnthropicModels {
		t.Run(modelID, func(t *testing.T) {
			cassette := "live_opencodego_anthropic_" + modelID + "_tools.json"
			p, done := liveAnthropicSetup(t, cassette, true)
			defer done()

			toolCalled := false
			addTool := aisdk.NewTool("add_numbers", "Add two integers a and b and return their exact sum.", func(_ context.Context, in AddIn) (AddOut, error) {
				toolCalled = true
				return AddOut{Sum: in.A + in.B}, nil
			})

			ctx, cancel := context.WithTimeout(context.Background(), 90*time.Second)
			defer cancel()

			res, err := aisdk.GenerateText(ctx, p.Chat(modelID),
				aisdk.WithSystem("Always call the add_numbers tool for arithmetic."),
				aisdk.WithPrompt("What is 347 + 589? Use add_numbers and report the result."),
				aisdk.WithTools(addTool),
				aisdk.WithMaxSteps(4),
				aisdk.WithMaxOutputTokens(1024),
			)
			if err != nil {
				logAPIErrorDetails(t, modelID+" tools", err)
				t.Fatalf("GenerateText tools(%s) failed: %v", modelID, err)
			}
			if !toolCalled {
				t.Fatalf("expected add_numbers tool to be called for %s (text=%q)", modelID, res.Text)
			}
			if !strings.Contains(res.Text, "936") {
				t.Fatalf("expected 936 in final answer for %s, got %q", modelID, res.Text)
			}
			t.Logf("model=%s steps=%d final=%q usage=%+v", modelID, len(res.Steps), res.Text, res.TotalUsage)
		})
	}
}

func TestLiveOpenCodeGoAnthropicObject(t *testing.T) {
	requireOpenCodeGoKey(t)

	type CapitalInfo struct {
		City    string `json:"city" jsonschema:"description=Capital city name"`
		Country string `json:"country" jsonschema:"description=Country name"`
	}

	for _, modelID := range openCodeGoAnthropicModels {
		if modelID == "minimax-m3" {
			// Per OpenCode Go catalog, minimax-m3 does not support native structured_output
			// (live probe confirmed output_config.format is silently ignored with HTTP 200 plain text).
			t.Run(modelID+"/prompt_json", func(t *testing.T) {
				cassette := "live_opencodego_anthropic_" + modelID + "_object_prompt.json"
				p, done := liveAnthropicSetup(t, cassette, true)
				defer done()

				ctx, cancel := context.WithTimeout(context.Background(), 90*time.Second)
				defer cancel()

				res, err := aisdk.GenerateObject[CapitalInfo](ctx, p.Chat(modelID),
					aisdk.WithObjectPrompt("Return the capital city of Japan."),
					aisdk.WithOutputMode(aisdk.OutputModePromptJSON),
					aisdk.WithObjectMaxOutputTokens(2048),
				)
				if err != nil {
					logAPIErrorDetails(t, modelID+" object prompt_json", err)
					t.Fatalf("GenerateObject(%s) prompt_json failed: %v", modelID, err)
				}
				if !strings.EqualFold(res.Object.City, "Tokyo") || !strings.EqualFold(res.Object.Country, "Japan") {
					t.Fatalf("unexpected object for %s: %+v (mode=%s raw=%q)", modelID, res.Object, res.ModeUsed, res.RawText)
				}
				t.Logf("model=%s mode=%s warnings=%+v obj=%+v usage=%+v", modelID, res.ModeUsed, res.Warnings, res.Object, res.Usage)
			})
			continue
		}
		t.Run(modelID+"/auto", func(t *testing.T) {
			cassette := "live_opencodego_anthropic_" + modelID + "_object.json"
			p, done := liveAnthropicSetup(t, cassette, true)
			defer done()

			ctx, cancel := context.WithTimeout(context.Background(), 90*time.Second)
			defer cancel()

			res, err := aisdk.GenerateObject[CapitalInfo](ctx, p.Chat(modelID),
				aisdk.WithObjectPrompt("Return the capital city of Japan."),
				aisdk.WithObjectMaxOutputTokens(2048),
			)
			if err != nil {
				logAPIErrorDetails(t, modelID+" object auto", err)
				t.Fatalf("GenerateObject(%s) auto failed: %v", modelID, err)
			}
			if !strings.EqualFold(res.Object.City, "Tokyo") || !strings.EqualFold(res.Object.Country, "Japan") {
				t.Fatalf("unexpected object for %s: %+v (mode=%s raw=%q)", modelID, res.Object, res.ModeUsed, res.RawText)
			}
			t.Logf("model=%s mode=%s warnings=%+v obj=%+v usage=%+v", modelID, res.ModeUsed, res.Warnings, res.Object, res.Usage)
		})
	}

	t.Run("claude-haiku-5-5/tool_call", func(t *testing.T) {
		cassette := "live_opencodego_anthropic_claude-haiku-5-5_object_tool.json"
		p, done := liveAnthropicSetup(t, cassette, true)
		defer done()

		ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
		defer cancel()

		res, err := aisdk.GenerateObject[CapitalInfo](ctx, p.Chat("claude-haiku-5-5"),
			aisdk.WithObjectPrompt("Return the capital city of France."),
			aisdk.WithOutputMode(aisdk.OutputModeToolCall),
			aisdk.WithObjectMaxOutputTokens(1024),
		)
		if err != nil {
			logAPIErrorDetails(t, "claude-haiku-5-5 object tool_call", err)
			t.Fatalf("GenerateObject tool_call failed: %v", err)
		}
		if !strings.EqualFold(res.Object.City, "Paris") || !strings.EqualFold(res.Object.Country, "France") {
			t.Fatalf("unexpected tool_call object: %+v (raw=%q)", res.Object, res.RawText)
		}
		t.Logf("mode=%s obj=%+v usage=%+v", res.ModeUsed, res.Object, res.Usage)
	})
}

func TestLiveOpenCodeGoAnthropicThinkingRoundTrip(t *testing.T) {
	requireOpenCodeGoKey(t)

	type MulIn struct {
		A int `json:"a"`
		B int `json:"b"`
	}
	type MulOut struct {
		Product int `json:"product"`
	}

	verifySignedThinkingRoundTrip := func(t *testing.T, label string, res *aisdk.GenerateTextResult) {
		t.Helper()
		verifiedRoundTrips := 0
		for i := 0; i < len(res.Steps)-1; i++ {
			var stepThinking []spec.ReasoningPart
			for _, part := range res.Steps[i].Content {
				if rp, ok := part.(spec.ReasoningPart); ok && (rp.Signature != "" || rp.RedactedData != "") {
					stepThinking = append(stepThinking, rp)
				}
			}
			if len(stepThinking) == 0 {
				continue
			}
			var nextReq struct {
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
			if err := json.Unmarshal(res.Steps[i+1].Request.Body, &nextReq); err != nil {
				t.Fatalf("%s: decode step %d request body: %v", label, i+1, err)
			}
			for _, want := range stepThinking {
				matched := false
				for _, m := range nextReq.Messages {
					if m.Role != "assistant" {
						continue
					}
					for _, blk := range m.Content {
						if want.Signature != "" && blk.Type == "thinking" && blk.Signature == want.Signature && blk.Thinking == want.Text {
							matched = true
							break
						}
						if want.RedactedData != "" && blk.Type == "redacted_thinking" && blk.Data == want.RedactedData {
							matched = true
							break
						}
					}
					if matched {
						break
					}
				}
				if !matched {
					t.Fatalf("%s: step %d request dropped or altered signed/redacted thinking block from step %d (want sigLen=%d redactedLen=%d)",
						label, i+1, i, len(want.Signature), len(want.RedactedData))
				}
			}
			verifiedRoundTrips++
		}
		if verifiedRoundTrips == 0 {
			t.Fatalf("%s: no pre-tool step emitted a signed or redacted thinking block to round-trip (steps=%d totalUsage=%+v)",
				label, len(res.Steps), res.TotalUsage)
		}
		if res.TotalUsage.ReasoningTokens <= 0 {
			t.Errorf("%s: expected ReasoningTokens > 0 from output_tokens_details.thinking_tokens, got %+v", label, res.TotalUsage)
		}
		t.Logf("%s: verified %d signed thinking round-trip(s); steps=%d totalUsage=%+v final=%q",
			label, verifiedRoundTrips, len(res.Steps), res.TotalUsage, res.Text)
	}

	t.Run("generate_multistep_signed_thinking", func(t *testing.T) {
		cassette := "live_opencodego_anthropic_claude-haiku-5-5_thinking_tools.json"
		p, done := liveAnthropicSetup(t, cassette, true)
		defer done()

		toolCalled := false
		mulTool := aisdk.NewTool("multiply_numbers", "Multiply two integers a and b and return their exact product.", func(_ context.Context, in MulIn) (MulOut, error) {
			toolCalled = true
			return MulOut{Product: in.A * in.B}, nil
		})

		ctx, cancel := context.WithTimeout(context.Background(), 90*time.Second)
		defer cancel()

		res, err := aisdk.GenerateText(ctx, p.Chat("claude-haiku-5-5"),
			aisdk.WithSystem("Solve the geometry puzzle carefully to find the two integers, then always call multiply_numbers to compute their product."),
			aisdk.WithPrompt("A rectangle has perimeter 44 and its length is 4 more than its width. Work out its integer length and width first, then call multiply_numbers with them and report the area."),
			aisdk.WithTools(mulTool),
			aisdk.WithMaxSteps(4),
			aisdk.WithMaxOutputTokens(2048),
			aisdk.WithProviderOptions(anthropic.WithProviderOptions(anthropic.CallOptions{
				Thinking: &anthropic.Thinking{Type: "adaptive", Display: "summarized"},
				Effort:   "high",
			})),
		)
		if err != nil {
			logAPIErrorDetails(t, "thinking generate", err)
			t.Fatalf("GenerateText thinking round-trip failed: %v", err)
		}

		if !toolCalled || len(res.Steps) < 2 {
			t.Fatalf("expected multi-step tool call: toolCalled=%v steps=%d text=%q", toolCalled, len(res.Steps), res.Text)
		}
		if !strings.Contains(res.Text, "117") {
			t.Fatalf("expected 117 in final answer, got %q", res.Text)
		}
		verifySignedThinkingRoundTrip(t, "generate", res)
	})

	t.Run("stream_multistep_signed_thinking", func(t *testing.T) {
		cassette := "live_opencodego_anthropic_claude-haiku-5-5_stream_thinking_tools.json"
		p, done := liveAnthropicSetup(t, cassette, true)
		defer done()

		toolCalled := false
		mulTool := aisdk.NewTool("multiply_numbers", "Multiply two integers a and b and return their exact product.", func(_ context.Context, in MulIn) (MulOut, error) {
			toolCalled = true
			return MulOut{Product: in.A * in.B}, nil
		})

		ctx, cancel := context.WithTimeout(context.Background(), 90*time.Second)
		defer cancel()

		st, err := aisdk.StreamText(ctx, p.Chat("claude-haiku-5-5"),
			aisdk.WithSystem("Solve the geometry puzzle carefully to find the two integers, then always call multiply_numbers to compute their product."),
			aisdk.WithPrompt("A rectangle has perimeter 48 and its length is 4 more than its width. Work out its integer length and width first, then call multiply_numbers with them and report the area."),
			aisdk.WithTools(mulTool),
			aisdk.WithMaxSteps(4),
			aisdk.WithMaxOutputTokens(2048),
			aisdk.WithProviderOptions(anthropic.WithProviderOptions(anthropic.CallOptions{
				Thinking: &anthropic.Thinking{Type: "adaptive", Display: "summarized"},
				Effort:   "high",
			})),
		)
		if err != nil {
			logAPIErrorDetails(t, "thinking stream init", err)
			t.Fatalf("StreamText thinking round-trip init failed: %v", err)
		}
		sigParts := 0
		for part, sErr := range st.Parts() {
			if sErr != nil {
				logAPIErrorDetails(t, "thinking stream", sErr)
				t.Fatalf("StreamText thinking round-trip error: %v", sErr)
			}
			if (part.Type == spec.StreamPartReasoningEnd || part.Type == spec.StreamPartReasoningDelta) && part.Signature != "" {
				sigParts++
			}
		}
		res, err := st.Result()
		if err != nil {
			logAPIErrorDetails(t, "thinking stream result", err)
			t.Fatalf("StreamText thinking round-trip result failed: %v", err)
		}

		if !toolCalled || len(res.Steps) < 2 {
			t.Fatalf("expected multi-step tool call: toolCalled=%v steps=%d text=%q", toolCalled, len(res.Steps), res.Text)
		}
		if !strings.Contains(res.Text, "140") {
			t.Fatalf("expected 140 in final answer, got %q", res.Text)
		}
		if sigParts == 0 {
			t.Errorf("expected at least one streamed reasoning part carrying Signature")
		}
		verifySignedThinkingRoundTrip(t, "stream", res)
	})
}

func TestLiveOpenCodeGoAnthropicCacheUsage(t *testing.T) {
	requireOpenCodeGoKey(t)

	cassette := "live_opencodego_anthropic_claude-haiku-5-5_cache.json"
	p, done := liveAnthropicSetup(t, cassette, true)
	defer done()

	// Build a deterministic >2048-token system prompt so Haiku prompt caching can engage.
	var sb strings.Builder
	sb.WriteString("You are a concise assistant. Follow the user's exact reply instructions.\nReference table:\n")
	for i := 1; i <= 260; i++ {
		sb.WriteString("Entry: item number and stable reference documentation line for prompt cache prefix testing in Go SDK verification.\n")
	}
	sysMsg := spec.SystemMessage(sb.String())
	sysMsg.ProviderOptions = anthropic.WithProviderOptions(anthropic.CallOptions{
		CacheControl: &anthropic.CacheControl{Type: "ephemeral"},
	})

	ctx, cancel := context.WithTimeout(context.Background(), 90*time.Second)
	defer cancel()

	res1, err := aisdk.GenerateText(ctx, p.Chat("claude-haiku-5-5"),
		aisdk.WithMessages(sysMsg, spec.UserMessage("Reply with exactly the single letter: A")),
		aisdk.WithMaxOutputTokens(32),
	)
	if err != nil {
		logAPIErrorDetails(t, "cache call 1", err)
		t.Fatalf("cache call 1 failed: %v", err)
	}
	res2, err := aisdk.GenerateText(ctx, p.Chat("claude-haiku-5-5"),
		aisdk.WithMessages(sysMsg, spec.UserMessage("Reply with exactly the single letter: B")),
		aisdk.WithMaxOutputTokens(32),
	)
	if err != nil {
		logAPIErrorDetails(t, "cache call 2", err)
		t.Fatalf("cache call 2 failed: %v", err)
	}

	verifyUsageMatchesRaw := func(label string, res *aisdk.GenerateTextResult) {
		var wire struct {
			Usage struct {
				InputTokens              int `json:"input_tokens"`
				OutputTokens             int `json:"output_tokens"`
				CacheCreationInputTokens int `json:"cache_creation_input_tokens"`
				CacheReadInputTokens     int `json:"cache_read_input_tokens"`
			} `json:"usage"`
		}
		if uErr := json.Unmarshal(res.Response.Body, &wire); uErr != nil {
			t.Fatalf("%s unmarshal raw response: %v", label, uErr)
		}
		if res.Usage.CacheCreationTokens != wire.Usage.CacheCreationInputTokens ||
			res.Usage.CacheReadTokens != wire.Usage.CacheReadInputTokens ||
			res.Usage.CachedInputTokens != wire.Usage.CacheReadInputTokens {
			t.Errorf("%s cache usage mismatch: got=%+v raw=%+v", label, res.Usage, wire.Usage)
		}
		t.Logf("%s text=%q usage=%+v rawUsage=%+v meta=%+v", label, res.Text, res.Usage, wire.Usage, res.ProviderMetadata)
	}

	verifyUsageMatchesRaw("call1", res1)
	verifyUsageMatchesRaw("call2", res2)
}

func TestLiveOpenCodeGoAnthropicBadKeyAuthError(t *testing.T) {
	requireOpenCodeGoKey(t)

	p := anthropic.New(
		anthropic.WithBaseURL(openCodeGoAnthropicBaseURL),
		anthropic.WithAPIKey("invalid-key-for-auth-test"),
		anthropic.WithUserAgent("aisdk-go-live-test/"+aisdk.Version),
		anthropic.WithHeaders(map[string]string{"x-opencode-session": uuidv7.New()}),
	)

	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()

	_, err := aisdk.GenerateText(ctx, p.Chat("claude-haiku-5-5"),
		aisdk.WithPrompt("hi"),
		aisdk.WithMaxOutputTokens(16),
		aisdk.WithMaxRetries(0),
	)
	if err == nil {
		t.Fatal("expected auth error with invalid key, got nil")
	}
	logAPIErrorDetails(t, "anthropic bad key", err)
	var authErr *spec.AuthError
	if !errors.Is(err, spec.ErrAuth) || !errors.As(err, &authErr) {
		t.Fatalf("expected AuthError (ErrAuth), got %T: %v", err, err)
	}
	t.Logf("anthropic bad key mapped cleanly to AuthError: status=%d msg=%q", authErr.StatusCode, authErr.Message)
}
