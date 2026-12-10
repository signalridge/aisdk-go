<div align="center">

<h1>aisdk-go</h1>

<p><strong>A dependency-free Go port of the Vercel AI SDK core: one API over many model providers, with a UI Message Stream v1 server.</strong></p>

<p>
  <a href="#quick-start">Quick start</a> ·
  <a href="docs/providers.md">Providers</a> ·
  <a href="docs/design.md">Design</a> ·
  <a href="docs/structure.md">Structure</a> ·
  <a href="CHANGELOG.md">Changelog</a> ·
  <strong>English</strong> ·
  <a href="README.zh.md">简体中文</a> ·
  <a href="README.ja.md">日本語</a>
</p>

<p>
  <img alt="Go 1.26+" src="https://img.shields.io/badge/Go-1.26%2B-00ADD8?logo=go&logoColor=white">
  <img alt="Dependencies: none" src="https://img.shields.io/badge/dependencies-0-brightgreen">
  <img alt="License: MIT OR Apache-2.0" src="https://img.shields.io/badge/license-MIT%20OR%20Apache--2.0-blue">
</p>

</div>

aisdk-go lets a Go backend call OpenAI, Anthropic, Gemini, Ollama and OpenAI-compatible servers through one set of functions (`GenerateText`, `StreamText`, `GenerateObject[T]`, `Embed`, `Rerank`) and stream the result to a browser running the AI SDK's `useChat`. It uses only the Go standard library and does not import any vendor SDK.

## Highlights

- **No third-party modules.** `go.mod` has no `require` lines, including for tests. Importing a provider pulls in no vendor SDK tree.
- **Explicit configuration.** Library code never calls `os.Getenv` (an AST test enforces it) and never touches `http.DefaultClient`. The default HTTP client does not read proxy variables, refuses cross-origin redirects, and strips credential headers across hops. `WithRequestHook` lets you apply an egress policy to every request URL, redirects included. It checks URLs, not resolved IP addresses, so pair it with a custom dialer if you need to block private ranges.
- **Streams that fail loudly.** A stream that ends without its provider's terminal marker returns an error instead of a silent partial result. Breaking out of a `range` loop or cancelling the context closes the HTTP body.
- **Tools and structured output.** Typed tools (`NewTool[In, Out]`) run in a bounded multi-step loop. `GenerateObject[T]` and `StreamObject[T]` try native JSON Schema, then a tool call, then prompt-only JSON, validate against the schema, and apply best-effort repair to malformed or partial JSON.
- **UI Message Stream v1.** `PipeUIMessageStreamToResponse` writes the SSE protocol used by AI SDK 5/6 `useChat`, and masks upstream error text from the browser by default.
- **Providers.** OpenAI (Chat, Responses, Embeddings), Anthropic, Gemini, Ollama, ten OpenAI-compatible presets (OpenRouter, vLLM, LM Studio, llama.cpp, DeepSeek, DashScope, Moonshot, Zhipu, SiliconFlow, OpenCode Go) and Cohere, Jina, Voyage and generic `/v1/rerank` servers. See [docs/providers.md](docs/providers.md).
- **Testable.** The `aisdktest` package provides mock models and deterministic streams, and the repository ships recorded (VCR) cassettes plus an aimock conformance suite.

## Quick start

**1. Install.** The repository is private for now, so tell Go to skip the public proxy and authenticate with Git:

```sh
export GOPRIVATE=github.com/signalridge/*
go get github.com/signalridge/aisdk-go@latest
```

The module has no tagged release yet, so `@latest` resolves to the main branch. Go 1.26 or newer is required.

**2. Generate text.** Pass credentials explicitly; nothing is read from the environment:

```go
package main

import (
	"context"
	"fmt"
	"log"

	"github.com/signalridge/aisdk-go"
	"github.com/signalridge/aisdk-go/provider/openai"
)

func main() {
	ctx := context.Background()
	p := openai.New(openai.WithAPIKey("your-api-key"))

	res, err := aisdk.GenerateText(ctx, p.Chat("gpt-4o"),
		aisdk.WithPrompt("Explain Go iter.Seq2 in one sentence."),
	)
	if err != nil {
		log.Fatal(err)
	}
	fmt.Println(res.Text)
}
```

