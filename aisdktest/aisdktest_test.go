package aisdktest_test

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"runtime"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/signalridge/aisdk-go"
	"github.com/signalridge/aisdk-go/aisdktest"
	"github.com/signalridge/aisdk-go/spec"
)

func TestMockLanguageModel_GenerateAndCapture(t *testing.T) {
	model := aisdktest.NewMockLanguageModel(
		aisdktest.WithProvider("test-provider"),
		aisdktest.WithModelID("test-v4"),
		aisdktest.WithGenerateText("first reply", "second reply"),
	)

	if model.SpecVersion() != spec.SpecVersionV4 {
		t.Fatalf("SpecVersion() = %q, want %q", model.SpecVersion(), spec.SpecVersionV4)
	}
	if model.Provider() != "test-provider" || model.ModelID() != "test-v4" {
		t.Fatalf("Provider/ModelID = %q/%q", model.Provider(), model.ModelID())
	}

	res1, err := aisdk.GenerateText(context.Background(), model,
		aisdk.WithSystem("be brief"),
		aisdk.WithPrompt("hello"),
		aisdk.WithMaxOutputTokens(64),
	)
	if err != nil {
		t.Fatalf("call 1 error: %v", err)
	}
	if res1.Text != "first reply" {
		t.Fatalf("call 1 text = %q, want %q", res1.Text, "first reply")
	}

	res2, err := aisdk.GenerateText(context.Background(), model, aisdk.WithPrompt("again"))
	if err != nil {
		t.Fatalf("call 2 error: %v", err)
	}
	if res2.Text != "second reply" {
		t.Fatalf("call 2 text = %q, want %q", res2.Text, "second reply")
	}

	// Exhausted scripted responses return an explicit error.
	if _, err := aisdk.GenerateText(context.Background(), model, aisdk.WithPrompt("third"), aisdk.WithMaxRetries(0)); err == nil {
		t.Fatal("expected error when scripted responses are exhausted")
	}

	calls := model.DoGenerateCalls()
	if len(calls) != 3 {
		t.Fatalf("captured calls = %d, want 3", len(calls))
	}
	if len(calls[0].Prompt) != 2 || calls[0].Prompt[0].Role != spec.RoleSystem {
		t.Fatalf("unexpected call 0 prompt: %+v", calls[0].Prompt)
	}
	if calls[0].MaxOutputTokens == nil || *calls[0].MaxOutputTokens != 64 {
		t.Fatalf("unexpected call 0 maxOutputTokens: %v", calls[0].MaxOutputTokens)
	}

	model.Reset()
	if len(model.DoGenerateCalls()) != 0 {
		t.Fatal("Reset did not clear captured calls")
	}
	resAfterReset, err := aisdk.GenerateText(context.Background(), model, aisdk.WithPrompt("replay"))
	if err != nil || resAfterReset.Text != "first reply" {
		t.Fatalf("post-Reset call failed: res=%v err=%v", resAfterReset, err)
	}
}

