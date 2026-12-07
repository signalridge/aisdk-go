package openai_test

import (
	"context"
	"io"
	"net/http"
	"regexp"
	"strings"
	"testing"

	"github.com/signalridge/aisdk-go"
	"github.com/signalridge/aisdk-go/internal/vcr"
	"github.com/signalridge/aisdk-go/provider/openai"
	"github.com/signalridge/aisdk-go/spec"
)

const openCodeGoResponsesReplayBaseURL = "https://opencode.ai/inference/go/openai/v1"

func newResponsesReplayProvider(rec *vcr.Recorder) *openai.Provider {
	return openai.New(
		openai.WithBaseURL(openCodeGoResponsesReplayBaseURL),
		openai.WithAPIKey("redacted-test-key"),
		openai.WithUserAgent("aisdk-go-live-test/"+aisdk.Version),
		openai.WithSessionHeader("x-opencode-session"),
		openai.WithHTTPClient(rec.Client()),
	)
}

func TestOpenCodeGoResponsesLiveCassettesReplay(t *testing.T) {
	const modelID = "gpt-5.6-luna"

	t.Run("generate", func(t *testing.T) {
		rec, err := vcr.New(cassettePath("live_opencodego_responses_gpt-5.6-luna_generate.json"), vcr.ModeReplay)
		if err != nil {
			t.Fatalf("vcr load: %v", err)
		}
		p := newResponsesReplayProvider(rec)
		res, err := aisdk.GenerateText(context.Background(), p.Responses(modelID),
			aisdk.WithPrompt("Reply with exactly the single word: PONG"),
			aisdk.WithMaxOutputTokens(1024),
		)
		if err != nil || res.Text != "PONG" || res.Usage.TotalTokens != 21 {
			t.Fatalf("generate replay failed: res=%+v err=%v", res, err)
		}
		if rec.BodiesOpened() != 1 || rec.BodiesClosed() != 1 || rec.Remaining() != 0 {
			t.Errorf("vcr stats: opened=%d closed=%d rem=%d", rec.BodiesOpened(), rec.BodiesClosed(), rec.Remaining())
		}
	})

	t.Run("stream_and_early_break", func(t *testing.T) {
		rec, err := vcr.New(cassettePath("live_opencodego_responses_gpt-5.6-luna_stream.json"), vcr.ModeReplay, vcr.WithChunkSize(19))
		if err != nil {
			t.Fatalf("vcr load: %v", err)
		}
		p := newResponsesReplayProvider(rec)
		st, err := aisdk.StreamText(context.Background(), p.Responses(modelID),
			aisdk.WithPrompt("Count from 1 to 5 separated by commas."),
			aisdk.WithMaxOutputTokens(1024),
		)
		if err != nil {
			t.Fatalf("StreamText replay: %v", err)
		}
		res, err := st.Result()
		if err != nil || !strings.Contains(res.Text, "5") || res.Usage.TotalTokens != 34 {
			t.Fatalf("stream replay mismatch: res=%+v err=%v", res, err)
		}

		// Early break closes body immediately.
		rec2, err := vcr.New(cassettePath("live_opencodego_responses_gpt-5.6-luna_stream.json"), vcr.ModeReplay, vcr.WithChunkSize(13))
		if err != nil {
			t.Fatalf("vcr2 load: %v", err)
		}
		p2 := newResponsesReplayProvider(rec2)
		st2, err := aisdk.StreamText(context.Background(), p2.Responses(modelID),
			aisdk.WithPrompt("Count from 1 to 5 separated by commas."),
			aisdk.WithMaxOutputTokens(1024),
		)
		if err != nil {
			t.Fatalf("StreamText2: %v", err)
		}
		deltas := 0
		for part, sErr := range st2.Parts() {
			if sErr != nil {
				t.Fatalf("stream2 error: %v", sErr)
			}
			if part.Type == spec.StreamPartTextDelta {
				deltas++
				if deltas >= 2 {
					break
				}
			}
		}
		if deltas != 2 || rec2.BodiesOpened() != 1 || rec2.BodiesClosed() != 1 {
			t.Fatalf("early break failed: deltas=%d opened=%d closed=%d", deltas, rec2.BodiesOpened(), rec2.BodiesClosed())
		}
	})

	t.Run("tools", func(t *testing.T) {
		type AddIn struct {
			A int `json:"a"`
			B int `json:"b"`
		}
		type AddOut struct {
			Sum int `json:"sum"`
		}
		rec, err := vcr.New(cassettePath("live_opencodego_responses_gpt-5.6-luna_tools.json"), vcr.ModeReplay)
		if err != nil {
			t.Fatalf("vcr load: %v", err)
		}
		p := newResponsesReplayProvider(rec)
		called := false
		addTool := aisdk.NewTool("add_numbers", "Add two integers a and b and return their exact sum.", func(_ context.Context, in AddIn) (AddOut, error) {
			called = true
			return AddOut{Sum: in.A + in.B}, nil
		})
		res, err := aisdk.GenerateText(context.Background(), p.Responses(modelID),
			aisdk.WithSystem("Always call the add_numbers tool for arithmetic."),
			aisdk.WithPrompt("What is 347 + 589? Use add_numbers and report the result."),
			aisdk.WithTools(addTool),
			aisdk.WithMaxSteps(4),
			aisdk.WithMaxOutputTokens(1024),
		)
		if err != nil || !called || len(res.Steps) != 2 || !strings.Contains(res.Text, "936") {
			t.Fatalf("tools replay failed: called=%v res=%+v err=%v", called, res, err)
		}
		if rec.BodiesOpened() != 2 || rec.BodiesClosed() != 2 || rec.Remaining() != 0 {
			t.Errorf("vcr stats: opened=%d closed=%d rem=%d", rec.BodiesOpened(), rec.BodiesClosed(), rec.Remaining())
		}
	})

	t.Run("object", func(t *testing.T) {
		type CapitalInfo struct {
			City    string `json:"city" jsonschema:"description=Capital city name"`
			Country string `json:"country" jsonschema:"description=Country name"`
		}
		rec, err := vcr.New(cassettePath("live_opencodego_responses_gpt-5.6-luna_object.json"), vcr.ModeReplay)
		if err != nil {
			t.Fatalf("vcr load: %v", err)
		}
		p := newResponsesReplayProvider(rec)
		res, err := aisdk.GenerateObject[CapitalInfo](context.Background(), p.Responses(modelID),
			aisdk.WithObjectPrompt("Return the capital city of Japan."),
			aisdk.WithObjectMaxOutputTokens(2048),
		)
		if err != nil || res.ModeUsed != aisdk.OutputModeNativeSchema || res.Object.City != "Tokyo" || res.Object.Country != "Japan" {
			t.Fatalf("object replay failed: res=%+v err=%v", res, err)
		}
	})
}

