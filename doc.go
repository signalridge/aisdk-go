// Package aisdk provides a pure-Go (CGO_ENABLED=0), zero-dependency SDK for
// building AI applications across multiple language, embedding, and reranking
// providers, implementing a unified V4 specification and UI Message Stream v1
// server protocol.
//
// # Core Entry Points
//
//   - Text generation & tool loops: [GenerateText] and [StreamText] (returning
//     Go 1.26 [iter.Seq2] streams via [StreamTextResult.TextStream] and
//     [StreamTextResult.Parts], with final aggregation via [StreamTextResult.Result]
//     and typed tools via [NewTool]).
//   - Structured JSON outputs: [GenerateObject] and [StreamObject] (progressive
//     snapshots via [StreamObjectResult.Partials] and final result via
//     [StreamObjectResult.Object]) with capability-aware strategy selection
//     ([OutputModeAuto]: native JSON Schema, tool-call fallback, or prompt JSON
//     with syntactic repair).
//   - Embeddings & reranking: [Embed], [EmbedMany] (automatic batching and
//     bounded concurrency), [Rerank], and [RerankStrings].
//   - Composition & routing: [WrapLanguageModel] middlewares
//     ([DefaultSettingsMiddleware], [ExtractReasoningMiddleware],
//     [SimulateStreamingMiddleware], [ObserveMiddleware]), [NewRegistry]
//     ("provider:model" resolution and aliases), and offline [CalculateCost].
//   - Frontend chat streaming: [UIMessage], [ConvertToModelMessages],
//     [StreamTextResult.PipeUIMessageStreamToResponse], and
//     [StreamTextResult.ToUIMessageStreamHandler] for `x-vercel-ai-ui-message-stream: v1`
//     SSE chat streaming.
//
// # Explicit Configuration Invariants
//
//   - Zero environment reads: library packages never call `os.Getenv` and the
//     default HTTP transport sets `Proxy: nil` (never reading `HTTP_PROXY` /
//     `HTTPS_PROXY`). Supply credentials, base URLs, headers, and proxy settings
//     explicitly via provider options (`WithAPIKey`, `WithTokenSource`,
//     `WithBaseURL`, `WithHeaders`, or an injected `*http.Client` via `WithHTTPClient`).
//   - Explicit HTTP control: every provider accepts `WithHTTPClient` and
//     `WithRequestHook` ([RequestHook]) to enforce custom transports, proxies,
//     or pre-egress SSRF/local-only policies without mutating [net/http.DefaultClient].
//     Cross-origin redirects are refused by default unless opted in via provider
//     `WithAllowCrossOriginRedirects(true)` (which stickily strips sensitive auth
//     headers across subsequent hops), and `RequestHook` runs once per HTTP
//     redirect hop (for both default and caller-injected clients).
//   - Leak-free streaming & bounded frames: breaking out of a [StreamTextResult] or
//     [StreamObjectResult] range loop or cancelling `ctx` closes the underlying
//     HTTP response body immediately. SSE and NDJSON streams enforce a default
//     8 MiB line cap configurable via [WithMaxStreamLineBytes] (and provider
//     `WithMaxStreamLineBytes`) and report oversized, malformed, or silently
//     truncated streams as [ErrInvalidResponse] (`*InvalidResponseError`).
//
// # Package Layout
//
//   - `github.com/signalridge/aisdk-go` — root SDK functions, options, tools,
//     middlewares, registry, UI stream helpers, and re-exported core types.
//   - `github.com/signalridge/aisdk-go/provider/<vendor>` — decoupled stdlib-only
//     providers (`openai`, `anthropic`, `gemini`, `ollama`, `openaicompat`,
//     `cohere`, `jina`, `voyage`, `rerankcompat`).
//   - `github.com/signalridge/aisdk-go/spec` — low-level V4 provider interfaces
//     ([LanguageModel], [EmbeddingModel], [RerankingModel], [Provider]), sealed
//     [ContentPart] union, and typed errors for custom provider implementations.
//   - `github.com/signalridge/aisdk-go/aisdktest` — zero-dependency in-process
//     test kit (`MockLanguageModel`, `MockEmbeddingModel`, `MockRerankingModel`,
//     `SimulateStream`, `MockID`, `MockValues`) for deterministic unit tests.
package aisdk
