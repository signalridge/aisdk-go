// Package voyage provides Voyage AI Rerank (/v1/rerank) and Embeddings (/v1/embeddings) models.
// No environment variables are read; credentials must be supplied via WithAPIKey or WithTokenSource.
package voyage

import (
	"context"
	"encoding/json"
	"fmt"
	"maps"
	"net/http"
	"sort"

	"github.com/signalridge/aisdk-go/internal/httpx"
	"github.com/signalridge/aisdk-go/spec"
)

const DefaultBaseURL = "https://api.voyageai.com/v1"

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
}

func WithAPIKey(key string) Option               { return func(c *config) { c.apiKey = key } }
func WithTokenSource(ts spec.TokenSource) Option { return func(c *config) { c.tokenSource = ts } }
func WithBaseURL(url string) Option              { return func(c *config) { c.baseURL = url } }
func WithUserAgent(ua string) Option             { return func(c *config) { c.userAgent = ua } }
func WithHTTPClient(hc *http.Client) Option      { return func(c *config) { c.httpClient = hc } }
func WithRequestHook(hook spec.RequestHook) Option {
	return func(c *config) { c.requestHook = hook }
}

// WithAllowCrossOriginRedirects permits following redirects to a different origin.
// By default cross-origin redirects are refused; when enabled, sensitive credentials
// are still stripped stickily across all subsequent hops.
func WithAllowCrossOriginRedirects(allow bool) Option {
	return func(c *config) { c.allowCrossOriginRedirects = allow }
}
func WithHeaders(headers map[string]string) Option {
	return func(c *config) {
		if c.headers == nil {
			c.headers = make(map[string]string, len(headers))
		}
		maps.Copy(c.headers, headers)
	}
}

// RerankOptions provides type-safe Voyage AI rerank providerOptions.
type RerankOptions struct {
	Truncation *bool
}

func WithProviderOptions(o RerankOptions) spec.ProviderOptions {
	m := make(map[string]any)
	if o.Truncation != nil {
		m["truncation"] = *o.Truncation
	}
	return spec.ProviderOptions{"voyage": m}
}

// Provider implements spec.Provider for Voyage AI reranking and embeddings.
type Provider struct {
	cfg    config
	client *httpx.Client
}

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

func (p *Provider) ProviderID() string { return "voyage" }

func (p *Provider) Reranking(modelID string) spec.RerankingModel {
	return &rerankModel{provider: p, modelID: modelID}
}

func (p *Provider) Embedding(modelID string) spec.EmbeddingModel {
	return &embedModel{provider: p, modelID: modelID}
}

func (p *Provider) RerankingModel(modelID string) (spec.RerankingModel, error) {
	return p.Reranking(modelID), nil
}

func (p *Provider) EmbeddingModel(modelID string) (spec.EmbeddingModel, error) {
	return p.Embedding(modelID), nil
}

func (p *Provider) LanguageModel(modelID string) (spec.LanguageModel, error) {
	return nil, &spec.UnsupportedFeatureError{Provider: "voyage", ModelID: modelID, Feature: "language"}
}

func (p *Provider) ImageModel(modelID string) (spec.ImageModel, error) {
	return nil, &spec.UnsupportedFeatureError{Provider: "voyage", ModelID: modelID, Feature: "image"}
}

func (p *Provider) SpeechModel(modelID string) (spec.SpeechModel, error) {
	return nil, &spec.UnsupportedFeatureError{Provider: "voyage", ModelID: modelID, Feature: "speech"}
}

func (p *Provider) TranscriptionModel(modelID string) (spec.TranscriptionModel, error) {
	return nil, &spec.UnsupportedFeatureError{Provider: "voyage", ModelID: modelID, Feature: "transcription"}
}

type rerankModel struct {
	provider *Provider
	modelID  string
}

func (m *rerankModel) SpecVersion() string { return spec.SpecVersionV4 }
func (m *rerankModel) Provider() string    { return "voyage.rerank" }
func (m *rerankModel) ModelID() string     { return m.modelID }

