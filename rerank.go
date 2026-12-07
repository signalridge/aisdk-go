package aisdk

import (
	"context"
	"fmt"
	"maps"
	"sort"

	"github.com/signalridge/aisdk-go/spec"
)

type rerankConfig struct {
	topN            *int
	returnDocuments bool
	maxChunksPerDoc *int
	headers         map[string]string
	providerOptions spec.ProviderOptions
	retryPolicy     RetryPolicy
}

func defaultRerankConfig() rerankConfig {
	return rerankConfig{
		returnDocuments: true,
		retryPolicy:     DefaultRetryPolicy(),
	}
}

// RerankOption configures Rerank and RerankStrings.
type RerankOption func(*rerankConfig)

func WithTopN(n int) RerankOption {
	return func(c *rerankConfig) { c.topN = &n }
}

func WithReturnDocuments(ret bool) RerankOption {
	return func(c *rerankConfig) { c.returnDocuments = ret }
}

func WithMaxChunksPerDoc(n int) RerankOption {
	return func(c *rerankConfig) { c.maxChunksPerDoc = &n }
}

func WithRerankHeaders(headers map[string]string) RerankOption {
	return func(c *rerankConfig) {
		if c.headers == nil {
			c.headers = make(map[string]string, len(headers))
		}
		maps.Copy(c.headers, headers)
	}
}

func WithRerankProviderOptions(opts spec.ProviderOptions) RerankOption {
	return func(c *rerankConfig) { c.providerOptions.Merge(opts) }
}

func WithRerankRetryPolicy(p RetryPolicy) RerankOption {
	return func(c *rerankConfig) { c.retryPolicy = p }
}

// RerankResult holds scored rankings and reordered documents from a rerank call.
type RerankResult struct {
	Ranking           []spec.RankedResult
	RerankedDocuments []spec.RerankDocument
	Usage             spec.RerankUsage
	Warnings          []spec.Warning
	Response          spec.ResponseMetadata
	ProviderMetadata  spec.ProviderMetadata
}

// Rerank scores and reorders candidate documents against query using model.
func Rerank(ctx context.Context, model spec.RerankingModel, query string, docs []spec.RerankDocument, opts ...RerankOption) (*RerankResult, error) {
	if model == nil {
		return nil, fmt.Errorf("aisdk: nil reranking model: %w", spec.ErrInvalidRequest)
	}
	cfg := defaultRerankConfig()
	for _, opt := range opts {
		if opt != nil {
			opt(&cfg)
		}
	}
	if len(docs) == 0 {
		return &RerankResult{}, nil
	}

	res, err := doWithRetry(ctx, cfg.retryPolicy, model.Provider(), model.ModelID(), func(ctx context.Context) (*spec.RerankResult, error) {
		return model.DoRerank(ctx, spec.RerankOptions{
			Query:           query,
			Documents:       docs,
			TopN:            cfg.topN,
			ReturnDocuments: cfg.returnDocuments,
			MaxChunksPerDoc: cfg.maxChunksPerDoc,
			Headers:         cfg.headers,
			ProviderOptions: cfg.providerOptions.Clone(),
		})
	})
	if err != nil {
		return nil, err
	}

	ranking := make([]spec.RankedResult, len(res.Ranking))
	copy(ranking, res.Ranking)
	for _, r := range ranking {
		if r.Index < 0 || r.Index >= len(docs) {
			return nil, &spec.APIError{
				Provider: model.Provider(),
				ModelID:  model.ModelID(),
				Message:  fmt.Sprintf("rerank index %d out of range [0, %d)", r.Index, len(docs)),
				Err:      spec.ErrAPI,
			}
		}
	}
	sort.SliceStable(ranking, func(i, j int) bool {
		return ranking[i].RelevanceScore > ranking[j].RelevanceScore
	})

	reranked := make([]spec.RerankDocument, 0, len(ranking))
	for i := range ranking {
		if ranking[i].Document == nil && cfg.returnDocuments {
			docCopy := docs[ranking[i].Index]
			ranking[i].Document = &docCopy
		}
		if ranking[i].Document != nil {
			reranked = append(reranked, *ranking[i].Document)
		} else {
			reranked = append(reranked, docs[ranking[i].Index])
		}
	}

	return &RerankResult{
		Ranking:           ranking,
		RerankedDocuments: reranked,
		Usage:             res.Usage,
		Warnings:          res.Warnings,
		Response:          res.Response,
		ProviderMetadata:  res.ProviderMetadata,
	}, nil
}

// RerankStrings is a convenience wrapper around Rerank for plain string documents.
func RerankStrings(ctx context.Context, model spec.RerankingModel, query string, docs []string, opts ...RerankOption) (*RerankResult, error) {
	items := make([]spec.RerankDocument, len(docs))
	for i, d := range docs {
		items[i] = spec.RerankDocument{Text: d}
	}
	return Rerank(ctx, model, query, items, opts...)
}
