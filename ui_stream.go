package aisdk

import (
	"encoding/base64"
	"encoding/json"
	"fmt"
	"io"
	"maps"
	"net/http"
	"strings"

	"github.com/signalridge/aisdk-go/spec"
)

// UI Message Stream Protocol v1 header constants.
const (
	UIStreamHeaderName    = "x-vercel-ai-ui-message-stream"
	UIStreamHeaderVersion = "v1"
)

// DefaultUIStreamErrorMessage is the default masked error message emitted
// so internal error details are never leaked to browser clients.
const DefaultUIStreamErrorMessage = "An error occurred."

// UIMessageChunk is a single event frame in the UI Message Stream v1 SSE protocol.
type UIMessageChunk struct {
	Type string

	// start / finish / message-metadata
	MessageID       string
	MessageMetadata any
	FinishReason    spec.FinishReason

	// text-* / reasoning-* / data-*
	ID    string
	Delta string

	// tool-input-* / tool-output-*
	ToolCallID       string
	ToolName         string
	InputTextDelta   string
	Input            json.RawMessage
	RawInput         string // Raw string input for tool-input-error when JSON is invalid
	Output           any
	ErrorText        string
	ProviderExecuted bool
	Dynamic          bool

	// source-url / source-document / file
	SourceID  string
	URL       string
	Title     string
	MediaType string
	Filename  string

	// data-*
	Data      any
	Transient bool

	// abort
	Reason string

	// optional providerMetadata
	ProviderMetadata spec.ProviderMetadata
}

