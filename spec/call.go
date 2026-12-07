package spec

import (
	"encoding/json"
	"fmt"
)

// Role identifies the sender of a conversation message.
type Role string

const (
	RoleSystem    Role = "system"
	RoleUser      Role = "user"
	RoleAssistant Role = "assistant"
	RoleTool      Role = "tool"
)

// Message is a single turn in a model prompt or response transcript.
type Message struct {
	Role            Role            `json:"role"`
	Content         ContentParts    `json:"content"`
	ProviderOptions ProviderOptions `json:"providerOptions,omitempty"`
}

// ContentPartType discriminates ContentPart JSON representations.
type ContentPartType string

const (
	ContentTypeText       ContentPartType = "text"
	ContentTypeImage      ContentPartType = "image"
	ContentTypeFile       ContentPartType = "file"
	ContentTypeReasoning  ContentPartType = "reasoning"
	ContentTypeToolCall   ContentPartType = "tool-call"
	ContentTypeToolResult ContentPartType = "tool-result"
	ContentTypeSource     ContentPartType = "source"
)

// ContentPart is a sealed interface for structured message/output blocks.
type ContentPart interface {
	PartType() ContentPartType
	isContentPart()
}

// ContentParts is a JSON-serializable slice of ContentPart values.
type ContentParts []ContentPart

// MarshalJSON encodes each part with a "type" discriminator field.
func (c ContentParts) MarshalJSON() ([]byte, error) {
	if c == nil {
		return []byte("null"), nil
	}
	raw := make([]json.RawMessage, 0, len(c))
	for _, p := range c {
		if p == nil {
			continue
		}
		b, err := marshalPart(p)
		if err != nil {
			return nil, err
		}
		raw = append(raw, b)
	}
	return json.Marshal(raw)
}

func marshalPart(p ContentPart) ([]byte, error) {
	switch v := p.(type) {
	case TextPart:
		return json.Marshal(struct {
			Type ContentPartType `json:"type"`
			TextPart
		}{Type: ContentTypeText, TextPart: v})
	case *TextPart:
		return json.Marshal(struct {
			Type ContentPartType `json:"type"`
			TextPart
		}{Type: ContentTypeText, TextPart: *v})
	case ImagePart:
		return json.Marshal(struct {
			Type ContentPartType `json:"type"`
			ImagePart
		}{Type: ContentTypeImage, ImagePart: v})
	case *ImagePart:
		return json.Marshal(struct {
			Type ContentPartType `json:"type"`
			ImagePart
		}{Type: ContentTypeImage, ImagePart: *v})
	case FilePart:
		return json.Marshal(struct {
			Type ContentPartType `json:"type"`
			FilePart
		}{Type: ContentTypeFile, FilePart: v})
	case *FilePart:
		return json.Marshal(struct {
			Type ContentPartType `json:"type"`
			FilePart
		}{Type: ContentTypeFile, FilePart: *v})
	case ReasoningPart:
		return json.Marshal(struct {
			Type ContentPartType `json:"type"`
			ReasoningPart
		}{Type: ContentTypeReasoning, ReasoningPart: v})
	case *ReasoningPart:
		return json.Marshal(struct {
			Type ContentPartType `json:"type"`
			ReasoningPart
		}{Type: ContentTypeReasoning, ReasoningPart: *v})
	case ToolCallPart:
		return marshalToolCallPart(v)
	case *ToolCallPart:
		return marshalToolCallPart(*v)
	case ToolResultPart:
		return json.Marshal(struct {
			Type ContentPartType `json:"type"`
			ToolResultPart
		}{Type: ContentTypeToolResult, ToolResultPart: v})
	case *ToolResultPart:
		return json.Marshal(struct {
			Type ContentPartType `json:"type"`
			ToolResultPart
		}{Type: ContentTypeToolResult, ToolResultPart: *v})
	case SourcePart:
		return json.Marshal(struct {
			Type ContentPartType `json:"type"`
			SourcePart
		}{Type: ContentTypeSource, SourcePart: v})
	case *SourcePart:
		return json.Marshal(struct {
			Type ContentPartType `json:"type"`
			SourcePart
		}{Type: ContentTypeSource, SourcePart: *v})
	default:
		return nil, fmt.Errorf("spec: unsupported content part type %T", p)
	}
}

func marshalToolCallPart(v ToolCallPart) ([]byte, error) {
	var in any
	if len(v.Input) == 0 {
		in = json.RawMessage(`{}`)
	} else if json.Valid(v.Input) {
		in = v.Input
	} else {
		in = string(v.Input)
	}
	return json.Marshal(struct {
		Type             ContentPartType  `json:"type"`
		ToolCallID       string           `json:"toolCallId"`
		ToolName         string           `json:"toolName"`
		Input            any              `json:"input"`
		ProviderExecuted bool             `json:"providerExecuted,omitempty"`
		Invalid          bool             `json:"invalid,omitempty"`
		ErrorText        string           `json:"errorText,omitempty"`
		ProviderMetadata ProviderMetadata `json:"providerMetadata,omitempty"`
	}{
		Type:             ContentTypeToolCall,
		ToolCallID:       v.ToolCallID,
		ToolName:         v.ToolName,
		Input:            in,
		ProviderExecuted: v.ProviderExecuted,
		Invalid:          v.Invalid,
		ErrorText:        v.ErrorText,
		ProviderMetadata: v.ProviderMetadata,
	})
}

