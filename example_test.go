package aisdk_test

import (
	"context"
	"encoding/json"
	"fmt"
	"log"
	"net/http"
	"net/http/httptest"
	"strings"

	"github.com/signalridge/aisdk-go"
	"github.com/signalridge/aisdk-go/aisdktest"
	"github.com/signalridge/aisdk-go/provider/anthropic"
	"github.com/signalridge/aisdk-go/provider/gemini"
	"github.com/signalridge/aisdk-go/provider/openai"
	"github.com/signalridge/aisdk-go/provider/openaicompat"
	"github.com/signalridge/aisdk-go/spec"
)

func newDemoOpenAIServer() *httptest.Server {
	return httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var req struct {
			Stream         bool              `json:"stream"`
			Messages       []json.RawMessage `json:"messages"`
			Tools          []json.RawMessage `json:"tools"`
			ResponseFormat *struct {
				Type string `json:"type"`
			} `json:"response_format"`
		}
		_ = json.NewDecoder(r.Body).Decode(&req)

		if req.Stream {
			w.Header().Set("Content-Type", "text/event-stream")
			_, _ = fmt.Fprint(w, "data: {\"id\":\"c1\",\"choices\":[{\"index\":0,\"delta\":{\"role\":\"assistant\",\"content\":\"Go \"},\"finish_reason\":null}]}\n\n")
			_, _ = fmt.Fprint(w, "data: {\"id\":\"c1\",\"choices\":[{\"index\":0,\"delta\":{\"content\":\"streams cleanly.\"},\"finish_reason\":\"stop\"}],\"usage\":{\"prompt_tokens\":8,\"completion_tokens\":3,\"total_tokens\":11}}\n\n")
			_, _ = fmt.Fprint(w, "data: [DONE]\n\n")
			return
		}

		w.Header().Set("Content-Type", "application/json")
		if req.ResponseFormat != nil && req.ResponseFormat.Type == "json_schema" {
			_, _ = fmt.Fprint(w, `{"id":"c2","choices":[{"index":0,"message":{"role":"assistant","content":"{\"title\":\"Attention Is All You Need\",\"year\":2017}"},"finish_reason":"stop"}],"usage":{"prompt_tokens":12,"completion_tokens":10,"total_tokens":22}}`)
			return
		}
		if len(req.Tools) > 0 && !strings.Contains(string(mustJSON(req.Messages)), `"role":"tool"`) {
			_, _ = fmt.Fprint(w, `{"id":"c3","choices":[{"index":0,"message":{"role":"assistant","tool_calls":[{"id":"call_1","type":"function","function":{"name":"lookup_city","arguments":"{\"code\":\"NRT\"}"}}]},"finish_reason":"tool_calls"}],"usage":{"prompt_tokens":15,"completion_tokens":8,"total_tokens":23}}`)
			return
		}
		if len(req.Tools) > 0 {
			_, _ = fmt.Fprint(w, `{"id":"c4","choices":[{"index":0,"message":{"role":"assistant","content":"NRT serves Tokyo."},"finish_reason":"stop"}],"usage":{"prompt_tokens":25,"completion_tokens":5,"total_tokens":30}}`)
			return
		}
		_, _ = fmt.Fprint(w, `{"id":"c0","choices":[{"index":0,"message":{"role":"assistant","content":"iter.Seq2 yields (value, error) pairs lazily with range-loop cancellation."},"finish_reason":"stop"}],"usage":{"prompt_tokens":10,"completion_tokens":14,"total_tokens":24}}`)
	}))
}

func mustJSON(v any) []byte {
	b, _ := json.Marshal(v)
	return b
}

func Example() {
	srv := newDemoOpenAIServer()
	defer srv.Close()

	p := openai.New(
		openai.WithBaseURL(srv.URL),
		openai.WithAPIKey("demo-key"),
	)

	res, err := aisdk.GenerateText(
		context.Background(),
		p.Chat("gpt-4o"),
		aisdk.WithPrompt("Explain Go iter.Seq2 in one sentence."),
	)
	if err != nil {
		log.Fatal(err)
	}
	fmt.Println(res.Text)
	// Output:
	// iter.Seq2 yields (value, error) pairs lazily with range-loop cancellation.
}

func ExampleStreamText() {
	srv := newDemoOpenAIServer()
	defer srv.Close()

	p := openai.New(openai.WithBaseURL(srv.URL), openai.WithAPIKey("demo-key"))

	stream, err := aisdk.StreamText(
		context.Background(),
		p.Chat("gpt-4o"),
		aisdk.WithPrompt("Say hello"),
	)
	if err != nil {
		log.Fatal(err)
	}
	defer stream.Close()

	for delta, err := range stream.TextStream() {
		if err != nil {
			log.Fatal(err)
		}
		fmt.Print(delta)
	}
	fmt.Println()
	// Output:
	// Go streams cleanly.
}

