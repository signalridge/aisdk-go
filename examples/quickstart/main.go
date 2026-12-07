// Command quickstart demonstrates GenerateText, GenerateObject[T], and typed
// multi-step tool calling with aisdk-go.
//
// By default it runs offline against an in-process mock OpenAI server so
// `go run ./examples/quickstart` succeeds without credentials. Pass -api-key
// (and optionally -base-url / -model) to query a live OpenAI-compatible endpoint.
package main

import (
	"context"
	"encoding/json"
	"flag"
	"fmt"
	"log"
	"net/http"
	"net/http/httptest"
	"strings"

	"github.com/signalridge/aisdk-go"
	"github.com/signalridge/aisdk-go/provider/openai"
)

type Paper struct {
	Title string `json:"title" jsonschema:"description=Paper title"`
	Year  int    `json:"year"`
}

type AirportQuery struct {
	Code string `json:"code" jsonschema:"description=IATA airport code"`
}

type AirportInfo struct {
	City string `json:"city"`
}

func main() {
	apiKey := flag.String("api-key", "", "API key (leave empty to run against in-process demo server)")
	baseURL := flag.String("base-url", openai.DefaultBaseURL, "OpenAI-compatible base URL")
	modelID := flag.String("model", "gpt-4o-mini", "Model identifier")
	flag.Parse()

	if *apiKey == "" {
		srv := startDemoServer()
		defer srv.Close()
		*baseURL = srv.URL
		*apiKey = "demo-key"
	}

	ctx := context.Background()
	p := openai.New(
		openai.WithBaseURL(*baseURL),
		openai.WithAPIKey(*apiKey),
	)
	model := p.Chat(*modelID)

	textRes, err := aisdk.GenerateText(ctx, model,
		aisdk.WithPrompt("Explain Go iter.Seq2 in one sentence."),
	)
	if err != nil {
		log.Fatal(err)
	}
	fmt.Println("GenerateText:", textRes.Text)

	objRes, err := aisdk.GenerateObject[Paper](ctx, model,
		aisdk.WithObjectPrompt("Extract title and year for Knuth (1984), Literate Programming."),
	)
	if err != nil {
		log.Fatal(err)
	}
	fmt.Printf("GenerateObject: %s (%d)\n", objRes.Object.Title, objRes.Object.Year)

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

	toolRes, err := aisdk.GenerateText(ctx, model,
		aisdk.WithPrompt("Which city does NRT serve?"),
		aisdk.WithTools(lookupTool),
		aisdk.WithMaxSteps(3),
	)
	if err != nil {
		log.Fatal(err)
	}
	fmt.Printf("ToolLoop (%d steps): %s\n", len(toolRes.Steps), toolRes.Text)
}

func startDemoServer() *httptest.Server {
	return httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var req struct {
			Messages       []json.RawMessage `json:"messages"`
			Tools          []json.RawMessage `json:"tools"`
			ResponseFormat *struct {
				Type string `json:"type"`
			} `json:"response_format"`
		}
		_ = json.NewDecoder(r.Body).Decode(&req)
		w.Header().Set("Content-Type", "application/json")
		if req.ResponseFormat != nil && req.ResponseFormat.Type == "json_schema" {
			_, _ = fmt.Fprint(w, `{"id":"demo-2","choices":[{"index":0,"message":{"role":"assistant","content":"{\"title\":\"Literate Programming\",\"year\":1984}"},"finish_reason":"stop"}],"usage":{"prompt_tokens":12,"completion_tokens":8,"total_tokens":20}}`)
			return
		}
		if len(req.Tools) > 0 {
			msgsJSON, _ := json.Marshal(req.Messages)
			if !strings.Contains(string(msgsJSON), `"role":"tool"`) {
				_, _ = fmt.Fprint(w, `{"id":"demo-3","choices":[{"index":0,"message":{"role":"assistant","tool_calls":[{"id":"call_1","type":"function","function":{"name":"lookup_city","arguments":"{\"code\":\"NRT\"}"}}]},"finish_reason":"tool_calls"}],"usage":{"prompt_tokens":14,"completion_tokens":8,"total_tokens":22}}`)
				return
			}
			_, _ = fmt.Fprint(w, `{"id":"demo-4","choices":[{"index":0,"message":{"role":"assistant","content":"NRT serves Tokyo."},"finish_reason":"stop"}],"usage":{"prompt_tokens":24,"completion_tokens":5,"total_tokens":29}}`)
			return
		}
		_, _ = fmt.Fprint(w, `{"id":"demo-1","choices":[{"index":0,"message":{"role":"assistant","content":"iter.Seq2 streams (value, error) pairs using standard Go range loops."},"finish_reason":"stop"}],"usage":{"prompt_tokens":10,"completion_tokens":12,"total_tokens":22}}`)
	}))
}
