package spec

import "context"

// SpecVersionV4 identifies the V4 provider specification aligned with ai@7.1.1.
const SpecVersionV4 = "v4"

// ModelCapabilities describes provider/model feature support used by core
// orchestration (e.g., choosing structured-output strategy and emitting warnings).
type ModelCapabilities struct {
	NativeJSONSchema bool // Supports grammar-constrained JSON Schema response format
	JSONObjectMode   bool // Supports generic JSON object mode
	ToolCalling      bool // Supports function/tool definitions
	ForcedToolChoice bool // Supports forcing a specific tool by name
	Vision           bool // Supports image inputs
	PDF              bool // Supports application/pdf file inputs
	Reasoning        bool // Supports native reasoning/thinking output
}

// LanguageModel defines the unified text and streaming generation interface.
type LanguageModel interface {
	SpecVersion() string
	Provider() string
	ModelID() string
	Capabilities() ModelCapabilities

	DoGenerate(ctx context.Context, opts CallOptions) (*GenerateResult, error)
	DoStream(ctx context.Context, opts CallOptions) (*StreamResult, error)
}

// EmbeddingModel defines the unified vector embedding interface.
type EmbeddingModel interface {
	SpecVersion() string
	Provider() string
	ModelID() string
	MaxEmbeddingsPerCall() int
	SupportsParallelCalls() bool

	DoEmbed(ctx context.Context, opts EmbedOptions) (*EmbedResult, error)
}

// RerankingModel defines the unified document reranking interface.
type RerankingModel interface {
	SpecVersion() string
	Provider() string
	ModelID() string

	DoRerank(ctx context.Context, opts RerankOptions) (*RerankResult, error)
}

// ImageModel defines the unified image generation interface.
type ImageModel interface {
	SpecVersion() string
	Provider() string
	ModelID() string
	MaxImagesPerCall() int

	DoGenerateImage(ctx context.Context, opts ImageOptions) (*ImageResult, error)
}

// SpeechModel defines the unified text-to-speech interface.
type SpeechModel interface {
	SpecVersion() string
	Provider() string
	ModelID() string

	DoGenerateSpeech(ctx context.Context, opts SpeechOptions) (*SpeechResult, error)
}

// TranscriptionModel defines the unified speech-to-text interface.
type TranscriptionModel interface {
	SpecVersion() string
	Provider() string
	ModelID() string

	DoTranscribe(ctx context.Context, opts TranscriptionOptions) (*TranscriptionResult, error)
}

// Provider is implemented by every vendor provider client for Registry registration.
// Unsupported modalities return an *UnsupportedFeatureError wrapping ErrUnsupportedFeature.
type Provider interface {
	ProviderID() string
	LanguageModel(modelID string) (LanguageModel, error)
	EmbeddingModel(modelID string) (EmbeddingModel, error)
	RerankingModel(modelID string) (RerankingModel, error)
	ImageModel(modelID string) (ImageModel, error)
	SpeechModel(modelID string) (SpeechModel, error)
	TranscriptionModel(modelID string) (TranscriptionModel, error)
}
