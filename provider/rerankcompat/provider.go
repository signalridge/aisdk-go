// Package rerankcompat provides a generic Cohere-style /v1/rerank provider
// supporting SiliconFlow (BAAI/bge-reranker-v2-m3, Qwen/Qwen3-Reranker-8B),
// HuggingFace TEI, vLLM /v1/rerank, and custom reranking servers.
// No environment variables are read; credentials must be supplied explicitly via options.
package rerankcompat

import (
	"context"
	"encoding/json"
	"fmt"
	"maps"
	"net/http"

	"github.com/signalridge/aisdk-go/internal/httpx"
	"github.com/signalridge/aisdk-go/spec"
)

const (
	SiliconFlowBaseURL       = "https://api.siliconflow.cn/v1"
	SiliconFlowGlobalBaseURL = "https://api.siliconflow.com/v1"

	SiliconFlowBGERerankerV2M3 = "BAAI/bge-reranker-v2-m3"
	SiliconFlowQwen3Reranker8B = "Qwen/Qwen3-Reranker-8B"
)

type Option func(*config)

type config struct {
	name                      string
	apiKey                    string
	tokenSource               httpx.TokenSource
	baseURL                   string
	userAgent                 string
	path                      string
	httpClient                *http.Client
	headers                   map[string]string
	requestHook               httpx.RequestHook
	allowCrossOriginRedirects bool
}

func WithName(name string) Option                { return func(c *config) { c.name = name } }
func WithAPIKey(key string) Option               { return func(c *config) { c.apiKey = key } }
func WithTokenSource(ts spec.TokenSource) Option { return func(c *config) { c.tokenSource = ts } }
func WithBaseURL(url string) Option              { return func(c *config) { c.baseURL = url } }
func WithUserAgent(ua string) Option             { return func(c *config) { c.userAgent = ua } }
func WithPath(path string) Option                { return func(c *config) { c.path = path } }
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

// RerankOptions provides provider-specific options for SiliconFlow / bge-reranker endpoints.
type RerankOptions struct {
	Instruction   string
	OverlapTokens *int
}

func WithProviderOptions(o RerankOptions) spec.ProviderOptions {
	m := make(map[string]any)
	if o.Instruction != "" {
		m["instruction"] = o.Instruction
	}
	if o.OverlapTokens != nil {
		m["overlapTokens"] = *o.OverlapTokens
	}
	return spec.ProviderOptions{"rerankcompat": m}
}

// Provider implements spec.Provider for generic /v1/rerank endpoints.
type Provider struct {
	cfg    config
	client *httpx.Client
}

func New(opts ...Option) *Provider {
	cfg := config{
		name: "rerankcompat",
		path: "/rerank",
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
		}),
	}
}

// SiliconFlow creates a rerankcompat Provider preconfigured for SiliconFlow (bge-reranker, Qwen3-Reranker).
func SiliconFlow(opts ...Option) *Provider {
	base := []Option{WithName("siliconflow"), WithBaseURL(SiliconFlowBaseURL)}
	return New(append(base, opts...)...)
}

// SiliconFlowGlobal creates a rerankcompat Provider targeting api.siliconflow.com/v1.
func SiliconFlowGlobal(opts ...Option) *Provider {
	base := []Option{WithName("siliconflow"), WithBaseURL(SiliconFlowGlobalBaseURL)}
	return New(append(base, opts...)...)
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

func (p *Provider) ProviderID() string { return p.cfg.name }

func (p *Provider) Reranking(modelID string) spec.RerankingModel {
	return &rerankModel{provider: p, modelID: modelID}
}

func (p *Provider) RerankingModel(modelID string) (spec.RerankingModel, error) {
	return p.Reranking(modelID), nil
}

func (p *Provider) LanguageModel(modelID string) (spec.LanguageModel, error) {
	return nil, &spec.UnsupportedFeatureError{Provider: p.cfg.name, ModelID: modelID, Feature: "language"}
}

func (p *Provider) EmbeddingModel(modelID string) (spec.EmbeddingModel, error) {
	return nil, &spec.UnsupportedFeatureError{Provider: p.cfg.name, ModelID: modelID, Feature: "embedding"}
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

type rerankModel struct {
	provider *Provider
	modelID  string
}

func (m *rerankModel) SpecVersion() string { return spec.SpecVersionV4 }
func (m *rerankModel) Provider() string    { return m.provider.cfg.name + ".rerank" }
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
	if opts.MaxChunksPerDoc != nil {
		payload["max_chunks_per_doc"] = *opts.MaxChunksPerDoc
	}
	for _, ns := range []string{"rerankcompat", m.provider.cfg.name} {
		if pOpts := opts.ProviderOptions.Namespace(ns); pOpts != nil {
			if v, ok := pOpts["instruction"]; ok && v != "" {
				payload["instruction"] = v
			}
			if v, ok := pOpts["overlapTokens"]; ok && v != nil {
				payload["overlap_tokens"] = v
			}
		}
	}

	authHdr, err := m.provider.authHeaders(ctx)
	if err != nil {
		return nil, err
	}

	body, hdr, _, err := m.provider.client.DoJSON(
		ctx, m.Provider(), m.modelID,
		http.MethodPost, m.provider.client.URL(m.provider.cfg.path),
		payload, authHdr, opts.Headers,
	)
	if err != nil {
		return nil, err
	}

	type rawItem struct {
		Index          int             `json:"index"`
		RelevanceScore float64         `json:"relevance_score"`
		Document       json.RawMessage `json:"document"`
	}
	var wire struct {
		ID      string    `json:"id"`
		Model   string    `json:"model"`
		Results []rawItem `json:"results"`
		Data    []rawItem `json:"data"`
		Tokens  *struct {
			InputTokens  int `json:"input_tokens"`
			OutputTokens int `json:"output_tokens"`
		} `json:"tokens"`
		Usage *struct {
			TotalTokens int `json:"total_tokens"`
		} `json:"usage"`
	}
	if err := json.Unmarshal(body, &wire); err != nil {
		return nil, fmt.Errorf("%s: decode response: %w", m.Provider(), err)
	}

	items := wire.Results
	if len(items) == 0 && len(wire.Data) > 0 {
		items = wire.Data
	}

	ranking := make([]spec.RankedResult, len(items))
	for i, item := range items {
		rr := spec.RankedResult{
			Index:          item.Index,
			RelevanceScore: item.RelevanceScore,
		}
		if len(item.Document) > 0 && string(item.Document) != "null" {
			var docStr string
			if json.Unmarshal(item.Document, &docStr) == nil {
				rr.Document = &spec.RerankDocument{Text: docStr}
			} else {
				var docObj struct {
					Text string `json:"text"`
				}
				if json.Unmarshal(item.Document, &docObj) == nil && docObj.Text != "" {
					rr.Document = &spec.RerankDocument{Text: docObj.Text}
				}
			}
		}
		ranking[i] = rr
	}

	tokens := 0
	if wire.Usage != nil && wire.Usage.TotalTokens > 0 {
		tokens = wire.Usage.TotalTokens
	} else if wire.Tokens != nil {
		tokens = wire.Tokens.InputTokens + wire.Tokens.OutputTokens
	}

	modelEcho := wire.Model
	if modelEcho == "" {
		modelEcho = m.modelID
	}

	return &spec.RerankResult{
		Ranking: ranking,
		Usage:   spec.RerankUsage{TotalTokens: tokens},
		Response: spec.ResponseMetadata{
			ID:      wire.ID,
			ModelID: modelEcho,
			Headers: hdr,
			Body:    body,
		},
	}, nil
}
