package aisdk

import (
	"context"
	"fmt"
	"maps"
	"sync"

	"github.com/signalridge/aisdk-go/spec"
)

type embedConfig struct {
	dimensions       *int
	truncate         *bool
	taskType         string
	headers          map[string]string
	providerOptions  spec.ProviderOptions
	maxParallelCalls int
	retryPolicy      RetryPolicy
}

func defaultEmbedConfig() embedConfig {
	return embedConfig{
		maxParallelCalls: 4,
		retryPolicy:      DefaultRetryPolicy(),
	}
}

// EmbedOption configures Embed and EmbedMany.
type EmbedOption func(*embedConfig)

func WithEmbedDimensions(d int) EmbedOption {
	return func(c *embedConfig) { c.dimensions = &d }
}

func WithEmbedTruncate(truncate bool) EmbedOption {
	return func(c *embedConfig) { c.truncate = &truncate }
}

func WithEmbedTaskType(taskType string) EmbedOption {
	return func(c *embedConfig) { c.taskType = taskType }
}

func WithEmbedHeaders(headers map[string]string) EmbedOption {
	return func(c *embedConfig) {
		if c.headers == nil {
			c.headers = make(map[string]string, len(headers))
		}
		maps.Copy(c.headers, headers)
	}
}

func WithEmbedProviderOptions(opts spec.ProviderOptions) EmbedOption {
	return func(c *embedConfig) { c.providerOptions.Merge(opts) }
}

func WithMaxParallelCalls(n int) EmbedOption {
	return func(c *embedConfig) {
		if n > 0 {
			c.maxParallelCalls = n
		}
	}
}

func WithEmbedRetryPolicy(p RetryPolicy) EmbedOption {
	return func(c *embedConfig) { c.retryPolicy = p }
}

// EmbedResult is the result of Embed for a single value.
type EmbedResult struct {
	Value            string
	Embedding        []float64
	Usage            spec.EmbedUsage
	Warnings         []spec.Warning
	Response         spec.ResponseMetadata
	ProviderMetadata spec.ProviderMetadata
}

// EmbedManyResult is the result of EmbedMany for a batch of values.
type EmbedManyResult struct {
	Values           []string
	Embeddings       [][]float64
	Usage            spec.EmbedUsage
	Warnings         []spec.Warning
	Responses        []spec.ResponseMetadata
	ProviderMetadata spec.ProviderMetadata
}

// Embed generates a single vector embedding.
func Embed(ctx context.Context, model spec.EmbeddingModel, value string, opts ...EmbedOption) (*EmbedResult, error) {
	if model == nil {
		return nil, fmt.Errorf("aisdk: nil embedding model: %w", spec.ErrInvalidRequest)
	}
	cfg := defaultEmbedConfig()
	for _, opt := range opts {
		if opt != nil {
			opt(&cfg)
		}
	}

	res, err := doWithRetry(ctx, cfg.retryPolicy, model.Provider(), model.ModelID(), func(ctx context.Context) (*spec.EmbedResult, error) {
		return model.DoEmbed(ctx, spec.EmbedOptions{
			Values:          []string{value},
			Dimensions:      cfg.dimensions,
			Truncate:        cfg.truncate,
			TaskType:        cfg.taskType,
			Headers:         cfg.headers,
			ProviderOptions: cfg.providerOptions.Clone(),
		})
	})
	if err != nil {
		return nil, err
	}
	if len(res.Embeddings) == 0 {
		return nil, fmt.Errorf("aisdk: provider returned empty embedding list")
	}
	return &EmbedResult{
		Value:            value,
		Embedding:        res.Embeddings[0],
		Usage:            res.Usage,
		Warnings:         res.Warnings,
		Response:         res.Response,
		ProviderMetadata: res.ProviderMetadata,
	}, nil
}

