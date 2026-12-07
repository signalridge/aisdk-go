package aisdktest

import (
	"context"
	"fmt"
	"sync"

	"github.com/signalridge/aisdk-go/spec"
)

const defaultRerankingModel = "mock-reranking-model"

// RerankResponse represents a single scripted outcome for
// [MockRerankingModel.DoRerank].
type RerankResponse struct {
	Result *spec.RerankResult
	Err    error
}

// MockRerankingModel is a concurrency-safe, in-process [spec.RerankingModel]
// implementation for the V4 specification.
type MockRerankingModel struct {
	ProviderName string
	Model        string

	DoRerankFunc    func(ctx context.Context, opts spec.RerankOptions) (*spec.RerankResult, error)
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

// WithRerankResponses appends scripted per-call outcomes for DoRerank.
func WithRerankResponses(responses ...RerankResponse) RerankingModelOption {
	return func(m *MockRerankingModel) {
		m.RerankResponses = append(m.RerankResponses, responses...)
	}
}

// WithRerankResults appends scripted successful results for DoRerank.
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

// ModelID returns the configured model ID or "mock-reranking-model".
func (m *MockRerankingModel) ModelID() string {
	if m.Model != "" {
		return m.Model
	}
	return defaultRerankingModel
}

// DoRerank records opts and dispatches to DoRerankFunc or the next scripted
// entry in RerankResponses.
func (m *MockRerankingModel) DoRerank(ctx context.Context, opts spec.RerankOptions) (*spec.RerankResult, error) {
	m.mu.Lock()
	idx := m.rerankIdx
	m.rerankIdx++
	m.rerankCalls = append(m.rerankCalls, cloneRerankOptions(opts))
	fn := m.DoRerankFunc
	var (
		hasResp bool
		resp    RerankResponse
		total   = len(m.RerankResponses)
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
	if !hasResp {
		return nil, fmt.Errorf("aisdktest: MockRerankingModel.DoRerank called %d time(s), only %d scripted response(s) configured", idx+1, total)
	}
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
	copy(out, m.rerankCalls)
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
	if opts.Documents != nil {
		cp.Documents = append([]spec.RerankDocument(nil), opts.Documents...)
	}
	if opts.Headers != nil {
		cp.Headers = make(map[string]string, len(opts.Headers))
		for k, v := range opts.Headers {
			cp.Headers[k] = v
		}
	}
	return cp
}