func TestMockLanguageModel_MultiStepToolsAndObject(t *testing.T) {
	type WeatherIn struct {
		City string `json:"city"`
	}
	type WeatherOut struct {
		Summary string `json:"summary"`
	}

	model := aisdktest.NewMockLanguageModel(
		aisdktest.WithGenerateResults(
			aisdktest.ToolCallResult(spec.ToolCallPart{
				ToolCallID: "call-1",
				ToolName:   "get_weather",
				Input:      json.RawMessage(`{"city":"Kyoto"}`),
			}),
			aisdktest.TextResult("Kyoto is 20C and clear."),
		),
	)

	var seenCity string
	tool := aisdk.NewTool("get_weather", "Get weather", func(_ context.Context, in WeatherIn) (WeatherOut, error) {
		seenCity = in.City
		return WeatherOut{Summary: "20C clear"}, nil
	})

	res, err := aisdk.GenerateText(context.Background(), model,
		aisdk.WithPrompt("Weather in Kyoto?"),
		aisdk.WithTools(tool),
		aisdk.WithMaxSteps(4),
	)
	if err != nil {
		t.Fatalf("GenerateText error: %v", err)
	}
	if seenCity != "Kyoto" || len(res.Steps) != 2 || res.Text != "Kyoto is 20C and clear." {
		t.Fatalf("unexpected result: city=%q steps=%d text=%q", seenCity, len(res.Steps), res.Text)
	}

	calls := model.DoGenerateCalls()
	if len(calls) != 2 {
		t.Fatalf("expected 2 model calls, got %d", len(calls))
	}
	lastMsg := calls[1].Prompt[len(calls[1].Prompt)-1]
	if lastMsg.Role != spec.RoleTool {
		t.Fatalf("step 2 last message role = %q, want %q", lastMsg.Role, spec.RoleTool)
	}

	// GenerateObject with default native JSON schema capabilities.
	type CityInfo struct {
		City    string `json:"city"`
		Country string `json:"country"`
	}
	objModel := aisdktest.NewMockLanguageModel(
		aisdktest.WithGenerateText(`{"city":"Kyoto","country":"Japan"}`),
	)
	out, err := aisdk.GenerateObject[CityInfo](context.Background(), objModel,
		aisdk.WithObjectPrompt("Extract city"),
	)
	if err != nil {
		t.Fatalf("GenerateObject error: %v", err)
	}
	if out.Object.City != "Kyoto" || out.Object.Country != "Japan" {
		t.Fatalf("unexpected object: %+v", out.Object)
	}
	objCalls := objModel.DoGenerateCalls()
	if len(objCalls) != 1 || objCalls[0].ResponseFormat == nil || objCalls[0].ResponseFormat.Type != spec.ResponseFormatJSON {
		t.Fatalf("expected JSON response format in captured call, got %+v", objCalls[0].ResponseFormat)
	}
}

func TestMockLanguageModel_StreamAndDelays(t *testing.T) {
	model := aisdktest.NewMockLanguageModel(
		aisdktest.WithStreamText([]string{"Hello, ", "world", "!"}),
		aisdktest.WithStreamDelays(10*time.Millisecond, 5*time.Millisecond),
	)

	start := time.Now()
	st, err := aisdk.StreamText(context.Background(), model, aisdk.WithPrompt("greet"))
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
	elapsed := time.Since(start)
	if b.String() != "Hello, world!" {
		t.Fatalf("text = %q, want %q", b.String(), "Hello, world!")
	}
	if elapsed < 15*time.Millisecond {
		t.Fatalf("expected simulated delays >= 15ms, got %s", elapsed)
	}
	if len(model.DoStreamCalls()) != 1 {
		t.Fatalf("DoStreamCalls = %d, want 1", len(model.DoStreamCalls()))
	}
}

