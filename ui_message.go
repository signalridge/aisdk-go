package aisdk

import (
	"encoding/base64"
	"encoding/json"
	"fmt"
	"strings"

	"github.com/signalridge/aisdk-go/spec"
)

// UIMessage represents a client chat message in the UI Message Stream v1 protocol.
type UIMessage struct {
	ID       string          `json:"id"`
	Role     spec.Role       `json:"role"`
	Metadata json.RawMessage `json:"metadata,omitempty"`
	Parts    []UIMessagePart `json:"parts"`
}

// UIToolApproval carries tool approval metadata on UIMessagePart.
type UIToolApproval struct {
	ID       string `json:"id,omitempty"`
	Approved *bool  `json:"approved,omitempty"`
	Reason   string `json:"reason,omitempty"`
}

// UIMessagePart represents any part inside a UIMessage.Parts array.
// Supported types: "text", "reasoning", "file", "source-url", "source-document",
// "step-start", "dynamic-tool", "tool-<name>", and "data-<name>".
type UIMessagePart struct {
	Type string `json:"type"`

	// Text & reasoning parts
	Text  string `json:"text,omitempty"`
	State string `json:"state,omitempty"` // "streaming"|"done" or tool states: "input-streaming"|"input-available"|"approval-requested"|"approval-responded"|"output-available"|"output-error"|"output-denied"

	// File parts
	MediaType string `json:"mediaType,omitempty"`
	Filename  string `json:"filename,omitempty"`
	URL       string `json:"url,omitempty"`

	// Source parts
	SourceID string `json:"sourceId,omitempty"`
	Title    string `json:"title,omitempty"`

	// Tool parts ("tool-<name>" or "dynamic-tool")
	ToolName             string                `json:"toolName,omitempty"`
	ToolCallID           string                `json:"toolCallId,omitempty"`
	Input                json.RawMessage       `json:"input,omitempty"`
	Output               json.RawMessage       `json:"output,omitempty"`
	ErrorText            string                `json:"errorText,omitempty"`
	ProviderExecuted     bool                  `json:"providerExecuted,omitempty"`
	CallProviderMetadata spec.ProviderMetadata `json:"callProviderMetadata,omitempty"`
	Approval             *UIToolApproval       `json:"approval,omitempty"`

	// Custom data-* parts
	ID   string          `json:"id,omitempty"`
	Data json.RawMessage `json:"data,omitempty"`

	// Provider metadata
	ProviderMetadata spec.ProviderMetadata `json:"providerMetadata,omitempty"`
}

// ConvertToModelMessages converts UIMessage histories into wire-agnostic
// spec.Message slices ready for GenerateText / StreamText.
func ConvertToModelMessages(uiMessages []UIMessage) ([]spec.Message, error) {
	var out []spec.Message

	for _, msg := range uiMessages {
		switch msg.Role {
		case spec.RoleSystem:
			var sb strings.Builder
			for _, p := range msg.Parts {
				if p.Type == "text" {
					sb.WriteString(p.Text)
				}
			}
			out = append(out, spec.SystemMessage(sb.String()))

		case spec.RoleUser:
			var parts spec.ContentParts
			for _, p := range msg.Parts {
				switch p.Type {
				case "text":
					parts = append(parts, spec.TextPart{Text: p.Text, ProviderMetadata: p.ProviderMetadata})
				case "file":
					part, err := uiFilePartToSpec(p)
					if err != nil {
						return nil, err
					}
					parts = append(parts, part)
				}
			}
			out = append(out, spec.Message{Role: spec.RoleUser, Content: parts})

		case spec.RoleAssistant:
			// Split assistant UIMessage into step blocks (each step may emit assistant content + tool results).
			blocks := splitUIPartsByStep(msg.Parts)
			for _, block := range blocks {
				var assistantParts spec.ContentParts
				var toolResults []spec.ToolResultPart

				for _, p := range block {
					switch {
					case p.Type == "text":
						if p.Text != "" {
							assistantParts = append(assistantParts, spec.TextPart{
								Text:             p.Text,
								ProviderMetadata: p.ProviderMetadata,
							})
						}
					case p.Type == "reasoning":
						sig, redacted := extractReasoningMetadata(p.ProviderMetadata)
						if p.Text != "" || sig != "" || redacted != "" {
							assistantParts = append(assistantParts, spec.ReasoningPart{
								Text:             p.Text,
								Signature:        sig,
								RedactedData:     redacted,
								ProviderMetadata: p.ProviderMetadata,
							})
						}
					case p.Type == "file":
						part, err := uiFilePartToSpec(p)
						if err != nil {
							return nil, err
						}
						assistantParts = append(assistantParts, part)
					case p.Type == "source-url":
						assistantParts = append(assistantParts, spec.SourcePart{
							SourceType:       "url",
							ID:               p.SourceID,
							URL:              p.URL,
							Title:            p.Title,
							ProviderMetadata: p.ProviderMetadata,
						})
					case p.Type == "source-document":
						assistantParts = append(assistantParts, spec.SourcePart{
							SourceType:       "document",
							ID:               p.SourceID,
							MediaType:        p.MediaType,
							Title:            p.Title,
							Filename:         p.Filename,
							ProviderMetadata: p.ProviderMetadata,
						})
					case p.Type == "dynamic-tool" || strings.HasPrefix(p.Type, "tool-"):
						toolName := p.ToolName
						if toolName == "" && strings.HasPrefix(p.Type, "tool-") {
							toolName = strings.TrimPrefix(p.Type, "tool-")
						}
						state := p.State
						if state == "" {
							switch {
							case len(p.Output) > 0:
								state = "output-available"
							case p.ErrorText != "":
								state = "output-error"
							case p.ProviderExecuted:
								state = "output-available"
							default:
								continue
							}
						}
						switch state {
						case "input-streaming", "input-available", "approval-requested":
							// Incomplete or awaiting approval: skip so no dangling tool call without a result is sent.
							continue
						case "approval-responded":
							// Only emit if explicitly denied; approved calls without output yet have no result.
							if p.Approval == nil || p.Approval.Approved == nil || *p.Approval.Approved {
								continue
							}
						case "output-available", "output-error", "output-denied":
							// Valid terminal states with matching results.
						default:
							continue
						}

						input := p.Input
						if len(input) == 0 {
							input = json.RawMessage(`{}`)
						}
						callPM := p.CallProviderMetadata
						if len(callPM) == 0 {
							callPM = p.ProviderMetadata
						}
						assistantParts = append(assistantParts, spec.ToolCallPart{
							ToolCallID:       p.ToolCallID,
							ToolName:         toolName,
							Input:            input,
							ProviderExecuted: p.ProviderExecuted,
							ProviderMetadata: callPM,
						})
						if !p.ProviderExecuted {
							switch state {
							case "output-available":
								toolResults = append(toolResults, spec.ToolResultPart{
									ToolCallID: p.ToolCallID,
									ToolName:   toolName,
									Output:     rawOutputToToolResultOutput(p.Output),
								})
							case "output-error":
								toolResults = append(toolResults, spec.ToolResultPart{
									ToolCallID: p.ToolCallID,
									ToolName:   toolName,
									Output:     spec.ToolResultError(p.ErrorText),
									IsError:    true,
								})
							case "output-denied", "approval-responded":
								reason := p.ErrorText
								if reason == "" && p.Approval != nil && p.Approval.Reason != "" {
									reason = p.Approval.Reason
								}
								if reason == "" {
									reason = "Tool execution denied."
								}
								toolResults = append(toolResults, spec.ToolResultPart{
									ToolCallID: p.ToolCallID,
									ToolName:   toolName,
									Output:     spec.ToolResultError(reason),
									IsError:    true,
								})
							}
						}
					}
				}

				if len(assistantParts) > 0 {
					out = append(out, spec.Message{Role: spec.RoleAssistant, Content: assistantParts})
				}
				if len(toolResults) > 0 {
					out = append(out, spec.ToolMessage(toolResults...))
				}
			}

		default:
			return nil, fmt.Errorf("aisdk: unsupported UIMessage role %q: %w", msg.Role, spec.ErrInvalidRequest)
		}
	}

	return out, nil
}

