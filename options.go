package aisdk

import (
	"context"
	"encoding/json"
	"maps"

	"github.com/signalridge/aisdk-go/spec"
)

type callConfig struct {
	system           string
	prompt           string
	messages         []spec.Message
	maxOutputTokens  *int
	temperature      *float64
	topP             *float64
	topK             *int
	presencePenalty  *float64
	frequencyPenalty *float64
	stopSequences    []string
	seed             *int64

	tools              []Tool
	toolChoice         *spec.ToolChoice
	responseFormat     *spec.ResponseFormat
	headers            map[string]string
	sessionID          string
	callID             string
	providerOptions    spec.ProviderOptions
	includeRawChunks   bool
	maxStreamLineBytes int

	maxSteps        int
	maxStepsSet     bool
	stopWhen        []StopCondition
	prepareStep     PrepareStepFunc
	onStepFinish    func(StepResult)
	onFinish        func(*GenerateTextResult)
	toolConcurrency int
	abortOnToolErr  bool
	repairToolCall  ToolCallRepairFunc

	retryPolicy RetryPolicy
}

const maxSafetySteps = 1000

func defaultCallConfig() callConfig {
	return callConfig{
		toolConcurrency: 4,
		retryPolicy:     DefaultRetryPolicy(),
	}
}

// effectiveStopConfig resolves step-limit and StopWhen termination rules:
//   - If neither WithMaxSteps nor WithStopWhen is passed, defaults to IsStepCount(1).
//   - If WithMaxSteps(n) is passed, includes IsStepCount(n) and caps ceiling at n.
//   - If only WithStopWhen(...) is passed, evaluates caller conditions without clamping to 1 step
//     (bounded only by maxSafetySteps to prevent runaway loops without ctx cancellation).
func (c *callConfig) effectiveStopConfig() (conds []StopCondition, ceiling int) {
	if !c.maxStepsSet && len(c.stopWhen) == 0 {
		return []StopCondition{IsStepCount(1)}, 1
	}
	conds = append(conds, c.stopWhen...)
	if c.maxStepsSet && c.maxSteps > 0 {
		conds = append(conds, IsStepCount(c.maxSteps))
		return conds, c.maxSteps
	}
	return conds, maxSafetySteps
}

func (c *callConfig) buildMessages() []spec.Message {
	var msgs []spec.Message
	if c.system != "" {
		msgs = append(msgs, spec.SystemMessage(c.system))
	}
	if len(c.messages) > 0 {
		msgs = append(msgs, c.messages...)
	} else if c.prompt != "" {
		msgs = append(msgs, spec.UserMessage(c.prompt))
	}
	return msgs
}

func (c *callConfig) toSpecCallOptions(msgs []spec.Message) spec.CallOptions {
	defs := make([]spec.ToolDefinition, len(c.tools))
	for i, t := range c.tools {
		defs[i] = t.Definition()
	}
	var hdrs map[string]string
	if len(c.headers) > 0 {
		hdrs = make(map[string]string, len(c.headers))
		maps.Copy(hdrs, c.headers)
	}
	return spec.CallOptions{
		Prompt:             msgs,
		MaxOutputTokens:    c.maxOutputTokens,
		Temperature:        c.temperature,
		TopP:               c.topP,
		TopK:               c.topK,
		PresencePenalty:    c.presencePenalty,
		FrequencyPenalty:   c.frequencyPenalty,
		StopSequences:      c.stopSequences,
		Seed:               c.seed,
		Tools:              defs,
		ToolChoice:         c.toolChoice,
		ResponseFormat:     c.responseFormat,
		Headers:            hdrs,
		SessionID:          c.sessionID,
		CallID:             c.callID,
		ProviderOptions:    c.providerOptions.Clone(),
		IncludeRawChunks:   c.includeRawChunks,
		MaxStreamLineBytes: c.maxStreamLineBytes,
	}
}

// CallOption configures GenerateText and StreamText.
type CallOption func(*callConfig)