// MarshalJSON encodes UIMessageChunk into the UI Message Stream v1 JSON wire shape.
func (c UIMessageChunk) MarshalJSON() ([]byte, error) {
	switch c.Type {
	case "start":
		return json.Marshal(struct {
			Type            string `json:"type"`
			MessageID       string `json:"messageId,omitempty"`
			MessageMetadata any    `json:"messageMetadata,omitempty"`
		}{Type: "start", MessageID: c.MessageID, MessageMetadata: c.MessageMetadata})

	case "message-metadata":
		return json.Marshal(struct {
			Type            string `json:"type"`
			MessageMetadata any    `json:"messageMetadata"`
		}{Type: "message-metadata", MessageMetadata: c.MessageMetadata})

	case "text-start", "text-end", "reasoning-start", "reasoning-end":
		return json.Marshal(struct {
			Type             string                `json:"type"`
			ID               string                `json:"id"`
			ProviderMetadata spec.ProviderMetadata `json:"providerMetadata,omitempty"`
		}{Type: c.Type, ID: c.ID, ProviderMetadata: c.ProviderMetadata})

	case "text-delta", "reasoning-delta":
		return json.Marshal(struct {
			Type             string                `json:"type"`
			ID               string                `json:"id"`
			Delta            string                `json:"delta"`
			ProviderMetadata spec.ProviderMetadata `json:"providerMetadata,omitempty"`
		}{Type: c.Type, ID: c.ID, Delta: c.Delta, ProviderMetadata: c.ProviderMetadata})

	case "tool-input-start":
		return json.Marshal(struct {
			Type             string `json:"type"`
			ToolCallID       string `json:"toolCallId"`
			ToolName         string `json:"toolName"`
			ProviderExecuted bool   `json:"providerExecuted,omitempty"`
			Dynamic          bool   `json:"dynamic,omitempty"`
		}{Type: "tool-input-start", ToolCallID: c.ToolCallID, ToolName: c.ToolName, ProviderExecuted: c.ProviderExecuted, Dynamic: c.Dynamic})

	case "tool-input-delta":
		return json.Marshal(struct {
			Type           string `json:"type"`
			ToolCallID     string `json:"toolCallId"`
			InputTextDelta string `json:"inputTextDelta"`
		}{Type: "tool-input-delta", ToolCallID: c.ToolCallID, InputTextDelta: c.InputTextDelta})

	case "tool-input-available":
		input := c.Input
		if len(input) == 0 {
			input = json.RawMessage(`{}`)
		}
		// Never fail MarshalJSON mid-SSE on malformed/truncated tool JSON; downgrade to tool-input-error.
		if !json.Valid(input) {
			errText := c.ErrorText
			if errText == "" {
				errText = "Invalid tool input JSON"
			}
			return json.Marshal(struct {
				Type             string `json:"type"`
				ToolCallID       string `json:"toolCallId"`
				ToolName         string `json:"toolName"`
				Input            string `json:"input"`
				ErrorText        string `json:"errorText"`
				ProviderExecuted bool   `json:"providerExecuted,omitempty"`
				Dynamic          bool   `json:"dynamic,omitempty"`
			}{
				Type:             "tool-input-error",
				ToolCallID:       c.ToolCallID,
				ToolName:         c.ToolName,
				Input:            string(input),
				ErrorText:        errText,
				ProviderExecuted: c.ProviderExecuted,
				Dynamic:          c.Dynamic,
			})
		}
		return json.Marshal(struct {
			Type             string                `json:"type"`
			ToolCallID       string                `json:"toolCallId"`
			ToolName         string                `json:"toolName"`
			Input            json.RawMessage       `json:"input"`
			ProviderExecuted bool                  `json:"providerExecuted,omitempty"`
			Dynamic          bool                  `json:"dynamic,omitempty"`
			ProviderMetadata spec.ProviderMetadata `json:"providerMetadata,omitempty"`
		}{
			Type:             "tool-input-available",
			ToolCallID:       c.ToolCallID,
			ToolName:         c.ToolName,
			Input:            input,
			ProviderExecuted: c.ProviderExecuted,
			Dynamic:          c.Dynamic,
			ProviderMetadata: c.ProviderMetadata,
		})

	case "tool-input-error":
		rawIn := c.RawInput
		if rawIn == "" && len(c.Input) > 0 {
			rawIn = string(c.Input)
		}
		errText := c.ErrorText
		if errText == "" {
			errText = "Invalid tool input"
		}
		return json.Marshal(struct {
			Type             string                `json:"type"`
			ToolCallID       string                `json:"toolCallId"`
			ToolName         string                `json:"toolName"`
			Input            string                `json:"input"`
			ErrorText        string                `json:"errorText"`
			ProviderExecuted bool                  `json:"providerExecuted,omitempty"`
			Dynamic          bool                  `json:"dynamic,omitempty"`
			ProviderMetadata spec.ProviderMetadata `json:"providerMetadata,omitempty"`
		}{
			Type:             "tool-input-error",
			ToolCallID:       c.ToolCallID,
			ToolName:         c.ToolName,
			Input:            rawIn,
			ErrorText:        errText,
			ProviderExecuted: c.ProviderExecuted,
			Dynamic:          c.Dynamic,
			ProviderMetadata: c.ProviderMetadata,
		})

	case "tool-output-available":
		return json.Marshal(struct {
			Type             string `json:"type"`
			ToolCallID       string `json:"toolCallId"`
			Output           any    `json:"output"`
			ProviderExecuted bool   `json:"providerExecuted,omitempty"`
			Dynamic          bool   `json:"dynamic,omitempty"`
		}{Type: "tool-output-available", ToolCallID: c.ToolCallID, Output: c.Output, ProviderExecuted: c.ProviderExecuted, Dynamic: c.Dynamic})

	case "tool-output-error":
		return json.Marshal(struct {
			Type             string `json:"type"`
			ToolCallID       string `json:"toolCallId"`
			ErrorText        string `json:"errorText"`
			ProviderExecuted bool   `json:"providerExecuted,omitempty"`
			Dynamic          bool   `json:"dynamic,omitempty"`
		}{Type: "tool-output-error", ToolCallID: c.ToolCallID, ErrorText: c.ErrorText, ProviderExecuted: c.ProviderExecuted, Dynamic: c.Dynamic})

	case "source-url":
		return json.Marshal(struct {
			Type             string                `json:"type"`
			SourceID         string                `json:"sourceId"`
			URL              string                `json:"url"`
			Title            string                `json:"title,omitempty"`
			ProviderMetadata spec.ProviderMetadata `json:"providerMetadata,omitempty"`
		}{Type: "source-url", SourceID: c.SourceID, URL: c.URL, Title: c.Title, ProviderMetadata: c.ProviderMetadata})

	case "source-document":
		return json.Marshal(struct {
			Type             string                `json:"type"`
			SourceID         string                `json:"sourceId"`
			MediaType        string                `json:"mediaType"`
			Title            string                `json:"title"`
			Filename         string                `json:"filename,omitempty"`
			ProviderMetadata spec.ProviderMetadata `json:"providerMetadata,omitempty"`
		}{Type: "source-document", SourceID: c.SourceID, MediaType: c.MediaType, Title: c.Title, Filename: c.Filename, ProviderMetadata: c.ProviderMetadata})

	case "file":
		return json.Marshal(struct {
			Type             string                `json:"type"`
			URL              string                `json:"url"`
			MediaType        string                `json:"mediaType"`
			ProviderMetadata spec.ProviderMetadata `json:"providerMetadata,omitempty"`
		}{Type: "file", URL: c.URL, MediaType: c.MediaType, ProviderMetadata: c.ProviderMetadata})

	case "start-step", "finish-step":
		return json.Marshal(struct {
			Type string `json:"type"`
		}{Type: c.Type})

	case "finish":
		// uiMessageChunkSchema allows: stop | length | content-filter | tool-calls | error | interrupted | other.
		// Omit finishReason when unknown/empty so UI stream schema validation never fails.
		fr := uiFinishReason(c.FinishReason)
		return json.Marshal(struct {
			Type            string `json:"type"`
			FinishReason    string `json:"finishReason,omitempty"`
			MessageMetadata any    `json:"messageMetadata,omitempty"`
		}{Type: "finish", FinishReason: fr, MessageMetadata: c.MessageMetadata})

	case "error":
		return json.Marshal(struct {
			Type      string `json:"type"`
			ErrorText string `json:"errorText"`
		}{Type: "error", ErrorText: c.ErrorText})

	case "abort":
		return json.Marshal(struct {
			Type   string `json:"type"`
			Reason string `json:"reason,omitempty"`
		}{Type: "abort", Reason: c.Reason})

	default:
		if strings.HasPrefix(c.Type, "data-") {
			return json.Marshal(struct {
				Type      string `json:"type"`
				ID        string `json:"id,omitempty"`
				Data      any    `json:"data"`
				Transient bool   `json:"transient,omitempty"`
			}{Type: c.Type, ID: c.ID, Data: c.Data, Transient: c.Transient})
		}
		return nil, fmt.Errorf("aisdk: unsupported UIMessageChunk type %q", c.Type)
	}
}