func TestMockLanguageModel_StreamToolsAndError(t *testing.T) {
	type AddIn struct {
		A int `json:"a"`
		B int `json:"b"`
	}
	type AddOut struct {
		Sum int `json:"sum"`
	}

	model := aisdktest.NewMockLanguageModel(
		aisdktest.WithStreamParts(
			aisdktest.ToolCallStreamParts(spec.ToolCallPart{
				ToolCallID: "tc-1",
				ToolName:   "add",
				Input:      json.RawMessage(`{"a":2,"b":3}`),
			}),
			aisdktest.TextStreamParts("Sum is ", "5."),
		),
	)
	addTool := aisdk.NewTool("add", "Add numbers", func(_ context.Context, in AddIn) (AddOut, error) {
		return AddOut{Sum: in.A + in.B}, nil
	})

	st, err := aisdk.StreamText(context.Background(), model,
		aisdk.WithPrompt("2+3"),
		aisdk.WithTools(addTool),
		aisdk.WithMaxSteps(3),
	)
	if err != nil {
		t.Fatalf("StreamText error: %v", err)
	}
	defer st.Close()
	res, err := st.Result()
	if err != nil {
		t.Fatalf("Result error: %v", err)
	}
	if res.Text != "Sum is 5." || len(res.Steps) != 2 {
		t.Fatalf("unexpected stream tool result: steps=%d text=%q", len(res.Steps), res.Text)
	}

	// Stream error part propagates cleanly.
	boom := errors.New("stream exploded")
	errModel := aisdktest.NewMockLanguageModel(
		aisdktest.WithStreamParts([]spec.StreamPart{
			{Type: spec.StreamPartStreamStart},
			{Type: spec.StreamPartTextStart, ID: "t0"},
			{Type: spec.StreamPartTextDelta, ID: "t0", Delta: "partial"},
			{Type: spec.StreamPartError, Err: boom},
		}),
	)
	st2, err := aisdk.StreamText(context.Background(), errModel, aisdk.WithPrompt("fail"), aisdk.WithMaxRetries(0))
	if err != nil {
		t.Fatalf("StreamText init error: %v", err)
	}
	defer st2.Close()
	var gotErr error
	for _, sErr := range st2.TextStream() {
		if sErr != nil {
			gotErr = sErr
			break
		}
	}
	if !errors.Is(gotErr, boom) {
		t.Fatalf("stream error = %v, want %v", gotErr, boom)
	}
}

func TestSimulateStream_CancelAndEarlyClose(t *testing.T) {
	runtime.GC()
	before := runtime.NumGoroutine()

	ctx, cancel := context.WithCancel(context.Background())
	sr := aisdktest.SimulateStream(ctx,
		aisdktest.TextStreamParts("a", "b", "c", "d"),
		aisdktest.WithChunkDelay(200*time.Millisecond),
	)

	go func() {
		time.Sleep(30 * time.Millisecond)
		cancel()
	}()

	var gotErr error
	for _, err := range sr.Stream {
		if err != nil {
			gotErr = err
			break
		}
	}
	if !errors.Is(gotErr, context.Canceled) {
		t.Fatalf("expected context.Canceled, got %v", gotErr)
	}
	_ = sr.Close()

	// Early break + Close must stop immediately without goroutine leaks.
	sr2 := aisdktest.SimulateStream(context.Background(),
		aisdktest.TextStreamParts("1", "2", "3", "4"),
		aisdktest.WithChunkDelay(50*time.Millisecond),
	)
	count := 0
	for part, err := range sr2.Stream {
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if part.Type == spec.StreamPartTextDelta {
			count++
			if count == 1 {
				_ = sr2.Close()
				break
			}
		}
	}
	if count != 1 {
		t.Fatalf("count = %d, want 1", count)
	}

	runtime.GC()
	time.Sleep(20 * time.Millisecond)
	after := runtime.NumGoroutine()
	if after > before+2 {
		t.Fatalf("possible goroutine leak: before=%d after=%d", before, after)
	}
}

func TestSimulateSeq(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	var got []string
	for v, err := range aisdktest.SimulateSeq(ctx, []string{"one", "two", "three"}, aisdktest.WithChunkDelay(2*time.Millisecond)) {
		if err != nil {
			t.Fatalf("unexpected err: %v", err)
		}
		got = append(got, v)
	}
	if strings.Join(got, ",") != "one,two,three" {
		t.Fatalf("got %v", got)
	}
}

