package anthropic

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strings"

	"github.com/signalridge/aisdk-go/internal/httpx"
	"github.com/signalridge/aisdk-go/internal/schema"
	"github.com/signalridge/aisdk-go/internal/sse"
	"github.com/signalridge/aisdk-go/spec"
)

type messagesModel struct {
	provider *Provider
	modelID  string
}

func (m *messagesModel) SpecVersion() string { return spec.SpecVersionV4 }
func (m *messagesModel) Provider() string    { return "anthropic" }
func (m *messagesModel) ModelID() string     { return m.modelID }
func (m *messagesModel) Capabilities() spec.ModelCapabilities {
	return spec.ModelCapabilities{
		NativeJSONSchema: !m.provider.cfg.disableNativeJSON,
		JSONObjectMode:   false,
		ToolCalling:      true,
		ForcedToolChoice: true,
		Vision:           true,
		PDF:              true,
		Reasoning:        true,
	}
}

func (m *messagesModel) buildRequest(opts spec.CallOptions, stream bool) (map[string]any, []spec.Warning, error) {
	var warnings []spec.Warning
	var systemBlocks []map[string]any
	var messages []map[string]any

	appendUserBlocks := func(blocks []map[string]any) {
		if len(blocks) == 0 {
			return
		}
		// Merge consecutive user turns (e.g., tool_result followed by user message).
		if len(messages) > 0 && messages[len(messages)-1]["role"] == "user" {
			existing := messages[len(messages)-1]["content"].([]map[string]any)
			messages[len(messages)-1]["content"] = append(existing, blocks...)
			return
		}
		messages = append(messages, map[string]any{
			"role":    "user",
			"content": blocks,
		})
	}

	for _, msg := range opts.Prompt {
		msgCache := extractCacheControl(msg.ProviderOptions)
		switch msg.Role {
		case spec.RoleSystem:
			for _, p := range msg.Content {
				if tp, ok := p.(spec.TextPart); ok && tp.Text != "" {
					blk := map[string]any{"type": "text", "text": tp.Text}
					if cc := firstCacheControl(extractCacheControl(tp.ProviderOptions), msgCache); cc != nil {
						blk["cache_control"] = cc
					}
					systemBlocks = append(systemBlocks, blk)
				}
			}

		case spec.RoleUser:
			var blocks []map[string]any
			for _, p := range msg.Content {
				switch v := p.(type) {
				case spec.TextPart:
					blk := map[string]any{"type": "text", "text": v.Text}
					if cc := firstCacheControl(extractCacheControl(v.ProviderOptions), msgCache); cc != nil {
						blk["cache_control"] = cc
					}
					blocks = append(blocks, blk)
				case spec.ImagePart:
					src := map[string]any{}
					if len(v.Data) > 0 {
						mt := v.MediaType
						if mt == "" {
							mt = "image/png"
						}
						src["type"] = "base64"
						src["media_type"] = mt
						src["data"] = base64.StdEncoding.EncodeToString(v.Data)
					} else if v.URL != "" {
						src["type"] = "url"
						src["url"] = v.URL
					}
					blk := map[string]any{"type": "image", "source": src}
					if cc := extractCacheControl(v.ProviderOptions); cc != nil {
						blk["cache_control"] = cc
					}
					blocks = append(blocks, blk)
				case spec.FilePart:
					src := map[string]any{}
					if len(v.Data) > 0 {
						mt := v.MediaType
						if mt == "" {
							mt = "application/pdf"
						}
						src["type"] = "base64"
						src["media_type"] = mt
						src["data"] = base64.StdEncoding.EncodeToString(v.Data)
					} else if v.URL != "" {
						src["type"] = "url"
						src["url"] = v.URL
					}
					blk := map[string]any{"type": "document", "source": src}
					if v.Filename != "" {
						blk["title"] = v.Filename
					}
					if cc := extractCacheControl(v.ProviderOptions); cc != nil {
						blk["cache_control"] = cc
					}
					blocks = append(blocks, blk)
				}
			}
			appendUserBlocks(blocks)

		case spec.RoleTool:
			var blocks []map[string]any
			for _, p := range msg.Content {
				if tr, ok := p.(spec.ToolResultPart); ok {
					blk := map[string]any{
						"type":        "tool_result",
						"tool_use_id": tr.ToolCallID,
						"content":     tr.Output.String(),
					}
					if tr.IsError {
						blk["is_error"] = true
					}
					if cc := extractCacheControl(tr.ProviderOptions); cc != nil {
						blk["cache_control"] = cc
					}
					blocks = append(blocks, blk)
				}
			}
			appendUserBlocks(blocks)

		case spec.RoleAssistant:
			var blocks []map[string]any
			for _, p := range msg.Content {
				switch v := p.(type) {
				case spec.ReasoningPart:
					if v.Text != "" || v.Signature != "" {
						blk := map[string]any{
							"type":     "thinking",
							"thinking": v.Text,
						}
						if v.Signature != "" {
							blk["signature"] = v.Signature
						}
						blocks = append(blocks, blk)
					}
					if v.RedactedData != "" {
						blocks = append(blocks, map[string]any{
							"type": "redacted_thinking",
							"data": v.RedactedData,
						})
					}
				case spec.TextPart:
					if v.Text != "" {
						blk := map[string]any{"type": "text", "text": v.Text}
						if cc := firstCacheControl(extractCacheControl(v.ProviderOptions), msgCache); cc != nil {
							blk["cache_control"] = cc
						}
						blocks = append(blocks, blk)
					}
				case spec.ToolCallPart:
					var inputObj any = map[string]any{}
					if len(v.Input) > 0 {
						var parsed any
						if json.Unmarshal(v.Input, &parsed) == nil {
							inputObj = parsed
						}
					}
					blocks = append(blocks, map[string]any{
						"type":  "tool_use",
						"id":    v.ToolCallID,
						"name":  v.ToolName,
						"input": inputObj,
					})
				}
			}
			if len(blocks) > 0 {
				messages = append(messages, map[string]any{
					"role":    "assistant",
					"content": blocks,
				})
			}
		}
	}

	maxTokens := DefaultMaxTokens
	if opts.MaxOutputTokens != nil {
		maxTokens = *opts.MaxOutputTokens
	}

	body := map[string]any{
		"model":      m.modelID,
		"max_tokens": maxTokens,
		"messages":   messages,
	}
	if len(systemBlocks) > 0 {
		body["system"] = systemBlocks
	}
	if stream {
		body["stream"] = true
	}
	if opts.Temperature != nil {
		body["temperature"] = *opts.Temperature
	}
	if opts.TopP != nil {
		body["top_p"] = *opts.TopP
	}
	if opts.TopK != nil {
		body["top_k"] = *opts.TopK
	}
	if len(opts.StopSequences) > 0 {
		body["stop_sequences"] = opts.StopSequences
	}
	if opts.Seed != nil {
		warnings = append(warnings, spec.Warning{Type: "unsupported-setting", Setting: "seed", Message: "seed is not supported by Anthropic Messages API"})
	}

	if len(opts.Tools) > 0 {
		tools := make([]map[string]any, 0, len(opts.Tools))
		for _, td := range opts.Tools {
			tObj := map[string]any{
				"name": td.Name,
			}
			if td.Description != "" {
				tObj["description"] = td.Description
			}
			if len(td.InputSchema) > 0 {
				tObj["input_schema"] = td.InputSchema
			} else {
				tObj["input_schema"] = json.RawMessage(`{"type":"object"}`)
			}
			tools = append(tools, tObj)
		}
		body["tools"] = tools
	}

	if opts.ToolChoice != nil {
		switch opts.ToolChoice.Type {
		case spec.ToolChoiceAuto:
			body["tool_choice"] = map[string]any{"type": "auto"}
		case spec.ToolChoiceNone:
			body["tool_choice"] = map[string]any{"type": "none"}
		case spec.ToolChoiceRequired:
			body["tool_choice"] = map[string]any{"type": "any"}
		case spec.ToolChoiceTool:
			body["tool_choice"] = map[string]any{"type": "tool", "name": opts.ToolChoice.ToolName}
		}
	}

	var outputConfig map[string]any
	if opts.ResponseFormat != nil && opts.ResponseFormat.Type == spec.ResponseFormatJSON && len(opts.ResponseFormat.Schema) > 0 {
		rawSchema := opts.ResponseFormat.Schema
		if sanitized, sErr := schema.StrictifyAnthropic(rawSchema); sErr == nil {
			rawSchema = sanitized
		}
		outputConfig = map[string]any{
			"format": map[string]any{
				"type":   "json_schema",
				"schema": rawSchema,
			},
		}
	}

	if pOpts := opts.ProviderOptions.Namespace("anthropic"); pOpts != nil {
		if th, ok := pOpts["thinking"]; ok && th != nil {
			body["thinking"] = th
			// Ensure max_tokens exceeds budget_tokens when unset explicitly.
			if opts.MaxOutputTokens == nil {
				if tPtr, ok := th.(*Thinking); ok && tPtr != nil && tPtr.BudgetTokens >= maxTokens {
					body["max_tokens"] = tPtr.BudgetTokens + 1024
				}
			}
		}
		if eff, ok := pOpts["effort"]; ok && eff != nil {
			if s, isStr := eff.(string); !isStr || s != "" {
				if outputConfig == nil {
					outputConfig = map[string]any{}
				}
				outputConfig["effort"] = eff
			}
		}
		if md, ok := pOpts["metadata"]; ok && md != nil {
			body["metadata"] = md
		}
	}
	if len(outputConfig) > 0 {
		body["output_config"] = outputConfig
	}

	return body, warnings, nil
}