func uiFinishReason(fr spec.FinishReason) string {
	switch fr {
	case spec.FinishReasonStop,
		spec.FinishReasonLength,
		spec.FinishReasonContentFilter,
		spec.FinishReasonToolCalls,
		spec.FinishReasonError,
		spec.FinishReasonOther:
		return string(fr)
	default:
		return ""
	}
}

// UIMessageStreamWriter writes UI Message Stream v1 SSE frames to an io.Writer.
type UIMessageStreamWriter struct {
	w       io.Writer
	flusher http.Flusher
	tap     func(UIMessageChunk) // internal: observes every chunk before it is written
}

// NewUIMessageStreamWriter creates a writer targeting w (automatically flushing if w is an http.Flusher).
func NewUIMessageStreamWriter(w io.Writer) *UIMessageStreamWriter {
	flusher, _ := w.(http.Flusher)
	return &UIMessageStreamWriter{w: w, flusher: flusher}
}

// WriteChunk encodes chunk as `data: <json>\n\n` and flushes.
func (sw *UIMessageStreamWriter) WriteChunk(chunk UIMessageChunk) error {
	if sw.tap != nil {
		sw.tap(chunk)
	}
	b, err := json.Marshal(chunk)
	if err != nil {
		return err
	}
	if _, err := fmt.Fprintf(sw.w, "data: %s\n\n", b); err != nil {
		return err
	}
	if sw.flusher != nil {
		sw.flusher.Flush()
	}
	return nil
}

