# `aisdk-go` Repository Structure Audit & Design

This document records the pre-release structure audit for `github.com/signalridge/aisdk-go` prior to `v0.1.0`. Structural decisions are grounded in the official Go module layout guide ([go.dev/doc/modules/layout](https://go.dev/doc/modules/layout)), [`signalridge/slipway`](https://github.com/signalridge/slipway), Go standard library package conventions (`net/http`, `encoding/json`, `database/sql` + `database/sql/driver`), and widely adopted Go libraries (`golang.org/x/text`, `golang.org/x/net`, `google/go-cmp`, `uber-go/zap`, `spf13/cobra`, `stretchr/testify`, `go-chi/chi`, `prometheus/client_golang`, `BurntSushi/toml`, `yuin/goldmark`).

---

## 1. Go Ecosystem Survey: Pattern → Classic Projects → Our Choice

| Pattern | Classic Projects & Official Guidance | Our Choice in `aisdk-go` |
|---|---|---|
| **Root package API** | `go.dev/doc/modules/layout` (*Package with supporting packages*), `uber-go/zap`, `spf13/cobra`, `go-chi/chi`, `BurntSushi/toml`, `yuin/goldmark`, stdlib `net/http` & `encoding/json` *(vs. multi-domain umbrella repos like `golang.org/x/text`, `golang.org/x/net`, `stretchr/testify`)* | Primary SDK entry points (`GenerateText`, `StreamText`, `GenerateObject[T]`, `StreamObject[T]`, `Embed`, `Rerank`, `NewTool[In, Out]`, `WrapLanguageModel`, `NewRegistry`, UI stream helpers) live in root `package aisdk`, with common `spec` types re-exported so callers need one SDK import plus one provider import. |
| **`internal/` for private packages** | `go.dev/doc/modules/layout`, `signalridge/slipway` (`internal/{adapter,autopilot,fsutil,jsonstrict,runstore}`), `uber-go/zap` (`internal/{bufferpool,color,exit,stacktrace}`), `google/go-cmp` (`cmp/internal/{diff,value}`), `BurntSushi/toml` (`internal/tag`), `prometheus/client_golang` (`prometheus/internal`), `golang.org/x/{text,net}/internal`, stdlib `encoding/json/internal` | All transport, framing, wire-codec, schema-sanitization, JSON-repair, UUID, and VCR test helpers live in `internal/{httpx,sse,ndjson,openaiwire,schema,jsonrepair,uuidv7,vcr}`. `TestNoInternalTypesInExportedSignatures` statically forbids leaking `internal/*` types in public signatures. |
| **Subpackages per concern** | `go.dev/doc/modules/layout` (*Multiple packages*), stdlib `database/sql` + `database/sql/driver`, `uber-go/zap` + `zapcore`, `yuin/goldmark` (`ast`, `parser`, `renderer`, `extension`), `go-chi/chi` (`middleware`), `prometheus/client_golang` (`prometheus/promhttp`, `prometheus/collectors`), `golang.org/x/text` (`collate`, `language`) | Keep only two public subpackage families: (1) `spec/` — the low-level provider interface contract (analogous to `database/sql/driver` and `zap/zapcore`, preventing import cycles between root `aisdk` and providers), and (2) `provider/<vendor>` — per-vendor implementations so callers compile only the providers they import. Move `schema/` and `jsonrepair/` into `internal/`. |
| **Examples: `Example*` tests vs. `examples/` dir** | `Example*` functions in `example_test.go` (`package <pkg>_test`) across Go stdlib (`encoding/json`, `net/http`), `google/go-cmp`, `uber-go/zap`, `BurntSushi/toml`, `stretchr/testify`, `golang.org/x/text`; standalone `examples/` / `_examples/` in `prometheus/client_golang` and `go-chi/chi` only for full `main` servers/CLIs | Primary runnable snippets (including every README code block) live in `example_test.go` so `go test` verifies compilation and `// Output:` and `pkg.go.dev` renders them inline. A small `examples/` dir (`quickstart`, `uistream-server`) provides runnable `package main` demos for CLI flags and a live `net/http` server. |
| **`testdata/`** | `go.dev/doc/modules/layout`, `cmd/go` build ignore rule, Go stdlib (`net/http/testdata`), `BurntSushi/toml` (`testdata/`), `google/go-cmp` | Keep redacted provider VCR cassettes under `testdata/cassettes/<vendor>/` and UI stream schema conformance scripts under `testdata/conformance/`, scanned by `TestNoSecretsInTestdata`. |
| **`cmd/` only when shipping a binary** | `go.dev/doc/modules/layout` (*Command*), `signalridge/slipway` (`main.go` + `cmd/`), `BurntSushi/toml` (`cmd/tomlv`), `golang.org/x/text` (`cmd/gotext`); omitted in pure libraries (`google/go-cmp`, `uber-go/zap`, `spf13/cobra`, `stretchr/testify`, `go-chi/chi`, `yuin/goldmark`) | **No `cmd/` directory.** `aisdk-go` is a pure library and distributes no executable binary. |
| **No `pkg/` directory** | Omitted by `go.dev/doc/modules/layout`, Go stdlib, `signalridge/slipway`, `golang.org/x/{text,net}`, `google/go-cmp`, `uber-go/zap`, `spf13/cobra`, `stretchr/testify`, `go-chi/chi`, `prometheus/client_golang`, `BurntSushi/toml`, `yuin/goldmark` | **No `pkg/` directory.** Public packages sit directly at root, `spec/`, and `provider/<vendor>/`; private packages sit under `internal/`. |
| **File naming** | Go stdlib (`net/http/{client.go,server.go,cookie.go,doc.go}`, `encoding/json/{encode.go,decode.go,stream.go}`), `spf13/cobra` (`command.go`, `args.go`), `uber-go/zap` (`logger.go`, `options.go`, `error.go`), `signalridge/slipway` (`doctor.go`, `doctor_checks.go`, `errors.go`) | Lowercase capability-focused filenames (`generate_text.go`, `stream_text.go`, `generate_object.go`, `stream_object.go`, `embed.go`, `rerank.go`, `tool.go`, `options.go`, `retry.go`, `middleware.go`, `registry.go`, `ui_message.go`, `ui_stream.go`), `provider.go` per vendor, and `<name>_test.go`. |
| **`doc.go` package overview** | Go stdlib (`net/http/doc.go`), `golang.org/x/text/doc.go`, `uber-go/zap/doc.go`, `spf13/cobra/doc.go`, `stretchr/testify/doc.go`, `go-chi/chi/doc.go`, `BurntSushi/toml/doc.go`, `yuin/goldmark/doc.go` | Dedicated `doc.go` in root `aisdk` and `spec/doc.go` in `spec`, keeping architectural guidance and invariants separate from type declarations. |

---

## 2. Audit Findings & Applied Changes

### 2.1 Public API Surface & `internal/` Boundaries

| Area | Audit Finding | Action |
|---|---|---|
| Exported `WithTokenSource` & `WithRequestHook` across all 9 `provider/*` packages | Every `provider/*/provider.go` accepted `httpx.TokenSource` and `httpx.RequestHook` from `internal/httpx`—exposing an unimportable `internal/` type in 18 public function signatures on `pkg.go.dev`. | Promote `RequestHook` and `TokenSource` to `spec` (`spec/options.go`), re-export them on root `aisdk`, alias them in `internal/httpx`, update all 9 providers to `spec.TokenSource` / `spec.RequestHook`, and enforce via `TestNoInternalTypesInExportedSignatures` in `compliance_test.go`. |
| Top-level `schema/` and `jsonrepair/` subpackages | `schema/` exported provider wire sanitizers (`StrictifyOpenAI`, `StrictifyAnthropic`, `SanitizeGemini`), and `jsonrepair/` exported LLM JSON fence/syntactic repair and partial streaming helpers used only by `generate_object.go` and `stream_object.go`. Keeping them public violates `go.dev/doc/modules/layout`'s preference for minimal public subpackages. | Move `schema/` to `internal/schema/` and `jsonrepair/` to `internal/jsonrepair/`. Expose a single generic helper `aisdk.SchemaFromType[T any]() (json.RawMessage, error)` on root `aisdk` for callers passing explicit schemas via `WithSchema`. |
| Root `aisdk` type re-exports | `aisdk.go` re-exported `Message`, `ContentPart`, `Usage`, and error types from `spec`, but omitted `LanguageModel`, `EmbeddingModel`, `RerankingModel`, `Provider`, `ModelCapabilities`, `RequestHook`, and `TokenSource`, forcing application code to import both `aisdk` and `aisdk/spec` to type function parameters. | Re-export `LanguageModel`, `EmbeddingModel`, `RerankingModel`, `Provider`, `ModelCapabilities`, `RequestHook`, and `TokenSource` on root `aisdk`. |

### 2.2 Package Documentation (`doc.go`)

- Added root `doc.go` with a structured `pkg.go.dev` overview covering core entry points, explicit-configuration invariants (no `os.Getenv`, injected `*http.Client` & `RequestHook`, `iter.Seq2` cancellation), structured output strategies, UI Message Stream v1 interoperability, and subpackage roles.
- Added `spec/doc.go` documenting the low-level provider interface contract (`LanguageModel`, `EmbeddingModel`, `RerankingModel`, `Provider`, sealed `ContentPart` union, and typed errors).

### 2.3 Examples (`Example*` Tests & `examples/` Programs)

- **`example_test.go`** (`package aisdk_test`, rendered on `pkg.go.dev` and executed offline against deterministic `httptest` fixtures, plus an unexported `compileCheckREADMESnippets` helper keeping README code blocks compile-checked without rendering an extra `pkg.go.dev` entry):
  - `Example`: minimal `GenerateText` quick start.
  - `ExampleStreamText`: `iter.Seq2` `TextStream()` iteration with automatic cleanup.
  - `ExampleGenerateObject`: generic `GenerateObject[T]` structured extraction.
  - `ExampleNewTool`: typed `NewTool[In, Out]` multi-step tool loop with `WithMaxSteps`.
  - `ExampleNewRegistry`: `"provider:model"` resolution and aliases via `NewRegistry`.
  - `ExampleStreamTextResult_PipeUIMessageStreamToResponse`: UI Message Stream v1 SSE handler (`x-vercel-ai-ui-message-stream: v1`).
- **`examples/`** (zero `os.Getenv` calls, passing `TestHardRuleNoGetenvInLibraryCode`):
  - `examples/quickstart/main.go`: standalone CLI demonstrating `GenerateText`, `GenerateObject[T]`, and `NewTool[In, Out]` (accepts `-api-key` / `-base-url` flags, defaulting to an in-process demo server so `go run ./examples/quickstart` runs offline).
  - `examples/uistream-server/main.go`: standalone `net/http` server exposing a `useChat`-compatible `/api/chat` endpoint (`ConvertToModelMessages` + `StreamText` + `PipeUIMessageStreamToResponse`).

### 2.4 `testdata/` Layout, `.gitignore`, and Cleanliness

- `testdata/cassettes/<vendor>/*.json`: 24 redacted VCR HTTP/SSE/NDJSON fixtures replayed by provider tests and checked by `TestNoSecretsInTestdata`.
- `testdata/conformance/verify_uistream.mjs`: UI Message Stream v1 schema conformance script.
- Added `.gitignore` (`*.test`, `*.out`, `coverage.txt`, `.cache/`) and a `clean` target in `Makefile`.

### 2.5 Licensing (`LICENSE-MIT` and `LICENSE-APACHE`)

- Verified `LICENSE-MIT` and `LICENSE-APACHE` contain `signalridge` copyright lines only (`Copyright (c) 2026 signalridge` / `Copyright 2026 signalridge`).

### 2.6 `go.mod` `go` Directive Policy

- **Current**: `go 1.26` (CI matrix tests `1.26.x` and `1.27.x`).
- **Justification**:
  1. `aisdk-go` has **zero external dependencies** in `go.mod`.
  2. Its public streaming API (`spec.StreamResult`, `StreamTextResult.TextStream()`, `StreamTextResult.Parts()`, `StreamObjectResult[T].Partials()`) uses standard `iter.Seq2` iterators and range-over-func loops.
  3. Tracking Go's two active supported release lines (`go 1.26` floor with `1.26.x` / `1.27.x` CI matrix, verified by `CGO_ENABLED=0 go vet ./...`, `go test -race -cover ./...`, and `make vet-cross` across `darwin`/`linux`/`windows` × `amd64`/`arm64`) keeps the module aligned with upstream security fixes and modern toolchain support.

---

## 3. Target Directory Layout

Following `go.dev/doc/modules/layout` (*Multiple packages* with root primary package + `internal/` supporting packages; deviations from a single flat package are limited strictly to `spec/` to avoid provider import cycles and `provider/<vendor>/` for per-provider opt-in compilation):

```text
aisdk-go/
├── doc.go                        # Package overview for pkg.go.dev
├── aisdk.go                      # Version, SchemaFromType[T], and spec type/error aliases
├── generate_text.go              # GenerateText & multi-step tool loop
├── stream_text.go                # StreamText & iter.Seq2 StreamTextResult
├── generate_object.go            # GenerateObject[T] (Auto / NativeSchema / ToolCall / PromptJSON)
├── stream_object.go              # StreamObject[T] incremental partial JSON streaming
├── embed.go                      # Embed & EmbedMany (batching + bounded concurrency)
├── rerank.go                     # Rerank & RerankStrings
├── media.go                      # GenerateImage, GenerateSpeech, Transcribe wrappers
├── tool.go                       # Tool, NewTool[In, Out], StopCondition, PrepareStepFunc
├── options.go                    # Functional CallOption / ObjectOption / EmbedOption / RerankOption
├── retry.go                      # Exponential backoff, jitter, and Retry-After policy
├── middleware.go                 # WrapLanguageModel & built-in middlewares
├── registry.go                   # Thread-safe "provider:model" Registry & aliases
├── cost.go                       # Offline token-to-cost calculator
├── ui_message.go                 # UIMessage & ConvertToModelMessages
├── ui_stream.go                  # UI Message Stream v1 SSE encoder & HTTP handlers
├── *_test.go                     # Unit, compliance, README, and Example* tests
├── spec/                         # Public V4 provider contract (analogous to database/sql/driver, zapcore)
│   ├── doc.go
│   └── *.go
├── provider/                     # Decoupled stdlib-only vendor providers
│   ├── anthropic/
│   ├── cohere/
│   ├── gemini/
│   ├── jina/
│   ├── ollama/
│   ├── openai/
│   ├── openaicompat/
│   ├── rerankcompat/
│   └── voyage/
├── internal/
│   ├── httpx/                    # Private *http.Client, RequestHook runner, error classifier
│   ├── jsonrepair/               # LLM JSON fence stripping, repair & partial streaming parser
│   ├── ndjson/                   # NDJSON scanner (Ollama)
│   ├── openaiwire/               # Shared OpenAI Chat & Embeddings wire codec
│   ├── schema/                   # Struct-to-JSON-Schema reflection & provider sanitizers
│   ├── sse/                      # Spec-compliant SSE scanner
│   ├── uuidv7/                   # RFC 9562 UUIDv7 session ID generator
│   └── vcr/                      # Redacted HTTP/stream cassette recorder & replayer
├── examples/
│   ├── quickstart/main.go        # Standalone GenerateText + GenerateObject + Tool CLI
│   └── uistream-server/main.go   # Standalone useChat-compatible net/http server
├── docs/
│   ├── design.md                 # Full V4 architecture specification
│   ├── report.md                 # Coverage & verification report
│   └── structure.md              # This audit & layout guide
└── testdata/
    ├── cassettes/                # Redacted provider VCR cassettes
    └── conformance/              # UI Message Stream schema conformance script
```
