package aisdk

import (
	"context"
	"encoding/json"
	"fmt"
	"sync"

	"github.com/signalridge/aisdk-go/internal/uuidv7"
	"github.com/signalridge/aisdk-go/spec"
)

// GenerateTextResult holds the final and per-step outputs of GenerateText / StreamText.
type GenerateTextResult struct {
	Text             string
	Reasoning        string
	Content          spec.ContentParts
	ToolCalls        []spec.ToolCallPart
	ToolResults      []spec.ToolResultPart
	FinishReason     spec.FinishReason
	RawFinishReason  string
	Usage            spec.Usage // Last step usage
	TotalUsage       spec.Usage // Cumulative usage across all steps
	Warnings         []spec.Warning
	Steps            []StepResult
	ResponseMessages []spec.Message
	Request          spec.RequestMetadata
	Response         spec.ResponseMetadata
	ProviderMetadata spec.ProviderMetadata
}

// GenerateText runs single- or multi-step text/tool generation against model.
func GenerateText(ctx context.Context, model spec.LanguageModel, opts ...CallOption) (*GenerateTextResult, error) {
	if model == nil {
		return nil, fmt.Errorf("aisdk: nil language model: %w", spec.ErrInvalidRequest)
	}
	cfg := defaultCallConfig()
	for _, opt := range opts {
		if opt != nil {
			opt(&cfg)
		}
	}
	if cfg.callID == "" {
		cfg.callID = uuidv7.New()
	}

	messages := cfg.buildMessages()
	if len(messages) == 0 {
		return nil, fmt.Errorf("aisdk: prompt or messages required: %w", spec.ErrInvalidRequest)
	}

	var (
		steps            []StepResult
		responseMessages []spec.Message
		totalUsage       spec.Usage
		allWarnings      []spec.Warning
		curModel         = model
		curTools         = cfg.tools
		curToolChoice    = cfg.toolChoice
	)

	stopConds, stepCeiling := cfg.effectiveStopConfig()

	for stepIdx := 0; stepIdx < stepCeiling; stepIdx++ {
		if err := ctx.Err(); err != nil {
			return nil, err
		}

		stepModel := curModel
		stepMessages := messages
		stepTools := curTools
		stepToolChoice := curToolChoice

		if cfg.prepareStep != nil {
			override, err := cfg.prepareStep(ctx, StepContext{
				StepIndex: stepIdx,
				Steps:     steps,
				Messages:  messages,
				Model:     curModel,
			})
			if err != nil {
				return nil, err
			}
			if override != nil {
				if override.Model != nil {
					stepModel = override.Model
				}
				if override.Messages != nil {
					stepMessages = override.Messages
				}
				if override.Tools != nil {
					stepTools = override.Tools
				}
				if override.ToolChoice != nil {
					stepToolChoice = override.ToolChoice
				}
			}
		}

		stepCfg := cfg
		stepCfg.tools = stepTools
		stepCfg.toolChoice = stepToolChoice
		callOpts := stepCfg.toSpecCallOptions(stepMessages)

		genRes, err := doWithRetry(ctx, cfg.retryPolicy, stepModel.Provider(), stepModel.ModelID(), func(ctx context.Context) (*spec.GenerateResult, error) {
			return stepModel.DoGenerate(ctx, callOpts)
		})
		if err != nil {
			return nil, err
		}

		toolCalls := validateAndRepairToolCalls(ctx, genRes.ToolCalls(), stepTools, cfg.repairToolCall)
		updateContentToolCalls(genRes.Content, toolCalls)
		assistantMsg := spec.Message{Role: spec.RoleAssistant, Content: genRes.Content}
		messages = append(stepMessages, assistantMsg)
		responseMessages = append(responseMessages, assistantMsg)

		step := StepResult{
			StepIndex:        stepIdx,
			Content:          genRes.Content,
			Text:             genRes.Text(),
			Reasoning:        genRes.Reasoning(),
			ToolCalls:        toolCalls,
			FinishReason:     genRes.FinishReason,
			RawFinishReason:  genRes.RawFinishReason,
			Usage:            genRes.Usage,
			Warnings:         genRes.Warnings,
			Request:          genRes.Request,
			Response:         genRes.Response,
			ProviderMetadata: genRes.ProviderMetadata,
		}

		totalUsage = totalUsage.Add(genRes.Usage)
		allWarnings = append(allWarnings, genRes.Warnings...)

		// Execute runnable client tools and resolve invalid tool calls on the current step
		// BEFORE evaluating stopWhen.
		toolResults, allClientToolsResolved, execErr := resolveStepToolCalls(ctx, toolCalls, stepTools, cfg.toolConcurrency, cfg.abortOnToolErr)
		if execErr != nil {
			return nil, execErr
		}
		if len(toolResults) > 0 {
			step.ToolResults = toolResults
			toolMsg := spec.ToolMessage(toolResults...)
			messages = append(messages, toolMsg)
			responseMessages = append(responseMessages, toolMsg)
		}

		steps = append(steps, step)
		if cfg.onStepFinish != nil {
			cfg.onStepFinish(step)
		}

		// Continue to next LLM step only if every non-provider tool call was resolved
		// and no stop condition is satisfied.
		if !allClientToolsResolved || shouldStop(stopConds, steps) {
			break
		}
	}

	last := steps[len(steps)-1]
	result := &GenerateTextResult{
		Text:             last.Text,
		Reasoning:        last.Reasoning,
		Content:          last.Content,
		ToolCalls:        last.ToolCalls,
		ToolResults:      last.ToolResults,
		FinishReason:     last.FinishReason,
		RawFinishReason:  last.RawFinishReason,
		Usage:            last.Usage,
		TotalUsage:       totalUsage,
		Warnings:         allWarnings,
		Steps:            steps,
		ResponseMessages: responseMessages,
		Request:          last.Request,
		Response:         last.Response,
		ProviderMetadata: last.ProviderMetadata,
	}
	if cfg.onFinish != nil {
		cfg.onFinish(result)
	}
	return result, nil
}

