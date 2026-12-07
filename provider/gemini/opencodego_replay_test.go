package gemini_test

import (
	"context"
	"io"
	"net/http"
	"regexp"
	"strings"
	"testing"

	"github.com/signalridge/aisdk-go"
	"github.com/signalridge/aisdk-go/internal/vcr"
	"github.com/signalridge/aisdk-go/provider/gemini"
	"github.com/signalridge/aisdk-go/spec"
)

const openCodeGoGeminiReplayBaseURL = "https://opencode.ai/inference/go/google/v1beta"

func newGeminiReplayProvider(rec *vcr.Recorder) *gemini.Provider {
	return gemini.New(
		gemini.WithBaseURL(openCodeGoGeminiReplayBaseURL),
		gemini.WithAPIKey("redacted-test-key"),
		gemini.WithUserAgent("aisdk-go-live-test/"+aisdk.Version),
		gemini.WithSessionHeader("x-opencode-session"),
		gemini.WithHTTPClient(rec.Client()),
	)
}

func TestOpenCodeGoGeminiLiveCassettesReplay(t *testing.T) {
	const modelID = "gemini-4-argon"

	t.Run("generate", func(t *testing.T) {
		rec, err := vcr.New(cassettePath("live_opencodego_gemini_gemini-4-argon_generate.json"), vcr.ModeReplay)
		if err != nil {
			t.Fatalf("vcr load: %v", err)
		}
		p := newGeminiReplayProvider(rec)
		res, err := aisdk.GenerateText(context.Background(), p.Chat(modelID),
			aisdk.WithPrompt("Reply with exactly the single word: PONG"),
			aisdk.WithMaxOutputTokens(1024),
		)
		if err != nil || res.Text != "PONG" || res.Usage.TotalTokens != 46 {
			t.Fatalf("generate replay failed: res=%+v err=%v", res, err)
		}
		if rec.BodiesOpened() != 1 || rec.BodiesClosed() != 1 || rec.Remaining() != 0 {
			t.Errorf("vcr stats: opened=%d closed=%d rem=%d", rec.BodiesOpened(), rec.BodiesClosed(), rec.Remaining())
		}
	})

	t.Run("stream_and_early_break", func(t *testing.T) {
		rec, err := vcr.New(cassettePath("live_opencodego_gemini_gemini-4-argon_stream.json"), vcr.ModeReplay, vcr.WithChunkSize(19))
		if err != nil {
			t.Fatalf("vcr load: %v", err)
		}
		p := newGeminiReplayProvider(rec)
		st, err := aisdk.StreamText(context.Background(), p.Chat(modelID),
			aisdk.WithPrompt("Count from 1 to 5 separated by commas."),
			aisdk.WithMaxOutputTokens(1024),
		)
		if err != nil {
			t.Fatalf("StreamText replay: %v", err)
		}
		res, err := st.Result()
		if err != nil || !strings.Contains(res.Text, "5") || res.Usage.TotalTokens != 59 {
			t.Fatalf("stream replay mismatch: res=%+v err=%v", res, err)
		}

		// Early break closes body immediately.
		rec2, err := vcr.New(cassettePath("live_opencodego_gemini_gemini-4-argon_stream.json"), vcr.ModeReplay, vcr.WithChunkSize(13))
		if err != nil {
			t.Fatalf("vcr2 load: %v", err)
		}
		p2 := newGeminiReplayProvider(rec2)
		st2, err := aisdk.StreamText(context.Background(), p2.Chat(modelID),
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
				break
			}
		}
		if deltas != 1 || rec2.BodiesOpened() != 1 || rec2.BodiesClosed() != 1 {
			t.Fatalf("early break failed: deltas=%d opened=%d closed=%d", deltas, rec2.BodiesOpened(), rec2.BodiesClosed())
		}
	})

	t.Run("tools_with_thought_signature", func(t *testing.T) {
		type AddIn struct {
			A int `json:"a"`
			B int `json:"b"`
		}
		type AddOut struct {
			Sum int `json:"sum"`
		}
		rec, err := vcr.New(cassettePath("live_opencodego_gemini_gemini-4-argon_tools.json"), vcr.ModeReplay)
		if err != nil {
			t.Fatalf("vcr load: %v", err)
		}
		p := newGeminiReplayProvider(rec)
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
			t.Fatalf("tools replay failed: called=%v res=%+v err=%v", called, res, err)
		}
		if !strings.Contains(string(res.Steps[1].Request.Body), `"thoughtSignature"`) {
			t.Fatalf("step 2 request dropped Gemini thoughtSignature: %s", string(res.Steps[1].Request.Body))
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
		rec, err := vcr.New(cassettePath("live_opencodego_gemini_gemini-4-argon_object.json"), vcr.ModeReplay)
		if err != nil {
			t.Fatalf("vcr load: %v", err)
		}
		p := newGeminiReplayProvider(rec)
		res, err := aisdk.GenerateObject[CapitalInfo](context.Background(), p.Chat(modelID),
			aisdk.WithObjectPrompt("Return the capital city of Japan."),
			aisdk.WithObjectMaxOutputTokens(2048),
		)
		if err != nil || res.ModeUsed != aisdk.OutputModeNativeSchema || res.Object.City != "Tokyo" || res.Object.Country != "Japan" {
			t.Fatalf("object replay failed: res=%+v err=%v", res, err)
		}
	})
}

func TestGeminiSessionHeaderChatAndEmbeddings(t *testing.T) {
	uuidv7Re := regexp.MustCompile(`^[0-9a-f]{8}-[0-9a-f]{4}-7[0-9a-f]{3}-[89ab][0-9a-f]{3}-[0-9a-f]{12}$`)
	var sessions []string
	rt := rtFunc(func(r *http.Request) (*http.Response, error) {
		sessions = append(sessions, r.Header.Get("x-opencode-session"))
		if strings.Contains(r.URL.Path, ":embedContent") {
			return &http.Response{
				StatusCode: 200,
				Header:     http.Header{"Content-Type": {"application/json"}},
				Body:       io.NopCloser(strings.NewReader(`{"embedding":{"values":[0.1,0.2]}}`)),
			}, nil
		}
		return &http.Response{
			StatusCode: 200,
			Header:     http.Header{"Content-Type": {"application/json"}},
			Body:       io.NopCloser(strings.NewReader(`{"candidates":[{"finishReason":"STOP","content":{"role":"model","parts":[{"text":"ok"}]}}]}`)),
		}, nil
	})
	p := gemini.New(
		gemini.WithAPIKey("k"),
		gemini.WithSessionHeader("x-opencode-session"),
		gemini.WithHTTPClient(&http.Client{Transport: rt}),
	)
	if _, err := aisdk.GenerateText(context.Background(), p.Chat("gemini-4-argon"), aisdk.WithPrompt("hi")); err != nil {
		t.Fatalf("Chat GenerateText: %v", err)
	}
	if _, err := aisdk.Embed(context.Background(), p.Embedding("gemini-embedding-2"), "hi"); err != nil {
		t.Fatalf("Embed: %v", err)
	}
	if len(sessions) != 2 || !uuidv7Re.MatchString(sessions[0]) || sessions[1] != "" {
		t.Fatalf("expected UUIDv7 for Chat and empty session header for Embeddings, got %q", sessions)
	}
}
