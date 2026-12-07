# `aisdk-go` Phase 2 Implementation & Verification Report

**Module:** `github.com/signalridge/aisdk-go`  
**Go Version:** `go 1.26` (CI matrix: `1.26.x`, `1.27.x`)  
**Spec Version:** V4 (`spec.SpecVersionV4 = "v4"`, aligned with `ai@7.1.1`) + UI Message Stream v1 (`x-vercel-ai-ui-message-stream: v1`)  
**External Dependencies:** `0` runtime dependencies, `0` test dependencies (100% Go standard library, `CGO_ENABLED=0`)

---

## 1. Summary of Delivered Scope

1. **Core Specification (`spec/`)**:
   - V4 interfaces: `LanguageModel`, `EmbeddingModel`, `RerankingModel`, plus Phase-3-ready `ImageModel`, `SpeechModel`, `TranscriptionModel`, and unified `Provider` (`SpecVersionV4 = "v4"`, finish reasons: `stop`, `length`, `content-filter`, `tool-calls`, `error`, `other`).
   - Sealed `ContentPart` union (`TextPart`, `ImagePart`, `FilePart` [PDF], `ReasoningPart` [signature + redacted], `ToolCallPart`, `ToolResultPart`, `SourcePart`) with camelCase JSON marshaling/unmarshaling.
   - Flat `StreamPart` with V4 `MarshalJSON()` and `StreamResult` (`iter.Seq2[spec.StreamPart, error]` + idempotent `Close()`).
   - Typed errors usable with `errors.Is`/`errors.As`: `*APIError`, `*RateLimitError` (with `RetryAfter`), `*AuthError`, `*MissingSessionError`, `*ContextLengthError`, `*ContentFilterError`, `*NoObjectGeneratedError`, `*SchemaValidationError`, `*UnsupportedFeatureError`, `*InvalidResponseError`.
2. **Core SDK (`aisdk`), `internal/schema/`, `internal/jsonrepair/`, and UI Stream**:
   - `GenerateText`, `StreamText` (multi-step tool loops, parallel tool execution, `PrepareStep`, `StopWhen`), `GenerateObject[T]`, `StreamObject[T]` (3-tier Auto/NativeSchema/ToolCall/PromptJSON + `jsonrepair` + `RepairText`), `Embed`, `EmbedMany` (batching + concurrency), `Rerank`, `RerankStrings`, `GenerateImage`, `GenerateSpeech`, `Transcribe`.
   - `RetryPolicy` (exponential backoff, jitter, `Retry-After` / `retry-after-ms` / reset headers, deadline short-circuit), `WrapLanguageModel` (`DefaultSettingsMiddleware`, `ExtractReasoningMiddleware` across split `<think>` chunks, `SimulateStreamingMiddleware`, `ObserveMiddleware`), thread-safe `Registry` (`"provider:model"` with multi-colon Ollama tags and aliases), and offline `CalculateCost`.
   - UI Message Stream v1 (`PipeUIMessageStreamToResponse`, `ToUIMessageStreamHandler`, `PipeTextStreamToResponse`, `UIMessageStreamWriter`) + `UIMessage` / `ConvertToModelMessages`.
3. **Internal Transports (`internal/`)**:
   - `internal/httpx`: private `*http.Client` factory (`Timeout: 0`, never mutates `http.DefaultClient`), default refusal of cross-origin redirects (`WithAllowCrossOriginRedirects(true)` opt-in with sticky credential stripping), once-per-hop `RequestHook` pre-egress veto, header redaction, non-blocking stream Content-Type check + first-line sniffing (`ClassifyStreamError`), `ResolveStreamLineLimit`, cross-provider error classifier (`ClassifyHTTPError` & `ClassifyErrorBody` for in-band errors), and `Retry-After` parser.
   - `internal/sse` & `internal/ndjson`: `bufio.Reader`-based scanners with first-line protocol sniffing and a configurable `8 MiB` line cap (`WithMaxStreamLineBytes`, no 64 KiB `bufio.Scanner` token limit).
   - `internal/openaiwire`: shared OpenAI Chat Completions & Embeddings wire codec.
   - `internal/uuidv7`: pure-Go RFC 9562 UUIDv7 generator for stable per-conversation session IDs (e.g. `x-opencode-session`).
   - `internal/vcr`: pure-Go record/replay `http.RoundTripper` with header/query redaction and chunk-split replay.
