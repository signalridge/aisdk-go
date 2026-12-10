// Package openai provides OpenAI Chat Completions, Responses API, and Embeddings models.
// No environment variables are read; credentials must be supplied via WithAPIKey or WithTokenSource.
package openai

import (
	"context"
	"maps"
	"net/http"

	"github.com/signalridge/aisdk-go/internal/httpx"
	"github.com/signalridge/aisdk-go/internal/openaiwire"
	"github.com/signalridge/aisdk-go/spec"
)

const DefaultBaseURL = "https://api.openai.com/v1"

// Option configures an OpenAI Provider.
type Option func(*config)

type config struct {
	apiKey                    string
	tokenSource               httpx.TokenSource
	baseURL                   string
	userAgent                 string
	organization              string
	project                   string
	httpClient                *http.Client
	headers                   map[string]string
	requestHook               httpx.RequestHook
	allowCrossOriginRedirects bool
	maxStreamLineBytes        int
	maxResponseBytes          int64
	useResponses              bool
	sessionHeader             string
	sessionID                 string
}

func WithAPIKey(key string) Option               { return func(c *config) { c.apiKey = key } }
func WithTokenSource(ts spec.TokenSource) Option { return func(c *config) { c.tokenSource = ts } }
func WithBaseURL(url string) Option              { return func(c *config) { c.baseURL = url } }
func WithUserAgent(ua string) Option             { return func(c *config) { c.userAgent = ua } }
func WithOrganization(org string) Option         { return func(c *config) { c.organization = org } }
func WithProject(project string) Option          { return func(c *config) { c.project = project } }
func WithHTTPClient(hc *http.Client) Option      { return func(c *config) { c.httpClient = hc } }

// WithSessionHeader enables sending a per-conversation session ID in header (for
// example, "x-opencode-session" for OpenCode Go) on Chat Completions and Responses
// requests; embeddings never send the session header.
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

// WithDefaultResponsesAPI causes Provider.LanguageModel(id) to return Responses API models
// instead of Chat Completions models.
func WithDefaultResponsesAPI(enable bool) Option {
	return func(c *config) { c.useResponses = enable }
}

// CallOptions provides type-safe OpenAI providerOptions.
type CallOptions struct {
	ReasoningEffort    string
	ReasoningSummary   string // Responses API: "auto", "concise", "detailed"
	PreviousResponseID string // Responses API stateful turn chaining
	Store              *bool
	ParallelToolCalls  *bool
	User               string
	ExtraBody          map[string]any
}

// WithProviderOptions encodes typed OpenAI CallOptions into spec.ProviderOptions.
func WithProviderOptions(o CallOptions) spec.ProviderOptions {
	m := make(map[string]any)
	if o.ReasoningEffort != "" {
		m["reasoningEffort"] = o.ReasoningEffort
	}
	if o.ReasoningSummary != "" {
		m["reasoningSummary"] = o.ReasoningSummary
	}
	if o.PreviousResponseID != "" {
		m["previousResponseId"] = o.PreviousResponseID
	}
	if o.Store != nil {
		m["store"] = *o.Store
	}
	if o.ParallelToolCalls != nil {
		m["parallelToolCalls"] = *o.ParallelToolCalls
	}
	if o.User != "" {
		m["user"] = o.User
	}
	if len(o.ExtraBody) > 0 {
		m["extraBody"] = o.ExtraBody
	}
	return spec.ProviderOptions{"openai": m}
}

// Provider implements spec.Provider for OpenAI.
type Provider struct {
	cfg    config
	client *httpx.Client
}

// New creates an OpenAI Provider.
func New(opts ...Option) *Provider {
	cfg := config{baseURL: DefaultBaseURL}
	for _, opt := range opts {
		if opt != nil {
			opt(&cfg)
		}
	}
	hdrs := make(map[string]string, len(cfg.headers)+2)
	maps.Copy(hdrs, cfg.headers)
	if cfg.organization != "" {
		hdrs["OpenAI-Organization"] = cfg.organization
	}
	if cfg.project != "" {
		hdrs["OpenAI-Project"] = cfg.project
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

func (p *Provider) ProviderID() string { return "openai" }

// Chat returns a Chat Completions (/v1/chat/completions) LanguageModel.
func (p *Provider) Chat(modelID string) spec.LanguageModel {
	return openaiwire.NewChatModel(openaiwire.ChatConfig{
		ProviderName:       "openai.chat",
		ProviderNamespace:  "openai",
		ModelID:            modelID,
		Client:             p.client,
		IncludeStreamUsage: true,
		MaxTokensField:     "max_completion_tokens",
		SessionHeader:      p.cfg.sessionHeader,
		DefaultSessionID:   p.cfg.sessionID,
		AuthHeaders:        p.authHeaders,
		Capabilities: spec.ModelCapabilities{
			NativeJSONSchema: true,
			JSONObjectMode:   true,
			ToolCalling:      true,
			ForcedToolChoice: true,
			Vision:           true,
			PDF:              true,
			Reasoning:        true,
		},
	})
}

// Responses returns an OpenAI Responses API (/v1/responses) LanguageModel.
func (p *Provider) Responses(modelID string) spec.LanguageModel {
	return &responsesModel{
		provider: p,
		modelID:  modelID,
	}
}

// Embedding returns an OpenAI Embeddings (/v1/embeddings) EmbeddingModel.
func (p *Provider) Embedding(modelID string) spec.EmbeddingModel {
	return openaiwire.NewEmbeddingModel(openaiwire.EmbedConfig{
		ProviderName:          "openai.embedding",
		ModelID:               modelID,
		Client:                p.client,
		MaxEmbeddingsPerCall:  2048,
		SupportsParallelCalls: true,
		AuthHeaders:           p.authHeaders,
	})
}

func (p *Provider) LanguageModel(modelID string) (spec.LanguageModel, error) {
	if p.cfg.useResponses {
		return p.Responses(modelID), nil
	}
	return p.Chat(modelID), nil
}

func (p *Provider) EmbeddingModel(modelID string) (spec.EmbeddingModel, error) {
	return p.Embedding(modelID), nil
}

func (p *Provider) RerankingModel(modelID string) (spec.RerankingModel, error) {
	return nil, &spec.UnsupportedFeatureError{Provider: "openai", ModelID: modelID, Feature: "rerank"}
}

func (p *Provider) ImageModel(modelID string) (spec.ImageModel, error) {
	return nil, &spec.UnsupportedFeatureError{Provider: "openai", ModelID: modelID, Feature: "image"}
}

func (p *Provider) SpeechModel(modelID string) (spec.SpeechModel, error) {
	return nil, &spec.UnsupportedFeatureError{Provider: "openai", ModelID: modelID, Feature: "speech"}
}

func (p *Provider) TranscriptionModel(modelID string) (spec.TranscriptionModel, error) {
	return nil, &spec.UnsupportedFeatureError{Provider: "openai", ModelID: modelID, Feature: "transcription"}
}
