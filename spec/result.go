package spec

import (
	"encoding/json"
	"iter"
	"net/http"
	"strings"
	"sync"
	"time"
)

// FinishReason represents unified completion termination reasons aligned with
// LanguageModelV4FinishReason.
type FinishReason string

const (
	FinishReasonStop          FinishReason = "stop"
	FinishReasonLength        FinishReason = "length"
	FinishReasonContentFilter FinishReason = "content-filter"
	FinishReasonToolCalls     FinishReason = "tool-calls"
	FinishReasonError         FinishReason = "error"
	FinishReasonOther         FinishReason = "other"
)

// Usage tracks token consumption across a step or full multi-step generation.
type Usage struct {
	InputTokens         int `json:"inputTokens"`
	OutputTokens        int `json:"outputTokens"`
	TotalTokens         int `json:"totalTokens"`
	ReasoningTokens     int `json:"reasoningTokens,omitempty"`
	CachedInputTokens   int `json:"cachedInputTokens,omitempty"`
	CacheCreationTokens int `json:"cacheCreationTokens,omitempty"`
	CacheReadTokens     int `json:"cacheReadTokens,omitempty"`
}

// Add returns the sum of two Usage structs.
func (u Usage) Add(other Usage) Usage {
	out := Usage{
		InputTokens:         u.InputTokens + other.InputTokens,
		OutputTokens:        u.OutputTokens + other.OutputTokens,
		TotalTokens:         u.TotalTokens + other.TotalTokens,
		ReasoningTokens:     u.ReasoningTokens + other.ReasoningTokens,
		CachedInputTokens:   u.CachedInputTokens + other.CachedInputTokens,
		CacheCreationTokens: u.CacheCreationTokens + other.CacheCreationTokens,
		CacheReadTokens:     u.CacheReadTokens + other.CacheReadTokens,
	}
	if out.TotalTokens == 0 && (out.InputTokens > 0 || out.OutputTokens > 0) {
		out.TotalTokens = out.InputTokens + out.OutputTokens
	}
	return out
}

// Warning reports non-fatal compatibility or unsupported-setting notices.
type Warning struct {
	Type    string `json:"type"` // "unsupported-setting", "unsupported-tool", "compatibility", "other"
	Setting string `json:"setting,omitempty"`
	Message string `json:"message"`
}

// RequestMetadata holds optional captured request details.
type RequestMetadata struct {
	Body json.RawMessage `json:"body,omitempty"`
}

// ResponseMetadata holds provider response metadata.
type ResponseMetadata struct {
	ID        string          `json:"id,omitempty"`
	Timestamp time.Time       `json:"timestamp,omitempty"`
	ModelID   string          `json:"modelId,omitempty"`
	Headers   http.Header     `json:"headers,omitempty"`
	Body      json.RawMessage `json:"body,omitempty"`
}

// GenerateResult is the return value of LanguageModel.DoGenerate.
type GenerateResult struct {
	Content          ContentParts     `json:"content"`
	FinishReason     FinishReason     `json:"finishReason"`
	RawFinishReason  string           `json:"rawFinishReason,omitempty"`
	Usage            Usage            `json:"usage"`
	Warnings         []Warning        `json:"warnings,omitempty"`
	Request          RequestMetadata  `json:"request,omitempty"`
	Response         ResponseMetadata `json:"response,omitempty"`
	ProviderMetadata ProviderMetadata `json:"providerMetadata,omitempty"`
}

// Text concatenates all TextPart items in Content.
func (r *GenerateResult) Text() string {
	if r == nil {
		return ""
	}
	var sb strings.Builder
	for _, p := range r.Content {
		if tp, ok := p.(TextPart); ok {
			sb.WriteString(tp.Text)
		} else if tp, ok := p.(*TextPart); ok && tp != nil {
			sb.WriteString(tp.Text)
		}
	}
	return sb.String()
}

// Reasoning concatenates all ReasoningPart text items in Content.
func (r *GenerateResult) Reasoning() string {
	if r == nil {
		return ""
	}
	var sb strings.Builder
	for _, p := range r.Content {
		if rp, ok := p.(ReasoningPart); ok {
			sb.WriteString(rp.Text)
		} else if rp, ok := p.(*ReasoningPart); ok && rp != nil {
			sb.WriteString(rp.Text)
		}
	}
	return sb.String()
}

// ToolCalls extracts all ToolCallPart items in Content.
func (r *GenerateResult) ToolCalls() []ToolCallPart {
	if r == nil {
		return nil
	}
	var out []ToolCallPart
	for _, p := range r.Content {
		if tc, ok := p.(ToolCallPart); ok {
			out = append(out, tc)
		} else if tc, ok := p.(*ToolCallPart); ok && tc != nil {
			out = append(out, *tc)
		}
	}
	return out
}

// StreamPartType identifies each event emitted during streaming.
type StreamPartType string

