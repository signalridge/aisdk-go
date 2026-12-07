// Package jina provides Jina AI Rerank (/v1/rerank) and Embeddings (/v1/embeddings) models.
// No environment variables are read; credentials must be supplied via WithAPIKey or WithTokenSource.
package jina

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

const DefaultBaseURL = "https://api.jina.ai/v1"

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

// Provider implements spec.Provider for Jina AI reranking and embeddings.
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

func (p *Provider) ProviderID() string { return "jina" }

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
	return nil, &spec.UnsupportedFeatureError{Provider: "jina", ModelID: modelID, Feature: "language"}
}

func (p *Provider) ImageModel(modelID string) (spec.ImageModel, error) {
	return nil, &spec.UnsupportedFeatureError{Provider: "jina", ModelID: modelID, Feature: "image"}
}

func (p *Provider) SpeechModel(modelID string) (spec.SpeechModel, error) {
	return nil, &spec.UnsupportedFeatureError{Provider: "jina", ModelID: modelID, Feature: "speech"}
}

func (p *Provider) TranscriptionModel(modelID string) (spec.TranscriptionModel, error) {
	return nil, &spec.UnsupportedFeatureError{Provider: "jina", ModelID: modelID, Feature: "transcription"}
}

type rerankModel struct {
	provider *Provider
	modelID  string
}

func (m *rerankModel) SpecVersion() string { return spec.SpecVersionV4 }
func (m *rerankModel) Provider() string    { return "jina.rerank" }
func (m *rerankModel) ModelID() string     { return m.modelID }

func (m *rerankModel) DoRerank(ctx context.Context, opts spec.RerankOptions) (*spec.RerankResult, error) {
	docs := make([]string, len(opts.Documents))
	for i, d := range opts.Documents {
		docs[i] = d.String()
	}
	payload := map[string]any{
		"model":            m.modelID,
		"query":            opts.Query,
		"documents":        docs,
		"return_documents": opts.ReturnDocuments,
	}
	if opts.TopN != nil {
		payload["top_n"] = *opts.TopN
	}

	authHdr, err := m.provider.authHeaders(ctx)
	if err != nil {
		return nil, err
	}

	body, hdr, _, err := m.provider.client.DoJSON(
		ctx, "jina.rerank", m.modelID,
		http.MethodPost, m.provider.client.URL("/rerank"),
		payload, authHdr, opts.Headers,
	)
	if err != nil {
		return nil, err
	}

	var wire struct {
		Model string `json:"model"`
		Usage struct {
			TotalTokens int `json:"total_tokens"`
		} `json:"usage"`
		Results []struct {
			Index          int     `json:"index"`
			RelevanceScore float64 `json:"relevance_score"`
			Document       *struct {
				Text string `json:"text"`
			} `json:"document"`
		} `json:"results"`
	}
	if err := json.Unmarshal(body, &wire); err != nil {
		return nil, fmt.Errorf("jina.rerank: decode response: %w", err)
	}

	ranking := make([]spec.RankedResult, len(wire.Results))
	for i, item := range wire.Results {
		rr := spec.RankedResult{
			Index:          item.Index,
			RelevanceScore: item.RelevanceScore,
		}
		if item.Document != nil {
			rr.Document = &spec.RerankDocument{Text: item.Document.Text}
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
func (m *embedModel) Provider() string            { return "jina.embedding" }
func (m *embedModel) ModelID() string             { return m.modelID }
func (m *embedModel) MaxEmbeddingsPerCall() int   { return 2048 }
func (m *embedModel) SupportsParallelCalls() bool { return true }

func (m *embedModel) DoEmbed(ctx context.Context, opts spec.EmbedOptions) (*spec.EmbedResult, error) {
	payload := map[string]any{
		"model": m.modelID,
		"input": opts.Values,
	}
	if opts.Dimensions != nil {
		payload["dimensions"] = *opts.Dimensions
	}
	if opts.TaskType != "" {
		payload["task"] = opts.TaskType
	}
	if opts.Truncate != nil {
		payload["truncate"] = *opts.Truncate
	}

	authHdr, err := m.provider.authHeaders(ctx)
	if err != nil {
		return nil, err
	}

	body, hdr, _, err := m.provider.client.DoJSON(
		ctx, "jina.embedding", m.modelID,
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
		return nil, fmt.Errorf("jina.embedding: decode response: %w", err)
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
