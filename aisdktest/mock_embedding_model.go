package aisdktest

import (
	"context"
	"fmt"
	"sync"

	"github.com/signalridge/aisdk-go/spec"
)

const defaultMaxEmbeddingsCall = 1

// EmbedResponse represents a single scripted outcome for
// [MockEmbeddingModel.DoEmbed].
type EmbedResponse struct {
	Result *spec.EmbedResult
	Err    error
}

// MockEmbeddingModel is a concurrency-safe, in-process [spec.EmbeddingModel]
// implementation for the V4 specification, mirroring Vercel AI SDK's
// MockEmbeddingModelV4 defaults (provider "mock-provider", modelId
// "mock-model-id", maxEmbeddingsPerCall 1, supportsParallelCalls false).
type MockEmbeddingModel struct {
	ProviderName  string
	Model         string
	MaxPerCall    int // 0 defaults to 1 (Vercel default); negative means unlimited (returns 0)
	ParallelCalls bool

	DoEmbedFunc    func(ctx context.Context, opts spec.EmbedOptions) (*spec.EmbedResult, error)
	DefaultEmbed   *EmbedResponse
	EmbedResponses []EmbedResponse

	mu         sync.Mutex
	embedCalls []spec.EmbedOptions
	embedIdx   int
}

var _ spec.EmbeddingModel = (*MockEmbeddingModel)(nil)

// EmbeddingModelOption configures a [MockEmbeddingModel].
type EmbeddingModelOption func(*MockEmbeddingModel)

// NewMockEmbeddingModel creates a [MockEmbeddingModel] configured by opts.
func NewMockEmbeddingModel(opts ...EmbeddingModelOption) *MockEmbeddingModel {
	m := &MockEmbeddingModel{}
	for _, opt := range opts {
		if opt != nil {
			opt(m)
		}
	}
	return m
}

// WithEmbeddingProvider sets the provider identifier reported by Provider().
func WithEmbeddingProvider(name string) EmbeddingModelOption {
	return func(m *MockEmbeddingModel) { m.ProviderName = name }
}

// WithEmbeddingModelID sets the model identifier reported by ModelID().
func WithEmbeddingModelID(id string) EmbeddingModelOption {
	return func(m *MockEmbeddingModel) { m.Model = id }
}

// WithMaxEmbeddingsPerCall sets MaxEmbeddingsPerCall(). Pass a negative value
// to indicate unlimited embeddings per call (MaxEmbeddingsPerCall() == 0).
func WithMaxEmbeddingsPerCall(n int) EmbeddingModelOption {
	return func(m *MockEmbeddingModel) { m.MaxPerCall = n }
}

// WithSupportsParallelCalls sets SupportsParallelCalls().
func WithSupportsParallelCalls(parallel bool) EmbeddingModelOption {
	return func(m *MockEmbeddingModel) { m.ParallelCalls = parallel }
}

// WithDoEmbed sets a custom callback for DoEmbed calls.
func WithDoEmbed(fn func(ctx context.Context, opts spec.EmbedOptions) (*spec.EmbedResult, error)) EmbeddingModelOption {
	return func(m *MockEmbeddingModel) { m.DoEmbedFunc = fn }
}

// WithEmbedResponse configures a single repeating outcome returned on every
// DoEmbed call, mirroring Vercel AI SDK's single-result doEmbed form.
func WithEmbedResponse(resp EmbedResponse) EmbeddingModelOption {
	return func(m *MockEmbeddingModel) {
		r := resp
		m.DefaultEmbed = &r
	}
}

// WithEmbedResult configures a single repeating successful result returned on
// every DoEmbed call.
func WithEmbedResult(result *spec.EmbedResult) EmbeddingModelOption {
	return WithEmbedResponse(EmbedResponse{Result: result})
}

// WithEmbedResponses appends ordered per-call outcomes for DoEmbed.
func WithEmbedResponses(responses ...EmbedResponse) EmbeddingModelOption {
	return func(m *MockEmbeddingModel) {
		m.EmbedResponses = append(m.EmbedResponses, responses...)
	}
}

// WithEmbedResults appends ordered per-call successful results for DoEmbed.
func WithEmbedResults(results ...*spec.EmbedResult) EmbeddingModelOption {
	return func(m *MockEmbeddingModel) {
		for _, r := range results {
			m.EmbedResponses = append(m.EmbedResponses, EmbedResponse{Result: r})
		}
	}
}