// WriteData writes a custom `data-<name>` UI chunk.
func (sw *UIMessageStreamWriter) WriteData(name, id string, data any, transient bool) error {
	typ := name
	if !strings.HasPrefix(typ, "data-") {
		typ = "data-" + typ
	}
	return sw.WriteChunk(UIMessageChunk{
		Type:      typ,
		ID:        id,
		Data:      data,
		Transient: transient,
	})
}

// WriteDone writes the SSE terminator `data: [DONE]\n\n` and flushes.
func (sw *UIMessageStreamWriter) WriteDone() error {
	if _, err := io.WriteString(sw.w, "data: [DONE]\n\n"); err != nil {
		return err
	}
	if sw.flusher != nil {
		sw.flusher.Flush()
	}
	return nil
}

type uiStreamConfig struct {
	messageID       string
	sendReasoning   bool
	sendSources     bool
	sendStart       bool
	sendFinish      bool
	status          int
	headers         map[string]string
	onError         func(error) string
	messageMetadata func(spec.StreamPart) any

	originalMessages []UIMessage
	onFinish         func(UIFinishEvent)
}

func defaultUIStreamConfig() uiStreamConfig {
	return uiStreamConfig{
		sendReasoning: true,
		sendSources:   false,
		sendStart:     true,
		sendFinish:    true,
		status:        http.StatusOK,
		onError:       func(error) string { return DefaultUIStreamErrorMessage },
	}
}

// UIStreamOption configures PipeUIMessageStreamToResponse and ToUIMessageStreamHandler.
type UIStreamOption func(*uiStreamConfig)

func WithUIMessageID(id string) UIStreamOption {
	return func(c *uiStreamConfig) { c.messageID = id }
}

func WithUISendReasoning(send bool) UIStreamOption {
	return func(c *uiStreamConfig) { c.sendReasoning = send }
}

func WithUISendSources(send bool) UIStreamOption {
	return func(c *uiStreamConfig) { c.sendSources = send }
}

func WithUISendStart(send bool) UIStreamOption {
	return func(c *uiStreamConfig) { c.sendStart = send }
}

func WithUISendFinish(send bool) UIStreamOption {
	return func(c *uiStreamConfig) { c.sendFinish = send }
}

func WithUIStatus(code int) UIStreamOption {
	return func(c *uiStreamConfig) {
		if code > 0 {
			c.status = code
		}
	}
}

func WithUIHeaders(headers map[string]string) UIStreamOption {
	return func(c *uiStreamConfig) {
		if c.headers == nil {
			c.headers = make(map[string]string, len(headers))
		}
		maps.Copy(c.headers, headers)
	}
}

func WithUIOnError(fn func(error) string) UIStreamOption {
	return func(c *uiStreamConfig) {
		if fn != nil {
			c.onError = fn
		}
	}
}

func WithUIMessageMetadata(fn func(spec.StreamPart) any) UIStreamOption {
	return func(c *uiStreamConfig) { c.messageMetadata = fn }
}

// WithUIOriginalMessages supplies the chat history the stream answers. It is used
// by [WithUIOnFinish]: if the last message is an assistant message the response
// continues it, otherwise a new assistant message is appended. The slice is never
// mutated.
func WithUIOriginalMessages(msgs []UIMessage) UIStreamOption {
	return func(c *uiStreamConfig) { c.originalMessages = msgs }
}

// WithUIOnFinish registers a callback that receives the assistant [UIMessage]
// rebuilt from the streamed chunks once the stream ends, so the backend can
// persist exactly what the browser saw. It is called exactly once on normal
// completion, on a model stream error (UIFinishEvent.Err) and when the consumer
// stops early (UIFinishEvent.IsAborted); in the last case the model stream is
// stopped and the message holds what was streamed so far.
func WithUIOnFinish(fn func(UIFinishEvent)) UIStreamOption {
	return func(c *uiStreamConfig) { c.onFinish = fn }
}

