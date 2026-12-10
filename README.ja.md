<div align="center">

<h1>aisdk-go</h1>

<p><strong>依存ゼロの Vercel AI SDK コア Go 移植。1 つの API で複数のモデルを扱い、UI Message Stream v1 サーバーも備えます。</strong></p>

<p>
  <a href="#クイックスタート">クイックスタート</a> ·
  <a href="docs/providers.md">プロバイダー</a> ·
  <a href="docs/design.md">設計</a> ·
  <a href="docs/structure.md">構成</a> ·
  <a href="CHANGELOG.md">変更履歴</a> ·
  <a href="README.md">English</a> ·
  <a href="README.zh.md">简体中文</a> ·
  <strong>日本語</strong>
</p>

<p>
  <img alt="Go 1.26+" src="https://img.shields.io/badge/Go-1.26%2B-00ADD8?logo=go&logoColor=white">
  <img alt="Dependencies: none" src="https://img.shields.io/badge/dependencies-0-brightgreen">
  <img alt="License: MIT OR Apache-2.0" src="https://img.shields.io/badge/license-MIT%20OR%20Apache--2.0-blue">
</p>

</div>

aisdk-go を使うと、Go のバックエンドから OpenAI、Anthropic、Gemini、Ollama、OpenAI 互換サーバーを同じ関数群（`GenerateText`、`StreamText`、`GenerateObject[T]`、`Embed`、`Rerank`）で呼び出し、AI SDK の `useChat` を動かすブラウザへ結果をストリーミングできます。Go 標準ライブラリだけで動き、ベンダー SDK は一切インポートしません。

## 特徴

- **サードパーティモジュールなし。** `go.mod` に `require` はなく、テストも同様です。プロバイダーを import してもベンダー SDK の依存ツリーは入りません。
- **設定は明示的。** ライブラリのコードは `os.Getenv` を呼ばず（AST テストで強制）、`http.DefaultClient` にも触れません。既定の HTTP クライアントはプロキシ環境変数を読まず、クロスオリジンのリダイレクトを拒否し、ホップをまたぐ際に認証ヘッダーを取り除きます。`WithRequestHook` で、リダイレクトを含む各リクエスト URL にエグレスポリシーを適用できます。検査するのは URL であり解決後の IP ではないため、プライベート帯域を遮断したい場合はカスタム dialer と併用してください。
- **ストリームの失敗を隠さない。** プロバイダーの終端マーカーなしで終わったストリームは、黙って途中結果を返さずエラーになります。`range` ループを抜けるか context をキャンセルすると HTTP ボディを閉じます。
- **ツールと構造化出力。** 型付きツール（`NewTool[In, Out]`）は上限付きのマルチステップループで実行されます。`GenerateObject[T]` と `StreamObject[T]` はネイティブ JSON Schema、ツール呼び出し、プロンプトのみの JSON の順に試し、スキーマで検証し、壊れた JSON や途中の JSON にはベストエフォートで修復をかけます。
- **UI Message Stream v1。** `PipeUIMessageStreamToResponse` は AI SDK 5/6 の `useChat` が使う SSE プロトコルを出力し、既定でアップストリームのエラー文をブラウザに見せません。
- **プロバイダー。** OpenAI（Chat、Responses、Embeddings）、Anthropic、Gemini、Ollama、10 個の OpenAI 互換プリセット（OpenRouter、vLLM、LM Studio、llama.cpp、DeepSeek、DashScope、Moonshot、Zhipu、SiliconFlow、OpenCode Go）、および Cohere、Jina、Voyage、汎用 `/v1/rerank` サーバーに対応します。詳細は [docs/providers.md](docs/providers.md) を参照してください。
- **テストしやすい。** `aisdktest` パッケージがモックモデルと再現可能なストリームを提供し、リポジトリには録画済みの VCR カセットと aimock 適合テストも含まれます。

## クイックスタート

**1. インストール。** リポジトリは現在非公開なので、公開プロキシを使わず Git で認証するよう Go に伝えます。

```sh
export GOPRIVATE=github.com/signalridge/*
go get github.com/signalridge/aisdk-go@latest
```

モジュールにはまだタグがないため、`@latest` は main ブランチに解決されます。Go 1.26 以降が必要です。

**2. テキストを生成する。** 認証情報は明示的に渡します。環境変数は読みません。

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

**3. `useChat` フロントエンドを配信する。** ブラウザの `UIMessage` 履歴をデコードし、モデルをストリーミングして、AI SDK プロトコルをそのまま `http.ResponseWriter` に流します。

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

API キー不要のオフラインモードを含む完全なプログラムは [`examples/quickstart`](examples/quickstart/main.go)、[`examples/uistream-server`](examples/uistream-server/main.go)、[`examples/testing-app`](examples/testing-app/assistant_test.go) にあります。

