package aisdk

import (
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"strings"

	"github.com/signalridge/aisdk-go/internal/jsonrepair"
	"github.com/signalridge/aisdk-go/spec"
)

// UIFinishEvent is delivered to the callback registered with [WithUIOnFinish]
// exactly once, when the UI message stream ends for any reason.
type UIFinishEvent struct {
	// ResponseMessage is the assistant message rebuilt from the chunks that were
	// streamed. When [WithUIOriginalMessages] ends with an assistant message, the
	// response continues it (same ID, extended parts).
	ResponseMessage UIMessage
	// Messages is the original history with ResponseMessage appended, or
	// replacing the last assistant message when continuing it.
	Messages []UIMessage
	// FinishReason is the reason reported by the final finish chunk.
	FinishReason spec.FinishReason
	// IsAborted is true when the consumer stopped reading (for example the HTTP
	// client disconnected and a write failed) or an abort chunk was seen. The
	// ResponseMessage then holds whatever was streamed up to that point.
	IsAborted bool
	// Err is the unmasked stream error, if the model stream failed. The browser
	// receives only the masked text from [WithUIOnError].
	Err error
}

// UIMessageAccumulator rebuilds a [UIMessage] from [UIMessageChunk] values, the
// server-side equivalent of the AI SDK client's message assembly. It is not safe
// for concurrent use.
type UIMessageAccumulator struct {
	msg          UIMessage
	text         map[string]int // text part ID -> index in msg.Parts
	reasoning    map[string]int // reasoning part ID -> index
	tools        map[string]int // tool call ID -> index
	toolInput    map[string]*strings.Builder
	finishReason spec.FinishReason
	aborted      bool
	errorText    string
}

// NewUIMessageAccumulator creates an accumulator. When initial is non-nil the
// accumulator continues that assistant message (it is deep-copied, never
// mutated); otherwise it starts a new assistant message.
func NewUIMessageAccumulator(initial *UIMessage) *UIMessageAccumulator {
	a := &UIMessageAccumulator{
		text:      map[string]int{},
		reasoning: map[string]int{},
		tools:     map[string]int{},
		toolInput: map[string]*strings.Builder{},
	}
	if initial != nil {
		a.msg = cloneUIMessage(*initial)
		for i, p := range a.msg.Parts {
			if p.ToolCallID != "" {
				a.tools[p.ToolCallID] = i
			}
		}
	} else {
		a.msg.Role = spec.RoleAssistant
	}
	if a.msg.Role == "" {
		a.msg.Role = spec.RoleAssistant
	}
	return a
}

func cloneUIMessage(m UIMessage) UIMessage {
	out := m
	out.Metadata = append(json.RawMessage(nil), m.Metadata...)
	out.Parts = make([]UIMessagePart, len(m.Parts))
	for i, p := range m.Parts {
		p.Input = append(json.RawMessage(nil), p.Input...)
		p.Output = append(json.RawMessage(nil), p.Output...)
		p.Data = append(json.RawMessage(nil), p.Data...)
		out.Parts[i] = p
	}
	return out
}

// Message returns a snapshot of the message assembled so far.
func (a *UIMessageAccumulator) Message() UIMessage { return cloneUIMessage(a.msg) }

// FinishReason returns the reason from the last finish chunk.
func (a *UIMessageAccumulator) FinishReason() spec.FinishReason { return a.finishReason }

// Aborted reports whether an abort chunk was pushed.
func (a *UIMessageAccumulator) Aborted() bool { return a.aborted }

// ErrorText returns the text of the last error chunk, if any.
func (a *UIMessageAccumulator) ErrorText() string { return a.errorText }

func (a *UIMessageAccumulator) setID(id string) {
	if id != "" {
		a.msg.ID = id
	}
}

func (a *UIMessageAccumulator) mergeMetadata(meta any) {
	if meta == nil {
		return
	}
	raw, err := json.Marshal(meta)
	if err != nil {
		return
	}
	var next, cur map[string]any
	if json.Unmarshal(raw, &next) == nil && next != nil && len(a.msg.Metadata) > 0 && json.Unmarshal(a.msg.Metadata, &cur) == nil && cur != nil {
		for k, v := range next {
			cur[k] = v
		}
		if merged, err := json.Marshal(cur); err == nil {
			a.msg.Metadata = merged
			return
		}
	}
	a.msg.Metadata = raw
}

