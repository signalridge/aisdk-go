// Package gemini provides Google Gemini API models (generateContent, streamGenerateContent,
// embedContent, batchEmbedContents) with schema sanitization, thinkingConfig, safety
// content-filter mapping, and inline multimodal image/PDF support.
// No environment variables are read; credentials must be supplied via WithAPIKey or WithTokenSource.
package gemini

import (
	"context"
	"maps"
	"net/http"
	"strings"

	"github.com/signalridge/aisdk-go/internal/httpx"
	"github.com/signalridge/aisdk-go/spec"
)

const DefaultBaseURL = "https://generativelanguage.googleapis.com/v1beta"

// Option configures a Gemini Provider.
type Option func(*config)

type config struct {
	apiKey                    string
	tokenSource               httpx.TokenSource
	baseURL                   string
	userAgent                 string
	httpClient                *http.Client
	headers                   map[string]string
	requestHook               httpx.RequestHook
	allowCrossOriginRedirects bool
	maxStreamLineBytes        int
	maxResponseBytes          int64
	useLegacyResponseSchema   bool
	sessionHeader             string
	sessionID                 string
}

func WithAPIKey(key string) Option               { return func(c *config) { c.apiKey = key } }
func WithTokenSource(ts spec.TokenSource) Option { return func(c *config) { c.tokenSource = ts } }
func WithBaseURL(url string) Option              { return func(c *config) { c.baseURL = url } }
func WithUserAgent(ua string) Option             { return func(c *config) { c.userAgent = ua } }
func WithHTTPClient(hc *http.Client) Option      { return func(c *config) { c.httpClient = hc } }

// WithSessionHeader enables sending a per-conversation session ID in header (for
// example, "x-opencode-session" for OpenCode Go) on generateContent and
// streamGenerateContent requests; embeddings never send the session header.
// Precedence: per-call header (aisdk.WithHeaders) > provider client header (WithHeaders)
// > per-call aisdk.WithSessionID > provider-level WithSessionID > per-call CallID
// (shared across multi-step tool loops) > a fresh UUIDv7.
func WithSessionHeader(header string) Option { return func(c *config) { c.sessionHeader = header } }

// WithSessionID sets a provider-level default session ID for WithSessionHeader.
// Because a provider-level ID is shared across all conversations using this Provider
// instance, prefer per-call aisdk.WithSessionID (or automatic per-call UUIDv7 via
// WithSessionHeader alone) when serving multiple independent conversations.
func WithSessionID(id string) Option { return func(c *config) { c.sessionID = id } }
func WithRequestHook(hook spec.RequestHook) Option {
	return func(c *config) { c.requestHook = hook }
}

// WithAllowCrossOriginRedirects permits following redirects to a different origin.
// By default cross-origin redirects are refused; when enabled, sensitive credentials
// are still stripped stickily across all subsequent hops.
func WithAllowCrossOriginRedirects(allow bool) Option {
	return func(c *config) { c.allowCrossOriginRedirects = allow }
}

// WithMaxStreamLineBytes configures the maximum SSE line/event length in bytes
// (<= 0 uses the 8 MiB default).
func WithMaxStreamLineBytes(n int) Option {
	return func(c *config) { c.maxStreamLineBytes = n }
}

// WithMaxResponseBytes caps the size of a successful non-stream response body
// (<= 0 uses the 64 MiB default); larger bodies fail with an InvalidResponseError.
func WithMaxResponseBytes(n int64) Option {
	return func(c *config) { c.maxResponseBytes = n }
}
func WithHeaders(headers map[string]string) Option {
	return func(c *config) {
		if c.headers == nil {
			c.headers = make(map[string]string, len(headers))
		}
		maps.Copy(c.headers, headers)
	}
}

// WithUseLegacyResponseSchema emits generationConfig.responseSchema instead of responseJsonSchema.
func WithUseLegacyResponseSchema(legacy bool) Option {
	return func(c *config) { c.useLegacyResponseSchema = legacy }
}

