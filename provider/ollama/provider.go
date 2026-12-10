// Package ollama provides native Ollama API models (/api/chat with NDJSON streaming,
// native JSON Schema format enforcement, think & keep_alive options, and /api/embed
// with truncate & dimensions).
// No environment variables are read; configuration is supplied explicitly via options.
package ollama

import (
	"context"
	"maps"
	"net/http"

	"github.com/signalridge/aisdk-go/internal/httpx"
	"github.com/signalridge/aisdk-go/spec"
)

const DefaultBaseURL = "http://localhost:11434"

// Option configures an Ollama Provider.
type Option func(*config)

type config struct {
	baseURL                   string
	userAgent                 string
	apiKey                    string
	tokenSource               httpx.TokenSource
	httpClient                *http.Client
	headers                   map[string]string
	requestHook               httpx.RequestHook
	allowCrossOriginRedirects bool
	maxStreamLineBytes        int
	maxResponseBytes          int64
	keepAlive                 string
}

func WithBaseURL(url string) Option              { return func(c *config) { c.baseURL = url } }
func WithUserAgent(ua string) Option             { return func(c *config) { c.userAgent = ua } }
func WithAPIKey(key string) Option               { return func(c *config) { c.apiKey = key } }
func WithTokenSource(ts spec.TokenSource) Option { return func(c *config) { c.tokenSource = ts } }
func WithHTTPClient(hc *http.Client) Option      { return func(c *config) { c.httpClient = hc } }
func WithKeepAlive(ka string) Option             { return func(c *config) { c.keepAlive = ka } }
func WithRequestHook(hook spec.RequestHook) Option {
	return func(c *config) { c.requestHook = hook }
}

// WithAllowCrossOriginRedirects permits following redirects to a different origin.
// By default cross-origin redirects are refused; when enabled, sensitive credentials
// are still stripped stickily across all subsequent hops.
func WithAllowCrossOriginRedirects(allow bool) Option {
	return func(c *config) { c.allowCrossOriginRedirects = allow }
}

// WithMaxStreamLineBytes configures the maximum NDJSON line length in bytes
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

// CallOptions provides type-safe Ollama providerOptions.
type CallOptions struct {
	Think     any            // bool or string ("low", "medium", "high")
	KeepAlive string         // e.g. "5m", "0"
	NumCtx    *int           // Ollama options.num_ctx
	Options   map[string]any // Additional raw Ollama model options
}

// WithProviderOptions encodes typed Ollama CallOptions into spec.ProviderOptions.
func WithProviderOptions(o CallOptions) spec.ProviderOptions {
	m := make(map[string]any)
	if o.Think != nil {
		m["think"] = o.Think
	}
	if o.KeepAlive != "" {
		m["keepAlive"] = o.KeepAlive
	}
	if o.NumCtx != nil {
		m["numCtx"] = *o.NumCtx
	}
	if len(o.Options) > 0 {
		m["options"] = o.Options
	}
	return spec.ProviderOptions{"ollama": m}
}

// Provider implements spec.Provider for native Ollama APIs.
type Provider struct {
	cfg    config
	client *httpx.Client
}

// New constructs an Ollama Provider targeting DefaultBaseURL (http://localhost:11434) unless overridden.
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
	token := p.cfg.apiKey
	if p.cfg.tokenSource != nil {
		var err error
		token, err = p.cfg.tokenSource(ctx)
		if err != nil {
			return nil, err
		}
	}
	if token == "" {
		return nil, nil
	}
	return map[string]string{"Authorization": "Bearer " + token}, nil
}

func (p *Provider) ProviderID() string { return "ollama" }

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
	return nil, &spec.UnsupportedFeatureError{Provider: "ollama", ModelID: modelID, Feature: "rerank"}
}

func (p *Provider) ImageModel(modelID string) (spec.ImageModel, error) {
	return nil, &spec.UnsupportedFeatureError{Provider: "ollama", ModelID: modelID, Feature: "image"}
}

func (p *Provider) SpeechModel(modelID string) (spec.SpeechModel, error) {
	return nil, &spec.UnsupportedFeatureError{Provider: "ollama", ModelID: modelID, Feature: "speech"}
}

func (p *Provider) TranscriptionModel(modelID string) (spec.TranscriptionModel, error) {
	return nil, &spec.UnsupportedFeatureError{Provider: "ollama", ModelID: modelID, Feature: "transcription"}
}