func TestMockEmbeddingModel(t *testing.T) {
	// Scripted per-call batches with Reset.
	scripted := aisdktest.NewMockEmbeddingModel(
		aisdktest.WithEmbeddingProvider("mock-embed"),
		aisdktest.WithEmbeddingModelID("emb-v4"),
		aisdktest.WithMaxEmbeddingsPerCall(2),
		aisdktest.WithSupportsParallelCalls(false),
		aisdktest.WithEmbeddings(
			[][]float64{{0.1, 0.2}},
			[][]float64{{0.5, 0.6}},
		),
	)

	if scripted.SpecVersion() != spec.SpecVersionV4 || scripted.Provider() != "mock-embed" || scripted.ModelID() != "emb-v4" {
		t.Fatalf("metadata mismatch: %s %s %s", scripted.SpecVersion(), scripted.Provider(), scripted.ModelID())
	}
	if scripted.MaxEmbeddingsPerCall() != 2 || scripted.SupportsParallelCalls() {
		t.Fatalf("limits mismatch: max=%d parallel=%v", scripted.MaxEmbeddingsPerCall(), scripted.SupportsParallelCalls())
	}

	first, err := aisdk.Embed(context.Background(), scripted, "hello")
	if err != nil || len(first.Embedding) != 2 || first.Embedding[0] != 0.1 {
		t.Fatalf("Embed 1 failed: res=%+v err=%v", first, err)
	}
	second, err := aisdk.Embed(context.Background(), scripted, "world")
	if err != nil || len(second.Embedding) != 2 || second.Embedding[0] != 0.5 {
		t.Fatalf("Embed 2 failed: res=%+v err=%v", second, err)
	}
	calls := scripted.DoEmbedCalls()
	if len(calls) != 2 || calls[0].Values[0] != "hello" || calls[1].Values[0] != "world" {
		t.Fatalf("unexpected embed calls: %+v", calls)
	}

	scripted.Reset()
	replayed, err := aisdk.Embed(context.Background(), scripted, "again")
	if err != nil || len(replayed.Embedding) != 2 || replayed.Embedding[0] != 0.1 {
		t.Fatalf("post-Reset Embed failed: res=%+v err=%v", replayed, err)
	}

	// Dynamic DoEmbed callback with EmbedMany batching (order-independent across concurrent batch goroutines).
	batched := aisdktest.NewMockEmbeddingModel(
		aisdktest.WithMaxEmbeddingsPerCall(2),
		aisdktest.WithDoEmbed(func(_ context.Context, opts spec.EmbedOptions) (*spec.EmbedResult, error) {
			vecs := make([][]float64, len(opts.Values))
			for i, v := range opts.Values {
				vecs[i] = []float64{float64(len(v)), float64(v[0])}
			}
			return aisdktest.EmbedVectorsResult(vecs...), nil
		}),
	)
	many, err := aisdk.EmbedMany(context.Background(), batched, []string{"a", "bb", "ccc"})
	if err != nil {
		t.Fatalf("EmbedMany error: %v", err)
	}
	if len(many.Embeddings) != 3 || many.Embeddings[0][0] != 1 || many.Embeddings[2][0] != 3 {
		t.Fatalf("unexpected EmbedMany embeddings: %+v", many.Embeddings)
	}
	if len(batched.DoEmbedCalls()) != 2 {
		t.Fatalf("expected 2 batch calls, got %d", len(batched.DoEmbedCalls()))
	}
}

func TestMockRerankingModel(t *testing.T) {
	model := aisdktest.NewMockRerankingModel(
		aisdktest.WithRerankProvider("mock-rerank"),
		aisdktest.WithRerankModelID("rr-v4"),
		aisdktest.WithRerankResults(&spec.RerankResult{
			Ranking: []spec.RankedResult{
				{Index: 1, RelevanceScore: 0.95},
				{Index: 0, RelevanceScore: 0.40},
			},
		}),
	)

	if model.SpecVersion() != spec.SpecVersionV4 || model.Provider() != "mock-rerank" || model.ModelID() != "rr-v4" {
		t.Fatalf("metadata mismatch: %s %s %s", model.SpecVersion(), model.Provider(), model.ModelID())
	}

	res, err := aisdk.RerankStrings(context.Background(), model, "go generics", []string{"doc0", "doc1"})
	if err != nil {
		t.Fatalf("RerankStrings error: %v", err)
	}
	if len(res.Ranking) != 2 || res.Ranking[0].Index != 1 {
		t.Fatalf("unexpected ranking: %+v", res.Ranking)
	}
	calls := model.DoRerankCalls()
	if len(calls) != 1 || calls[0].Query != "go generics" || len(calls[0].Documents) != 2 {
		t.Fatalf("unexpected rerank calls: %+v", calls)
	}
}