4. **Phase 2 Providers**:
   - `provider/openai`: Chat Completions (`/v1/chat/completions`), Responses API (`/v1/responses`), Embeddings (`/v1/embeddings`).
   - `provider/openaicompat`: configurable engine + 10 presets (`DeepSeek`, `DashScope`/`Qwen`, `Moonshot`/`Kimi`, `Zhipu`, `SiliconFlow`, `OpenRouter`, `OpenCodeGo`, `VLLM`, `LMStudio`, `LlamaCpp`) with explicit per-preset capability matrix (unknown presets default safely to `PromptJSON` + `jsonrepair`). Includes `//go:build live` OpenCode Go suite.
   - `provider/anthropic`: Messages API (`/v1/messages`) with extended thinking + signature/redacted round-tripping, prompt caching, PDF/image blocks, native `output_config.format` `json_schema` + `ToolCall` fallback.
   - `provider/gemini`: `generateContent`, `streamGenerateContent?alt=sse`, `embedContent`, `batchEmbedContents` with `SanitizeGemini`, `thinkingConfig`, `x-goog-api-key` header auth, grounding citations, and safety blocks -> `*spec.ContentFilterError`.
   - `provider/ollama`: native `/api/chat` NDJSON streaming, native `"format": <JSON Schema>` structured output, `think` + `keep_alive`, and `/api/embed` with `truncate` + `dimensions`.
   - Rerankers: `provider/cohere` (`/v2/rerank`), `provider/jina` (`/v1/rerank` + embeddings), `provider/voyage` (`/v1/rerank` `top_k`/`data` + embeddings), `provider/rerankcompat` (generic `/v1/rerank` + `SiliconFlow` preset for `BAAI/bge-reranker-v2-m3`).

---

## 2. Test Coverage & Verification Suites

Verified via `go test -count=1 -race -cover ./...`:

| Area / Package | Test Files & Cassettes | Covered Scenarios (Case Count) | Statement Coverage |
|---|---|---|---|
| `spec/` | `spec/spec_test.go` | V4 content/stream/usage/finish-reason/error shapes and typed errors (25+ cases) | **91.3%** |
| `internal/schema/` | `internal/schema/schema_test.go` | Struct reflection + OpenAI/Anthropic/Gemini schema sanitizers & cycle guard (14 cases) | **87.5%** |
| `internal/jsonrepair/` | `internal/jsonrepair/repair_test.go` | Partial/malformed JSON repair + streaming object fragments (28 cases) | **87.6%** |
| `internal/httpx/` | `internal/httpx/httpx_test.go` | Provider error bodies (`429`/`401`/`400`/`529`/`500`), `Retry-After` formats, `RequestHook` veto (16 cases) | **89.8%** |
| `internal/sse/` | `internal/sse/sse_test.go` | SSE framing, CRLF/LF, comments, >100 KiB lines, EOF & read errors (8 cases) | **97.4%** |
| `internal/ndjson/` | `internal/ndjson/ndjson_test.go` | Ollama NDJSON framing, blank lines, >90 KiB lines (4 cases) | **90.0%** |
| `internal/uuidv7/` | `internal/uuidv7/uuidv7_test.go` | RFC 9562 UUIDv7 version/variant bits, monotonicity, format validation (4 cases) | **100.0%** |
| `internal/vcr/` | `internal/vcr/vcr_test.go` | Record/redact/replay, chunk splitting, body open/close tracking (4 cases) | **86.5%** |
| `internal/openaiwire/` | `internal/openaiwire/openaiwire_test.go` | OpenAI wire codec, DeepSeek multi-turn `reasoning_content`, refusal & SSE in-band errors, tool delta assembly (15 cases) | **80.5%** |
| `provider/openai` | `provider/openai/openai_test.go`, `testdata/cassettes/openai/*.json` (5 cassettes) | OpenAI Chat + Responses + Embeddings, multi-turn & in-band errors, early-break body close & goroutine check (16 cases) | **80.3%** |
| `provider/openaicompat` | `provider/openaicompat/openaicompat_test.go`, `opencodego_replay_test.go`, `opencodego_live_test.go`, `testdata/cassettes/openaicompat/*.json` (7 cassettes) | OpenAI-compatible presets + all 10 preset URL/capability tests + DeepSeek multi-turn `reasoning_content` + OpenRouter/OpenCode Go offline replay & 6 `//go:build live` tests (30+ cases) | **98.6%** |
| `provider/anthropic` | `provider/anthropic/anthropic_test.go`, `testdata/cassettes/anthropic/*.json` (2 cassettes) | Anthropic multi-turn thinking/signature/redacted/PDF/caching/tool-use/SSE typed error fixtures (14 cases) | **80.7%** |
| `provider/gemini` | `provider/gemini/gemini_test.go`, `testdata/cassettes/gemini/*.json` (3 cassettes) | Gemini multi-turn `thoughtSignature` on `functionCall`/thinkingConfig/schema/safety block/grounding/embed+batchEmbed fixtures (15 cases) | **83.1%** |
| `provider/ollama` | `provider/ollama/ollama_test.go`, `testdata/cassettes/ollama/*.json` (3 cassettes) | Ollama native `/api/chat` NDJSON, multi-turn tool call, HTTP 200 in-band error, native `format` JSON schema, `think`/`keep_alive`, `/api/embed` `truncate`+`dimensions` (13 cases) | **85.0%** |
| `provider/cohere` | `provider/cohere/cohere_test.go`, `testdata/cassettes/cohere/rerank.json` | Cohere `/v2/rerank` + `relevant_spans` + `search_units` (7 cases) | **85.7%** |
| `provider/jina` | `provider/jina/jina_test.go`, `testdata/cassettes/jina/rerank_and_embed.json` | Jina `/v1/rerank` + `/v1/embeddings` (7 cases) | **84.6%** |
| `provider/voyage` | `provider/voyage/voyage_test.go`, `testdata/cassettes/voyage/rerank_and_embed.json` | Voyage `/v1/rerank` (`top_k`/`data[]`) + `/v1/embeddings` (7 cases) | **85.7%** |
| `provider/rerankcompat` | `provider/rerankcompat/rerankcompat_test.go`, `testdata/cassettes/rerankcompat/siliconflow_bge.json` | SiliconFlow `BAAI/bge-reranker-v2-m3` + generic `/v1/rerank` (`results[]` & `data[]`) (8 cases) | **93.1%** |
| Root `aisdk` (core + UI stream + compliance) | `aisdk_test.go`, `ui_stream_test.go`, `ui_message_test.go`, `compliance_test.go`, `testdata/conformance/verify_uistream.mjs` | Multi-step tools (`StopWhen` without `MaxSteps`, 1-step & mixed tool halting), retry (`Retry-After` fallback), middleware (leading & multi-block `<think>`), rerank/embed validation, registry, UI Message Stream v1 byte-identical SSE + `bun` schema validation, `ConvertToModelMessages` metadata/signature preservation, AST no-`os.Getenv` check, secret scanner, early-break body close & zero goroutine leak (45+ cases) | **71.7%** |