// PipeUIMessageStreamToResponse writes the UI Message Stream v1 SSE response directly to w.
func (r *StreamTextResult) PipeUIMessageStreamToResponse(w http.ResponseWriter, opts ...UIStreamOption) error {
	cfg := defaultUIStreamConfig()
	for _, opt := range opts {
		if opt != nil {
			opt(&cfg)
		}
	}

	hdr := w.Header()
	hdr.Set("Content-Type", "text/event-stream")
	hdr.Set("Cache-Control", "no-cache")
	hdr.Set("Connection", "keep-alive")
	hdr.Set("x-accel-buffering", "no")
	hdr.Set(UIStreamHeaderName, UIStreamHeaderVersion)
	for k, v := range cfg.headers {
		hdr.Set(k, v)
	}
	w.WriteHeader(cfg.status)

	return r.WriteUIMessageStream(w, opts...)
}

// WriteUIMessageStream writes the raw SSE frames of the UI Message Stream v1 protocol to w.
func (r *StreamTextResult) WriteUIMessageStream(w io.Writer, opts ...UIStreamOption) error {
	cfg := defaultUIStreamConfig()
	for _, opt := range opts {
		if opt != nil {
			opt(&cfg)
		}
	}

	sw := NewUIMessageStreamWriter(w)
	if cfg.onFinish == nil {
		return r.writeUIMessageStream(sw, cfg, nil)
	}
	tr := newUIFinishTracker(cfg)
	sw.tap = tr.acc.Push
	err := r.writeUIMessageStream(sw, cfg, tr)
	cfg.onFinish(tr.event(err))
	return err
}

