package aisdk

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"strings"

	"github.com/signalridge/aisdk-go/internal/jsonrepair"
	"github.com/signalridge/aisdk-go/internal/schema"
	"github.com/signalridge/aisdk-go/internal/uuidv7"
	"github.com/signalridge/aisdk-go/spec"
)

// GenerateObjectResult holds the strongly-typed structured output and generation metadata.
type GenerateObjectResult[T any] struct {
	Object           T
	RawText          string
	ModeUsed         OutputMode
	FinishReason     spec.FinishReason
	RawFinishReason  string
	Usage            spec.Usage
	Warnings         []spec.Warning
	Request          spec.RequestMetadata
	Response         spec.ResponseMetadata
	ProviderMetadata spec.ProviderMetadata
}

// GenerateObject generates a strongly-typed JSON value of type T using the best
// strategy supported by model (NativeSchema, ToolCall, or PromptJSON + jsonrepair).
func GenerateObject[T any](ctx context.Context, model spec.LanguageModel, opts ...ObjectOption) (*GenerateObjectResult[T], error) {
	if model == nil {
		return nil, fmt.Errorf("aisdk: nil language model: %w", spec.ErrInvalidRequest)
	}
	cfg := defaultObjectConfig()
	for _, opt := range opts {
		if opt != nil {
			opt(&cfg)
		}
	}
	if cfg.call.callID == "" {
		cfg.call.callID = uuidv7.New()
	}

	rawSchema, err := resolveObjectSchema[T](cfg.schema)
	if err != nil {
		return nil, err
	}

	mode := resolveOutputMode(cfg.mode, model.Capabilities(), cfg.call.providerOptions)
	callOpts, err := prepareObjectCallOptions(cfg, model, mode, rawSchema)
	if err != nil {
		return nil, err
	}

	var extraWarnings []spec.Warning
	genRes, err := doWithRetry(ctx, cfg.call.retryPolicy, model.Provider(), model.ModelID(), func(ctx context.Context) (*spec.GenerateResult, error) {
		return model.DoGenerate(ctx, callOpts)
	})
	if err != nil && shouldFallbackToPromptJSON(cfg.mode, mode, err) {
		mode = OutputModePromptJSON
		fallbackOpts, fErr := prepareObjectCallOptions(cfg, model, mode, rawSchema)
		if fErr != nil {
			return nil, fErr
		}
		extraWarnings = append(extraWarnings, spec.Warning{
			Type:    "compatibility",
			Setting: "responseFormat",
			Message: "native json_schema rejected with HTTP 400; fell back to prompt-json",
		})
		genRes, err = doWithRetry(ctx, cfg.call.retryPolicy, model.Provider(), model.ModelID(), func(ctx context.Context) (*spec.GenerateResult, error) {
			return model.DoGenerate(ctx, fallbackOpts)
		})
	}
	if err != nil {
		return nil, err
	}

	rawText := extractObjectRawText(genRes, mode, cfg.toolName)
	if genRes.FinishReason == spec.FinishReasonLength {
		return nil, &spec.NoObjectGeneratedError{
			Message:      "output truncated by max tokens limit (finish=length)",
			RawText:      rawText,
			FinishReason: genRes.FinishReason,
			Usage:        genRes.Usage,
		}
	}
	obj, err := decodeObjectText[T](ctx, rawText, rawSchema, cfg.repairJSON, cfg.repairText)
	if err != nil {
		return nil, &spec.NoObjectGeneratedError{
			Message:      "failed to decode structured object",
			RawText:      rawText,
			FinishReason: genRes.FinishReason,
			Usage:        genRes.Usage,
			Cause:        err,
		}
	}

	warnings := append(extraWarnings, genRes.Warnings...)
	return &GenerateObjectResult[T]{
		Object:           obj,
		RawText:          rawText,
		ModeUsed:         mode,
		FinishReason:     genRes.FinishReason,
		RawFinishReason:  genRes.RawFinishReason,
		Usage:            genRes.Usage,
		Warnings:         warnings,
		Request:          genRes.Request,
		Response:         genRes.Response,
		ProviderMetadata: genRes.ProviderMetadata,
	}, nil
}

