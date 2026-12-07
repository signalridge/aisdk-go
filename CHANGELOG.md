# Changelog

All notable changes to aisdk-go will be documented in this file.

The format is based on [Keep a Changelog](https://keepachangelog.com/en/1.1.0/),
and this project follows [Semantic Versioning](https://semver.org/spec/v2.0.0.html).

## [Unreleased]

### Added

- OpenCode Go native-protocol catalog and helpers in `provider/openaicompat` (`OpenCodeGoCatalog`, `LookupOpenCodeGoModel`, `OpenCodeGoChatCapabilities`, `OpenCodeGoInference`, and base URL / protocol constants) while preserving `OpenCodeGo()`'s legacy `https://opencode.ai/zen/go/v1` default for backward compatibility.
- `WithSessionHeader` and `WithSessionID` options across `provider/anthropic`, `provider/openai` (Chat & Responses; never sent on embeddings), and `provider/gemini` (Chat; never sent on embeddings) to support per-conversation session headers such as OpenCode Go's required `x-opencode-session`.
- Anthropic adaptive thinking controls (`anthropic.Thinking.Display` and `anthropic.CallOptions.Effort` mapped to `output_config.effort`, merged cleanly with `output_config.format` JSON Schema).
- Live (`//go:build live`) and redacted VCR replay suites exercising OpenCode Go across all four native protocols: Anthropic Messages (`claude-haiku-5-5`, `qwen3.8-flash`, `minimax-m3`), OpenAI-compatible Chat Completions (`glm-5.3`, `kimi-k3`, `deepseek-v4-pro`, `minimax-m3.1-flash`), OpenAI Responses (`gpt-5.6-luna`), and Google Gemini (`gemini-4-argon`).

### Fixed

- `provider/anthropic`: parse `usage.output_tokens_details.thinking_tokens` into `spec.Usage.ReasoningTokens`, preserve `cache_creation_input_tokens`, `cache_read_input_tokens`, and `output_tokens_details` reported on SSE `message_delta` events, and capture any initial `signature` on `content_block_start` thinking blocks.
- `aisdk.GenerateObject`: treat `anthropic.Thinking{Type: "disabled"}` as thinking disabled when selecting `OutputModeToolCall`.
- `internal/vcr`: redact `resp_...` OpenAI Responses IDs, long hex response IDs, Gemini `responseId`/`createTime`, and `completed_at` timestamps in recorded cassettes.
