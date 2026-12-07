package openaicompat

import "github.com/signalridge/aisdk-go/spec"

// PresetSpec records the canonical base URL and verified structured-output capabilities
// for each built-in OpenAI-compatible preset.
type PresetSpec struct {
	Name               string
	BaseURL            string
	IncludeStreamUsage bool
	SessionHeader      string
	Capabilities       spec.ModelCapabilities
}

// PresetSpecs is the explicit per-preset capability table referenced by docs/design.md.
var PresetSpecs = map[string]PresetSpec{
	"deepseek": {
		Name:               "deepseek",
		BaseURL:            "https://api.deepseek.com/v1",
		IncludeStreamUsage: true,
		Capabilities: spec.ModelCapabilities{
			NativeJSONSchema: false,
			JSONObjectMode:   true,
			ToolCalling:      true,
			ForcedToolChoice: false,
			Vision:           false,
			PDF:              false,
			Reasoning:        true,
		},
	},
	"dashscope": {
		Name:               "dashscope",
		BaseURL:            "https://dashscope.aliyuncs.com/compatible-mode/v1",
		IncludeStreamUsage: true,
		Capabilities: spec.ModelCapabilities{
			NativeJSONSchema: false,
			JSONObjectMode:   true,
			ToolCalling:      true,
			ForcedToolChoice: false,
			Vision:           true,
			PDF:              false,
			Reasoning:        true,
		},
	},
	"moonshot": {
		Name:               "moonshot",
		BaseURL:            "https://api.moonshot.cn/v1",
		IncludeStreamUsage: true,
		Capabilities: spec.ModelCapabilities{
			NativeJSONSchema: false,
			JSONObjectMode:   true,
			ToolCalling:      true,
			ForcedToolChoice: false,
			Vision:           true,
			PDF:              false,
			Reasoning:        true,
		},
	},
	"zhipu": {
		Name:               "zhipu",
		BaseURL:            "https://open.bigmodel.cn/api/paas/v4",
		IncludeStreamUsage: true,
		Capabilities: spec.ModelCapabilities{
			NativeJSONSchema: false,
			JSONObjectMode:   true,
			ToolCalling:      true,
			ForcedToolChoice: false,
			Vision:           true,
			PDF:              false,
			Reasoning:        true,
		},
	},
	"siliconflow": {
		Name:               "siliconflow",
		BaseURL:            "https://api.siliconflow.cn/v1",
		IncludeStreamUsage: true,
		Capabilities: spec.ModelCapabilities{
			NativeJSONSchema: false,
			JSONObjectMode:   true,
			ToolCalling:      true,
			ForcedToolChoice: false,
			Vision:           true,
			PDF:              false,
			Reasoning:        true,
		},
	},
	"openrouter": {
		Name:               "openrouter",
		BaseURL:            "https://openrouter.ai/api/v1",
		IncludeStreamUsage: true,
		Capabilities: spec.ModelCapabilities{
			NativeJSONSchema: true,
			JSONObjectMode:   true,
			ToolCalling:      true,
			ForcedToolChoice: true,
			Vision:           true,
			PDF:              true,
			Reasoning:        true,
		},
	},
	// OpenCode Go preset.
	// Official documentation: https://opencode.ai/docs/console/go/ (and https://opencode.ai/docs/go)
	// Legacy translating gateway base URL: https://opencode.ai/zen/go/v1 (kept as default for compatibility).
	// For native per-model inference endpoints (https://opencode.ai/inference/go/<protocol>), see
	// OpenCodeGoInference(), LookupOpenCodeGoModel, and OpenCodeGoModelIDs in opencodego_catalog.go.
	// Clients must send a non-generic User-Agent and a stable per-conversation session ID in
	// header "x-opencode-session" (chat/generation only; embeddings do not send it).
	"opencodego": {
		Name:               "opencodego",
		BaseURL:            OpenCodeGoLegacyBaseURL,
		IncludeStreamUsage: true,
		SessionHeader:      OpenCodeGoSessionHeader,
		Capabilities: spec.ModelCapabilities{
			NativeJSONSchema: true,
			JSONObjectMode:   true,
			ToolCalling:      true,
			ForcedToolChoice: false,
			Vision:           true,
			PDF:              false,
			Reasoning:        true,
		},
	},
	"vllm": {
		Name:               "vllm",
		BaseURL:            "http://localhost:8000/v1",
		IncludeStreamUsage: true,
		Capabilities: spec.ModelCapabilities{
			NativeJSONSchema: true,
			JSONObjectMode:   true,
			ToolCalling:      true,
			ForcedToolChoice: true,
			Vision:           true,
			PDF:              false,
			Reasoning:        true,
		},
	},
	"lmstudio": {
		Name:               "lmstudio",
		BaseURL:            "http://localhost:1234/v1",
		IncludeStreamUsage: true,
		Capabilities: spec.ModelCapabilities{
			NativeJSONSchema: true,
			JSONObjectMode:   true,
			ToolCalling:      true,
			ForcedToolChoice: true,
			Vision:           true,
			PDF:              false,
			Reasoning:        true,
		},
	},
	"llamacpp": {
		Name:               "llamacpp",
		BaseURL:            "http://localhost:8080/v1",
		IncludeStreamUsage: true,
		Capabilities: spec.ModelCapabilities{
			NativeJSONSchema: true,
			JSONObjectMode:   true,
			ToolCalling:      true,
			ForcedToolChoice: true,
			Vision:           true,
			PDF:              false,
			Reasoning:        true,
		},
	},
}

