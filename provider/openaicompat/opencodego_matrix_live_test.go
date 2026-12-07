//go:build live

package openaicompat_test

import (
	"context"
	"errors"
	"net/http"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/signalridge/aisdk-go"
	"github.com/signalridge/aisdk-go/internal/vcr"
	"github.com/signalridge/aisdk-go/provider/openaicompat"
	"github.com/signalridge/aisdk-go/spec"
)

const openCodeGoInferenceOpenAIBaseURL = "https://opencode.ai/inference/go/openai/v1"

var openCodeGoInferenceChatModels = []string{
	"glm-5.3",
	"kimi-k3",
	"deepseek-v4-pro",
	"minimax-m3.1-flash",
}

func liveInferenceOpenAISetup(t *testing.T, cassetteName string, extraOpts ...openaicompat.Option) (*openaicompat.Provider, func()) {
	t.Helper()
	apiKey := strings.TrimSpace(os.Getenv("OPENCODE_GO_API_KEY"))
	if apiKey == "" {
		t.Skip("OPENCODE_GO_API_KEY not set; skipping live OpenCode Go inference test")
	}

	opts := []openaicompat.Option{
		openaicompat.WithBaseURL(openCodeGoInferenceOpenAIBaseURL),
		openaicompat.WithAPIKey(apiKey),
		openaicompat.WithUserAgent("aisdk-go-live-test/" + aisdk.Version),
	}
	cleanup := func() {}
	if os.Getenv("RECORD_CASSETTES") == "1" && cassetteName != "" {
		path := filepath.Join("..", "..", "testdata", "cassettes", "openaicompat", cassetteName)
		rec, err := vcr.New(path, vcr.ModeRecord)
		if err != nil {
			t.Fatalf("vcr record init: %v", err)
		}
		opts = append(opts, openaicompat.WithHTTPClient(rec.Client()))
		cleanup = func() {
			if err := rec.Save(); err != nil {
				t.Errorf("save cassette %s: %v", path, err)
			}
		}
	} else {
		opts = append(opts, openaicompat.WithHTTPClient(&http.Client{}))
	}
	opts = append(opts, extraOpts...)
	return openaicompat.OpenCodeGo(opts...), cleanup
}

func logCompatAPIError(t *testing.T, label string, err error) {
	t.Helper()
	var apiErr *spec.APIError
	if errors.As(err, &apiErr) {
		t.Logf("%s APIError: status=%d code=%q type=%q msg=%q raw=%q", label, apiErr.StatusCode, apiErr.Code, apiErr.Type, apiErr.Message, apiErr.RawBody)
	}
}

func TestLiveOpenCodeGoInferenceGenerate(t *testing.T) {
	if strings.TrimSpace(os.Getenv("OPENCODE_GO_API_KEY")) == "" {
		t.Skip("OPENCODE_GO_API_KEY not set; skipping live OpenCode Go inference test")
	}

	for _, modelID := range openCodeGoInferenceChatModels {
		t.Run(modelID, func(t *testing.T) {
			cassette := "live_opencodego_inference_" + modelID + "_generate.json"
			var extra []openaicompat.Option
			probeNoSession := modelID == openCodeGoInferenceChatModels[0]
			if probeNoSession {
				extra = append(extra, openaicompat.WithSessionHeader(""))
			}
			p, done := liveInferenceOpenAISetup(t, cassette, extra...)

			ctx, cancel := context.WithTimeout(context.Background(), 90*time.Second)
			defer cancel()

			res, err := aisdk.GenerateText(ctx, p.Chat(modelID),
				aisdk.WithPrompt("Reply with exactly the single word: PONG"),
				aisdk.WithMaxOutputTokens(2048),
				aisdk.WithMaxRetries(0),
			)
			if err != nil && probeNoSession && errors.Is(err, spec.ErrMissingSession) {
				t.Logf("PROBE %s without x-opencode-session => ErrMissingSession (session header REQUIRED on %s)", modelID, openCodeGoInferenceOpenAIBaseURL)
				p, done = liveInferenceOpenAISetup(t, cassette)
				res, err = aisdk.GenerateText(ctx, p.Chat(modelID),
					aisdk.WithPrompt("Reply with exactly the single word: PONG"),
					aisdk.WithMaxOutputTokens(2048),
				)
			} else if err == nil && probeNoSession {
				t.Logf("PROBE %s without x-opencode-session => ACCEPTED (session header NOT required on %s)", modelID, openCodeGoInferenceOpenAIBaseURL)
			}
			if err != nil {
				logCompatAPIError(t, modelID+" generate", err)
				t.Fatalf("GenerateText(%s) failed: %v", modelID, err)
			}
			done()

			if !strings.Contains(strings.ToUpper(res.Text), "PONG") {
				t.Fatalf("expected PONG in response for %s, got %q (reasoning=%q finish=%s)", modelID, res.Text, res.Reasoning, res.FinishReason)
			}
			t.Logf("model=%s text=%q reasoning_len=%d finish=%s usage=%+v", modelID, res.Text, len(res.Reasoning), res.FinishReason, res.TotalUsage)
		})
	}
}