func TestMockIDAndMockValues(t *testing.T) {
	nextID := aisdktest.MockID("msg-")
	if got := []string{nextID(), nextID(), nextID()}; strings.Join(got, ",") != "msg-0,msg-1,msg-2" {
		t.Fatalf("MockID = %v", got)
	}

	defaultID := aisdktest.MockID("")
	if got := defaultID(); got != "id-0" {
		t.Fatalf("default MockID = %q, want id-0", got)
	}

	nextVal := aisdktest.MockValues("first", "second", "sticky")
	want := []string{"first", "second", "sticky", "sticky", "sticky"}
	for i, w := range want {
		if got := nextVal(); got != w {
			t.Fatalf("MockValues call %d = %q, want %q", i, got, w)
		}
	}

	emptyVal := aisdktest.MockValues[int]()
	if emptyVal() != 0 {
		t.Fatal("empty MockValues did not return zero value")
	}

	// Concurrency safety check under -race.
	idGen := aisdktest.MockID("c-")
	valGen := aisdktest.MockValues(1, 2, 3)
	model := aisdktest.NewMockLanguageModel(aisdktest.WithDoGenerate(func(_ context.Context, _ spec.CallOptions) (*spec.GenerateResult, error) {
		return aisdktest.TextResult(fmt.Sprintf("%s:%d", idGen(), valGen())), nil
	}))
	var wg sync.WaitGroup
	for range 16 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			if _, err := aisdk.GenerateText(context.Background(), model, aisdk.WithPrompt("hi")); err != nil {
				t.Errorf("concurrent GenerateText error: %v", err)
			}
		}()
	}
	wg.Wait()
	if len(model.DoGenerateCalls()) != 16 {
		t.Fatalf("expected 16 captured calls, got %d", len(model.DoGenerateCalls()))
	}
}

func TestVercelDefaultsAndNotImplemented(t *testing.T) {
	lm := aisdktest.NewMockLanguageModel()
	if lm.SpecVersion() != spec.SpecVersionV4 || lm.Provider() != "mock-provider" || lm.ModelID() != "mock-model-id" {
		t.Fatalf("language defaults mismatch: %s %s %s", lm.SpecVersion(), lm.Provider(), lm.ModelID())
	}
	if _, err := lm.DoGenerate(context.Background(), spec.CallOptions{}); !errors.Is(err, aisdktest.ErrNotImplemented) {
		t.Fatalf("unconfigured DoGenerate err = %v, want ErrNotImplemented", err)
	}
	if _, err := lm.DoStream(context.Background(), spec.CallOptions{}); !errors.Is(err, aisdktest.ErrNotImplemented) {
		t.Fatalf("unconfigured DoStream err = %v, want ErrNotImplemented", err)
	}

	em := aisdktest.NewMockEmbeddingModel()
	if em.SpecVersion() != spec.SpecVersionV4 || em.Provider() != "mock-provider" || em.ModelID() != "mock-model-id" {
		t.Fatalf("embedding defaults mismatch: %s %s %s", em.SpecVersion(), em.Provider(), em.ModelID())
	}
	if em.MaxEmbeddingsPerCall() != 1 || em.SupportsParallelCalls() {
		t.Fatalf("embedding Vercel defaults mismatch: max=%d parallel=%v (want 1, false)", em.MaxEmbeddingsPerCall(), em.SupportsParallelCalls())
	}
	if _, err := em.DoEmbed(context.Background(), spec.EmbedOptions{Values: []string{"x"}}); !errors.Is(err, aisdktest.ErrNotImplemented) {
		t.Fatalf("unconfigured DoEmbed err = %v, want ErrNotImplemented", err)
	}
	if unlimited := aisdktest.NewMockEmbeddingModel(aisdktest.WithMaxEmbeddingsPerCall(-1)); unlimited.MaxEmbeddingsPerCall() != 0 {
		t.Fatalf("unlimited MaxEmbeddingsPerCall = %d, want 0", unlimited.MaxEmbeddingsPerCall())
	}

	rm := aisdktest.NewMockRerankingModel()
	if rm.SpecVersion() != spec.SpecVersionV4 || rm.Provider() != "mock-provider" || rm.ModelID() != "mock-model-id" {
		t.Fatalf("rerank defaults mismatch: %s %s %s", rm.SpecVersion(), rm.Provider(), rm.ModelID())
	}
	if _, err := rm.DoRerank(context.Background(), spec.RerankOptions{}); !errors.Is(err, aisdktest.ErrNotImplemented) {
		t.Fatalf("unconfigured DoRerank err = %v, want ErrNotImplemented", err)
	}
}