## コア概念

- **モデルはインターフェース。** `spec.LanguageModel`、`spec.EmbeddingModel`、`spec.RerankingModel` が V4 のプロバイダーインターフェースです。プロバイダーがこれらを実装し、トップレベル関数が受け取るので、モックをどこにでも差し込めます。
- **設定構造体ではなくオプション。** 呼び出しは関数オプション（`WithPrompt`、`WithMessages`、`WithTools`、`WithMaxSteps`、`WithStopWhen`、`WithPrepareStep`）で行います。
- **ストリームは `iter.Seq2`。** `StreamText` は `TextStream()` と `Parts()` を返します。途中で止めても接続が解放されるよう `defer Close()` してください。
- **レジストリ。** `NewRegistry` は `"provider:model"` 形式の文字列を解決するので、モデル名を設定から渡せます。
- **ミドルウェア。** `WrapLanguageModel` で、既定設定、推論内容の抽出、ストリーミングのシミュレーション、観測フックを組み合わせられます。
- **型付きエラー。** 失敗は `ErrRateLimit`、`ErrAuth`、`ErrContextLength` などのセンチネルに対応づけられ、`errors.Is` / `errors.As` で判定できます。

## 他の選択肢との比較

- **[Vercel AI SDK](https://ai-sdk.dev/)** は TypeScript のオリジナルです。aisdk-go は関数名と UI Message Stream v1 のワイヤ形式を踏襲しているため、`useChat` フロントエンドを Go バックエンドにつなげられます。バインディングではなく独立した実装で、追従するのはコア API のみです。画像・音声・文字起こしはインターフェースとオーケストレーションまでで、ベンダーアダプターはまだありません。
- **[coder/aisdk-go](https://github.com/coder/aisdk-go)** はより薄いブリッジです。公式の OpenAI、Anthropic、Google の Go SDK のストリームを旧来の AI SDK 4 data stream プロトコルに変換するため、ベンダークライアントとそのエンドポイントをそのまま使えます。aisdk-go はそれらを独自の HTTP プロバイダーに置き換え、テキスト生成、構造化出力、埋め込み、リランク、v1 プロトコルを提供しますが、バッチやファイルなどベンダー固有のエンドポイントは扱いません。
- **公式ベンダー SDK**（`openai-go`、`anthropic-sdk-go`、`genai`）は各ベンダーの API 全体を、ベンダーごとに別のインターフェースで提供します。本ライブラリが包んでいないエンドポイントが必要なときに使ってください。

## ステータス

未リリースで 1.0 より前です。git タグはなく、API は変わる可能性があり、リポジトリは非公開で、メンテナーは 1 人です。既知の不足点: 長い `Retry-After` を尊重せず、単純な接続リセットも再試行しません。成功した非ストリーミング応答ボディにサイズ上限がありません。JSON 修復は、文字列の中に Markdown のコードフェンスを含む出力を壊すことがあります。CI は書式チェック、6 つの OS/アーキテクチャでの `go vet`、race 検出付きテスト、aimock スイート、UI ストリーム検証を実行します。モジュールが公開されタグが付くまで、リリースや pkg.go.dev のバッジは掲載しません。

## ドキュメント

| トピック | リンク |
|---|---|
| プロバイダー、機能マトリクス、AI SDK との名称対応 | [docs/providers.md](docs/providers.md) |
| 設計仕様（V4 インターフェース） | [docs/design.md](docs/design.md) |
| リポジトリ構成 | [docs/structure.md](docs/structure.md) |
| 実装レポート | [docs/report.md](docs/report.md) |
| コントリビュートとリリース手順 | [CONTRIBUTING.md](CONTRIBUTING.md) |

## コントリビューション

コミットメッセージには [Conventional Commits](https://www.conventionalcommits.org/) を使い、2 つの不変条件を守ってください。サードパーティモジュールを入れないこと、ライブラリのコードで `os.Getenv` を呼ばないことです。変更を送る前に `make check` を実行し、ストリーミングやプロバイダーに触れた場合は `make test-race` と `make test-aimock` も実行してください。詳細は [CONTRIBUTING.md](CONTRIBUTING.md) にあります。

## 謝辞

公開 API と UI Message Stream v1 プロトコルは、相互運用のため [Vercel AI SDK](https://ai-sdk.dev/) に従っています（プロトコルと API の互換性のみ。aisdk-go は独立した Go 実装です）。

## ライセンス

[MIT ライセンス](LICENSE-MIT) または [Apache License 2.0](LICENSE-APACHE) のデュアルライセンスで、どちらか一方を選べます。