func TestLiveOpenCodeGoInferenceStream(t *testing.T) {
	if strings.TrimSpace(os.Getenv("OPENCODE_GO_API_KEY")) == "" {
		t.Skip("OPENCODE_GO_API_KEY not set; skipping live OpenCode Go inference test")
	}

	for _, modelID := range openCodeGoInferenceChatModels {
		t.Run(modelID, func(t *testing.T) {
			cassette := "live_opencodego_inference_" + modelID + "_stream.json"
			p, done := liveInferenceOpenAISetup(t, cassette)
			defer done()

			ctx, cancel := context.WithTimeout(context.Background(), 90*time.Second)
			defer cancel()

			st, err := aisdk.StreamText(ctx, p.Chat(modelID),
				aisdk.WithPrompt("Count from 1 to 5 separated by commas."),
				aisdk.WithMaxOutputTokens(2048),
			)
			if err != nil {
				logCompatAPIError(t, modelID+" stream init", err)
				t.Fatalf("StreamText(%s) init failed: %v", modelID, err)
			}
			var textDeltas, reasoningDeltas int
			for part, sErr := range st.Parts() {
				if sErr != nil {
					logCompatAPIError(t, modelID+" stream", sErr)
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
			t.Logf("model=%s textDeltas=%d reasoningDeltas=%d text=%q finish=%s usage=%+v",
				modelID, textDeltas, reasoningDeltas, res.Text, res.FinishReason, res.TotalUsage)
		})
	}

	t.Run("glm-5.3/early_break", func(t *testing.T) {
		tracker := &closeTrackingTransport{}
		p, _ := liveInferenceOpenAISetup(t, "", openaicompat.WithHTTPClient(&http.Client{Transport: tracker}))

		runtime.GC()
		time.Sleep(20 * time.Millisecond)
		before := runtime.NumGoroutine()

		ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
		defer cancel()

		st, err := aisdk.StreamText(ctx, p.Chat("glm-5.3"),
			aisdk.WithPrompt("Write a 150 word summary about Go concurrency."),
			aisdk.WithMaxOutputTokens(512),
		)
		if err != nil {
			logCompatAPIError(t, "glm-5.3 early_break init", err)
			t.Fatalf("StreamText early_break failed: %v", err)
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

func TestLiveOpenCodeGoInferenceTools(t *testing.T) {
	if strings.TrimSpace(os.Getenv("OPENCODE_GO_API_KEY")) == "" {
		t.Skip("OPENCODE_GO_API_KEY not set; skipping live OpenCode Go inference test")
	}

	type AddIn struct {
		A int `json:"a"`
		B int `json:"b"`
	}
	type AddOut struct {
		Sum int `json:"sum"`
	}

	for _, modelID := range openCodeGoInferenceChatModels {
		t.Run(modelID, func(t *testing.T) {
			cassette := "live_opencodego_inference_" + modelID + "_tools.json"
			p, done := liveInferenceOpenAISetup(t, cassette)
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
				aisdk.WithMaxOutputTokens(2048),
			)
			if err != nil {
				logCompatAPIError(t, modelID+" tools", err)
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

func TestLiveOpenCodeGoInferenceObject(t *testing.T) {
	if strings.TrimSpace(os.Getenv("OPENCODE_GO_API_KEY")) == "" {
		t.Skip("OPENCODE_GO_API_KEY not set; skipping live OpenCode Go inference test")
	}

	type CapitalInfo struct {
		City    string `json:"city" jsonschema:"description=Capital city name"`
		Country string `json:"country" jsonschema:"description=Country name"`
	}

	for _, modelID := range openCodeGoInferenceChatModels {
		if modelID == "minimax-m3.1-flash" {
			// Per OpenCode Go catalog, minimax-m3.1-flash does not support native structured_output
			// (live probe confirmed response_format json_schema is silently ignored with HTTP 200 plain text).
			t.Run(modelID, func(t *testing.T) {
				cassette := "live_opencodego_inference_" + modelID + "_object_prompt.json"
				p, done := liveInferenceOpenAISetup(t, cassette)
				defer done()

				ctx, cancel := context.WithTimeout(context.Background(), 90*time.Second)
				defer cancel()

				res, err := aisdk.GenerateObject[CapitalInfo](ctx, p.Chat(modelID),
					aisdk.WithObjectPrompt("Return the capital city of Japan."),
					aisdk.WithOutputMode(aisdk.OutputModePromptJSON),
					aisdk.WithObjectMaxOutputTokens(4096),
				)
				if err != nil {
					logCompatAPIError(t, modelID+" object prompt_json", err)
					t.Fatalf("GenerateObject(%s) prompt_json failed: %v", modelID, err)
				}
				if !strings.EqualFold(res.Object.City, "Tokyo") || !strings.EqualFold(res.Object.Country, "Japan") {
					t.Fatalf("unexpected object for %s: %+v (mode=%s raw=%q)", modelID, res.Object, res.ModeUsed, res.RawText)
				}
				t.Logf("model=%s mode=%s warnings=%+v obj=%+v usage=%+v", modelID, res.ModeUsed, res.Warnings, res.Object, res.Usage)
			})
			continue
		}
		t.Run(modelID, func(t *testing.T) {
			cassette := "live_opencodego_inference_" + modelID + "_object.json"
			p, done := liveInferenceOpenAISetup(t, cassette)
			defer done()

			ctx, cancel := context.WithTimeout(context.Background(), 90*time.Second)
			defer cancel()

			res, err := aisdk.GenerateObject[CapitalInfo](ctx, p.Chat(modelID),
				aisdk.WithObjectPrompt("Return the capital city of Japan."),
				aisdk.WithObjectMaxOutputTokens(4096),
			)
			if err != nil {
				logCompatAPIError(t, modelID+" object", err)
				t.Fatalf("GenerateObject(%s) failed: %v", modelID, err)
			}
			if !strings.EqualFold(res.Object.City, "Tokyo") || !strings.EqualFold(res.Object.Country, "Japan") {
				t.Fatalf("unexpected object for %s: %+v (mode=%s raw=%q)", modelID, res.Object, res.ModeUsed, res.RawText)
			}
			t.Logf("model=%s mode=%s warnings=%+v obj=%+v usage=%+v", modelID, res.ModeUsed, res.Warnings, res.Object, res.Usage)
		})
	}
}

func TestLiveOpenCodeGoInferenceBadKeyAuthError(t *testing.T) {
	if strings.TrimSpace(os.Getenv("OPENCODE_GO_API_KEY")) == "" {
		t.Skip("OPENCODE_GO_API_KEY not set; skipping live OpenCode Go inference test")
	}

	p := openaicompat.OpenCodeGo(
		openaicompat.WithBaseURL(openCodeGoInferenceOpenAIBaseURL),
		openaicompat.WithAPIKey("invalid-key-for-auth-test"),
		openaicompat.WithUserAgent("aisdk-go-live-test/"+aisdk.Version),
	)
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()

	_, err := aisdk.GenerateText(ctx, p.Chat("glm-5.3"),
		aisdk.WithPrompt("hi"),
		aisdk.WithMaxOutputTokens(16),
		aisdk.WithMaxRetries(0),
	)
	if err == nil {
		t.Fatal("expected auth error with invalid key, got nil")
	}
	logCompatAPIError(t, "inference bad key", err)
	var authErr *spec.AuthError
	if !errors.Is(err, spec.ErrAuth) || !errors.As(err, &authErr) {
		t.Fatalf("expected AuthError (ErrAuth), got %T: %v", err, err)
	}
	t.Logf("inference bad key mapped cleanly to AuthError: status=%d msg=%q", authErr.StatusCode, authErr.Message)
}