func extractCacheControl(opts spec.ProviderOptions) any {
	if m := opts.Namespace("anthropic"); m != nil {
		if cc, ok := m["cacheControl"]; ok && cc != nil {
			return cc
		}
		if cc, ok := m["cache_control"]; ok && cc != nil {
			return cc
		}
	}
	return nil
}

func firstCacheControl(a, b any) any {
	if a != nil {
		return a
	}
	return b
}

func (m *messagesModel) DoGenerate(ctx context.Context, opts spec.CallOptions) (*spec.GenerateResult, error) {
	payload, warnings, err := m.buildRequest(opts, false)
	if err != nil {
		return nil, err
	}
	authHdr, err := m.provider.authHeaders(ctx)
	if err != nil {
		return nil, err
	}

	respBody, respHdr, reqRaw, err := m.provider.client.DoJSON(
		ctx, "anthropic", m.modelID,
		http.MethodPost, m.provider.client.URL("/messages"),
		payload, authHdr, httpx.SessionHeaders(m.provider.client, m.provider.cfg.sessionHeader, m.provider.cfg.sessionID, opts), opts.Headers,
	)
	if err != nil {
		return nil, err
	}

	var wire anthropicMessageResponse
	if err := json.Unmarshal(respBody, &wire); err != nil {
		return nil, fmt.Errorf("anthropic: decode response: %w", err)
	}

	var content spec.ContentParts
	for _, blk := range wire.Content {
		switch blk.Type {
		case "text":
			content = append(content, spec.TextPart{Text: blk.Text})
		case "thinking":
			content = append(content, spec.ReasoningPart{Text: blk.Thinking, Signature: blk.Signature})
		case "redacted_thinking":
			content = append(content, spec.ReasoningPart{RedactedData: blk.Data})
		case "tool_use":
			in := blk.Input
			if len(in) == 0 {
				in = json.RawMessage(`{}`)
			}
			content = append(content, spec.ToolCallPart{
				ToolCallID: blk.ID,
				ToolName:   blk.Name,
				Input:      in,
			})
		}
	}

	usage := mapAnthropicUsage(wire.Usage)
	return &spec.GenerateResult{
		Content:         content,
		FinishReason:    mapAnthropicFinish(wire.StopReason),
		RawFinishReason: wire.StopReason,
		Usage:           usage,
		Warnings:        warnings,
		Request:         spec.RequestMetadata{Body: reqRaw},
		Response: spec.ResponseMetadata{
			ID:      wire.ID,
			ModelID: wire.Model,
			Headers: respHdr,
			Body:    respBody,
		},
		ProviderMetadata: spec.ProviderMetadata{
			"anthropic": {
				"cacheCreationInputTokens": wire.Usage.CacheCreationInputTokens,
				"cacheReadInputTokens":     wire.Usage.CacheReadInputTokens,
			},
		},
	}, nil
}

