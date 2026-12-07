package openaicompat_test

import (
	"context"
	"errors"
	"io"
	"net/http"
	"path/filepath"
	"regexp"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/signalridge/aisdk-go"
	"github.com/signalridge/aisdk-go/internal/vcr"
	"github.com/signalridge/aisdk-go/provider/openaicompat"
	"github.com/signalridge/aisdk-go/spec"
)

func cassettePath(name string) string {
	return filepath.Join("..", "..", "testdata", "cassettes", "openaicompat", name)
}

func TestPresetsCapabilityMatrixAndURLs(t *testing.T) {
	cases := []struct {
		name             string
		p                *openaicompat.Provider
		wantID           string
		wantURL          string
		wantNativeSchema bool
		wantJSONObject   bool
	}{
		{"deepseek", openaicompat.DeepSeek(openaicompat.WithAPIKey("k")), "deepseek", "https://api.deepseek.com/v1", false, true},
		{"dashscope", openaicompat.DashScope(openaicompat.WithAPIKey("k")), "dashscope", "https://dashscope.aliyuncs.com/compatible-mode/v1", false, true},
		{"qwen", openaicompat.Qwen(openaicompat.WithAPIKey("k")), "dashscope", "https://dashscope.aliyuncs.com/compatible-mode/v1", false, true},
		{"dashscope-intl", openaicompat.DashScopeIntl(openaicompat.WithAPIKey("k")), "dashscope", "https://dashscope-intl.aliyuncs.com/compatible-mode/v1", false, true},
		{"moonshot", openaicompat.Moonshot(openaicompat.WithAPIKey("k")), "moonshot", "https://api.moonshot.cn/v1", false, true},
		{"kimi", openaicompat.Kimi(openaicompat.WithAPIKey("k")), "moonshot", "https://api.moonshot.cn/v1", false, true},
		{"moonshot-global", openaicompat.MoonshotGlobal(openaicompat.WithAPIKey("k")), "moonshot", "https://api.moonshot.ai/v1", false, true},
		{"zhipu", openaicompat.Zhipu(openaicompat.WithAPIKey("k")), "zhipu", "https://open.bigmodel.cn/api/paas/v4", false, true},
		{"siliconflow", openaicompat.SiliconFlow(openaicompat.WithAPIKey("k")), "siliconflow", "https://api.siliconflow.cn/v1", false, true},
		{"siliconflow-global", openaicompat.SiliconFlowGlobal(openaicompat.WithAPIKey("k")), "siliconflow", "https://api.siliconflow.com/v1", false, true},
		{"openrouter", openaicompat.OpenRouter(openaicompat.WithAPIKey("k"), openaicompat.WithReferer("https://a"), openaicompat.WithTitle("a")), "openrouter", "https://openrouter.ai/api/v1", true, true},
		{"opencodego", openaicompat.OpenCodeGo(openaicompat.WithAPIKey("k")), "opencodego", "https://opencode.ai/zen/go/v1", true, true},
		{"vllm", openaicompat.VLLM(), "vllm", "http://localhost:8000/v1", true, true},
		{"lmstudio", openaicompat.LMStudio(), "lmstudio", "http://localhost:1234/v1", true, true},
		{"llamacpp", openaicompat.LlamaCpp(), "llamacpp", "http://localhost:8080/v1", true, true},
		{"unknown-custom", openaicompat.New(openaicompat.WithBaseURL("http://localhost:9999/v1")), "openaicompat", "http://localhost:9999/v1", false, false},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if tc.p.ProviderID() != tc.wantID {
				t.Errorf("ProviderID=%q, want %q", tc.p.ProviderID(), tc.wantID)
			}
			if tc.p.BaseURL() != tc.wantURL {
				t.Errorf("BaseURL=%q, want %q", tc.p.BaseURL(), tc.wantURL)
			}
			caps := tc.p.Capabilities()
			if caps.NativeJSONSchema != tc.wantNativeSchema || caps.JSONObjectMode != tc.wantJSONObject {
				t.Errorf("caps=%+v, want native=%v jsonObj=%v", caps, tc.wantNativeSchema, tc.wantJSONObject)
			}
			if _, err := tc.p.LanguageModel("m1"); err != nil {
				t.Errorf("LanguageModel error: %v", err)
			}
			if _, err := tc.p.EmbeddingModel("e1"); err != nil {
				t.Errorf("EmbeddingModel error: %v", err)
			}
			if _, err := tc.p.RerankingModel("r1"); !errors.Is(err, spec.ErrUnsupportedFeature) {
				t.Errorf("RerankingModel err=%v", err)
			}
			if _, err := tc.p.ImageModel("i1"); !errors.Is(err, spec.ErrUnsupportedFeature) {
				t.Errorf("ImageModel err=%v", err)
			}
			if _, err := tc.p.SpeechModel("s1"); !errors.Is(err, spec.ErrUnsupportedFeature) {
				t.Errorf("SpeechModel err=%v", err)
			}
			if _, err := tc.p.TranscriptionModel("t1"); !errors.Is(err, spec.ErrUnsupportedFeature) {
				t.Errorf("TranscriptionModel err=%v", err)
			}
		})
	}
}

