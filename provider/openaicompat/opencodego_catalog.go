package openaicompat

import (
	"slices"

	"github.com/signalridge/aisdk-go/spec"
)

// OpenCodeGoProtocol identifies the native inference wire protocol reported by
// the OpenCode Go model catalog (GET https://opencode.ai/zen/go/v1/models).
type OpenCodeGoProtocol string

const (
	// OpenCodeGoProtocolChatCompletions targets OpenAI-compatible /chat/completions
	// via provider/openaicompat (OpenCodeGoInference).
	OpenCodeGoProtocolChatCompletions OpenCodeGoProtocol = "chat-completions"
	// OpenCodeGoProtocolMessages targets Anthropic Messages /v1/messages via provider/anthropic.
	OpenCodeGoProtocolMessages OpenCodeGoProtocol = "messages"
	// OpenCodeGoProtocolResponses targets OpenAI Responses /v1/responses via provider/openai (.Responses).
	OpenCodeGoProtocolResponses OpenCodeGoProtocol = "responses"
	// OpenCodeGoProtocolGenerateContent targets Google Gemini generateContent via provider/gemini.
	OpenCodeGoProtocolGenerateContent OpenCodeGoProtocol = "generate-content"
	// OpenCodeGoProtocolEmbeddings targets OpenAI-compatible /embeddings.
	OpenCodeGoProtocolEmbeddings OpenCodeGoProtocol = "embeddings"
	// OpenCodeGoProtocolSystemOne targets OpenCode Go's System One decisions API (not yet in aisdk-go).
	OpenCodeGoProtocolSystemOne OpenCodeGoProtocol = "systemone"
)

// OpenCode Go base URLs and required session header.
//
// OpenCodeGo() retains OpenCodeGoLegacyBaseURL (https://opencode.ai/zen/go/v1) for
// backward compatibility because that gateway translates all models through OpenAI
// Chat Completions. For native per-model wire protocols, use OpenCodeGoInference()
// or pair OpenCodeGoAnthropicBaseURL / OpenCodeGoOpenAIBaseURL / OpenCodeGoGoogleBaseURL
// with provider/anthropic, provider/openai (.Responses), or provider/gemini and
// WithSessionHeader(OpenCodeGoSessionHeader).
const (
	OpenCodeGoLegacyBaseURL    = "https://opencode.ai/zen/go/v1"
	OpenCodeGoOpenAIBaseURL    = "https://opencode.ai/inference/go/openai/v1"
	OpenCodeGoAnthropicBaseURL = "https://opencode.ai/inference/go/anthropic/v1"
	OpenCodeGoGoogleBaseURL    = "https://opencode.ai/inference/go/google/v1beta"
	OpenCodeGoSystemOneBaseURL = "https://opencode.ai/inference/go/systemone/v1"
	OpenCodeGoSessionHeader    = "x-opencode-session"
)

// OpenCodeGoModelSpec describes a model's native protocol, base URL, and key
// capabilities from the OpenCode Go catalog snapshot.
type OpenCodeGoModelSpec struct {
	// ID is the OpenCode Go model identifier passed to Chat/Responses/Embedding.
	ID string
	// Type is the model modality class reported by the catalog ("chat", "embedding", or "decision").
	Type string
	// Protocol is the native inference wire protocol supported by aisdk-go for this model
	// (e.g. OpenCodeGoProtocolGenerateContent for gemini-4-argon, whose catalog recommended_api is "interactions").
	Protocol OpenCodeGoProtocol
	// RecommendedAPI is the raw recommended_api string reported by GET /zen/go/v1/models.
	RecommendedAPI string
	// SupportedAPIs lists all wire protocol keys declared under the catalog entry's api object.
	SupportedAPIs []string
	// BaseURL is the native inference base URL corresponding to Protocol.
	BaseURL string
	// StructuredOutput reports whether the model natively enforces json_schema structured output.
	StructuredOutput bool
	// ForcedToolChoice reports whether the model supports forcing a specific tool (tool_choice="tool").
	ForcedToolChoice bool
	// Reasoning reports whether the model supports extended thinking / reasoning output.
	Reasoning bool
	// ReasoningEffort lists the catalog-supported reasoning effort levels (e.g. "low", "high", "max"), if any.
	ReasoningEffort []string
}

