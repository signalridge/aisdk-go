<div align="center">

<h1>aisdk-go</h1>

<p><strong>Pure-Go, zero-dependency multi-provider AI SDK with V4 model interfaces and UI Message Stream v1 protocol</strong></p>

<p>
  <a href="https://github.com/signalridge/aisdk-go/actions/workflows/ci.yml"><img alt="CI" src="https://img.shields.io/github/actions/workflow/status/signalridge/aisdk-go/ci.yml?branch=main&style=for-the-badge&logo=github&label=CI"></a>&nbsp;
  <a href="https://github.com/signalridge/aisdk-go/releases"><img alt="Release" src="https://img.shields.io/github/v/release/signalridge/aisdk-go?style=for-the-badge&logo=github"></a>&nbsp;
  <a href="https://pkg.go.dev/github.com/signalridge/aisdk-go"><img alt="Go Reference" src="https://img.shields.io/badge/Go-Reference-00ADD8?style=for-the-badge&logo=go&logoColor=white"></a>&nbsp;
  <a href="LICENSE-MIT"><img alt="License" src="https://img.shields.io/badge/License-MIT%20OR%20Apache--2.0-blue?style=for-the-badge"></a>
</p>

[Go Reference](https://pkg.go.dev/github.com/signalridge/aisdk-go) ·
[Quick start](#quick-start) ·
[Architecture](docs/structure.md) ·
[Design spec](docs/design.md) ·
[Release notes](CHANGELOG.md)

**English** · [简体中文](README.zh.md) · [日本語](README.ja.md)

</div>

# aisdk-go

`aisdk-go` is a pure-Go (`CGO_ENABLED=0`), zero-dependency SDK for building AI-powered backends and desktop applications across OpenAI, Anthropic, Google Gemini, Ollama, OpenAI-compatible clouds/local servers, and dedicated embedding/reranking providers. Built around unified V4 model interfaces (`LanguageModel`, `EmbeddingModel`, `RerankingModel`), it combines Go 1.26 `iter.Seq2` streaming, generic `GenerateObject[T]` / `StreamObject[T]` structured outputs, typed multi-step tool execution, and wire-exact `x-vercel-ai-ui-message-stream: v1` SSE endpoints—while enforcing strict explicit configuration with zero `os.Getenv` reads and zero third-party dependencies.

## Why use aisdk-go?

- **100% Go standard library (`CGO_ENABLED=0`):** zero external runtime or test dependencies; importing `provider/openai` or `provider/anthropic` pulls in no vendor SDK dependency trees.
- **Explicit configuration, zero hidden globals:** library code never calls `os.Getenv` (statically enforced in CI), never mutates `http.DefaultClient`, refuses cross-origin redirects by default (`WithAllowCrossOriginRedirects` to opt in), and exposes `WithHTTPClient` + `WithRequestHook` on every provider for SSRF and local-only egress control.
- **Idiomatic Go 1.26 `iter.Seq2` streaming:** `StreamText` and `StreamObject[T]` yield events over standard `for ... range` iterators; early `break` or context cancellation closes the underlying HTTP body immediately without leaked goroutines.
- **Resilient generic structured outputs:** `GenerateObject[T]` and `StreamObject[T]` automatically negotiate native JSON Schema, tool-call fallback, or prompt JSON with built-in markdown-fence stripping and syntactic JSON repair (truncated outputs are rejected rather than completed).
- **Compatible with the Vercel AI SDK UI Message Stream v1 protocol:** `UIMessage`, `ConvertToModelMessages`, and `PipeUIMessageStreamToResponse` speak the `x-vercel-ai-ui-message-stream: v1` SSE protocol directly from `net/http`.
- **Unified providers, embeddings, and rerankers:** 9 decoupled provider packages covering OpenAI (Chat + Responses + Embeddings), Anthropic, Gemini, Ollama, 10 OpenAI-compatible presets, Cohere, Jina, Voyage AI, and generic `/v1/rerank` servers.

## Installation

```bash
go get github.com/signalridge/aisdk-go@latest
```

> [!NOTE]
> Until `github.com/signalridge/aisdk-go` is published as a public repository, configure Go to bypass the public module proxy and checksum database for `signalridge` modules and authenticate via Git SSH or HTTPS:
>
> ```bash
> export GOPRIVATE=github.com/signalridge/*
> go get github.com/signalridge/aisdk-go@latest
> ```

## Quick start

Pass credentials explicitly to a provider and call `GenerateText`:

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

Runnable standalone programs (including an offline demo mode requiring no API key) are available in [`examples/quickstart`](examples/quickstart/main.go) and [`examples/uistream-server`](examples/uistream-server/main.go).

## Key concepts

### Explicit credentials and pre-egress `RequestHook`

`aisdk-go` never reads `OPENAI_API_KEY`, `HTTP_PROXY`, or other environment variables behind your back—the default private `*http.Client` sets `Transport.Proxy = nil`. Callers who want proxy support inject their own `*http.Client` via `WithHTTPClient`. Cross-origin HTTP redirects are refused by default (preventing credential or prompt-body forwarding); providers can opt in with `WithAllowCrossOriginRedirects(true)`, which still strips sensitive auth headers stickily across all subsequent hops. Your `main` package or configuration layer injects credentials via `WithAPIKey` or dynamic `WithTokenSource`, and can inspect or veto every outbound `*http.Request`—including once per HTTP redirect hop—via `WithRequestHook` (for example, restricting requests to `localhost` in an offline-only mode).

### Leak-free `iter.Seq2` streaming

`StreamText` returns a `*StreamTextResult` exposing `TextStream()` (`iter.Seq2[string, error]`) and `Parts()` (`iter.Seq2[aisdk.StreamPart, error]`). Breaking out of the loop or cancelling `ctx` closes the HTTP stream immediately:

```go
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
```

### Generic structured outputs (`GenerateObject[T]`) and `Registry`

Derive strict JSON Schemas directly from Go struct tags (`json` and `jsonschema`) and resolve models dynamically by `"provider:model"` ID:

```go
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
```

> [!NOTE]
> `GenerateObject[T]` validates the response against the JSON Schema and rejects truncated `finish=length` responses with `*aisdk.NoObjectGeneratedError`. When calling reasoning models (whose internal thinking tokens consume the output token budget), supply a sufficiently large `WithObjectMaxOutputTokens` budget (for example, `4096` or higher).

### Typed multi-step tool execution (`NewTool[In, Out]`)

Define strongly typed Go functions as model tools and let `GenerateText` or `StreamText` execute multi-step tool loops bounded by `WithMaxSteps` or custom `StopCondition` predicates (`IsStepCount` / `StepCountIs`, `HasToolCall`):

```go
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
```

### Serving UI Message Stream v1 (`useChat`) from `net/http`

Decode browser `UIMessage` histories, convert them to `aisdk.Message` slices, and pipe a conformant `x-vercel-ai-ui-message-stream: v1` SSE response directly to `http.ResponseWriter`:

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

## Supported features

### Vercel AI SDK mapping

| Vercel AI SDK (TypeScript) | `aisdk-go` equivalent | Notes |
| --- | --- | --- |
| `generateText` | `aisdk.GenerateText(ctx, model, opts...)` | Single-shot & multi-step tool loops, retries, `Steps`, aggregated `TotalUsage`. |
| `streamText` | `aisdk.StreamText(ctx, model, opts...)` | `TextStream()` & `Parts()` (`iter.Seq2`), multi-step tools, `Result()` final result. |
| `generateObject` / `Output.object()` | `aisdk.GenerateObject[T](ctx, model, opts...)` | `OutputModeAuto`: `NativeSchema` → `ToolCall` → `PromptJSON` + JSON repair. |
| `streamObject` | `aisdk.StreamObject[T](ctx, model, opts...)` | Incremental `Partials()` (`iter.Seq2[*T, error]`) + final validated `Object()`. |
| `embed` / `embedMany` | `aisdk.Embed` / `aisdk.EmbedMany` | Respects `MaxEmbeddingsPerCall()` & bounded `WithMaxParallelCalls`. |
| `rerank` | `aisdk.Rerank` / `aisdk.RerankStrings` | Cross-vendor document & string reranking with validated result indices. |
| `tool({ inputSchema, execute })` | `aisdk.NewTool[In, Out](name, desc, fn)` | Automatic struct-tag JSON Schema reflection & typed JSON unmarshaling. |
| `LanguageModelV4` / `EmbeddingModelV4` / `RerankingModelV4` | `spec.LanguageModel` / `spec.EmbeddingModel` / `spec.RerankingModel` | Unified V4 provider interfaces (`SpecVersionV4 = "v4"`), re-exported on root `aisdk`. |
| `stopWhen` / `isStepCount` (`stepCountIs`) / `hasToolCall` | `aisdk.WithStopWhen` / `IsStepCount` (`StepCountIs`) / `HasToolCall` | Composable multi-step loop termination alongside `WithPrepareStep`. |
| `wrapLanguageModel` | `aisdk.WrapLanguageModel(model, mw...)` | Includes `DefaultSettingsMiddleware`, `ExtractReasoningMiddleware`, `SimulateStreamingMiddleware`, `ObserveMiddleware`. |
| `createProviderRegistry` | `aisdk.NewRegistry(opts...)` | Thread-safe `"provider:model"` lookup (supports multi-colon Ollama tags) & aliases. |
| `UIMessage` / `convertToModelMessages` | `aisdk.UIMessage` / `aisdk.ConvertToModelMessages` | Preserves text, reasoning signatures, tool calls/outputs, and files across turns. |
| `pipeUIMessageStreamToResponse` | `stream.PipeUIMessageStreamToResponse(w, opts...)` | Also `ToUIMessageStreamHandler`, `PipeTextStreamToResponse`, `NewUIMessageStreamWriter`. |
| `generateImage` / `generateSpeech` / `transcribe` | `aisdk.GenerateImage` / `GenerateSpeech` / `Transcribe` | Core orchestration & `spec` V4 interfaces ready; vendor media adapters planned. |

### Provider × capability matrix

| Provider package | Endpoints / presets | Text & Stream | Native JSON Schema | Tools | Vision | PDF | Reasoning | Embed | Rerank |
| --- | --- | :---: | :---: | :---: | :---: | :---: | :---: | :---: | :---: |
| `provider/openai` | Chat Completions (`/v1/chat/completions`), Responses (`/v1/responses`), `/v1/embeddings` | Yes | Yes | Yes | Yes | Yes | Yes | Yes | — |
| `provider/anthropic` | Messages (`/v1/messages`, thinking, prompt caching) | Yes | Yes | Yes | Yes | Yes | Yes | — | — |
| `provider/gemini` | `generateContent`, `streamGenerateContent`, `embedContent`, `batchEmbedContents` | Yes | Yes | Yes | Yes | Yes | Yes | Yes | — |
| `provider/ollama` | Native `/api/chat` (NDJSON), `/api/embed` | Yes | Yes | Yes | Yes | — | Yes | Yes | — |
| `provider/openaicompat` | `OpenRouter`, `OpenCodeGo`, `VLLM`, `LMStudio`, `LlamaCpp` | Yes | Yes | Yes | Yes | OpenRouter | Yes | Yes | — |
| `provider/openaicompat` | `DeepSeek`, `DashScope`, `Moonshot`, `Zhipu`, `SiliconFlow`, custom `New` | Yes | JSON Object / Fallback | Yes | Preset-dependent | — | Yes | Yes | — |
| `provider/cohere` | `/v2/rerank` | — | — | — | — | — | — | — | Yes |
| `provider/jina` | `/v1/rerank`, `/v1/embeddings` | — | — | — | — | — | — | Yes | Yes |
| `provider/voyage` | `/v1/rerank`, `/v1/embeddings` | — | — | — | — | — | — | Yes | Yes |
| `provider/rerankcompat` | Generic `/v1/rerank` (`SiliconFlow` BGE/Qwen3, TEI, vLLM) | — | — | — | — | — | — | — | Yes |

### OpenCode Go

OpenCode Go routes models either through its legacy translating gateway (`https://opencode.ai/zen/go/v1`, kept as the default on `openaicompat.OpenCodeGo()` for backward compatibility) or through native per-protocol endpoints under `https://opencode.ai/inference/go/<protocol>`. Every native inference endpoint requires the `x-opencode-session` header on generation requests (automatically attached when configuring `WithSessionHeader(openaicompat.OpenCodeGoSessionHeader)` or `openaicompat.OpenCodeGoInference()`):

| Protocol | Base URL | `aisdk-go` provider | Example models | Notes |
| --- | --- | --- | --- | --- |
| `chat-completions` | `https://opencode.ai/inference/go/openai/v1` | `openaicompat.OpenCodeGoInference(...)` | `glm-5.3`, `kimi-k3`, `deepseek-v4-pro`, `deepseek-v4.1-flash`, `minimax-m3.1-flash` | Automatically sends `x-opencode-session`. `minimax-m3.1-flash` does not enforce native `json_schema` (use `OpenCodeGoChatCapabilities` or `OutputModePromptJSON`). |
| `messages` | `https://opencode.ai/inference/go/anthropic/v1` | `provider/anthropic` + `WithSessionHeader("x-opencode-session")` | `claude-haiku-5-5`, `qwen3.8-flash`, `qwen3.8-max`, `qwen4-max`, `minimax-m3` | `claude-haiku-5-5` uses adaptive thinking (`Thinking{Type: "adaptive", Display: "summarized"}` + `Effort`) and preserves signed thinking blocks across multi-step tools; `minimax-m3` omits native `structured_output` (use `OutputModePromptJSON`). |
| `responses` | `https://opencode.ai/inference/go/openai/v1` | `provider/openai` (`.Responses`) + `WithSessionHeader("x-opencode-session")` | `gpt-5.6-luna`, `gpt-6-luna`, `grok-4.7` | Supports generate, stream, multi-step tools, and native `json_schema`. |
| `generate-content` | `https://opencode.ai/inference/go/google/v1beta` | `provider/gemini` + `WithSessionHeader("x-opencode-session")` | `gemini-4-argon` | Accepts the Go key via `x-goog-api-key`; preserves `thoughtSignature` across multi-step tool calls. |
| Legacy gateway | `https://opencode.ai/zen/go/v1` | `openaicompat.OpenCodeGo(...)` | All chat models (translated) | Kept as the default base URL on `openaicompat.OpenCodeGo()` to avoid breaking existing callers. |

Use `openaicompat.LookupOpenCodeGoModel` to select the native protocol and per-model capabilities from the built-in catalog snapshot:

```go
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
```

### UI Message Stream v1 protocol

`aisdk-go` is compatible with the Vercel AI SDK UI Message Stream v1 server protocol (`x-vercel-ai-ui-message-stream: v1`), validated by [`testdata/conformance/verify_uistream.mjs`](testdata/conformance/verify_uistream.mjs):

- **Response headers:** `Content-Type: text/event-stream`, `Cache-Control: no-cache`, `Connection: keep-alive`, `x-vercel-ai-ui-message-stream: v1`, `x-accel-buffering: no`.
- **Streamed chunk types:** `start`, `start-step`, `text-start` / `text-delta` / `text-end`, `reasoning-start` / `reasoning-delta` / `reasoning-end`, `tool-input-start` / `tool-input-delta` / `tool-input-available` / `tool-input-error`, `tool-output-available` / `tool-output-error`, `source-url` / `source-document`, `file`, `data-*`, `message-metadata`, `finish-step`, `finish`, `abort`, `error`, and terminal `data: [DONE]`.
- **Safe error masking:** internal provider/transport errors are masked to `DefaultUIStreamErrorMessage` (`"An error occurred."`) unless customized via `WithUIOnError`, preventing accidental leakage of upstream error bodies to browser clients.

## Testing your app

Because every high-level function accepts a `spec.LanguageModel`, `spec.EmbeddingModel`, or `spec.RerankingModel` interface, you can unit-test your application logic without API keys or an HTTP server using the zero-dependency [`aisdktest`](aisdktest) package (1:1 with Vercel AI SDK's `ai/test`):

- **`aisdktest.MockLanguageModel`:** V4 mock model with scripted per-call `DoGenerate` / `DoStream` results (or custom callbacks) and concurrency-safe `DoGenerateCalls()` / `DoStreamCalls()` inspection.
- **`aisdktest.MockEmbeddingModel` & `aisdktest.MockRerankingModel`:** scripted embeddings and rankings with captured call options.
- **`aisdktest.SimulateStream` & `aisdktest.SimulateSeq`:** pull-based delayed streams (`WithInitialDelay`, `WithChunkDelay`) with zero goroutine leaks and immediate cancellation on `Close` or context cancel.
- **`aisdktest.MockID` & `aisdktest.MockValues`:** deterministic ID and value generators for reproducible assertions.

```go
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
```

See the complete downstream unit-test example in [`examples/testing-app/assistant_test.go`](examples/testing-app/assistant_test.go).

For wire-level provider conformance testing against realistic provider protocols, chaos (429 with `Retry-After`, 500, malformed JSON, mid-stream disconnects), model misbehavior, request journaling, and raw SSE passthrough without adding any Go dependency, `aisdk-go` also includes an opt-in [`aimock`](https://github.com/CopilotKit/aimock) conformance suite (`//go:build aimock`, run via `make test-aimock`).

## Comparison and positioning

| Approach | Dependencies | Env / HTTP policy | Positioning & trade-offs |
| --- | --- | --- | --- |
| **`aisdk-go`** | **0** (stdlib only) | Zero `os.Getenv`; private `*http.Client` + `RequestHook` | Unified V4 model/stream/UI-stream interfaces, generic `GenerateObject[T]`, embeddings + 4 reranker packages, strict explicit DI. Vendor image/speech/transcription adapters not yet implemented. |
| **Official vendor SDKs** (`openai-go`, `anthropic-sdk-go`, `genai`) | Multi-module trees | Reads env vars by default | Complete vendor-specific endpoint coverage (batches, fine-tuning, files), but separate incompatible APIs per vendor and no `useChat` UI stream protocol. |
| **Multi-provider / agent frameworks** | Larger dependency graphs | Ambient env or framework-managed | Batteries-included chains, vector stores, and telemetry; heavier footprint than a focused, zero-dependency model/stream SDK. |

## Verification and runtime footprint

Because LLM generation latency is dominated by upstream model inference and network RTT rather than local CPU, `aisdk-go` optimizes for **zero dependency bloat, bounded memory, and deterministic stream lifecycle** rather than synthetic token-per-second microbenchmarks (verified in [`docs/report.md`](docs/report.md)):

- **External dependencies:** `0` runtime and `0` test dependencies (`go.mod` contains only module + `go 1.26`).
- **Stream cancellation & goroutines:** early `break` on `StreamText` / `StreamObject` closes the underlying HTTP response body immediately (`bodyClosed == 1`) with `0` leaked goroutines under `go test -race`.
- **Large SSE / NDJSON frames & typed stream errors:** `bufio.Reader`-based line framing handles `>100 KiB` tool-call and base64 chunks (default `8 MiB` cap, configurable per provider or per call via `WithMaxStreamLineBytes` / `WithObjectMaxStreamLineBytes`) without `bufio.Scanner`'s 64 KiB token limit, and surfaces oversized, malformed, non-streaming, or silently truncated responses as `ErrInvalidResponse` (`*InvalidResponseError`).
- **Typed sentinel errors:** classify failures portably with `errors.Is` / `errors.As` across `ErrAPI`, `ErrRateLimit`, `ErrAuth`, `ErrContextLength`, `ErrContentFilter`, `ErrInvalidRequest`, `ErrMissingSession`, `ErrModelNotFound`, `ErrOverloaded`, `ErrNoObjectGenerated`, `ErrSchemaValidation`, `ErrUnsupportedFeature`, and `ErrInvalidResponse`.
- **Test & cassette coverage:** `80.3%–100.0%` statement coverage across all 18 `spec/`, `internal/*`, and `provider/*` packages using 24 redacted VCR cassettes, cross-platform `CGO_ENABLED=0 go vet` (`darwin`, `linux`, `windows` × `amd64`, `arm64`), and AST compliance checks.

## Documentation

- [Go package reference (`pkg.go.dev`)](https://pkg.go.dev/github.com/signalridge/aisdk-go)
- [Repository structure & Go ecosystem audit](docs/structure.md)
- [Architecture & V4 design specification](docs/design.md)
- [Implementation & coverage report](docs/report.md)
- [Quickstart CLI example](examples/quickstart/main.go) · [`useChat` UI Message Stream server example](examples/uistream-server/main.go) · [`aisdktest` app testing example](examples/testing-app/assistant_test.go)
- [Contributing guide](CONTRIBUTING.md) · [Changelog](CHANGELOG.md)

## Versioning and stability

`aisdk-go` follows [Semantic Versioning](https://semver.org/) and Go module compatibility conventions:

- **Pre-1.0 (`v0.x`):** the module is currently in `v0.x` while provider options and V4 interfaces settle under production integration. Pull request CI runs [`gorelease`](https://pkg.go.dev/golang.org/x/exp/cmd/gorelease) against the latest release tag (advisory warnings during `v0.x`; blocking check from `v1.0.0` onward).
- **Major versions (`v2+`):** any breaking public API change after `v1.0.0` will increment the module path suffix (`github.com/signalridge/aisdk-go/v2`).
- **Immutable tags & `retract` policy:** published `v*` tags are never deleted or moved. Defective releases are withdrawn by publishing a subsequent patch release adding a `retract` directive in [`go.mod`](go.mod).

## Contributing

Contributions are welcome. Use [Conventional Commits](https://www.conventionalcommits.org/) (`feat:`, `fix:`, `perf:`, `refactor:`, `docs:`, `test:`, etc.) for commit messages and pull request titles, preserve the zero-dependency and no-`os.Getenv` invariants, and run the verification suite before submitting:

```bash
make check           # gofmt, CGO_ENABLED=0 go vet, CGO_ENABLED=0 go test
make test-race       # go test -race -cover ./...
make test-aimock     # cross-provider aimock conformance suite (-tags=aimock)
make check-cassettes # verify cassettes & fixtures contain no keys, cookies, or trace IDs
make vet-cross       # CGO_ENABLED=0 go vet across darwin/linux/windows x amd64/arm64
```

See [`CONTRIBUTING.md`](CONTRIBUTING.md) for full workflow and release-automation details.

## Acknowledgements

The public API design and UI Message Stream v1 protocol follow the [Vercel AI SDK](https://ai-sdk.dev/) for interoperability (protocol and API compatibility only; `aisdk-go` is an independent Go implementation).

## License

`aisdk-go` is dual-licensed under the [MIT License](LICENSE-MIT) or the [Apache License, Version 2.0](LICENSE-APACHE), at your option (`MIT OR Apache-2.0`).

## Repository status

Active `v0.x` development (`go 1.26`, `CGO_ENABLED=0`, zero external dependencies). CI verifies formatting, `go vet` across 6 OS/arch targets, `-race` unit/replay/compliance tests on Go `1.26.x` and `1.27.x` with `bun` UI-stream conformance validation, and `gorelease` API compatibility on every change.