func TestDeepSeekOpenCodeGoAndOpenRouterVCR(t *testing.T) {
	// DeepSeek: JSONObjectMode=true, NativeJSONSchema=false => Auto uses PromptJSON + json_object
	type MathOut struct {
		Answer int `json:"answer"`
	}
	recDS, err := vcr.New(cassettePath("deepseek_reasoning.json"), vcr.ModeReplay)
	if err != nil {
		t.Fatalf("vcr deepseek: %v", err)
	}
	ds := openaicompat.DeepSeek(openaicompat.WithAPIKey("k"), openaicompat.WithHTTPClient(recDS.Client()))
	dsRes, err := aisdk.GenerateObject[MathOut](context.Background(), ds.Chat("deepseek-reasoner"), aisdk.WithObjectPrompt("2+2"))
	if err != nil {
		t.Fatalf("DeepSeek GenerateObject: %v", err)
	}
	if dsRes.ModeUsed != aisdk.OutputModePromptJSON || dsRes.Object.Answer != 4 || dsRes.Usage.CachedInputTokens != 10 {
		t.Fatalf("unexpected DeepSeek result: %+v", dsRes)
	}

	// OpenCode Go stream with reasoning_content
	recOCG, err := vcr.New(cassettePath("opencodego_stream.json"), vcr.ModeReplay, vcr.WithChunkSize(9))
	if err != nil {
		t.Fatalf("vcr opencodego: %v", err)
	}
	ocg := openaicompat.OpenCodeGo(
		openaicompat.WithTokenSource(func(context.Context) (string, error) { return "k", nil }),
		openaicompat.WithHTTPClient(recOCG.Client()),
	)
	st, err := aisdk.StreamText(context.Background(), ocg.Chat(openaicompat.OpenCodeGoModelDeepSeekV41Flash), aisdk.WithPrompt("hello"))
	if err != nil {
		t.Fatalf("OpenCodeGo StreamText: %v", err)
	}
	var partTypes []spec.StreamPartType
	for part, sErr := range st.Parts() {
		if sErr != nil {
			t.Fatalf("OpenCodeGo stream err: %v", sErr)
		}
		partTypes = append(partTypes, part.Type)
	}
	ocgRes, err := st.Result()
	if err != nil {
		t.Fatalf("OpenCodeGo Result: %v", err)
	}
	if ocgRes.Reasoning != "Planning answer" || ocgRes.Text != "Hello from OpenCode Go!" || ocgRes.Usage.TotalTokens != 25 {
		t.Fatalf("unexpected OpenCodeGo result: %+v", ocgRes)
	}
	// Verify V4 reasoning lifecycle events were emitted in order.
	wantSeq := []spec.StreamPartType{
		spec.StreamPartReasoningStart,
		spec.StreamPartReasoningDelta,
		spec.StreamPartReasoningDelta,
		spec.StreamPartReasoningEnd,
		spec.StreamPartTextStart,
		spec.StreamPartTextDelta,
		spec.StreamPartTextEnd,
	}
	idx := 0
	for _, pt := range partTypes {
		if idx < len(wantSeq) && pt == wantSeq[idx] {
			idx++
		}
	}
	if idx != len(wantSeq) {
		t.Fatalf("expected reasoning->text lifecycle subsequence %v, got %v", wantSeq, partTypes)
	}

	// Verify early break during reasoning-delta closes HTTP body immediately with zero goroutine leak.
	runtime.GC()
	time.Sleep(10 * time.Millisecond)
	beforeG := runtime.NumGoroutine()

	recEarly, err := vcr.New(cassettePath("opencodego_stream.json"), vcr.ModeReplay, vcr.WithChunkSize(7))
	if err != nil {
		t.Fatalf("vcr early: %v", err)
	}
	ocgEarly := openaicompat.OpenCodeGo(openaicompat.WithAPIKey("k"), openaicompat.WithHTTPClient(recEarly.Client()))
	stEarly, err := aisdk.StreamText(context.Background(), ocgEarly.Chat(openaicompat.OpenCodeGoModelDeepSeekV41Flash), aisdk.WithPrompt("hello"))
	if err != nil {
		t.Fatalf("OpenCodeGo early StreamText: %v", err)
	}
	deltas := 0
	for part, sErr := range stEarly.Parts() {
		if sErr != nil {
			t.Fatalf("early stream err: %v", sErr)
		}
		if part.Type == spec.StreamPartReasoningDelta || part.Type == spec.StreamPartTextDelta {
			deltas++
			break
		}
	}
	if deltas != 1 || recEarly.BodiesOpened() != 1 || recEarly.BodiesClosed() != 1 {
		t.Fatalf("early break on reasoning-delta failed: deltas=%d opened=%d closed=%d", deltas, recEarly.BodiesOpened(), recEarly.BodiesClosed())
	}
	runtime.GC()
	time.Sleep(10 * time.Millisecond)
	if afterG := runtime.NumGoroutine(); afterG > beforeG+1 {
		t.Fatalf("goroutine leak on reasoning early break: before=%d after=%d", beforeG, afterG)
	}

	if len(openaicompat.OpenCodeGoModels) != 10 {
		t.Fatalf("expected 10 known OpenCode Go models, got %d", len(openaicompat.OpenCodeGoModels))
	}

	// OpenRouter: NativeJSONSchema=true => Auto uses NativeSchema
	type Flag struct {
		OK bool `json:"ok"`
	}
	recOR, err := vcr.New(cassettePath("openrouter_schema.json"), vcr.ModeReplay)
	if err != nil {
		t.Fatalf("vcr openrouter: %v", err)
	}
	or := openaicompat.OpenRouter(
		openaicompat.WithAPIKey("k"),
		openaicompat.WithReferer("https://example.com"),
		openaicompat.WithTitle("aisdk-go-example"),
		openaicompat.WithHTTPClient(recOR.Client()),
	)
	orRes, err := aisdk.GenerateObject[Flag](context.Background(), or.Chat("anthropic/claude-sonnet-4"), aisdk.WithObjectPrompt("ok?"))
	if err != nil {
		t.Fatalf("OpenRouter GenerateObject: %v", err)
	}
	if orRes.ModeUsed != aisdk.OutputModeNativeSchema || !orRes.Object.OK {
		t.Fatalf("unexpected OpenRouter result: %+v", orRes)
	}
}