// UnmarshalJSON decodes discriminated ContentPart items back into concrete structs.
func (c *ContentParts) UnmarshalJSON(data []byte) error {
	var items []json.RawMessage
	if err := json.Unmarshal(data, &items); err != nil {
		return err
	}
	if items == nil {
		*c = nil
		return nil
	}
	out := make(ContentParts, 0, len(items))
	for _, item := range items {
		var hdr struct {
			Type ContentPartType `json:"type"`
		}
		if err := json.Unmarshal(item, &hdr); err != nil {
			return err
		}
		switch hdr.Type {
		case ContentTypeText:
			var v TextPart
			if err := json.Unmarshal(item, &v); err != nil {
				return err
			}
			out = append(out, v)
		case ContentTypeImage:
			var v ImagePart
			if err := json.Unmarshal(item, &v); err != nil {
				return err
			}
			out = append(out, v)
		case ContentTypeFile:
			var v FilePart
			if err := json.Unmarshal(item, &v); err != nil {
				return err
			}
			out = append(out, v)
		case ContentTypeReasoning:
			var v ReasoningPart
			if err := json.Unmarshal(item, &v); err != nil {
				return err
			}
			out = append(out, v)
		case ContentTypeToolCall:
			var v ToolCallPart
			if err := json.Unmarshal(item, &v); err != nil {
				return err
			}
			out = append(out, v)
		case ContentTypeToolResult:
			var v ToolResultPart
			if err := json.Unmarshal(item, &v); err != nil {
				return err
			}
			out = append(out, v)
		case ContentTypeSource:
			var v SourcePart
			if err := json.Unmarshal(item, &v); err != nil {
				return err
			}
			out = append(out, v)
		default:
			return fmt.Errorf("spec: unknown content part type %q", hdr.Type)
		}
	}
	*c = out
	return nil
}

// TextPart carries plain text content.
type TextPart struct {
	Text             string           `json:"text"`
	ProviderMetadata ProviderMetadata `json:"providerMetadata,omitempty"`
	ProviderOptions  ProviderOptions  `json:"providerOptions,omitempty"`
}

func (TextPart) PartType() ContentPartType { return ContentTypeText }
func (TextPart) isContentPart()            {}

// ImagePart carries raw image bytes or a URL.
type ImagePart struct {
	Data            []byte          `json:"data,omitempty"`
	URL             string          `json:"url,omitempty"`
	MediaType       string          `json:"mediaType,omitempty"`
	Detail          string          `json:"detail,omitempty"`
	ProviderOptions ProviderOptions `json:"providerOptions,omitempty"`
}

func (ImagePart) PartType() ContentPartType { return ContentTypeImage }
func (ImagePart) isContentPart()            {}

// FilePart carries PDF ("application/pdf") or other document/binary content.
type FilePart struct {
	Data            []byte          `json:"data,omitempty"`
	URL             string          `json:"url,omitempty"`
	MediaType       string          `json:"mediaType"`
	Filename        string          `json:"filename,omitempty"`
	ProviderOptions ProviderOptions `json:"providerOptions,omitempty"`
}

func (FilePart) PartType() ContentPartType { return ContentTypeFile }
func (FilePart) isContentPart()            {}

// ReasoningPart represents model chain-of-thought / extended thinking.
type ReasoningPart struct {
	Text             string           `json:"text,omitempty"`
	Signature        string           `json:"signature,omitempty"`
	RedactedData     string           `json:"redactedData,omitempty"`
	ProviderMetadata ProviderMetadata `json:"providerMetadata,omitempty"`
}

func (ReasoningPart) PartType() ContentPartType { return ContentTypeReasoning }
func (ReasoningPart) isContentPart()            {}

// ToolCallPart represents an assistant request to execute a tool.
type ToolCallPart struct {
	ToolCallID       string           `json:"toolCallId"`
	ToolName         string           `json:"toolName"`
	Input            json.RawMessage  `json:"input"`
	ProviderExecuted bool             `json:"providerExecuted,omitempty"`
	Invalid          bool             `json:"invalid,omitempty"`
	ErrorText        string           `json:"errorText,omitempty"`
	ProviderMetadata ProviderMetadata `json:"providerMetadata,omitempty"`
}

func (ToolCallPart) PartType() ContentPartType { return ContentTypeToolCall }
func (ToolCallPart) isContentPart()            {}