// Known OpenCode Go model IDs observed from GET https://opencode.ai/zen/go/v1/models
// (docs: https://opencode.ai/docs/console/go/).
const (
	OpenCodeGoModelDeepSeekV41Flash = "deepseek-v4.1-flash"
	OpenCodeGoModelDeepSeekV4Pro    = "deepseek-v4-pro"
	OpenCodeGoModelQwen38Flash      = "qwen3.8-flash"
	OpenCodeGoModelQwen38Max        = "qwen3.8-max"
	OpenCodeGoModelGLM53            = "glm-5.3"
	OpenCodeGoModelGLM53Flash       = "glm-5.3-flash"
	OpenCodeGoModelKimiK3           = "kimi-k3"
	OpenCodeGoModelKimiK31Pro       = "kimi-k3.1-pro"
	OpenCodeGoModelMiniMaxM3        = "minimax-m3"
	OpenCodeGoModelMiMoV26Pro       = "mimo-v2.6-pro"
)

// OpenCodeGoModels lists the 10 model IDs supported via the legacy OpenCode Go
// translating gateway (https://opencode.ai/zen/go/v1). Note that qwen3.8-flash,
// qwen3.8-max, and minimax-m3 use the Anthropic Messages protocol natively and do
// not run on https://opencode.ai/inference/go/openai/v1; callers targeting native
// inference endpoints should use LookupOpenCodeGoModel and OpenCodeGoModelIDs.
var OpenCodeGoModels = []string{
	OpenCodeGoModelDeepSeekV41Flash,
	OpenCodeGoModelDeepSeekV4Pro,
	OpenCodeGoModelQwen38Flash,
	OpenCodeGoModelQwen38Max,
	OpenCodeGoModelGLM53,
	OpenCodeGoModelGLM53Flash,
	OpenCodeGoModelKimiK3,
	OpenCodeGoModelKimiK31Pro,
	OpenCodeGoModelMiniMaxM3,
	OpenCodeGoModelMiMoV26Pro,
}

func fromPreset(key string, opts ...Option) *Provider {
	ps := PresetSpecs[key]
	base := []Option{
		WithName(ps.Name),
		WithBaseURL(ps.BaseURL),
		WithIncludeStreamUsage(ps.IncludeStreamUsage),
		WithSessionHeader(ps.SessionHeader),
		WithCapabilities(ps.Capabilities),
	}
	return New(append(base, opts...)...)
}

func DeepSeek(opts ...Option) *Provider  { return fromPreset("deepseek", opts...) }
func DashScope(opts ...Option) *Provider { return fromPreset("dashscope", opts...) }
func Qwen(opts ...Option) *Provider      { return DashScope(opts...) }
func DashScopeIntl(opts ...Option) *Provider {
	return DashScope(append([]Option{WithBaseURL("https://dashscope-intl.aliyuncs.com/compatible-mode/v1")}, opts...)...)
}
func Moonshot(opts ...Option) *Provider { return fromPreset("moonshot", opts...) }
func Kimi(opts ...Option) *Provider     { return Moonshot(opts...) }
func MoonshotGlobal(opts ...Option) *Provider {
	return Moonshot(append([]Option{WithBaseURL("https://api.moonshot.ai/v1")}, opts...)...)
}
func Zhipu(opts ...Option) *Provider       { return fromPreset("zhipu", opts...) }
func SiliconFlow(opts ...Option) *Provider { return fromPreset("siliconflow", opts...) }
func SiliconFlowGlobal(opts ...Option) *Provider {
	return SiliconFlow(append([]Option{WithBaseURL("https://api.siliconflow.com/v1")}, opts...)...)
}
func OpenRouter(opts ...Option) *Provider { return fromPreset("openrouter", opts...) }
func OpenCodeGo(opts ...Option) *Provider { return fromPreset("opencodego", opts...) }
func VLLM(opts ...Option) *Provider       { return fromPreset("vllm", opts...) }
func LMStudio(opts ...Option) *Provider   { return fromPreset("lmstudio", opts...) }
func LlamaCpp(opts ...Option) *Provider   { return fromPreset("llamacpp", opts...) }
