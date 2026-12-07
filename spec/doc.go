// Package spec defines the wire-agnostic V4 provider interfaces
// ([LanguageModel], [EmbeddingModel], [RerankingModel], [ImageModel],
// [SpeechModel], [TranscriptionModel], and [Provider]), multimodal message and
// stream-part representations, transport hooks ([RequestHook], [TokenSource]),
// and typed error structs.
//
// Analogous to `database/sql/driver` in the Go standard library, `spec` imports
// only the Go standard library so both the root `aisdk` orchestration package
// and individual `provider/*` packages depend on `spec` without circular imports.
package spec
