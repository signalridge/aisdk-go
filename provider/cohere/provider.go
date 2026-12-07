// Package cohere provides Cohere Rerank v2 (/v2/rerank) models.
// No environment variables are read; credentials must be supplied via WithAPIKey or WithTokenSource.
package cohere

import (
	"context"
	"encoding/json"
	"fmt"
	"maps"
	"net/http"

	"github.com/signalridge/aisdk-go/internal/httpx"
	"github.com/signalridge/aisdk-go/spec"
)

const DefaultBaseURL = "https://api.cohere.com"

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

// RerankOptions provides type-safe Cohere rerank providerOptions.
type RerankOptions struct {
	MaxTokensPerDoc *int
}

func WithProviderOptions(o RerankOptions) spec.ProviderOptions {
	m := make(map[string]any)
	if o.MaxTokensPerDoc != nil {
		m["maxTokensPerDoc"] = *o.MaxTokensPerDoc
	}
	return spec.ProviderOptions{"cohere": m}
}

// Provider implements spec.Provider for Cohere reranking.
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

func (p *Provider) ProviderID() string { return "cohere" }

func (p *Provider) Reranking(modelID string) spec.RerankingModel {
	return &rerankModel{provider: p, modelID: modelID}
}

func (p *Provider) RerankingModel(modelID string) (spec.RerankingModel, error) {
	return p.Reranking(modelID), nil
}

func (p *Provider) LanguageModel(modelID string) (spec.LanguageModel, error) {
	return nil, &spec.UnsupportedFeatureError{Provider: "cohere", ModelID: modelID, Feature: "language"}
}

func (p *Provider) EmbeddingModel(modelID string) (spec.EmbeddingModel, error) {
	return nil, &spec.UnsupportedFeatureError{Provider: "cohere", ModelID: modelID, Feature: "embedding"}
}

func (p *Provider) ImageModel(modelID string) (spec.ImageModel, error) {
	return nil, &spec.UnsupportedFeatureError{Provider: "cohere", ModelID: modelID, Feature: "image"}
}

func (p *Provider) SpeechModel(modelID string) (spec.SpeechModel, error) {
	return nil, &spec.UnsupportedFeatureError{Provider: "cohere", ModelID: modelID, Feature: "speech"}
}

func (p *Provider) TranscriptionModel(modelID string) (spec.TranscriptionModel, error) {
	return nil, &spec.UnsupportedFeatureError{Provider: "cohere", ModelID: modelID, Feature: "transcription"}
}

type rerankModel struct {
	provider *Provider
	modelID  string
}

func (m *rerankModel) SpecVersion() string { return spec.SpecVersionV4 }
func (m *rerankModel) Provider() string    { return "cohere.rerank" }
func (m *rerankModel) ModelID() string     { return m.modelID }

func (m *rerankModel) DoRerank(ctx context.Context, opts spec.RerankOptions) (*spec.RerankResult, error) {
	docs := make([]string, len(opts.Documents))
	for i, d := range opts.Documents {
		docs[i] = d.String()
	}
	payload := map[string]any{
		"model":     m.modelID,
		"query":     opts.Query,
		"documents": docs,
	}
	if opts.TopN != nil {
		payload["top_n"] = *opts.TopN
	}
	if pOpts := opts.ProviderOptions.Namespace("cohere"); pOpts != nil {
		if v, ok := pOpts["maxTokensPerDoc"]; ok && v != nil {
			payload["max_tokens_per_doc"] = v
		}
	}

	authHdr, err := m.provider.authHeaders(ctx)
	if err != nil {
		return nil, err
	}

	body, hdr, _, err := m.provider.client.DoJSON(
		ctx, "cohere.rerank", m.modelID,
		http.MethodPost, m.provider.client.URL("/v2/rerank"),
		payload, authHdr, opts.Headers,
	)
	if err != nil {
		return nil, err
	}

	var wire struct {
		ID      string `json:"id"`
		Results []struct {
			Index          int     `json:"index"`
			RelevanceScore float64 `json:"relevance_score"`
			RelevantSpans  []struct {
				Start int `json:"start"`
				End   int `json:"end"`
			} `json:"relevant_spans"`
		} `json:"results"`
		Meta struct {
			BilledUnits struct {
				SearchUnits float64 `json:"search_units"`
			} `json:"billed_units"`
		} `json:"meta"`
	}
	if err := json.Unmarshal(body, &wire); err != nil {
		return nil, fmt.Errorf("cohere.rerank: decode response: %w", err)
	}

	ranking := make([]spec.RankedResult, len(wire.Results))
	for i, item := range wire.Results {
		rr := spec.RankedResult{
			Index:          item.Index,
			RelevanceScore: item.RelevanceScore,
		}
		if len(item.RelevantSpans) > 0 {
			rr.ProviderMetadata = spec.ProviderMetadata{
				"cohere": {"relevantSpans": item.RelevantSpans},
			}
		}
		ranking[i] = rr
	}

	return &spec.RerankResult{
		Ranking: ranking,
		Usage:   spec.RerankUsage{SearchUnits: wire.Meta.BilledUnits.SearchUnits},
		Response: spec.ResponseMetadata{
			ID:      wire.ID,
			ModelID: m.modelID,
			Headers: hdr,
			Body:    body,
		},
	}, nil
}
