package anthropic_test

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"regexp"
	"strings"
	"testing"

	"github.com/signalridge/aisdk-go"
	"github.com/signalridge/aisdk-go/internal/vcr"
	"github.com/signalridge/aisdk-go/provider/anthropic"
	"github.com/signalridge/aisdk-go/spec"
)

const openCodeGoAnthropicReplayBaseURL = "https://opencode.ai/inference/go/anthropic/v1"

func newAnthropicReplayProvider(rec *vcr.Recorder) *anthropic.Provider {
	return anthropic.New(
		anthropic.WithBaseURL(openCodeGoAnthropicReplayBaseURL),
		anthropic.WithAPIKey("redacted-test-key"),
		anthropic.WithUserAgent("aisdk-go-live-test/"+aisdk.Version),
		anthropic.WithSessionHeader("x-opencode-session"),
		anthropic.WithHTTPClient(rec.Client()),
	)
}

func TestOpenCodeGoAnthropicLiveCassettesReplay(t *testing.T) {
	models := []string{"claude-haiku-5-5", "qwen3.8-flash", "minimax-m3"}

	for _, modelID := range models {
		t.Run("generate/"+modelID, func(t *testing.T) {
			rec, err := vcr.New(cassettePath("live_opencodego_anthropic_"+modelID+"_generate.json"), vcr.ModeReplay)
			if err != nil {
				t.Fatalf("vcr load: %v", err)
			}
			p := newAnthropicReplayProvider(rec)
			res, err := aisdk.GenerateText(context.Background(), p.Chat(modelID),
				aisdk.WithPrompt("Reply with exactly the single word: PONG"),
				aisdk.WithMaxOutputTokens(1024),
			)
			if err != nil {
				t.Fatalf("GenerateText replay(%s): %v", modelID, err)
			}
			if !strings.Contains(strings.ToUpper(res.Text), "PONG") {
				t.Fatalf("model=%s text=%q, want PONG", modelID, res.Text)
			}
			if res.Usage.InputTokens <= 0 || res.Usage.OutputTokens <= 0 {
				t.Errorf("model=%s unexpected usage: %+v", modelID, res.Usage)
			}
			if rec.BodiesOpened() != 1 || rec.BodiesClosed() != 1 || rec.Remaining() != 0 {
				t.Errorf("vcr stats: opened=%d closed=%d rem=%d", rec.BodiesOpened(), rec.BodiesClosed(), rec.Remaining())
			}
		})

		t.Run("stream/"+modelID, func(t *testing.T) {
			rec, err := vcr.New(cassettePath("live_opencodego_anthropic_"+modelID+"_stream.json"), vcr.ModeReplay, vcr.WithChunkSize(17))
			if err != nil {
				t.Fatalf("vcr load: %v", err)
			}
			p := newAnthropicReplayProvider(rec)
			st, err := aisdk.StreamText(context.Background(), p.Chat(modelID),
				aisdk.WithPrompt("Count from 1 to 5 separated by commas."),
				aisdk.WithMaxOutputTokens(1024),
			)
			if err != nil {
				t.Fatalf("StreamText replay(%s): %v", modelID, err)
			}
			res, err := st.Result()
			if err != nil {
				t.Fatalf("Result(%s): %v", modelID, err)
			}
			if !strings.Contains(res.Text, "5") {
				t.Fatalf("model=%s unexpected streamed text=%q", modelID, res.Text)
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
			rec, err := vcr.New(cassettePath("live_opencodego_anthropic_"+modelID+"_tools.json"), vcr.ModeReplay)
			if err != nil {
				t.Fatalf("vcr load: %v", err)
			}
			p := newAnthropicReplayProvider(rec)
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
				aisdk.WithMaxOutputTokens(1024),
			)
			if err != nil {
				t.Fatalf("tools replay(%s): %v", modelID, err)
			}
			if !called || len(res.Steps) != 2 || !strings.Contains(res.Text, "936") {
				t.Fatalf("unexpected tools result(%s): called=%v steps=%d text=%q", modelID, called, len(res.Steps), res.Text)
			}
			if rec.BodiesOpened() != 2 || rec.BodiesClosed() != 2 || rec.Remaining() != 0 {
				t.Errorf("vcr stats: opened=%d closed=%d rem=%d", rec.BodiesOpened(), rec.BodiesClosed(), rec.Remaining())
			}
		})
	}

	// Early break against real recorded Anthropic SSE stream closes body immediately.
	t.Run("stream/early_break", func(t *testing.T) {
		rec, err := vcr.New(cassettePath("live_opencodego_anthropic_qwen3.8-flash_stream.json"), vcr.ModeReplay, vcr.WithChunkSize(11))
		if err != nil {
			t.Fatalf("vcr load: %v", err)
		}
		p := newAnthropicReplayProvider(rec)
		st, err := aisdk.StreamText(context.Background(), p.Chat("qwen3.8-flash"),
			aisdk.WithPrompt("Count from 1 to 5 separated by commas."),
			aisdk.WithMaxOutputTokens(1024),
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

	// Structured outputs: native-schema, tool-call, prompt-json (minimax-m3), and silent-ignore check.
	type CapitalInfo struct {
		City    string `json:"city" jsonschema:"description=Capital city name"`
		Country string `json:"country" jsonschema:"description=Country name"`
	}
	for _, modelID := range []string{"claude-haiku-5-5", "qwen3.8-flash"} {
		t.Run("object/native/"+modelID, func(t *testing.T) {
			rec, err := vcr.New(cassettePath("live_opencodego_anthropic_"+modelID+"_object.json"), vcr.ModeReplay)
			if err != nil {
				t.Fatalf("vcr load: %v", err)
			}
			p := newAnthropicReplayProvider(rec)
			res, err := aisdk.GenerateObject[CapitalInfo](context.Background(), p.Chat(modelID),
				aisdk.WithObjectPrompt("Return the capital city of Japan."),
				aisdk.WithObjectMaxOutputTokens(2048),
			)
			if err != nil || res.ModeUsed != aisdk.OutputModeNativeSchema || res.Object.City != "Tokyo" || res.Object.Country != "Japan" {
				t.Fatalf("object native(%s) failed: res=%+v err=%v", modelID, res, err)
			}
		})
	}
	t.Run("object/tool_call/claude-haiku-5-5", func(t *testing.T) {
		rec, err := vcr.New(cassettePath("live_opencodego_anthropic_claude-haiku-5-5_object_tool.json"), vcr.ModeReplay)
		if err != nil {
			t.Fatalf("vcr load: %v", err)
		}
		p := newAnthropicReplayProvider(rec)
		res, err := aisdk.GenerateObject[CapitalInfo](context.Background(), p.Chat("claude-haiku-5-5"),
			aisdk.WithObjectPrompt("Return the capital city of France."),
			aisdk.WithOutputMode(aisdk.OutputModeToolCall),
			aisdk.WithObjectMaxOutputTokens(1024),
		)
		if err != nil || res.ModeUsed != aisdk.OutputModeToolCall || res.Object.City != "Paris" || res.Object.Country != "France" {
			t.Fatalf("object tool_call failed: res=%+v err=%v", res, err)
		}
	})
	t.Run("object/prompt_json/minimax-m3", func(t *testing.T) {
		rec, err := vcr.New(cassettePath("live_opencodego_anthropic_minimax-m3_object_prompt.json"), vcr.ModeReplay)
		if err != nil {
			t.Fatalf("vcr load: %v", err)
		}
		p := newAnthropicReplayProvider(rec)
		res, err := aisdk.GenerateObject[CapitalInfo](context.Background(), p.Chat("minimax-m3"),
			aisdk.WithObjectPrompt("Return the capital city of Japan."),
			aisdk.WithOutputMode(aisdk.OutputModePromptJSON),
			aisdk.WithObjectMaxOutputTokens(2048),
		)
		if err != nil || res.ModeUsed != aisdk.OutputModePromptJSON || res.Object.City != "Tokyo" || res.Object.Country != "Japan" {
			t.Fatalf("object prompt_json(minimax-m3) failed: res=%+v err=%v", res, err)
		}
	})
	t.Run("object/native_ignored/minimax-m3", func(t *testing.T) {
		// Replays real minimax-m3 response when sent output_config.format json_schema:
		// model silently ignores schema and returns plain text "Tokyo" -> NoObjectGeneratedError.
		rec, err := vcr.New(cassettePath("live_opencodego_anthropic_minimax-m3_object.json"), vcr.ModeReplay)
		if err != nil {
			t.Fatalf("vcr load: %v", err)
		}
		p := newAnthropicReplayProvider(rec)
		_, err = aisdk.GenerateObject[CapitalInfo](context.Background(), p.Chat("minimax-m3"),
			aisdk.WithObjectPrompt("Return the capital city of Japan."),
			aisdk.WithObjectMaxOutputTokens(2048),
		)
		if !errors.Is(err, spec.ErrNoObjectGenerated) {
			t.Fatalf("expected ErrNoObjectGenerated when minimax-m3 ignores output_config.format, got %v", err)
		}
	})

	// Prompt caching cassette replay (9392 created on call 1, 9392 read on call 2).
	t.Run("cache/claude-haiku-5-5", func(t *testing.T) {
		rec, err := vcr.New(cassettePath("live_opencodego_anthropic_claude-haiku-5-5_cache.json"), vcr.ModeReplay)
		if err != nil {
			t.Fatalf("vcr load: %v", err)
		}
		p := newAnthropicReplayProvider(rec)
		var sb strings.Builder
		sb.WriteString("You are a concise assistant. Follow the user's exact reply instructions.\nReference table:\n")
		for i := 1; i <= 260; i++ {
			sb.WriteString("Entry: item number and stable reference documentation line for prompt cache prefix testing in Go SDK verification.\n")
		}
		sysMsg := spec.SystemMessage(sb.String())
		sysMsg.ProviderOptions = anthropic.WithProviderOptions(anthropic.CallOptions{
			CacheControl: &anthropic.CacheControl{Type: "ephemeral"},
		})
		res1, err := aisdk.GenerateText(context.Background(), p.Chat("claude-haiku-5-5"),
			aisdk.WithMessages(sysMsg, spec.UserMessage("Reply with exactly the single letter: A")),
			aisdk.WithMaxOutputTokens(32),
		)
		if err != nil || res1.Text != "A" || res1.Usage.CacheCreationTokens != 9392 || res1.Usage.CacheReadTokens != 0 {
			t.Fatalf("cache call 1 mismatch: res=%+v err=%v", res1, err)
		}
		res2, err := aisdk.GenerateText(context.Background(), p.Chat("claude-haiku-5-5"),
			aisdk.WithMessages(sysMsg, spec.UserMessage("Reply with exactly the single letter: B")),
			aisdk.WithMaxOutputTokens(32),
		)
		if err != nil || res2.Text != "B" || res2.Usage.CacheReadTokens != 9392 || res2.Usage.CachedInputTokens != 9392 {
			t.Fatalf("cache call 2 mismatch: res=%+v err=%v", res2, err)
		}
	})
}

// TestOpenCodeGoAnthropicSignedThinkingRoundTripReplay verifies both GenerateText
// and StreamText multi-step signed adaptive thinking round-trips against real
// recorded claude-haiku-5-5 cassettes (regression for adaptive thinking,
// output_config.effort, output_tokens_details.thinking_tokens, and exact signature preservation).
func TestOpenCodeGoAnthropicSignedThinkingRoundTripReplay(t *testing.T) {
	type MulIn struct {
		A int `json:"a"`
		B int `json:"b"`
	}
	type MulOut struct {
		Product int `json:"product"`
	}

	assertThinkingRoundTrip := func(t *testing.T, res *aisdk.GenerateTextResult, wantAnswer string) {
		t.Helper()
		if len(res.Steps) < 2 || !strings.Contains(res.Text, wantAnswer) {
			t.Fatalf("unexpected steps=%d text=%q (want %q)", len(res.Steps), res.Text, wantAnswer)
		}
		if res.TotalUsage.ReasoningTokens <= 0 {
			t.Fatalf("expected ReasoningTokens > 0 from output_tokens_details.thinking_tokens, got %+v", res.TotalUsage)
		}
		var step0RP spec.ReasoningPart
		found := false
		for _, p := range res.Steps[0].Content {
			if rp, ok := p.(spec.ReasoningPart); ok && rp.Signature != "" {
				step0RP = rp
				found = true
				break
			}
		}
		if !found {
			t.Fatalf("expected signed ReasoningPart in step 0, got %+v", res.Steps[0].Content)
		}
		var req2 struct {
			OutputConfig struct {
				Effort string `json:"effort"`
			} `json:"output_config"`
			Thinking struct {
				Type    string `json:"type"`
				Display string `json:"display"`
			} `json:"thinking"`
			Messages []struct {
				Role    string `json:"role"`
				Content []struct {
					Type      string `json:"type"`
					Thinking  string `json:"thinking"`
					Signature string `json:"signature"`
				} `json:"content"`
			} `json:"messages"`
		}
		if err := json.Unmarshal(res.Steps[1].Request.Body, &req2); err != nil {
			t.Fatalf("decode step 2 request: %v", err)
		}
		if req2.OutputConfig.Effort != "high" || req2.Thinking.Type != "adaptive" || req2.Thinking.Display != "summarized" {
			t.Fatalf("unexpected thinking/output_config in step 2: thinking=%+v output_config=%+v", req2.Thinking, req2.OutputConfig)
		}
		matched := false
		for _, m := range req2.Messages {
			if m.Role != "assistant" {
				continue
			}
			for _, blk := range m.Content {
				if blk.Type == "thinking" && blk.Signature == step0RP.Signature && blk.Thinking == step0RP.Text {
					matched = true
				}
			}
		}
		if !matched {
			t.Fatalf("step 2 request did not preserve signed thinking block verbatim")
		}
	}

	t.Run("generate", func(t *testing.T) {
		rec, err := vcr.New(cassettePath("live_opencodego_anthropic_claude-haiku-5-5_thinking_tools.json"), vcr.ModeReplay)
		if err != nil {
			t.Fatalf("vcr load: %v", err)
		}
		p := newAnthropicReplayProvider(rec)
		mulTool := aisdk.NewTool("multiply_numbers", "Multiply two integers a and b and return their exact product.", func(_ context.Context, in MulIn) (MulOut, error) {
			return MulOut{Product: in.A * in.B}, nil
		})
		res, err := aisdk.GenerateText(context.Background(), p.Chat("claude-haiku-5-5"),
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
			t.Fatalf("GenerateText replay failed: %v", err)
		}
		assertThinkingRoundTrip(t, res, "117")
		if rec.Remaining() != 0 {
			t.Errorf("unconsumed interactions: %d", rec.Remaining())
		}
	})

	t.Run("stream", func(t *testing.T) {
		rec, err := vcr.New(cassettePath("live_opencodego_anthropic_claude-haiku-5-5_stream_thinking_tools.json"), vcr.ModeReplay, vcr.WithChunkSize(23))
		if err != nil {
			t.Fatalf("vcr load: %v", err)
		}
		p := newAnthropicReplayProvider(rec)
		mulTool := aisdk.NewTool("multiply_numbers", "Multiply two integers a and b and return their exact product.", func(_ context.Context, in MulIn) (MulOut, error) {
			return MulOut{Product: in.A * in.B}, nil
		})
		st, err := aisdk.StreamText(context.Background(), p.Chat("claude-haiku-5-5"),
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
			t.Fatalf("StreamText replay init failed: %v", err)
		}
		res, err := st.Result()
		if err != nil {
			t.Fatalf("StreamText replay Result failed: %v", err)
		}
		assertThinkingRoundTrip(t, res, "140")
		if rec.Remaining() != 0 {
			t.Errorf("unconsumed interactions: %d", rec.Remaining())
		}
	})
}

// TestAnthropicOutputConfigMergeMessageDeltaUsageAndSessionHeader is a unit
// regression test for bugs discovered during the OpenCode Go live matrix:
//   - merging output_config.effort with output_config.format (json_schema)
//   - parsing output_tokens_details.thinking_tokens and message_delta cache fields
//   - automatic stable x-opencode-session propagation via WithSessionHeader/WithSessionID
func TestAnthropicOutputConfigMergeMessageDeltaUsageAndSessionHeader(t *testing.T) {
	type Out struct {
		Answer int `json:"answer"`
	}
	uuidv7Re := regexp.MustCompile(`^[0-9a-f]{8}-[0-9a-f]{4}-7[0-9a-f]{3}-[89ab][0-9a-f]{3}-[0-9a-f]{12}$`)

	var capturedBody string
	var capturedSessions []string
	rt := rtFunc(func(r *http.Request) (*http.Response, error) {
		capturedSessions = append(capturedSessions, r.Header.Get("x-opencode-session"))
		b, _ := io.ReadAll(r.Body)
		capturedBody = string(b)
		if strings.Contains(capturedBody, `"stream":true`) {
			sse := strings.Join([]string{
				`event: message_start`,
				`data: {"type":"message_start","message":{"id":"m_s1","model":"claude-haiku-5-5","usage":{"input_tokens":10,"output_tokens":0}}}`,
				``,
				`event: content_block_start`,
				`data: {"type":"content_block_start","index":0,"content_block":{"type":"text","text":""}}`,
				``,
				`event: content_block_delta`,
				`data: {"type":"content_block_delta","index":0,"delta":{"type":"text_delta","text":"ok"}}`,
				``,
				`event: content_block_stop`,
				`data: {"type":"content_block_stop","index":0}`,
				``,
				`event: message_delta`,
				`data: {"type":"message_delta","delta":{"stop_reason":"end_turn"},"usage":{"input_tokens":12,"output_tokens":40,"cache_creation_input_tokens":100,"cache_read_input_tokens":200,"output_tokens_details":{"thinking_tokens":18}}}`,
				``,
				`event: message_stop`,
				`data: {"type":"message_stop"}`,
				``,
				``,
			}, "\n")
			return &http.Response{
				StatusCode: 200,
				Header:     http.Header{"Content-Type": {"text/event-stream"}},
				Body:       io.NopCloser(strings.NewReader(sse)),
			}, nil
		}
		return &http.Response{
			StatusCode: 200,
			Header:     http.Header{"Content-Type": {"application/json"}},
			Body:       io.NopCloser(strings.NewReader(`{"id":"m_1","model":"claude-haiku-5-5","stop_reason":"end_turn","content":[{"type":"text","text":"{\"answer\":42}"}],"usage":{"input_tokens":20,"output_tokens":30,"output_tokens_details":{"thinking_tokens":15}}}`)),
		}, nil
	})

	p := anthropic.New(
		anthropic.WithAPIKey("k"),
		anthropic.WithSessionHeader("x-opencode-session"),
		anthropic.WithHTTPClient(&http.Client{Transport: rt}),
	)

	// 1. Both ResponseFormat (output_config.format) and Effort (output_config.effort) merge cleanly.
	objRes, err := aisdk.GenerateObject[Out](context.Background(), p.Chat("claude-haiku-5-5"),
		aisdk.WithObjectPrompt("answer"),
		aisdk.WithObjectProviderOptions(anthropic.WithProviderOptions(anthropic.CallOptions{
			Thinking: &anthropic.Thinking{Type: "adaptive", Display: "summarized"},
			Effort:   "medium",
		})),
	)
	if err != nil || objRes.Object.Answer != 42 || objRes.Usage.ReasoningTokens != 15 {
		t.Fatalf("GenerateObject with effort failed: res=%+v err=%v", objRes, err)
	}
	var reqObj struct {
		OutputConfig struct {
			Effort string          `json:"effort"`
			Format json.RawMessage `json:"format"`
		} `json:"output_config"`
	}
	if err := json.Unmarshal([]byte(capturedBody), &reqObj); err != nil {
		t.Fatalf("decode object request: %v", err)
	}
	if reqObj.OutputConfig.Effort != "medium" || len(reqObj.OutputConfig.Format) == 0 {
		t.Fatalf("output_config did not merge effort and format: %s", capturedBody)
	}
	if !uuidv7Re.MatchString(capturedSessions[0]) {
		t.Fatalf("expected auto UUIDv7 x-opencode-session, got %q", capturedSessions[0])
	}

	// 2. Stream message_delta merges cache tokens and thinking_tokens into Usage + ProviderMetadata.
	pPinned := anthropic.New(
		anthropic.WithAPIKey("k"),
		anthropic.WithSessionHeader("x-opencode-session"),
		anthropic.WithSessionID("pinned-session-1"),
		anthropic.WithHTTPClient(&http.Client{Transport: rt}),
	)
	st, err := aisdk.StreamText(context.Background(), pPinned.Chat("claude-haiku-5-5"), aisdk.WithPrompt("hi"))
	if err != nil {
		t.Fatalf("StreamText init: %v", err)
	}
	sRes, err := st.Result()
	if err != nil {
		t.Fatalf("StreamText Result: %v", err)
	}
	if sRes.Usage.CacheCreationTokens != 100 || sRes.Usage.CacheReadTokens != 200 || sRes.Usage.ReasoningTokens != 18 || sRes.Usage.InputTokens != 312 {
		t.Fatalf("stream message_delta usage merge mismatch: %+v", sRes.Usage)
	}
	if capturedSessions[1] != "pinned-session-1" {
		t.Fatalf("WithSessionID override mismatch: got %q", capturedSessions[1])
	}
}

// TestAnthropicStreamSeededSignatureNoDuplicate verifies that when a gateway seeds
// content_block.signature on content_block_start and repeats the identical full
// signature in signature_delta, DoStream does not concatenate sig+sig, while normal
// multi-chunk signature_delta streams still concatenate cleanly.
func TestAnthropicStreamSeededSignatureNoDuplicate(t *testing.T) {
	t.Run("repeated_full_signature_not_duplicated", func(t *testing.T) {
		sse := strings.Join([]string{
			`event: message_start`,
			`data: {"type":"message_start","message":{"id":"m_dup","model":"claude-haiku-5-5","usage":{"input_tokens":5,"output_tokens":0}}}`,
			``,
			`event: content_block_start`,
			`data: {"type":"content_block_start","index":0,"content_block":{"type":"thinking","thinking":"","signature":"sig_exact_full"}}`,
			``,
			`event: content_block_delta`,
			`data: {"type":"content_block_delta","index":0,"delta":{"type":"thinking_delta","thinking":"reasoning"}}`,
			``,
			`event: content_block_delta`,
			`data: {"type":"content_block_delta","index":0,"delta":{"type":"signature_delta","signature":"sig_exact_full"}}`,
			``,
			`event: content_block_stop`,
			`data: {"type":"content_block_stop","index":0}`,
			``,
			`event: content_block_start`,
			`data: {"type":"content_block_start","index":1,"content_block":{"type":"text","text":""}}`,
			``,
			`event: content_block_delta`,
			`data: {"type":"content_block_delta","index":1,"delta":{"type":"text_delta","text":"done"}}`,
			``,
			`event: content_block_stop`,
			`data: {"type":"content_block_stop","index":1}`,
			``,
			`event: message_delta`,
			`data: {"type":"message_delta","delta":{"stop_reason":"end_turn"},"usage":{"output_tokens":4}}`,
			``,
			`event: message_stop`,
			`data: {"type":"message_stop"}`,
			``,
			``,
		}, "\n")
		rt := rtFunc(func(r *http.Request) (*http.Response, error) {
			return &http.Response{
				StatusCode: 200,
				Header:     http.Header{"Content-Type": {"text/event-stream"}},
				Body:       io.NopCloser(strings.NewReader(sse)),
			}, nil
		})
		p := anthropic.New(anthropic.WithAPIKey("k"), anthropic.WithHTTPClient(&http.Client{Transport: rt}))
		st, err := aisdk.StreamText(context.Background(), p.Chat("claude-haiku-5-5"), aisdk.WithPrompt("hi"))
		if err != nil {
			t.Fatalf("StreamText init: %v", err)
		}
		res, err := st.Result()
		if err != nil {
			t.Fatalf("StreamText Result: %v", err)
		}
		rp, ok := res.Content[0].(spec.ReasoningPart)
		if !ok || rp.Signature != "sig_exact_full" || rp.Text != "reasoning" {
			t.Fatalf("expected single signature sig_exact_full, got %+v", res.Content)
		}
	})

	t.Run("chunked_signature_deltas_still_concatenate", func(t *testing.T) {
		sse := strings.Join([]string{
			`event: message_start`,
			`data: {"type":"message_start","message":{"id":"m_chunk","model":"claude-haiku-5-5","usage":{"input_tokens":5,"output_tokens":0}}}`,
			``,
			`event: content_block_start`,
			`data: {"type":"content_block_start","index":0,"content_block":{"type":"thinking","thinking":""}}`,
			``,
			`event: content_block_delta`,
			`data: {"type":"content_block_delta","index":0,"delta":{"type":"thinking_delta","thinking":"step"}}`,
			``,
			`event: content_block_delta`,
			`data: {"type":"content_block_delta","index":0,"delta":{"type":"signature_delta","signature":"sig_part1_"}}`,
			``,
			`event: content_block_delta`,
			`data: {"type":"content_block_delta","index":0,"delta":{"type":"signature_delta","signature":"part2"}}`,
			``,
			`event: content_block_stop`,
			`data: {"type":"content_block_stop","index":0}`,
			``,
			`event: message_delta`,
			`data: {"type":"message_delta","delta":{"stop_reason":"end_turn"},"usage":{"output_tokens":2}}`,
			``,
			`event: message_stop`,
			`data: {"type":"message_stop"}`,
			``,
			``,
		}, "\n")
		rt := rtFunc(func(r *http.Request) (*http.Response, error) {
			return &http.Response{
				StatusCode: 200,
				Header:     http.Header{"Content-Type": {"text/event-stream"}},
				Body:       io.NopCloser(strings.NewReader(sse)),
			}, nil
		})
		p := anthropic.New(anthropic.WithAPIKey("k"), anthropic.WithHTTPClient(&http.Client{Transport: rt}))
		st, err := aisdk.StreamText(context.Background(), p.Chat("claude-haiku-5-5"), aisdk.WithPrompt("hi"))
		if err != nil {
			t.Fatalf("StreamText init: %v", err)
		}
		res, err := st.Result()
		if err != nil {
			t.Fatalf("StreamText Result: %v", err)
		}
		rp, ok := res.Content[0].(spec.ReasoningPart)
		if !ok || rp.Signature != "sig_part1_part2" {
			t.Fatalf("expected concatenated signature sig_part1_part2, got %+v", res.Content)
		}
	})
}