// WithEmbeddings appends one ordered DoEmbed batch per vector slice.
func WithEmbeddings(batches ...[][]float64) EmbeddingModelOption {
	return func(m *MockEmbeddingModel) {
		for _, batch := range batches {
			m.EmbedResponses = append(m.EmbedResponses, EmbedResponse{
				Result: EmbedVectorsResult(batch...),
			})
		}
	}
}

// EmbedVectorsResult builds a [spec.EmbedResult] from vector slices.
func EmbedVectorsResult(vectors ...[]float64) *spec.EmbedResult {
	copied := make([][]float64, len(vectors))
	for i, v := range vectors {
		copied[i] = append([]float64(nil), v...)
	}
	return &spec.EmbedResult{Embeddings: copied}
}

// SpecVersion returns [spec.SpecVersionV4].
func (m *MockEmbeddingModel) SpecVersion() string { return spec.SpecVersionV4 }

// Provider returns the configured provider name or "mock-provider".
func (m *MockEmbeddingModel) Provider() string {
	if m.ProviderName != "" {
		return m.ProviderName
	}
	return defaultProviderName
}

// ModelID returns the configured model ID or "mock-model-id" (matching Vercel
// MockEmbeddingModelV4).
func (m *MockEmbeddingModel) ModelID() string {
	if m.Model != "" {
		return m.Model
	}
	return defaultModelID
}

// MaxEmbeddingsPerCall returns MaxPerCall when positive, 1 when zero (matching
// Vercel MockEmbeddingModelV4's default of 1), or 0 (unlimited) when negative.
func (m *MockEmbeddingModel) MaxEmbeddingsPerCall() int {
	if m.MaxPerCall > 0 {
		return m.MaxPerCall
	}
	if m.MaxPerCall < 0 {
		return 0
	}
	return defaultMaxEmbeddingsCall
}

// SupportsParallelCalls returns ParallelCalls (defaults to false, matching
// Vercel MockEmbeddingModelV4).
func (m *MockEmbeddingModel) SupportsParallelCalls() bool {
	return m.ParallelCalls
}

// DoEmbed records a deep copy of opts and dispatches to DoEmbedFunc,
// EmbedResponses, DefaultEmbed, or returns [ErrNotImplemented].
func (m *MockEmbeddingModel) DoEmbed(ctx context.Context, opts spec.EmbedOptions) (*spec.EmbedResult, error) {
	m.mu.Lock()
	idx := m.embedIdx
	m.embedIdx++
	m.embedCalls = append(m.embedCalls, cloneEmbedOptions(opts))
	fn := m.DoEmbedFunc
	def := m.DefaultEmbed
	total := len(m.EmbedResponses)
	var (
		hasResp bool
		resp    EmbedResponse
	)
	if idx < total {
		hasResp = true
		resp = m.EmbedResponses[idx]
	}
	m.mu.Unlock()

	if fn != nil {
		return fn(ctx, opts)
	}
	if ctx != nil {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
	}
	if total > 0 {
		if !hasResp {
			return nil, fmt.Errorf("aisdktest: MockEmbeddingModel.DoEmbed called %d time(s), only %d scripted response(s) configured", idx+1, total)
		}
		return deliverEmbedResponse(resp)
	}
	if def != nil {
		return deliverEmbedResponse(*def)
	}
	return nil, ErrNotImplemented
}

func deliverEmbedResponse(resp EmbedResponse) (*spec.EmbedResult, error) {
	if resp.Err != nil {
		return nil, resp.Err
	}
	if resp.Result == nil {
		return &spec.EmbedResult{}, nil
	}
	return resp.Result, nil
}

// DoEmbedCalls returns a snapshot of all [spec.EmbedOptions] passed to DoEmbed.
func (m *MockEmbeddingModel) DoEmbedCalls() []spec.EmbedOptions {
	m.mu.Lock()
	defer m.mu.Unlock()
	out := make([]spec.EmbedOptions, len(m.embedCalls))
	for i, c := range m.embedCalls {
		out[i] = cloneEmbedOptions(c)
	}
	return out
}

// Reset clears captured call history and rewinds scripted response cursors to 0.
func (m *MockEmbeddingModel) Reset() {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.embedCalls = nil
	m.embedIdx = 0
}

func cloneEmbedOptions(opts spec.EmbedOptions) spec.EmbedOptions {
	cp := opts
	cp.Dimensions = clonePtr(opts.Dimensions)
	cp.Truncate = clonePtr(opts.Truncate)
	if opts.Values != nil {
		cp.Values = append([]string(nil), opts.Values...)
	}
	cp.Headers = cloneStringMap(opts.Headers)
	cp.ProviderOptions = cloneProviderOptions(opts.ProviderOptions)
	return cp
}
