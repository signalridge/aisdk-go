<div align="center">

<h1>aisdk-go</h1>

<p><strong>純 Go 実装・外部依存ゼロの V4 モデル仕様および UI Message Stream v1 プロトコルライブラリ</strong></p>

<p>
  <a href="https://github.com/signalridge/aisdk-go/actions/workflows/ci.yml"><img alt="CI" src="https://img.shields.io/github/actions/workflow/status/signalridge/aisdk-go/ci.yml?branch=main&style=for-the-badge&logo=github&label=CI"></a>&nbsp;
  <a href="https://github.com/signalridge/aisdk-go/releases"><img alt="Release" src="https://img.shields.io/github/v/release/signalridge/aisdk-go?style=for-the-badge&logo=github"></a>&nbsp;
  <a href="https://pkg.go.dev/github.com/signalridge/aisdk-go"><img alt="Go Reference" src="https://img.shields.io/badge/Go-Reference-00ADD8?style=for-the-badge&logo=go&logoColor=white"></a>&nbsp;
  <a href="LICENSE-MIT"><img alt="License" src="https://img.shields.io/badge/License-MIT%20OR%20Apache--2.0-blue?style=for-the-badge"></a>
</p>

[Go リファレンス](https://pkg.go.dev/github.com/signalridge/aisdk-go) ·
[クイックスタート](#クイックスタート) ·
[構造監査](docs/structure.md) ·
[設計仕様](docs/design.md) ·
[リリースノート](CHANGELOG.md)

[English](README.md) · [简体中文](README.zh.md) · **日本語**

</div>

# aisdk-go

`aisdk-go` は、OpenAI、Anthropic、Google Gemini、Ollama、OpenAI 互換のクラウド／ローカル推論サーバー、および埋め込み（Embeddings）・リランキング（Rerank）プロバイダを統一的に扱う、外部依存ゼロ・純 Go（`CGO_ENABLED=0`）の AI SDK です。統一 V4 モデルインターフェース（`LanguageModel`、`EmbeddingModel`、`RerankingModel`）を採用し、Go 1.26 の `iter.Seq2` ストリーミング、ジェネリクスによる `GenerateObject[T]` / `StreamObject[T]` 構造化出力、型安全なマルチステップツール実行、そして `x-vercel-ai-ui-message-stream: v1` SSE プロトコルを、`os.Getenv` の暗黙参照なし・標準ライブラリのみで提供します。

## aisdk-go を使う理由

- **100% Go 標準ライブラリ（`CGO_ENABLED=0`）:** ランタイム・テストともに外部依存ゼロ。`provider/openai` や `provider/anthropic` をインポートしても巨大なサードパーティ SDK ツリーを引き込みません。
- **明示的設定・暗黙のグローバル状態ゼロ:** ライブラリコード内で `os.Getenv` を一切呼ばず（CI の AST 検査で強制）、`http.DefaultClient` も変更しません。クロスオリジンリダイレクトは既定で拒否し（`WithAllowCrossOriginRedirects` で明示許可可能）、全プロバイダが `WithHTTPClient` と送信前検査フック `WithRequestHook` を備え、SSRF 防止やローカル限定通信ポリシーを確実に適用できます。
- **Go 1.26 `iter.Seq2` によるリークのないストリーミング:** `StreamText` と `StreamObject[T]` は標準の `for ... range` ループで消費でき、途中の `break` や `context.Context` キャンセル時に基盤の HTTP レスポンスボディを即座にクローズし、goroutine リークを残しません。
- **堅牢なジェネリック構造化出力:** `GenerateObject[T]` と `StreamObject[T]` はモデルの機能に応じてネイティブ JSON Schema、ツール呼び出しフォールバック、プロンプト JSON モードを自動選択し、コードフェンス除去と構文レベルの JSON 修復（末尾カンマ、シングルクォート、未クォートキー、Python リテラル；途中切れ出力は補完せず拒否）を内蔵します。
- **Vercel AI SDK UI Message Stream v1 プロトコル互換:** `UIMessage`、`ConvertToModelMessages`、`PipeUIMessageStreamToResponse` により、標準の `net/http` ハンドラから `x-vercel-ai-ui-message-stream: v1` SSE ストリームを直接配信できます。
- **生成・埋め込み・リランキングを単一設計で統合:** OpenAI（Chat + Responses + Embeddings）、Anthropic、Gemini、Ollama、10 種の OpenAI 互換プリセット、Cohere、Jina、Voyage AI、汎用 `/v1/rerank` サーバーに対応する 9 個の疎結合プロバイダパッケージを提供。

## インストール

```bash
go get github.com/signalridge/aisdk-go@latest
```

> [!NOTE]
> `github.com/signalridge/aisdk-go` がパブリックリポジトリとして公開されるまでは、パブリックな Go モジュールプロキシとチェックサム DB をバイパスするため `GOPRIVATE` を設定し、`github.com/signalridge` への Git SSH または HTTPS 認証を構成してください。
>
> ```bash
> export GOPRIVATE=github.com/signalridge/*
> go get github.com/signalridge/aisdk-go@latest
> ```

## クイックスタート

プロバイダへ明示的に認証情報を渡し、`GenerateText` を呼び出します。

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

API キー不要のオフラインデモサーバー内蔵サンプルを含む実行可能なプログラムは、[`examples/quickstart`](examples/quickstart/main.go) および [`examples/uistream-server`](examples/uistream-server/main.go) に用意されています。

## コア概念

### 明示的な認証注入と送信前フック `RequestHook`

`aisdk-go` は `OPENAI_API_KEY` や `HTTP_PROXY` などの環境変数を暗黙に読み取りません（デフォルトの専用 `*http.Client` は `Transport.Proxy = nil` を設定します。プロキシが必要な場合は `WithHTTPClient` で独自の `*http.Client` を注入してください）。クロスオリジンリダイレクトは既定で拒否され（プロンプト本文や認証情報の外部流出を防止）、プロバイダ単位で `WithAllowCrossOriginRedirects(true)` を指定した場合のみ許可されます（許可時も後続ホップを含めて認証ヘッダを継続的に除去）。アプリケーションの起動層から `WithAPIKey` や動的な `WithTokenSource`、`WithBaseURL` を注入し、さらに `WithRequestHook` によってネットワーク I/O が発生する直前（HTTP リダイレクトの各ホップで 1 回ずつ）にすべての `*http.Request` を検査・拒否できます（オフライン専用モードでの非ローカル宛先遮断など）。

### リークのない `iter.Seq2` ストリーミング

`StreamText` が返す `*StreamTextResult` は `TextStream()`（`iter.Seq2[string, error]`）と全イベントを含む `Parts()`（`iter.Seq2[aisdk.StreamPart, error]`）を提供します。ループを途中で `break` するか `ctx` をキャンセルすると、HTTP ボディが直ちに閉じられます。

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

### ジェネリック構造化出力（`GenerateObject[T]`）と `Registry`

Go 構造体タグ（`json` と `jsonschema`）から JSON Schema を自動生成し、`"provider:model"` 形式でモデルを解決します。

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
> `GenerateObject[T]` は出力を JSON Schema に対して検証し、トークン上限で途中切れ（`finish=length`）となった応答を `*aisdk.NoObjectGeneratedError` で拒否します。推論モデルでは思考トークンも出力トークン枠を消費するため、`WithObjectMaxOutputTokens` には十分な上限（例: `4096` 以上）を指定してください。

### 型安全なマルチステップツール実行（`NewTool[In, Out]`）

型付き Go 関数をツールとして登録すると、`GenerateText` や `StreamText` が `WithMaxSteps` や `StopCondition`（`IsStepCount` / `StepCountIs`、`HasToolCall`）に従ってマルチステップのツール呼び出しループを自動実行します。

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

### `net/http` から UI Message Stream v1（`useChat`）を配信する

ブラウザから送信された `UIMessage` 履歴を `ConvertToModelMessages` で変換し、`x-vercel-ai-ui-message-stream: v1` 準拠の SSE ストリームを `http.ResponseWriter` へ直接出力します。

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

## 対応機能マトリクス

### Vercel AI SDK マッピング表

| Vercel AI SDK（TypeScript） | `aisdk-go` の対応 API | 備考 |
| --- | --- | --- |
| `generateText` | `aisdk.GenerateText(ctx, model, opts...)` | 単発生成およびマルチステップツールループ、リトライ、`Steps`、合算 `TotalUsage`。 |
| `streamText` | `aisdk.StreamText(ctx, model, opts...)` | `TextStream()` / `Parts()`（`iter.Seq2`）、マルチステップツール、`Result()`。 |
| `generateObject` / `Output.object()` | `aisdk.GenerateObject[T](ctx, model, opts...)` | `OutputModeAuto`: `NativeSchema` → `ToolCall` → `PromptJSON` + JSON 修復。 |
| `streamObject` | `aisdk.StreamObject[T](ctx, model, opts...)` | 逐次デコード `Partials()`（`iter.Seq2[*T, error]`）と最終検証 `Object()`。 |
| `embed` / `embedMany` | `aisdk.Embed` / `aisdk.EmbedMany` | `MaxEmbeddingsPerCall()` に応じた自動バッチ分割と `WithMaxParallelCalls` 並列制御。 |
| `rerank` | `aisdk.Rerank` / `aisdk.RerankStrings` | ベンダー横断のドキュメント／文字列リランキングと結果インデックス検証。 |
| `tool({ inputSchema, execute })` | `aisdk.NewTool[In, Out](name, desc, fn)` | 構造体タグからの JSON Schema リフレクションと型安全な JSON デコード。 |
| `LanguageModelV4` / `EmbeddingModelV4` / `RerankingModelV4` | `spec.LanguageModel` / `spec.EmbeddingModel` / `spec.RerankingModel` | 統一 V4 プロバイダインターフェース（`SpecVersionV4 = "v4"`）、ルート `aisdk` に再エクスポート。 |
| `stopWhen` / `isStepCount`（`stepCountIs`） / `hasToolCall` | `aisdk.WithStopWhen` / `IsStepCount`（`StepCountIs`） / `HasToolCall` | `WithPrepareStep` と組み合わせ可能なマルチステップ終了条件。 |
| `wrapLanguageModel` | `aisdk.WrapLanguageModel(model, mw...)` | `DefaultSettingsMiddleware`、`ExtractReasoningMiddleware`、`SimulateStreamingMiddleware`、`ObserveMiddleware` を同梱。 |
| `createProviderRegistry` | `aisdk.NewRegistry(opts...)` | スレッドセーフな `"provider:model"` 解決（複数コロンを含む Ollama タグ対応）とエイリアス。 |
| `UIMessage` / `convertToModelMessages` | `aisdk.UIMessage` / `aisdk.ConvertToModelMessages` | テキスト、思考署名、ツール入出力、添付ファイルをターン間で保持。 |
| `pipeUIMessageStreamToResponse` | `stream.PipeUIMessageStreamToResponse(w, opts...)` | `ToUIMessageStreamHandler`、`PipeTextStreamToResponse`、`NewUIMessageStreamWriter` も提供。 |
| `generateImage` / `generateSpeech` / `transcribe` | `aisdk.GenerateImage` / `GenerateSpeech` / `Transcribe` | コア呼び出し層と `spec` V4 インターフェースは実装済み（ベンダー実装は今後追加予定）。 |

### プロバイダ × 機能マトリクス

| プロバイダパッケージ | エンドポイント / プリセット | テキスト & ストリーム | ネイティブ JSON Schema | ツール呼び出し | 画像入力 | PDF | 推論 / Thinking | 埋め込み | リランク |
| --- | --- | :---: | :---: | :---: | :---: | :---: | :---: | :---: | :---: |
| `provider/openai` | Chat Completions（`/v1/chat/completions`）、Responses（`/v1/responses`）、`/v1/embeddings` | 対応 | 対応 | 対応 | 対応 | 対応 | 対応 | 対応 | — |
| `provider/anthropic` | Messages（`/v1/messages`、Extended Thinking、プロンプトキャッシュ） | 対応 | 対応 | 対応 | 対応 | 対応 | 対応 | — | — |
| `provider/gemini` | `generateContent`、`streamGenerateContent`、`embedContent`、`batchEmbedContents` | 対応 | 対応 | 対応 | 対応 | 対応 | 対応 | 対応 | — |
| `provider/ollama` | ネイティブ `/api/chat`（NDJSON）、`/api/embed` | 対応 | 対応 | 対応 | 対応 | — | 対応 | 対応 | — |
| `provider/openaicompat` | `OpenRouter`、`OpenCodeGo`、`VLLM`、`LMStudio`、`LlamaCpp` | 対応 | 対応 | 対応 | 対応 | OpenRouter | 対応 | 対応 | — |
| `provider/openaicompat` | `DeepSeek`、`DashScope`、`Moonshot`、`Zhipu`、`SiliconFlow`、カスタム `New` | 対応 | JSON Object / フォールバック | 対応 | プリセットによる | — | 対応 | 対応 | — |
| `provider/cohere` | `/v2/rerank` | — | — | — | — | — | — | — | 対応 |
| `provider/jina` | `/v1/rerank`、`/v1/embeddings` | — | — | — | — | — | — | 対応 | 対応 |
| `provider/voyage` | `/v1/rerank`、`/v1/embeddings` | — | — | — | — | — | — | 対応 | 対応 |
| `provider/rerankcompat` | 汎用 `/v1/rerank`（`SiliconFlow` BGE/Qwen3、TEI、vLLM） | — | — | — | — | — | — | — | 対応 |

### OpenCode Go

OpenCode Go では、従来の変換ゲートウェイ（`https://opencode.ai/zen/go/v1`、後方互換のため `openaicompat.OpenCodeGo()` の既定 URL として維持）に加えて、`https://opencode.ai/inference/go/<protocol>` 配下のモデル別ネイティブエンドポイントを利用できます。ネイティブエンドポイントの生成リクエストにはすべて `x-opencode-session` ヘッダが必須です（`WithSessionHeader(openaicompat.OpenCodeGoSessionHeader)` または `openaicompat.OpenCodeGoInference()` を指定すると自動付与されます）：

| プロトコル | Base URL | `aisdk-go` プロバイダ | 代表モデル | 備考 |
| --- | --- | --- | --- | --- |
| `chat-completions` | `https://opencode.ai/inference/go/openai/v1` | `openaicompat.OpenCodeGoInference(...)` | `glm-5.3`、`kimi-k3`、`deepseek-v4-pro`、`deepseek-v4.1-flash`、`minimax-m3.1-flash` | `x-opencode-session` を自動付与。`minimax-m3.1-flash` はネイティブ `json_schema` 非対応（`OpenCodeGoChatCapabilities` または `OutputModePromptJSON` を使用）。 |
| `messages` | `https://opencode.ai/inference/go/anthropic/v1` | `provider/anthropic` + `WithSessionHeader("x-opencode-session")` | `claude-haiku-5-5`、`qwen3.8-flash`、`qwen3.8-max`、`qwen4-max`、`minimax-m3` | `claude-haiku-5-5` は Adaptive Thinking（`Thinking{Type: "adaptive", Display: "summarized"}` + `Effort`）を使用し、マルチステップツール呼び出し間で署名付き思考ブロックを保持。`minimax-m3` はネイティブ `structured_output` 非対応（`OutputModePromptJSON` を使用）。 |
| `responses` | `https://opencode.ai/inference/go/openai/v1` | `provider/openai`（`.Responses`）+ `WithSessionHeader("x-opencode-session")` | `gpt-5.6-luna`、`gpt-6-luna`、`grok-4.7` | 生成、ストリーム、マルチステップツール呼び出し、ネイティブ `json_schema` に対応。 |
| `generate-content` | `https://opencode.ai/inference/go/google/v1beta` | `provider/gemini` + `WithSessionHeader("x-opencode-session")` | `gemini-4-argon` | `x-goog-api-key` で Go キーを受理し、マルチステップツール呼び出しで `thoughtSignature` を保持。 |
| レガシーゲートウェイ | `https://opencode.ai/zen/go/v1` | `openaicompat.OpenCodeGo(...)` | 全チャットモデル（変換経由） | 既存利用者の互換性を保つため `openaicompat.OpenCodeGo()` の既定値として維持。 |

組み込みカタログの `openaicompat.LookupOpenCodeGoModel` を使うと、モデルごとのネイティブプロトコルと機能を自動選択できます：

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

### UI Message Stream v1 プロトコル

`aisdk-go` は Vercel AI SDK の UI Message Stream v1 サーバープロトコル（`x-vercel-ai-ui-message-stream: v1`）互換であり、[`testdata/conformance/verify_uistream.mjs`](testdata/conformance/verify_uistream.mjs) によってスキーマ検証されています。

- **レスポンスヘッダ:** `Content-Type: text/event-stream`、`Cache-Control: no-cache`、`Connection: keep-alive`、`x-vercel-ai-ui-message-stream: v1`、`x-accel-buffering: no`。
- **対応チャンク種別:** `start`、`start-step`、`text-start` / `text-delta` / `text-end`、`reasoning-start` / `reasoning-delta` / `reasoning-end`、`tool-input-start` / `tool-input-delta` / `tool-input-available` / `tool-input-error`、`tool-output-available` / `tool-output-error`、`source-url` / `source-document`、`file`、`data-*`、`message-metadata`、`finish-step`、`finish`、`abort`、`error`、終端 `data: [DONE]`。
- **安全なエラーマスキング:** 内部や上流のエラー詳細は既定で `DefaultUIStreamErrorMessage`（`"An error occurred."`）にマスクされ、ブラウザへの内部情報漏洩を防ぎます（`WithUIOnError` でカスタマイズ可能）。

## アプリケーションのテスト

すべての高レベル関数は `spec.LanguageModel`、`spec.EmbeddingModel`、`spec.RerankingModel` インターフェースを受け取るため、外部依存ゼロの [`aisdktest`](aisdktest) パッケージ（Vercel AI SDK の `ai/test` と 1:1 対応）を使って、API キーや HTTP サーバーなしで決定論的な単体テストを実行できます。

- **`aisdktest.MockLanguageModel`:** V4 仕様のモックモデル。呼び出し順の `DoGenerate` / `DoStream` 応答スクリプト（またはコールバック）に加え、並行安全な `DoGenerateCalls()` / `DoStreamCalls()` で渡された `CallOptions` を検証できます。
- **`aisdktest.MockEmbeddingModel` / `aisdktest.MockRerankingModel`:** 埋め込みとリランキングの応答スクリプトおよび呼び出し引数の記録。
- **`aisdktest.SimulateStream` / `aisdktest.SimulateSeq`:** 初期遅延・チャンク間遅延（`WithInitialDelay`、`WithChunkDelay`）付きプル型ストリーム。goroutine リークなしで `Close` や context キャンセルに即時応答します。
- **`aisdktest.MockID` / `aisdktest.MockValues`:** 再現可能なテストアサーションのための決定論的 ID・値ジェネレータ。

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

下流アプリケーションでの完全な単体テスト例は [`examples/testing-app/assistant_test.go`](examples/testing-app/assistant_test.go) を参照してください。

Go の外部依存を増やさずに実サーバー準拠のプロトコル、カオス障害（`Retry-After` 付き 429、500、不正 JSON、ストリーム途中切断）、モデル異常挙動（不正ツール引数、未知ツール、スキーマ違反など）、リクエストジャーナル、生 SSE パススルーを検証するため、[`aimock`](https://github.com/CopilotKit/aimock) を使ったオプトインの準拠テストスイート（`//go:build aimock`、`make test-aimock`）も備えています。

## 他アプローチとの比較と位置づけ

| アプローチ | 外部依存 | 環境変数 / HTTP ポリシー | 特徴とトレードオフ |
| --- | --- | --- | --- |
| **`aisdk-go`** | **0**（標準ライブラリのみ） | `os.Getenv` ゼロ、専用 `*http.Client` + `RequestHook` | 統一 V4 モデル／ストリーム／UI Stream インターフェース、ジェネリック `GenerateObject[T]`、埋め込み + 4 種の Rerank パッケージ、厳格な明示的 DI。画像・音声・文字起こしのベンダー実装は今後対応。 |
| **公式ベンダー Go SDK**（`openai-go`、`anthropic-sdk-go`、`genai`） | 複数モジュールの依存ツリー | 既定で環境変数を参照 | ベンダー固有の全管理 API（バッチ、ファインチューニング等）を網羅するが、ベンダーごとに API が異なり `useChat` UI Stream も非搭載。 |
| **マルチプロバイダ / エージェントフレームワーク** | 大きな依存グラフ | 環境変数またはフレームワーク管理 | RAG・ベクターストア・テレメトリを統合したフルスタック構成であり、軽量で外部依存ゼロのモデル SDK よりフットプリントが大きい。 |

## 検証指標とランタイム特性

LLM 呼び出しのレイテンシはモデル推論とネットワーク往復に支配されるため、`aisdk-go` では人工的なマイクロベンチマークの代わりに、**依存ゼロのフットプリント、制限されたメモリ使用量、決定論的なストリーム解放**を重視して検証しています（出典: [`docs/report.md`](docs/report.md)）。

- **外部依存数:** ランタイム依存 `0`、テスト依存 `0`（[`go.mod`](go.mod) はモジュール宣言と `go 1.26` のみ）。
- **ストリーム中断とリソース解放:** `StreamText` / `StreamObject` のループ途中で `break` すると即座に HTTP レスポンスボディを閉じ（`bodyClosed == 1`）、`go test -race` 下で goroutine リーク `0`。
- **大容量 SSE / NDJSON フレームと型付きストリームエラー:** `bufio.Reader` ベースの行読み取りにより、`bufio.Scanner` の 64 KiB 制限を受けることなく `>100 KiB` のツール引数や Base64 チャンクを処理し（既定上限 `8 MiB`、プロバイダまたは呼び出しごとの `WithMaxStreamLineBytes` / `WithObjectMaxStreamLineBytes` で設定可能）、上限超過・不正ストリーム形式・暗黙 EOF 打ち切りを `ErrInvalidResponse`（`*InvalidResponseError`）として返します。
- **センチネルエラー分類:** `errors.Is` / `errors.As` により `ErrAPI`、`ErrRateLimit`、`ErrAuth`、`ErrContextLength`、`ErrContentFilter`、`ErrInvalidRequest`、`ErrMissingSession`、`ErrModelNotFound`、`ErrOverloaded`、`ErrNoObjectGenerated`、`ErrSchemaValidation`、`ErrUnsupportedFeature`、`ErrInvalidResponse` を統一的に判定できます。
- **テストカバレッジ:** 24 個の秘匿化済み VCR カセット、6 環境クロス `CGO_ENABLED=0 go vet`（`darwin`/`linux`/`windows` × `amd64`/`arm64`）、AST 準拠テストにより、全 18 個の `spec/`・`internal/*`・`provider/*` パッケージで **80.3%〜100.0%** のステートメントカバレッジを達成。

## ドキュメント

- [Go パッケージリファレンス（`pkg.go.dev`）](https://pkg.go.dev/github.com/signalridge/aisdk-go)
- [リポジトリ構造・Go エコシステム監査](docs/structure.md)
- [アーキテクチャ・V4 設計仕様書](docs/design.md)
- [実装・カバレッジ検証レポート](docs/report.md)
- [クイックスタート CLI サンプル](examples/quickstart/main.go) · [`useChat` UI Message Stream サーバーサンプル](examples/uistream-server/main.go) · [`aisdktest` アプリテストサンプル](examples/testing-app/assistant_test.go)
- [コントリビューションガイド](CONTRIBUTING.md) · [変更履歴](CHANGELOG.md)

## バージョニングと安定性

`aisdk-go` は[セマンティック バージョニング（SemVer）](https://semver.org/lang/ja/)と Go モジュールの互換性規約に従います。

- **v1.0 未満（`v0.x`）:** 現在は実運用を通じてプロバイダオプションと V4 インターフェースを固めている `v0.x` フェーズです。Pull Request CI では直近のリリースタグに対して [`gorelease`](https://pkg.go.dev/golang.org/x/exp/cmd/gorelease) を実行します（`v0.x` では警告表示、`v1.0.0` 以降は非互換変更で失敗）。
- **メジャーバージョン（`v2+`）:** `v1.0.0` 以降に破壊的な公開 API 変更を行う場合は、Go モジュール規約に従いモジュールパス末尾を更新します（`github.com/signalridge/aisdk-go/v2`）。
- **不変タグと `retract` ポリシー:** 公開済みの `v*` タグを削除・移動することはありません。問題のあるリリースが見つかった場合は、後続のパッチリリースで [`go.mod`](go.mod) に `retract` ディレクティブを追加して撤回します。

## コントリビューション

コントリビューションを歓迎します。コミットメッセージおよび PR タイトルには [Conventional Commits](https://www.conventionalcommits.org/)（`feat:`、`fix:`、`perf:`、`refactor:`、`docs:`、`test:` など）を使用し、外部依存ゼロおよび `os.Getenv` 不使用の原則を維持したうえで、提出前に検証スイートを実行してください。

```bash
make check           # gofmt、CGO_ENABLED=0 go vet、CGO_ENABLED=0 go test
make test-race       # go test -race -cover ./...
make test-aimock     # 全プロバイダ横断 aimock 準拠テスト（-tags=aimock）
make check-cassettes # カセット・フィクスチャに鍵・Cookie・追跡 ID がないことを検証
make vet-cross       # darwin/linux/windows x amd64/arm64 での CGO_ENABLED=0 go vet
```

詳細は [`CONTRIBUTING.md`](CONTRIBUTING.md) を参照してください。

## 謝辞

公開 API 設計および UI Message Stream v1 プロトコルは、相互運用性のために [Vercel AI SDK](https://ai-sdk.dev/) に準拠しています（プロトコルおよび API 互換性の表明のみであり、`aisdk-go` は独立した Go 実装です）。

## ライセンス

`aisdk-go` は [MIT License](LICENSE-MIT) または [Apache License, Version 2.0](LICENSE-APACHE) のデュアルライセンス（`MIT OR Apache-2.0`）で提供されます。

## リポジトリの状態

アクティブな `v0.x` 開発段階（`go 1.26`、`CGO_ENABLED=0`、外部依存ゼロ）です。すべての変更に対して、CI が Go `1.26.x` および `1.27.x` でフォーマット、6 環境クロス `go vet`、`-race` 単体／リプレイ／準拠テスト、`bun` による UI ストリーム準拠検証、および `gorelease` API 互換性チェックを自動実行します。