func WithSystem(system string) CallOption {
	return func(c *callConfig) { c.system = system }
}

func WithPrompt(prompt string) CallOption {
	return func(c *callConfig) { c.prompt = prompt }
}

func WithMessages(messages ...spec.Message) CallOption {
	return func(c *callConfig) { c.messages = append(c.messages, messages...) }
}

func WithMaxOutputTokens(n int) CallOption {
	return func(c *callConfig) { c.maxOutputTokens = &n }
}

func WithTemperature(t float64) CallOption {
	return func(c *callConfig) { c.temperature = &t }
}

func WithTopP(p float64) CallOption {
	return func(c *callConfig) { c.topP = &p }
}

func WithTopK(k int) CallOption {
	return func(c *callConfig) { c.topK = &k }
}

func WithPresencePenalty(p float64) CallOption {
	return func(c *callConfig) { c.presencePenalty = &p }
}

func WithFrequencyPenalty(p float64) CallOption {
	return func(c *callConfig) { c.frequencyPenalty = &p }
}

func WithStopSequences(seqs ...string) CallOption {
	return func(c *callConfig) { c.stopSequences = append(c.stopSequences, seqs...) }
}

func WithSeed(seed int64) CallOption {
	return func(c *callConfig) { c.seed = &seed }
}

func WithTools(tools ...Tool) CallOption {
	return func(c *callConfig) { c.tools = append(c.tools, tools...) }
}

func WithToolChoice(tc spec.ToolChoice) CallOption {
	return func(c *callConfig) { c.toolChoice = &tc }
}

func WithResponseFormat(rf spec.ResponseFormat) CallOption {
	return func(c *callConfig) { c.responseFormat = &rf }
}

func WithHeaders(headers map[string]string) CallOption {
	return func(c *callConfig) {
		if c.headers == nil {
			c.headers = make(map[string]string, len(headers))
		}
		maps.Copy(c.headers, headers)
	}
}

// WithSessionID sets an explicit conversation session ID (e.g. x-opencode-session)
// shared across all steps of the call.
func WithSessionID(id string) CallOption {
	return func(c *callConfig) { c.sessionID = id }
}

func WithProviderOptions(opts spec.ProviderOptions) CallOption {
	return func(c *callConfig) { c.providerOptions.Merge(opts) }
}

func WithIncludeRawChunks(include bool) CallOption {
	return func(c *callConfig) { c.includeRawChunks = include }
}

// WithMaxStreamLineBytes configures the maximum SSE/NDJSON line or event payload
// size in bytes for streaming calls. Values <= 0 use the 8 MiB default.
func WithMaxStreamLineBytes(n int) CallOption {
	return func(c *callConfig) { c.maxStreamLineBytes = n }
}

func WithMaxSteps(n int) CallOption {
	return func(c *callConfig) {
		if n > 0 {
			c.maxSteps = n
			c.maxStepsSet = true
		}
	}
}

func WithStopWhen(conds ...StopCondition) CallOption {
	return func(c *callConfig) { c.stopWhen = append(c.stopWhen, conds...) }
}

// WithRepairToolCall registers an optional hook invoked when model-generated tool
// call arguments fail JSON validation.
func WithRepairToolCall(fn ToolCallRepairFunc) CallOption {
	return func(c *callConfig) { c.repairToolCall = fn }
}

func WithPrepareStep(fn PrepareStepFunc) CallOption {
	return func(c *callConfig) { c.prepareStep = fn }
}

func WithOnStepFinish(fn func(StepResult)) CallOption {
	return func(c *callConfig) { c.onStepFinish = fn }
}

func WithOnFinish(fn func(*GenerateTextResult)) CallOption {
	return func(c *callConfig) { c.onFinish = fn }
}

func WithToolConcurrency(n int) CallOption {
	return func(c *callConfig) {
		if n > 0 {
			c.toolConcurrency = n
		}
	}
}

func WithAbortOnToolError(abort bool) CallOption {
	return func(c *callConfig) { c.abortOnToolErr = abort }
}