func TestSingleValueRepeatingSemantics(t *testing.T) {
	lm := aisdktest.NewMockLanguageModel(
		aisdktest.WithGenerateResult(aisdktest.TextResult("always")),
		aisdktest.WithStreamResponse(aisdktest.StreamResponse{
			Parts: aisdktest.TextStreamParts("re", "peat"),
		}),
	)
	for i := range 3 {
		res, err := aisdk.GenerateText(context.Background(), lm, aisdk.WithPrompt("p"))
		if err != nil || res.Text != "always" {
			t.Fatalf("repeat generate %d: res=%v err=%v", i, res, err)
		}
		st, err := aisdk.StreamText(context.Background(), lm, aisdk.WithPrompt("p"))
		if err != nil {
			t.Fatalf("repeat stream %d init: %v", i, err)
		}
		sRes, err := st.Result()
		_ = st.Close()
		if err != nil || sRes.Text != "repeat" {
			t.Fatalf("repeat stream %d: res=%v err=%v", i, sRes, err)
		}
	}

	em := aisdktest.NewMockEmbeddingModel(
		aisdktest.WithEmbedResult(aisdktest.EmbedVectorsResult([]float64{1.0, 2.0})),
	)
	for i := range 3 {
		res, err := aisdk.Embed(context.Background(), em, "v")
		if err != nil || len(res.Embedding) != 2 || res.Embedding[0] != 1.0 {
			t.Fatalf("repeat embed %d: res=%v err=%v", i, res, err)
		}
	}

	rm := aisdktest.NewMockRerankingModel(
		aisdktest.WithRerankResult(&spec.RerankResult{
			Ranking: []spec.RankedResult{{Index: 0, RelevanceScore: 0.9}},
		}),
	)
	for i := range 3 {
		res, err := aisdk.RerankStrings(context.Background(), rm, "q", []string{"doc"})
		if err != nil || len(res.Ranking) != 1 || res.Ranking[0].RelevanceScore != 0.9 {
			t.Fatalf("repeat rerank %d: res=%v err=%v", i, res, err)
		}
	}
}