func (r *StreamTextResult) writeUIMessageStream(sw *UIMessageStreamWriter, cfg uiStreamConfig, tr *uiFinishTracker) error {
	if cfg.sendStart {
		var meta any
		if cfg.messageMetadata != nil {
			meta = cfg.messageMetadata(spec.StreamPart{Type: spec.StreamPartStreamStart})
		}
		if err := sw.WriteChunk(UIMessageChunk{
			Type:            "start",
			MessageID:       cfg.messageID,
			MessageMetadata: meta,
		}); err != nil {
			return err
		}
	}

	var (
		textOpen          bool
		textID            string
		reasonOpen        bool
		reasonID          string
		stepOpen          bool
		finished          bool
		lastFinish        spec.FinishReason
		blockCounter      int
		inputErrorToolIDs = make(map[string]bool)
	)

	nextID := func(prefix string) string {
		blockCounter++
		return fmt.Sprintf("%s-%d", prefix, blockCounter)
	}

	closeOpenBlocks := func() error {
		if textOpen {
			textOpen = false
			if err := sw.WriteChunk(UIMessageChunk{Type: "text-end", ID: textID}); err != nil {
				return err
			}
		}
		if reasonOpen {
			reasonOpen = false
			if err := sw.WriteChunk(UIMessageChunk{Type: "reasoning-end", ID: reasonID}); err != nil {
				return err
			}
		}
		return nil
	}

	for part, streamErr := range r.Parts() {
		if streamErr != nil {
			if tr != nil {
				tr.err = streamErr
			}
			if err := closeOpenBlocks(); err != nil {
				return err
			}
			errText := DefaultUIStreamErrorMessage
			if cfg.onError != nil {
				errText = cfg.onError(streamErr)
			}
			if err := sw.WriteChunk(UIMessageChunk{Type: "error", ErrorText: errText}); err != nil {
				return err
			}
			return sw.WriteDone()
		}

		// Emit intermediate message-metadata chunks when configured.
		if cfg.messageMetadata != nil && part.Type != spec.StreamPartStreamStart && part.Type != spec.StreamPartFinish {
			if meta := cfg.messageMetadata(part); meta != nil {
				if err := sw.WriteChunk(UIMessageChunk{
					Type:            "message-metadata",
					MessageMetadata: meta,
				}); err != nil {
					return err
				}
			}
		}

		switch part.Type {
		case spec.StreamPartStepStart:
			stepOpen = true
			if err := sw.WriteChunk(UIMessageChunk{Type: "start-step"}); err != nil {
				return err
			}

		case spec.StreamPartStepFinish:
			if err := closeOpenBlocks(); err != nil {
				return err
			}
			if stepOpen {
				stepOpen = false
				if err := sw.WriteChunk(UIMessageChunk{Type: "finish-step"}); err != nil {
					return err
				}
			}

		case spec.StreamPartTextStart:
			if reasonOpen {
				reasonOpen = false
				if err := sw.WriteChunk(UIMessageChunk{Type: "reasoning-end", ID: reasonID}); err != nil {
					return err
				}
			}
			id := part.ID
			if id == "" {
				id = nextID("text")
			}
			textID = id
			textOpen = true
			if err := sw.WriteChunk(UIMessageChunk{Type: "text-start", ID: textID, ProviderMetadata: part.ProviderMetadata}); err != nil {
				return err
			}

		case spec.StreamPartTextDelta:
			if reasonOpen {
				reasonOpen = false
				if err := sw.WriteChunk(UIMessageChunk{Type: "reasoning-end", ID: reasonID}); err != nil {
					return err
				}
			}
			if !textOpen {
				id := part.ID
				if id == "" {
					id = nextID("text")
				}
				textID = id
				textOpen = true
				if err := sw.WriteChunk(UIMessageChunk{Type: "text-start", ID: textID}); err != nil {
					return err
				}
			}
			if err := sw.WriteChunk(UIMessageChunk{Type: "text-delta", ID: textID, Delta: part.Delta, ProviderMetadata: part.ProviderMetadata}); err != nil {
				return err
			}

		case spec.StreamPartTextEnd:
			if textOpen {
				textOpen = false
				if err := sw.WriteChunk(UIMessageChunk{Type: "text-end", ID: textID, ProviderMetadata: part.ProviderMetadata}); err != nil {
					return err
				}
			}

		case spec.StreamPartReasoningStart:
			if !cfg.sendReasoning {
				continue
			}
			if textOpen {
				textOpen = false
				if err := sw.WriteChunk(UIMessageChunk{Type: "text-end", ID: textID}); err != nil {
					return err
				}
			}
			id := part.ID
			if id == "" {
				id = nextID("reasoning")
			}
			reasonID = id
			reasonOpen = true
			if err := sw.WriteChunk(UIMessageChunk{Type: "reasoning-start", ID: reasonID, ProviderMetadata: part.ProviderMetadata}); err != nil {
				return err
			}

		case spec.StreamPartReasoningDelta:
			if !cfg.sendReasoning {
				continue
			}
			if textOpen {
				textOpen = false
				if err := sw.WriteChunk(UIMessageChunk{Type: "text-end", ID: textID}); err != nil {
					return err
				}
			}
			if !reasonOpen {
				id := part.ID
				if id == "" {
					id = nextID("reasoning")
				}
				reasonID = id
				reasonOpen = true
				if err := sw.WriteChunk(UIMessageChunk{Type: "reasoning-start", ID: reasonID}); err != nil {
					return err
				}
			}
			pm := mergeReasoningProviderMetadata(part.ProviderMetadata, part.Signature, part.RedactedData)
			if err := sw.WriteChunk(UIMessageChunk{Type: "reasoning-delta", ID: reasonID, Delta: part.Delta, ProviderMetadata: pm}); err != nil {
				return err
			}

		case spec.StreamPartReasoningEnd:
			if !cfg.sendReasoning {
				continue
			}
			if reasonOpen {
				reasonOpen = false
				pm := mergeReasoningProviderMetadata(part.ProviderMetadata, part.Signature, part.RedactedData)
				if err := sw.WriteChunk(UIMessageChunk{Type: "reasoning-end", ID: reasonID, ProviderMetadata: pm}); err != nil {
					return err
				}
			}

		case spec.StreamPartToolInputStart:
			if err := closeOpenBlocks(); err != nil {
				return err
			}
			id := part.ToolCallID
			if id == "" {
				id = part.ID
			}
			if err := sw.WriteChunk(UIMessageChunk{
				Type:             "tool-input-start",
				ToolCallID:       id,
				ToolName:         part.ToolName,
				ProviderExecuted: part.ProviderExecuted,
			}); err != nil {
				return err
			}

		case spec.StreamPartToolInputDelta:
			id := part.ToolCallID
			if id == "" {
				id = part.ID
			}
			if err := sw.WriteChunk(UIMessageChunk{
				Type:           "tool-input-delta",
				ToolCallID:     id,
				InputTextDelta: part.Delta,
			}); err != nil {
				return err
			}

		case spec.StreamPartToolCall:
			if err := closeOpenBlocks(); err != nil {
				return err
			}
			if part.Invalid || (len(part.ToolInput) > 0 && !json.Valid(part.ToolInput)) {
				inputErrorToolIDs[part.ToolCallID] = true
				errText := part.ErrorText
				if errText == "" {
					errText = "Invalid tool input JSON"
				}
				if err := sw.WriteChunk(UIMessageChunk{
					Type:             "tool-input-error",
					ToolCallID:       part.ToolCallID,
					ToolName:         part.ToolName,
					RawInput:         string(part.ToolInput),
					ErrorText:        errText,
					ProviderExecuted: part.ProviderExecuted,
					ProviderMetadata: part.ProviderMetadata,
				}); err != nil {
					return err
				}
				continue
			}
			if err := sw.WriteChunk(UIMessageChunk{
				Type:             "tool-input-available",
				ToolCallID:       part.ToolCallID,
				ToolName:         part.ToolName,
				Input:            part.ToolInput,
				ProviderExecuted: part.ProviderExecuted,
				ProviderMetadata: part.ProviderMetadata,
			}); err != nil {
				return err
			}

		case spec.StreamPartToolResult:
			if part.ToolResult == nil {
				continue
			}
			if part.ToolResult.IsError {
				if inputErrorToolIDs[part.ToolResult.ToolCallID] {
					continue
				}
				if err := sw.WriteChunk(UIMessageChunk{
					Type:       "tool-output-error",
					ToolCallID: part.ToolResult.ToolCallID,
					ErrorText:  part.ToolResult.Output.String(),
				}); err != nil {
					return err
				}
			} else {
				var out any
				if part.ToolResult.Output.Type == "json" && len(part.ToolResult.Output.JSON) > 0 {
					out = part.ToolResult.Output.JSON
				} else {
					out = part.ToolResult.Output.String()
				}
				if err := sw.WriteChunk(UIMessageChunk{
					Type:       "tool-output-available",
					ToolCallID: part.ToolResult.ToolCallID,
					Output:     out,
				}); err != nil {
					return err
				}
			}

		case spec.StreamPartSource:
			if !cfg.sendSources || part.Source == nil {
				continue
			}
			if part.Source.SourceType == "document" {
				if err := sw.WriteChunk(UIMessageChunk{
					Type:             "source-document",
					SourceID:         part.Source.ID,
					MediaType:        part.Source.MediaType,
					Title:            part.Source.Title,
					Filename:         part.Source.Filename,
					ProviderMetadata: part.Source.ProviderMetadata,
				}); err != nil {
					return err
				}
			} else {
				if err := sw.WriteChunk(UIMessageChunk{
					Type:             "source-url",
					SourceID:         part.Source.ID,
					URL:              part.Source.URL,
					Title:            part.Source.Title,
					ProviderMetadata: part.Source.ProviderMetadata,
				}); err != nil {
					return err
				}
			}

		case spec.StreamPartFile:
			if part.File == nil {
				continue
			}
			url := part.File.URL
			if url == "" && len(part.File.Data) > 0 {
				url = fmt.Sprintf("data:%s;base64,%s", part.File.MediaType, base64.StdEncoding.EncodeToString(part.File.Data))
			}
			if err := sw.WriteChunk(UIMessageChunk{
				Type:      "file",
				URL:       url,
				MediaType: part.File.MediaType,
			}); err != nil {
				return err
			}

		case spec.StreamPartFinish:
			if err := closeOpenBlocks(); err != nil {
				return err
			}
			lastFinish = part.FinishReason
			if cfg.sendFinish {
				var meta any
				if cfg.messageMetadata != nil {
					meta = cfg.messageMetadata(part)
				}
				finished = true
				if err := sw.WriteChunk(UIMessageChunk{
					Type:            "finish",
					FinishReason:    part.FinishReason,
					MessageMetadata: meta,
				}); err != nil {
					return err
				}
			}
		}
	}

	if err := closeOpenBlocks(); err != nil {
		return err
	}
	if cfg.sendFinish && !finished {
		if err := sw.WriteChunk(UIMessageChunk{Type: "finish", FinishReason: lastFinish}); err != nil {
			return err
		}
	}
	return sw.WriteDone()
}

