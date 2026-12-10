# Providers, capabilities and Vercel AI SDK mapping

Reference tables moved out of the README. Back to the [README](../README.md).

## Vercel AI SDK mapping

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

## Provider × capability matrix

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

## OpenCode Go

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


## Provider options for limits

`WithMaxStreamLineBytes(n)` caps one SSE/NDJSON line (default 8 MiB). `WithMaxResponseBytes(n)` caps a successful non-stream response body (default 64 MiB; larger bodies fail with `InvalidResponseError`). Both exist on the openai, openaicompat, anthropic, gemini and ollama providers.

## UI Message Stream v1 protocol

`aisdk-go` emits the Vercel AI SDK UI Message Stream v1 server protocol (`x-vercel-ai-ui-message-stream: v1`). Output is checked by an offline schema validator, [`testdata/conformance/verify_uistream.mjs`](../testdata/conformance/verify_uistream.mjs):

- **Response headers:** `Content-Type: text/event-stream`, `Cache-Control: no-cache`, `Connection: keep-alive`, `x-vercel-ai-ui-message-stream: v1`, `x-accel-buffering: no`.
- **Streamed chunk types:** `start`, `start-step`, `text-start` / `text-delta` / `text-end`, `reasoning-start` / `reasoning-delta` / `reasoning-end`, `tool-input-start` / `tool-input-delta` / `tool-input-available` / `tool-input-error`, `tool-output-available` / `tool-output-error`, `source-url` / `source-document`, `file`, `data-*`, `message-metadata`, `finish-step`, `finish`, `abort`, `error`, and terminal `data: [DONE]`.
- **Safe error masking:** internal provider/transport errors are masked to `DefaultUIStreamErrorMessage` (`"An error occurred."`) unless customized via `WithUIOnError`, preventing accidental leakage of upstream error bodies to browser clients.

To persist the finished assistant message, pass `WithUIOriginalMessages(history)` and `WithUIOnFinish(fn)` to `PipeUIMessageStreamToResponse`; `fn` receives the rebuilt `UIMessage` (built by `UIMessageAccumulator`) once the stream ends, including on error or client disconnect (`IsAborted`). See [design.md](design.md) section 10.4.
