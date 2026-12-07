package openaiwire

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"sort"

	"github.com/signalridge/aisdk-go/internal/httpx"
	"github.com/signalridge/aisdk-go/spec"
)

// EmbedConfig configures an OpenAI-compatible EmbeddingModel (/embeddings).
type EmbedConfig struct {
	ProviderName          string
	ModelID               string
	Client                *httpx.Client
	MaxEmbeddingsPerCall  int
	SupportsParallelCalls bool
	AuthHeaders           func(ctx context.Context) (map[string]string, error)
}

// EmbeddingModel implements spec.EmbeddingModel against OpenAI /embeddings.
type EmbeddingModel struct {
	cfg EmbedConfig
}

// NewEmbeddingModel constructs an EmbeddingModel.
func NewEmbeddingModel(cfg EmbedConfig) *EmbeddingModel {
	if cfg.MaxEmbeddingsPerCall == 0 {
		cfg.MaxEmbeddingsPerCall = 2048
	}
	return &EmbeddingModel{cfg: cfg}
}

func (m *EmbeddingModel) SpecVersion() string         { return spec.SpecVersionV4 }
func (m *EmbeddingModel) Provider() string            { return m.cfg.ProviderName }
func (m *EmbeddingModel) ModelID() string             { return m.cfg.ModelID }
func (m *EmbeddingModel) MaxEmbeddingsPerCall() int   { return m.cfg.MaxEmbeddingsPerCall }
func (m *EmbeddingModel) SupportsParallelCalls() bool { return m.cfg.SupportsParallelCalls }

func (m *EmbeddingModel) DoEmbed(ctx context.Context, opts spec.EmbedOptions) (*spec.EmbedResult, error) {
	payload := map[string]any{
		"model":           m.cfg.ModelID,
		"input":           opts.Values,
		"encoding_format": "float",
	}
	if opts.Dimensions != nil {
		payload["dimensions"] = *opts.Dimensions
	}

	var authHdr map[string]string
	if m.cfg.AuthHeaders != nil {
		var err error
		authHdr, err = m.cfg.AuthHeaders(ctx)
		if err != nil {
			return nil, err
		}
	}

	body, hdr, _, err := m.cfg.Client.DoJSON(
		ctx, m.cfg.ProviderName, m.cfg.ModelID,
		http.MethodPost, m.cfg.Client.URL("/embeddings"),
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
			PromptTokens int `json:"prompt_tokens"`
			TotalTokens  int `json:"total_tokens"`
		} `json:"usage"`
	}
	if err := json.Unmarshal(body, &wire); err != nil {
		return nil, fmt.Errorf("%s: decode embeddings response: %w", m.cfg.ProviderName, err)
	}

	sort.Slice(wire.Data, func(i, j int) bool { return wire.Data[i].Index < wire.Data[j].Index })
	embeddings := make([][]float64, len(wire.Data))
	for i, d := range wire.Data {
		embeddings[i] = d.Embedding
	}
	tokens := wire.Usage.PromptTokens
	if tokens == 0 {
		tokens = wire.Usage.TotalTokens
	}
	return &spec.EmbedResult{
		Embeddings: embeddings,
		Usage:      spec.EmbedUsage{Tokens: tokens},
		Response: spec.ResponseMetadata{
			ModelID: wire.Model,
			Headers: hdr,
			Body:    body,
		},
	}, nil
}
