# `aisdk-go` Architecture & Design Specification

**Module:** `github.com/signalridge/aisdk-go`  
**Licence:** `MIT OR Apache-2.0` (`LICENSE-MIT` / `LICENSE-APACHE`)  
**Target:** Pure Go (`CGO_ENABLED=0`), Go 1.26+ (`go 1.26`), cross-platform (`darwin`, `linux`, `windows` × `amd64`, `arm64`)

---

## 1. Goals, Hard Rules & Dependency Policy

`aisdk-go` is a pure-Go multi-provider AI SDK implementing a unified V4 specification (`LanguageModel`, `EmbeddingModel`, `RerankingModel`, `ImageModel`, `SpeechModel`, `TranscriptionModel`), designed as a clean, zero-magic foundation library that Go applications can depend on directly.

### 1.1 Hard Rules (Non-Negotiable Invariants)
1. **No `os.Getenv` / `os.LookupEnv` / implicit credential chains** anywhere in library code. API keys, tokens, base URLs, and headers are supplied exclusively via explicit options (`WithAPIKey`, `WithTokenSource`, `WithBaseURL`, `WithHeaders`). Only live integration tests behind `//go:build live` may read environment variables. `httpx.DefaultHTTPClient()` sets `Proxy: nil` on its private `http.Transport` so proxy environment variables are never read; callers who want proxy support inject a custom `*http.Client` via `WithHTTPClient`.
2. **Injected `*http.Client` & request-veto hook everywhere.** Every provider constructor accepts `WithHTTPClient(*http.Client)` and `WithRequestHook(func(ctx context.Context, req *http.Request) error)`. When `WithHTTPClient` is omitted, providers construct a private `*http.Client` with a private `http.Transport` (`Proxy: nil`, sane dial/TLS/idle timeouts, `Client.Timeout = 0` so long streams are controlled strictly by `context.Context`) without ever mutating `http.DefaultClient`. Cross-origin redirects are refused by default unless opted in via provider `WithAllowCrossOriginRedirects(true)` (`httpx.Config.AllowCrossOriginRedirects`), in which case sensitive auth headers are stripped stickily across all subsequent hops; `WithRequestHook` runs once on the initial request and once on every HTTP redirect hop, letting host applications validate resolved URLs/hosts (e.g., vetoing non-local destinations or SSRF targets) before any network I/O occurs.
3. **No telemetry or implicit network.** Zero OpenTelemetry imports, zero background goroutines, zero automatic model-discovery calls on initialization. Observability is strictly opt-in via middleware (`WrapLanguageModel`) and explicit hooks (`WithOnStepFinish`, `WithOnRetry`, `WithOnFinish`).
4. **Stdlib transport & JSON.** All HTTP, SSE, NDJSON, and JSON serialization use Go's standard library (`net/http`, `encoding/json`, `bufio`).
5. **Context cancellation everywhere.** Every network call, retry backoff timer, stream read, and tool invocation respects `ctx.Done()` promptly and guarantees clean `resp.Body.Close()` with zero goroutine leaks.

### 1.2 Minimal Dependency Policy
**Target: 0 external runtime dependencies and 0 external test dependencies** (100% Go standard library).

| Concern | Approach | Justification |
|---|---|---|
| HTTP / SSE / NDJSON | `net/http`, `bufio`, `io` | Full control over streaming cancellation, headers, and custom `RoundTripper` injection. |
| JSON wire encoding | `encoding/json` | Zero third-party overhead; `json.RawMessage` preserves exact provider payloads and user schemas. |
| JSON Schema generation | Pure-Go `internal/schema` package via `reflect` | ~300 LOC covers `json` and `jsonschema` struct tags cleanly; callers can also pass prebuilt `json.RawMessage` from any external library without forcing a dependency on all consumers. |
| JSON repair & partial streaming | Pure-Go `internal/jsonrepair` package | ~350 LOC deterministic state-machine parser for fences, trailing commas, unclosed containers, and partial streaming objects; auditable and zero-dep. |
| VCR record/replay tests | Pure-Go `internal/vcr` `http.RoundTripper` | JSON cassettes under `testdata/cassettes/` with strict secret redaction and streaming chunk replay; avoids pulling in YAML/VCR dependency trees. |
| Jittered backoff | `math/rand/v2` | Built into Go stdlib. |

If a future Phase 2 requirement ever justifies a third-party dependency, it must be pure Go (`CGO_ENABLED=0`), permissively licensed, and explicitly justified in `docs/report.md`.

---

## 2. Package Layout & Dependency DAG

`aisdk-go` uses a **single Go module** with **decoupled per-vendor subpackages**. Because every provider uses only stdlib `net/http` + `encoding/json`, importing `provider/openai` pulls in zero third-party SDKs, while callers still compile only the provider packages they import.

```
github.com/signalridge/aisdk-go
├── aisdk.go              # Package docs, re-exported aliases for common spec types/errors
├── generate_text.go      # GenerateText + multi-step tool execution loop
├── stream_text.go        # StreamText + StreamTextResult (iter.Seq2 + clean Close)
├── generate_object.go    # GenerateObject[T] (Auto / NativeSchema / ToolCall / PromptJSON + repair)
├── stream_object.go      # StreamObject[T] + StreamObjectResult[T] (incremental partial parsing)
├── embed.go              # Embed, EmbedMany (auto-batching + bounded concurrency)
├── rerank.go             # Rerank, RerankStrings
├── media.go              # GenerateImage, GenerateSpeech, Transcribe (Phase 3 provider impls; core wrappers ready now)
├── ui_message.go         # UIMessage, UIMessagePart, ConvertToModelMessages (UI Message Stream v1 interop)
├── ui_stream.go          # UI Message Stream v1 SSE encoder, PipeUIMessageStreamToResponse, ToUIMessageStreamHandler, PipeTextStreamToResponse
├── tool.go               # Tool, NewTool[In, Out], StopCondition, PrepareStep
├── options.go            # Functional CallOption / ObjectOption / EmbedOption / RerankOption
├── retry.go              # RetryPolicy, backoff/jitter, Retry-After handling, retry executor
├── middleware.go         # WrapLanguageModel, LanguageModelMiddleware, built-in middlewares
├── registry.go           # ProviderRegistry ("provider:model" resolution, aliases, middleware)
├── cost.go               # Optional ModelPricing & CostCalculator (pure data + math, no network)
│
├── spec/                 # Wire-agnostic provider specification (imports stdlib only)
│   ├── model.go          # LanguageModel, EmbeddingModel, RerankingModel, Provider, Capabilities
│   ├── call.go           # CallOptions, Message, Role, ContentPart union + constructors
│   ├── result.go         # GenerateResult, StreamResult, StreamPart, Usage, FinishReason, Warning
│   ├── tool.go           # ToolDefinition, ToolChoice, ResponseFormat
│   ├── embed.go          # EmbedOptions, EmbedResult, EmbedUsage
│   ├── rerank.go         # RerankOptions, RerankResult, RerankDocument, RankedResult, RerankUsage
│   ├── media.go          # ImageModel, SpeechModel, TranscriptionModel & request/result spec types (Phase 3 providers)
│   ├── options.go        # ProviderOptions, ProviderMetadata, RequestHook, TokenSource
│   └── errors.go         # Sentinel errors & typed error structs (errors.Is / errors.As)
│
├── provider/
│   ├── openai/           # OpenAI: Chat Completions, Responses API, Embeddings
│   ├── anthropic/        # Anthropic Messages API (thinking, caching, PDF/images, structured outputs)
│   ├── gemini/           # Google Gemini API (generateContent, streamGenerateContent, embed/batchEmbed)
│   ├── ollama/           # Ollama native (/api/chat NDJSON, /api/embed)
│   ├── openaicompat/     # OpenAI-compatible engine + 10 presets (DeepSeek, DashScope/Qwen, Moonshot/Kimi,
│   │                     #   Zhipu, SiliconFlow, OpenRouter, OpenCode Go, vLLM, LM Studio, llama.cpp)
│   ├── cohere/           # Cohere Rerank (/v2/rerank)
│   ├── jina/             # Jina Rerank (/v1/rerank) & Embeddings (/v1/embeddings)
│   ├── voyage/           # Voyage AI Rerank (/v1/rerank) & Embeddings (/v1/embeddings)
│   └── rerankcompat/     # Generic /v1/rerank (SiliconFlow bge-reranker/Qwen3-Reranker, TEI, vLLM)
│
├── internal/
│   ├── httpx/            # Default client factory, request builder, Retry-After parser, error classifier
│   ├── jsonrepair/       # Pure-Go JSON repair & streaming partial JSON parser (stdlib only)
│   ├── ndjson/           # Newline-delimited JSON stream reader (Ollama)
│   ├── openaiwire/       # Shared OpenAI Chat Completions & Embeddings wire codec (used by openai + openaicompat)
│   ├── schema/           # JSON Schema reflection generator & per-provider sanitizers (stdlib only)
│   ├── sse/              # Spec-compliant SSE stream reader (large lines, CRLF/LF, ctx cancel)
│   ├── uuidv7/           # Pure-Go RFC 9562 UUIDv7 generator
│   └── vcr/              # Test-only record/replay http.RoundTripper with secret redaction
│
├── docs/
│   ├── design.md         # This specification
│   ├── report.md         # Phase 2 implementation & verification report
│   └── structure.md      # Repository structure & Go ecosystem audit
├── testdata/cassettes/   # Redacted JSON VCR cassettes grouped by provider
├── Makefile              # check (gofmt, vet, test), vet-cross
├── README.md             # English, Chinese (README.zh.md), and Japanese (README.ja.md) documentation
└── .github/workflows/ci.yml
```

