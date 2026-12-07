package aisdk

import (
	"context"
	"fmt"
	"maps"

	"github.com/signalridge/aisdk-go/spec"
)

type imageConfig struct {
	n               int
	size            string
	aspectRatio     string
	seed            *int64
	headers         map[string]string
	providerOptions spec.ProviderOptions
	retryPolicy     RetryPolicy
}

// ImageOption configures GenerateImage.
type ImageOption func(*imageConfig)

func WithImageCount(n int) ImageOption           { return func(c *imageConfig) { c.n = n } }
func WithImageSize(size string) ImageOption      { return func(c *imageConfig) { c.size = size } }
func WithImageAspectRatio(ar string) ImageOption { return func(c *imageConfig) { c.aspectRatio = ar } }
func WithImageSeed(seed int64) ImageOption       { return func(c *imageConfig) { c.seed = &seed } }
func WithImageRetryPolicy(p RetryPolicy) ImageOption {
	return func(c *imageConfig) { c.retryPolicy = p }
}
func WithImageHeaders(h map[string]string) ImageOption {
	return func(c *imageConfig) {
		if c.headers == nil {
			c.headers = make(map[string]string, len(h))
		}
		maps.Copy(c.headers, h)
	}
}
func WithImageProviderOptions(o spec.ProviderOptions) ImageOption {
	return func(c *imageConfig) { c.providerOptions.Merge(o) }
}

// GenerateImage generates one or more images using a spec.ImageModel.
func GenerateImage(ctx context.Context, model spec.ImageModel, prompt string, opts ...ImageOption) (*spec.ImageResult, error) {
	if model == nil {
		return nil, fmt.Errorf("aisdk: nil image model: %w", spec.ErrInvalidRequest)
	}
	cfg := imageConfig{n: 1, retryPolicy: DefaultRetryPolicy()}
	for _, opt := range opts {
		if opt != nil {
			opt(&cfg)
		}
	}
	return doWithRetry(ctx, cfg.retryPolicy, model.Provider(), model.ModelID(), func(ctx context.Context) (*spec.ImageResult, error) {
		return model.DoGenerateImage(ctx, spec.ImageOptions{
			Prompt:          prompt,
			N:               cfg.n,
			Size:            cfg.size,
			AspectRatio:     cfg.aspectRatio,
			Seed:            cfg.seed,
			Headers:         cfg.headers,
			ProviderOptions: cfg.providerOptions.Clone(),
		})
	})
}

type speechConfig struct {
	voice           string
	outputFormat    string
	instructions    string
	speed           *float64
	language        string
	headers         map[string]string
	providerOptions spec.ProviderOptions
	retryPolicy     RetryPolicy
}

// SpeechOption configures GenerateSpeech.
type SpeechOption func(*speechConfig)

func WithSpeechVoice(v string) SpeechOption { return func(c *speechConfig) { c.voice = v } }
func WithSpeechOutputFormat(f string) SpeechOption {
	return func(c *speechConfig) { c.outputFormat = f }
}
func WithSpeechInstructions(s string) SpeechOption {
	return func(c *speechConfig) { c.instructions = s }
}
func WithSpeechSpeed(s float64) SpeechOption      { return func(c *speechConfig) { c.speed = &s } }
func WithSpeechLanguage(lang string) SpeechOption { return func(c *speechConfig) { c.language = lang } }
func WithSpeechRetryPolicy(p RetryPolicy) SpeechOption {
	return func(c *speechConfig) { c.retryPolicy = p }
}
func WithSpeechHeaders(h map[string]string) SpeechOption {
	return func(c *speechConfig) {
		if c.headers == nil {
			c.headers = make(map[string]string, len(h))
		}
		maps.Copy(c.headers, h)
	}
}
func WithSpeechProviderOptions(o spec.ProviderOptions) SpeechOption {
	return func(c *speechConfig) { c.providerOptions.Merge(o) }
}

// GenerateSpeech synthesizes speech audio using a spec.SpeechModel.
func GenerateSpeech(ctx context.Context, model spec.SpeechModel, text string, opts ...SpeechOption) (*spec.SpeechResult, error) {
	if model == nil {
		return nil, fmt.Errorf("aisdk: nil speech model: %w", spec.ErrInvalidRequest)
	}
	cfg := speechConfig{retryPolicy: DefaultRetryPolicy()}
	for _, opt := range opts {
		if opt != nil {
			opt(&cfg)
		}
	}
	return doWithRetry(ctx, cfg.retryPolicy, model.Provider(), model.ModelID(), func(ctx context.Context) (*spec.SpeechResult, error) {
		return model.DoGenerateSpeech(ctx, spec.SpeechOptions{
			Text:            text,
			Voice:           cfg.voice,
			OutputFormat:    cfg.outputFormat,
			Instructions:    cfg.instructions,
			Speed:           cfg.speed,
			Language:        cfg.language,
			Headers:         cfg.headers,
			ProviderOptions: cfg.providerOptions.Clone(),
		})
	})
}

type transcriptionConfig struct {
	filename        string
	language        string
	prompt          string
	headers         map[string]string
	providerOptions spec.ProviderOptions
	retryPolicy     RetryPolicy
}

// TranscriptionOption configures Transcribe.
type TranscriptionOption func(*transcriptionConfig)

func WithTranscriptionFilename(f string) TranscriptionOption {
	return func(c *transcriptionConfig) { c.filename = f }
}
func WithTranscriptionLanguage(l string) TranscriptionOption {
	return func(c *transcriptionConfig) { c.language = l }
}
func WithTranscriptionPrompt(p string) TranscriptionOption {
	return func(c *transcriptionConfig) { c.prompt = p }
}
func WithTranscriptionRetryPolicy(p RetryPolicy) TranscriptionOption {
	return func(c *transcriptionConfig) { c.retryPolicy = p }
}
func WithTranscriptionHeaders(h map[string]string) TranscriptionOption {
	return func(c *transcriptionConfig) {
		if c.headers == nil {
			c.headers = make(map[string]string, len(h))
		}
		maps.Copy(c.headers, h)
	}
}
func WithTranscriptionProviderOptions(o spec.ProviderOptions) TranscriptionOption {
	return func(c *transcriptionConfig) { c.providerOptions.Merge(o) }
}

// Transcribe converts audio bytes into text using a spec.TranscriptionModel.
func Transcribe(ctx context.Context, model spec.TranscriptionModel, audio []byte, mediaType string, opts ...TranscriptionOption) (*spec.TranscriptionResult, error) {
	if model == nil {
		return nil, fmt.Errorf("aisdk: nil transcription model: %w", spec.ErrInvalidRequest)
	}
	cfg := transcriptionConfig{retryPolicy: DefaultRetryPolicy()}
	for _, opt := range opts {
		if opt != nil {
			opt(&cfg)
		}
	}
	return doWithRetry(ctx, cfg.retryPolicy, model.Provider(), model.ModelID(), func(ctx context.Context) (*spec.TranscriptionResult, error) {
		return model.DoTranscribe(ctx, spec.TranscriptionOptions{
			Audio:           audio,
			MediaType:       mediaType,
			Filename:        cfg.filename,
			Language:        cfg.language,
			Prompt:          cfg.prompt,
			Headers:         cfg.headers,
			ProviderOptions: cfg.providerOptions.Clone(),
		})
	})
}
