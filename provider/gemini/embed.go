package gemini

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
func (m *embedModel) Provider() string            { return "gemini.embedding" }
func (m *embedModel) ModelID() string             { return m.modelID }
func (m *embedModel) MaxEmbeddingsPerCall() int   { return 100 }
func (m *embedModel) SupportsParallelCalls() bool { return true }

func (m *embedModel) DoEmbed(ctx context.Context, opts spec.EmbedOptions) (*spec.EmbedResult, error) {
	authHdr, err := m.provider.authHeaders(ctx)
	if err != nil {
		return nil, err
	}
	mp := modelPath(m.modelID)

	if len(opts.Values) == 1 {
		req := map[string]any{
			"model":   mp,
			"content": map[string]any{"parts": []map[string]any{{"text": opts.Values[0]}}},
		}
		if opts.Dimensions != nil {
			req["outputDimensionality"] = *opts.Dimensions
		}
		if opts.TaskType != "" {
			req["taskType"] = opts.TaskType
		}
		body, hdr, _, err := m.provider.client.DoJSON(
			ctx, "gemini.embedding", m.modelID,
			http.MethodPost, m.provider.client.URL("/"+mp+":embedContent"),
			req, authHdr, opts.Headers,
		)
		if err != nil {
			return nil, err
		}
		var wire struct {
			Embedding struct {
				Values []float64 `json:"values"`
			} `json:"embedding"`
		}
		if err := json.Unmarshal(body, &wire); err != nil {
			return nil, fmt.Errorf("gemini.embedding: decode response: %w", err)
		}
		return &spec.EmbedResult{
			Embeddings: [][]float64{wire.Embedding.Values},
			Response:   spec.ResponseMetadata{ModelID: m.modelID, Headers: hdr, Body: body},
		}, nil
	}

	reqs := make([]map[string]any, len(opts.Values))
	for i, val := range opts.Values {
		item := map[string]any{
			"model":   mp,
			"content": map[string]any{"parts": []map[string]any{{"text": val}}},
		}
		if opts.Dimensions != nil {
			item["outputDimensionality"] = *opts.Dimensions
		}
		if opts.TaskType != "" {
			item["taskType"] = opts.TaskType
		}
		reqs[i] = item
	}

	body, hdr, _, err := m.provider.client.DoJSON(
		ctx, "gemini.embedding", m.modelID,
		http.MethodPost, m.provider.client.URL("/"+mp+":batchEmbedContents"),
		map[string]any{"requests": reqs}, authHdr, opts.Headers,
	)
	if err != nil {
		return nil, err
	}
	var wire struct {
		Embeddings []struct {
			Values []float64 `json:"values"`
		} `json:"embeddings"`
	}
	if err := json.Unmarshal(body, &wire); err != nil {
		return nil, fmt.Errorf("gemini.embedding: decode batch response: %w", err)
	}
	out := make([][]float64, len(wire.Embeddings))
	for i, e := range wire.Embeddings {
		out[i] = e.Values
	}
	return &spec.EmbedResult{
		Embeddings: out,
		Response:   spec.ResponseMetadata{ModelID: m.modelID, Headers: hdr, Body: body},
	}, nil
}