func shouldStop(conds []StopCondition, steps []StepResult) bool {
	for _, fn := range conds {
		if fn != nil && fn(steps) {
			return true
		}
	}
	return false
}

func validateAndRepairToolCalls(ctx context.Context, calls []spec.ToolCallPart, tools []Tool, repairFn ToolCallRepairFunc) []spec.ToolCallPart {
	if len(calls) == 0 {
		return nil
	}
	out := make([]spec.ToolCallPart, len(calls))
	for i, tc := range calls {
		out[i] = validateAndRepairToolCall(ctx, tc, tools, repairFn)
	}
	return out
}

func validateAndRepairToolCall(ctx context.Context, tc spec.ToolCallPart, tools []Tool, repairFn ToolCallRepairFunc) spec.ToolCallPart {
	if len(tc.Input) == 0 {
		tc.Input = json.RawMessage(`{}`)
	}
	if !json.Valid(tc.Input) {
		parseErr := fmt.Errorf("invalid tool call JSON input for %q", tc.ToolName)
		if repairFn != nil {
			if repaired, err := repairFn(ctx, tc, tools, parseErr); err == nil && len(repaired.Input) > 0 && json.Valid(repaired.Input) {
				repaired.Invalid = false
				repaired.ErrorText = ""
				return repaired
			} else if err != nil {
				parseErr = err
			}
		}
		tc.Invalid = true
		if tc.ErrorText == "" {
			tc.ErrorText = parseErr.Error()
		}
		return tc
	}
	if repairFn != nil && len(tools) > 0 && !hasToolNamed(tools, tc.ToolName) {
		noToolErr := fmt.Errorf("unknown tool %q", tc.ToolName)
		if repaired, err := repairFn(ctx, tc, tools, noToolErr); err == nil && len(repaired.Input) > 0 && json.Valid(repaired.Input) {
			repaired.Invalid = false
			repaired.ErrorText = ""
			return repaired
		}
	}
	return tc
}

func hasToolNamed(tools []Tool, name string) bool {
	for _, t := range tools {
		if t.Name == name {
			return true
		}
	}
	return false
}

func updateContentToolCalls(content spec.ContentParts, calls []spec.ToolCallPart) {
	if len(calls) == 0 {
		return
	}
	idx := 0
	for i, p := range content {
		if _, ok := p.(spec.ToolCallPart); ok && idx < len(calls) {
			content[i] = calls[idx]
			idx++
		}
	}
}