func ExampleGenerateObject() {
	srv := newDemoOpenAIServer()
	defer srv.Close()

	type Paper struct {
		Title string `json:"title" jsonschema:"description=Paper title"`
		Year  int    `json:"year"`
	}

	p := openai.New(openai.WithBaseURL(srv.URL), openai.WithAPIKey("demo-key"))

	out, err := aisdk.GenerateObject[Paper](
		context.Background(),
		p.Chat("gpt-4o"),
		aisdk.WithObjectPrompt("Extract citation metadata."),
	)
	if err != nil {
		log.Fatal(err)
	}
	fmt.Printf("%s (%d)\n", out.Object.Title, out.Object.Year)
	// Output:
	// Attention Is All You Need (2017)
}

func ExampleNewTool() {
	srv := newDemoOpenAIServer()
	defer srv.Close()

	type AirportQuery struct {
		Code string `json:"code" jsonschema:"description=IATA airport code"`
	}
	type AirportInfo struct {
		City string `json:"city"`
	}

	lookupTool := aisdk.NewTool(
		"lookup_city",
		"Look up the city served by an IATA airport code.",
		func(ctx context.Context, in AirportQuery) (AirportInfo, error) {
			if in.Code == "NRT" {
				return AirportInfo{City: "Tokyo"}, nil
			}
			return AirportInfo{City: "Unknown"}, nil
		},
	)

	p := openai.New(openai.WithBaseURL(srv.URL), openai.WithAPIKey("demo-key"))

	res, err := aisdk.GenerateText(
		context.Background(),
		p.Chat("gpt-4o"),
		aisdk.WithPrompt("Which city does NRT serve?"),
		aisdk.WithTools(lookupTool),
		aisdk.WithMaxSteps(3),
	)
	if err != nil {
		log.Fatal(err)
	}
	fmt.Printf("steps=%d text=%s\n", len(res.Steps), res.Text)
	// Output:
	// steps=2 text=NRT serves Tokyo.
}

func ExampleNewRegistry() {
	srv := newDemoOpenAIServer()
	defer srv.Close()

	reg := aisdk.NewRegistry(
		aisdk.WithProvider(openai.New(openai.WithBaseURL(srv.URL), openai.WithAPIKey("demo-key"))),
		aisdk.WithAliases(map[string]string{"fast": "openai:gpt-4o-mini"}),
	)

	model, err := reg.LanguageModel("fast")
	if err != nil {
		log.Fatal(err)
	}
	fmt.Println(model.Provider(), model.ModelID())
	// Output:
	// openai.chat gpt-4o-mini
}

func ExampleStreamTextResult_PipeUIMessageStreamToResponse() {
	srv := newDemoOpenAIServer()
	defer srv.Close()

	p := openai.New(openai.WithBaseURL(srv.URL), openai.WithAPIKey("demo-key"))
	model := p.Chat("gpt-4o")

	rec := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodPost, "/api/chat", strings.NewReader(`{
		"messages":[{"id":"u1","role":"user","parts":[{"type":"text","text":"Say hello"}]}]
	}`))

	var body struct {
		Messages []aisdk.UIMessage `json:"messages"`
	}
	_ = json.NewDecoder(req.Body).Decode(&body)
	msgs, _ := aisdk.ConvertToModelMessages(body.Messages)

	stream, err := aisdk.StreamText(req.Context(), model, aisdk.WithMessages(msgs...))
	if err != nil {
		log.Fatal(err)
	}
	if err := stream.PipeUIMessageStreamToResponse(rec); err != nil {
		log.Fatal(err)
	}
	fmt.Println(rec.Header().Get(aisdk.UIStreamHeaderName))
	// Output:
	// v1
}

