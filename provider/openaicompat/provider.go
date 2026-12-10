// Package openaicompat provides a configurable OpenAI-compatible provider plus
// built-in presets (DeepSeek, DashScope/Qwen, Moonshot/Kimi, Zhipu, SiliconFlow,
// OpenRouter, OpenCode Go, vLLM, LM Studio, llama.cpp).
// No environment variables are read; credentials must be supplied explicitly via options.
package openaicompat

import (
	"context"
	"maps"
	"net/http"

	"github.com/signalridge/aisdk-go/internal/httpx"
	"github.com/signalridge/aisdk-go/internal/openaiwire"
	"github.com/signalridge/aisdk-go/spec"
)

// Option configures an OpenAI-compatible Provider.
type Option func(*config)

type config struct {
	name                      string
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
	capabilities              spec.ModelCapabilities
	includeStreamUsage        bool
	maxTokensField            string
	sessionHeader             string
	sessionID                 string
}

func WithName(name string) Option                { return func(c *config) { c.name = name } }
func WithAPIKey(key string) Option               { return func(c *config) { c.apiKey = key } }
func WithTokenSource(ts spec.TokenSource) Option { return func(c *config) { c.tokenSource = ts } }
func WithBaseURL(url string) Option              { return func(c *config) { c.baseURL = url } }
func WithUserAgent(ua string) Option             { return func(c *config) { c.userAgent = ua } }
func WithHTTPClient(hc *http.Client) Option      { return func(c *config) { c.httpClient = hc } }

// WithSessionHeader enables sending a per-conversation session ID in header (for
// example, "x-opencode-session" for OpenCode Go) on chat completion requests;
// embeddings never send the session header.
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
func WithCapabilities(caps spec.ModelCapabilities) Option {
	return func(c *config) { c.capabilities = caps }
}
func WithIncludeStreamUsage(enable bool) Option {
	return func(c *config) { c.includeStreamUsage = enable }
}
func WithMaxTokensField(field string) Option {
	return func(c *config) { c.maxTokensField = field }
}
func WithHeaders(headers map[string]string) Option {
	return func(c *config) {
		if c.headers == nil {
			c.headers = make(map[string]string, len(headers))
		}
		maps.Copy(c.headers, headers)
	}
}

// WithReferer sets the HTTP-Referer header (commonly used by OpenRouter).
func WithReferer(referer string) Option {
	return WithHeaders(map[string]string{"HTTP-Referer": referer})
}

// WithTitle sets the X-Title header (commonly used by OpenRouter).
func WithTitle(title string) Option {
	return WithHeaders(map[string]string{"X-Title": title})
}

// Provider implements spec.Provider for any OpenAI-compatible endpoint.
type Provider struct {
	cfg    config
	client *httpx.Client
}

// New constructs a custom OpenAI-compatible Provider.
// Unknown/custom endpoints conservatively default to NativeJSONSchema=false,
// JSONObjectMode=false, ForcedToolChoice=false so GenerateObject(Auto) falls back
// safely to PromptJSON + jsonrepair unless capabilities are explicitly enabled.
func New(opts ...Option) *Provider {
	cfg := config{
		name:               "openaicompat",
		includeStreamUsage: true,
		maxTokensField:     "max_tokens",
		capabilities: spec.ModelCapabilities{
			NativeJSONSchema: false,
			JSONObjectMode:   false,
			ToolCalling:      true,
			ForcedToolChoice: false,
			Vision:           true,
			PDF:              false,
			Reasoning:        true,
		},
	}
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

// BaseURL returns the configured endpoint base URL.
func (p *Provider) BaseURL() string { return p.client.BaseURL() }

// Capabilities returns the provider's default model capabilities.
func (p *Provider) Capabilities() spec.ModelCapabilities { return p.cfg.capabilities }

func (p *Provider) ProviderID() string { return p.cfg.name }

// Chat returns a Chat Completions LanguageModel for modelID.
func (p *Provider) Chat(modelID string) spec.LanguageModel {
	return openaiwire.NewChatModel(openaiwire.ChatConfig{
		ProviderName:       p.cfg.name,
		ProviderNamespace:  p.cfg.name,
		ModelID:            modelID,
		Client:             p.client,
		Capabilities:       p.cfg.capabilities,
		IncludeStreamUsage: p.cfg.includeStreamUsage,
		MaxTokensField:     p.cfg.maxTokensField,
		SessionHeader:      p.cfg.sessionHeader,
		DefaultSessionID:   p.cfg.sessionID,
		AuthHeaders:        p.authHeaders,
	})
}

// Embedding returns an OpenAI-compatible EmbeddingModel for modelID.
func (p *Provider) Embedding(modelID string) spec.EmbeddingModel {
	return openaiwire.NewEmbeddingModel(openaiwire.EmbedConfig{
		ProviderName:          p.cfg.name,
		ModelID:               modelID,
		Client:                p.client,
		MaxEmbeddingsPerCall:  512,
		SupportsParallelCalls: true,
		AuthHeaders:           p.authHeaders,
	})
}

func (p *Provider) LanguageModel(modelID string) (spec.LanguageModel, error) {
	return p.Chat(modelID), nil
}

func (p *Provider) EmbeddingModel(modelID string) (spec.EmbeddingModel, error) {
	return p.Embedding(modelID), nil
}

func (p *Provider) RerankingModel(modelID string) (spec.RerankingModel, error) {
	return nil, &spec.UnsupportedFeatureError{Provider: p.cfg.name, ModelID: modelID, Feature: "rerank"}
}

func (p *Provider) ImageModel(modelID string) (spec.ImageModel, error) {
	return nil, &spec.UnsupportedFeatureError{Provider: p.cfg.name, ModelID: modelID, Feature: "image"}
}

func (p *Provider) SpeechModel(modelID string) (spec.SpeechModel, error) {
	return nil, &spec.UnsupportedFeatureError{Provider: p.cfg.name, ModelID: modelID, Feature: "speech"}
}

func (p *Provider) TranscriptionModel(modelID string) (spec.TranscriptionModel, error) {
	return nil, &spec.UnsupportedFeatureError{Provider: p.cfg.name, ModelID: modelID, Feature: "transcription"}
}