// openCodeGoCatalog maps OpenCode Go model IDs to their native inference protocol,
// base URL, and structured-output/reasoning capabilities (derived from the OpenCode Go
// /zen/go/v1/models catalog snapshot). Kept unexported to prevent mutation or data races;
// use LookupOpenCodeGoModel and OpenCodeGoModelIDs to read safely.
var openCodeGoCatalog = map[string]OpenCodeGoModelSpec{
	"beam-contributor": {
		ID: "beam-contributor", Type: "chat", Protocol: OpenCodeGoProtocolChatCompletions,
		RecommendedAPI: "chat-completions", SupportedAPIs: []string{"chat-completions"},
		BaseURL: OpenCodeGoOpenAIBaseURL, StructuredOutput: true, ForcedToolChoice: true,
		Reasoning: true, ReasoningEffort: []string{"low", "medium", "high", "xhigh", "max"},
	},
	"claude-haiku-5-5": {
		ID: "claude-haiku-5-5", Type: "chat", Protocol: OpenCodeGoProtocolMessages,
		RecommendedAPI: "messages", SupportedAPIs: []string{"messages"},
		BaseURL: OpenCodeGoAnthropicBaseURL, StructuredOutput: true, ForcedToolChoice: true,
		Reasoning: true, ReasoningEffort: []string{"low", "medium", "high", "xhigh", "max"},
	},
	"deepseek-v4-pro": {
		ID: "deepseek-v4-pro", Type: "chat", Protocol: OpenCodeGoProtocolChatCompletions,
		RecommendedAPI: "chat-completions", SupportedAPIs: []string{"chat-completions"},
		BaseURL: OpenCodeGoOpenAIBaseURL, StructuredOutput: true, ForcedToolChoice: true,
		Reasoning: true, ReasoningEffort: []string{"high", "max"},
	},
	"deepseek-v4.1-flash": {
		ID: "deepseek-v4.1-flash", Type: "chat", Protocol: OpenCodeGoProtocolChatCompletions,
		RecommendedAPI: "chat-completions", SupportedAPIs: []string{"chat-completions"},
		BaseURL: OpenCodeGoOpenAIBaseURL, StructuredOutput: true, ForcedToolChoice: true,
		Reasoning: true, ReasoningEffort: []string{"low", "high", "max"},
	},
	"gemini-4-argon": {
		ID: "gemini-4-argon", Type: "chat", Protocol: OpenCodeGoProtocolGenerateContent,
		RecommendedAPI: "interactions", SupportedAPIs: []string{"generate-content", "interactions"},
		BaseURL: OpenCodeGoGoogleBaseURL, StructuredOutput: true, ForcedToolChoice: true,
		Reasoning: true, ReasoningEffort: []string{"low", "medium", "high"},
	},
	"gemini-decision-1": {
		ID: "gemini-decision-1", Type: "decision", Protocol: OpenCodeGoProtocolSystemOne,
		RecommendedAPI: "systemone", SupportedAPIs: []string{"systemone"},
		BaseURL: OpenCodeGoSystemOneBaseURL,
	},
	"gemini-embedding-2": {
		ID: "gemini-embedding-2", Type: "embedding", Protocol: OpenCodeGoProtocolEmbeddings,
		RecommendedAPI: "embeddings", SupportedAPIs: []string{"embeddings"},
		BaseURL: OpenCodeGoOpenAIBaseURL,
	},
	"glm-5.3": {
		ID: "glm-5.3", Type: "chat", Protocol: OpenCodeGoProtocolChatCompletions,
		RecommendedAPI: "chat-completions", SupportedAPIs: []string{"chat-completions"},
		BaseURL: OpenCodeGoOpenAIBaseURL, StructuredOutput: true, ForcedToolChoice: false,
		Reasoning: true, ReasoningEffort: []string{"low", "high", "max"},
	},
	"glm-5.3-flash": {
		ID: "glm-5.3-flash", Type: "chat", Protocol: OpenCodeGoProtocolChatCompletions,
		RecommendedAPI: "chat-completions", SupportedAPIs: []string{"chat-completions"},
		BaseURL: OpenCodeGoOpenAIBaseURL, StructuredOutput: true, ForcedToolChoice: false,
		Reasoning: true, ReasoningEffort: []string{"low", "high", "max"},
	},
	"glm-5.4": {
		ID: "glm-5.4", Type: "chat", Protocol: OpenCodeGoProtocolChatCompletions,
		RecommendedAPI: "chat-completions", SupportedAPIs: []string{"chat-completions"},
		BaseURL: OpenCodeGoOpenAIBaseURL, StructuredOutput: true, ForcedToolChoice: false,
		Reasoning: true, ReasoningEffort: []string{"low", "high", "max"},
	},
	"gpt-5.6-luna": {
		ID: "gpt-5.6-luna", Type: "chat", Protocol: OpenCodeGoProtocolResponses,
		RecommendedAPI: "responses", SupportedAPIs: []string{"responses"},
		BaseURL: OpenCodeGoOpenAIBaseURL, StructuredOutput: true, ForcedToolChoice: true,
		Reasoning: true, ReasoningEffort: []string{"none", "low", "medium", "high", "xhigh", "max"},
	},
	"gpt-6-luna": {
		ID: "gpt-6-luna", Type: "chat", Protocol: OpenCodeGoProtocolResponses,
		RecommendedAPI: "responses", SupportedAPIs: []string{"responses"},
		BaseURL: OpenCodeGoOpenAIBaseURL, StructuredOutput: true, ForcedToolChoice: true,
		Reasoning: true, ReasoningEffort: []string{"none", "low", "medium", "high", "xhigh", "max"},
	},
	"gpt-6-luna-decision": {
		ID: "gpt-6-luna-decision", Type: "decision", Protocol: OpenCodeGoProtocolSystemOne,
		RecommendedAPI: "systemone", SupportedAPIs: []string{"systemone"},
		BaseURL: OpenCodeGoSystemOneBaseURL,
	},
	"grok-4.7": {
		ID: "grok-4.7", Type: "chat", Protocol: OpenCodeGoProtocolResponses,
		RecommendedAPI: "responses", SupportedAPIs: []string{"responses"},
		BaseURL: OpenCodeGoOpenAIBaseURL, StructuredOutput: true, ForcedToolChoice: true,
		Reasoning: true, ReasoningEffort: []string{"low", "medium", "high", "xhigh"},
	},
	"hy3": {
		ID: "hy3", Type: "chat", Protocol: OpenCodeGoProtocolChatCompletions,
		RecommendedAPI: "chat-completions", SupportedAPIs: []string{"chat-completions"},
		BaseURL: OpenCodeGoOpenAIBaseURL, StructuredOutput: false, ForcedToolChoice: false,
		Reasoning: true, ReasoningEffort: []string{"none", "low", "high"},
	},
	"hy4": {
		ID: "hy4", Type: "chat", Protocol: OpenCodeGoProtocolChatCompletions,
		RecommendedAPI: "chat-completions", SupportedAPIs: []string{"chat-completions"},
		BaseURL: OpenCodeGoOpenAIBaseURL, StructuredOutput: false, ForcedToolChoice: false,
		Reasoning: true, ReasoningEffort: []string{"none", "high"},
	},
	"hy4-flash": {
		ID: "hy4-flash", Type: "chat", Protocol: OpenCodeGoProtocolChatCompletions,
		RecommendedAPI: "chat-completions", SupportedAPIs: []string{"chat-completions"},
		BaseURL: OpenCodeGoOpenAIBaseURL, StructuredOutput: true, ForcedToolChoice: false,
		Reasoning: true, ReasoningEffort: []string{"none", "high"},
	},
	"iceman-contributor-free": {
		ID: "iceman-contributor-free", Type: "chat", Protocol: OpenCodeGoProtocolChatCompletions,
		RecommendedAPI: "chat-completions", SupportedAPIs: []string{"chat-completions"},
		BaseURL: OpenCodeGoOpenAIBaseURL, StructuredOutput: false, ForcedToolChoice: false,
		Reasoning: true,
	},
	"jev-1.14": {
		ID: "jev-1.14", Type: "decision", Protocol: OpenCodeGoProtocolSystemOne,
		RecommendedAPI: "systemone", SupportedAPIs: []string{"systemone"},
		BaseURL: OpenCodeGoSystemOneBaseURL, StructuredOutput: true,
	},
	"kimi-k3": {
		ID: "kimi-k3", Type: "chat", Protocol: OpenCodeGoProtocolChatCompletions,
		RecommendedAPI: "chat-completions", SupportedAPIs: []string{"chat-completions"},
		BaseURL: OpenCodeGoOpenAIBaseURL, StructuredOutput: true, ForcedToolChoice: false,
		Reasoning: true, ReasoningEffort: []string{"max"},
	},
	"kimi-k3.1-pro": {
		ID: "kimi-k3.1-pro", Type: "chat", Protocol: OpenCodeGoProtocolChatCompletions,
		RecommendedAPI: "chat-completions", SupportedAPIs: []string{"chat-completions"},
		BaseURL: OpenCodeGoOpenAIBaseURL, StructuredOutput: true, ForcedToolChoice: false,
		Reasoning: true, ReasoningEffort: []string{"low", "high", "max"},
	},
	"longcat-2.5": {
		ID: "longcat-2.5", Type: "chat", Protocol: OpenCodeGoProtocolChatCompletions,
		RecommendedAPI: "chat-completions", SupportedAPIs: []string{"chat-completions"},
		BaseURL: OpenCodeGoOpenAIBaseURL, StructuredOutput: false, ForcedToolChoice: false,
		Reasoning: true,
	},
	"mimo-v2.6-flash": {
		ID: "mimo-v2.6-flash", Type: "chat", Protocol: OpenCodeGoProtocolChatCompletions,
		RecommendedAPI: "chat-completions", SupportedAPIs: []string{"chat-completions"},
		BaseURL: OpenCodeGoOpenAIBaseURL, StructuredOutput: false, ForcedToolChoice: false,
		Reasoning: true,
	},
	"mimo-v2.6-pro": {
		ID: "mimo-v2.6-pro", Type: "chat", Protocol: OpenCodeGoProtocolChatCompletions,
		RecommendedAPI: "chat-completions", SupportedAPIs: []string{"chat-completions"},
		BaseURL: OpenCodeGoOpenAIBaseURL, StructuredOutput: false, ForcedToolChoice: false,
		Reasoning: true,
	},
	"minimax-m3": {
		ID: "minimax-m3", Type: "chat", Protocol: OpenCodeGoProtocolMessages,
		RecommendedAPI: "messages", SupportedAPIs: []string{"messages"},
		BaseURL: OpenCodeGoAnthropicBaseURL, StructuredOutput: false, ForcedToolChoice: false,
		Reasoning: true,
	},
	"minimax-m3.1-flash": {
		ID: "minimax-m3.1-flash", Type: "chat", Protocol: OpenCodeGoProtocolChatCompletions,
		RecommendedAPI: "chat-completions", SupportedAPIs: []string{"chat-completions"},
		BaseURL: OpenCodeGoOpenAIBaseURL, StructuredOutput: false, ForcedToolChoice: false,
		Reasoning: true, ReasoningEffort: []string{"low", "medium", "high", "xhigh", "max"},
	},
	"minimax-m4": {
		ID: "minimax-m4", Type: "chat", Protocol: OpenCodeGoProtocolChatCompletions,
		RecommendedAPI: "chat-completions", SupportedAPIs: []string{"chat-completions", "messages"},
		BaseURL: OpenCodeGoOpenAIBaseURL, StructuredOutput: false, ForcedToolChoice: false,
		Reasoning: true, ReasoningEffort: []string{"low", "medium", "high", "xhigh", "max"},
	},
	"muse-spark-1.2-contributor": {
		ID: "muse-spark-1.2-contributor", Type: "chat", Protocol: OpenCodeGoProtocolResponses,
		RecommendedAPI: "responses", SupportedAPIs: []string{"responses"},
		BaseURL: OpenCodeGoOpenAIBaseURL, StructuredOutput: true, ForcedToolChoice: false,
		Reasoning: true, ReasoningEffort: []string{"minimal", "low", "medium", "high", "xhigh"},
	},
	"muse-spark-1.3-contributor": {
		ID: "muse-spark-1.3-contributor", Type: "chat", Protocol: OpenCodeGoProtocolResponses,
		RecommendedAPI: "responses", SupportedAPIs: []string{"responses"},
		BaseURL: OpenCodeGoOpenAIBaseURL, StructuredOutput: true, ForcedToolChoice: false,
		Reasoning: true, ReasoningEffort: []string{"minimal", "low", "medium", "high", "xhigh"},
	},
	"qwen3-embedding-8b": {
		ID: "qwen3-embedding-8b", Type: "embedding", Protocol: OpenCodeGoProtocolEmbeddings,
		RecommendedAPI: "embeddings", SupportedAPIs: []string{"embeddings"},
		BaseURL: OpenCodeGoOpenAIBaseURL,
	},
	"qwen3.7-plus": {
		ID: "qwen3.7-plus", Type: "chat", Protocol: OpenCodeGoProtocolMessages,
		RecommendedAPI: "messages", SupportedAPIs: []string{"messages"},
		BaseURL: OpenCodeGoAnthropicBaseURL, StructuredOutput: false, ForcedToolChoice: true,
		Reasoning: true,
	},
	"qwen3.8-flash": {
		ID: "qwen3.8-flash", Type: "chat", Protocol: OpenCodeGoProtocolMessages,
		RecommendedAPI: "messages", SupportedAPIs: []string{"messages"},
		BaseURL: OpenCodeGoAnthropicBaseURL, StructuredOutput: true, ForcedToolChoice: true,
		Reasoning: true, ReasoningEffort: []string{"low", "medium", "xhigh"},
	},
	"qwen3.8-max": {
		ID: "qwen3.8-max", Type: "chat", Protocol: OpenCodeGoProtocolMessages,
		RecommendedAPI: "messages", SupportedAPIs: []string{"messages"},
		BaseURL: OpenCodeGoAnthropicBaseURL, StructuredOutput: true, ForcedToolChoice: true,
		Reasoning: true, ReasoningEffort: []string{"low", "medium", "xhigh"},
	},
	"qwen4-max": {
		ID: "qwen4-max", Type: "chat", Protocol: OpenCodeGoProtocolMessages,
		RecommendedAPI: "messages", SupportedAPIs: []string{"messages"},
		BaseURL: OpenCodeGoAnthropicBaseURL, StructuredOutput: true, ForcedToolChoice: true,
		Reasoning: true, ReasoningEffort: []string{"low", "high", "xhigh"},
	},
	"step-5": {
		ID: "step-5", Type: "chat", Protocol: OpenCodeGoProtocolChatCompletions,
		RecommendedAPI: "chat-completions", SupportedAPIs: []string{"chat-completions"},
		BaseURL: OpenCodeGoOpenAIBaseURL, StructuredOutput: false, ForcedToolChoice: false,
		Reasoning: true,
	},
	"subq-savant-1.4-free": {
		ID: "subq-savant-1.4-free", Type: "chat", Protocol: OpenCodeGoProtocolResponses,
		RecommendedAPI: "responses", SupportedAPIs: []string{"responses"},
		BaseURL: OpenCodeGoOpenAIBaseURL, StructuredOutput: true, ForcedToolChoice: false,
		Reasoning: true, ReasoningEffort: []string{"low", "high", "max"},
	},
	"text-embedding-3-small": {
		ID: "text-embedding-3-small", Type: "embedding", Protocol: OpenCodeGoProtocolEmbeddings,
		RecommendedAPI: "embeddings", SupportedAPIs: []string{"embeddings"},
		BaseURL: OpenCodeGoOpenAIBaseURL,
	},
}

