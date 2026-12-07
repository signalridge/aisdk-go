package aisdktest

import (
	"context"
	"fmt"
	"sync"
	"time"

	"github.com/signalridge/aisdk-go/spec"
)

const (
	defaultProviderName = "mock-provider"
	defaultModelID      = "mock-model-id"
)

// DefaultCapabilities returns a permissive V4 [spec.ModelCapabilities] suitable
// for unit testing text generation, tool calling, structured outputs, reasoning,
// and multimodal inputs.
func DefaultCapabilities() spec.ModelCapabilities {
	return spec.ModelCapabilities{
		NativeJSONSchema: true,
		JSONObjectMode:   true,
		ToolCalling:      true,
		ForcedToolChoice: true,
		Vision:           true,
		PDF:              true,
		Reasoning:        true,
	}
}

// GenerateResponse represents a single scripted outcome for
// [MockLanguageModel.DoGenerate].
type GenerateResponse struct {
	Result *spec.GenerateResult
	Err    error
}

// StreamResponse represents a single scripted outcome for
// [MockLanguageModel.DoStream]. If Result is nil and Err is nil, Parts is
// wrapped automatically with [SimulateStream].
type StreamResponse struct {
	Result *spec.StreamResult
	Parts  []spec.StreamPart
	Err    error
}

// MockLanguageModel is a concurrency-safe, in-process [spec.LanguageModel]
// implementation for the V4 specification, mirroring Vercel AI SDK's
// MockLanguageModelV4.
//
// Dispatch precedence for DoGenerate / DoStream:
//  1. DoGenerateFunc / DoStreamFunc callback, when non-nil.
//  2. GenerateResponses / StreamResponses ordered per-call slice, when non-empty.
//  3. DefaultGenerate / DefaultStream repeating single value, when non-nil.
//  4. Otherwise returns [ErrNotImplemented].
//
// Every invocation records a deep copy of its [spec.CallOptions] for later
// inspection via [MockLanguageModel.DoGenerateCalls] and
// [MockLanguageModel.DoStreamCalls].
type MockLanguageModel struct {
	ProviderName      string
	Model             string
	ModelCapabilities *spec.ModelCapabilities

	DoGenerateFunc func(ctx context.Context, opts spec.CallOptions) (*spec.GenerateResult, error)
	DoStreamFunc   func(ctx context.Context, opts spec.CallOptions) (*spec.StreamResult, error)

	DefaultGenerate   *GenerateResponse
	DefaultStream     *StreamResponse
	GenerateResponses []GenerateResponse
	StreamResponses   []StreamResponse

	StreamInitialDelay time.Duration
	StreamChunkDelay   time.Duration

	mu            sync.Mutex
	generateCalls []spec.CallOptions
	streamCalls   []spec.CallOptions
	generateIdx   int
	streamIdx     int
}

var _ spec.LanguageModel = (*MockLanguageModel)(nil)

// LanguageModelOption configures a [MockLanguageModel].
type LanguageModelOption func(*MockLanguageModel)

// NewMockLanguageModel creates a [MockLanguageModel] configured by opts.
func NewMockLanguageModel(opts ...LanguageModelOption) *MockLanguageModel {
	m := &MockLanguageModel{}
	for _, opt := range opts {
		if opt != nil {
			opt(m)
		}
	}
	return m
}

// WithProvider sets the provider identifier reported by Provider().
func WithProvider(name string) LanguageModelOption {
	return func(m *MockLanguageModel) { m.ProviderName = name }
}

// WithModelID sets the model identifier reported by ModelID().
func WithModelID(id string) LanguageModelOption {
	return func(m *MockLanguageModel) { m.Model = id }
}

// WithCapabilities overrides the default capabilities reported by Capabilities().
func WithCapabilities(caps spec.ModelCapabilities) LanguageModelOption {
	return func(m *MockLanguageModel) {
		c := caps
		m.ModelCapabilities = &c
	}
}

// WithDoGenerate sets a custom callback for DoGenerate calls.
func WithDoGenerate(fn func(ctx context.Context, opts spec.CallOptions) (*spec.GenerateResult, error)) LanguageModelOption {
	return func(m *MockLanguageModel) { m.DoGenerateFunc = fn }
}

// WithDoStream sets a custom callback for DoStream calls.
func WithDoStream(fn func(ctx context.Context, opts spec.CallOptions) (*spec.StreamResult, error)) LanguageModelOption {
	return func(m *MockLanguageModel) { m.DoStreamFunc = fn }
}