func mergeReasoningProviderMetadata(base spec.ProviderMetadata, sig, redacted string) spec.ProviderMetadata {
	if sig == "" && redacted == "" {
		return base
	}
	out := make(spec.ProviderMetadata, len(base)+1)
	for ns, kv := range base {
		cp := make(map[string]any, len(kv))
		maps.Copy(cp, kv)
		out[ns] = cp
	}
	if out["aisdk"] == nil {
		out["aisdk"] = make(map[string]any)
	}
	if sig != "" {
		out["aisdk"]["signature"] = sig
	}
	if redacted != "" {
		out["aisdk"]["redactedData"] = redacted
	}
	return out
}

// ToUIMessageStreamHandler returns an http.Handler that pipes the stream using the
// UI Message Stream v1 SSE protocol.
func (r *StreamTextResult) ToUIMessageStreamHandler(opts ...UIStreamOption) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_ = r.PipeUIMessageStreamToResponse(w, opts...)
	})
}

type textStreamConfig struct {
	status  int
	headers map[string]string
}

// TextStreamOption configures PipeTextStreamToResponse and ToTextStreamHandler.
type TextStreamOption func(*textStreamConfig)

func WithTextStreamStatus(code int) TextStreamOption {
	return func(c *textStreamConfig) {
		if code > 0 {
			c.status = code
		}
	}
}