### Dependency DAG (Strictly Acyclic)
```
stdlib
  ▲
  ├── spec
  ├── internal/schema
  ├── internal/jsonrepair
  │
  ├── internal/httpx ────────► spec
  ├── internal/sse ──────────► stdlib
  ├── internal/ndjson ───────► stdlib
  ├── internal/openaiwire ───► spec, internal/{schema,httpx,sse,uuidv7}
  │
  ├── provider/* ────────────► spec, internal/{schema,httpx,sse,ndjson,openaiwire}
  │                             (NEVER imports root `aisdk`)
  │
  └── root `aisdk` ──────────► spec, internal/{schema,jsonrepair,httpx,uuidv7}
                                (NEVER imports `provider/*` except in tests)
```

Because `provider/*` never imports root `aisdk` and root `aisdk` never imports `provider/*`, consumers link only the providers they choose, and advanced callers can also program directly against `spec` + `provider/*`.

---

## 3. Core Specification Interfaces & Types (`spec` Package)

### 3.1 Model & Provider Interfaces

```go
package spec

const SpecVersionV4 = "v4"

// ModelCapabilities describes provider/model feature support used by core
// orchestration (e.g., choosing structured-output strategy and emitting warnings).
type ModelCapabilities struct {
    NativeJSONSchema bool // Supports grammar-constrained JSON Schema response format
    JSONObjectMode   bool // Supports generic JSON object mode
    ToolCalling      bool // Supports function/tool definitions
    ForcedToolChoice bool // Supports forcing a specific tool by name
    Vision           bool // Supports image inputs
    PDF              bool // Supports application/pdf file inputs
    Reasoning        bool // Supports native reasoning/thinking output
}

// LanguageModel defines the unified text and streaming generation interface (V4).
type LanguageModel interface {
    SpecVersion() string // returns SpecVersionV4 ("v4")
    Provider() string    // e.g. "openai.chat", "openai.responses", "anthropic", "gemini", "ollama"
    ModelID() string     // e.g. "gpt-4o", "claude-sonnet-4-5"
    Capabilities() ModelCapabilities

    DoGenerate(ctx context.Context, opts CallOptions) (*GenerateResult, error)
    DoStream(ctx context.Context, opts CallOptions) (*StreamResult, error)
}

// EmbeddingModel defines the unified vector embedding interface (V4).
type EmbeddingModel interface {
    SpecVersion() string
    Provider() string
    ModelID() string
    MaxEmbeddingsPerCall() int   // 0 means unlimited / provider-managed
    SupportsParallelCalls() bool // whether EmbedMany may dispatch batches concurrently

    DoEmbed(ctx context.Context, opts EmbedOptions) (*EmbedResult, error)
}

// RerankingModel defines the unified document reranking interface (V4).
type RerankingModel interface {
    SpecVersion() string
    Provider() string
    ModelID() string

    DoRerank(ctx context.Context, opts RerankOptions) (*RerankResult, error)
}

// ImageModel defines the unified image generation interface (V4, providers implemented in Phase 3).
type ImageModel interface {
    SpecVersion() string
    Provider() string
    ModelID() string
    MaxImagesPerCall() int

    DoGenerateImage(ctx context.Context, opts ImageOptions) (*ImageResult, error)
}

// SpeechModel defines the unified text-to-speech interface (V4, providers implemented in Phase 3).
type SpeechModel interface {
    SpecVersion() string
    Provider() string
    ModelID() string

    DoGenerateSpeech(ctx context.Context, opts SpeechOptions) (*SpeechResult, error)
}

// TranscriptionModel defines the unified speech-to-text interface (V4, providers implemented in Phase 3).
type TranscriptionModel interface {
    SpecVersion() string
    Provider() string
    ModelID() string

    DoTranscribe(ctx context.Context, opts TranscriptionOptions) (*TranscriptionResult, error)
}

// Provider is implemented by every vendor provider client for Registry registration.
// Unsupported modalities return an *UnsupportedFeatureError wrapping ErrUnsupportedFeature.
type Provider interface {
    ProviderID() string
    LanguageModel(modelID string) (LanguageModel, error)
    EmbeddingModel(modelID string) (EmbeddingModel, error)
    RerankingModel(modelID string) (RerankingModel, error)
    ImageModel(modelID string) (ImageModel, error)
    SpeechModel(modelID string) (SpeechModel, error)
    TranscriptionModel(modelID string) (TranscriptionModel, error)
}
```

### 3.2 Messages & Multimodal Content Parts

For message trees and `GenerateResult.Content`, `ContentPart` is a **sealed Go interface** with concrete struct variants so each variant carries only valid fields and switches are clean and type-safe. A `ContentParts` slice implements `json.Marshaler`/`json.Unmarshaler` using a `"type"` discriminator field for seamless persistence.

```go
type Role string

const (
    RoleSystem    Role = "system"
    RoleUser      Role = "user"
    RoleAssistant Role = "assistant"
    RoleTool      Role = "tool"
)

type Message struct {
    Role             Role             `json:"role"`
    Content          ContentParts     `json:"content"`
    ProviderOptions  ProviderOptions  `json:"providerOptions,omitempty"`
}

type ContentPartType string

const (
    ContentTypeText       ContentPartType = "text"
    ContentTypeImage      ContentPartType = "image"
    ContentTypeFile       ContentPartType = "file"
    ContentTypeReasoning  ContentPartType = "reasoning"
    ContentTypeToolCall   ContentPartType = "tool-call"
    ContentTypeToolResult ContentPartType = "tool-result"
    ContentTypeSource     ContentPartType = "source"
)

type ContentPart interface {
    PartType() ContentPartType
    isContentPart()
}

type TextPart struct {
    Text             string           `json:"text"`
    ProviderMetadata ProviderMetadata `json:"providerMetadata,omitempty"`
    ProviderOptions  ProviderOptions  `json:"providerOptions,omitempty"`
}

// ImagePart supports raw bytes (encoded to base64 by providers) or a URL.
type ImagePart struct {
    Data            []byte          `json:"data,omitempty"`      // Raw image bytes
    URL             string          `json:"url,omitempty"`       // Remote http(s):// or data: URL
    MediaType       string          `json:"mediaType,omitempty"` // e.g. "image/png", "image/jpeg", "image/webp"
    Detail          string          `json:"detail,omitempty"`    // optional hint: "auto", "low", "high"
    ProviderOptions ProviderOptions `json:"providerOptions,omitempty"`
}

// FilePart supports PDFs ("application/pdf") and other binary/document inputs.
type FilePart struct {
    Data            []byte          `json:"data,omitempty"`      // Raw file bytes
    URL             string          `json:"url,omitempty"`       // Remote URL or provider file URI (e.g. Gemini File API)
    MediaType       string          `json:"mediaType"`           // Required MIME type, e.g. "application/pdf"
    Filename        string          `json:"filename,omitempty"`  // Optional filename (used by OpenAI file parts)
    ProviderOptions ProviderOptions `json:"providerOptions,omitempty"`
}

// ReasoningPart represents model chain-of-thought / extended thinking.
// Signature and RedactedData allow lossless round-tripping across multi-turn
// Anthropic thinking and Gemini thought-signature conversations.
type ReasoningPart struct {
    Text             string           `json:"text,omitempty"`
    Signature        string           `json:"signature,omitempty"`
    RedactedData     string           `json:"redactedData,omitempty"`
    ProviderMetadata ProviderMetadata `json:"providerMetadata,omitempty"`
}

type ToolCallPart struct {
    ToolCallID       string           `json:"toolCallId"`
    ToolName         string           `json:"toolName"`
    Input            json.RawMessage  `json:"input"` // JSON object arguments
    ProviderExecuted bool             `json:"providerExecuted,omitempty"`
    ProviderMetadata ProviderMetadata `json:"providerMetadata,omitempty"`
}

type ToolResultPart struct {
    ToolCallID      string          `json:"toolCallId"`
    ToolName        string          `json:"toolName"`
    Output          ToolResultOutput `json:"output"`
    IsError         bool            `json:"isError,omitempty"`
    ProviderOptions ProviderOptions `json:"providerOptions,omitempty"`
}

// ToolResultOutput supports plain text, JSON, or multimodal content parts.
type ToolResultOutput struct {
    Type  string          `json:"type"` // "text", "json", "error-text", "content"
    Text  string          `json:"text,omitempty"`
    JSON  json.RawMessage `json:"json,omitempty"`
    Parts ContentParts    `json:"parts,omitempty"`
}

// SourcePart represents grounded citations/URLs returned by providers (e.g. Gemini grounding, OpenAI web search).
type SourcePart struct {
    SourceType       string           `json:"sourceType"` // "url" or "document"
    ID               string           `json:"id,omitempty"`
    URL              string           `json:"url,omitempty"`
    Title            string           `json:"title,omitempty"`
    MediaType        string           `json:"mediaType,omitempty"`
    Filename         string           `json:"filename,omitempty"`
    ProviderMetadata ProviderMetadata `json:"providerMetadata,omitempty"`
}
```

Ergonomic helpers in `spec` (re-exported in root `aisdk`):
- `SystemMessage(text)`, `UserMessage(text)`, `UserParts(parts...)`, `AssistantMessage(text)`, `AssistantParts(parts...)`, `ToolMessage(results...)`
- `Text(s)`, `ImageURL(url, mediaType)`, `ImageBytes(data, mediaType)`, `FileBytes(data, mediaType, filename)`, `FileURL(url, mediaType, filename)`, `PDFBytes(data, filename)`, `PDFURL(url, filename)`

### 3.3 CallOptions, ToolDefinition & ResponseFormat

```go
type CallOptions struct {
    Prompt          []Message        // Full message list (system messages included as RoleSystem)
    MaxOutputTokens *int             // Pointer distinguishes unset vs explicit value
    Temperature     *float64
    TopP            *float64
    TopK            *int
    PresencePenalty *float64
    FrequencyPenalty *float64
    StopSequences   []string
    Seed            *int64

    Tools           []ToolDefinition
    ToolChoice      *ToolChoice
    ResponseFormat  *ResponseFormat

    Headers            map[string]string
    ProviderOptions    ProviderOptions
    IncludeRawChunks   bool
    MaxStreamLineBytes int // 0 uses 8 MiB default; configurable via WithMaxStreamLineBytes
}

type ToolDefinition struct {
    Type        string          `json:"type"` // "function" (default) or "provider-defined"
    Name        string          `json:"name"`
    Description string          `json:"description,omitempty"`
    InputSchema json.RawMessage `json:"inputSchema"` // JSON Schema object
    Strict      *bool           `json:"strict,omitempty"`
    // For provider-defined tools (e.g. OpenAI web_search, Anthropic computer/bash):
    ProviderToolID string         `json:"providerToolId,omitempty"`
    Args           map[string]any `json:"args,omitempty"`
}

type ToolChoiceType string

const (
    ToolChoiceAuto     ToolChoiceType = "auto"
    ToolChoiceNone     ToolChoiceType = "none"
    ToolChoiceRequired ToolChoiceType = "required"
    ToolChoiceTool     ToolChoiceType = "tool"
)

type ToolChoice struct {
    Type     ToolChoiceType `json:"type"`
    ToolName string         `json:"toolName,omitempty"` // required when Type == ToolChoiceTool
}

type ResponseFormatType string

const (
    ResponseFormatText ResponseFormatType = "text"
    ResponseFormatJSON ResponseFormatType = "json"
)

type ResponseFormat struct {
    Type        ResponseFormatType `json:"type"`
    Name        string             `json:"name,omitempty"`        // Schema name (required by OpenAI)
    Description string             `json:"description,omitempty"`
    Schema      json.RawMessage    `json:"schema,omitempty"`      // Nil => JSON object mode; non-nil => JSON Schema mode
    Strict      *bool              `json:"strict,omitempty"`
}
```

### 3.4 GenerateResult, Usage, FinishReason & Warnings

```go
type FinishReason string

const (
    FinishReasonStop          FinishReason = "stop"
    FinishReasonLength        FinishReason = "length"
    FinishReasonContentFilter FinishReason = "content-filter"
    FinishReasonToolCalls     FinishReason = "tool-calls"
    FinishReasonError         FinishReason = "error"
    FinishReasonOther         FinishReason = "other"
)

type Usage struct {
    InputTokens         int `json:"inputTokens"`
    OutputTokens        int `json:"outputTokens"`
    TotalTokens         int `json:"totalTokens"`
    ReasoningTokens     int `json:"reasoningTokens,omitempty"`
    CachedInputTokens   int `json:"cachedInputTokens,omitempty"`   // Unified cache read count
    CacheCreationTokens int `json:"cacheCreationTokens,omitempty"` // Anthropic cache_creation_input_tokens
    CacheReadTokens     int `json:"cacheReadTokens,omitempty"`     // Anthropic cache_read_input_tokens / OpenAI cached_tokens
}

// Add accumulates usage across multi-step tool loops.
func (u Usage) Add(other Usage) Usage

type Warning struct {
    Type    string `json:"type"` // "unsupported-setting", "unsupported-tool", "compatibility", "other"
    Setting string `json:"setting,omitempty"`
    Message string `json:"message"`
}

type RequestMetadata struct {
    Body json.RawMessage `json:"body,omitempty"` // Redacted/serialized wire request (when captured)
}

type ResponseMetadata struct {
    ID        string            `json:"id,omitempty"`
    Timestamp time.Time         `json:"timestamp,omitempty"`
    ModelID   string            `json:"modelId,omitempty"`
    Headers   http.Header       `json:"headers,omitempty"`
    Body      json.RawMessage   `json:"body,omitempty"`
}

type GenerateResult struct {
    Content          ContentParts     `json:"content"`
    FinishReason     FinishReason     `json:"finishReason"`
    RawFinishReason  string           `json:"rawFinishReason,omitempty"`
    Usage            Usage            `json:"usage"`
    Warnings         []Warning        `json:"warnings,omitempty"`
    Request          RequestMetadata  `json:"request,omitempty"`
    Response         ResponseMetadata `json:"response,omitempty"`
    ProviderMetadata ProviderMetadata `json:"providerMetadata,omitempty"`
}

// Convenience helpers on GenerateResult:
func (r *GenerateResult) Text() string
func (r *GenerateResult) Reasoning() string
func (r *GenerateResult) ToolCalls() []ToolCallPart
```

### 3.5 StreamPart Events & Streaming Lifecycle (`iter.Seq2` + Clean Close)

Unlike `ContentPart`, `StreamPart` is a **flat discriminated value struct** so high-frequency token deltas avoid per-token interface boxing allocations.

```go
type StreamPartType string

const (
    StreamPartStreamStart      StreamPartType = "stream-start"
    StreamPartResponseMetadata StreamPartType = "response-metadata"
    StreamPartTextStart        StreamPartType = "text-start"
    StreamPartTextDelta        StreamPartType = "text-delta"
    StreamPartTextEnd          StreamPartType = "text-end"
    StreamPartReasoningStart   StreamPartType = "reasoning-start"
    StreamPartReasoningDelta   StreamPartType = "reasoning-delta"
    StreamPartReasoningEnd     StreamPartType = "reasoning-end"
    StreamPartToolInputStart   StreamPartType = "tool-input-start"
    StreamPartToolInputDelta   StreamPartType = "tool-input-delta"
    StreamPartToolInputEnd     StreamPartType = "tool-input-end"
    StreamPartToolCall         StreamPartType = "tool-call"
    StreamPartToolResult       StreamPartType = "tool-result"
    StreamPartFile             StreamPartType = "file"
    StreamPartSource           StreamPartType = "source"
    StreamPartStepStart        StreamPartType = "step-start"   // Emitted by root multi-step StreamText
    StreamPartStepFinish       StreamPartType = "step-finish"  // Emitted by root multi-step StreamText
    StreamPartFinish           StreamPartType = "finish"
    StreamPartError            StreamPartType = "error"
    StreamPartRaw              StreamPartType = "raw"
)

type StreamPart struct {
    Type StreamPartType

    // Block correlation ID (text/reasoning/tool-input blocks)
    ID string

    // Delta text for text-delta, reasoning-delta, tool-input-delta
    Delta string

    // Reasoning signature / redacted payload (reasoning-delta / reasoning-end)
    Signature    string
    RedactedData string

    // Tool call fields (tool-input-start, tool-call)
    ToolCallID       string
    ToolName         string
    ToolInput        json.RawMessage
    ProviderExecuted bool

    // Tool result (tool-result, emitted by multi-step loop or provider-executed tools)
    ToolResult *ToolResultPart

    // File / Source parts
    File   *FilePart
    Source *SourcePart

    // Lifecycle & metadata
    Warnings         []Warning
    Response         *ResponseMetadata
    FinishReason     FinishReason
    RawFinishReason  string
    Usage            *Usage
    StepIndex        int
    Err              error
    RawValue         json.RawMessage
    ProviderMetadata ProviderMetadata
}

// StreamResult wraps a single-use iter.Seq2 stream with explicit Close semantics.
type StreamResult struct {
    Stream   iter.Seq2[StreamPart, error]
    Request  RequestMetadata
    Response ResponseMetadata // Status headers available immediately upon stream open
    closeFn  func() error     // Idempotent closer (closes resp.Body if Stream is never iterated)
}

func (s *StreamResult) Close() error
```

**Why `iter.Seq2[StreamPart, error]` + `Close()`?**
1. **Zero goroutine leaks**: The SSE/NDJSON reader runs synchronously inside the iterator closure with `defer s.Close()`. If the caller `break`s out of `for part, err := range res.Stream`, `yield` returns `false` and `resp.Body.Close()` executes immediately on the same goroutine.
2. **Context cancellation**: Before/during reads, a lightweight `context.AfterFunc(ctx, func() { _ = resp.Body.Close() })` unblocks any stalled `Read()` immediately when `ctx` is cancelled (and the `AfterFunc` stop handle is unregistered in `defer`).
3. **Never-iterated safety**: Calling `defer res.Close()` safely closes the underlying HTTP body even if the caller returns early before starting iteration.
4. **Error delivery**: Transport/parse errors during streaming are yielded as `(StreamPart{Type: StreamPartError, Err: err}, err)` and terminate the iterator cleanly.

### 3.6 Embedding & Reranking Spec Types

```go
type EmbedOptions struct {
    Values          []string
    Dimensions      *int              // Optional output dimensionality (OpenAI, Gemini, Voyage, Jina, Ollama)
    Truncate        *bool             // Optional input truncation control (Ollama /api/embed, Voyage)
    TaskType        string            // Optional task hint (Gemini taskType, Voyage/Jina input_type)
    Headers         map[string]string
    ProviderOptions ProviderOptions
}

type EmbedUsage struct {
    Tokens int `json:"tokens"`
}

type EmbedResult struct {
    Embeddings       [][]float64      `json:"embeddings"` // float64 preserves full JSON precision; helper Float32() provided
    Usage            EmbedUsage       `json:"usage"`
    Warnings         []Warning        `json:"warnings,omitempty"`
    Response         ResponseMetadata `json:"response,omitempty"`
    ProviderMetadata ProviderMetadata `json:"providerMetadata,omitempty"`
}

type RerankDocument struct {
    Text string          `json:"text,omitempty"`
    JSON json.RawMessage `json:"json,omitempty"` // Optional structured document (serialized for text-only rerankers)
}

type RerankOptions struct {
    Query           string
    Documents       []RerankDocument
    TopN            *int
    ReturnDocuments bool
    MaxChunksPerDoc *int
    Headers         map[string]string
    ProviderOptions ProviderOptions
}

type RankedResult struct {
    Index          int             `json:"index"`          // Original 0-based index in input Documents
    RelevanceScore float64         `json:"relevanceScore"` // Higher is more relevant; results sorted descending
    Document       *RerankDocument `json:"document,omitempty"`
    ProviderMetadata ProviderMetadata `json:"providerMetadata,omitempty"` // e.g. Cohere relevant_spans
}

type RerankUsage struct {
    TotalTokens int     `json:"totalTokens,omitempty"`
    SearchUnits float64 `json:"searchUnits,omitempty"` // Cohere billed_units.search_units
}

type RerankResult struct {
    Ranking          []RankedResult   `json:"ranking"`
    Usage            RerankUsage      `json:"usage"`
    Warnings         []Warning        `json:"warnings,omitempty"`
    Response         ResponseMetadata `json:"response,omitempty"`
    ProviderMetadata ProviderMetadata `json:"providerMetadata,omitempty"`
}
```

### 3.6b Later-Phase Media Spec Types (`spec/media.go`, Phase 3 Providers)

Defined in `spec` now so the API surface and `Registry` are comprehensive from day one; concrete providers (OpenAI first) land in Phase 3:

```go
type ImageOptions struct {
    Prompt          string
    N               int               // Number of images to generate (default 1)
    Size            string            // e.g. "1024x1024"
    AspectRatio     string            // e.g. "16:9"
    Seed            *int64
    Headers         map[string]string
    ProviderOptions ProviderOptions
}

type GeneratedImage struct {
    Data      []byte `json:"data"`
    MediaType string `json:"mediaType"` // e.g. "image/png"
}

type ImageResult struct {
    Images           []GeneratedImage `json:"images"`
    Warnings         []Warning        `json:"warnings,omitempty"`
    Response         ResponseMetadata `json:"response,omitempty"`
    ProviderMetadata ProviderMetadata `json:"providerMetadata,omitempty"`
}

type SpeechOptions struct {
    Text            string
    Voice           string
    OutputFormat    string            // e.g. "mp3", "wav", "opus"
    Instructions    string
    Speed           *float64
    Language        string
    Headers         map[string]string
    ProviderOptions ProviderOptions
}

type SpeechResult struct {
    Audio            []byte           `json:"audio"`
    MediaType        string           `json:"mediaType"`
    Warnings         []Warning        `json:"warnings,omitempty"`
    Response         ResponseMetadata `json:"response,omitempty"`
    ProviderMetadata ProviderMetadata `json:"providerMetadata,omitempty"`
}

type TranscriptionOptions struct {
    Audio           []byte
    MediaType       string            // e.g. "audio/mpeg", "audio/wav"
    Filename        string
    Language        string
    Prompt          string
    Headers         map[string]string
    ProviderOptions ProviderOptions
}

type TranscriptionSegment struct {
    Text             string  `json:"text"`
    StartSecond      float64 `json:"startSecond"`
    EndSecond        float64 `json:"endSecond"`
}

type TranscriptionResult struct {
    Text             string                 `json:"text"`
    Segments         []TranscriptionSegment `json:"segments,omitempty"`
    Language         string                 `json:"language,omitempty"`
    DurationSeconds  float64                `json:"durationSeconds,omitempty"`
    Warnings         []Warning              `json:"warnings,omitempty"`
    Response         ResponseMetadata       `json:"response,omitempty"`
    ProviderMetadata ProviderMetadata       `json:"providerMetadata,omitempty"`
}
```

### 3.7 ProviderOptions & ProviderMetadata

Namespaced `providerOptions` (input) and `providerMetadata` (output):

```go
// ProviderOptions carries provider-specific request settings keyed by provider namespace,
// e.g. ProviderOptions{"openai": {"reasoningEffort": "high"}, "anthropic": {"thinking": ...}}.
type ProviderOptions map[string]map[string]any

// ProviderMetadata carries provider-specific response data keyed by provider namespace,
// e.g. ProviderMetadata{"anthropic": {"cacheCreationInputTokens": 1200}}.
type ProviderMetadata map[string]map[string]any
```

To keep caller code type-safe without bloating `spec`:
- Each provider package exposes typed option structs and helper constructors, e.g.:
  - `openai.WithProviderOptions(openai.CallOptions{ReasoningEffort: "high", Store: ptr(false), PreviousResponseID: "..."})`
  - `anthropic.WithProviderOptions(anthropic.CallOptions{Thinking: &anthropic.Thinking{Type: "enabled", BudgetTokens: 4096}, CacheControl: ...})`
  - `gemini.WithProviderOptions(gemini.CallOptions{ThinkingBudget: ptr(2048), SafetySettings: ...})`
  - `ollama.WithProviderOptions(ollama.CallOptions{KeepAlive: "10m", Think: true, NumCtx: ptr(32768)})`
- Unknown keys for other providers are silently ignored when switching providers, enabling seamless fallback/multi-provider calls.

### 3.8 Typed Error Hierarchy (`errors.Is` & `errors.As`)

All errors support standard Go `errors.Is` (via sentinel errors) and `errors.As` (via concrete structs).

#### Sentinel Errors
```go
var (
    ErrAPI                = errors.New("aisdk: api error")
    ErrRateLimit          = errors.New("aisdk: rate limit exceeded")
    ErrAuth               = errors.New("aisdk: authentication failed")
    ErrContextLength      = errors.New("aisdk: context length exceeded")
    ErrContentFilter      = errors.New("aisdk: content filtered")
    ErrInvalidRequest     = errors.New("aisdk: invalid request")
    ErrMissingSession     = errors.New("aisdk: missing session header")
    ErrModelNotFound      = errors.New("aisdk: model not found")
    ErrOverloaded         = errors.New("aisdk: provider overloaded")
    ErrNoObjectGenerated  = errors.New("aisdk: no object generated")
    ErrSchemaValidation   = errors.New("aisdk: schema validation failed")
    ErrUnsupportedFeature = errors.New("aisdk: unsupported feature")
    ErrInvalidResponse    = errors.New("aisdk: invalid response")
)
```

#### Concrete Error Types
```go
// APIError is the base error for all non-2xx HTTP and wire-level provider failures.
type APIError struct {
    Provider   string
    ModelID    string
    StatusCode int
    Code       string      // Provider error code (e.g. "context_length_exceeded", "overloaded_error")
    Type       string      // Provider error type (e.g. "invalid_request_error", "rate_limit_error")
    Message    string
    RequestID  string
    Headers    http.Header // Redacted headers (safe to log)
    RawBody    string      // Truncated safely (e.g. up to 16 KiB)
    Retryable  bool
    Err        error       // Underlying sentinel (default ErrAPI)
}
// Unwrap() returns Err (and APIError.Is matches ErrAPI as well as Err).

// RateLimitError wraps *APIError with parsed retry timing.
type RateLimitError struct {
    *APIError
    RetryAfter   time.Duration // Parsed from Retry-After, retry-after-ms, or x-ratelimit-reset-*
    RetryAfterAt time.Time     // Populated when HTTP-date or reset timestamp is known
    Limit        int           // Optional rate limit ceiling
    Remaining    int           // Optional remaining quota
}
// Unwrap() -> *APIError; Is(target) matches ErrRateLimit, ErrAPI.

// AuthError indicates 401/403 authentication or permission failures (never retried).
type AuthError struct {
    *APIError
}
// Is(target) matches ErrAuth, ErrAPI.

// ContextLengthError indicates prompt + max tokens exceeded model context window (never retried).
type ContextLengthError struct {
    *APIError
    PromptTokens int // Best-effort extracted count (0 if unavailable)
    MaxTokens    int // Best-effort extracted limit (0 if unavailable)
}
// Is(target) matches ErrContextLength, ErrAPI.

// ContentFilterError indicates safety / moderation / refusal blocks (never retried).
type ContentFilterError struct {
    *APIError
    Category string // e.g. "HARM_CATEGORY_DANGEROUS_CONTENT", "content_filter"
    Reason   string
}
// Is(target) matches ErrContentFilter, ErrAPI.

// NoObjectGeneratedError is returned by GenerateObject / StreamObject when output
// cannot be parsed/repaired into target type T.
type NoObjectGeneratedError struct {
    Message      string
    RawText      string
    FinishReason FinishReason
    Usage        Usage
    Cause        error
}
// Unwrap() -> Cause; Is(target) matches ErrNoObjectGenerated.

type SchemaValidationError struct {
    Path    string
    Message string
    RawJSON string
    Cause   error
}
// Unwrap() -> Cause; Is(target) matches ErrSchemaValidation.

type UnsupportedFeatureError struct {
    Provider string
    ModelID  string
    Feature  string
    Message  string
}
// Is(target) matches ErrUnsupportedFeature.

type InvalidResponseError struct {
    Provider   string
    ModelID    string
    StatusCode int
    Message    string
    RawBody    string
    Headers    http.Header
    Cause      error
}
// Unwrap() -> Cause; Is(target) matches ErrInvalidResponse.
```

#### Cross-Provider Error Classification Matrix (`internal/httpx/errors.go`)

| Condition | OpenAI / OpenAI-Compat | Anthropic | Gemini | Ollama | Cohere / Jina / Voyage | Classified As | Retryable |
|---|---|---|---|---|---|---|---|
| Rate limit | HTTP `429`, `code: "rate_limit_exceeded"` | HTTP `429`, `type: "rate_limit_error"` | HTTP `429`, `status: "RESOURCE_EXHAUSTED"` | HTTP `429` | HTTP `429` | `*RateLimitError` (`ErrRateLimit`) | Yes |
| Auth / Perms | HTTP `401`, `403`, `code: "invalid_api_key"` | HTTP `401`, `403`, `type: "authentication_error"` / `"permission_error"` | HTTP `401`, `403`, `status: "UNAUTHENTICATED"` / `"PERMISSION_DENIED"` | HTTP `401`, `403` | HTTP `401`, `403` | `*AuthError` (`ErrAuth`) | No |
| Context length | `code: "context_length_exceeded"` / `"string_above_max_length"`, or message matching `maximum context length` / `context_length` / `too many tokens` | `type: "invalid_request_error"` with message matching `prompt is too long` / `maximum context` / `exceed context limit` | `status: "INVALID_ARGUMENT"` with `exceeds the maximum number of tokens` / `input token count` | HTTP `400` with `context length` / `too long` | HTTP `400`/`422` with `too many tokens` / `context length` | `*ContextLengthError` (`ErrContextLength`) | No |
| Content filter | `code: "content_filter"` / `"content_policy_violation"` | `type: "invalid_request_error"` safety block or `stop_reason: "refusal"` | `promptFeedback.blockReason` or `finishReason: "SAFETY"` / `"RECITATION"` / `"PROHIBITED_CONTENT"` | — | HTTP `400` moderation error | `*ContentFilterError` (`ErrContentFilter`) | No |
| Model not found | HTTP `404`, `code: "model_not_found"` | HTTP `404`, `type: "not_found_error"` | HTTP `404`, `status: "NOT_FOUND"` | HTTP `404` (`model ... not found`) | HTTP `404` | `*APIError` (`ErrModelNotFound`) | No |
| Overloaded / 5xx | HTTP `500`, `502`, `503`, `504` | HTTP `529` (`overloaded_error`), `500`, `502`, `503`, `504` | HTTP `500`, `503`, `504`, `status: "UNAVAILABLE"` | HTTP `500`, `502`, `503` | HTTP `500`, `502`, `503`, `504` | `*APIError` (`ErrOverloaded` for 529/503, else `ErrAPI`) | Yes |

---

## 4. High-Level Root API (`aisdk` Package)

Idiomatic Go API using functional options and Go generics:

```go
// Text generation & streaming (with optional multi-step tool loops)
func GenerateText(ctx context.Context, model spec.LanguageModel, opts ...CallOption) (*GenerateTextResult, error)
func StreamText(ctx context.Context, model spec.LanguageModel, opts ...CallOption) (*StreamTextResult, error)

// Typed structured object generation & streaming
func GenerateObject[T any](ctx context.Context, model spec.LanguageModel, opts ...ObjectOption) (*GenerateObjectResult[T], error)
func StreamObject[T any](ctx context.Context, model spec.LanguageModel, opts ...ObjectOption) (*StreamObjectResult[T], error)

// Embeddings
func Embed(ctx context.Context, model spec.EmbeddingModel, value string, opts ...EmbedOption) (*EmbedResult, error)
func EmbedMany(ctx context.Context, model spec.EmbeddingModel, values []string, opts ...EmbedOption) (*EmbedManyResult, error)

// Reranking
func Rerank(ctx context.Context, model spec.RerankingModel, query string, docs []spec.RerankDocument, opts ...RerankOption) (*RerankResult, error)
func RerankStrings(ctx context.Context, model spec.RerankingModel, query string, docs []string, opts ...RerankOption) (*RerankResult, error)

// Media modalities (spec + core wrappers ready in Phase 2; provider implementations in Phase 3)
func GenerateImage(ctx context.Context, model spec.ImageModel, prompt string, opts ...ImageOption) (*spec.ImageResult, error)
func GenerateSpeech(ctx context.Context, model spec.SpeechModel, text string, opts ...SpeechOption) (*spec.SpeechResult, error)
func Transcribe(ctx context.Context, model spec.TranscriptionModel, audio []byte, mediaType string, opts ...TranscriptionOption) (*spec.TranscriptionResult, error)
```

### 4.1 Multi-Step Tools & Agent Loop
```go
type Tool struct {
    Name        string
    Description string
    InputSchema json.RawMessage
    Strict      *bool
    Execute     func(ctx context.Context, input json.RawMessage) (spec.ToolResultOutput, error) // Optional; nil => caller handles tool calls manually
}

// Generic helper automatically derives InputSchema from In, unmarshals input,
// executes fn, and marshals Out to JSON ToolResultOutput.
func NewTool[In, Out any](
    name, description string,
    fn func(ctx context.Context, input In) (Out, error),
) Tool
```

Loop behavior in `GenerateText` and `StreamText`:
1. Defaults to **single step** (`MaxSteps = 1`) unless `WithMaxSteps(n)` or `WithStopWhen(cond)` is specified (preventing unexpected infinite loops).
2. At each step `i`:
   - If `PrepareStep` is provided, call `PrepareStep(ctx, StepContext{StepIndex, Steps, Messages, Model})` allowing dynamic mutation of model, system prompt, messages, tools, or `ToolChoice`.
   - Call `model.DoGenerate` (or `model.DoStream`) wrapped in the retry policy.
   - Emit `StreamPartStepFinish` (in streaming mode) and invoke `OnStepFinish(stepResult)`.
   - Stop if `FinishReason != FinishReasonToolCalls`, no executable tools match, `StopWhen` returns `true`, or `stepIndex+1 >= MaxSteps`.
   - Execute all returned tool calls for the step (concurrently up to `WithToolConcurrency(n)`, default `4`), preserving original tool-call order in the resulting `RoleTool` message.
   - Tool execution errors are captured as `ToolResultPart{IsError: true}` and returned to the model unless `ctx` is cancelled or `WithAbortOnToolError(true)` is set.
   - Append the assistant message + tool result message to the transcript and loop.
3. `GenerateTextResult` exposes both the final step's `Text`, `Reasoning`, `ToolCalls`, `Content`, `FinishReason`, AND the full `Steps []StepResult`, `TotalUsage spec.Usage`, and `ResponseMessages []spec.Message`.

### 4.2 `StreamTextResult` & `StreamObjectResult[T]`
```go
type StreamTextResult struct { ... }

func (r *StreamTextResult) Parts() iter.Seq2[spec.StreamPart, error] // Full event stream (single-use)
func (r *StreamTextResult) TextStream() iter.Seq2[string, error]     // Convenience text-delta stream
func (r *StreamTextResult) Result() (*GenerateTextResult, error)     // Final accumulated result (drains stream if not yet consumed)
func (r *StreamTextResult) Close() error                             // Idempotent; cancels ctx & closes active HTTP response body

type StreamObjectResult[T any] struct { ... }

func (r *StreamObjectResult[T]) Partials() iter.Seq2[*T, error]           // Incremental partial parsed snapshots
func (r *StreamObjectResult[T]) Object() (*GenerateObjectResult[T], error) // Final validated object (drains if needed)
func (r *StreamObjectResult[T]) Close() error
```

### 4.3 `EmbedMany` Batching
`EmbedMany` inspects `model.MaxEmbeddingsPerCall()` and automatically chunks `values` into batches, executing up to `WithMaxParallelCalls(n)` (default `4` when `model.SupportsParallelCalls()` is true, else `1`) batches concurrently via a bounded semaphore, reassembling embeddings in exact input order and summing `EmbedUsage.Tokens`.

### 4.4 Cost Tracking (Optional, Zero-Network)
`cost.go` provides a lightweight, opt-in `Pricing` struct (`InputPerMillion`, `OutputPerMillion`, `CachedInputPerMillion`, `CacheCreationPerMillion`, `ReasoningPerMillion`) and `CalculateCost(usage spec.Usage, p Pricing) CostBreakdown`. Pricing tables are pure user-configurable maps (plus an optional static reference map); the SDK never fetches pricing over the network.

---

## 5. Retry & Backoff Policy

### 5.1 Configuration
```go
type RetryPolicy struct {
    MaxRetries      int           // Default: 2 (3 total attempts). 0 disables retries.
    InitialDelay    time.Duration // Default: 500ms
    MaxDelay        time.Duration // Default: 30s
    Multiplier      float64       // Default: 2.0
    Jitter          bool          // Default: true (full jitter in [0.5*d, 1.0*d] or [0, d] capped at MaxDelay)
    HonorRetryAfter bool          // Default: true
    MaxRetryAfter   time.Duration // Default: 60s (a Retry-After > MaxRetryAfter makes the call give up and return the error; fail fast if delay exceeds ctx deadline)
    ShouldRetry     func(err error) bool // Optional custom predicate overriding default retryability
    OnRetry         func(RetryEvent)     // Optional observer hook (Attempt, Err, Delay, Provider, ModelID)
}

type RetryEvent struct {
    Attempt  int
    Err      error
    Delay    time.Duration
    Provider string
    ModelID  string
}
```

### 5.2 Retry Decision Rules
- **Retried by default:**
  - `*spec.RateLimitError` (`429`)
  - `*spec.APIError` with `Retryable == true` (HTTP `408`, `409`, `500`, `502`, `503`, `504`, `529`)
  - Transient transport errors (`net.Error` timeouts, `io.ErrUnexpectedEOF`, connection reset/refused)
- **Never retried:**
  - `context.Canceled`, `context.DeadlineExceeded`
  - `*spec.AuthError` (`401`, `403`)
  - `*spec.ContextLengthError`
  - `*spec.ContentFilterError`
  - `400`, `404`, `422` (`ErrInvalidRequest`, `ErrModelNotFound`)
  - `*spec.UnsupportedFeatureError`
  - `*spec.InvalidResponseError` (`ErrInvalidResponse`)
- **`Retry-After` parsing (`internal/httpx/retry_after.go`):**
  1. `retry-after-ms` header (milliseconds, used by OpenAI/Azure)
  2. `Retry-After` header: integer seconds (`"12"`) OR RFC1123/HTTP-date (`"Wed, 21 Oct 2026 07:28:00 GMT"`)
  3. Provider-specific reset headers (`x-ratelimit-reset-requests`, `anthropic-ratelimit-requests-reset`) as fallback
  4. Honor `Retry-After` when `delay <= MaxRetryAfter`; if the server sends a larger value (e.g. `3600s`) stop retrying and return the error (it carries the Retry-After); if `time.Now().Add(delay)` exceeds `ctx.Deadline()`, return the error immediately rather than sleeping until deadline expiry.
- **Timer cancellation:** Backoff uses `time.NewTimer(delay)` in a `select` with `<-ctx.Done()`, always stopping/draining the timer to prevent leaks.
- **Streaming retry boundary:** Retries apply to `DoStream` connection establishment (initial HTTP status/headers). Once the first `StreamPart` has been yielded to the caller, mid-stream network failures are NOT retried transparently (which would duplicate partial output); instead, the stream emits `StreamPartError` and closes cleanly.
- **Placement:** Retries run inside the root `aisdk` calls (`GenerateText`, `StreamText`, `GenerateObject`, `StreamObject`, `Embed`, `EmbedMany`, `Rerank`) around each individual provider call (and per step in multi-step loops). Middleware attached via `WrapLanguageModel` therefore observes each individual attempt (ideal for logging/metrics), while outer wrappers can also be placed around retrying logic if desired.

---

## 6. Middleware Architecture (`WrapLanguageModel`)

Composable middleware around `spec.LanguageModel`:

```go
type CallType string

const (
    CallTypeGenerate CallType = "generate"
    CallTypeStream   CallType = "stream"
)

type GenerateFunc func(ctx context.Context, opts spec.CallOptions) (*spec.GenerateResult, error)
type StreamFunc func(ctx context.Context, opts spec.CallOptions) (*spec.StreamResult, error)

type LanguageModelMiddleware struct {
    Name            string
    TransformParams func(ctx context.Context, callType CallType, opts spec.CallOptions, model spec.LanguageModel) (spec.CallOptions, error)
    WrapGenerate    func(ctx context.Context, doGenerate GenerateFunc, opts spec.CallOptions, model spec.LanguageModel) (*spec.GenerateResult, error)
    WrapStream      func(ctx context.Context, doStream StreamFunc, opts spec.CallOptions, model spec.LanguageModel) (*spec.StreamResult, error)
}

// WrapLanguageModel composes one or more middlewares around model.
// middlewares[0] is outermost.
// TransformParams runs outermost -> innermost; WrapGenerate/WrapStream wrap
// outermost around innermost.
func WrapLanguageModel(model spec.LanguageModel, middlewares ...LanguageModelMiddleware) spec.LanguageModel
```

### Built-In Utility Middlewares (Zero External Deps)
1. **`DefaultSettingsMiddleware(defaults spec.CallOptions)`**: injects default `Temperature`, `MaxOutputTokens`, `Headers`, or `ProviderOptions` whenever unset on a call.
2. **`ExtractReasoningMiddleware(tagName string)`**: parses inline reasoning tags (e.g. `<think>...</think>` emitted by DeepSeek-R1, Qwen3, or local vLLM/Ollama models) out of text output into first-class `spec.ReasoningPart` blocks and `reasoning-start`/`reasoning-delta`/`reasoning-end` stream parts — including a streaming buffer state machine that properly handles tags split across arbitrary chunk boundaries (e.g. `"<thi"` + `"nk>"`).
3. **`SimulateStreamingMiddleware()`**: implements `DoStream` by calling `DoGenerate` and emitting synthetic `stream-start`, `text-start`/`text-delta`/`text-end`, `tool-call`, and `finish` parts (useful for models or mocks that only support non-streaming).
4. **`ObserveMiddleware(hooks ObserveHooks)`**: opt-in hook callbacks (`BeforeCall`, `AfterGenerate`, `OnStreamPart`, `OnError`) allowing host applications to plug in `slog`, Prometheus, or OpenTelemetry from application code without adding telemetry deps to `aisdk-go`.

---

## 7. Provider Registry (`"openai:gpt-4o"` Strings)

Explicit provider registry (no `init()` global registry, no `os.Getenv` auto-loading).

```go
type Registry struct { ... } // Thread-safe via sync.RWMutex

func NewRegistry(opts ...RegistryOption) *Registry

// Options:
func WithProvider(p spec.Provider) RegistryOption             // Registers under p.ProviderID()
func WithNamedProvider(id string, p spec.Provider) RegistryOption // Registers under custom alias ID
func WithSeparator(sep string) RegistryOption                 // Default ":"
func WithAliases(aliases map[string]string) RegistryOption    // e.g. "fast" -> "openai:gpt-4o-mini"
func WithLanguageMiddleware(mw ...LanguageModelMiddleware) RegistryOption // Applied to resolved language models

// Runtime registration & resolution:
func (r *Registry) Register(id string, p spec.Provider)
func (r *Registry) LanguageModel(id string) (spec.LanguageModel, error)
func (r *Registry) EmbeddingModel(id string) (spec.EmbeddingModel, error)
func (r *Registry) RerankingModel(id string) (spec.RerankingModel, error)
func (r *Registry) ImageModel(id string) (spec.ImageModel, error)
func (r *Registry) SpeechModel(id string) (spec.SpeechModel, error)
func (r *Registry) TranscriptionModel(id string) (spec.TranscriptionModel, error)
```

### Parsing & Edge-Case Rules
- **First-separator split (`strings.Cut(id, sep)`):**
  - `"openai:gpt-4o"` → provider `"openai"`, model `"gpt-4o"`
  - `"ollama:qwen3:8b"` → provider `"ollama"`, model `"qwen3:8b"` (preserves colons in Ollama tags!)
  - `"openrouter:anthropic/claude-3.5-sonnet:beta"` → provider `"openrouter"`, model `"anthropic/claude-3.5-sonnet:beta"`
  - `"openai:ft:gpt-4o-mini:org::abc"` → provider `"openai"`, model `"ft:gpt-4o-mini:org::abc"`
- **Aliases:** Resolved before splitting (with cycle detection up to depth 8), so `"fast"` → `"openai:gpt-4o-mini"` works seamlessly.
- **Errors:** Missing separator or unknown provider ID returns a clear typed error wrapping `spec.ErrInvalidRequest` / `spec.ErrModelNotFound`.

---

## 8. JSON-Schema Structured Output Strategy (Per Provider + `jsonrepair`)

### 8.1 Schema Generation & Provider Sanitization (`schema` Package)

`schema.FromType[T]()` reflects on Go structs and supports:
- Standard `json` tags (`name`, `omitempty`, `-`, `string`)
- `jsonschema` struct tags: `description=...`, `enum=a|b|c` (or repeated `enum=a,enum=b`), `required`, `minimum=...`, `maximum=...`, `minLength=...`, `maxLength=...`, `pattern=...`, `format=...`, `default=...`, `nullable`
- Recursive / shared types via `$defs` + `$ref`
- Raw schema passthrough (`WithSchema(json.RawMessage)` / `WithSchemaName(name)`) for callers using hand-written schemas or external generators.

Because each provider enforces a different JSON Schema dialect, `schema` provides pure, deterministic transformers:
- **`StrictifyOpenAI(raw json.RawMessage)`**:
  - Sets `"additionalProperties": false` on every object schema.
  - Moves all property keys into `"required"` (converting previously optional fields to nullable `{"anyOf": [<schema>, {"type": "null"}]}` or `{"type": [<t>, "null"]}`).
  - Strips unsupported top-level keywords (`$schema`) while preserving `$defs`/`$ref`.
- **`StrictifyAnthropic(raw json.RawMessage)`**:
  - Sets `"additionalProperties": false` on object nodes.
  - Strips unsupported validation keywords (e.g., `minimum`/`maximum` if rejected by strict grammar) and optionally appends their constraints to `description` so the model still honors them.
- **`SanitizeGemini(raw json.RawMessage)`**:
  - Resolves internal `$defs`/`$ref` inline (with cycle guard) because Gemini's `responseSchema` rejects `$ref` in several versions.
  - Strips `$schema` and unsupported `additionalProperties` / `const` (converting `const: X` to `enum: [X]`).
  - Converts union `type: ["string", "null"]` into Gemini-compatible nullable representation (`nullable: true` / `anyOf` depending on `responseJsonSchema` vs `responseSchema`).

### 8.2 Three-Tier Structured Output Modes

```go
type OutputMode string

const (
    OutputModeAuto         OutputMode = "auto"          // Pick best strategy from model.Capabilities()
    OutputModeNativeSchema OutputMode = "native-schema" // Provider native JSON Schema response format
    OutputModeToolCall     OutputMode = "tool-call"     // Synthetic forced tool call extraction
    OutputModePromptJSON   OutputMode = "prompt-json"   // Prompt schema injection + JSON mode + jsonrepair
)
```

1. **Tier 1 — Native JSON Schema (`OutputModeNativeSchema`):**
   - Sets `CallOptions.ResponseFormat = &spec.ResponseFormat{Type: ResponseFormatJSON, Name: name, Schema: schemaBytes, Strict: ptr(true)}`.
   - Parses returned assistant text (with fallback `jsonrepair.Repair` if `WithRepairJSON(true)`, default `true`).
2. **Tier 2 — Forced Tool-Call Extraction (`OutputModeToolCall`):**
   - Injects a single synthetic tool (`__structured_output__`, customizable via `WithObjectToolName`) whose `InputSchema` is the target schema, and sets `ToolChoice = &spec.ToolChoice{Type: ToolChoiceTool, ToolName: toolName}`.
   - Extracts `ToolCallPart.Input` from the response (or `tool-input-delta` chunks in `StreamObject[T]`).
   - Note: cannot be combined with user-supplied interactive tools in the same call (returns `ErrInvalidRequest` if conflicting).
3. **Tier 3 — Prompt + JSON Mode + Repair (`OutputModePromptJSON`):**
   - Appends a compact schema instruction block to the system prompt (instructing pure JSON output conforming to the schema, no markdown fences).
   - If `model.Capabilities().JSONObjectMode` is true, also sets `ResponseFormat = &spec.ResponseFormat{Type: ResponseFormatJSON}` (without schema).
   - Extracts and repairs output via `jsonrepair.ExtractJSON` + `jsonrepair.Repair`, plus an optional caller-provided `WithRepairText(func(ctx, raw, parseErr) (string, error))` hook.

### 8.3 Per-Provider Default Strategy Matrix (`OutputModeAuto`)

| Provider | Wire Mechanism in `Auto` Mode | Fallback Mode | Notes / Quirks |
|---|---|---|---|
| **OpenAI Chat Completions** | `NativeSchema` (`response_format: {type: "json_schema", strict: true}`) | `ToolCall` | Runs `StrictifyOpenAI`; supports `StreamObject` over text deltas. |
| **OpenAI Responses API** | `NativeSchema` (`text: {format: {type: "json_schema", strict: true}}`) | `ToolCall` | Runs `StrictifyOpenAI`; streams via `response.output_text.delta`. |
| **Anthropic Messages** | `NativeSchema` (`output_config: {format: {type: "json_schema"}}`) for Claude 4+/3.7+ OR `ToolCall` (`tool_choice: {type: "tool"}`) when `UseToolForObject` option or older model | `ToolCall` → `PromptJSON` | Anthropic `thinking` mode forbids forced `tool_choice` (`type: "tool"`): when `thinking` is enabled, `Auto` selects `NativeSchema` (or `PromptJSON` if native disabled) to avoid API 400 errors! |
| **Google Gemini** | `NativeSchema` (`generationConfig.responseMimeType: "application/json"`, `responseJsonSchema`) | `ToolCall` | Runs `SanitizeGemini`. |
| **Ollama Native (`/api/chat`)** | `NativeSchema` (`/api/chat` `"format": <JSON Schema>` — never prompt fallback by default) | `PromptJSON` (explicit opt-in only) | Native GBNF schema enforcement via `"format"`; supports `think` + `keep_alive` options (emits a `Warning` if `think` and `format` are combined). |
| **OpenAI-Compat presets** | Governed by per-preset capability table (Section 9.2); **unknown/custom presets default to `PromptJSON` + `jsonrepair`** | `PromptJSON` | Explicit per-preset `NativeJSONSchema` / `JSONObjectMode` / `ForcedToolChoice` flags prevent 400 errors on incompatible endpoints. |

### 8.4 `jsonrepair` & `StreamObject[T]` Incremental Parsing
`jsonrepair` implements two deterministic pure-Go capabilities:
1. **`Repair(raw string) (string, error)`**:
   - Strips surrounding prose and markdown fences (` ```json ... ``` `).
   - Applies syntactic fixes only: single-quoted strings, unquoted object keys, trailing commas, JS/C++ `//` and `/* */` comments, Python literals (`True`, `False`, `None`), and unescaped control characters inside strings (it does **not** complete truncated JSON containers or strings).
   - Returns valid RFC 8259 JSON or an error if input contains no recoverable JSON value.
2. **`ParsePartial(raw string) (string, bool)` / `UnmarshalPartial[T](raw string) (*T, bool)`**:
   - Used by `StreamObject[T]` on incoming `text-delta` (or `tool-input-delta`) chunks.
   - Safely drops incomplete trailing key/colon fragments, closes open strings/arrays/objects, repairs into valid JSON, unmarshals into `T`, and suppresses duplicate emissions when the serialized partial hasn't changed.
   - On stream completion, performs strict final unmarshal (with optional repair) and returns `*spec.NoObjectGeneratedError` if final validation fails.

---

## 9. Provider Implementations & Wire-Format Matrix (Phase 2 Scope)

All providers share `internal/httpx` (client factory, header merge, error classification, `Retry-After` parsing) and never call `os.Getenv`.

### 9.1 Language & Embedding Providers

| Package | Endpoints | Auth | Streaming | Multimodal (Image & PDF) | Reasoning / Thinking |
|---|---|---|---|---|---|
| **`provider/openai`** (`Chat`, `Responses`, `Embedding`) | `POST /v1/chat/completions`<br>`POST /v1/responses`<br>`POST /v1/embeddings` | `Authorization: Bearer <key>` (+ optional `OpenAI-Organization`, `OpenAI-Project`) | SSE (`data: {...}`, `[DONE]`; Responses typed `event: response.*`) | **Image:** `image_url` (`url` or `data:<mime>;base64,...`) / Responses `input_image`.<br>**PDF:** Chat `type: "file"` (`file: {filename, file_data: "data:application/pdf;base64,..."}`); Responses `input_file` (`file_data` or `file_url`). | Chat: `reasoning_effort`, `usage.completion_tokens_details.reasoning_tokens`.<br>Responses: `reasoning: {effort, summary}`, `response.reasoning_summary_text.delta`. |
| **`provider/anthropic`** (`Chat`) | `POST /v1/messages` | `x-api-key: <key>`, `anthropic-version: 2023-06-01` (+ optional `anthropic-beta`) | SSE (`message_start`, `content_block_start/delta/stop`, `message_delta`, `message_stop`) | **Image:** `type: "image"` (`source: {type: "base64"\|"url", media_type, data\|url}`).<br>**PDF:** `type: "document"` (`source: {type: "base64"\|"url", media_type: "application/pdf", data\|url}`). | `thinking: {type: "enabled", budget_tokens}` or adaptive; streams `thinking_delta` + `signature_delta`; preserves `signature` & `redacted_thinking` across turns; supports `cache_control: {type: "ephemeral"}`. |
| **`provider/gemini`** (`Chat`, `Embedding`) | `POST /v1beta/models/{m}:generateContent`<br>`POST /v1beta/models/{m}:streamGenerateContent?alt=sse`<br>`POST /v1beta/models/{m}:embedContent`<br>`POST /v1beta/models/{m}:batchEmbedContents` | `x-goog-api-key: <key>` header (avoids leaking keys in URLs/logs) | SSE (`data: <GenerateContentResponse>`) | **Image & PDF:** `inlineData: {mimeType, data}` (base64) or `fileData: {mimeType, fileUri}` for remote/File API URIs. | `thinkingConfig: {thinkingBudget, includeThoughts}`; maps `part.thought == true` to `ReasoningPart` / `reasoning-delta` and preserves `thoughtSignature` in `ReasoningPart.Signature`. |
| **`provider/ollama`** (`Chat`, `Embedding`) | `POST /api/chat`<br>`POST /api/embed` (`truncate`, `dimensions`) | None by default; optional `Authorization: Bearer <key>` for remote proxies | NDJSON (`application/x-ndjson`, `done: true` final chunk with `prompt_eval_count` / `eval_count`) | **Image:** base64 strings in `message.images[]`.<br>**PDF:** returns `*spec.UnsupportedFeatureError` (`ErrUnsupportedFeature`). | `think: true\|false\|"low"\|"medium"\|"high"`, `keep_alive`, maps `message.thinking` to `ReasoningPart` / `reasoning-delta`. |
| **`provider/openaicompat`** (`New`, `Chat`, `Embedding`, + 10 presets) | `<baseURL>/chat/completions`<br>`<baseURL>/embeddings` | `Authorization: Bearer <key>` (optional for local servers) + custom headers | SSE (`data: {...}`, `[DONE]`) | Image `image_url`; PDF via `file` part when enabled in preset capabilities (otherwise `UnsupportedFeatureError` or warning). | Maps `delta.reasoning_content` (DeepSeek/Qwen/Moonshot/Zhipu/SiliconFlow) & `delta.reasoning` (OpenRouter) to `reasoning-delta`. |

### 9.1b Base URL Validation & Request Veto Pattern (`WithRequestHook` / `http.RoundTripper`)

Applications with strict egress policies (such as enforcing local-only Ollama/llama.cpp calls or SSRF protection against user-configured base URLs) can veto requests **before any DNS resolution or TCP dial occurs** in two ways:

1. **`WithRequestHook(fn)`** (accepted by every provider constructor and forwarded to `internal/httpx`):
   ```go
   // Example: allow only loopback destinations
   localOnly := func(ctx context.Context, req *http.Request) error {
       host := req.URL.Hostname()
       if host != "localhost" && host != "127.0.0.1" && host != "::1" {
           return fmt.Errorf("egress blocked for host %q: %w", host, spec.ErrInvalidRequest)
       }
       return nil
   }
   client := ollama.New(ollama.WithBaseURL(userURL), ollama.WithRequestHook(localOnly))
   ```
   `httpx` invokes `RequestHook(ctx, req)` immediately before `httpClient.Do(req)`. Returning a non-nil error aborts the request immediately (and is treated as non-retryable).
2. **`WithHTTPClient(&http.Client{Transport: vetoTransport})`**: Wrapping `http.RoundTripper` (and/or a custom `net.Dialer.Control` on `http.Transport`) provides defense-in-depth including post-DNS IP checks against private/link-local CIDRs.

### 9.2 OpenAI-Compatible Presets & Capability Matrix (`provider/openaicompat`)

Every preset declares explicit `spec.ModelCapabilities` (overridable per model via `WithCapabilities`). **Unknown / custom `openaicompat.New(...)` instances conservatively default to `NativeJSONSchema: false`, `JSONObjectMode: false`, `ForcedToolChoice: false`**, so `GenerateObject` in `Auto` mode safely falls back to `PromptJSON` + `jsonrepair` unless the caller explicitly enables higher capabilities.

| Preset Constructor | Default Base URL | `json_schema` | `json_object` | `ForcedToolChoice` | `Auto` Object Strategy | Key Quirks |
|---|---|---|---|---|---|---|
| `DeepSeek(opts...)` | `https://api.deepseek.com/v1` | No | **Yes** | No | `PromptJSON` (`json_object` + `jsonrepair`) | `reasoning_content`, `prompt_cache_hit_tokens` → `CachedInputTokens`. |
| `DashScope(opts...)` / `Qwen(opts...)` | `https://dashscope.aliyuncs.com/compatible-mode/v1` (intl: `dashscope-intl.aliyuncs.com`) | No | **Yes** | No | `PromptJSON` (`json_object` + `jsonrepair`) | `enable_thinking`, `reasoning_content`, `stream_options.include_usage`. |
| `Moonshot(opts...)` / `Kimi(opts...)` | `https://api.moonshot.cn/v1` (global: `api.moonshot.ai/v1`) | No | **Yes** | No | `PromptJSON` (`json_object` + `jsonrepair`) | `reasoning_content`, tool calling. |
| `Zhipu(opts...)` | `https://open.bigmodel.cn/api/paas/v4` | No | **Yes** | No | `PromptJSON` (`json_object` + `jsonrepair`) | `/v4` path (no `/v1`), `reasoning_content`. |
| `SiliconFlow(opts...)` | `https://api.siliconflow.cn/v1` (global: `api.siliconflow.com/v1`) | No | **Yes** | No | `PromptJSON` (`json_object` + `jsonrepair`) | Chat + Embeddings + `reasoning_content` (rerank via `rerankcompat.SiliconFlow`). |
| `OpenRouter(opts...)` | `https://openrouter.ai/api/v1` | **Yes** | **Yes** | Yes | `NativeSchema` | Optional `HTTP-Referer` & `X-Title` headers, `reasoning` field. |
| `OpenCodeGo(opts...)` | `https://opencode.ai/zen/go/v1` | **Yes** | **Yes** | No | `NativeSchema` (auto fallback to `PromptJSON` on HTTP 400) | Bearer auth, `/chat/completions`, `reasoning_content`; requires non-generic `User-Agent` (default `aisdk-go/<ver>`, overridable via `WithUserAgent`) and stable `x-opencode-session` UUIDv7 per call/multi-step loop (overridable via `WithSessionID` or `WithHeaders`; never sent for embeddings). HTTP 400 missing session maps to `*spec.MissingSessionError` (`ErrMissingSession`). |
| `VLLM(opts...)` | `http://localhost:8000/v1` | **Yes** | **Yes** | Yes | `NativeSchema` | API key optional, guided JSON decoding, `reasoning_content`. |
| `LMStudio(opts...)` | `http://localhost:1234/v1` | **Yes** | **Yes** | Yes | `NativeSchema` | API key optional, local embeddings. |
| `LlamaCpp(opts...)` | `http://localhost:8080/v1` | **Yes** | **Yes** | Yes | `NativeSchema` | API key optional, GBNF grammar, `reasoning_content`. |
| *Custom / Unknown (`New`)* | *(required)* | No | No | No | **`PromptJSON` + `jsonrepair`** | Safest default; caller may opt into capabilities via `WithCapabilities`. |