func (a *UIMessageAccumulator) toolPart(c UIMessageChunk) *UIMessagePart {
	if i, ok := a.tools[c.ToolCallID]; ok {
		p := &a.msg.Parts[i]
		if c.ToolName != "" && p.Type == "dynamic-tool" && p.ToolName == "" {
			p.ToolName = c.ToolName
		}
		return p
	}
	p := UIMessagePart{ToolCallID: c.ToolCallID, ProviderExecuted: c.ProviderExecuted}
	if c.Dynamic {
		p.Type = "dynamic-tool"
		p.ToolName = c.ToolName
	} else {
		p.Type = "tool-" + c.ToolName
	}
	a.msg.Parts = append(a.msg.Parts, p)
	a.tools[c.ToolCallID] = len(a.msg.Parts) - 1
	return &a.msg.Parts[len(a.msg.Parts)-1]
}

func rawJSON(v any) json.RawMessage {
	switch x := v.(type) {
	case nil:
		return nil
	case json.RawMessage:
		if len(x) == 0 {
			return nil
		}
		return append(json.RawMessage(nil), x...)
	}
	b, err := json.Marshal(v)
	if err != nil {
		return nil
	}
	return b
}

// Push applies one chunk. Unknown chunk types are ignored.
func (a *UIMessageAccumulator) Push(c UIMessageChunk) {
	switch c.Type {
	case "start":
		a.setID(c.MessageID)
		a.mergeMetadata(c.MessageMetadata)
	case "message-metadata":
		a.mergeMetadata(c.MessageMetadata)
	case "start-step":
		a.msg.Parts = append(a.msg.Parts, UIMessagePart{Type: "step-start"})
	case "finish-step":
		clear(a.text)
		clear(a.reasoning)
	case "finish":
		if c.FinishReason != "" {
			a.finishReason = c.FinishReason
		}
		a.mergeMetadata(c.MessageMetadata)
	case "abort":
		a.aborted = true
	case "error":
		a.errorText = c.ErrorText

	case "text-start":
		a.msg.Parts = append(a.msg.Parts, UIMessagePart{Type: "text", State: "streaming", ProviderMetadata: c.ProviderMetadata})
		a.text[c.ID] = len(a.msg.Parts) - 1
	case "text-delta":
		i, ok := a.text[c.ID]
		if !ok {
			a.Push(UIMessageChunk{Type: "text-start", ID: c.ID})
			i = a.text[c.ID]
		}
		a.msg.Parts[i].Text += c.Delta
		if c.ProviderMetadata != nil {
			a.msg.Parts[i].ProviderMetadata = c.ProviderMetadata
		}
	case "text-end":
		if i, ok := a.text[c.ID]; ok {
			a.msg.Parts[i].State = "done"
			if c.ProviderMetadata != nil {
				a.msg.Parts[i].ProviderMetadata = c.ProviderMetadata
			}
			delete(a.text, c.ID)
		}

	case "reasoning-start":
		a.msg.Parts = append(a.msg.Parts, UIMessagePart{Type: "reasoning", State: "streaming", ProviderMetadata: c.ProviderMetadata})
		a.reasoning[c.ID] = len(a.msg.Parts) - 1
	case "reasoning-delta":
		i, ok := a.reasoning[c.ID]
		if !ok {
			a.Push(UIMessageChunk{Type: "reasoning-start", ID: c.ID})
			i = a.reasoning[c.ID]
		}
		a.msg.Parts[i].Text += c.Delta
		if c.ProviderMetadata != nil {
			a.msg.Parts[i].ProviderMetadata = c.ProviderMetadata
		}
	case "reasoning-end":
		if i, ok := a.reasoning[c.ID]; ok {
			a.msg.Parts[i].State = "done"
			if c.ProviderMetadata != nil {
				a.msg.Parts[i].ProviderMetadata = c.ProviderMetadata
			}
			delete(a.reasoning, c.ID)
		}

	case "tool-input-start":
		p := a.toolPart(c)
		p.State = "input-streaming"
		p.ProviderExecuted = c.ProviderExecuted
		a.toolInput[c.ToolCallID] = &strings.Builder{}
	case "tool-input-delta":
		p := a.toolPart(c)
		sb := a.toolInput[c.ToolCallID]
		if sb == nil {
			sb = &strings.Builder{}
			a.toolInput[c.ToolCallID] = sb
		}
		sb.WriteString(c.InputTextDelta)
		p.State = "input-streaming"
		if repaired, ok := jsonrepair.ParsePartial(sb.String()); ok {
			p.Input = json.RawMessage(repaired)
		}
	case "tool-input-available":
		p := a.toolPart(c)
		p.State = "input-available"
		p.Input = rawJSON(c.Input)
		p.ProviderExecuted = c.ProviderExecuted
		if c.ProviderMetadata != nil {
			p.CallProviderMetadata = c.ProviderMetadata
		}
		delete(a.toolInput, c.ToolCallID)
	case "tool-input-error":
		p := a.toolPart(c)
		p.State = "output-error"
		p.ErrorText = c.ErrorText
		p.ProviderExecuted = c.ProviderExecuted
		if raw := rawJSON(c.Input); raw != nil {
			p.Input = raw
		} else if c.RawInput != "" && json.Valid([]byte(c.RawInput)) {
			p.Input = json.RawMessage(c.RawInput)
		}
		if c.ProviderMetadata != nil {
			p.CallProviderMetadata = c.ProviderMetadata
		}
		delete(a.toolInput, c.ToolCallID)
	case "tool-output-available":
		if _, ok := a.tools[c.ToolCallID]; !ok {
			return
		}
		p := a.toolPart(c)
		p.State = "output-available"
		p.Output = rawJSON(c.Output)
		p.ErrorText = ""
	case "tool-output-error":
		if _, ok := a.tools[c.ToolCallID]; !ok {
			return
		}
		p := a.toolPart(c)
		p.State = "output-error"
		p.ErrorText = c.ErrorText

	case "source-url":
		a.msg.Parts = append(a.msg.Parts, UIMessagePart{Type: "source-url", SourceID: c.SourceID, URL: c.URL, Title: c.Title, ProviderMetadata: c.ProviderMetadata})
	case "source-document":
		a.msg.Parts = append(a.msg.Parts, UIMessagePart{Type: "source-document", SourceID: c.SourceID, MediaType: c.MediaType, Title: c.Title, Filename: c.Filename, ProviderMetadata: c.ProviderMetadata})
	case "file":
		a.msg.Parts = append(a.msg.Parts, UIMessagePart{Type: "file", URL: c.URL, MediaType: c.MediaType, Filename: c.Filename})

	default:
		if !strings.HasPrefix(c.Type, "data-") || c.Transient {
			return
		}
		data := rawJSON(c.Data)
		if c.ID != "" {
			for i := range a.msg.Parts {
				if a.msg.Parts[i].Type == c.Type && a.msg.Parts[i].ID == c.ID {
					a.msg.Parts[i].Data = data
					return
				}
			}
		}
		a.msg.Parts = append(a.msg.Parts, UIMessagePart{Type: c.Type, ID: c.ID, Data: data})
	}
}

