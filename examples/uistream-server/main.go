// Command uistream-server runs a minimal net/http server exposing a UI Message
// Stream v1 /api/chat SSE endpoint (x-vercel-ai-ui-message-stream: v1).
package main

import (
	"encoding/json"
	"flag"
	"log"
	"net/http"

	"github.com/signalridge/aisdk-go"
	"github.com/signalridge/aisdk-go/provider/ollama"
	"github.com/signalridge/aisdk-go/provider/openai"
)

func main() {
	addr := flag.String("addr", "127.0.0.1:8080", "HTTP listen address")
	apiKey := flag.String("openai-api-key", "", "OpenAI API key (if empty, uses local Ollama)")
	modelSpec := flag.String("model", "ollama:qwen3:8b", "Registry model ID (e.g. openai:gpt-4o or ollama:qwen3:8b)")
	flag.Parse()

	reg := aisdk.NewRegistry(
		aisdk.WithProvider(ollama.New()),
		aisdk.WithProvider(openai.New(openai.WithAPIKey(*apiKey))),
	)
	model, err := reg.LanguageModel(*modelSpec)
	if err != nil {
		log.Fatal(err)
	}

	mux := http.NewServeMux()
	mux.HandleFunc("POST /api/chat", func(w http.ResponseWriter, r *http.Request) {
		var body struct {
			Messages []aisdk.UIMessage `json:"messages"`
		}
		if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
			http.Error(w, "invalid JSON payload", http.StatusBadRequest)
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

	log.Printf("listening on http://%s (model=%s)", *addr, *modelSpec)
	log.Fatal(http.ListenAndServe(*addr, mux))
}
