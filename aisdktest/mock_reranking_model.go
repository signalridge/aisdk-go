package aisdktest

import (
	"context"
	"fmt"
	"sync"

	"github.com/signalridge/aisdk-go/spec"
)

// RerankResponse represents a single scripted outcome for
// [MockRerankingModel.DoRerank].
type RerankResponse struct {
	Result *spec.RerankResult
	Err    error
}

// MockRerankingModel is a concurrency-safe, in-process [spec.RerankingModel]
// implementation for the V4 specification, mirroring Vercel AI SDK's
// MockRerankingModelV4 defaults (provider "mock-provider", modelId
// "mock-model-id").
type MockRerankingModel struct {
	ProviderName string
	Model        string

	DoRerankFunc    func(ctx context.Context, opts spec.RerankOptions) (*spec.RerankResult, error)
	DefaultRerank   *RerankResponse
	RerankResponses []RerankResponse

	mu          sync.Mutex
	rerankCalls []spec.RerankOptions
	rerankIdx   int
}

var _ spec.RerankingModel = (*MockRerankingModel)(nil)

// RerankingModelOption configures a [MockRerankingModel].
type RerankingModelOption func(*MockRerankingModel)

// NewMockRerankingModel creates a [MockRerankingModel] configured by opts.
func NewMockRerankingModel(opts ...RerankingModelOption) *MockRerankingModel {
	m := &MockRerankingModel{}
	for _, opt := range opts {
		if opt != nil {
			opt(m)
		}
	}
	return m
}

// WithRerankProvider sets the provider identifier reported by Provider().
func WithRerankProvider(name string) RerankingModelOption {
	return func(m *MockRerankingModel) { m.ProviderName = name }
}

// WithRerankModelID sets the model identifier reported by ModelID().
func WithRerankModelID(id string) RerankingModelOption {
	return func(m *MockRerankingModel) { m.Model = id }
}

// WithDoRerank sets a custom callback for DoRerank calls.
func WithDoRerank(fn func(ctx context.Context, opts spec.RerankOptions) (*spec.RerankResult, error)) RerankingModelOption {
	return func(m *MockRerankingModel) { m.DoRerankFunc = fn }
}

// WithRerankResponse configures a single repeating outcome returned on every
// DoRerank call.
func WithRerankResponse(resp RerankResponse) RerankingModelOption {
	return func(m *MockRerankingModel) {
		r := resp
		m.DefaultRerank = &r
	}
}

// WithRerankResult configures a single repeating successful result returned on
// every DoRerank call.
func WithRerankResult(result *spec.RerankResult) RerankingModelOption {
	return WithRerankResponse(RerankResponse{Result: result})
}

// WithRerankResponses appends ordered per-call outcomes for DoRerank.
func WithRerankResponses(responses ...RerankResponse) RerankingModelOption {
	return func(m *MockRerankingModel) {
		m.RerankResponses = append(m.RerankResponses, responses...)
	}
}

// WithRerankResults appends ordered per-call successful results for DoRerank.
func WithRerankResults(results ...*spec.RerankResult) RerankingModelOption {
	return func(m *MockRerankingModel) {
		for _, r := range results {
			m.RerankResponses = append(m.RerankResponses, RerankResponse{Result: r})
		}
	}
}

// SpecVersion returns [spec.SpecVersionV4].
func (m *MockRerankingModel) SpecVersion() string { return spec.SpecVersionV4 }

// Provider returns the configured provider name or "mock-provider".
func (m *MockRerankingModel) Provider() string {
	if m.ProviderName != "" {
		return m.ProviderName
	}
	return defaultProviderName
}

// ModelID returns the configured model ID or "mock-model-id" (matching Vercel
// MockRerankingModelV4).
func (m *MockRerankingModel) ModelID() string {
	if m.Model != "" {
		return m.Model
	}
	return defaultModelID
}

// DoRerank records a deep copy of opts and dispatches to DoRerankFunc,
// RerankResponses, DefaultRerank, or returns [ErrNotImplemented].
func (m *MockRerankingModel) DoRerank(ctx context.Context, opts spec.RerankOptions) (*spec.RerankResult, error) {
	m.mu.Lock()
	idx := m.rerankIdx
	m.rerankIdx++
	m.rerankCalls = append(m.rerankCalls, cloneRerankOptions(opts))
	fn := m.DoRerankFunc
	def := m.DefaultRerank
	total := len(m.RerankResponses)
	var (
		hasResp bool
		resp    RerankResponse
	)
	if idx < total {
		hasResp = true
		resp = m.RerankResponses[idx]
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
			return nil, fmt.Errorf("aisdktest: MockRerankingModel.DoRerank called %d time(s), only %d scripted response(s) configured", idx+1, total)
		}
		return deliverRerankResponse(resp)
	}
	if def != nil {
		return deliverRerankResponse(*def)
	}
	return nil, ErrNotImplemented
}

func deliverRerankResponse(resp RerankResponse) (*spec.RerankResult, error) {
	if resp.Err != nil {
		return nil, resp.Err
	}
	if resp.Result == nil {
		return &spec.RerankResult{}, nil
	}
	return resp.Result, nil
}

// DoRerankCalls returns a snapshot of all [spec.RerankOptions] passed to DoRerank.
func (m *MockRerankingModel) DoRerankCalls() []spec.RerankOptions {
	m.mu.Lock()
	defer m.mu.Unlock()
	out := make([]spec.RerankOptions, len(m.rerankCalls))
	for i, c := range m.rerankCalls {
		out[i] = cloneRerankOptions(c)
	}
	return out
}

// Reset clears captured call history and rewinds scripted response cursors to 0.
func (m *MockRerankingModel) Reset() {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.rerankCalls = nil
	m.rerankIdx = 0
}

func cloneRerankOptions(opts spec.RerankOptions) spec.RerankOptions {
	cp := opts
	cp.TopN = clonePtr(opts.TopN)
	cp.MaxChunksPerDoc = clonePtr(opts.MaxChunksPerDoc)
	if opts.Documents != nil {
		cp.Documents = make([]spec.RerankDocument, len(opts.Documents))
		for i, doc := range opts.Documents {
			doc.JSON = cloneRawMessage(doc.JSON)
			cp.Documents[i] = doc
		}
	}
	cp.Headers = cloneStringMap(opts.Headers)
	cp.ProviderOptions = cloneProviderOptions(opts.ProviderOptions)
	return cp
}