const (
	StreamPartStreamStart      StreamPartType = "stream-start"
	StreamPartResponseMetadata StreamPartType = "response-metadata"
	StreamPartTextStart        StreamPartType = "text-start"
	StreamPartTextDelta        StreamPartType = "text-delta"
	StreamPartTextEnd          StreamPartType = "text-end"
	StreamPartReasoningStart   StreamPartType = "reasoning-start"
	StreamPartReasoningDelta   StreamPartType = "reasoning-delta"
	StreamPartReasoningEnd     StreamPartType = "reasoning-end"
	StreamPartToolInputStart   StreamPartType = "tool-input-start"
	StreamPartToolInputDelta   StreamPartType = "tool-input-delta"
	StreamPartToolInputEnd     StreamPartType = "tool-input-end"
	StreamPartToolCall         StreamPartType = "tool-call"
	StreamPartToolResult       StreamPartType = "tool-result"
	StreamPartFile             StreamPartType = "file"
	StreamPartSource           StreamPartType = "source"
	StreamPartStepStart        StreamPartType = "step-start"
	StreamPartStepFinish       StreamPartType = "step-finish"
	StreamPartFinish           StreamPartType = "finish"
	StreamPartError            StreamPartType = "error"
	StreamPartRaw              StreamPartType = "raw"
)

// StreamPart is a flat discriminated event struct for allocation-light token streaming.
type StreamPart struct {
	Type StreamPartType

	ID string

	Delta        string
	Signature    string
	RedactedData string

	ToolCallID       string
	ToolName         string
	ToolInput        json.RawMessage
	ProviderExecuted bool
	Invalid          bool
	ErrorText        string

	ToolResult *ToolResultPart
	File       *FilePart
	Source     *SourcePart

	Warnings         []Warning
	Response         *ResponseMetadata
	FinishReason     FinishReason
	RawFinishReason  string
	Usage            *Usage
	StepIndex        int
	Err              error
	RawValue         json.RawMessage
	ProviderMetadata ProviderMetadata
}

