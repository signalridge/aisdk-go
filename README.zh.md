<div align="center">

<h1>aisdk-go</h1>

<p><strong>纯 Go、无第三方依赖的 Vercel AI SDK 核心移植：一套 API 对接多家模型，并提供 UI Message Stream v1 服务端。</strong></p>

<p>
  <a href="#快速开始">快速开始</a> ·
  <a href="docs/providers.md">模型提供方</a> ·
  <a href="docs/design.md">设计</a> ·
  <a href="docs/structure.md">结构</a> ·
  <a href="CHANGELOG.md">更新日志</a> ·
  <a href="README.md">English</a> ·
  <strong>简体中文</strong> ·
  <a href="README.ja.md">日本語</a>
</p>

<p>
  <img alt="Go 1.26+" src="https://img.shields.io/badge/Go-1.26%2B-00ADD8?logo=go&logoColor=white">
  <img alt="Dependencies: none" src="https://img.shields.io/badge/dependencies-0-brightgreen">
  <img alt="License: MIT OR Apache-2.0" src="https://img.shields.io/badge/license-MIT%20OR%20Apache--2.0-blue">
</p>

</div>

aisdk-go 让 Go 后端通过同一组函数（`GenerateText`、`StreamText`、`GenerateObject[T]`、`Embed`、`Rerank`）调用 OpenAI、Anthropic、Gemini、Ollama 以及 OpenAI 兼容服务，并把结果流式推送给运行 AI SDK `useChat` 的浏览器。它只用 Go 标准库，不引入任何厂商 SDK。

## 特点

- **没有第三方模块。** `go.mod` 中没有 `require`，测试也一样。引入某个 provider 不会带进厂商 SDK 的依赖树。
- **配置显式。** 库代码从不调用 `os.Getenv`（由 AST 测试保证），也不碰 `http.DefaultClient`。默认 HTTP 客户端不读取代理环境变量，默认拒绝跨源重定向，并在跳转时去掉凭据头。`WithRequestHook` 可对每个请求 URL（含重定向）施加出站策略。它检查的是 URL 而不是解析后的 IP，需要拦截内网地址时请搭配自定义 dialer。
- **流出错就报错。** 流在 provider 的结束标记之前中断，会返回错误而不是悄悄交出半截结果。跳出 `range` 循环或取消 context 会立即关闭 HTTP body。
- **工具与结构化输出。** 带类型的工具（`NewTool[In, Out]`）在有上限的多步循环中执行。`GenerateObject[T]` 和 `StreamObject[T]` 依次尝试原生 JSON Schema、工具调用、纯提示 JSON，按 schema 校验，并对残缺或不完整的 JSON 做尽力修复。
- **UI Message Stream v1。** `PipeUIMessageStreamToResponse` 输出 AI SDK 5/6 `useChat` 使用的 SSE 协议，默认不向浏览器暴露上游错误文本。
- **模型提供方。** OpenAI（Chat、Responses、Embeddings）、Anthropic、Gemini、Ollama、十个 OpenAI 兼容预设（OpenRouter、vLLM、LM Studio、llama.cpp、DeepSeek、DashScope、Moonshot、智谱、SiliconFlow、OpenCode Go），以及 Cohere、Jina、Voyage 和通用 `/v1/rerank` 服务。详见 [docs/providers.md](docs/providers.md)。
- **便于测试。** `aisdktest` 包提供 mock 模型和可复现的流；仓库另带录制的 VCR cassette 和 aimock 一致性测试。

## 快速开始

**1. 安装。** 仓库目前是私有的，需要让 Go 跳过公共代理，并通过 Git 认证：

```sh
export GOPRIVATE=github.com/signalridge/*
go get github.com/signalridge/aisdk-go@latest
```

模块还没有打 tag，所以 `@latest` 解析到 main 分支。需要 Go 1.26 或更新版本。

**2. 生成文本。** 凭据显式传入，不会从环境变量读取：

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

**3. 对接 `useChat` 前端。** 解码浏览器发来的 `UIMessage` 历史，流式调用模型，再把 AI SDK 协议直接写入 `http.ResponseWriter`：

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

