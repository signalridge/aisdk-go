package spec

import "encoding/json"

// ToolDefinition declares a function or provider-defined tool available to the model.
type ToolDefinition struct {
	Type           string          `json:"type,omitempty"` // "function" (default) or "provider-defined"
	Name           string          `json:"name"`
	Description    string          `json:"description,omitempty"`
	InputSchema    json.RawMessage `json:"inputSchema,omitempty"`
	Strict         *bool           `json:"strict,omitempty"`
	ProviderToolID string          `json:"providerToolId,omitempty"`
	Args           map[string]any  `json:"args,omitempty"`
}

// ToolChoiceType selects how the model may invoke tools.
type ToolChoiceType string

const (
	ToolChoiceAuto     ToolChoiceType = "auto"
	ToolChoiceNone     ToolChoiceType = "none"
	ToolChoiceRequired ToolChoiceType = "required"
	ToolChoiceTool     ToolChoiceType = "tool"
)

// ToolChoice controls tool invocation policy for a call.
type ToolChoice struct {
	Type     ToolChoiceType `json:"type"`
	ToolName string         `json:"toolName,omitempty"`
}

// ResponseFormatType selects plain text vs structured JSON output.
type ResponseFormatType string

const (
	ResponseFormatText ResponseFormatType = "text"
	ResponseFormatJSON ResponseFormatType = "json"
)

// ResponseFormat configures structured output formatting on a LanguageModel call.
type ResponseFormat struct {
	Type        ResponseFormatType `json:"type"`
	Name        string             `json:"name,omitempty"`
	Description string             `json:"description,omitempty"`
	Schema      json.RawMessage    `json:"schema,omitempty"`
	Strict      *bool              `json:"strict,omitempty"`
}