type rtFunc func(*http.Request) (*http.Response, error)

func (f rtFunc) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

func TestUnknownPresetDefaultsToPromptJSONWithRepairAndRequestHook(t *testing.T) {
	type Out struct {
		OK bool `json:"ok"`
	}
	var gotBody string
	rt := rtFunc(func(r *http.Request) (*http.Response, error) {
		b, _ := io.ReadAll(r.Body)
		gotBody = string(b)
		return &http.Response{
			StatusCode: 200,
			Header:     http.Header{"Content-Type": {"application/json"}},
			Body:       io.NopCloser(strings.NewReader(`{"id":"1","choices":[{"index":0,"finish_reason":"stop","message":{"role":"assistant","content":"` + "```json\\n{ok: True,}\\n```" + `"}}]}`)),
		}, nil
	})
	hookCalled := false
	custom := openaicompat.New(
		openaicompat.WithBaseURL("http://localhost:9999/v1"),
		openaicompat.WithMaxTokensField("max_completion_tokens"),
		openaicompat.WithRequestHook(func(_ context.Context, _ *http.Request) error {
			hookCalled = true
			return nil
		}),
		openaicompat.WithHTTPClient(&http.Client{Transport: rt}),
	)
	res, err := aisdk.GenerateObject[Out](context.Background(), custom.Chat("local-model"), aisdk.WithObjectPrompt("go"))
	if err != nil {
		t.Fatalf("custom GenerateObject failed: %v", err)
	}
	if !hookCalled || res.ModeUsed != aisdk.OutputModePromptJSON || !res.Object.OK {
		t.Fatalf("unexpected custom result: hook=%v res=%+v", hookCalled, res)
	}
	if strings.Contains(gotBody, `"response_format"`) {
		t.Errorf("unknown preset should not send response_format: %s", gotBody)
	}
}