All 18 target packages (`spec/`, `internal/*`, and all 9 `provider/*` packages) exceed the `>= 80%` statement coverage goal (**80.3%–100.0%**).

---

## 3. Cross-Platform Verification & Hard-Rule Checks

- **`make fmt`**: clean (0 unformatted files).
- **`go test -count=1 -race -cover ./...`**: all **19** packages PASS with `-race` enabled.
- **Cross-platform `CGO_ENABLED=0 go vet ./...`** (`make vet-cross`):
  - `darwin/amd64`: PASS
  - `darwin/arm64`: PASS
  - `linux/amd64`: PASS
  - `linux/arm64`: PASS
  - `windows/amd64`: PASS
  - `windows/arm64`: PASS
- **Static Hard-Rule Compliance (`compliance_test.go`)**:
  - `TestHardRuleNoGetenvInLibraryCode`: PASS (0 calls to `os.Getenv` / `os.LookupEnv` / `os.Environ` outside `//go:build live`).
  - `TestNoSecretsInTestdata`: PASS (0 unredacted API key patterns in `testdata/`).
- **Live Test Compilation**: `go test -tags live -c -o /dev/null ./provider/openaicompat/...`: PASS.

---

## 4. OpenCode Go Live Verification & Recorded VCR Cassettes

All 6 live tests in `provider/openaicompat/opencodego_live_test.go` (`//go:build live`) passed against real OpenCode Go (`deepseek-v4.1-flash`), confirming:
- `User-Agent` and stable per-conversation UUIDv7 `x-opencode-session` headers across single and multi-step tool calls (and HTTP 400 missing-session classification to `*spec.MissingSessionError`).
- `response_format: json_schema` and `json_object` both accepted (`opencodego` preset configured with `NativeJSONSchema: true` + automatic HTTP 400 fallback to `OutputModePromptJSON`).
- Early `break` on reasoning-first streams closes HTTP response bodies immediately (`bodyClosed=1`, goroutines `3→3`).
- 4 redacted live VCR cassettes recorded and replayed offline in normal `go test ./...` (`provider/openaicompat/opencodego_replay_test.go`):
  - `testdata/cassettes/openaicompat/live_opencodego_generate.json`
  - `testdata/cassettes/openaicompat/live_opencodego_stream.json`
  - `testdata/cassettes/openaicompat/live_opencodego_object.json`
  - `testdata/cassettes/openaicompat/live_opencodego_tools.json`