// shouldFallbackToPromptJSON reports whether an Auto-selected NativeSchema call
// received a generic HTTP 400 rejection (e.g. a model lacking json_schema support)
// and should gracefully fall back to PromptJSON + jsonrepair.
func shouldFallbackToPromptJSON(requestedMode, selectedMode OutputMode, err error) bool {
	if (requestedMode != "" && requestedMode != OutputModeAuto) || selectedMode != OutputModeNativeSchema {
		return false
	}
	if errors.Is(err, spec.ErrMissingSession) ||
		errors.Is(err, spec.ErrAuth) ||
		errors.Is(err, spec.ErrContextLength) ||
		errors.Is(err, spec.ErrContentFilter) {
		return false
	}
	var apiErr *spec.APIError
	if errors.As(err, &apiErr) && apiErr.StatusCode == http.StatusBadRequest {
		return true
	}
	return false
}

func resolveObjectSchema[T any](custom json.RawMessage) (json.RawMessage, error) {
	if len(custom) > 0 {
		if !json.Valid(custom) {
			return nil, &spec.SchemaValidationError{
				Message: "custom schema is not valid JSON",
				RawJSON: string(custom),
			}
		}
		return custom, nil
	}
	derived, err := schema.FromType[T]()
	if err != nil {
		return nil, &spec.SchemaValidationError{
			Message: "failed to derive JSON schema from Go type",
			Cause:   err,
		}
	}
	return derived, nil
}

func resolveOutputMode(requested OutputMode, caps spec.ModelCapabilities, provOpts spec.ProviderOptions) OutputMode {
	if requested != "" && requested != OutputModeAuto {
		return requested
	}
	if caps.NativeJSONSchema {
		return OutputModeNativeSchema
	}
	// Avoid forced tool_choice if Anthropic thinking is enabled (API forbids forced tool_choice with thinking).
	if caps.ForcedToolChoice && !isAnthropicThinkingEnabled(provOpts) {
		return OutputModeToolCall
	}
	return OutputModePromptJSON
}

func isAnthropicThinkingEnabled(opts spec.ProviderOptions) bool {
	m := opts.Namespace("anthropic")
	if m == nil {
		return false
	}
	v, ok := m["thinking"]
	if !ok || v == nil {
		return false
	}
	if mp, ok := v.(map[string]any); ok {
		if t, _ := mp["type"].(string); t == "disabled" {
			return false
		}
	}
	if b, err := json.Marshal(v); err == nil {
		var th struct {
			Type string `json:"type"`
		}
		if json.Unmarshal(b, &th) == nil && th.Type == "disabled" {
			return false
		}
	}
	return true
}

func prepareObjectCallOptions(
	cfg objectConfig,
	model spec.LanguageModel,
	mode OutputMode,
	rawSchema json.RawMessage,
) (spec.CallOptions, error) {
	msgs := cfg.call.buildMessages()
	if len(msgs) == 0 {
		return spec.CallOptions{}, fmt.Errorf("aisdk: prompt or messages required: %w", spec.ErrInvalidRequest)
	}
	if mode == OutputModeToolCall && len(cfg.call.tools) > 0 {
		return spec.CallOptions{}, fmt.Errorf("aisdk: cannot combine OutputModeToolCall with user tools: %w", spec.ErrInvalidRequest)
	}

	callOpts := cfg.call.toSpecCallOptions(msgs)

	switch mode {
	case OutputModeNativeSchema:
		callOpts.ResponseFormat = &spec.ResponseFormat{
			Type:        spec.ResponseFormatJSON,
			Name:        cfg.schemaName,
			Description: cfg.schemaDesc,
			Schema:      rawSchema,
			Strict:      cfg.strict,
		}
	case OutputModeToolCall:
		callOpts.Tools = []spec.ToolDefinition{
			{
				Type:        "function",
				Name:        cfg.toolName,
				Description: "Return the structured JSON output matching the required schema.",
				InputSchema: rawSchema,
				Strict:      cfg.strict,
			},
		}
		callOpts.ToolChoice = &spec.ToolChoice{
			Type:     spec.ToolChoiceTool,
			ToolName: cfg.toolName,
		}
	case OutputModePromptJSON:
		instruction := fmt.Sprintf(
			"Respond with a single valid JSON value conforming strictly to this JSON Schema. Output raw JSON only with no markdown fences or extra commentary.\nJSON Schema:\n%s",
			string(rawSchema),
		)
		callOpts.Prompt = injectSystemInstruction(callOpts.Prompt, instruction)
		if model.Capabilities().JSONObjectMode {
			callOpts.ResponseFormat = &spec.ResponseFormat{
				Type: spec.ResponseFormatJSON,
			}
		}
	default:
		return spec.CallOptions{}, fmt.Errorf("aisdk: unknown output mode %q: %w", mode, spec.ErrInvalidRequest)
	}

	return callOpts, nil
}