var uuidv7Pattern = regexp.MustCompile(`^[0-9a-f]{8}-[0-9a-f]{4}-7[0-9a-f]{3}-[89ab][0-9a-f]{3}-[0-9a-f]{12}$`)

func TestOpenCodeGoSessionHeaderMultiStepAndUserAgent(t *testing.T) {
	type AddIn struct {
		A int `json:"a"`
		B int `json:"b"`
	}
	type AddOut struct {
		Sum int `json:"sum"`
	}

	var stepSessions []string
	var stepUserAgents []string
	callNum := 0

	rt := rtFunc(func(r *http.Request) (*http.Response, error) {
		stepSessions = append(stepSessions, r.Header.Get("x-opencode-session"))
		stepUserAgents = append(stepUserAgents, r.Header.Get("User-Agent"))
		if strings.HasSuffix(r.URL.Path, "/embeddings") {
			return &http.Response{
				StatusCode: 200,
				Header:     http.Header{"Content-Type": {"application/json"}},
				Body:       io.NopCloser(strings.NewReader(`{"model":"e1","data":[{"index":0,"embedding":[0.1,0.2]}],"usage":{"total_tokens":2}}`)),
			}, nil
		}
		b, _ := io.ReadAll(r.Body)
		if strings.Contains(string(b), `"stream":true`) {
			sse := "data: {\"id\":\"s1\",\"model\":\"kimi-k2.5\",\"choices\":[{\"index\":0,\"delta\":{\"content\":\"hi\"},\"finish_reason\":\"stop\"}]}\n\ndata: [DONE]\n\n"
			return &http.Response{StatusCode: 200, Header: http.Header{"Content-Type": {"text/event-stream"}}, Body: io.NopCloser(strings.NewReader(sse))}, nil
		}
		callNum++
		if callNum == 1 {
			return &http.Response{
				StatusCode: 200,
				Header:     http.Header{"Content-Type": {"application/json"}},
				Body:       io.NopCloser(strings.NewReader(`{"id":"c1","model":"kimi-k2.5","choices":[{"index":0,"finish_reason":"tool_calls","message":{"role":"assistant","tool_calls":[{"id":"tc1","type":"function","function":{"name":"add","arguments":"{\"a\":2,\"b\":3}"}}]}}]}`)),
			}, nil
		}
		return &http.Response{
			StatusCode: 200,
			Header:     http.Header{"Content-Type": {"application/json"}},
			Body:       io.NopCloser(strings.NewReader(`{"id":"c2","model":"kimi-k2.5","choices":[{"index":0,"finish_reason":"stop","message":{"role":"assistant","content":"{\"sum\":5}"}}]}`)),
		}, nil
	})

	// 1. Multi-step tool loop with default User-Agent: both steps share ONE auto-generated UUIDv7 session.
	pDefault := openaicompat.OpenCodeGo(openaicompat.WithAPIKey("k"), openaicompat.WithHTTPClient(&http.Client{Transport: rt}))
	addTool := aisdk.NewTool("add", "add", func(_ context.Context, in AddIn) (AddOut, error) {
		return AddOut{Sum: in.A + in.B}, nil
	})
	_, err := aisdk.GenerateText(context.Background(), pDefault.Chat(openaicompat.OpenCodeGoModelDeepSeekV41Flash),
		aisdk.WithPrompt("2+3"),
		aisdk.WithTools(addTool),
		aisdk.WithMaxSteps(3),
	)
	if err != nil {
		t.Fatalf("multi-step GenerateText failed: %v", err)
	}
	if len(stepSessions) != 2 {
		t.Fatalf("expected 2 requests, got %d", len(stepSessions))
	}
	if !uuidv7Pattern.MatchString(stepSessions[0]) {
		t.Fatalf("expected UUIDv7 session header, got %q", stepSessions[0])
	}
	if stepSessions[0] != stepSessions[1] {
		t.Fatalf("multi-step tool loop must share one x-opencode-session: step0=%q step1=%q", stepSessions[0], stepSessions[1])
	}
	if stepUserAgents[0] != aisdk.DefaultUserAgent || stepUserAgents[1] != aisdk.DefaultUserAgent {
		t.Fatalf("expected default User-Agent %q, got %v", aisdk.DefaultUserAgent, stepUserAgents)
	}

	// 2. A second GenerateObject call gets a distinct UUIDv7 session ID & respects WithUserAgent override.
	pApp := openaicompat.OpenCodeGo(
		openaicompat.WithAPIKey("k"),
		openaicompat.WithUserAgent("myapp/0.9.0"),
		openaicompat.WithHTTPClient(&http.Client{Transport: rt}),
	)
	if _, err := aisdk.GenerateObject[AddOut](context.Background(), pApp.Chat(openaicompat.OpenCodeGoModelDeepSeekV41Flash), aisdk.WithObjectPrompt("sum")); err != nil {
		t.Fatalf("GenerateObject failed: %v", err)
	}
	objSession := stepSessions[2]
	if !uuidv7Pattern.MatchString(objSession) || objSession == stepSessions[0] {
		t.Fatalf("expected fresh UUIDv7 for new GenerateObject call: prev=%q cur=%q", stepSessions[0], objSession)
	}
	if stepUserAgents[2] != "myapp/0.9.0" {
		t.Fatalf("expected custom User-Agent myapp/0.9.0, got %q", stepUserAgents[2])
	}

	// 3. Explicit overrides: WithSessionID, per-call header, and provider-level WithSessionID.
	st, err := aisdk.StreamText(context.Background(), pApp.Chat(openaicompat.OpenCodeGoModelDeepSeekV41Flash),
		aisdk.WithPrompt("hi"),
		aisdk.WithSessionID("explicit-call-session"),
	)
	if err != nil {
		t.Fatalf("StreamText failed: %v", err)
	}
	_, _ = st.Result()
	if stepSessions[3] != "explicit-call-session" {
		t.Fatalf("WithSessionID override failed: got %q", stepSessions[3])
	}

	_, err = aisdk.GenerateText(context.Background(), pApp.Chat(openaicompat.OpenCodeGoModelDeepSeekV41Flash),
		aisdk.WithPrompt("hi"),
		aisdk.WithHeaders(map[string]string{"x-opencode-session": "explicit-header-session"}),
	)
	if err != nil {
		t.Fatalf("GenerateText with header failed: %v", err)
	}
	if stepSessions[4] != "explicit-header-session" {
		t.Fatalf("WithHeaders override failed: got %q", stepSessions[4])
	}

	pPinned := openaicompat.OpenCodeGo(
		openaicompat.WithAPIKey("k"),
		openaicompat.WithSessionID("provider-conv-1"),
		openaicompat.WithHTTPClient(&http.Client{Transport: rt}),
	)
	_, _ = aisdk.GenerateText(context.Background(), pPinned.Chat(openaicompat.OpenCodeGoModelDeepSeekV41Flash), aisdk.WithPrompt("turn 1"))
	if stepSessions[5] != "provider-conv-1" {
		t.Fatalf("provider-level WithSessionID failed: got %q", stepSessions[5])
	}

	// 4. Embeddings MUST NEVER send x-opencode-session.
	if _, err := aisdk.Embed(context.Background(), pPinned.Embedding("e1"), "hello"); err != nil {
		t.Fatalf("Embed failed: %v", err)
	}
	if stepSessions[6] != "" {
		t.Fatalf("embeddings must not send x-opencode-session, got %q", stepSessions[6])
	}
}