// WithGenerateResponse configures a single repeating outcome returned on every
// DoGenerate call, mirroring Vercel AI SDK's single-result doGenerate form.
func WithGenerateResponse(resp GenerateResponse) LanguageModelOption {
	return func(m *MockLanguageModel) {
		r := resp
		m.DefaultGenerate = &r
	}
}

// WithGenerateResult configures a single repeating successful result returned
// on every DoGenerate call.
func WithGenerateResult(result *spec.GenerateResult) LanguageModelOption {
	return WithGenerateResponse(GenerateResponse{Result: result})
}

// WithGenerateResponses appends ordered per-call outcomes for DoGenerate.
func WithGenerateResponses(responses ...GenerateResponse) LanguageModelOption {
	return func(m *MockLanguageModel) {
		m.GenerateResponses = append(m.GenerateResponses, responses...)
	}
}

// WithGenerateResults appends ordered per-call successful results for DoGenerate.
func WithGenerateResults(results ...*spec.GenerateResult) LanguageModelOption {
	return func(m *MockLanguageModel) {
		for _, r := range results {
			m.GenerateResponses = append(m.GenerateResponses, GenerateResponse{Result: r})
		}
	}
}

// WithGenerateText appends one ordered plain-text DoGenerate response per string.
func WithGenerateText(texts ...string) LanguageModelOption {
	return func(m *MockLanguageModel) {
		for _, text := range texts {
			m.GenerateResponses = append(m.GenerateResponses, GenerateResponse{Result: TextResult(text)})
		}
	}
}

// WithStreamResponse configures a single repeating outcome returned on every
// DoStream call, mirroring Vercel AI SDK's single-result doStream form. When
// resp.Parts is supplied (with resp.Result == nil), each call creates a fresh
// [SimulateStream].
func WithStreamResponse(resp StreamResponse) LanguageModelOption {
	return func(m *MockLanguageModel) {
		r := resp
		if resp.Parts != nil {
			r.Parts = append([]spec.StreamPart(nil), resp.Parts...)
		}
		m.DefaultStream = &r
	}
}

// WithStreamResponses appends ordered per-call outcomes for DoStream.
func WithStreamResponses(responses ...StreamResponse) LanguageModelOption {
	return func(m *MockLanguageModel) {
		m.StreamResponses = append(m.StreamResponses, responses...)
	}
}

// WithStreamParts appends ordered scripted [spec.StreamPart] slices for DoStream.
func WithStreamParts(streams ...[]spec.StreamPart) LanguageModelOption {
	return func(m *MockLanguageModel) {
		for _, parts := range streams {
			cp := append([]spec.StreamPart(nil), parts...)
			m.StreamResponses = append(m.StreamResponses, StreamResponse{Parts: cp})
		}
	}
}

// WithStreamText appends ordered scripted text streams for DoStream, one stream
// per slice of text deltas.
func WithStreamText(streams ...[]string) LanguageModelOption {
	return func(m *MockLanguageModel) {
		for _, deltas := range streams {
			m.StreamResponses = append(m.StreamResponses, StreamResponse{Parts: TextStreamParts(deltas...)})
		}
	}
}

// WithStreamDelays configures initial and inter-chunk delays applied when
// wrapping scripted StreamResponse.Parts via [SimulateStream].
func WithStreamDelays(initial, chunk time.Duration) LanguageModelOption {
	return func(m *MockLanguageModel) {
		m.StreamInitialDelay = initial
		m.StreamChunkDelay = chunk
	}
}

// SpecVersion returns [spec.SpecVersionV4].
func (m *MockLanguageModel) SpecVersion() string { return spec.SpecVersionV4 }

// Provider returns the configured provider name or "mock-provider".
func (m *MockLanguageModel) Provider() string {
	if m.ProviderName != "" {
		return m.ProviderName
	}
	return defaultProviderName
}

// ModelID returns the configured model ID or "mock-model-id".
func (m *MockLanguageModel) ModelID() string {
	if m.Model != "" {
		return m.Model
	}
	return defaultModelID
}

// Capabilities returns the configured capabilities or [DefaultCapabilities].
func (m *MockLanguageModel) Capabilities() spec.ModelCapabilities {
	if m.ModelCapabilities != nil {
		return *m.ModelCapabilities
	}
	return DefaultCapabilities()
}

