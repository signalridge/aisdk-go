<div align="center">

<h1>aisdk-go</h1>

<p><strong>纯 Go 实现、零外部依赖的多模型 V4 规范与 UI Message Stream v1 服务端协议库</strong></p>

<p>
  <a href="https://github.com/signalridge/aisdk-go/actions/workflows/ci.yml"><img alt="CI" src="https://img.shields.io/github/actions/workflow/status/signalridge/aisdk-go/ci.yml?branch=main&style=for-the-badge&logo=github&label=CI"></a>&nbsp;
  <a href="https://github.com/signalridge/aisdk-go/releases"><img alt="Release" src="https://img.shields.io/github/v/release/signalridge/aisdk-go?style=for-the-badge&logo=github"></a>&nbsp;
  <a href="https://pkg.go.dev/github.com/signalridge/aisdk-go"><img alt="Go Reference" src="https://img.shields.io/badge/Go-Reference-00ADD8?style=for-the-badge&logo=go&logoColor=white"></a>&nbsp;
  <a href="LICENSE-MIT"><img alt="License" src="https://img.shields.io/badge/License-MIT%20OR%20Apache--2.0-blue?style=for-the-badge"></a>
</p>

[Go API 参考](https://pkg.go.dev/github.com/signalridge/aisdk-go) ·
[快速开始](#快速开始) ·
[目录结构审计](docs/structure.md) ·
[设计规范](docs/design.md) ·
[版本记录](CHANGELOG.md)

[English](README.md) · **简体中文** · [日本語](README.ja.md)

</div>

# aisdk-go

`aisdk-go` 是面向 Go 后端与桌面应用的纯 Go（`CGO_ENABLED=0`）、零外部依赖多模型 AI SDK，统一封装 OpenAI、Anthropic、Google Gemini、Ollama、各类 OpenAI 兼容云端/本地推理服务以及向量嵌入与重排（Rerank）服务。它采用统一的 V4 模型接口（`LanguageModel`、`EmbeddingModel`、`RerankingModel`），原生结合 Go 1.26 `iter.Seq2` 流式迭代器、泛型结构化输出 `GenerateObject[T]` / `StreamObject[T]`、强类型多步工具循环以及字节级兼容 `x-vercel-ai-ui-message-stream: v1` 的 SSE 协议，并严格执行零 `os.Getenv` 隐式读取与显式传输层控制。

## 为什么选择 aisdk-go？

- **100% Go 标准库实现（`CGO_ENABLED=0`）：** 运行时与测试均为零第三方依赖；按需导入 `provider/openai` 或 `provider/anthropic` 不会引入庞大的厂商 SDK 依赖树。
- **显式依赖注入、拒绝隐式全局状态：** 库代码绝不调用 `os.Getenv`（由 AST 合规测试静态强制）、绝不修改 `http.DefaultClient`，默认拒绝跨源重定向（可通过 `WithAllowCrossOriginRedirects` 显式开启），所有 Provider 均支持注入自定义 `WithHTTPClient` 与发包前拦截钩子 `WithRequestHook`（便于实施仅本地访问或防 SSRF 出网策略）。
- **地道 Go 1.26 `iter.Seq2` 流式迭代：** `StreamText` 与 `StreamObject[T]` 直接支持标准 `for ... range` 消费；循环提前 `break` 或取消 `context.Context` 时立即关闭底层 HTTP 响应体，无 goroutine 泄漏。
- **稳健的泛型结构化输出：** `GenerateObject[T]` 与 `StreamObject[T]` 根据模型能力自动协商原生 JSON Schema、工具调用回退或提示词 JSON 模式，并内置 Markdown 代码围栏剥离与语法级 JSON 修复器（尾随逗号、单引号、未加引号键名与 Python 字面量；不补全截断输出）。
- **兼容 Vercel AI SDK UI Message Stream v1 协议：** `UIMessage`、`ConvertToModelMessages` 与 `PipeUIMessageStreamToResponse` 让标准 `net/http` 处理器直接输出 `x-vercel-ai-ui-message-stream: v1` SSE 事件流。
- **统一覆盖生成、嵌入与重排：** 9 个解耦 Provider 子包覆盖 OpenAI（Chat + Responses + Embeddings）、Anthropic、Gemini、Ollama、10 种 OpenAI 兼容预设、Cohere、Jina、Voyage AI 与通用 `/v1/rerank` 服务。

## 安装

```bash
go get github.com/signalridge/aisdk-go@latest
```

> [!NOTE]
> 在 `github.com/signalridge/aisdk-go` 正式开源公开前，请配置 `GOPRIVATE` 以跳过公共 Go 模块代理与校验和数据库，并确保已配置访问 `github.com/signalridge` 的 Git SSH 或 HTTPS 凭据：
>
> ```bash
> export GOPRIVATE=github.com/signalridge/*
> go get github.com/signalridge/aisdk-go@latest
> ```

## 快速开始

向 Provider 显式传入凭据并调用 `GenerateText`：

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

仓库内还提供开箱即用（默认内置本地离线演示服务、无需 API Key 即可运行）的独立示例程序：[`examples/quickstart`](examples/quickstart/main.go) 与 [`examples/uistream-server`](examples/uistream-server/main.go)。

## 核心概念

### 显式凭据与出网前拦截钩子 `RequestHook`

`aisdk-go` 绝不会在后台偷偷读取 `OPENAI_API_KEY`、`HTTP_PROXY` 等环境变量——默认私有 `*http.Client` 显式设置 `Transport.Proxy = nil`，如需代理请通过 `WithHTTPClient` 注入自定义 `*http.Client`。跨源 HTTP 重定向默认被拒绝（防止向第三方源转发请求体或凭据）；如需开启，可在 Provider 注入 `WithAllowCrossOriginRedirects(true)`，开启后仍会在后续所有跳转中持续剥离敏感认证头。所有密钥、动态令牌与网关地址均由应用的入口或配置层通过 `WithAPIKey`、`WithTokenSource`、`WithBaseURL` 显式传入，并可通过 `WithRequestHook` 在真正发起网络 I/O 前（包括每一次 HTTP 重定向跳转时各调用一次）校验或拦截每一个 `*http.Request`（例如离线模式下拒绝任何非本机回环地址请求）。

### 无泄漏 `iter.Seq2` 流式输出

`StreamText` 返回 `*StreamTextResult`，提供 `TextStream()`（`iter.Seq2[string, error]`）与完整事件流 `Parts()`（`iter.Seq2[aisdk.StreamPart, error]`）。无论提前 `break` 还是上下文取消，底层 HTTP 流都会立即关闭：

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

### 泛型结构化输出（`GenerateObject[T]`）与 `Registry`

直接从 Go 结构体标签（`json` 与 `jsonschema`）推导严格 JSON Schema，并通过 `"provider:model"` 字符串解析模型：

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
> `GenerateObject[T]` 会按 JSON Schema 校验输出，并以 `*aisdk.NoObjectGeneratedError` 拒绝因达到上限而被截断（`finish=length`）的响应。调用推理模型时，思考（reasoning）token 会消耗输出预算，请通过 `WithObjectMaxOutputTokens` 提供更充裕的 token 上限（例如 `4096` 及以上）。

### 强类型多步工具调用（`NewTool[In, Out]`）

将普通强类型 Go 函数声明为模型工具，由 `GenerateText` 或 `StreamText` 自动驱动多步工具调用循环，并通过 `WithMaxSteps` 或 `StopCondition`（`IsStepCount` / `StepCountIs`、`HasToolCall`）精确控制终止条件：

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

### 使用 `net/http` 提供 UI Message Stream v1（`useChat`）流式接口

解码前端发来的 `UIMessage` 消息历史，通过 `ConvertToModelMessages` 转换为模型消息，并将 `x-vercel-ai-ui-message-stream: v1` SSE 响应流直接写入 `http.ResponseWriter`：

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

## 支持特性矩阵

### Vercel AI SDK API 映射表

| Vercel AI SDK（TypeScript） | `aisdk-go` 对应接口 | 说明 |
| --- | --- | --- |
| `generateText` | `aisdk.GenerateText(ctx, model, opts...)` | 单轮与多步工具调用循环、自动重试、`Steps` 明细与汇总 `TotalUsage`。 |
| `streamText` | `aisdk.StreamText(ctx, model, opts...)` | `TextStream()` 与 `Parts()`（`iter.Seq2`）、多步工具流、`Result()` 聚合结果。 |
| `generateObject` / `Output.object()` | `aisdk.GenerateObject[T](ctx, model, opts...)` | `OutputModeAuto`：`NativeSchema` → `ToolCall` → `PromptJSON` + JSON 自动修复。 |
| `streamObject` | `aisdk.StreamObject[T](ctx, model, opts...)` | 增量流式解码 `Partials()`（`iter.Seq2[*T, error]`）与最终校验 `Object()`。 |
| `embed` / `embedMany` | `aisdk.Embed` / `aisdk.EmbedMany` | 自动按 `MaxEmbeddingsPerCall()` 分批并支持 `WithMaxParallelCalls` 有界并发。 |
| `rerank` | `aisdk.Rerank` / `aisdk.RerankStrings` | 跨厂商文档与字符串重排，严格校验返回下标与分数。 |
| `tool({ inputSchema, execute })` | `aisdk.NewTool[In, Out](name, desc, fn)` | 自动从结构体标签生成 JSON Schema 并完成强类型参数反序列化。 |
| `LanguageModelV4` / `EmbeddingModelV4` / `RerankingModelV4` | `spec.LanguageModel` / `spec.EmbeddingModel` / `spec.RerankingModel` | 统一 V4 提供商接口（`SpecVersionV4 = "v4"`），在根包 `aisdk` 重导出。 |
| `stopWhen` / `isStepCount`（`stepCountIs`） / `hasToolCall` | `aisdk.WithStopWhen` / `IsStepCount`（`StepCountIs`） / `HasToolCall` | 可组合的多步终止断言，配合 `WithPrepareStep` 动态调整每步参数。 |
| `wrapLanguageModel` | `aisdk.WrapLanguageModel(model, mw...)` | 内置 `DefaultSettingsMiddleware`、`ExtractReasoningMiddleware`、`SimulateStreamingMiddleware`、`ObserveMiddleware`。 |
| `createProviderRegistry` | `aisdk.NewRegistry(opts...)` | 并发安全的 `"provider:model"` 解析（兼容含多冒号的 Ollama 模型名）与模型别名。 |
| `UIMessage` / `convertToModelMessages` | `aisdk.UIMessage` / `aisdk.ConvertToModelMessages` | 多轮对话无损保留文本、思维链签名、工具输入输出与文件块。 |
| `pipeUIMessageStreamToResponse` | `stream.PipeUIMessageStreamToResponse(w, opts...)` | 同时提供 `ToUIMessageStreamHandler`、`PipeTextStreamToResponse`、`NewUIMessageStreamWriter`。 |
| `generateImage` / `generateSpeech` / `transcribe` | `aisdk.GenerateImage` / `GenerateSpeech` / `Transcribe` | 核心编排与 `spec` V4 接口已就绪；各厂商多模态生成适配器规划在后续版本提供。 |

### Provider × 能力矩阵

| Provider 子包 | 接口 / 内置预设 | 文本与流式 | 原生 JSON Schema | 工具调用 | 视觉输入 | PDF | 推理 / 思维链 | 向量嵌入 | 文档重排 |
| --- | --- | :---: | :---: | :---: | :---: | :---: | :---: | :---: | :---: |
| `provider/openai` | Chat Completions（`/v1/chat/completions`）、Responses（`/v1/responses`）、`/v1/embeddings` | 支持 | 支持 | 支持 | 支持 | 支持 | 支持 | 支持 | — |
| `provider/anthropic` | Messages（`/v1/messages`、扩展思考、Prompt 缓存） | 支持 | 支持 | 支持 | 支持 | 支持 | 支持 | — | — |
| `provider/gemini` | `generateContent`、`streamGenerateContent`、`embedContent`、`batchEmbedContents` | 支持 | 支持 | 支持 | 支持 | 支持 | 支持 | 支持 | — |
| `provider/ollama` | 原生 `/api/chat`（NDJSON）、`/api/embed` | 支持 | 支持 | 支持 | 支持 | — | 支持 | 支持 | — |
| `provider/openaicompat` | `OpenRouter`、`OpenCodeGo`、`VLLM`、`LMStudio`、`LlamaCpp` | 支持 | 支持 | 支持 | 支持 | OpenRouter | 支持 | 支持 | — |
| `provider/openaicompat` | `DeepSeek`、`DashScope`、`Moonshot`、`Zhipu`、`SiliconFlow`、自定义 `New` | 支持 | JSON Object / 自动回退 | 支持 | 视预设而定 | — | 支持 | 支持 | — |
| `provider/cohere` | `/v2/rerank` | — | — | — | — | — | — | — | 支持 |
| `provider/jina` | `/v1/rerank`、`/v1/embeddings` | — | — | — | — | — | — | 支持 | 支持 |
| `provider/voyage` | `/v1/rerank`、`/v1/embeddings` | — | — | — | — | — | — | 支持 | 支持 |
| `provider/rerankcompat` | 通用 `/v1/rerank`（`SiliconFlow` BGE/Qwen3、TEI、vLLM） | — | — | — | — | — | — | — | 支持 |

### OpenCode Go

OpenCode Go 支持通过旧版翻译网关（`https://opencode.ai/zen/go/v1`，为保持向后兼容仍作为 `openaicompat.OpenCodeGo()` 的默认地址）或各协议原生推理端点（`https://opencode.ai/inference/go/<protocol>`）调用模型。所有原生推理端点在生成请求上均要求携带 `x-opencode-session` 请求头（配置 `WithSessionHeader(openaicompat.OpenCodeGoSessionHeader)` 或使用 `openaicompat.OpenCodeGoInference()` 即可自动附加）：

| 协议 | Base URL | `aisdk-go` Provider | 代表模型 | 说明 |
| --- | --- | --- | --- | --- |
| `chat-completions` | `https://opencode.ai/inference/go/openai/v1` | `openaicompat.OpenCodeGoInference(...)` | `glm-5.3`、`kimi-k3`、`deepseek-v4-pro`、`deepseek-v4.1-flash`、`minimax-m3.1-flash` | 自动附加 `x-opencode-session`；`minimax-m3.1-flash` 不支持原生 `json_schema`（请使用 `OpenCodeGoChatCapabilities` 或 `OutputModePromptJSON`）。 |
| `messages` | `https://opencode.ai/inference/go/anthropic/v1` | `provider/anthropic` + `WithSessionHeader("x-opencode-session")` | `claude-haiku-5-5`、`qwen3.8-flash`、`qwen3.8-max`、`qwen4-max`、`minimax-m3` | `claude-haiku-5-5` 使用自适应思考（`Thinking{Type: "adaptive", Display: "summarized"}` + `Effort`）并在多步工具调用中无损回传签名思考块；`minimax-m3` 不支持原生 `structured_output`（请使用 `OutputModePromptJSON`）。 |
| `responses` | `https://opencode.ai/inference/go/openai/v1` | `provider/openai`（`.Responses`）+ `WithSessionHeader("x-opencode-session")` | `gpt-5.6-luna`、`gpt-6-luna`、`grok-4.7` | 支持文本生成、流式、多步工具调用与原生 `json_schema`。 |
| `generate-content` | `https://opencode.ai/inference/go/google/v1beta` | `provider/gemini` + `WithSessionHeader("x-opencode-session")` | `gemini-4-argon` | 通过 `x-goog-api-key` 接受 Go Key，并在多步工具调用中保留 `thoughtSignature`。 |
| 旧版翻译网关 | `https://opencode.ai/zen/go/v1` | `openaicompat.OpenCodeGo(...)` | 全部对话模型（网关翻译） | 保留为 `openaicompat.OpenCodeGo()` 的默认地址，避免破坏现有调用方。 |

可使用内置目录辅助函数 `openaicompat.LookupOpenCodeGoModel` 按模型自动选择原生协议与能力配置：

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

### UI Message Stream v1 协议支持

`aisdk-go` 兼容 Vercel AI SDK UI Message Stream v1 服务端协议（`x-vercel-ai-ui-message-stream: v1`），并通过 [`testdata/conformance/verify_uistream.mjs`](testdata/conformance/verify_uistream.mjs) 进行结构校验：

- **响应头：** `Content-Type: text/event-stream`、`Cache-Control: no-cache`、`Connection: keep-alive`、`x-vercel-ai-ui-message-stream: v1`、`x-accel-buffering: no`。
- **支持的事件帧类型：** `start`、`start-step`、`text-start` / `text-delta` / `text-end`、`reasoning-start` / `reasoning-delta` / `reasoning-end`、`tool-input-start` / `tool-input-delta` / `tool-input-available` / `tool-input-error`、`tool-output-available` / `tool-output-error`、`source-url` / `source-document`、`file`、`data-*`、`message-metadata`、`finish-step`、`finish`、`abort`、`error` 以及结束帧 `data: [DONE]`。
- **安全错误脱敏：** 服务端内部与上游错误默认脱敏为 `DefaultUIStreamErrorMessage`（`"An error occurred."`），避免向浏览器客户端泄露原始内部报错文本；需要自定义提示时可注入 `WithUIOnError`。

## 测试你的应用

所有高层函数均接收 `spec.LanguageModel`、`spec.EmbeddingModel` 或 `spec.RerankingModel` 接口，你可以直接使用零依赖的 [`aisdktest`](aisdktest) 包（与 Vercel AI SDK 的 `ai/test` 1:1 对应）在进程内完成确定性单元测试，无需 API Key 或启动 HTTP 服务器：

- **`aisdktest.MockLanguageModel`：** V4 Mock 模型，支持按调用顺序编排 `DoGenerate` / `DoStream` 结果（或自定义回调），并提供并发安全的 `DoGenerateCalls()` / `DoStreamCalls()` 用于断言实际传入的 `CallOptions`。
- **`aisdktest.MockEmbeddingModel` 与 `aisdktest.MockRerankingModel`：** 编排向量嵌入与重排结果并记录全部调用参数。
- **`aisdktest.SimulateStream` 与 `aisdktest.SimulateSeq`：** 支持首包与分片延迟（`WithInitialDelay`、`WithChunkDelay`）的拉取式流模拟，无 goroutine 泄漏，响应 `Close` 与 context 取消。
- **`aisdktest.MockID` 与 `aisdktest.MockValues`：** 确定性 ID 与顺序值生成器，便于编写可复现断言。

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

完整的下游应用单元测试示例见 [`examples/testing-app/assistant_test.go`](examples/testing-app/assistant_test.go)。

若需在不引入任何 Go 依赖的前提下验证真实厂商协议、混沌故障（429 + `Retry-After`、500、畸形 JSON、流中途断连）、模型异常行为（非法工具参数、未知工具、Schema 违规等）、请求日志（Journal）与原生 SSE 透传，`aisdk-go` 还内置了基于 [`aimock`](https://github.com/CopilotKit/aimock) 的跨厂商一致性测试套件（`//go:build aimock`，通过 `make test-aimock` 运行）。

## 同类方案对比与定位

| 方案形态 | 外部依赖 | 环境变量 / HTTP 策略 | 定位与权衡 |
| --- | --- | --- | --- |
| **`aisdk-go`** | **0**（纯标准库） | 零 `os.Getenv`；私有 `*http.Client` + `RequestHook` | 统一 V4 模型/流式/UI Stream 接口，内置泛型 `GenerateObject[T]`、嵌入与 4 套 Rerank 子包，严格显式依赖注入；图像/语音/转写厂商适配器尚未内置。 |
| **官方厂商 Go SDK**（`openai-go`、`anthropic-sdk-go`、`genai`） | 多模块依赖树 | 默认读取环境变量 | 完整覆盖单一厂商全量管理接口（微调、批处理、文件管理等），但各家接口互不兼容，也不包含 `useChat` UI Stream 协议。 |
| **多厂商与 Agent 框架** | 较重第三方依赖图 | 环境变量或框架托管生命周期 | 集成检索增强（RAG）、向量库与遥测能力；体积与耦合度高于专注模型层的轻量零依赖 SDK。 |

## 工程验证与运行时开销

LLM 调用的端到端耗时主要由远端模型推理与网络往返决定，因此 `aisdk-go` 不编造脱离网络的合成吞吐微基准，而是专注于**零依赖体积、受控内存与确定性的流式资源回收**（实测数据见 [`docs/report.md`](docs/report.md)）：

- **外部依赖：** `0` 个运行时依赖、`0` 个测试依赖（[`go.mod`](go.mod) 仅含模块名与 `go 1.26`）。
- **流式取消与连接回收：** 在 `StreamText` / `StreamObject` 循环中提前 `break` 会立即关闭底层 HTTP 响应体（`bodyClosed == 1`），`go test -race` 下 `0` goroutine 泄漏。
- **超大 SSE / NDJSON 行支持与强类型流式错误：** 基于 `bufio.Reader` 的帧读取器可无损解析 `>100 KiB` 的工具参数与 Base64 分片（默认上限 `8 MiB`，可通过 Provider 或单次调用的 `WithMaxStreamLineBytes` / `WithObjectMaxStreamLineBytes` 调整），不受 `bufio.Scanner` 默认 64 KiB 限制；超长行、非法流格式、非流式响应或静默截断均返回 `ErrInvalidResponse`（`*InvalidResponseError`）。
- **哨兵错误分类：** 支持使用 `errors.Is` / `errors.As` 匹配 `ErrAPI`、`ErrRateLimit`、`ErrAuth`、`ErrContextLength`、`ErrContentFilter`、`ErrInvalidRequest`、`ErrMissingSession`、`ErrModelNotFound`、`ErrOverloaded`、`ErrNoObjectGenerated`、`ErrSchemaValidation`、`ErrUnsupportedFeature` 与 `ErrInvalidResponse`。
- **测试覆盖率：** 全部 18 个 `spec/`、`internal/*` 与 `provider/*` 包语句覆盖率达 **80.3%–100.0%**，配有 24 份脱敏 VCR 录制回放磁带、6 平台交叉 `CGO_ENABLED=0 go vet`（`darwin`/`linux`/`windows` × `amd64`/`arm64`）与 AST 合规门禁。

## 文档索引

- [Go 包参考文档（`pkg.go.dev`）](https://pkg.go.dev/github.com/signalridge/aisdk-go)
- [仓库目录结构与 Go 生态布局审计](docs/structure.md)
- [架构与 V4 详细设计规范](docs/design.md)
- [实现范围与测试覆盖报告](docs/report.md)
- [快速上手命令行示例](examples/quickstart/main.go) · [`useChat` UI Message Stream 服务端示例](examples/uistream-server/main.go) · [`aisdktest` 应用测试示例](examples/testing-app/assistant_test.go)
- [贡献指南](CONTRIBUTING.md) · [变更日志](CHANGELOG.md)

## 版本策略与稳定性

`aisdk-go` 遵循[语义化版本（SemVer）](https://semver.org/lang/zh-CN/)与 Go 模块兼容性规范：

- **1.0 前阶段（`v0.x`）：** 当前处于 `v0.x` 演进阶段。Pull Request CI 会针对最新发布的 tag 运行 [`gorelease`](https://pkg.go.dev/golang.org/x/exp/cmd/gorelease) 检查 API 兼容性（`v0.x` 期间给出警告提示，`v1.0.0` 起作为强制门禁）。
- **主版本升级（`v2+`）：** `v1.0.0` 之后的任何破坏性公共 API 变更都将按 Go 模块规范递增模块路径后缀（`github.com/signalridge/aisdk-go/v2`）。
- **不可变 Tag 与 `retract` 撤回策略：** 已发布的 `v*` 标签绝不删除或移动。若某一已发布版本存在严重缺陷，将通过后续补丁版本在 [`go.mod`](go.mod) 中添加 `retract` 指令撤回。

## 参与贡献

欢迎提交 Issue 与 Pull Request。提交信息与 PR 标题请遵循 [Conventional Commits](https://www.conventionalcommits.org/)（`feat:`、`fix:`、`perf:`、`refactor:`、`docs:`、`test:` 等），保持零外部依赖与零 `os.Getenv` 约束，并在提交前运行检查套件：

```bash
make check           # gofmt、CGO_ENABLED=0 go vet、CGO_ENABLED=0 go test
make test-race       # go test -race -cover ./...
make test-aimock     # 跨厂商 aimock 协议一致性套件（-tags=aimock）
make check-cassettes # 校验录制磁带与夹具无密钥、Cookie 或可追踪 ID
make vet-cross       # darwin/linux/windows x amd64/arm64 交叉 CGO_ENABLED=0 go vet
```

完整开发与发布流程说明见 [`CONTRIBUTING.md`](CONTRIBUTING.md)。

## 致谢

公开 API 设计与 UI Message Stream v1 协议遵循 [Vercel AI SDK](https://ai-sdk.dev/) 规范以实现互操作（仅为协议与 API 兼容性声明；`aisdk-go` 是独立的 Go 实现）。

## 许可证

`aisdk-go` 采用 [MIT License](LICENSE-MIT) 与 [Apache License, Version 2.0](LICENSE-APACHE) 双许可证发布（`MIT OR Apache-2.0`），使用者可任选其一。

## 仓库状态

当前处于活跃的 `v0.x` 开发阶段（`go 1.26`，`CGO_ENABLED=0`，零外部依赖）。每次提交均由 CI 在 Go `1.26.x` 与 `1.27.x` 上自动执行代码格式检查、6 平台交叉 `go vet`、`-race` 竞态与回放测试、`bun` UI 流协议一致性验证以及 `gorelease` API 兼容性验证。