func WithTextStreamHeaders(headers map[string]string) TextStreamOption {
	return func(c *textStreamConfig) {
		if c.headers == nil {
			c.headers = make(map[string]string, len(headers))
		}
		maps.Copy(c.headers, headers)
	}
}

// PipeTextStreamToResponse writes plain UTF-8 text deltas to w.
func (r *StreamTextResult) PipeTextStreamToResponse(w http.ResponseWriter, opts ...TextStreamOption) error {
	cfg := textStreamConfig{status: http.StatusOK}
	for _, opt := range opts {
		if opt != nil {
			opt(&cfg)
		}
	}
	hdr := w.Header()
	hdr.Set("Content-Type", "text/plain; charset=utf-8")
	for k, v := range cfg.headers {
		hdr.Set(k, v)
	}
	w.WriteHeader(cfg.status)

	flusher, _ := w.(http.Flusher)
	for delta, err := range r.TextStream() {
		if err != nil {
			return err
		}
		if _, werr := io.WriteString(w, delta); werr != nil {
			return werr
		}
		if flusher != nil {
			flusher.Flush()
		}
	}
	return nil
}

// ToTextStreamHandler returns an http.Handler that pipes plain UTF-8 text deltas.
func (r *StreamTextResult) ToTextStreamHandler(opts ...TextStreamOption) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_ = r.PipeTextStreamToResponse(w, opts...)
	})
}
