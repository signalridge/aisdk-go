# aimock Conformance Fixtures

This directory holds fixtures loaded by the `//go:build aimock` conformance suite in
`internal/conformance/`. Fixtures are strictly separated by provenance:

- `synthetic/` — Hand-authored synthetic fixtures:
  - `suite.json`: cross-provider scenarios (text, streaming, early break, cancel,
    multi-step tools, structured objects, reasoning round-trip with Anthropic
    signed thinking, provider-shaped errors, 429 with `Retry-After`, chaos
    disconnects/truncation/malformed JSON, and model misbehavior).
  - `raw_edge_cases.json`: `raw` passthrough fixtures exercising provider-exact
    SSE/NDJSON/JSON wire shapes (Anthropic `thinking_delta` + `signature_delta`
    + `redacted_thinking` + `output_tokens_details.thinking_tokens`, Gemini
    `thought` + `thoughtSignature` + `functionCall`, OpenAI Chat
    `reasoning_content`, OpenAI Responses SSE reasoning usage, and Ollama
    NDJSON thinking).
- `recorded/` — Real upstream responses recorded through `aimock --record`
  pointed at OpenCode Go native protocol endpoints
  (`https://opencode.ai/inference/go/{openai,anthropic,google}`), refreshed via
  `make record` (`//go:build live`, API key read only from env and never
  persisted) and verified clean by the cassette hygiene test suite.
