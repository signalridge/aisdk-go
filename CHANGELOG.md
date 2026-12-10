# Changelog

All notable changes to aisdk-go will be documented in this file.

The format is based on [Keep a Changelog](https://keepachangelog.com/en/1.1.0/),
and this project follows [Semantic Versioning](https://semver.org/spec/v2.0.0.html).

## 0.1.0 (2026-12-10)


### Features

* **aisdktest:** add zero-dependency in-process test kit for V4 models ([d8206b4](https://github.com/signalridge/aisdk-go/commit/d8206b49b08bd1cd92f744883b2dc966bb9d1bb1))
* **openaicompat:** add OpenCode Go native-protocol catalog and inference helper ([bc85e6a](https://github.com/signalridge/aisdk-go/commit/bc85e6ac885d62745ba20d790ee94dc9c1b3ec04))
* **provider:** support per-conversation session headers across native providers ([8b06a9c](https://github.com/signalridge/aisdk-go/commit/8b06a9ce13ec7dcc65a07e3caf7ea9e02d0cacf7))
* **ui:** rebuild the final assistant UIMessage and hand it to WithUIOnFinish ([6c0fc13](https://github.com/signalridge/aisdk-go/commit/6c0fc13316ea292fdef2ae14462058bc69bb72cc))


### Bug Fixes

* **aisdktest:** match Vercel ai/test defaults, repeating responses, and deep option cloning ([9432912](https://github.com/signalridge/aisdk-go/commit/9432912941a106905a37443d2cab407891ce5ffe))
* **anthropic:** support adaptive thinking effort, thinking tokens, and SSE usage merging ([d2bfbb4](https://github.com/signalridge/aisdk-go/commit/d2bfbb44f6ac69e37089e74de9191331b7f80e13))
* **conformance:** prevent orphaned aimock processes, fail loud in CI, tighten assertions and sanitizer ([522fe27](https://github.com/signalridge/aisdk-go/commit/522fe274523f1534cb6c459e80fef91706f44d68))
* **conformance:** walk aimock recorded/&lt;slug&gt; layout when collecting recorded fixtures ([ef24e49](https://github.com/signalridge/aisdk-go/commit/ef24e4973010e4ed7ef53e00bbed3b3d53c5404f))
* **httpx:** cap successful non-stream response bodies ([59307a8](https://github.com/signalridge/aisdk-go/commit/59307a89b78b372dd62487c06dbece3cfba10c74))
* **jsonrepair:** keep code fences inside JSON strings intact ([c91086a](https://github.com/signalridge/aisdk-go/commit/c91086ae044a240952007538f99ae649c5a9cc63))
* **openaiwire:** keep tool-call ID stable across tool-input events ([4b29445](https://github.com/signalridge/aisdk-go/commit/4b2944546e62192a9b2f9660bb35e02ac386ecc5))
* **opencodego:** encapsulate model catalog, guard chat capabilities, and deduplicate seeded stream signatures ([91844a2](https://github.com/signalridge/aisdk-go/commit/91844a21c05df3e2d44a54ff270251d13c9f5000))
* **retry:** give up when Retry-After exceeds MaxRetryAfter ([14fcfbb](https://github.com/signalridge/aisdk-go/commit/14fcfbbbb2bb7d657db24051bb2bc177e769a8d3))
* **retry:** retry transient transport errors before any response byte ([ff93bdb](https://github.com/signalridge/aisdk-go/commit/ff93bdb90d23cb310d41930be88617ca5a8c8d4d))
* **sse:** treat lone CR as a line terminator and stay failed after an error ([b2e3128](https://github.com/signalridge/aisdk-go/commit/b2e3128bd4fc976d5ab766862959c606a1ef05a4))

## [Unreleased]

### Added

- OpenCode Go native-protocol catalog helpers in `provider/openaicompat` (`LookupOpenCodeGoModel`, `OpenCodeGoModelIDs`, `OpenCodeGoChatCapabilities`, `OpenCodeGoInference`, and base URL / protocol constants) while preserving `OpenCodeGo()`'s legacy `https://opencode.ai/zen/go/v1` default for backward compatibility.
- `WithSessionHeader` and `WithSessionID` options across `provider/anthropic`, `provider/openai` (Chat & Responses; never sent on embeddings), and `provider/gemini` (Chat; never sent on embeddings) to support per-conversation session headers such as OpenCode Go's required `x-opencode-session`.
- Anthropic adaptive thinking controls (`anthropic.Thinking.Display` and `anthropic.CallOptions.Effort` mapped to `output_config.effort`, merged cleanly with `output_config.format` JSON Schema).
- Live (`//go:build live`) and redacted VCR replay suites exercising OpenCode Go across all four native protocols: Anthropic Messages (`claude-haiku-5-5`, `qwen3.8-flash`, `minimax-m3`), OpenAI-compatible Chat Completions (`glm-5.3`, `kimi-k3`, `deepseek-v4-pro`, `minimax-m3.1-flash`), OpenAI Responses (`gpt-5.6-luna`), and Google Gemini (`gemini-4-argon`).

### Fixed

- `provider/anthropic`: parse `usage.output_tokens_details.thinking_tokens` into `spec.Usage.ReasoningTokens`, preserve `cache_creation_input_tokens`, `cache_read_input_tokens`, and `output_tokens_details` reported on SSE `message_delta` events, and capture any initial `signature` on `content_block_start` thinking blocks.
- `aisdk.GenerateObject`: treat `anthropic.Thinking{Type: "disabled"}` as thinking disabled when selecting `OutputModeToolCall`.
- `internal/vcr`: redact `resp_...` OpenAI Responses IDs, long hex response IDs, Gemini `responseId`/`createTime`, and `completed_at` timestamps in recorded cassettes.
