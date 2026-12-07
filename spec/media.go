package spec

// ImageOptions carries parameters for ImageModel.DoGenerateImage.
type ImageOptions struct {
	Prompt          string
	N               int
	Size            string
	AspectRatio     string
	Seed            *int64
	Headers         map[string]string
	ProviderOptions ProviderOptions
}

// GeneratedImage holds a single generated image payload.
type GeneratedImage struct {
	Data      []byte `json:"data"`
	MediaType string `json:"mediaType"`
}

// ImageResult is returned by ImageModel.DoGenerateImage.
type ImageResult struct {
	Images           []GeneratedImage `json:"images"`
	Warnings         []Warning        `json:"warnings,omitempty"`
	Response         ResponseMetadata `json:"response,omitempty"`
	ProviderMetadata ProviderMetadata `json:"providerMetadata,omitempty"`
}

// SpeechOptions carries parameters for SpeechModel.DoGenerateSpeech.
type SpeechOptions struct {
	Text            string
	Voice           string
	OutputFormat    string
	Instructions    string
	Speed           *float64
	Language        string
	Headers         map[string]string
	ProviderOptions ProviderOptions
}

// SpeechResult is returned by SpeechModel.DoGenerateSpeech.
type SpeechResult struct {
	Audio            []byte           `json:"audio"`
	MediaType        string           `json:"mediaType"`
	Warnings         []Warning        `json:"warnings,omitempty"`
	Response         ResponseMetadata `json:"response,omitempty"`
	ProviderMetadata ProviderMetadata `json:"providerMetadata,omitempty"`
}

// TranscriptionOptions carries parameters for TranscriptionModel.DoTranscribe.
type TranscriptionOptions struct {
	Audio           []byte
	MediaType       string
	Filename        string
	Language        string
	Prompt          string
	Headers         map[string]string
	ProviderOptions ProviderOptions
}

// TranscriptionSegment is a timed text segment returned by speech transcription.
type TranscriptionSegment struct {
	Text        string  `json:"text"`
	StartSecond float64 `json:"startSecond"`
	EndSecond   float64 `json:"endSecond"`
}

// TranscriptionResult is returned by TranscriptionModel.DoTranscribe.
type TranscriptionResult struct {
	Text             string                 `json:"text"`
	Segments         []TranscriptionSegment `json:"segments,omitempty"`
	Language         string                 `json:"language,omitempty"`
	DurationSeconds  float64                `json:"durationSeconds,omitempty"`
	Warnings         []Warning              `json:"warnings,omitempty"`
	Response         ResponseMetadata       `json:"response,omitempty"`
	ProviderMetadata ProviderMetadata       `json:"providerMetadata,omitempty"`
}
