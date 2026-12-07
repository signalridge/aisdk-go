package ollama

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"

	"github.com/signalridge/aisdk-go/spec"
)

type embedModel struct {
	provider *Provider
	modelID  string
}

func (m *embedModel) SpecVersion() string         { return spec.SpecVersionV4 }
func (m *embedModel) Provider() string            { return "ollama.embedding" }
func (m *embedModel) ModelID() string             { return m.modelID }
func (m *embedModel) MaxEmbeddingsPerCall() int   { return 256 }
func (m *embedModel) SupportsParallelCalls() bool { return false }

func (m *embedModel) DoEmbed(ctx context.Context, opts spec.EmbedOptions) (*spec.EmbedResult, error) {
	payload := map[string]any{
		"model": m.modelID,
		"input": opts.Values,
	}
	if opts.Truncate != nil {
		payload["truncate"] = *opts.Truncate
	}
	if opts.Dimensions != nil {
		payload["dimensions"] = *opts.Dimensions
	}
	if m.provider.cfg.keepAlive != "" {
		payload["keep_alive"] = m.provider.cfg.keepAlive
	}
	if pOpts := opts.ProviderOptions.Namespace("ollama"); pOpts != nil {
		if ka, ok := pOpts["keepAlive"]; ok && ka != "" {
			payload["keep_alive"] = ka
		}
	}

	authHdr, err := m.provider.authHeaders(ctx)
	if err != nil {
		return nil, err
	}

	body, hdr, _, err := m.provider.client.DoJSON(
		ctx, "ollama.embedding", m.modelID,
		http.MethodPost, m.provider.client.URL("/api/embed"),
		payload, authHdr, opts.Headers,
	)
	if err != nil {
		return nil, err
	}

	var wire struct {
		Model           string      `json:"model"`
		Embeddings      [][]float64 `json:"embeddings"`
		PromptEvalCount int         `json:"prompt_eval_count"`
	}
	if err := json.Unmarshal(body, &wire); err != nil {
		return nil, fmt.Errorf("ollama.embedding: decode response: %w", err)
	}
	return &spec.EmbedResult{
		Embeddings: wire.Embeddings,
		Usage:      spec.EmbedUsage{Tokens: wire.PromptEvalCount},
		Response: spec.ResponseMetadata{
			ModelID: wire.Model,
			Headers: hdr,
			Body:    body,
		},
	}, nil
}
