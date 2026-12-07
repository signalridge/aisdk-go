// Package aisdktest provides deterministic, in-process test doubles and helpers
// for unit testing applications built with aisdk-go without starting a network
// server or supplying API keys.
//
// The package mirrors the Vercel AI SDK `ai/test` test kit for the V4 provider
// specification (`spec.SpecVersionV4`) while remaining pure Go with zero
// external dependencies:
//
//   - [MockLanguageModel] implements [spec.LanguageModel] with scripted
//     per-call results or custom callbacks for DoGenerate and DoStream, plus
//     thread-safe capture of every [spec.CallOptions] passed by the SDK.
//   - [MockEmbeddingModel] implements [spec.EmbeddingModel] with scripted
//     embedding batches and captured [spec.EmbedOptions].
//   - [MockRerankingModel] implements [spec.RerankingModel] with scripted
//     rankings and captured [spec.RerankOptions].
//   - [SimulateStream] and [SimulateSeq] produce pull-based, leak-free
//     [spec.StreamResult] and [iter.Seq2] streams with optional initial and
//     inter-chunk delays that honor context cancellation and early close.
//   - [MockID] and [MockValues] supply deterministic sequences of IDs and
//     values for reproducible assertions.
package aisdktest