### 9.3 Reranking Providers

| Package | Endpoint | Request Differences | Response Mapping |
|---|---|---|---|
| **`provider/cohere`** | `POST https://api.cohere.com/v2/rerank` | `model`, `query`, `documents` (`[]string`), `top_n`, `max_tokens_per_doc` | `results[].{index, relevance_score, relevant_spans}`, `meta.billed_units.search_units` → `Usage.SearchUnits`. |
| **`provider/jina`** | `POST https://api.jina.ai/v1/rerank` (+ `/v1/embeddings`) | `model`, `query`, `documents`, `top_n`, `return_documents` | `results[].{index, relevance_score, document.text}`, `usage.total_tokens` → `Usage.TotalTokens`. |
| **`provider/voyage`** | `POST https://api.voyageai.com/v1/rerank` (+ `/v1/embeddings`) | `model`, `query`, `documents`, **`top_k`** (mapped from `TopN`), `return_documents`, `truncation` | **`data[]`**`.{index, relevance_score, document (string)}`, `usage.total_tokens` → `Usage.TotalTokens`. |
| **`provider/rerankcompat`** | `POST <baseURL>/rerank` (preset: `SiliconFlow` → `https://api.siliconflow.cn/v1/rerank`) | `model` (e.g. `BAAI/bge-reranker-v2-m3`, `Qwen/Qwen3-Reranker-8B`), `query`, `documents`, `top_n`, `return_documents`, optional `instruction`, `max_chunks_per_doc`, `overlap_tokens` | `results[].{index, relevance_score, document.text}`, `tokens.input_tokens` or `usage.total_tokens` → `Usage.TotalTokens`. |