**3. Serve a `useChat` frontend.** Decode the browser's `UIMessage` history, stream the model, and pipe the AI SDK protocol straight to `http.ResponseWriter`:

```go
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
```

Complete programs, including an offline mode that needs no API key, are in [`examples/quickstart`](examples/quickstart/main.go), [`examples/uistream-server`](examples/uistream-server/main.go) and [`examples/testing-app`](examples/testing-app/assistant_test.go).

## Key concepts

- **Models are interfaces.** `spec.LanguageModel`, `spec.EmbeddingModel` and `spec.RerankingModel` are the V4 provider interfaces. Providers implement them; the top-level functions accept them, so mocks drop in anywhere.
- **Options, not config structs.** Calls take functional options (`WithPrompt`, `WithMessages`, `WithTools`, `WithMaxSteps`, `WithStopWhen`, `WithPrepareStep`).
- **Streaming is `iter.Seq2`.** `StreamText` returns `TextStream()` and `Parts()`; defer `Close()` so the connection is released if you stop early.
- **Registry.** `NewRegistry` resolves `"provider:model"` strings, so the model can come from configuration.
- **Middleware.** `WrapLanguageModel` composes default settings, reasoning extraction, simulated streaming and observation hooks.
- **Typed errors.** Failures map to sentinels such as `ErrRateLimit`, `ErrAuth` and `ErrContextLength`, usable with `errors.Is` and `errors.As`.

## How it compares

- **[Vercel AI SDK](https://ai-sdk.dev/)** is the TypeScript original. aisdk-go follows its function names and the UI Message Stream v1 wire format so a `useChat` frontend can talk to a Go backend. It is an independent implementation, not a binding, and tracks the core API only: image, speech and transcription have interfaces and orchestration but no vendor adapters yet.
- **[coder/aisdk-go](https://github.com/coder/aisdk-go)** is a thinner bridge. It converts streams from the official OpenAI, Anthropic and Google Go SDKs into the older AI SDK 4 data stream protocol, so you keep the vendor clients and their full endpoint coverage. aisdk-go replaces those clients with its own HTTP providers, which gives you generation, structured output, embeddings, rerank and the v1 protocol, but not vendor-specific endpoints such as batches or files.
- **Official vendor SDKs** (`openai-go`, `anthropic-sdk-go`, `genai`) cover each vendor's whole API with a separate interface per vendor. Use them when you need endpoints this library does not wrap.

## Status

Pre-1.0 and unreleased: there are no git tags, the API can still change, and the repository is private. It has a single maintainer. Known gaps: retries do not yet honour a long `Retry-After` or retry plain connection resets, successful non-streaming response bodies have no size cap, and JSON repair can mangle output that contains a Markdown code fence inside a string value. CI runs formatting, `go vet` on six OS and architecture targets, race-enabled tests, the aimock suite and the UI-stream validator. Badges for releases and pkg.go.dev are left out until the module is public and tagged.

## Documentation

| Topic | Link |
|---|---|
| Providers, capabilities, AI SDK name mapping | [docs/providers.md](docs/providers.md) |
| Design specification (V4 interfaces) | [docs/design.md](docs/design.md) |
| Repository structure | [docs/structure.md](docs/structure.md) |
| Implementation report | [docs/report.md](docs/report.md) |
| Contributing and release process | [CONTRIBUTING.md](CONTRIBUTING.md) |

## Contributing

Use [Conventional Commits](https://www.conventionalcommits.org/) and keep the two invariants: no third-party modules and no `os.Getenv` in library code. Before sending a change, run `make check`; use `make test-race` and `make test-aimock` for streaming or provider changes. Details are in [CONTRIBUTING.md](CONTRIBUTING.md).

## Acknowledgements

The public API and the UI Message Stream v1 protocol follow the [Vercel AI SDK](https://ai-sdk.dev/) for interoperability (protocol and API compatibility only; aisdk-go is an independent Go implementation).

## License

Dual-licensed under the [MIT License](LICENSE-MIT) or the [Apache License, Version 2.0](LICENSE-APACHE), at your option.