// ToolResultOutput holds structured output returned from executing a tool.
type ToolResultOutput struct {
	Type  string          `json:"type"` // "text", "json", "error-text", "content"
	Text  string          `json:"text,omitempty"`
	JSON  json.RawMessage `json:"json,omitempty"`
	Parts ContentParts    `json:"parts,omitempty"`
}

// String returns a text/JSON representation suitable for text-only tool result wire fields.
func (o ToolResultOutput) String() string {
	switch o.Type {
	case "json":
		if len(o.JSON) > 0 {
			return string(o.JSON)
		}
	case "content":
		if len(o.Parts) > 0 {
			b, err := json.Marshal(o.Parts)
			if err == nil {
				return string(b)
			}
		}
	}
	if o.Text != "" {
		return o.Text
	}
	if len(o.JSON) > 0 {
		return string(o.JSON)
	}
	return ""
}

// ToolResultPart supplies the result of a previous ToolCallPart back to the model.
type ToolResultPart struct {
	ToolCallID      string           `json:"toolCallId"`
	ToolName        string           `json:"toolName"`
	Output          ToolResultOutput `json:"output"`
	IsError         bool             `json:"isError,omitempty"`
	ProviderOptions ProviderOptions  `json:"providerOptions,omitempty"`
}

func (ToolResultPart) PartType() ContentPartType { return ContentTypeToolResult }
func (ToolResultPart) isContentPart()            {}

// SourcePart carries citations or grounded sources returned by a provider.
type SourcePart struct {
	SourceType       string           `json:"sourceType"` // "url" or "document"
	ID               string           `json:"id,omitempty"`
	URL              string           `json:"url,omitempty"`
	Title            string           `json:"title,omitempty"`
	MediaType        string           `json:"mediaType,omitempty"`
	Filename         string           `json:"filename,omitempty"`
	ProviderMetadata ProviderMetadata `json:"providerMetadata,omitempty"`
}

func (SourcePart) PartType() ContentPartType { return ContentTypeSource }
func (SourcePart) isContentPart()            {}

// CallOptions holds wire-agnostic parameters passed to LanguageModel.DoGenerate / DoStream.
type CallOptions struct {
	Prompt           []Message
	MaxOutputTokens  *int
	Temperature      *float64
	TopP             *float64
	TopK             *int
	PresencePenalty  *float64
	FrequencyPenalty *float64
	StopSequences    []string
	Seed             *int64

	Tools          []ToolDefinition
	ToolChoice     *ToolChoice
	ResponseFormat *ResponseFormat

	Headers            map[string]string
	SessionID          string // Explicit caller-supplied conversation session ID (e.g. x-opencode-session)
	CallID             string // Auto-generated UUIDv7 shared across all steps of one high-level call
	ProviderOptions    ProviderOptions
	IncludeRawChunks   bool
	MaxStreamLineBytes int // Optional SSE/NDJSON max line/event size in bytes (<= 0 uses 8 MiB default)
}

// Message and ContentPart convenience constructors.

func SystemMessage(text string) Message {
	return Message{Role: RoleSystem, Content: ContentParts{TextPart{Text: text}}}
}

func UserMessage(text string) Message {
	return Message{Role: RoleUser, Content: ContentParts{TextPart{Text: text}}}
}

func UserParts(parts ...ContentPart) Message {
	return Message{Role: RoleUser, Content: parts}
}

func AssistantMessage(text string) Message {
	return Message{Role: RoleAssistant, Content: ContentParts{TextPart{Text: text}}}
}

func AssistantParts(parts ...ContentPart) Message {
	return Message{Role: RoleAssistant, Content: parts}
}

func ToolMessage(results ...ToolResultPart) Message {
	parts := make(ContentParts, len(results))
	for i, r := range results {
		parts[i] = r
	}
	return Message{Role: RoleTool, Content: parts}
}

func Text(s string) TextPart {
	return TextPart{Text: s}
}

func ImageURL(url, mediaType string) ImagePart {
	return ImagePart{URL: url, MediaType: mediaType}
}

func ImageBytes(data []byte, mediaType string) ImagePart {
	return ImagePart{Data: data, MediaType: mediaType}
}

func FileBytes(data []byte, mediaType, filename string) FilePart {
	return FilePart{Data: data, MediaType: mediaType, Filename: filename}
}

func FileURL(url, mediaType, filename string) FilePart {
	return FilePart{URL: url, MediaType: mediaType, Filename: filename}
}

func PDFBytes(data []byte, filename string) FilePart {
	return FilePart{Data: data, MediaType: "application/pdf", Filename: filename}
}

func PDFURL(url, filename string) FilePart {
	return FilePart{URL: url, MediaType: "application/pdf", Filename: filename}
}

func ToolResultText(text string) ToolResultOutput {
	return ToolResultOutput{Type: "text", Text: text}
}

func ToolResultJSON(raw json.RawMessage) ToolResultOutput {
	return ToolResultOutput{Type: "json", JSON: raw}
}

func ToolResultError(msg string) ToolResultOutput {
	return ToolResultOutput{Type: "error-text", Text: msg}
}