func (m *messagesModel) DoStream(ctx context.Context, opts spec.CallOptions) (*spec.StreamResult, error) {
	payload, warnings, err := m.buildRequest(opts, true)
	if err != nil {
		return nil, err
	}
	authHdr, err := m.provider.authHeaders(ctx)
	if err != nil {
		return nil, err
	}

	resp, reqRaw, err := m.provider.client.DoStream(
		ctx, "anthropic", m.modelID,
		http.MethodPost, m.provider.client.URL("/messages"),
		payload, authHdr, httpx.SessionHeaders(m.provider.client, m.provider.cfg.sessionHeader, m.provider.cfg.sessionID, opts), opts.Headers,
	)
	if err != nil {
		return nil, err
	}
	if err := httpx.ValidateSSEContentType("anthropic", m.modelID, resp); err != nil {
		return nil, err
	}

	respMeta := spec.ResponseMetadata{Headers: httpx.RedactHeaders(resp.Header)}
	closeBody := func() error { return resp.Body.Close() }

	seq := func(yield func(spec.StreamPart, error) bool) {
		stopCancel := context.AfterFunc(ctx, func() { _ = resp.Body.Close() })
		defer func() {
			stopCancel()
			_ = resp.Body.Close()
		}()

		if !yield(spec.StreamPart{Type: spec.StreamPartStreamStart, Warnings: warnings}, nil) {
			return
		}

		scanner := sse.NewScannerWithLimit(resp.Body, httpx.ResolveStreamLineLimit(opts.MaxStreamLineBytes, m.provider.client.MaxStreamLineBytes()))
		type blockState struct {
			blockType    string
			id           string
			toolName     string
			inputBuf     strings.Builder
			signatureBuf strings.Builder
		}
		blocks := make(map[int]*blockState)
		var (
			usage        anthropicUsage
			finishReason = spec.FinishReasonOther
			rawFinish    string
			sawFinish    bool
		)

		for {
			if err := ctx.Err(); err != nil {
				yield(spec.StreamPart{Type: spec.StreamPartError, Err: err}, err)
				return
			}
			ev, err := scanner.Next()
			if errors.Is(err, io.EOF) {
				break
			}
			if err != nil {
				err = httpx.ClassifyStreamError(ctx, "anthropic", m.modelID, resp, err)
				yield(spec.StreamPart{Type: spec.StreamPartError, Err: err}, err)
				return
			}
			data := strings.TrimSpace(ev.Data)
			if data == "" {
				continue
			}
			if opts.IncludeRawChunks {
				if !yield(spec.StreamPart{Type: spec.StreamPartRaw, RawValue: json.RawMessage(data)}, nil) {
					return
				}
			}

			var evt anthropicStreamEvent
			if err := json.Unmarshal([]byte(data), &evt); err != nil {
				pErr := fmt.Errorf("anthropic: decode stream event: %w", err)
				yield(spec.StreamPart{Type: spec.StreamPartError, Err: pErr}, pErr)
				return
			}
			evType := evt.Type
			if evType == "" {
				evType = ev.Event
			}

			switch evType {
			case "message_start":
				if evt.Message != nil {
					usage = evt.Message.Usage
					rm := respMeta
					rm.ID = evt.Message.ID
					rm.ModelID = evt.Message.Model
					if !yield(spec.StreamPart{Type: spec.StreamPartResponseMetadata, Response: &rm}, nil) {
						return
					}
				}

			case "content_block_start":
				if evt.ContentBlock == nil {
					continue
				}
				cb := evt.ContentBlock
				switch cb.Type {
				case "text":
					id := fmt.Sprintf("text-%d", evt.Index)
					blocks[evt.Index] = &blockState{blockType: "text", id: id}
					if !yield(spec.StreamPart{Type: spec.StreamPartTextStart, ID: id}, nil) {
						return
					}
					if cb.Text != "" {
						if !yield(spec.StreamPart{Type: spec.StreamPartTextDelta, ID: id, Delta: cb.Text}, nil) {
							return
						}
					}
				case "thinking":
					id := fmt.Sprintf("reasoning-%d", evt.Index)
					st := &blockState{blockType: "thinking", id: id}
					if cb.Signature != "" {
						st.signatureBuf.WriteString(cb.Signature)
					}
					blocks[evt.Index] = st
					if !yield(spec.StreamPart{Type: spec.StreamPartReasoningStart, ID: id}, nil) {
						return
					}
					if cb.Thinking != "" {
						if !yield(spec.StreamPart{Type: spec.StreamPartReasoningDelta, ID: id, Delta: cb.Thinking}, nil) {
							return
						}
					}
				case "redacted_thinking":
					id := fmt.Sprintf("reasoning-%d", evt.Index)
					blocks[evt.Index] = &blockState{blockType: "redacted_thinking", id: id}
					if !yield(spec.StreamPart{Type: spec.StreamPartReasoningStart, ID: id}, nil) {
						return
					}
					if !yield(spec.StreamPart{Type: spec.StreamPartReasoningEnd, ID: id, RedactedData: cb.Data}, nil) {
						return
					}
				case "tool_use":
					blocks[evt.Index] = &blockState{blockType: "tool_use", id: cb.ID, toolName: cb.Name}
					if !yield(spec.StreamPart{
						Type:       spec.StreamPartToolInputStart,
						ID:         cb.ID,
						ToolCallID: cb.ID,
						ToolName:   cb.Name,
					}, nil) {
						return
					}
				}

			case "content_block_delta":
				st, ok := blocks[evt.Index]
				if !ok || evt.Delta == nil {
					continue
				}
				switch evt.Delta.Type {
				case "text_delta":
					if !yield(spec.StreamPart{Type: spec.StreamPartTextDelta, ID: st.id, Delta: evt.Delta.Text}, nil) {
						return
					}
				case "thinking_delta":
					if !yield(spec.StreamPart{Type: spec.StreamPartReasoningDelta, ID: st.id, Delta: evt.Delta.Thinking}, nil) {
						return
					}
				case "signature_delta":
					if evt.Delta.Signature != "" {
						if st.signatureBuf.Len() > 0 && st.signatureBuf.String() == evt.Delta.Signature {
							// Gateway repeated the full signature already seeded on content_block_start; avoid sig+sig.
						} else {
							st.signatureBuf.WriteString(evt.Delta.Signature)
						}
					}
					if !yield(spec.StreamPart{Type: spec.StreamPartReasoningDelta, ID: st.id, Signature: evt.Delta.Signature}, nil) {
						return
					}
				case "input_json_delta":
					st.inputBuf.WriteString(evt.Delta.PartialJSON)
					if !yield(spec.StreamPart{
						Type:       spec.StreamPartToolInputDelta,
						ID:         st.id,
						ToolCallID: st.id,
						ToolName:   st.toolName,
						Delta:      evt.Delta.PartialJSON,
					}, nil) {
						return
					}
				}

			case "content_block_stop":
				st, ok := blocks[evt.Index]
				if !ok {
					continue
				}
				switch st.blockType {
				case "text":
					if !yield(spec.StreamPart{Type: spec.StreamPartTextEnd, ID: st.id}, nil) {
						return
					}
				case "thinking":
					if !yield(spec.StreamPart{Type: spec.StreamPartReasoningEnd, ID: st.id, Signature: st.signatureBuf.String()}, nil) {
						return
					}
				case "tool_use":
					if !yield(spec.StreamPart{Type: spec.StreamPartToolInputEnd, ID: st.id, ToolCallID: st.id}, nil) {
						return
					}
					raw := strings.TrimSpace(st.inputBuf.String())
					if raw == "" {
						raw = "{}"
					}
					if !yield(spec.StreamPart{
						Type:       spec.StreamPartToolCall,
						ToolCallID: st.id,
						ToolName:   st.toolName,
						ToolInput:  json.RawMessage(raw),
					}, nil) {
						return
					}
				}
				delete(blocks, evt.Index)

			case "message_delta":
				if evt.Delta != nil && evt.Delta.StopReason != "" {
					rawFinish = evt.Delta.StopReason
					finishReason = mapAnthropicFinish(evt.Delta.StopReason)
				}
				if evt.Usage != nil {
					if evt.Usage.OutputTokens > 0 {
						usage.OutputTokens = evt.Usage.OutputTokens
					}
					if evt.Usage.InputTokens > 0 {
						usage.InputTokens = evt.Usage.InputTokens
					}
					if evt.Usage.CacheCreationInputTokens > 0 {
						usage.CacheCreationInputTokens = evt.Usage.CacheCreationInputTokens
					}
					if evt.Usage.CacheReadInputTokens > 0 {
						usage.CacheReadInputTokens = evt.Usage.CacheReadInputTokens
					}
					if evt.Usage.OutputTokensDetails != nil {
						usage.OutputTokensDetails = evt.Usage.OutputTokensDetails
					}
				}

			case "message_stop":
				sawFinish = true

			case "error":
				apiErr := httpx.ClassifyErrorBody("anthropic", m.modelID, http.StatusOK, respMeta.Headers, []byte(data))
				yield(spec.StreamPart{Type: spec.StreamPartError, Err: apiErr}, apiErr)
				return
			}
		}

		if !sawFinish {
			truncErr := httpx.TruncatedStreamError("anthropic", m.modelID, resp.StatusCode, respMeta.Headers, "SSE stream ended at EOF without message_stop")
			yield(spec.StreamPart{Type: spec.StreamPartError, Err: truncErr}, truncErr)
			return
		}
		mapped := mapAnthropicUsage(usage)
		yield(spec.StreamPart{
			Type:            spec.StreamPartFinish,
			FinishReason:    finishReason,
			RawFinishReason: rawFinish,
			Usage:           &mapped,
			ProviderMetadata: spec.ProviderMetadata{
				"anthropic": {
					"cacheCreationInputTokens": usage.CacheCreationInputTokens,
					"cacheReadInputTokens":     usage.CacheReadInputTokens,
				},
			},
		}, nil)
	}

	return spec.NewStreamResult(seq, spec.RequestMetadata{Body: reqRaw}, respMeta, closeBody), nil
}

