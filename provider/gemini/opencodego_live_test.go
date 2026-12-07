//go:build live

package gemini_test

import (
	"context"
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
	"github.com/signalridge/aisdk-go/provider/gemini"
	"github.com/signalridge/aisdk-go/spec"
)

const (
	openCodeGoGeminiBaseURL = "https://opencode.ai/inference/go/google/v1beta"
	openCodeGoGeminiModel   = "gemini-4-argon"
)

func requireOpenCodeGoKey(t *testing.T) string {
	t.Helper()
	apiKey := strings.TrimSpace(os.Getenv("OPENCODE_GO_API_KEY"))
	if apiKey == "" {
		t.Skip("OPENCODE_GO_API_KEY not set; skipping live OpenCode Go Gemini test")
	}
	return apiKey
}

func liveGeminiSetup(t *testing.T, cassetteName string, sendSession bool, extraOpts ...gemini.Option) (*gemini.Provider, func()) {
	t.Helper()
	apiKey := requireOpenCodeGoKey(t)

	opts := []gemini.Option{
		gemini.WithBaseURL(openCodeGoGeminiBaseURL),
		gemini.WithAPIKey(apiKey),
		gemini.WithUserAgent("aisdk-go-live-test/" + aisdk.Version),
	}
	if sendSession {
		opts = append(opts, gemini.WithSessionHeader("x-opencode-session"))
	}

	cleanup := func() {}
	if os.Getenv("RECORD_CASSETTES") == "1" && cassetteName != "" {
		path := filepath.Join("..", "..", "testdata", "cassettes", "gemini", cassetteName)
		rec, err := vcr.New(path, vcr.ModeRecord)
		if err != nil {
			t.Fatalf("vcr record init: %v", err)
		}
		opts = append(opts, gemini.WithHTTPClient(rec.Client()))
		cleanup = func() {
			if err := rec.Save(); err != nil {
				t.Errorf("save cassette %s: %v", path, err)
			}
		}
	} else {
		opts = append(opts, gemini.WithHTTPClient(&http.Client{}))
	}
	opts = append(opts, extraOpts...)
	return gemini.New(opts...), cleanup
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

func logGeminiAPIError(t *testing.T, label string, err error) {
	t.Helper()
	var apiErr *spec.APIError
	if errors.As(err, &apiErr) {
		t.Logf("%s APIError: status=%d code=%q type=%q msg=%q headers=%v raw=%q",
			label, apiErr.StatusCode, apiErr.Code, apiErr.Type, apiErr.Message, apiErr.Headers, apiErr.RawBody)
	} else {
		t.Logf("%s error (%T): %v", label, err, err)
	}
}

func TestLiveOpenCodeGoGemini(t *testing.T) {
	apiKey := requireOpenCodeGoKey(t)

	// 1. Probe GenerateText against generate-content with provider/gemini (x-goog-api-key).
	ctx, cancel := context.WithTimeout(context.Background(), 90*time.Second)
	defer cancel()

	genCassette := "live_opencodego_gemini_gemini-4-argon_generate.json"
	p, done := liveGeminiSetup(t, genCassette, false)

	res, err := aisdk.GenerateText(ctx, p.Chat(openCodeGoGeminiModel),
		aisdk.WithPrompt("Reply with exactly the single word: PONG"),
		aisdk.WithMaxOutputTokens(1024),
		aisdk.WithMaxRetries(0),
	)
	if err != nil && errors.Is(err, spec.ErrMissingSession) {
		t.Logf("PROBE %s without x-opencode-session => ErrMissingSession (session header REQUIRED on %s)", openCodeGoGeminiModel, openCodeGoGeminiBaseURL)
		p, done = liveGeminiSetup(t, genCassette, true)
		res, err = aisdk.GenerateText(ctx, p.Chat(openCodeGoGeminiModel),
			aisdk.WithPrompt("Reply with exactly the single word: PONG"),
			aisdk.WithMaxOutputTokens(1024),
			aisdk.WithMaxRetries(0),
		)
	} else if err == nil {
		t.Logf("PROBE %s without x-opencode-session => ACCEPTED (session header NOT required on %s)", openCodeGoGeminiModel, openCodeGoGeminiBaseURL)
	}

	if err != nil {
		logGeminiAPIError(t, "gemini generate-content (x-goog-api-key)", err)
		// If x-goog-api-key was rejected with auth error, probe Authorization: Bearer once to record exact gateway behavior.
		if errors.Is(err, spec.ErrAuth) {
			pBearer := gemini.New(
				gemini.WithBaseURL(openCodeGoGeminiBaseURL),
				gemini.WithUserAgent("aisdk-go-live-test/"+aisdk.Version),
				gemini.WithHeaders(map[string]string{
					"Authorization":      "Bearer " + apiKey,
					"x-opencode-session": uuidv7.New(),
				}),
			)
			resB, errB := aisdk.GenerateText(ctx, pBearer.Chat(openCodeGoGeminiModel),
				aisdk.WithPrompt("Reply with exactly the single word: PONG"),
				aisdk.WithMaxOutputTokens(1024),
				aisdk.WithMaxRetries(0),
			)
			if errB != nil {
				logGeminiAPIError(t, "gemini generate-content (Authorization: Bearer)", errB)
			} else {
				t.Logf("PROBE gemini generate-content (Authorization: Bearer) => ACCEPTED: text=%q usage=%+v", resB.Text, resB.TotalUsage)
			}
		}
		t.Skipf("OpenCode Go generate-content endpoint did not accept provider/gemini request with Go key (exact response logged above): %v", err)
	}
	done()

	if !strings.Contains(strings.ToUpper(res.Text), "PONG") {
		t.Fatalf("expected PONG from %s, got %q (reasoning=%q finish=%s)", openCodeGoGeminiModel, res.Text, res.Reasoning, res.FinishReason)
	}
	t.Logf("generate model=%s text=%q reasoning_len=%d finish=%s usage=%+v",
		openCodeGoGeminiModel, res.Text, len(res.Reasoning), res.FinishReason, res.TotalUsage)

	// 2. StreamText + early break
	t.Run("stream", func(t *testing.T) {
		pS, doneS := liveGeminiSetup(t, "live_opencodego_gemini_gemini-4-argon_stream.json", true)
		defer doneS()

		ctxS, cancelS := context.WithTimeout(context.Background(), 90*time.Second)
		defer cancelS()

		st, err := aisdk.StreamText(ctxS, pS.Chat(openCodeGoGeminiModel),
			aisdk.WithPrompt("Count from 1 to 5 separated by commas."),
			aisdk.WithMaxOutputTokens(1024),
		)
		if err != nil {
			logGeminiAPIError(t, "gemini stream init", err)
			t.Fatalf("Gemini StreamText init failed: %v", err)
		}
		var textDeltas, reasoningDeltas int
		for part, sErr := range st.Parts() {
			if sErr != nil {
				logGeminiAPIError(t, "gemini stream", sErr)
				t.Fatalf("Gemini StreamText error: %v", sErr)
			}
			switch part.Type {
			case spec.StreamPartTextDelta:
				textDeltas++
			case spec.StreamPartReasoningDelta:
				reasoningDeltas++
			}
		}
		sRes, err := st.Result()
		if err != nil {
			t.Fatalf("Gemini StreamText Result failed: %v", err)
		}
		if textDeltas+reasoningDeltas == 0 || strings.TrimSpace(sRes.Text) == "" {
			t.Fatalf("expected streamed deltas and non-empty text: textDeltas=%d reasoningDeltas=%d text=%q", textDeltas, reasoningDeltas, sRes.Text)
		}
		t.Logf("stream model=%s textDeltas=%d reasoningDeltas=%d text=%q usage=%+v",
			openCodeGoGeminiModel, textDeltas, reasoningDeltas, sRes.Text, sRes.TotalUsage)

		// Early break
		tracker := &closeTrackingTransport{}
		p2, _ := liveGeminiSetup(t, "", true, gemini.WithHTTPClient(&http.Client{Transport: tracker}))
		runtime.GC()
		time.Sleep(20 * time.Millisecond)
		before := runtime.NumGoroutine()

		ctx2, cancel2 := context.WithTimeout(context.Background(), 60*time.Second)
		defer cancel2()
		st2, err := aisdk.StreamText(ctx2, p2.Chat(openCodeGoGeminiModel),
			aisdk.WithPrompt("Write a 150 word summary about Go concurrency."),
			aisdk.WithMaxOutputTokens(512),
		)
		if err != nil {
			t.Fatalf("Gemini early_break init failed: %v", err)
		}
		deltas := 0
		for part, sErr := range st2.Parts() {
			if sErr != nil {
				t.Fatalf("Gemini early_break error: %v", sErr)
			}
			if part.Type == spec.StreamPartTextDelta || part.Type == spec.StreamPartReasoningDelta {
				deltas++
				if deltas >= 2 {
					break
				}
			}
		}
		if deltas < 1 || tracker.opened.Load() != 1 || tracker.closed.Load() != 1 {
			t.Fatalf("Gemini early_break failed: deltas=%d opened=%d closed=%d", deltas, tracker.opened.Load(), tracker.closed.Load())
		}
		runtime.GC()
		time.Sleep(50 * time.Millisecond)
		after := runtime.NumGoroutine()
		t.Logf("early break deltas=%d bodyClosed=%d goroutines before=%d after=%d", deltas, tracker.closed.Load(), before, after)
	})

	// 3. GenerateObject
	t.Run("object", func(t *testing.T) {
		type CapitalInfo struct {
			City    string `json:"city" jsonschema:"description=Capital city name"`
			Country string `json:"country" jsonschema:"description=Country name"`
		}
		pO, doneO := liveGeminiSetup(t, "live_opencodego_gemini_gemini-4-argon_object.json", true)
		defer doneO()

		ctxO, cancelO := context.WithTimeout(context.Background(), 90*time.Second)
		defer cancelO()

		oRes, err := aisdk.GenerateObject[CapitalInfo](ctxO, pO.Chat(openCodeGoGeminiModel),
			aisdk.WithObjectPrompt("Return the capital city of Japan."),
			aisdk.WithObjectMaxOutputTokens(2048),
		)
		if err != nil {
			logGeminiAPIError(t, "gemini object", err)
			t.Fatalf("Gemini GenerateObject failed: %v", err)
		}
		if !strings.EqualFold(oRes.Object.City, "Tokyo") || !strings.EqualFold(oRes.Object.Country, "Japan") {
			t.Fatalf("unexpected Gemini object: %+v (mode=%s raw=%q)", oRes.Object, oRes.ModeUsed, oRes.RawText)
		}
		t.Logf("object model=%s mode=%s warnings=%+v obj=%+v usage=%+v", openCodeGoGeminiModel, oRes.ModeUsed, oRes.Warnings, oRes.Object, oRes.Usage)
	})

	// 5. Bad key -> AuthError
	t.Run("bad_key_auth", func(t *testing.T) {
		pBad := gemini.New(
			gemini.WithBaseURL(openCodeGoGeminiBaseURL),
			gemini.WithAPIKey("invalid-key-for-auth-test"),
			gemini.WithUserAgent("aisdk-go-live-test/"+aisdk.Version),
			gemini.WithHeaders(map[string]string{"x-opencode-session": uuidv7.New()}),
		)
		ctxB, cancelB := context.WithTimeout(context.Background(), 30*time.Second)
		defer cancelB()

		_, err := aisdk.GenerateText(ctxB, pBad.Chat(openCodeGoGeminiModel),
			aisdk.WithPrompt("hi"),
			aisdk.WithMaxOutputTokens(16),
			aisdk.WithMaxRetries(0),
		)
		if err == nil {
			t.Fatal("expected auth error with invalid key, got nil")
		}
		logGeminiAPIError(t, "gemini bad key", err)
		var authErr *spec.AuthError
		if !errors.Is(err, spec.ErrAuth) || !errors.As(err, &authErr) {
			t.Fatalf("expected AuthError (ErrAuth), got %T: %v", err, err)
		}
		t.Logf("gemini bad key mapped cleanly to AuthError: status=%d msg=%q", authErr.StatusCode, authErr.Message)
	})
}

func TestLiveOpenCodeGoGeminiTools(t *testing.T) {
	requireOpenCodeGoKey(t)

	type AddIn struct {
		A int `json:"a"`
		B int `json:"b"`
	}
	type AddOut struct {
		Sum int `json:"sum"`
	}
	pT, doneT := liveGeminiSetup(t, "live_opencodego_gemini_gemini-4-argon_tools.json", true)
	defer doneT()

	toolCalled := false
	addTool := aisdk.NewTool("add_numbers", "Add two integers a and b and return their exact sum.", func(_ context.Context, in AddIn) (AddOut, error) {
		toolCalled = true
		return AddOut{Sum: in.A + in.B}, nil
	})

	start := time.Now()
	ctxT, cancelT := context.WithTimeout(context.Background(), 120*time.Second)
	defer cancelT()

	tRes, err := aisdk.GenerateText(ctxT, pT.Chat(openCodeGoGeminiModel),
		aisdk.WithSystem("Always call the add_numbers tool for arithmetic."),
		aisdk.WithPrompt("What is 347 + 589? Use add_numbers and report the result."),
		aisdk.WithTools(addTool),
		aisdk.WithMaxSteps(4),
		aisdk.WithMaxOutputTokens(2048),
		aisdk.WithMaxRetries(0),
		aisdk.WithOnStepFinish(func(sr aisdk.StepResult) {
			t.Logf("gemini step %d elapsed=%s finish=%s toolCalls=%d text=%q usage=%+v",
				sr.StepIndex, time.Since(start).Round(time.Millisecond), sr.FinishReason, len(sr.ToolCalls), sr.Text, sr.Usage)
		}),
	)
	if err != nil {
		logGeminiAPIError(t, "gemini tools", err)
		t.Fatalf("Gemini tools failed after %s: %v", time.Since(start).Round(time.Millisecond), err)
	}
	if !toolCalled || !strings.Contains(tRes.Text, "936") {
		t.Fatalf("unexpected Gemini tools result: toolCalled=%v steps=%d text=%q", toolCalled, len(tRes.Steps), tRes.Text)
	}
	t.Logf("tools model=%s steps=%d elapsed=%s final=%q usage=%+v",
		openCodeGoGeminiModel, len(tRes.Steps), time.Since(start).Round(time.Millisecond), tRes.Text, tRes.TotalUsage)
}