func TestOpenCodeGoGenerateObjectNativeSchemaAnd400Fallback(t *testing.T) {
	type Item struct {
		City string `json:"city"`
	}

	// 1. Native json_schema accepted directly in OutputModeAuto.
	var firstReqBody string
	rtOK := rtFunc(func(r *http.Request) (*http.Response, error) {
		b, _ := io.ReadAll(r.Body)
		firstReqBody = string(b)
		return &http.Response{
			StatusCode: 200,
			Header:     http.Header{"Content-Type": {"application/json"}},
			Body:       io.NopCloser(strings.NewReader(`{"id":"c1","model":"deepseek-v4.1-flash","choices":[{"index":0,"finish_reason":"stop","message":{"role":"assistant","content":"{\"city\":\"Tokyo\"}"}}]}`)),
		}, nil
	})
	pOK := openaicompat.OpenCodeGo(openaicompat.WithAPIKey("k"), openaicompat.WithHTTPClient(&http.Client{Transport: rtOK}))
	resOK, err := aisdk.GenerateObject[Item](context.Background(), pOK.Chat(openaicompat.OpenCodeGoModelDeepSeekV41Flash), aisdk.WithObjectPrompt("capital"))
	if err != nil {
		t.Fatalf("GenerateObject native failed: %v", err)
	}
	if resOK.ModeUsed != aisdk.OutputModeNativeSchema || resOK.Object.City != "Tokyo" {
		t.Fatalf("expected NativeSchema + Tokyo, got %+v", resOK)
	}
	if !strings.Contains(firstReqBody, `"type":"json_schema"`) {
		t.Fatalf("expected response_format json_schema in request: %s", firstReqBody)
	}

	// 2. HTTP 400 rejecting json_schema falls back automatically to prompt-json + json_object.
	var bodies []string
	rtFallback := rtFunc(func(r *http.Request) (*http.Response, error) {
		b, _ := io.ReadAll(r.Body)
		bodies = append(bodies, string(b))
		if len(bodies) == 1 {
			return &http.Response{
				StatusCode: http.StatusBadRequest,
				Header:     http.Header{"Content-Type": {"application/json"}},
				Body:       io.NopCloser(strings.NewReader(`{"error":{"message":"response_format json_schema is not supported for this model"}}`)),
			}, nil
		}
		return &http.Response{
			StatusCode: 200,
			Header:     http.Header{"Content-Type": {"application/json"}},
			Body:       io.NopCloser(strings.NewReader(`{"id":"c2","model":"legacy-model","choices":[{"index":0,"finish_reason":"stop","message":{"role":"assistant","content":"{\"city\":\"Kyoto\"}"}}]}`)),
		}, nil
	})
	pFB := openaicompat.OpenCodeGo(openaicompat.WithAPIKey("k"), openaicompat.WithHTTPClient(&http.Client{Transport: rtFallback}))
	resFB, err := aisdk.GenerateObject[Item](context.Background(), pFB.Chat("legacy-model"), aisdk.WithObjectPrompt("capital"))
	if err != nil {
		t.Fatalf("GenerateObject 400 fallback failed: %v", err)
	}
	if len(bodies) != 2 || !strings.Contains(bodies[0], `"json_schema"`) || !strings.Contains(bodies[1], `"json_object"`) {
		t.Fatalf("expected json_schema then json_object fallback, got %d requests", len(bodies))
	}
	if resFB.ModeUsed != aisdk.OutputModePromptJSON || resFB.Object.City != "Kyoto" || len(resFB.Warnings) == 0 {
		t.Fatalf("unexpected fallback result: %+v", resFB)
	}

	// 3. HTTP 400 MissingSessionError must NOT trigger prompt-json fallback.
	msCalls := 0
	rtMS := rtFunc(func(r *http.Request) (*http.Response, error) {
		msCalls++
		return &http.Response{
			StatusCode: http.StatusBadRequest,
			Header:     http.Header{"Content-Type": {"application/json"}},
			Body:       io.NopCloser(strings.NewReader(`{"error":{"message":"Request is missing x-opencode-session"}}`)),
		}, nil
	})
	pMS := openaicompat.OpenCodeGo(openaicompat.WithAPIKey("k"), openaicompat.WithHTTPClient(&http.Client{Transport: rtMS}))
	_, err = aisdk.GenerateObject[Item](context.Background(), pMS.Chat(openaicompat.OpenCodeGoModelDeepSeekV41Flash), aisdk.WithObjectPrompt("capital"))
	if !errors.Is(err, spec.ErrMissingSession) || msCalls != 1 {
		t.Fatalf("expected immediate ErrMissingSession without fallback: calls=%d err=%v", msCalls, err)
	}
}

