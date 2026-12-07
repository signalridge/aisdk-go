package aisdk

import (
	"context"
	"encoding/json"
	"fmt"
	"iter"
	"strings"
	"sync"

	"github.com/signalridge/aisdk-go/internal/uuidv7"
	"github.com/signalridge/aisdk-go/spec"
)

// StreamTextResult provides iter.Seq2 streaming consumption plus accumulated results
// and idempotent resource cleanup.
type StreamTextResult struct {
	ctx     context.Context
	cancel  context.CancelFunc
	model   spec.LanguageModel
	cfg     callConfig
	initial []spec.Message

	mu           sync.Mutex
	activeStream *spec.StreamResult
	started      bool
	done         bool
	result       *GenerateTextResult
	err          error
}

// StreamText initiates streaming text/tool generation against model.
// Connection establishment for step 0 is retried according to RetryPolicy before returning.
func StreamText(ctx context.Context, model spec.LanguageModel, opts ...CallOption) (*StreamTextResult, error) {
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

	sctx, cancel := context.WithCancel(ctx)
	r := &StreamTextResult{
		ctx:     sctx,
		cancel:  cancel,
		model:   model,
		cfg:     cfg,
		initial: messages,
	}

	// Open step 0 eagerly so auth/rate-limit/connection errors fail synchronously
	// and can be retried cleanly before any StreamPart is yielded.
	stepModel := model
	stepMessages := messages
	stepTools := cfg.tools
	stepToolChoice := cfg.toolChoice
	if cfg.prepareStep != nil {
		override, err := cfg.prepareStep(sctx, StepContext{
			StepIndex: 0,
			Messages:  messages,
			Model:     model,
		})
		if err != nil {
			cancel()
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

	sr, err := doWithRetry(sctx, cfg.retryPolicy, stepModel.Provider(), stepModel.ModelID(), func(ctx context.Context) (*spec.StreamResult, error) {
		return stepModel.DoStream(ctx, callOpts)
	})
	if err != nil {
		cancel()
		return nil, err
	}
	r.activeStream = sr
	r.model = stepModel
	r.initial = stepMessages
	r.cfg.tools = stepTools
	r.cfg.toolChoice = stepToolChoice
	return r, nil
}

// Close cancels the stream context and closes any active underlying HTTP response body.
// Safe to call multiple times or even if Parts() was never iterated.
func (r *StreamTextResult) Close() error {
	if r == nil {
		return nil
	}
	r.cancel()
	r.mu.Lock()
	sr := r.activeStream
	r.activeStream = nil
	r.mu.Unlock()
	if sr != nil {
		return sr.Close()
	}
	return nil
}

// Parts yields all StreamPart events across all steps in order.
// Breaking out of the range loop immediately closes the active HTTP body with zero goroutine leaks.
func (r *StreamTextResult) Parts() iter.Seq2[spec.StreamPart, error] {
	return func(yield func(spec.StreamPart, error) bool) {
		r.mu.Lock()
		if r.started {
			r.mu.Unlock()
			return
		}
		r.started = true
		firstStream := r.activeStream
		r.mu.Unlock()

		defer func() {
			_ = r.Close()
		}()

		messages := append([]spec.Message(nil), r.initial...)
		var (
			steps            []StepResult
			responseMessages []spec.Message
			totalUsage       spec.Usage
			allWarnings      []spec.Warning
			curModel         = r.model
			curTools         = r.cfg.tools
			curToolChoice    = r.cfg.toolChoice
		)

		finishWithError := func(err error) {
			r.mu.Lock()
			r.err = err
			r.done = true
			r.mu.Unlock()
		}

		stopConds, stepCeiling := r.cfg.effectiveStopConfig()

		for stepIdx := 0; stepIdx < stepCeiling; stepIdx++ {
			var sr *spec.StreamResult
			stepModel := curModel
			stepTools := curTools
			stepToolChoice := curToolChoice

			if stepIdx == 0 {
				sr = firstStream
			} else {
				if err := r.ctx.Err(); err != nil {
					finishWithError(err)
					yield(spec.StreamPart{Type: spec.StreamPartError, Err: err}, err)
					return
				}
				stepMessages := messages
				if r.cfg.prepareStep != nil {
					override, err := r.cfg.prepareStep(r.ctx, StepContext{
						StepIndex: stepIdx,
						Steps:     steps,
						Messages:  messages,
						Model:     curModel,
					})
					if err != nil {
						finishWithError(err)
						yield(spec.StreamPart{Type: spec.StreamPartError, Err: err}, err)
						return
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
				stepCfg := r.cfg
				stepCfg.tools = stepTools
				stepCfg.toolChoice = stepToolChoice
				callOpts := stepCfg.toSpecCallOptions(stepMessages)

				var err error
				sr, err = doWithRetry(r.ctx, r.cfg.retryPolicy, stepModel.Provider(), stepModel.ModelID(), func(ctx context.Context) (*spec.StreamResult, error) {
					return stepModel.DoStream(ctx, callOpts)
				})
				if err != nil {
					finishWithError(err)
					yield(spec.StreamPart{Type: spec.StreamPartError, Err: err}, err)
					return
				}
				r.mu.Lock()
				r.activeStream = sr
				r.mu.Unlock()
				messages = stepMessages
			}

			if !yield(spec.StreamPart{Type: spec.StreamPartStepStart, StepIndex: stepIdx}, nil) {
				_ = sr.Close()
				return
			}

			type reasoningAccum struct {
				id           string
				buf          strings.Builder
				signature    string
				redactedData string
				provMeta     spec.ProviderMetadata
				closed       bool
			}

			var (
				textBuf           strings.Builder
				reasonBuf         strings.Builder
				reasoningBlocks   []*reasoningAccum
				openReasoningByID = make(map[string]*reasoningAccum)
				activeReasoning   *reasoningAccum
				toolCalls         []spec.ToolCallPart
				sources           []spec.SourcePart
				stepWarnings      []spec.Warning
				stepUsage         spec.Usage
				stepFinish        = spec.FinishReasonOther
				rawFinish         string
				respMeta          = sr.Response
				provMeta          spec.ProviderMetadata
				aborted           bool
			)

			findOrCreateReasoning := func(id string) *reasoningAccum {
				if id != "" {
					if blk, ok := openReasoningByID[id]; ok && !blk.closed {
						return blk
					}
					blk := &reasoningAccum{id: id}
					reasoningBlocks = append(reasoningBlocks, blk)
					openReasoningByID[id] = blk
					activeReasoning = blk
					return blk
				}
				if activeReasoning != nil && !activeReasoning.closed {
					return activeReasoning
				}
				blk := &reasoningAccum{}
				reasoningBlocks = append(reasoningBlocks, blk)
				activeReasoning = blk
				return blk
			}

			// Track partial tool-input buffers in case a provider emits only tool-input-* events without tool-call.
			type toolAccum struct {
				id   string
				name string
				buf  strings.Builder
			}
			pendingTools := make(map[string]*toolAccum)
			emittedToolIDs := make(map[string]bool)

			for part, streamErr := range sr.Stream {
				if streamErr != nil {
					_ = sr.Close()
					finishWithError(streamErr)
					yield(spec.StreamPart{Type: spec.StreamPartError, Err: streamErr}, streamErr)
					return
				}

				switch part.Type {
				case spec.StreamPartStreamStart:
					stepWarnings = append(stepWarnings, part.Warnings...)
				case spec.StreamPartResponseMetadata:
					if part.Response != nil {
						respMeta = *part.Response
					}
				case spec.StreamPartTextDelta:
					textBuf.WriteString(part.Delta)
				case spec.StreamPartReasoningStart:
					blk := &reasoningAccum{
						id:           part.ID,
						signature:    part.Signature,
						redactedData: part.RedactedData,
						provMeta:     part.ProviderMetadata,
					}
					reasoningBlocks = append(reasoningBlocks, blk)
					if part.ID != "" {
						openReasoningByID[part.ID] = blk
					}
					activeReasoning = blk
				case spec.StreamPartReasoningDelta:
					blk := findOrCreateReasoning(part.ID)
					blk.buf.WriteString(part.Delta)
					reasonBuf.WriteString(part.Delta)
					if part.Signature != "" {
						blk.signature = part.Signature
					}
					if part.RedactedData != "" {
						blk.redactedData = part.RedactedData
					}
					if part.ProviderMetadata != nil {
						blk.provMeta = part.ProviderMetadata
					}
				case spec.StreamPartReasoningEnd:
					var blk *reasoningAccum
					if part.ID != "" {
						blk = openReasoningByID[part.ID]
					}
					if blk == nil && activeReasoning != nil && !activeReasoning.closed {
						blk = activeReasoning
					}
					if blk == nil && (part.Signature != "" || part.RedactedData != "" || part.ProviderMetadata != nil) {
						blk = &reasoningAccum{id: part.ID}
						reasoningBlocks = append(reasoningBlocks, blk)
					}
					if blk != nil {
						if part.Signature != "" {
							blk.signature = part.Signature
						}
						if part.RedactedData != "" {
							blk.redactedData = part.RedactedData
						}
						if part.ProviderMetadata != nil {
							blk.provMeta = part.ProviderMetadata
						}
						blk.closed = true
						if blk.id != "" {
							delete(openReasoningByID, blk.id)
						}
						if activeReasoning == blk {
							activeReasoning = nil
						}
					}
				case spec.StreamPartToolInputStart:
					id := part.ToolCallID
					if id == "" {
						id = part.ID
					}
					pendingTools[id] = &toolAccum{id: id, name: part.ToolName}
				case spec.StreamPartToolInputDelta:
					id := part.ToolCallID
					if id == "" {
						id = part.ID
					}
					if acc, ok := pendingTools[id]; ok {
						acc.buf.WriteString(part.Delta)
					}
				case spec.StreamPartToolCall:
					emittedToolIDs[part.ToolCallID] = true
					tc := validateAndRepairToolCall(r.ctx, spec.ToolCallPart{
						ToolCallID:       part.ToolCallID,
						ToolName:         part.ToolName,
						Input:            part.ToolInput,
						ProviderExecuted: part.ProviderExecuted,
						Invalid:          part.Invalid,
						ErrorText:        part.ErrorText,
						ProviderMetadata: part.ProviderMetadata,
					}, stepTools, r.cfg.repairToolCall)
					toolCalls = append(toolCalls, tc)
					part.ToolInput = tc.Input
					part.Invalid = tc.Invalid
					part.ErrorText = tc.ErrorText
				case spec.StreamPartSource:
					if part.Source != nil {
						sources = append(sources, *part.Source)
					}
				case spec.StreamPartFinish:
					if part.FinishReason != "" {
						stepFinish = part.FinishReason
					}
					rawFinish = part.RawFinishReason
					if part.Usage != nil {
						stepUsage = *part.Usage
					}
					if part.ProviderMetadata != nil {
						provMeta = part.ProviderMetadata
					}
					// Defer final StreamPartFinish until after multi-step loop completes.
					continue
				}

				if !yield(part, nil) {
					aborted = true
					break
				}
			}

			_ = sr.Close()
			r.mu.Lock()
			if r.activeStream == sr {
				r.activeStream = nil
			}
			r.mu.Unlock()

			if aborted {
				return
			}

			// Finalize any pending tool calls that were not emitted via StreamPartToolCall.
			for id, acc := range pendingTools {
				if emittedToolIDs[id] {
					continue
				}
				raw := json.RawMessage(acc.buf.String())
				if len(raw) == 0 {
					raw = json.RawMessage(`{}`)
				}
				tc := validateAndRepairToolCall(r.ctx, spec.ToolCallPart{
					ToolCallID: acc.id,
					ToolName:   acc.name,
					Input:      raw,
				}, stepTools, r.cfg.repairToolCall)
				toolCalls = append(toolCalls, tc)
				if !yield(spec.StreamPart{
					Type:       spec.StreamPartToolCall,
					ToolCallID: tc.ToolCallID,
					ToolName:   tc.ToolName,
					ToolInput:  tc.Input,
					Invalid:    tc.Invalid,
					ErrorText:  tc.ErrorText,
				}, nil) {
					return
				}
			}

			var content spec.ContentParts
			for _, rb := range reasoningBlocks {
				if rb.buf.Len() > 0 || rb.signature != "" || rb.redactedData != "" {
					content = append(content, spec.ReasoningPart{
						Text:             rb.buf.String(),
						Signature:        rb.signature,
						RedactedData:     rb.redactedData,
						ProviderMetadata: rb.provMeta,
					})
				}
			}
			if textBuf.Len() > 0 {
				content = append(content, spec.TextPart{Text: textBuf.String()})
			}
			for _, tc := range toolCalls {
				content = append(content, tc)
			}
			for _, src := range sources {
				content = append(content, src)
			}

			assistantMsg := spec.Message{Role: spec.RoleAssistant, Content: content}
			messages = append(messages, assistantMsg)
			responseMessages = append(responseMessages, assistantMsg)

			step := StepResult{
				StepIndex:        stepIdx,
				Content:          content,
				Text:             textBuf.String(),
				Reasoning:        reasonBuf.String(),
				ToolCalls:        toolCalls,
				FinishReason:     stepFinish,
				RawFinishReason:  rawFinish,
				Usage:            stepUsage,
				Warnings:         stepWarnings,
				Request:          sr.Request,
				Response:         respMeta,
				ProviderMetadata: provMeta,
			}

			totalUsage = totalUsage.Add(stepUsage)
			allWarnings = append(allWarnings, stepWarnings...)

			toolResults, allClientToolsResolved, execErr := resolveStepToolCalls(r.ctx, toolCalls, stepTools, r.cfg.toolConcurrency, r.cfg.abortOnToolErr)
			if execErr != nil {
				finishWithError(execErr)
				yield(spec.StreamPart{Type: spec.StreamPartError, Err: execErr}, execErr)
				return
			}
			if len(toolResults) > 0 {
				step.ToolResults = toolResults
				for i := range toolResults {
					tr := toolResults[i]
					if !yield(spec.StreamPart{
						Type:       spec.StreamPartToolResult,
						ToolCallID: tr.ToolCallID,
						ToolName:   tr.ToolName,
						ToolResult: &tr,
					}, nil) {
						return
					}
				}
				toolMsg := spec.ToolMessage(toolResults...)
				messages = append(messages, toolMsg)
				responseMessages = append(responseMessages, toolMsg)
			}

			steps = append(steps, step)
			if r.cfg.onStepFinish != nil {
				r.cfg.onStepFinish(step)
			}

			uCopy := stepUsage
			if !yield(spec.StreamPart{
				Type:            spec.StreamPartStepFinish,
				StepIndex:       stepIdx,
				FinishReason:    stepFinish,
				RawFinishReason: rawFinish,
				Usage:           &uCopy,
			}, nil) {
				return
			}

			if !allClientToolsResolved || shouldStop(stopConds, steps) {
				break
			}
		}

		last := steps[len(steps)-1]
		finalRes := &GenerateTextResult{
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

		r.mu.Lock()
		r.result = finalRes
		r.done = true
		r.mu.Unlock()

		if r.cfg.onFinish != nil {
			r.cfg.onFinish(finalRes)
		}

		tuCopy := totalUsage
		yield(spec.StreamPart{
			Type:             spec.StreamPartFinish,
			FinishReason:     last.FinishReason,
			RawFinishReason:  last.RawFinishReason,
			Usage:            &tuCopy,
			ProviderMetadata: last.ProviderMetadata,
		}, nil)
	}
}

// TextStream yields only text-delta chunks from the underlying Parts() stream.
func (r *StreamTextResult) TextStream() iter.Seq2[string, error] {
	return func(yield func(string, error) bool) {
		for part, err := range r.Parts() {
			if err != nil {
				yield("", err)
				return
			}
			if part.Type == spec.StreamPartTextDelta && part.Delta != "" {
				if !yield(part.Delta, nil) {
					return
				}
			}
		}
	}
}

// Result returns the accumulated GenerateTextResult, draining the stream if not yet consumed.
func (r *StreamTextResult) Result() (*GenerateTextResult, error) {
	r.mu.Lock()
	done := r.done
	started := r.started
	res := r.result
	err := r.err
	r.mu.Unlock()

	if done {
		return res, err
	}
	if !started {
		for _, streamErr := range r.Parts() {
			if streamErr != nil {
				return nil, streamErr
			}
		}
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.err != nil {
		return nil, r.err
	}
	if r.result == nil {
		return nil, fmt.Errorf("aisdk: stream ended before completion")
	}
	return r.result, nil
}
