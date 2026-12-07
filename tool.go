package aisdk

import (
	"context"
	"encoding/json"
	"fmt"

	"github.com/signalridge/aisdk-go/internal/schema"
	"github.com/signalridge/aisdk-go/spec"
)

// ToolCallRepairFunc attempts to repair malformed tool call JSON arguments.
type ToolCallRepairFunc func(ctx context.Context, call spec.ToolCallPart, tools []Tool, parseErr error) (spec.ToolCallPart, error)

// Tool defines a callable function tool for GenerateText / StreamText.
type Tool struct {
	Name        string
	Description string
	InputSchema json.RawMessage
	Strict      *bool
	Execute     func(ctx context.Context, input json.RawMessage) (spec.ToolResultOutput, error)
}

// Definition converts Tool to a wire-agnostic spec.ToolDefinition.
func (t Tool) Definition() spec.ToolDefinition {
	return spec.ToolDefinition{
		Type:        "function",
		Name:        t.Name,
		Description: t.Description,
		InputSchema: t.InputSchema,
		Strict:      t.Strict,
	}
}

// NewTool constructs a strongly-typed Tool whose JSON Schema is automatically
// derived from type In and whose output Out is marshaled to JSON.
func NewTool[In, Out any](
	name, description string,
	fn func(ctx context.Context, input In) (Out, error),
) Tool {
	rawSchema, err := schema.FromType[In]()
	if err != nil {
		rawSchema = json.RawMessage(`{"type":"object"}`)
	}
	return Tool{
		Name:        name,
		Description: description,
		InputSchema: rawSchema,
		Execute: func(ctx context.Context, raw json.RawMessage) (spec.ToolResultOutput, error) {
			var in In
			if len(raw) > 0 {
				if err := json.Unmarshal(raw, &in); err != nil {
					return spec.ToolResultError(fmt.Sprintf("invalid tool arguments: %v", err)), err
				}
			}
			out, err := fn(ctx, in)
			if err != nil {
				return spec.ToolResultError(err.Error()), err
			}
			// If Out is already a string, return plain text output cleanly.
			if s, ok := any(out).(string); ok {
				return spec.ToolResultText(s), nil
			}
			b, err := json.Marshal(out)
			if err != nil {
				return spec.ToolResultError(err.Error()), err
			}
			return spec.ToolResultJSON(b), nil
		},
	}
}

// StepResult captures the outcome of a single model + tool step in a multi-step loop.
type StepResult struct {
	StepIndex        int
	Content          spec.ContentParts
	Text             string
	Reasoning        string
	ToolCalls        []spec.ToolCallPart
	ToolResults      []spec.ToolResultPart
	FinishReason     spec.FinishReason
	RawFinishReason  string
	Usage            spec.Usage
	Warnings         []spec.Warning
	Request          spec.RequestMetadata
	Response         spec.ResponseMetadata
	ProviderMetadata spec.ProviderMetadata
}

// StopCondition decides whether a multi-step agent loop should halt after a step.
type StopCondition func(steps []StepResult) bool

// IsStepCount halts the multi-step loop once at least n steps have executed.
func IsStepCount(n int) StopCondition {
	return func(steps []StepResult) bool {
		return len(steps) >= n
	}
}

// StepCountIs halts the multi-step loop once at least n steps have executed.
//
// Deprecated: use [IsStepCount] (aligned with upstream ai@7.1.1 isStepCount).
func StepCountIs(n int) StopCondition {
	return IsStepCount(n)
}

// HasToolCall halts the loop once the latest step invokes the named tool.
func HasToolCall(toolName string) StopCondition {
	return func(steps []StepResult) bool {
		if len(steps) == 0 {
			return false
		}
		last := steps[len(steps)-1]
		for _, tc := range last.ToolCalls {
			if tc.ToolName == toolName {
				return true
			}
		}
		return false
	}
}

// StepContext is passed to PrepareStepFunc before each step executes.
type StepContext struct {
	StepIndex int
	Steps     []StepResult
	Messages  []spec.Message
	Model     spec.LanguageModel
}

// StepOverride specifies optional per-step overrides returned by PrepareStepFunc.
type StepOverride struct {
	Model      spec.LanguageModel
	Messages   []spec.Message
	Tools      []Tool
	ToolChoice *spec.ToolChoice
}

// PrepareStepFunc allows mutating model, messages, or tools before each step.
type PrepareStepFunc func(ctx context.Context, sc StepContext) (*StepOverride, error)