func splitUIPartsByStep(parts []UIMessagePart) [][]UIMessagePart {
	var blocks [][]UIMessagePart
	var cur []UIMessagePart
	for _, p := range parts {
		if p.Type == "step-start" {
			if len(cur) > 0 {
				blocks = append(blocks, cur)
				cur = nil
			}
			continue
		}
		cur = append(cur, p)
	}
	if len(cur) > 0 {
		blocks = append(blocks, cur)
	}
	return blocks
}

func uiFilePartToSpec(p UIMessagePart) (spec.ContentPart, error) {
	isImage := strings.HasPrefix(p.MediaType, "image/")
	if strings.HasPrefix(p.URL, "data:") {
		mime, data, err := decodeDataURL(p.URL)
		if err != nil {
			return nil, err
		}
		if p.MediaType != "" {
			mime = p.MediaType
		}
		if strings.HasPrefix(mime, "image/") {
			return spec.ImagePart{Data: data, MediaType: mime}, nil
		}
		return spec.FilePart{Data: data, MediaType: mime, Filename: p.Filename}, nil
	}
	if isImage {
		return spec.ImagePart{URL: p.URL, MediaType: p.MediaType}, nil
	}
	return spec.FilePart{URL: p.URL, MediaType: p.MediaType, Filename: p.Filename}, nil
}

func decodeDataURL(u string) (mime string, data []byte, err error) {
	rest, ok := strings.CutPrefix(u, "data:")
	if !ok {
		return "", nil, fmt.Errorf("aisdk: invalid data URL")
	}
	meta, payload, ok := strings.Cut(rest, ",")
	if !ok {
		return "", nil, fmt.Errorf("aisdk: invalid data URL missing comma")
	}
	isBase64 := strings.HasSuffix(meta, ";base64")
	if isBase64 {
		mime = strings.TrimSuffix(meta, ";base64")
		decoded, decErr := base64.StdEncoding.DecodeString(payload)
		if decErr != nil {
			return "", nil, fmt.Errorf("aisdk: decode data URL base64: %w", decErr)
		}
		return mime, decoded, nil
	}
	return meta, []byte(payload), nil
}

func extractReasoningMetadata(pm spec.ProviderMetadata) (sig, redacted string) {
	if pm == nil {
		return "", ""
	}
	for _, ns := range []string{"aisdk", "anthropic", "gemini"} {
		if m := pm.Namespace(ns); m != nil {
			if sig == "" {
				if v, ok := m["signature"].(string); ok {
					sig = v
				} else if v, ok := m["thoughtSignature"].(string); ok {
					sig = v
				}
			}
			if redacted == "" {
				if v, ok := m["redactedData"].(string); ok {
					redacted = v
				}
			}
		}
	}
	return sig, redacted
}

func rawOutputToToolResultOutput(raw json.RawMessage) spec.ToolResultOutput {
	if len(raw) == 0 {
		return spec.ToolResultText("")
	}
	var s string
	if json.Unmarshal(raw, &s) == nil {
		return spec.ToolResultText(s)
	}
	return spec.ToolResultJSON(raw)
}