// uiFinishTracker feeds a [UIMessageAccumulator] from a UI stream writer and
// builds the final [UIFinishEvent].
type uiFinishTracker struct {
	acc       *UIMessageAccumulator
	original  []UIMessage
	continued bool
	err       error
}

func newUIFinishTracker(cfg uiStreamConfig) *uiFinishTracker {
	t := &uiFinishTracker{original: cfg.originalMessages}
	var initial *UIMessage
	if n := len(cfg.originalMessages); n > 0 && cfg.originalMessages[n-1].Role == spec.RoleAssistant {
		last := cfg.originalMessages[n-1]
		initial = &last
		t.continued = true
	}
	t.acc = NewUIMessageAccumulator(initial)
	if cfg.messageID != "" && !t.continued {
		t.acc.setID(cfg.messageID)
	}
	return t
}

func (t *uiFinishTracker) event(writeErr error) UIFinishEvent {
	msg := t.acc.Message()
	if msg.ID == "" {
		var b [8]byte
		_, _ = rand.Read(b[:])
		msg.ID = "msg-" + hex.EncodeToString(b[:])
	}
	n := len(t.original)
	if t.continued {
		n--
	}
	msgs := make([]UIMessage, 0, n+1)
	msgs = append(msgs, t.original[:n]...)
	msgs = append(msgs, msg)
	return UIFinishEvent{
		ResponseMessage: msg,
		Messages:        msgs,
		FinishReason:    t.acc.FinishReason(),
		IsAborted:       writeErr != nil || t.acc.Aborted(),
		Err:             t.err,
	}
}