All rerankers normalize output by sorting `Ranking` descending by `RelevanceScore` (defensive sort if a server doesn't guarantee order) and attaching original `Documents[index]` when `ReturnDocuments` is true even if a provider omits echoing text.

---

## 10. Output Protocol & UI Message Stream (`v1`)

To ensure drop-in compatibility with standard `useChat`-style browser UI stream clients, `aisdk-go` implements the UI Message Stream v1 wire protocol on the output side.

### 10.1 Spec JSON Serialization (V4 Wire Compatibility)
All `spec` value types serialize to camelCase JSON V4 shapes:
- **`ContentPart`** (`TextPart`, `ImagePart`, `FilePart`, `ReasoningPart`, `ToolCallPart`, `ToolResultPart`, `SourcePart`) marshals with exact `"type"` discriminators (`"text"`, `"image"`, `"file"`, `"reasoning"`, `"tool-call"`, `"tool-result"`, `"source"`) and camelCase fields (`toolCallId`, `toolName`, `input`, `output`, `mediaType`, `providerMetadata`, `providerOptions`).
- **`StreamPart`** implements `MarshalJSON()` emitting only the fields belonging to its `"type"` discriminator.
- **`Usage`** marshals as `inputTokens`, `outputTokens`, `totalTokens`, `reasoningTokens`, `cachedInputTokens`, `cacheCreationTokens`, `cacheReadTokens`.
- **`FinishReason`** uses V4 string values: `"stop"`, `"length"`, `"content-filter"`, `"tool-calls"`, `"error"`, `"other"`.

### 10.2 UI Message Stream Protocol (`x-vercel-ai-ui-message-stream: v1`)
`ui_stream.go` implements the server-side SSE and plain-text streaming handlers:

- **Response Headers (UI Message Stream):**
  - `Content-Type: text/event-stream`
  - `Cache-Control: no-cache`
  - `Connection: keep-alive`
  - `x-vercel-ai-ui-message-stream: v1`
- **Response Headers (Plain Text Stream):**
  - `Content-Type: text/plain; charset=utf-8`
- **SSE Framing:** Every chunk is written as `data: <compact-json>\n\n` (flushed immediately when `http.ResponseWriter` implements `http.Flusher`), terminated by `data: [DONE]\n\n`.

| Chunk `type` | Exact JSON Wire Shape |
|---|---|
| `start` | `{"type":"start","messageId":"...","messageMetadata":...}` (`messageId`/`messageMetadata` omitted if empty) |
| `text-start` | `{"type":"text-start","id":"..."}` |
| `text-delta` | `{"type":"text-delta","id":"...","delta":"..."}` |
| `text-end` | `{"type":"text-end","id":"..."}` |
| `reasoning-start` | `{"type":"reasoning-start","id":"..."}` |
| `reasoning-delta` | `{"type":"reasoning-delta","id":"...","delta":"..."}` |
| `reasoning-end` | `{"type":"reasoning-end","id":"..."}` |
| `tool-input-start` | `{"type":"tool-input-start","toolCallId":"...","toolName":"..."}` |
| `tool-input-delta` | `{"type":"tool-input-delta","toolCallId":"...","inputTextDelta":"..."}` |
| `tool-input-available` | `{"type":"tool-input-available","toolCallId":"...","toolName":"...","input":{...}}` |
| `tool-output-available` | `{"type":"tool-output-available","toolCallId":"...","output":...}` |
| `tool-output-error` | `{"type":"tool-output-error","toolCallId":"...","errorText":"..."}` |
| `source-url` | `{"type":"source-url","sourceId":"...","url":"...","title":"..."}` |
| `source-document` | `{"type":"source-document","sourceId":"...","mediaType":"...","title":"...","filename":"..."}` |
| `file` | `{"type":"file","url":"...","mediaType":"..."}` |
| `data-<name>` | `{"type":"data-<name>","id":"...","data":...,"transient":true}` (arbitrary custom UI data parts via `UIMessageStreamWriter`) |
| `start-step` | `{"type":"start-step"}` |
| `finish-step` | `{"type":"finish-step"}` |
| `finish` | `{"type":"finish","finishReason":"...","messageMetadata":...}` |
| `error` | `{"type":"error","errorText":"..."}` |
| `abort` | `{"type":"abort","reason":"..."}` |
| *(terminator)* | `data: [DONE]\n\n` |

#### Go `net/http` Server API
```go
// Methods on *StreamTextResult:
func (r *StreamTextResult) PipeUIMessageStreamToResponse(w http.ResponseWriter, opts ...UIStreamOption) error
func (r *StreamTextResult) ToUIMessageStreamHandler(opts ...UIStreamOption) http.Handler
func (r *StreamTextResult) PipeTextStreamToResponse(w http.ResponseWriter, opts ...TextStreamOption) error
func (r *StreamTextResult) ToTextStreamHandler(opts ...TextStreamOption) http.Handler

// Low-level writer for custom UI streams (equivalent to createUIMessageStream / createUIMessageStreamResponse):
type UIMessageStreamWriter struct { ... }
func NewUIMessageStreamWriter(w io.Writer) *UIMessageStreamWriter
func (w *UIMessageStreamWriter) WriteChunk(chunk UIMessageChunk) error
func (w *UIMessageStreamWriter) WriteData(name string, id string, data any, transient bool) error
func (w *UIMessageStreamWriter) WriteDone() error
```

### 10.3 `UIMessage` & `ConvertToModelMessages`
`ui_message.go` provides Go types matching UI Message Stream client `UIMessage` JSON payloads so a Go HTTP handler can decode `useChat` requests directly and pass them into `GenerateText` / `StreamText`:
- `UIMessage{ID, Role, Metadata, Parts []UIMessagePart}`
- Supported `UIMessagePart` types: `text`, `reasoning`, `file` (`url` / `data:` URI decoded into bytes + `mediaType` + `filename`), `source-url`, `source-document`, `step-start`, `dynamic-tool` and `tool-<name>` (with `toolCallId`, `state`: `input-available` / `output-available` / `output-error`, `input`, `output`, `errorText`), and `data-*` (ignored when converting to model messages).
- `ConvertToModelMessages(uiMessages []UIMessage) ([]spec.Message, error)` converts client `UIMessage` history (splitting assistant tool invocations + tool outputs into properly ordered `RoleAssistant` + `RoleTool` messages, decoding `data:` URLs on file parts, and handling `step-start` boundaries).


### 10.4 Persisting the streamed assistant message

`UIMessageAccumulator` (`ui_accumulator.go`) rebuilds a `UIMessage` from `UIMessageChunk` values: `NewUIMessageAccumulator(initial *UIMessage)`, `Push(chunk)`, `Message()`, `FinishReason()`, `Aborted()`, `ErrorText()`. Text and reasoning parts go `streaming` -> `done`; tool parts go `input-streaming` -> `input-available` -> `output-available` / `output-error`; `data-*` parts with the same type and ID are replaced; transient data is skipped.

`WriteUIMessageStream` / `PipeUIMessageStreamToResponse` accept two options:

- `WithUIOriginalMessages(msgs)`: the chat history being answered. If it ends with an assistant message the response continues it (same ID); the slice is never mutated.
- `WithUIOnFinish(func(UIFinishEvent))`: called exactly once with `ResponseMessage`, `Messages` (history plus response), `FinishReason`, `IsAborted` and `Err` (the unmasked stream error; the browser still gets only the masked text). When the consumer stops early (a write fails, for example because the client disconnected) the model stream is stopped and the event reports `IsAborted` with the partial message.

### 10.5 Response size cap

Successful non-stream response bodies are capped at 64 MiB by default; a larger body fails with `InvalidResponseError`. Raise or lower it per provider with `WithMaxResponseBytes(n int64)` (openai, openaicompat, anthropic, gemini, ollama).

---

## 11. Go API Design Choices

Where Go's type system, standard library, or project hard rules shape the API surface, the design choices are documented here:

| Area | Wire / Protocol Form | `aisdk-go` (Go) | Rationale |
|---|---|---|---|
| **Credentials & Network** | Ambient environment config / global fetch | **No `os.Getenv` anywhere in library code**; explicit `WithAPIKey(...)`, `WithTokenSource(...)`, `WithHTTPClient(...)`, `WithRequestHook(...)` | Hard security/determinism rule for embedding inside host Go applications and enforcing local-only/SSRF policies. |
| **Streaming Primitive** | Pull streams / async iterables | Go `iter.Seq2[spec.StreamPart, error]` + idempotent `Close()` | Idiomatic Go (`go 1.26`) pull-free iteration with deterministic `defer resp.Body.Close()` on early `break` and zero goroutine leaks. |
| **Cancellation** | Abort signals | `context.Context` as first parameter on every function | Standard Go cancellation & deadline propagation (`context.AfterFunc` closes HTTP bodies on cancel). |
| **Schema Definition** | Runtime schema DSLs | Go generic reflection `schema.FromType[T]()` (`json`/`jsonschema` tags) + raw `WithSchema(json.RawMessage)` passthrough | Zero external runtime dependencies while remaining compatible with any external JSON Schema generator. |
| **Error Handling** | Thrown exception classes | Returned `error` values with typed structs (`*APIError`, `*RateLimitError`, `*AuthError`, `*ContextLengthError`, `*ContentFilterError`, `*NoObjectGeneratedError`, ...) and sentinel errors (`errors.Is` / `errors.As`) | Idiomatic Go error handling; structured fields preserve status, headers, `Retry-After`, and raw body. |
| **Naming & Options** | `camelCase` functions + options object | Exported `PascalCase` functions + functional options (`aisdk.GenerateText(ctx, model, aisdk.WithPrompt(...))`); wire JSON stays `camelCase` | Idiomatic Go API surface while keeping wire/JSON output compatible with UI stream clients. |
| **Telemetry** | Built-in tracer integrations | Opt-in `ObserveMiddleware(ObserveHooks)` and step/retry hooks; zero telemetry deps | Hard rule: zero telemetry imports or implicit network calls. |
| **HTTP Response Integration** | Web Fetch `Response` | `net/http` (`PipeUIMessageStreamToResponse(w)`, `ToUIMessageStreamHandler()`, `PipeTextStreamToResponse(w)`) | Idiomatic Go `net/http` server integration emitting conformant SSE headers and payloads. |
| **Embedding Vectors** | `number[]` (IEEE-754 float64) | `[]float64` + `EmbedResult.Float32()` convenience converter | Preserves full IEEE-754 precision while offering zero-friction `float32` conversion for Go vector stores. |

---

## 12. Test Strategy & Verification Plan

### 12.1 VCR Record/Replay Framework (`internal/vcr`)
Every provider will have deterministic, offline record/replay tests backed by committed JSON cassettes under `testdata/cassettes/<provider>/<name>.json`:

- **Transport-level interception:** `vcr.New(cassettePath, mode)` implements `http.RoundTripper`, injected directly into each provider via `WithHTTPClient(&http.Client{Transport: rt})`. This tests the **real** HTTP request serialization, headers, URL routing, response decoding, SSE/NDJSON parsing, and error handling end-to-end without network calls.
- **Cassette format (JSON):**
  ```json
  {
    "version": 1,
    "interactions": [
      {
        "request": {
          "method": "POST",
          "url": "https://api.openai.com/v1/chat/completions",
          "headers": { "Content-Type": ["application/json"], "Authorization": ["REDACTED"] },
          "body": { "...": "..." }
        },
        "response": {
          "status": 200,
          "headers": { "Content-Type": ["text/event-stream"] },
          "body": "data: {...}\n\ndata: [DONE]\n\n"
        }
      }
    ]
  }
  ```
- **Strict Redaction Policy:**
  - Before writing any cassette, `vcr` replaces sensitive headers (`Authorization`, `x-api-key`, `x-goog-api-key`, `api-key`, `Cookie`, `Set-Cookie`, `X-Api-Key`) with `"REDACTED"` and scrubs sensitive query params (`key`, `api_key`, `token`).
  - Matching during replay ignores redacted headers and matches sequentially by `(method, url, canonicalized JSON body)` with clear diff output on mismatch.
  - A dedicated **secret-leak guard test** walks `testdata/` on every `go test ./...` run and fails if any file matches real key patterns (`sk-`, `sk-ant-`, `AIza`, unredacted `Bearer ` tokens).
- **Provider Cassette Coverage (Phase 2):**
  - OpenAI Chat Completions: generate, stream, tool call, structured output, image+PDF multimodal, embeddings, 429 rate-limit + 400 context-length errors.
  - OpenAI Responses: generate, stream (text + reasoning summary + function call), structured output, PDF input.
  - Anthropic: generate, stream (thinking + signature + text + tool_use), PDF document + image input, native structured output + tool-call fallback, 529 overloaded + 429 rate-limit errors.
  - Gemini: generate, stream SSE (thoughts + functionCall), multimodal image+PDF, structured output, embed + batchEmbed, SAFETY content-filter error.
  - Ollama: `/api/chat` generate & NDJSON stream (thinking + tool calls + image + format schema), `/api/embed`.
  - OpenAI-compat: representative cassettes for DeepSeek (`reasoning_content`), OpenRouter (headers + `reasoning`), Qwen/DashScope, SiliconFlow, OpenCode Go, vLLM/local.
  - Rerankers: Cohere `/v2/rerank`, Jina `/v1/rerank`, Voyage `/v1/rerank` (`top_k`/`data`), SiliconFlow `/v1/rerank` (`BAAI/bge-reranker-v2-m3`).

### 12.2 Unit & Protocol Conformance Test Suite
Tests cover `spec/`, `internal/*`, and every `provider/*` package (tracked in `docs/report.md`):
- **UI Message Stream conformance (`ui_stream_test.go`, `ui_message_test.go`):** byte-identical SSE output assertions (`start`, `start-step`, `text-*`, `reasoning-*`, `tool-input-*`, `tool-output-available`, `tool-output-error`, `source-url`, `source-document`, `file`, `data-*`, `finish-step`, `finish`, `error`, `data: [DONE]`), `x-vercel-ai-ui-message-stream: v1` header check, plain text stream check, `UIMessage` -> `ConvertToModelMessages` round-trips, plus an optional `bun` schema conformance check under `testdata/conformance/`.
- **Stream parsers & cancellation (`internal/sse`, `internal/ndjson`, `StreamText`):** split UTF-8 across read boundaries, CRLF vs LF, comments (`:keep-alive`), multi-line `data:` events, >64 KiB single JSON lines (custom buffer sizing), `[DONE]` handling, premature EOF, mid-stream `ctx.Cancel`, **early `break` in `iter.Seq2` asserting HTTP `resp.Body.Close()` was invoked via a tracking test `RoundTripper` AND asserting zero goroutine leaks (`runtime.NumGoroutine()` before vs after)**.
- **Request-veto hook (`internal/httpx`):** test verifying `WithRequestHook` aborts non-local URLs before the underlying `http.RoundTripper` is ever called.
- **Schema & sanitizers (`schema`):** struct tags, nested/slice/map/pointer/nullable types, `$defs`/`$ref`, `StrictifyOpenAI`, `StrictifyAnthropic`, `SanitizeGemini` (including `$ref` inlining and cycle safety).
- **JSON repair & partial streaming (`jsonrepair`):** markdown code fences, prose wrappers, trailing commas, single quotes, unquoted keys, comments, Python literals, truncated nested objects/strings/arrays, chunk-by-chunk `StreamObject[T]` fuzz/table tests.
- **Retry & backoff (`retry.go`, `internal/httpx`):** deterministic clock/sleeper injection for fast unit tests (zero real sleeps!), exponential curve + jitter bounds, `Retry-After` integer/HTTP-date/`retry-after-ms`, `MaxRetryAfter` cap, deadline short-circuit, context cancel during wait, non-retryable error pass-through, streaming pre-first-chunk retry vs mid-stream abort.
- **Middleware (`middleware.go`):** execution order (`m1` outer, `m2` inner), `TransformParams` chaining, `ExtractReasoningMiddleware` across split `<think>` / `</think>` boundaries, `SimulateStreamingMiddleware`.
- **Registry (`registry.go`):** `"openai:gpt-4o"`, multi-colon `"ollama:qwen3:8b"`, custom separators, aliases + cycle detection, concurrent read/write safety under `-race`.
- **Multi-step tool loops (`generate_text.go`, `stream_text.go`):** parallel tool execution with deterministic output ordering, tool error feedback (`IsError: true`), `PrepareStep` mutation, `MaxSteps`, `StopWhen`, cumulative `TotalUsage`.
- **Hard-rule static compliance test:** Go `go/ast` test scanning all non-`//go:build live` `.go` files in the repo to verify:
  - Zero calls to `os.Getenv`, `os.LookupEnv`, `os.Environ`.
  - Zero imports of telemetry packages or unintended external modules.

### 12.3 Live Tests (`//go:build live`) & Verification Commands
- Live provider smoke tests live in `*_live_test.go` guarded by `//go:build live` (never run by default `go test ./...`).
- OpenCode Go live suite (`provider/openaicompat/opencodego_live_test.go`) reads `OPENCODE_GO_API_KEY` ONLY inside the test (skipping when unset) and covers: `GenerateText`, `StreamText` (incl. early `break`), `GenerateObject` with a nested-array schema on a real arXiv abstract, multi-step tool calling, and bad-key → `*spec.AuthError`, with optional redacted cassette recording (`RECORD_CASSETTES=1`).
- Verification commands:
  - `go test -race -cover ./...`
  - `make check` (`gofmt`, `go vet`, `go test`)
  - Cross-compilation `go vet` matrix with `CGO_ENABLED=0` across `{darwin,linux,windows}` × `{amd64,arm64}`.

---

## 13. Repo Hygiene Plan (Phase 2)

- **`README.md`**: trilingual (`README.md`, `README.zh.md`, `README.ja.md`) overview, installation, quickstart examples (text, streaming, structured output, tools, embeddings, rerank, registry), and hard-rules summary.
- **`Makefile`**: `check` target (`gofmt -l`, `go vet ./...`, `go test ./...`), `test-race`, `vet-cross`.
- **`.github/workflows/ci.yml`**: Go matrix check (`gofmt`, `go vet`, `go test -race ./...`, cross-platform `CGO_ENABLED=0` build/vet).
- **`docs/report.md`**: Phase 2 implementation summary, test & cross-vet evidence, and any deviations.

---

## 14. Key Design Decisions

1. **Zero external dependencies (pure stdlib):** Reflection-based `schema` generator + pure-Go `jsonrepair` + pure-Go `internal/vcr`, while supporting raw `json.RawMessage` schemas for callers using external schema libraries.
2. **Single Go module with decoupled `provider/*` subpackages:** Avoids multi-module versioning complexity while keeping binary imports minimal because providers have zero third-party SDK deps.
3. **Streaming via `iter.Seq2[spec.StreamPart, error]` + idempotent `Close()`:** Guarantees zero goroutine leaks on early `break` and clean HTTP body shutdown via `context.AfterFunc`.
4. **Sealed interface `ContentPart` vs flat struct `StreamPart`:** Type-safe message/result trees combined with allocation-light high-frequency streaming deltas.
5. **Explicit-only configuration & registry:** Zero `os.Getenv`, zero `init()` auto-registration, private `*http.Client` default with `Timeout: 0` (context-driven timeouts).
6. **Anthropic structured output & thinking interplay:** `OutputModeAuto` uses native `output_config.format` (`json_schema`) when supported (avoiding Anthropic's conflict between `thinking` and forced `tool_choice`), with seamless `ToolCall` fallback when requested or on legacy models.