func injectSystemInstruction(msgs []spec.Message, instruction string) []spec.Message {
	out := make([]spec.Message, len(msgs))
	copy(out, msgs)
	if len(out) > 0 && out[0].Role == spec.RoleSystem {
		var parts spec.ContentParts
		parts = append(parts, out[0].Content...)
		parts = append(parts, spec.TextPart{Text: "\n\n" + instruction})
		out[0].Content = parts
		return out
	}
	return append([]spec.Message{spec.SystemMessage(instruction)}, out...)
}

func extractObjectRawText(res *spec.GenerateResult, mode OutputMode, toolName string) string {
	if res == nil {
		return ""
	}
	if mode == OutputModeToolCall {
		for _, tc := range res.ToolCalls() {
			if tc.ToolName == toolName || toolName == "" {
				return string(tc.Input)
			}
		}
		if calls := res.ToolCalls(); len(calls) > 0 {
			return string(calls[0].Input)
		}
	}
	return res.Text()
}

func decodeAndValidateObject[T any](candidate string, rawSchema json.RawMessage) (T, error) {
	var zero T
	b := []byte(strings.TrimSpace(candidate))
	if len(b) == 0 {
		return zero, fmt.Errorf("empty response")
	}
	if !json.Valid(b) {
		var tmp T
		return zero, json.Unmarshal(b, &tmp)
	}
	if err := schema.ValidateWithOptions(rawSchema, b, schema.ValidateOptions{AllowNullForOptional: true}); err != nil {
		return zero, err
	}
	var out T
	if err := json.Unmarshal(b, &out); err != nil {
		return zero, err
	}
	return out, nil
}

func decodeObjectText[T any](ctx context.Context, raw string, rawSchema json.RawMessage, enableRepair bool, repairHook RepairTextFunc) (T, error) {
	var zero T
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return zero, fmt.Errorf("empty response")
	}

	// Fast path: already valid JSON conforming to rawSchema.
	if out, err := decodeAndValidateObject[T](trimmed, rawSchema); err == nil {
		return out, nil
	} else if !enableRepair && repairHook == nil {
		return zero, err
	} else {
		firstErr := err
		// Syntactic repair is allowed only when it yields a schema-valid object.
		if enableRepair && !json.Valid([]byte(trimmed)) {
			if repaired, rErr := jsonrepair.Repair(trimmed); rErr == nil {
				if repairedOut, uErr := decodeAndValidateObject[T](repaired, rawSchema); uErr == nil {
					return repairedOut, nil
				} else {
					firstErr = uErr
				}
			}
		}
		if repairHook != nil {
			fixed, hErr := repairHook(ctx, trimmed, firstErr)
			if hErr != nil {
				return zero, hErr
			}
			if hookOut, uErr := decodeAndValidateObject[T](fixed, rawSchema); uErr == nil {
				return hookOut, nil
			} else if enableRepair && !json.Valid([]byte(strings.TrimSpace(fixed))) {
				if repaired, rErr := jsonrepair.Repair(fixed); rErr == nil {
					if hookOut2, uErr2 := decodeAndValidateObject[T](repaired, rawSchema); uErr2 == nil {
						return hookOut2, nil
					} else {
						return zero, uErr2
					}
				}
				return zero, uErr
			} else {
				return zero, uErr
			}
		}
		return zero, firstErr
	}
}