func TestCapturedOptionsDeepCloneIsolation(t *testing.T) {
	maxTok := 128
	temp := 0.5
	strict := true
	nested := map[string]any{"effort": "high"}
	provOpts := spec.ProviderOptions{"anthropic": {"thinking": nested}}
	schemaBytes := json.RawMessage(`{"type":"object"}`)
	opts := spec.CallOptions{
		Prompt:          []spec.Message{{Role: spec.RoleUser, Content: spec.ContentParts{spec.Text("hi")}, ProviderOptions: provOpts}},
		MaxOutputTokens: &maxTok,
		Temperature:     &temp,
		ResponseFormat:  &spec.ResponseFormat{Type: spec.ResponseFormatJSON, Schema: schemaBytes, Strict: &strict},
		Headers:         map[string]string{"X-Test": "original"},
		ProviderOptions: provOpts,
	}

	lm := aisdktest.NewMockLanguageModel(aisdktest.WithGenerateResult(aisdktest.TextResult("ok")))
	if _, err := lm.DoGenerate(context.Background(), opts); err != nil {
		t.Fatalf("DoGenerate error: %v", err)
	}

	// Mutate caller-owned pointers, maps, and slices after the call.
	maxTok = 999
	temp = 1.9
	strict = false
	nested["effort"] = "mutated"
	opts.Headers["X-Test"] = "mutated"
	schemaBytes[0] = 'X'

	captured := lm.DoGenerateCalls()
	if len(captured) != 1 {
		t.Fatalf("captured = %d, want 1", len(captured))
	}
	c := captured[0]
	if *c.MaxOutputTokens != 128 || *c.Temperature != 0.5 || !*c.ResponseFormat.Strict {
		t.Fatalf("pointer fields mutated: maxTok=%d temp=%v strict=%v", *c.MaxOutputTokens, *c.Temperature, *c.ResponseFormat.Strict)
	}
	if string(c.ResponseFormat.Schema) != `{"type":"object"}` {
		t.Fatalf("schema bytes mutated: %q", string(c.ResponseFormat.Schema))
	}
	if c.Headers["X-Test"] != "original" {
		t.Fatalf("headers mutated: %v", c.Headers)
	}
	gotThinking, _ := c.ProviderOptions.Get("anthropic", "thinking")
	if tm, ok := gotThinking.(map[string]any); !ok || tm["effort"] != "high" {
		t.Fatalf("nested ProviderOptions mutated: %#v", gotThinking)
	}

	// Same deep-clone check for EmbedOptions and RerankOptions.
	dims := 256
	embOpts := spec.EmbedOptions{
		Values:          []string{"a"},
		Dimensions:      &dims,
		ProviderOptions: spec.ProviderOptions{"openai": {"nested": map[string]any{"k": "v"}}},
	}
	em := aisdktest.NewMockEmbeddingModel(aisdktest.WithEmbedResult(aisdktest.EmbedVectorsResult([]float64{0.1})))
	if _, err := em.DoEmbed(context.Background(), embOpts); err != nil {
		t.Fatalf("DoEmbed error: %v", err)
	}
	dims = 12
	embOpts.ProviderOptions["openai"]["nested"].(map[string]any)["k"] = "mutated"
	ec := em.DoEmbedCalls()[0]
	if *ec.Dimensions != 256 || ec.ProviderOptions["openai"]["nested"].(map[string]any)["k"] != "v" {
		t.Fatalf("captured EmbedOptions mutated: dims=%d opts=%#v", *ec.Dimensions, ec.ProviderOptions)
	}

	topN := 5
	rrOpts := spec.RerankOptions{
		Query:           "q",
		Documents:       []spec.RerankDocument{{JSON: json.RawMessage(`{"a":1}`)}},
		TopN:            &topN,
		ProviderOptions: spec.ProviderOptions{"cohere": {"nested": map[string]any{"k": "v"}}},
	}
	rm := aisdktest.NewMockRerankingModel(aisdktest.WithRerankResult(&spec.RerankResult{}))
	if _, err := rm.DoRerank(context.Background(), rrOpts); err != nil {
		t.Fatalf("DoRerank error: %v", err)
	}
	topN = 99
	rrOpts.Documents[0].JSON[0] = 'X'
	rrOpts.ProviderOptions["cohere"]["nested"].(map[string]any)["k"] = "mutated"
	rc := rm.DoRerankCalls()[0]
	if *rc.TopN != 5 || string(rc.Documents[0].JSON) != `{"a":1}` || rc.ProviderOptions["cohere"]["nested"].(map[string]any)["k"] != "v" {
		t.Fatalf("captured RerankOptions mutated: topN=%d doc=%q opts=%#v", *rc.TopN, string(rc.Documents[0].JSON), rc.ProviderOptions)
	}
}