// DoGenerate records a deep copy of opts and dispatches to DoGenerateFunc,
// GenerateResponses, DefaultGenerate, or returns [ErrNotImplemented].
func (m *MockLanguageModel) DoGenerate(ctx context.Context, opts spec.CallOptions) (*spec.GenerateResult, error) {
	m.mu.Lock()
	idx := m.generateIdx
	m.generateIdx++
	m.generateCalls = append(m.generateCalls, cloneCallOptions(opts))
	fn := m.DoGenerateFunc
	def := m.DefaultGenerate
	total := len(m.GenerateResponses)
	var (
		hasResp bool
		resp    GenerateResponse
	)
	if idx < total {
		hasResp = true
		resp = m.GenerateResponses[idx]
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
			return nil, fmt.Errorf("aisdktest: MockLanguageModel.DoGenerate called %d time(s), only %d scripted response(s) configured", idx+1, total)
		}
		return deliverGenerateResponse(resp)
	}
	if def != nil {
		return deliverGenerateResponse(*def)
	}
	return nil, ErrNotImplemented
}

func deliverGenerateResponse(resp GenerateResponse) (*spec.GenerateResult, error) {
	if resp.Err != nil {
		return nil, resp.Err
	}
	if resp.Result == nil {
		return &spec.GenerateResult{FinishReason: spec.FinishReasonStop}, nil
	}
	return resp.Result, nil
}

// DoStream records a deep copy of opts and dispatches to DoStreamFunc,
// StreamResponses, DefaultStream, or returns [ErrNotImplemented].
func (m *MockLanguageModel) DoStream(ctx context.Context, opts spec.CallOptions) (*spec.StreamResult, error) {
	m.mu.Lock()
	idx := m.streamIdx
	m.streamIdx++
	m.streamCalls = append(m.streamCalls, cloneCallOptions(opts))
	fn := m.DoStreamFunc
	def := m.DefaultStream
	initialDelay := m.StreamInitialDelay
	chunkDelay := m.StreamChunkDelay
	total := len(m.StreamResponses)
	var (
		hasResp bool
		resp    StreamResponse
	)
	if idx < total {
		hasResp = true
		resp = m.StreamResponses[idx]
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
			return nil, fmt.Errorf("aisdktest: MockLanguageModel.DoStream called %d time(s), only %d scripted response(s) configured", idx+1, total)
		}
		return deliverStreamResponse(ctx, resp, initialDelay, chunkDelay)
	}
	if def != nil {
		return deliverStreamResponse(ctx, *def, initialDelay, chunkDelay)
	}
	return nil, ErrNotImplemented
}

func deliverStreamResponse(ctx context.Context, resp StreamResponse, initialDelay, chunkDelay time.Duration) (*spec.StreamResult, error) {
	if resp.Err != nil {
		return nil, resp.Err
	}
	if resp.Result != nil {
		return resp.Result, nil
	}
	return SimulateStream(ctx, resp.Parts,
		WithInitialDelay(initialDelay),
		WithChunkDelay(chunkDelay),
	), nil
}

// DoGenerateCalls returns a snapshot of all [spec.CallOptions] passed to DoGenerate.
func (m *MockLanguageModel) DoGenerateCalls() []spec.CallOptions {
	m.mu.Lock()
	defer m.mu.Unlock()
	out := make([]spec.CallOptions, len(m.generateCalls))
	for i, c := range m.generateCalls {
		out[i] = cloneCallOptions(c)
	}
	return out
}

// DoStreamCalls returns a snapshot of all [spec.CallOptions] passed to DoStream.
func (m *MockLanguageModel) DoStreamCalls() []spec.CallOptions {
	m.mu.Lock()
	defer m.mu.Unlock()
	out := make([]spec.CallOptions, len(m.streamCalls))
	for i, c := range m.streamCalls {
		out[i] = cloneCallOptions(c)
	}
	return out
}

// Reset clears captured call history and rewinds scripted response cursors to 0.
func (m *MockLanguageModel) Reset() {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.generateCalls = nil
	m.streamCalls = nil
	m.generateIdx = 0
	m.streamIdx = 0
}

// TextResult builds a [spec.GenerateResult] containing a single [spec.TextPart]
// with [spec.FinishReasonStop].
func TextResult(text string) *spec.GenerateResult {
	return &spec.GenerateResult{
		Content:      spec.ContentParts{spec.Text(text)},
		FinishReason: spec.FinishReasonStop,
	}
}