// MarshalJSON serializes StreamPart using V4 camelCase field names
// tailored to the part's Type discriminator.
func (p StreamPart) MarshalJSON() ([]byte, error) {
	switch p.Type {
	case StreamPartStreamStart:
		return json.Marshal(struct {
			Type     StreamPartType `json:"type"`
			Warnings []Warning      `json:"warnings"`
		}{Type: p.Type, Warnings: nonNilSlice(p.Warnings)})
	case StreamPartResponseMetadata:
		type metaWire struct {
			Type      StreamPartType `json:"type"`
			ID        string         `json:"id,omitempty"`
			Timestamp string         `json:"timestamp,omitempty"`
			ModelID   string         `json:"modelId,omitempty"`
		}
		w := metaWire{Type: p.Type}
		if p.Response != nil {
			w.ID = p.Response.ID
			if !p.Response.Timestamp.IsZero() {
				w.Timestamp = p.Response.Timestamp.UTC().Format(time.RFC3339Nano)
			}
			w.ModelID = p.Response.ModelID
		}
		return json.Marshal(w)
	case StreamPartTextStart, StreamPartTextEnd, StreamPartReasoningStart, StreamPartReasoningEnd:
		return json.Marshal(struct {
			Type             StreamPartType   `json:"type"`
			ID               string           `json:"id"`
			ProviderMetadata ProviderMetadata `json:"providerMetadata,omitempty"`
		}{Type: p.Type, ID: p.ID, ProviderMetadata: p.ProviderMetadata})
	case StreamPartTextDelta, StreamPartReasoningDelta:
		return json.Marshal(struct {
			Type             StreamPartType   `json:"type"`
			ID               string           `json:"id"`
			Delta            string           `json:"delta"`
			ProviderMetadata ProviderMetadata `json:"providerMetadata,omitempty"`
		}{Type: p.Type, ID: p.ID, Delta: p.Delta, ProviderMetadata: p.ProviderMetadata})
	case StreamPartToolInputStart:
		id := p.ToolCallID
		if id == "" {
			id = p.ID
		}
		return json.Marshal(struct {
			Type             StreamPartType   `json:"type"`
			ID               string           `json:"id"`
			ToolName         string           `json:"toolName"`
			ProviderExecuted bool             `json:"providerExecuted,omitempty"`
			ProviderMetadata ProviderMetadata `json:"providerMetadata,omitempty"`
		}{Type: p.Type, ID: id, ToolName: p.ToolName, ProviderExecuted: p.ProviderExecuted, ProviderMetadata: p.ProviderMetadata})
	case StreamPartToolInputDelta:
		id := p.ToolCallID
		if id == "" {
			id = p.ID
		}
		return json.Marshal(struct {
			Type             StreamPartType   `json:"type"`
			ID               string           `json:"id"`
			Delta            string           `json:"delta"`
			ProviderMetadata ProviderMetadata `json:"providerMetadata,omitempty"`
		}{Type: p.Type, ID: id, Delta: p.Delta, ProviderMetadata: p.ProviderMetadata})
	case StreamPartToolInputEnd:
		id := p.ToolCallID
		if id == "" {
			id = p.ID
		}
		return json.Marshal(struct {
			Type             StreamPartType   `json:"type"`
			ID               string           `json:"id"`
			ProviderMetadata ProviderMetadata `json:"providerMetadata,omitempty"`
		}{Type: p.Type, ID: id, ProviderMetadata: p.ProviderMetadata})
	case StreamPartToolCall:
		return json.Marshal(struct {
			Type             StreamPartType   `json:"type"`
			ToolCallID       string           `json:"toolCallId"`
			ToolName         string           `json:"toolName"`
			Input            string           `json:"input"`
			ProviderExecuted bool             `json:"providerExecuted,omitempty"`
			ProviderMetadata ProviderMetadata `json:"providerMetadata,omitempty"`
		}{
			Type:             p.Type,
			ToolCallID:       p.ToolCallID,
			ToolName:         p.ToolName,
			Input:            string(p.ToolInput),
			ProviderExecuted: p.ProviderExecuted,
			ProviderMetadata: p.ProviderMetadata,
		})
	case StreamPartToolResult:
		var out any
		var isErr bool
		if p.ToolResult != nil {
			isErr = p.ToolResult.IsError
			if p.ToolResult.Output.Type == "json" && len(p.ToolResult.Output.JSON) > 0 {
				out = p.ToolResult.Output.JSON
			} else {
				out = p.ToolResult.Output.String()
			}
		}
		return json.Marshal(struct {
			Type       StreamPartType `json:"type"`
			ToolCallID string         `json:"toolCallId"`
			ToolName   string         `json:"toolName"`
			Result     any            `json:"result"`
			IsError    bool           `json:"isError,omitempty"`
		}{Type: p.Type, ToolCallID: p.ToolCallID, ToolName: p.ToolName, Result: out, IsError: isErr})
	case StreamPartSource:
		if p.Source != nil {
			return json.Marshal(struct {
				Type StreamPartType `json:"type"`
				SourcePart
			}{Type: p.Type, SourcePart: *p.Source})
		}
		return json.Marshal(struct {
			Type StreamPartType `json:"type"`
		}{Type: p.Type})
	case StreamPartFile:
		if p.File != nil {
			return json.Marshal(struct {
				Type StreamPartType `json:"type"`
				FilePart
			}{Type: p.Type, FilePart: *p.File})
		}
		return json.Marshal(struct {
			Type StreamPartType `json:"type"`
		}{Type: p.Type})
	case StreamPartFinish:
		return json.Marshal(struct {
			Type             StreamPartType   `json:"type"`
			FinishReason     FinishReason     `json:"finishReason"`
			RawFinishReason  string           `json:"rawFinishReason,omitempty"`
			Usage            *Usage           `json:"usage,omitempty"`
			ProviderMetadata ProviderMetadata `json:"providerMetadata,omitempty"`
		}{
			Type:             p.Type,
			FinishReason:     p.FinishReason,
			RawFinishReason:  p.RawFinishReason,
			Usage:            p.Usage,
			ProviderMetadata: p.ProviderMetadata,
		})
	case StreamPartError:
		errText := ""
		if p.Err != nil {
			errText = p.Err.Error()
		}
		return json.Marshal(struct {
			Type  StreamPartType `json:"type"`
			Error string         `json:"error"`
		}{Type: p.Type, Error: errText})
	case StreamPartRaw:
		return json.Marshal(struct {
			Type     StreamPartType  `json:"type"`
			RawValue json.RawMessage `json:"rawValue"`
		}{Type: p.Type, RawValue: p.RawValue})
	default:
		return json.Marshal(struct {
			Type      StreamPartType `json:"type"`
			StepIndex int            `json:"stepIndex,omitempty"`
		}{Type: p.Type, StepIndex: p.StepIndex})
	}
}

func nonNilSlice[T any](s []T) []T {
	if s == nil {
		return []T{}
	}
	return s
}

// StreamResult wraps a single-use iter.Seq2 stream with an idempotent Close method.
type StreamResult struct {
	Stream   iter.Seq2[StreamPart, error]
	Request  RequestMetadata
	Response ResponseMetadata

	closeOnce sync.Once
	closeFn   func() error
	closeErr  error
}

// NewStreamResult constructs a StreamResult with an idempotent close callback.
func NewStreamResult(
	stream iter.Seq2[StreamPart, error],
	req RequestMetadata,
	resp ResponseMetadata,
	closeFn func() error,
) *StreamResult {
	return &StreamResult{
		Stream:   stream,
		Request:  req,
		Response: resp,
		closeFn:  closeFn,
	}
}

// Close releases the underlying stream resources (e.g. HTTP response body).
// It is safe to call multiple times or concurrently.
func (s *StreamResult) Close() error {
	if s == nil {
		return nil
	}
	s.closeOnce.Do(func() {
		if s.closeFn != nil {
			s.closeErr = s.closeFn()
		}
	})
	return s.closeErr
}