// EmbedMany generates embeddings for multiple values, automatically batching by
// model.MaxEmbeddingsPerCall() and running batches with bounded concurrency.
func EmbedMany(ctx context.Context, model spec.EmbeddingModel, values []string, opts ...EmbedOption) (*EmbedManyResult, error) {
	if model == nil {
		return nil, fmt.Errorf("aisdk: nil embedding model: %w", spec.ErrInvalidRequest)
	}
	cfg := defaultEmbedConfig()
	for _, opt := range opts {
		if opt != nil {
			opt(&cfg)
		}
	}
	if len(values) == 0 {
		return &EmbedManyResult{Values: values, Embeddings: [][]float64{}}, nil
	}

	batchSize := model.MaxEmbeddingsPerCall()
	if batchSize <= 0 || batchSize >= len(values) {
		res, err := doWithRetry(ctx, cfg.retryPolicy, model.Provider(), model.ModelID(), func(ctx context.Context) (*spec.EmbedResult, error) {
			return model.DoEmbed(ctx, spec.EmbedOptions{
				Values:          values,
				Dimensions:      cfg.dimensions,
				Truncate:        cfg.truncate,
				TaskType:        cfg.taskType,
				Headers:         cfg.headers,
				ProviderOptions: cfg.providerOptions.Clone(),
			})
		})
		if err != nil {
			return nil, err
		}
		if len(res.Embeddings) != len(values) {
			return nil, &spec.APIError{
				Provider: model.Provider(),
				ModelID:  model.ModelID(),
				Message:  fmt.Sprintf("embedding count mismatch: got %d, want %d", len(res.Embeddings), len(values)),
				Err:      spec.ErrAPI,
			}
		}
		return &EmbedManyResult{
			Values:           values,
			Embeddings:       res.Embeddings,
			Usage:            res.Usage,
			Warnings:         res.Warnings,
			Responses:        []spec.ResponseMetadata{res.Response},
			ProviderMetadata: res.ProviderMetadata,
		}, nil
	}

	type batch struct {
		start  int
		values []string
	}
	var batches []batch
	for i := 0; i < len(values); i += batchSize {
		end := min(i+batchSize, len(values))
		batches = append(batches, batch{start: i, values: values[i:end]})
	}

	parallel := cfg.maxParallelCalls
	if !model.SupportsParallelCalls() || parallel < 1 {
		parallel = 1
	}

	batchResults := make([]*spec.EmbedResult, len(batches))
	sem := make(chan struct{}, parallel)
	bctx, cancel := context.WithCancel(ctx)
	defer cancel()

	var (
		wg       sync.WaitGroup
		firstErr error
		errOnce  sync.Once
	)
	for idx, b := range batches {
		wg.Add(1)
		go func(i int, chunk batch) {
			defer wg.Done()
			select {
			case sem <- struct{}{}:
				defer func() { <-sem }()
			case <-bctx.Done():
				errOnce.Do(func() { firstErr = bctx.Err() })
				return
			}
			res, err := doWithRetry(bctx, cfg.retryPolicy, model.Provider(), model.ModelID(), func(ctx context.Context) (*spec.EmbedResult, error) {
				return model.DoEmbed(ctx, spec.EmbedOptions{
					Values:          chunk.values,
					Dimensions:      cfg.dimensions,
					Truncate:        cfg.truncate,
					TaskType:        cfg.taskType,
					Headers:         cfg.headers,
					ProviderOptions: cfg.providerOptions.Clone(),
				})
			})
			if err != nil {
				errOnce.Do(func() {
					firstErr = err
					cancel()
				})
				return
			}
			if len(res.Embeddings) != len(chunk.values) {
				errOnce.Do(func() {
					firstErr = &spec.APIError{
						Provider: model.Provider(),
						ModelID:  model.ModelID(),
						Message:  fmt.Sprintf("embedding count mismatch in batch %d: got %d, want %d", i, len(res.Embeddings), len(chunk.values)),
						Err:      spec.ErrAPI,
					}
					cancel()
				})
				return
			}
			batchResults[i] = res
		}(idx, b)
	}
	wg.Wait()
	if firstErr != nil {
		return nil, firstErr
	}

	out := &EmbedManyResult{
		Values:     values,
		Embeddings: make([][]float64, 0, len(values)),
		Responses:  make([]spec.ResponseMetadata, 0, len(batches)),
	}
	for _, br := range batchResults {
		out.Embeddings = append(out.Embeddings, br.Embeddings...)
		out.Usage.Tokens += br.Usage.Tokens
		out.Warnings = append(out.Warnings, br.Warnings...)
		out.Responses = append(out.Responses, br.Response)
		out.ProviderMetadata = mergeProviderMetadata(out.ProviderMetadata, br.ProviderMetadata)
	}
	return out, nil
}

func mergeProviderMetadata(dst, src spec.ProviderMetadata) spec.ProviderMetadata {
	if len(src) == 0 {
		return dst
	}
	if dst == nil {
		dst = make(spec.ProviderMetadata, len(src))
	}
	for ns, kvs := range src {
		if dst[ns] == nil {
			dst[ns] = make(map[string]any, len(kvs))
		}
		maps.Copy(dst[ns], kvs)
	}
	return dst
}