// LookupOpenCodeGoModel returns a defensive copy of the catalog specification for modelID.
func LookupOpenCodeGoModel(modelID string) (OpenCodeGoModelSpec, bool) {
	m, ok := openCodeGoCatalog[modelID]
	if !ok {
		return OpenCodeGoModelSpec{}, false
	}
	m.SupportedAPIs = slices.Clone(m.SupportedAPIs)
	m.ReasoningEffort = slices.Clone(m.ReasoningEffort)
	return m, true
}

// OpenCodeGoModelIDs returns a freshly allocated, lexicographically sorted slice of
// all model IDs in the built-in OpenCode Go catalog snapshot.
func OpenCodeGoModelIDs() []string {
	ids := make([]string, 0, len(openCodeGoCatalog))
	for id := range openCodeGoCatalog {
		ids = append(ids, id)
	}
	slices.Sort(ids)
	return ids
}

// OpenCodeGoChatCapabilities returns conservative per-model ModelCapabilities for
// OpenCode Go chat-completions models based on the built-in catalog snapshot.
// It returns (caps, true) only when modelID is a cataloged chat model whose native
// protocol is OpenCodeGoProtocolChatCompletions; for models on other protocols
// (such as Anthropic Messages), non-chat models (embeddings/decisions), or unlisted
// IDs, it returns (PresetSpecs["opencodego"].Capabilities, false).
func OpenCodeGoChatCapabilities(modelID string) (spec.ModelCapabilities, bool) {
	caps := PresetSpecs["opencodego"].Capabilities
	m, ok := openCodeGoCatalog[modelID]
	if !ok || m.Type != "chat" || m.Protocol != OpenCodeGoProtocolChatCompletions {
		return caps, false
	}
	caps.NativeJSONSchema = m.StructuredOutput
	caps.ForcedToolChoice = m.ForcedToolChoice
	caps.Reasoning = m.Reasoning
	return caps, true
}

// OpenCodeGoInference creates an OpenAI-compatible Provider targeting OpenCode Go's
// native OpenAI inference endpoint (https://opencode.ai/inference/go/openai/v1)
// with the required x-opencode-session header enabled.
func OpenCodeGoInference(opts ...Option) *Provider {
	return OpenCodeGo(append([]Option{WithBaseURL(OpenCodeGoOpenAIBaseURL)}, opts...)...)
}