func TestOpenAISessionHeaderResponsesAndEmbeddings(t *testing.T) {
	uuidv7Re := regexp.MustCompile(`^[0-9a-f]{8}-[0-9a-f]{4}-7[0-9a-f]{3}-[89ab][0-9a-f]{3}-[0-9a-f]{12}$`)
	var sessions []string
	rt := roundTripFunc(func(r *http.Request) (*http.Response, error) {
		sessions = append(sessions, r.Header.Get("x-opencode-session"))
		if strings.HasSuffix(r.URL.Path, "/embeddings") {
			return &http.Response{
				StatusCode: 200,
				Header:     http.Header{"Content-Type": {"application/json"}},
				Body:       io.NopCloser(strings.NewReader(`{"model":"text-embedding-3-small","data":[{"index":0,"embedding":[0.1,0.2]}],"usage":{"total_tokens":2}}`)),
			}, nil
		}
		return &http.Response{
			StatusCode: 200,
			Header:     http.Header{"Content-Type": {"application/json"}},
			Body:       io.NopCloser(strings.NewReader(`{"id":"r1","status":"completed","output":[{"type":"message","content":[{"type":"output_text","text":"ok"}]}]}`)),
		}, nil
	})
	p := openai.New(
		openai.WithAPIKey("k"),
		openai.WithSessionHeader("x-opencode-session"),
		openai.WithHTTPClient(&http.Client{Transport: rt}),
	)
	if _, err := aisdk.GenerateText(context.Background(), p.Responses("gpt-5.6-luna"), aisdk.WithPrompt("hi")); err != nil {
		t.Fatalf("Responses GenerateText: %v", err)
	}
	if _, err := aisdk.Embed(context.Background(), p.Embedding("text-embedding-3-small"), "hi"); err != nil {
		t.Fatalf("Embed: %v", err)
	}
	if len(sessions) != 2 || !uuidv7Re.MatchString(sessions[0]) || sessions[1] != "" {
		t.Fatalf("expected UUIDv7 for Responses and empty session header for Embeddings, got %q", sessions)
	}
}