func resolveStepToolCalls(
	ctx context.Context,
	calls []spec.ToolCallPart,
	tools []Tool,
	concurrency int,
	abortOnErr bool,
) ([]spec.ToolResultPart, bool, error) {
	if len(calls) == 0 {
		return nil, false, nil
	}
	byName := make(map[string]Tool, len(tools))
	for _, t := range tools {
		byName[t.Name] = t
	}

	type slot struct {
		resolved bool
		res      spec.ToolResultPart
	}
	var (
		slots            []slot
		execIndices      []int
		execCalls        []spec.ToolCallPart
		hasPendingClient bool
	)

	for _, tc := range calls {
		if tc.ProviderExecuted {
			continue
		}
		if tc.Invalid {
			errText := tc.ErrorText
			if errText == "" {
				errText = fmt.Sprintf("invalid tool call JSON input for %q", tc.ToolName)
			}
			slots = append(slots, slot{
				resolved: true,
				res: spec.ToolResultPart{
					ToolCallID: tc.ToolCallID,
					ToolName:   tc.ToolName,
					Output:     spec.ToolResultError(errText),
					IsError:    true,
				},
			})
			continue
		}
		t, exists := byName[tc.ToolName]
		if !exists {
			errText := fmt.Sprintf("unknown tool %q", tc.ToolName)
			slots = append(slots, slot{
				resolved: true,
				res: spec.ToolResultPart{
					ToolCallID: tc.ToolCallID,
					ToolName:   tc.ToolName,
					Output:     spec.ToolResultError(errText),
					IsError:    true,
				},
			})
			continue
		}
		if t.Execute == nil {
			hasPendingClient = true
			continue
		}
		idx := len(slots)
		slots = append(slots, slot{})
		execIndices = append(execIndices, idx)
		execCalls = append(execCalls, tc)
	}

	if len(execCalls) > 0 {
		execResults, execErr := executeToolCalls(ctx, execCalls, tools, concurrency, abortOnErr)
		if execErr != nil {
			return nil, false, execErr
		}
		for i, slotIdx := range execIndices {
			slots[slotIdx].res = execResults[i]
			slots[slotIdx].resolved = true
		}
	}

	var results []spec.ToolResultPart
	for _, s := range slots {
		if s.resolved {
			results = append(results, s.res)
		}
	}
	allResolved := !hasPendingClient && len(results) > 0
	return results, allResolved, nil
}

func executeToolCalls(
	ctx context.Context,
	calls []spec.ToolCallPart,
	tools []Tool,
	concurrency int,
	abortOnErr bool,
) ([]spec.ToolResultPart, error) {
	byName := make(map[string]Tool, len(tools))
	for _, t := range tools {
		byName[t.Name] = t
	}
	if concurrency < 1 {
		concurrency = 1
	}

	results := make([]spec.ToolResultPart, len(calls))
	if len(calls) == 1 || concurrency == 1 {
		for i, tc := range calls {
			if err := ctx.Err(); err != nil {
				return nil, err
			}
			res, err := runSingleTool(ctx, byName[tc.ToolName], tc)
			if err != nil && abortOnErr {
				return nil, err
			}
			results[i] = res
		}
		return results, nil
	}

	sem := make(chan struct{}, concurrency)
	var (
		wg       sync.WaitGroup
		firstErr error
		errOnce  sync.Once
	)
	for i, tc := range calls {
		wg.Add(1)
		go func(idx int, call spec.ToolCallPart) {
			defer wg.Done()
			select {
			case sem <- struct{}{}:
				defer func() { <-sem }()
			case <-ctx.Done():
				errOnce.Do(func() { firstErr = ctx.Err() })
				return
			}
			res, err := runSingleTool(ctx, byName[call.ToolName], call)
			if err != nil {
				if ctx.Err() != nil || abortOnErr {
					errOnce.Do(func() { firstErr = err })
					return
				}
			}
			results[idx] = res
		}(i, tc)
	}
	wg.Wait()
	if firstErr != nil {
		return nil, firstErr
	}
	return results, nil
}

func runSingleTool(ctx context.Context, t Tool, tc spec.ToolCallPart) (res spec.ToolResultPart, err error) {
	defer func() {
		if r := recover(); r != nil {
			panicErr := fmt.Errorf("tool %q panicked: %v", tc.ToolName, r)
			res = spec.ToolResultPart{
				ToolCallID: tc.ToolCallID,
				ToolName:   tc.ToolName,
				Output:     spec.ToolResultError(panicErr.Error()),
				IsError:    true,
			}
			err = panicErr
		}
	}()
	input := tc.Input
	if len(input) == 0 {
		input = json.RawMessage(`{}`)
	}
	out, execErr := t.Execute(ctx, input)
	if execErr != nil {
		if ctx.Err() != nil {
			return spec.ToolResultPart{}, ctx.Err()
		}
		if out.Type == "" {
			out = spec.ToolResultError(execErr.Error())
		}
		return spec.ToolResultPart{
			ToolCallID: tc.ToolCallID,
			ToolName:   tc.ToolName,
			Output:     out,
			IsError:    true,
		}, execErr
	}
	return spec.ToolResultPart{
		ToolCallID: tc.ToolCallID,
		ToolName:   tc.ToolName,
		Output:     out,
		IsError:    false,
	}, nil
}
