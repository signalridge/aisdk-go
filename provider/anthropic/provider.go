// Package anthropic provides Anthropic Messages API (/v1/messages) models with
// extended thinking, prompt caching, multimodal image/PDF documents, tool use,
// and native JSON Schema structured outputs.
// No environment variables are read; credentials must be supplied via WithAPIKey or WithTokenSource.
package anthropic

import (
	"context"
	"maps"
	"net/http"

	"github.com/signalridge/aisdk-go/internal/httpx"
	"github.com/signalridge/aisdk-go/spec"
)

const (
	DefaultBaseURL    = "https://api.anthropic.com/v1"
	DefaultAPIVersion = "2023-06-01"
	DefaultMaxTokens  = 4096
)

// Option configures an Anthropic Provider.
type Option func(*config)

type config struct {
	apiKey                    string
	tokenSource               httpx.TokenSource
	baseURL                   string
	userAgent                 string
	apiVersion                string
	betaHeaders               []string
	httpClient                *http.Client
	headers                   map[string]string
	requestHook               httpx.RequestHook
	allowCrossOriginRedirects bool
	maxStreamLineBytes        int
	maxResponseBytes          int64
	disableNativeJSON         bool
	sessionHeader             string
	sessionID                 string
}

func WithAPIKey(key string) Option               { return func(c *config) { c.apiKey = key } }
func WithTokenSource(ts spec.TokenSource) Option { return func(c *config) { c.tokenSource = ts } }
func WithBaseURL(url string) Option              { return func(c *config) { c.baseURL = url } }
func WithUserAgent(ua string) Option             { return func(c *config) { c.userAgent = ua } }
func WithAPIVersion(v string) Option             { return func(c *config) { c.apiVersion = v } }

// WithSessionHeader enables sending a per-conversation session ID in header (for
// example, "x-opencode-session" for OpenCode Go) on Messages API requests.
// Precedence: per-call header (aisdk.WithHeaders) > provider client header (WithHeaders)
// > per-call aisdk.WithSessionID > provider-level WithSessionID > per-call CallID
// (shared across multi-step tool loops) > a fresh UUIDv7.
func WithSessionHeader(header string) Option { return func(c *config) { c.sessionHeader = header } }

// WithSessionID sets a provider-level default session ID for WithSessionHeader.
// Because a provider-level ID is shared across all conversations using this Provider
// instance, prefer per-call aisdk.WithSessionID (or automatic per-call UUIDv7 via
// WithSessionHeader alone) when serving multiple independent conversations.
func WithSessionID(id string) Option { return func(c *config) { c.sessionID = id } }
func WithBeta(betas ...string) Option {
	return func(c *config) { c.betaHeaders = append(c.betaHeaders, betas...) }
}
func WithHTTPClient(hc *http.Client) Option { return func(c *config) { c.httpClient = hc } }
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

// WithDisableNativeJSONSchema causes Capabilities().NativeJSONSchema to be false
// so GenerateObject(Auto) falls back to ToolCall (useful for older Claude 3.x models).
func WithDisableNativeJSONSchema(disable bool) Option {
	return func(c *config) { c.disableNativeJSON = disable }
}

// Thinking configures Anthropic extended thinking.
type Thinking struct {
	Type         string `json:"type"` // "enabled", "adaptive", or "disabled"
	BudgetTokens int    `json:"budget_tokens,omitempty"`
	Display      string `json:"display,omitempty"` // "summarized" or "omitted" (adaptive thinking)
}

// CacheControl configures Anthropic prompt caching on messages or content blocks.
type CacheControl struct {
	Type string `json:"type"` // "ephemeral"
	TTL  string `json:"ttl,omitempty"`
}

// CallOptions provides type-safe Anthropic providerOptions.
type CallOptions struct {
	Thinking     *Thinking
	Effort       string // output_config.effort: "low", "medium", "high", "xhigh", "max"
	CacheControl *CacheControl
	Metadata     map[string]any
}

// WithProviderOptions encodes typed Anthropic CallOptions into spec.ProviderOptions.
func WithProviderOptions(o CallOptions) spec.ProviderOptions {
	m := make(map[string]any)
	if o.Thinking != nil {
		m["thinking"] = o.Thinking
	}
	if o.Effort != "" {
		m["effort"] = o.Effort
	}
	if o.CacheControl != nil {
		m["cacheControl"] = o.CacheControl
	}
	if len(o.Metadata) > 0 {
		m["metadata"] = o.Metadata
	}
	return spec.ProviderOptions{"anthropic": m}
}

// Provider implements spec.Provider for Anthropic.
type Provider struct {
	cfg    config
	client *httpx.Client
}

// New constructs an Anthropic Provider.
func New(opts ...Option) *Provider {
	cfg := config{
		baseURL:    DefaultBaseURL,
		apiVersion: DefaultAPIVersion,
	}
	for _, opt := range opts {
		if opt != nil {
			opt(&cfg)
		}
	}
	hdrs := make(map[string]string, len(cfg.headers)+2)
	maps.Copy(hdrs, cfg.headers)
	hdrs["anthropic-version"] = cfg.apiVersion
	if len(cfg.betaHeaders) > 0 {
		joined := ""
		for i, b := range cfg.betaHeaders {
			if i > 0 {
				joined += ","
			}
			joined += b
		}
		hdrs["anthropic-beta"] = joined
	}
	return &Provider{
		cfg: cfg,
		client: httpx.NewClient(httpx.Config{
			HTTPClient:                cfg.httpClient,
			BaseURL:                   cfg.baseURL,
			UserAgent:                 cfg.userAgent,
			Headers:                   hdrs,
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
	return map[string]string{"x-api-key": key}, nil
}

func (p *Provider) ProviderID() string { return "anthropic" }

// Chat returns an Anthropic Messages LanguageModel for modelID.
func (p *Provider) Chat(modelID string) spec.LanguageModel {
	return &messagesModel{
		provider: p,
		modelID:  modelID,
	}
}

func (p *Provider) LanguageModel(modelID string) (spec.LanguageModel, error) {
	return p.Chat(modelID), nil
}

func (p *Provider) EmbeddingModel(modelID string) (spec.EmbeddingModel, error) {
	return nil, &spec.UnsupportedFeatureError{Provider: "anthropic", ModelID: modelID, Feature: "embedding"}
}

func (p *Provider) RerankingModel(modelID string) (spec.RerankingModel, error) {
	return nil, &spec.UnsupportedFeatureError{Provider: "anthropic", ModelID: modelID, Feature: "rerank"}
}

func (p *Provider) ImageModel(modelID string) (spec.ImageModel, error) {
	return nil, &spec.UnsupportedFeatureError{Provider: "anthropic", ModelID: modelID, Feature: "image"}
}

func (p *Provider) SpeechModel(modelID string) (spec.SpeechModel, error) {
	return nil, &spec.UnsupportedFeatureError{Provider: "anthropic", ModelID: modelID, Feature: "speech"}
}

func (p *Provider) TranscriptionModel(modelID string) (spec.TranscriptionModel, error) {
	return nil, &spec.UnsupportedFeatureError{Provider: "anthropic", ModelID: modelID, Feature: "transcription"}
}