// compileCheckREADMESnippets keeps every Go snippet in README.md, README.zh.md,
// and README.ja.md compile-checked by `go test` without rendering a duplicate
// package-level example on pkg.go.dev.
func compileCheckREADMESnippets() {
	ctx := context.Background()
	p := openai.New(openai.WithAPIKey("your-api-key"))

	res, err := aisdk.GenerateText(ctx, p.Chat("gpt-4o"),
		aisdk.WithPrompt("Explain Go iter.Seq2 in one sentence."),
	)
	if err != nil {
		log.Fatal(err)
	}
	fmt.Println(res.Text)

	textStream, err := aisdk.StreamText(ctx, p.Chat("gpt-4o"),
		aisdk.WithPrompt("Summarize structured concurrency in three bullets."),
	)
	if err != nil {
		log.Fatal(err)
	}
	defer textStream.Close()

	for delta, err := range textStream.TextStream() {
		if err != nil {
			log.Fatal(err)
		}
		fmt.Print(delta)
	}

	type Paper struct {
		Title   string   `json:"title" jsonschema:"description=Paper title"`
		Authors []string `json:"authors"`
		Year    int      `json:"year"`
	}

	reg := aisdk.NewRegistry(aisdk.WithProvider(p))
	model, err := reg.LanguageModel("openai:gpt-4o")
	if err != nil {
		log.Fatal(err)
	}

	out, err := aisdk.GenerateObject[Paper](ctx, model,
		aisdk.WithObjectPrompt("Extract metadata for Knuth (1984), Literate Programming."),
	)
	if err != nil {
		log.Fatal(err)
	}
	fmt.Println(out.Object.Title, out.Object.Year)

	type WeatherInput struct {
		City string `json:"city" jsonschema:"description=City name"`
	}
	type WeatherOutput struct {
		TempC float64 `json:"tempC"`
	}

	weatherTool := aisdk.NewTool(
		"get_weather",
		"Fetch the current temperature in Celsius.",
		func(ctx context.Context, in WeatherInput) (WeatherOutput, error) {
			return WeatherOutput{TempC: 21.5}, nil
		},
	)

	stepRes, err := aisdk.GenerateText(ctx, model,
		aisdk.WithPrompt("What is the weather in Kyoto?"),
		aisdk.WithTools(weatherTool),
		aisdk.WithMaxSteps(4),
	)
	if err != nil {
		log.Fatal(err)
	}
	fmt.Println(stepRes.Text)

	http.HandleFunc("/api/chat", func(w http.ResponseWriter, r *http.Request) {
		var body struct {
			Messages []aisdk.UIMessage `json:"messages"`
		}
		if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
			http.Error(w, "invalid request body", http.StatusBadRequest)
			return
		}
		msgs, err := aisdk.ConvertToModelMessages(body.Messages)
		if err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}

		stream, err := aisdk.StreamText(r.Context(), model, aisdk.WithMessages(msgs...))
		if err != nil {
			http.Error(w, err.Error(), http.StatusBadGateway)
			return
		}
		_ = stream.PipeUIMessageStreamToResponse(w)
	})

	specInfo, ok := openaicompat.LookupOpenCodeGoModel("claude-haiku-5-5")
	if !ok {
		log.Fatal("model not found in OpenCode Go catalog")
	}
	switch specInfo.Protocol {
	case openaicompat.OpenCodeGoProtocolMessages:
		ap := anthropic.New(
			anthropic.WithBaseURL(specInfo.BaseURL),
			anthropic.WithAPIKey("your-opencode-go-key"),
			anthropic.WithSessionHeader(openaicompat.OpenCodeGoSessionHeader),
		)
		res, err := aisdk.GenerateText(ctx, ap.Chat(specInfo.ID),
			aisdk.WithPrompt("Explain Go iter.Seq2 in one sentence."),
			aisdk.WithProviderOptions(anthropic.WithProviderOptions(anthropic.CallOptions{
				Thinking: &anthropic.Thinking{Type: "adaptive", Display: "summarized"},
				Effort:   "high",
			})),
		)
		if err != nil {
			log.Fatal(err)
		}
		fmt.Println(res.Text)
	case openaicompat.OpenCodeGoProtocolChatCompletions:
		caps, _ := openaicompat.OpenCodeGoChatCapabilities(specInfo.ID)
		cp := openaicompat.OpenCodeGoInference(
			openaicompat.WithAPIKey("your-opencode-go-key"),
			openaicompat.WithCapabilities(caps),
		)
		_, _ = aisdk.GenerateText(ctx, cp.Chat(specInfo.ID), aisdk.WithPrompt("Hello"))
	case openaicompat.OpenCodeGoProtocolResponses:
		op := openai.New(
			openai.WithBaseURL(specInfo.BaseURL),
			openai.WithAPIKey("your-opencode-go-key"),
			openai.WithSessionHeader(openaicompat.OpenCodeGoSessionHeader),
		)
		_, _ = aisdk.GenerateText(ctx, op.Responses(specInfo.ID), aisdk.WithPrompt("Hello"))
	case openaicompat.OpenCodeGoProtocolGenerateContent:
		gp := gemini.New(
			gemini.WithBaseURL(specInfo.BaseURL),
			gemini.WithAPIKey("your-opencode-go-key"),
			gemini.WithSessionHeader(openaicompat.OpenCodeGoSessionHeader),
		)
		_, _ = aisdk.GenerateText(ctx, gp.Chat(specInfo.ID), aisdk.WithPrompt("Hello"))
	}

	mockModel := aisdktest.NewMockLanguageModel(
		aisdktest.WithGenerateResults(
			aisdktest.ToolCallResult(spec.ToolCallPart{
				ToolCallID: aisdktest.MockID("call-")(),
				ToolName:   "get_weather",
				Input:      json.RawMessage(`{"city":"Kyoto"}`),
			}),
			aisdktest.TextResult("Kyoto is 21.5C."),
		),
		aisdktest.WithStreamText([]string{"Go ", "tests ", "fast."}),
	)

	testRes, err := aisdk.GenerateText(ctx, mockModel,
		aisdk.WithPrompt("What is the weather in Kyoto?"),
		aisdk.WithTools(weatherTool),
		aisdk.WithMaxSteps(4),
	)
	if err != nil {
		log.Fatal(err)
	}
	fmt.Println(testRes.Text, len(mockModel.DoGenerateCalls()))
}