func (m *rerankModel) DoRerank(ctx context.Context, opts spec.RerankOptions) (*spec.RerankResult, error) {
	docs := make([]string, len(opts.Documents))
	for i, d := range opts.Documents {
		docs[i] = d.String()
	}
	// Voyage AI uses "top_k" (not "top_n") and returns "data[]" with string "document".
	payload := map[string]any{
		"model":            m.modelID,
		"query":            opts.Query,
		"documents":        docs,
		"return_documents": opts.ReturnDocuments,
	}
	if opts.TopN != nil {
		payload["top_k"] = *opts.TopN
	}
	if pOpts := opts.ProviderOptions.Namespace("voyage"); pOpts != nil {
		if v, ok := pOpts["truncation"]; ok && v != nil {
			payload["truncation"] = v
		}
	}

	authHdr, err := m.provider.authHeaders(ctx)
	if err != nil {
		return nil, err
	}

	body, hdr, _, err := m.provider.client.DoJSON(
		ctx, "voyage.rerank", m.modelID,
		http.MethodPost, m.provider.client.URL("/rerank"),
		payload, authHdr, opts.Headers,
	)
	if err != nil {
		return nil, err
	}

	var wire struct {
		Model string `json:"model"`
		Data  []struct {
			Index          int     `json:"index"`
			RelevanceScore float64 `json:"relevance_score"`
			Document       string  `json:"document"`
		} `json:"data"`
		Usage struct {
			TotalTokens int `json:"total_tokens"`
		} `json:"usage"`
	}
	if err := json.Unmarshal(body, &wire); err != nil {
		return nil, fmt.Errorf("voyage.rerank: decode response: %w", err)
	}

	ranking := make([]spec.RankedResult, len(wire.Data))
	for i, item := range wire.Data {
		rr := spec.RankedResult{
			Index:          item.Index,
			RelevanceScore: item.RelevanceScore,
		}
		if item.Document != "" {
			rr.Document = &spec.RerankDocument{Text: item.Document}
		}
		ranking[i] = rr
	}

	return &spec.RerankResult{
		Ranking: ranking,
		Usage:   spec.RerankUsage{TotalTokens: wire.Usage.TotalTokens},
		Response: spec.ResponseMetadata{
			ModelID: wire.Model,
			Headers: hdr,
			Body:    body,
		},
	}, nil
}

type embedModel struct {
	provider *Provider
	modelID  string
}

func (m *embedModel) SpecVersion() string         { return spec.SpecVersionV4 }
func (m *embedModel) Provider() string            { return "voyage.embedding" }
func (m *embedModel) ModelID() string             { return m.modelID }
func (m *embedModel) MaxEmbeddingsPerCall() int   { return 128 }
func (m *embedModel) SupportsParallelCalls() bool { return true }

func (m *embedModel) DoEmbed(ctx context.Context, opts spec.EmbedOptions) (*spec.EmbedResult, error) {
	payload := map[string]any{
		"model": m.modelID,
		"input": opts.Values,
	}
	if opts.Dimensions != nil {
		payload["output_dimension"] = *opts.Dimensions
	}
	if opts.TaskType != "" {
		payload["input_type"] = opts.TaskType
	}
	if opts.Truncate != nil {
		payload["truncation"] = *opts.Truncate
	}

	authHdr, err := m.provider.authHeaders(ctx)
	if err != nil {
		return nil, err
	}

	body, hdr, _, err := m.provider.client.DoJSON(
		ctx, "voyage.embedding", m.modelID,
		http.MethodPost, m.provider.client.URL("/embeddings"),
		payload, authHdr, opts.Headers,
	)
	if err != nil {
		return nil, err
	}

	var wire struct {
		Model string `json:"model"`
		Data  []struct {
			Index     int       `json:"index"`
			Embedding []float64 `json:"embedding"`
		} `json:"data"`
		Usage struct {
			TotalTokens int `json:"total_tokens"`
		} `json:"usage"`
	}
	if err := json.Unmarshal(body, &wire); err != nil {
		return nil, fmt.Errorf("voyage.embedding: decode response: %w", err)
	}
	sort.Slice(wire.Data, func(i, j int) bool { return wire.Data[i].Index < wire.Data[j].Index })
	embs := make([][]float64, len(wire.Data))
	for i, d := range wire.Data {
		embs[i] = d.Embedding
	}
	return &spec.EmbedResult{
		Embeddings: embs,
		Usage:      spec.EmbedUsage{Tokens: wire.Usage.TotalTokens},
		Response: spec.ResponseMetadata{
			ModelID: wire.Model,
			Headers: hdr,
			Body:    body,
		},
	}, nil
}