// ToolCallResult builds a [spec.GenerateResult] containing tool-call parts with
// [spec.FinishReasonToolCalls].
func ToolCallResult(calls ...spec.ToolCallPart) *spec.GenerateResult {
	parts := make(spec.ContentParts, len(calls))
	for i, c := range calls {
		parts[i] = c
	}
	return &spec.GenerateResult{
		Content:      parts,
		FinishReason: spec.FinishReasonToolCalls,
	}
}

// TextStreamParts builds a standard V4 stream part sequence (stream-start,
// text-start, text-delta for each delta, text-end, finish with stop).
func TextStreamParts(deltas ...string) []spec.StreamPart {
	parts := make([]spec.StreamPart, 0, len(deltas)+4)
	parts = append(parts,
		spec.StreamPart{Type: spec.StreamPartStreamStart},
		spec.StreamPart{Type: spec.StreamPartTextStart, ID: "text-0"},
	)
	for _, d := range deltas {
		parts = append(parts, spec.StreamPart{
			Type:  spec.StreamPartTextDelta,
			ID:    "text-0",
			Delta: d,
		})
	}
	parts = append(parts,
		spec.StreamPart{Type: spec.StreamPartTextEnd, ID: "text-0"},
		spec.StreamPart{Type: spec.StreamPartFinish, FinishReason: spec.FinishReasonStop},
	)
	return parts
}

// ToolCallStreamParts builds a standard V4 stream part sequence emitting the
// supplied tool calls followed by a tool-calls finish event.
func ToolCallStreamParts(calls ...spec.ToolCallPart) []spec.StreamPart {
	parts := make([]spec.StreamPart, 0, len(calls)+2)
	parts = append(parts, spec.StreamPart{Type: spec.StreamPartStreamStart})
	for _, c := range calls {
		parts = append(parts, spec.StreamPart{
			Type:             spec.StreamPartToolCall,
			ToolCallID:       c.ToolCallID,
			ToolName:         c.ToolName,
			ToolInput:        c.Input,
			ProviderExecuted: c.ProviderExecuted,
			Invalid:          c.Invalid,
			ErrorText:        c.ErrorText,
			ProviderMetadata: c.ProviderMetadata,
		})
	}
	parts = append(parts, spec.StreamPart{
		Type:         spec.StreamPartFinish,
		FinishReason: spec.FinishReasonToolCalls,
	})
	return parts
}

func cloneCallOptions(opts spec.CallOptions) spec.CallOptions {
	cp := opts
	cp.MaxOutputTokens = clonePtr(opts.MaxOutputTokens)
	cp.Temperature = clonePtr(opts.Temperature)
	cp.TopP = clonePtr(opts.TopP)
	cp.TopK = clonePtr(opts.TopK)
	cp.PresencePenalty = clonePtr(opts.PresencePenalty)
	cp.FrequencyPenalty = clonePtr(opts.FrequencyPenalty)
	cp.Seed = clonePtr(opts.Seed)
	if opts.Prompt != nil {
		cp.Prompt = make([]spec.Message, len(opts.Prompt))
		for i, msg := range opts.Prompt {
			cp.Prompt[i] = spec.Message{
				Role:            msg.Role,
				Content:         cloneContentParts(msg.Content),
				ProviderOptions: cloneProviderOptions(msg.ProviderOptions),
			}
		}
	}
	if opts.Tools != nil {
		cp.Tools = make([]spec.ToolDefinition, len(opts.Tools))
		for i, td := range opts.Tools {
			td.InputSchema = cloneRawMessage(td.InputSchema)
			td.Strict = clonePtr(td.Strict)
			cp.Tools[i] = td
		}
	}
	if opts.ToolChoice != nil {
		tc := *opts.ToolChoice
		cp.ToolChoice = &tc
	}
	if opts.ResponseFormat != nil {
		rf := *opts.ResponseFormat
		rf.Schema = cloneRawMessage(rf.Schema)
		rf.Strict = clonePtr(rf.Strict)
		cp.ResponseFormat = &rf
	}
	if opts.StopSequences != nil {
		cp.StopSequences = append([]string(nil), opts.StopSequences...)
	}
	cp.Headers = cloneStringMap(opts.Headers)
	cp.ProviderOptions = cloneProviderOptions(opts.ProviderOptions)
	return cp
}