func WithMaxRetries(n int) CallOption {
	return func(c *callConfig) { c.retryPolicy.MaxRetries = n }
}

func WithRetryPolicy(p RetryPolicy) CallOption {
	return func(c *callConfig) { c.retryPolicy = p }
}

// OutputMode selects how GenerateObject / StreamObject enforces structured JSON output.
type OutputMode string

const (
	OutputModeAuto         OutputMode = "auto"
	OutputModeNativeSchema OutputMode = "native-schema"
	OutputModeToolCall     OutputMode = "tool-call"
	OutputModePromptJSON   OutputMode = "prompt-json"
)

// RepairTextFunc is an optional callback invoked when JSON parsing/repair fails.
type RepairTextFunc func(ctx context.Context, raw string, parseErr error) (string, error)

type objectConfig struct {
	call       callConfig
	mode       OutputMode
	schema     json.RawMessage
	schemaName string
	schemaDesc string
	toolName   string
	repairJSON bool
	repairText RepairTextFunc
	strict     *bool
}

func defaultObjectConfig() objectConfig {
	strict := true
	return objectConfig{
		call:       defaultCallConfig(),
		mode:       OutputModeAuto,
		schemaName: "response",
		toolName:   "__structured_output__",
		repairJSON: true,
		strict:     &strict,
	}
}

// ObjectOption configures GenerateObject and StreamObject.
type ObjectOption func(*objectConfig)

func WithObjectCallOptions(opts ...CallOption) ObjectOption {
	return func(c *objectConfig) {
		for _, opt := range opts {
			opt(&c.call)
		}
	}
}

func WithObjectSystem(s string) ObjectOption { return WithObjectCallOptions(WithSystem(s)) }
func WithObjectPrompt(p string) ObjectOption { return WithObjectCallOptions(WithPrompt(p)) }
func WithObjectMessages(m ...spec.Message) ObjectOption {
	return WithObjectCallOptions(WithMessages(m...))
}
func WithObjectMaxOutputTokens(n int) ObjectOption {
	return WithObjectCallOptions(WithMaxOutputTokens(n))
}
func WithObjectTemperature(t float64) ObjectOption { return WithObjectCallOptions(WithTemperature(t)) }
func WithObjectProviderOptions(o spec.ProviderOptions) ObjectOption {
	return WithObjectCallOptions(WithProviderOptions(o))
}
func WithObjectRetryPolicy(p RetryPolicy) ObjectOption {
	return WithObjectCallOptions(WithRetryPolicy(p))
}
func WithObjectHeaders(h map[string]string) ObjectOption {
	return WithObjectCallOptions(WithHeaders(h))
}
func WithObjectSessionID(id string) ObjectOption {
	return WithObjectCallOptions(WithSessionID(id))
}
func WithObjectMaxStreamLineBytes(n int) ObjectOption {
	return WithObjectCallOptions(WithMaxStreamLineBytes(n))
}

func WithOutputMode(mode OutputMode) ObjectOption {
	return func(c *objectConfig) { c.mode = mode }
}

func WithSchema(raw json.RawMessage) ObjectOption {
	return func(c *objectConfig) { c.schema = raw }
}

func WithSchemaName(name string) ObjectOption {
	return func(c *objectConfig) {
		if name != "" {
			c.schemaName = name
		}
	}
}

func WithSchemaDescription(desc string) ObjectOption {
	return func(c *objectConfig) { c.schemaDesc = desc }
}

func WithObjectToolName(name string) ObjectOption {
	return func(c *objectConfig) {
		if name != "" {
			c.toolName = name
		}
	}
}

func WithRepairJSON(enable bool) ObjectOption {
	return func(c *objectConfig) { c.repairJSON = enable }
}

func WithRepairText(fn RepairTextFunc) ObjectOption {
	return func(c *objectConfig) { c.repairText = fn }
}

func WithStrictSchema(strict bool) ObjectOption {
	return func(c *objectConfig) { c.strict = &strict }
}