type anthropicMessageResponse struct {
	ID         string                 `json:"id"`
	Model      string                 `json:"model"`
	StopReason string                 `json:"stop_reason"`
	Content    []anthropicContentItem `json:"content"`
	Usage      anthropicUsage         `json:"usage"`
}

type anthropicContentItem struct {
	Type      string          `json:"type"`
	Text      string          `json:"text"`
	Thinking  string          `json:"thinking"`
	Signature string          `json:"signature"`
	Data      string          `json:"data"`
	ID        string          `json:"id"`
	Name      string          `json:"name"`
	Input     json.RawMessage `json:"input"`
}

type anthropicUsage struct {
	InputTokens              int `json:"input_tokens"`
	OutputTokens             int `json:"output_tokens"`
	CacheCreationInputTokens int `json:"cache_creation_input_tokens"`
	CacheReadInputTokens     int `json:"cache_read_input_tokens"`
	OutputTokensDetails      *struct {
		ThinkingTokens int `json:"thinking_tokens"`
	} `json:"output_tokens_details"`
}

type anthropicStreamEvent struct {
	Type         string                    `json:"type"`
	Index        int                       `json:"index"`
	Message      *anthropicMessageResponse `json:"message"`
	ContentBlock *anthropicContentItem     `json:"content_block"`
	Delta        *struct {
		Type        string `json:"type"`
		Text        string `json:"text"`
		Thinking    string `json:"thinking"`
		Signature   string `json:"signature"`
		PartialJSON string `json:"partial_json"`
		StopReason  string `json:"stop_reason"`
	} `json:"delta"`
	Usage *anthropicUsage `json:"usage"`
	Error *struct {
		Type    string `json:"type"`
		Message string `json:"message"`
	} `json:"error"`
}

func mapAnthropicUsage(u anthropicUsage) spec.Usage {
	in := u.InputTokens + u.CacheCreationInputTokens + u.CacheReadInputTokens
	reasoning := 0
	if u.OutputTokensDetails != nil {
		reasoning = u.OutputTokensDetails.ThinkingTokens
	}
	return spec.Usage{
		InputTokens:         in,
		OutputTokens:        u.OutputTokens,
		TotalTokens:         in + u.OutputTokens,
		ReasoningTokens:     reasoning,
		CachedInputTokens:   u.CacheReadInputTokens,
		CacheCreationTokens: u.CacheCreationInputTokens,
		CacheReadTokens:     u.CacheReadInputTokens,
	}
}

func mapAnthropicFinish(raw string) spec.FinishReason {
	switch raw {
	case "end_turn", "stop_sequence", "pause_turn":
		return spec.FinishReasonStop
	case "max_tokens", "model_context_window_exceeded":
		return spec.FinishReasonLength
	case "tool_use":
		return spec.FinishReasonToolCalls
	case "refusal":
		return spec.FinishReasonContentFilter
	default:
		return spec.FinishReasonOther
	}
}