// ThinkingConfig configures Gemini reasoning/thinking behavior.
type ThinkingConfig struct {
	ThinkingBudget  *int   `json:"thinkingBudget,omitempty"`
	ThinkingLevel   string `json:"thinkingLevel,omitempty"`
	IncludeThoughts *bool  `json:"includeThoughts,omitempty"`
}

// SafetySetting configures a Gemini harm category threshold.
type SafetySetting struct {
	Category  string `json:"category"`
	Threshold string `json:"threshold"`
}

// CallOptions provides type-safe Gemini providerOptions.
type CallOptions struct {
	ThinkingConfig *ThinkingConfig
	SafetySettings []SafetySetting
	CachedContent  string
}

// WithProviderOptions encodes typed Gemini CallOptions into spec.ProviderOptions.
func WithProviderOptions(o CallOptions) spec.ProviderOptions {
	m := make(map[string]any)
	if o.ThinkingConfig != nil {
		m["thinkingConfig"] = o.ThinkingConfig
	}
	if len(o.SafetySettings) > 0 {
		m["safetySettings"] = o.SafetySettings
	}
	if o.CachedContent != "" {
		m["cachedContent"] = o.CachedContent
	}
	return spec.ProviderOptions{"gemini": m}
}

// Provider implements spec.Provider for Google Gemini.
type Provider struct {
	cfg    config
	client *httpx.Client
}

// New creates a Google Gemini Provider.
func New(opts ...Option) *Provider {
	cfg := config{baseURL: DefaultBaseURL}
	for _, opt := range opts {
		if opt != nil {
			opt(&cfg)
		}
	}
	return &Provider{
		cfg: cfg,
		client: httpx.NewClient(httpx.Config{
			HTTPClient:                cfg.httpClient,
			BaseURL:                   cfg.baseURL,
			UserAgent:                 cfg.userAgent,
			Headers:                   cfg.headers,
			RequestHook:               cfg.requestHook,
			AllowCrossOriginRedirects: cfg.allowCrossOriginRedirects,
			MaxStreamLineBytes:        cfg.maxStreamLineBytes,
			MaxResponseBytes:          cfg.maxResponseBytes,
		}),
	}
}

func (p *Provider) authHeaders(ctx context.Context) (map[string]string, error) {
	key := p.cfg.apiKey
	if p.cfg.tokenSource != nil {
		var err error
		key, err = p.cfg.tokenSource(ctx)
		if err != nil {
			return nil, err
		}
	}
	if key == "" {
		return nil, nil
	}
	// Pass API key via x-goog-api-key header rather than URL query string.
	return map[string]string{"x-goog-api-key": key}, nil
}

func modelPath(modelID string) string {
	if strings.HasPrefix(modelID, "models/") {
		return modelID
	}
	return "models/" + modelID
}

func (p *Provider) ProviderID() string { return "gemini" }

func (p *Provider) Chat(modelID string) spec.LanguageModel {
	return &chatModel{provider: p, modelID: modelID}
}

func (p *Provider) Embedding(modelID string) spec.EmbeddingModel {
	return &embedModel{provider: p, modelID: modelID}
}

func (p *Provider) LanguageModel(modelID string) (spec.LanguageModel, error) {
	return p.Chat(modelID), nil
}

func (p *Provider) EmbeddingModel(modelID string) (spec.EmbeddingModel, error) {
	return p.Embedding(modelID), nil
}

func (p *Provider) RerankingModel(modelID string) (spec.RerankingModel, error) {
	return nil, &spec.UnsupportedFeatureError{Provider: "gemini", ModelID: modelID, Feature: "rerank"}
}

func (p *Provider) ImageModel(modelID string) (spec.ImageModel, error) {
	return nil, &spec.UnsupportedFeatureError{Provider: "gemini", ModelID: modelID, Feature: "image"}
}

func (p *Provider) SpeechModel(modelID string) (spec.SpeechModel, error) {
	return nil, &spec.UnsupportedFeatureError{Provider: "gemini", ModelID: modelID, Feature: "speech"}
}

func (p *Provider) TranscriptionModel(modelID string) (spec.TranscriptionModel, error) {
	return nil, &spec.UnsupportedFeatureError{Provider: "gemini", ModelID: modelID, Feature: "transcription"}
}
