// Package aisdktest provides deterministic, in-process test doubles and helpers
// for unit testing applications built with aisdk-go without starting a network
// server or supplying API keys.
//
// The package mirrors the Vercel AI SDK `ai/test` test kit for the V4 provider
// specification (`spec.SpecVersionV4`) while remaining pure Go with zero
// external dependencies:
//
//   - [MockLanguageModel] implements [spec.LanguageModel] (defaults:
//     provider "mock-provider", modelId "mock-model-id", specVersion "v4") with
//     dynamic callbacks, single repeating responses, or per-call scripted slices
//     for DoGenerate and DoStream, plus concurrency-safe deep-cloned capture of
//     every [spec.CallOptions] via [MockLanguageModel.DoGenerateCalls] and
//     [MockLanguageModel.DoStreamCalls].
//   - [MockEmbeddingModel] implements [spec.EmbeddingModel] (defaults matching
//     Vercel MockEmbeddingModelV4: provider "mock-provider", modelId
//     "mock-model-id", maxEmbeddingsPerCall 1, supportsParallelCalls false) with
//     captured [spec.EmbedOptions].
//   - [MockRerankingModel] implements [spec.RerankingModel] (defaults matching
//     Vercel MockRerankingModelV4: provider "mock-provider", modelId
//     "mock-model-id") with captured [spec.RerankOptions].
//   - [SimulateStream] and [SimulateSeq] produce pull-based, leak-free
//     [spec.StreamResult] and [iter.Seq2] streams with optional initial and
//     inter-chunk delays that honor context cancellation and early close.
//   - [MockID] and [MockValues] supply deterministic sequences of IDs and
//     values for reproducible assertions.
//
// # Go-Specific Differences from TypeScript `ai/test`
//
//   - Go has no union types (`result | result[] | fn`), so each mock provides
//     separate configuration axes: a dynamic callback (`DoGenerateFunc` /
//     [WithDoGenerate]), a single repeating response (`DefaultGenerate` /
//     [WithGenerateResponse] / [WithGenerateResult] — matching Vercel's single
//     value semantics), and an ordered per-call list (`GenerateResponses` /
//     [WithGenerateResponses] / [WithGenerateResults] — matching Vercel's array
//     semantics). Unconfigured calls return [ErrNotImplemented].
//   - [spec.LanguageModel] exposes `Capabilities() spec.ModelCapabilities`
//     (defaulting to permissive [DefaultCapabilities]) rather than Vercel's
//     `supportedUrls` map.
//   - [spec.StreamResult] is a single-use pull-based [iter.Seq2] rather than a
//     JS `ReadableStream`; repeating a stream via [WithStreamResponse] with
//     `StreamResponse.Parts` constructs a fresh [SimulateStream] on each call.
//   - [MockRerankingModel] additionally captures `DoRerankCalls()` and supports
//     scripted responses (a superset of Vercel's callback-only `MockRerankingModelV4`).
package aisdktest