func TestDeepSeekMultiTurnToolLoopPreservesReasoningContent(t *testing.T) {
	type In struct {
		X int `json:"x"`
	}
	var reqBodies []string
	rt := rtFunc(func(r *http.Request) (*http.Response, error) {
		b, _ := io.ReadAll(r.Body)
		reqBodies = append(reqBodies, string(b))
		if len(reqBodies) == 1 {
			return &http.Response{
				StatusCode: 200,
				Header:     http.Header{"Content-Type": {"application/json"}},
				Body:       io.NopCloser(strings.NewReader(`{"id":"ds1","model":"deepseek-reasoner","choices":[{"index":0,"finish_reason":"tool_calls","message":{"role":"assistant","reasoning_content":"need to compute x+1","content":"","tool_calls":[{"id":"c1","type":"function","function":{"name":"inc","arguments":"{\"x\":4}"}}]}}]}`)),
			}, nil
		}
		return &http.Response{
			StatusCode: 200,
			Header:     http.Header{"Content-Type": {"application/json"}},
			Body:       io.NopCloser(strings.NewReader(`{"id":"ds2","model":"deepseek-reasoner","choices":[{"index":0,"finish_reason":"stop","message":{"role":"assistant","content":"5"}}]}`)),
		}, nil
	})
	ds := openaicompat.DeepSeek(openaicompat.WithAPIKey("k"), openaicompat.WithHTTPClient(&http.Client{Transport: rt}))
	incTool := aisdk.NewTool("inc", "increment", func(_ context.Context, in In) (int, error) { return in.X + 1, nil })
	res, err := aisdk.GenerateText(context.Background(), ds.Chat("deepseek-reasoner"),
		aisdk.WithPrompt("inc 4"),
		aisdk.WithTools(incTool),
		aisdk.WithMaxSteps(3),
	)
	if err != nil || res.Text != "5" {
		t.Fatalf("DeepSeek multi-turn failed: res=%+v err=%v", res, err)
	}
	if len(reqBodies) != 2 || !strings.Contains(reqBodies[1], `"reasoning_content":"need to compute x+1"`) {
		t.Fatalf("step 2 must serialize reasoning_content on RoleAssistant: %v", reqBodies)
	}
}