完整程序（含无需 API key 的离线模式）见 [`examples/quickstart`](examples/quickstart/main.go)、[`examples/uistream-server`](examples/uistream-server/main.go) 和 [`examples/testing-app`](examples/testing-app/assistant_test.go)。

## 核心概念

- **模型是接口。** `spec.LanguageModel`、`spec.EmbeddingModel`、`spec.RerankingModel` 是 V4 provider 接口。各 provider 实现它们，顶层函数接收它们，所以 mock 可以随处替换。
- **用选项，不用配置结构体。** 调用采用函数式选项（`WithPrompt`、`WithMessages`、`WithTools`、`WithMaxSteps`、`WithStopWhen`、`WithPrepareStep`）。
- **流式就是 `iter.Seq2`。** `StreamText` 返回 `TextStream()` 和 `Parts()`；请 `defer Close()`，提前退出时连接才会释放。
- **Registry。** `NewRegistry` 解析 `"provider:model"` 字符串，模型名可以来自配置。
- **中间件。** `WrapLanguageModel` 可组合默认参数、推理内容提取、模拟流式和观测钩子。
- **带类型的错误。** 失败会映射为 `ErrRateLimit`、`ErrAuth`、`ErrContextLength` 等哨兵错误，可配合 `errors.Is` / `errors.As` 使用。

## 与其他方案对比

- **[Vercel AI SDK](https://ai-sdk.dev/)** 是 TypeScript 原版。aisdk-go 沿用它的函数命名和 UI Message Stream v1 线协议，使 `useChat` 前端可以直接对接 Go 后端。它是独立实现而非绑定，只跟进核心 API：图像、语音和转写目前只有接口与编排，还没有厂商适配器。
- **[coder/aisdk-go](https://github.com/coder/aisdk-go)** 是更薄的一层桥接：把官方 OpenAI、Anthropic、Google Go SDK 的流转换为较早的 AI SDK 4 data stream 协议，因此你继续使用厂商客户端及其完整接口。aisdk-go 用自带的 HTTP provider 取代这些客户端，提供文本生成、结构化输出、嵌入、重排序和 v1 协议，但不覆盖批处理、文件等厂商专有接口。
- **官方厂商 SDK**（`openai-go`、`anthropic-sdk-go`、`genai`）覆盖各厂商的全部 API，每家一套接口。需要本库没有封装的接口时请使用它们。

## 状态

尚未发布、1.0 之前：没有 git tag，API 仍可能变化，仓库为私有，目前只有一位维护者。已知不足：重试尚未遵循过长的 `Retry-After`，也不会重试普通的连接重置；成功的非流式响应体没有大小上限；JSON 修复遇到字符串里含 Markdown 代码围栏的输出可能把内容改坏。CI 运行格式检查、六个系统/架构目标的 `go vet`、带 race 检测的测试、aimock 套件和 UI 流校验器。在模块公开并打 tag 之前，这里不放发布版本和 pkg.go.dev 徽章。

## 文档

| 主题 | 链接 |
|---|---|
| 模型提供方、能力矩阵、与 AI SDK 的名称对照 | [docs/providers.md](docs/providers.md) |
| 设计规格（V4 接口） | [docs/design.md](docs/design.md) |
| 仓库结构 | [docs/structure.md](docs/structure.md) |
| 实现报告 | [docs/report.md](docs/report.md) |
| 贡献与发布流程 | [CONTRIBUTING.md](CONTRIBUTING.md) |

## 参与贡献

提交信息请使用 [Conventional Commits](https://www.conventionalcommits.org/)，并守住两条底线：不引入第三方模块，库代码不调用 `os.Getenv`。提交前运行 `make check`；改动流式或 provider 时再运行 `make test-race` 和 `make test-aimock`。详见 [CONTRIBUTING.md](CONTRIBUTING.md)。

## 致谢

公开 API 与 UI Message Stream v1 协议遵循 [Vercel AI SDK](https://ai-sdk.dev/)，以便互操作（仅限协议与 API 兼容；aisdk-go 是独立的 Go 实现）。

## 许可证

以 [MIT 许可证](LICENSE-MIT) 或 [Apache 许可证 2.0 版](LICENSE-APACHE) 双许可，任选其一。
