package ollama

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"maps"
	"net/http"
	"strings"

	"github.com/signalridge/aisdk-go/internal/httpx"
	"github.com/signalridge/aisdk-go/internal/ndjson"
	"github.com/signalridge/aisdk-go/internal/uuidv7"
	"github.com/signalridge/aisdk-go/spec"
)

type chatModel struct {
	provider *Provider
	modelID  string
}

func (m *chatModel) SpecVersion() string { return spec.SpecVersionV4 }
func (m *chatModel) Provider() string    { return "ollama" }
func (m *chatModel) ModelID() string     { return m.modelID }
func (m *chatModel) Capabilities() spec.ModelCapabilities {
	return spec.ModelCapabilities{
		NativeJSONSchema: true, // Native /api/chat "format": <json schema>
		JSONObjectMode:   true,
		ToolCalling:      true,
		ForcedToolChoice: false,
		Vision:           true,
		PDF:              false,
		Reasoning:        true,
	}
}

func (m *chatModel) buildRequest(opts spec.CallOptions, stream bool) (map[string]any, []spec.Warning, error) {
	var warnings []spec.Warning
	messages := make([]map[string]any, 0, len(opts.Prompt))

	for _, msg := range opts.Prompt {
		switch msg.Role {
		case spec.RoleSystem:
			messages = append(messages, map[string]any{
				"role":    "system",
				"content": joinText(msg.Content),
			})

		case spec.RoleUser:
			var textParts []string
			var images []string
			for _, p := range msg.Content {
				switch v := p.(type) {
				case spec.TextPart:
					textParts = append(textParts, v.Text)
				case spec.ImagePart:
					if len(v.Data) > 0 {
						images = append(images, base64.StdEncoding.EncodeToString(v.Data))
					} else if v.URL != "" {
						// Strip data URI prefix if present; Ollama expects raw base64.
						if _, b64, ok := strings.Cut(v.URL, ";base64,"); ok {
							images = append(images, b64)
						} else {
							return nil, nil, &spec.UnsupportedFeatureError{
								Provider: "ollama",
								ModelID:  m.modelID,
								Feature:  "remote-image-url",
								Message:  "Ollama /api/chat requires raw image bytes (base64), not remote URLs",
							}
						}
					}
				case spec.FilePart:
					return nil, nil, &spec.UnsupportedFeatureError{
						Provider: "ollama",
						ModelID:  m.modelID,
						Feature:  "pdf",
						Message:  "Ollama native /api/chat does not support file/PDF parts",
					}
				}
			}
			uMsg := map[string]any{
				"role":    "user",
				"content": strings.Join(textParts, ""),
			}
			if len(images) > 0 {
				uMsg["images"] = images
			}
			messages = append(messages, uMsg)

		case spec.RoleAssistant:
			aMsg := map[string]any{
				"role":    "assistant",
				"content": joinText(msg.Content),
			}
			var toolCalls []map[string]any
			for _, p := range msg.Content {
				switch v := p.(type) {
				case spec.ReasoningPart:
					if v.Text != "" {
						aMsg["thinking"] = v.Text
					}
				case spec.ToolCallPart:
					var args any = map[string]any{}
					if len(v.Input) > 0 {
						var parsed any
						if json.Unmarshal(v.Input, &parsed) == nil {
							args = parsed
						}
					}
					toolCalls = append(toolCalls, map[string]any{
						"function": map[string]any{
							"name":      v.ToolName,
							"arguments": args,
						},
					})
				}
			}
			if len(toolCalls) > 0 {
				aMsg["tool_calls"] = toolCalls
			}
			messages = append(messages, aMsg)

		case spec.RoleTool:
			for _, p := range msg.Content {
				if tr, ok := p.(spec.ToolResultPart); ok {
					tMsg := map[string]any{
						"role":    "tool",
						"content": tr.Output.String(),
					}
					if tr.ToolName != "" {
						tMsg["tool_name"] = tr.ToolName
					}
					messages = append(messages, tMsg)
				}
			}
		}
	}

	body := map[string]any{
		"model":    m.modelID,
		"messages": messages,
		"stream":   stream,
	}

	if m.provider.cfg.keepAlive != "" {
		body["keep_alive"] = m.provider.cfg.keepAlive
	}

	modelOpts := map[string]any{}
	if opts.MaxOutputTokens != nil {
		modelOpts["num_predict"] = *opts.MaxOutputTokens
	}
	if opts.Temperature != nil {
		modelOpts["temperature"] = *opts.Temperature
	}
	if opts.TopP != nil {
		modelOpts["top_p"] = *opts.TopP
	}
	if opts.TopK != nil {
		modelOpts["top_k"] = *opts.TopK
	}
	if opts.PresencePenalty != nil {
		modelOpts["presence_penalty"] = *opts.PresencePenalty
	}
	if opts.FrequencyPenalty != nil {
		modelOpts["frequency_penalty"] = *opts.FrequencyPenalty
	}
	if len(opts.StopSequences) > 0 {
		modelOpts["stop"] = opts.StopSequences
	}
	if opts.Seed != nil {
		modelOpts["seed"] = *opts.Seed
	}

	if len(opts.Tools) > 0 {
		tools := make([]map[string]any, 0, len(opts.Tools))
		for _, td := range opts.Tools {
			fn := map[string]any{"name": td.Name}
			if td.Description != "" {
				fn["description"] = td.Description
			}
			if len(td.InputSchema) > 0 {
				fn["parameters"] = td.InputSchema
			}
			tools = append(tools, map[string]any{
				"type":     "function",
				"function": fn,
			})
		}
		body["tools"] = tools
	}

	hasFormat := false
	if opts.ResponseFormat != nil && opts.ResponseFormat.Type == spec.ResponseFormatJSON {
		hasFormat = true
		if len(opts.ResponseFormat.Schema) > 0 {
			// Native Ollama JSON Schema grammar via "format": <schema object>.
			body["format"] = opts.ResponseFormat.Schema
		} else {
			body["format"] = "json"
		}
	}

	if pOpts := opts.ProviderOptions.Namespace("ollama"); pOpts != nil {
		if think, ok := pOpts["think"]; ok && think != nil {
			body["think"] = think
			if hasFormat && isThinkEnabled(think) {
				warnings = append(warnings, spec.Warning{
					Type:    "compatibility",
					Setting: "think",
					Message: "Ollama GBNF format schema may conflict with think=true",
				})
			}
		}
		if ka, ok := pOpts["keepAlive"]; ok && ka != "" {
			body["keep_alive"] = ka
		}
		if nc, ok := pOpts["numCtx"]; ok && nc != nil {
			modelOpts["num_ctx"] = nc
		}
		if extra, ok := pOpts["options"].(map[string]any); ok {
			maps.Copy(modelOpts, extra)
		}
	}

	if len(modelOpts) > 0 {
		body["options"] = modelOpts
	}

	return body, warnings, nil
}

func isThinkEnabled(v any) bool {
	switch x := v.(type) {
	case bool:
		return x
	case string:
		return x != "" && x != "false"
	default:
		return false
	}
}

func joinText(parts spec.ContentParts) string {
	var sb strings.Builder
	for _, p := range parts {
		if tp, ok := p.(spec.TextPart); ok {
			sb.WriteString(tp.Text)
		}
	}
	return sb.String()
}

func (m *chatModel) DoGenerate(ctx context.Context, opts spec.CallOptions) (*spec.GenerateResult, error) {
	payload, warnings, err := m.buildRequest(opts, false)
	if err != nil {
		return nil, err
	}
	authHdr, err := m.provider.authHeaders(ctx)
	if err != nil {
		return nil, err
	}

	respBody, respHdr, reqRaw, err := m.provider.client.DoJSON(
		ctx, "ollama", m.modelID,
		http.MethodPost, m.provider.client.URL("/api/chat"),
		payload, authHdr, opts.Headers,
	)
	if err != nil {
		return nil, err
	}

	var wire ollamaChatChunk
	if err := json.Unmarshal(respBody, &wire); err != nil {
		return nil, fmt.Errorf("ollama: decode response: %w", err)
	}
	if wire.Error != "" {
		return nil, httpx.ClassifyErrorBody("ollama", m.modelID, http.StatusOK, respHdr, respBody)
	}

	var content spec.ContentParts
	if wire.Message.Thinking != "" {
		content = append(content, spec.ReasoningPart{Text: wire.Message.Thinking})
	}
	if wire.Message.Content != "" {
		content = append(content, spec.TextPart{Text: wire.Message.Content})
	}
	hasTools := false
	for _, tc := range wire.Message.ToolCalls {
		hasTools = true
		id := tc.ID
		if id == "" {
			id = "ollama_call_" + uuidv7.New()
		}
		args := tc.Function.Arguments
		if len(args) == 0 {
			args = json.RawMessage(`{}`)
		}
		content = append(content, spec.ToolCallPart{
			ToolCallID: id,
			ToolName:   tc.Function.Name,
			Input:      args,
		})
	}

	usage := spec.Usage{
		InputTokens:  wire.PromptEvalCount,
		OutputTokens: wire.EvalCount,
		TotalTokens:  wire.PromptEvalCount + wire.EvalCount,
	}

	return &spec.GenerateResult{
		Content:         content,
		FinishReason:    mapOllamaFinish(wire.DoneReason, hasTools),
		RawFinishReason: wire.DoneReason,
		Usage:           usage,
		Warnings:        warnings,
		Request:         spec.RequestMetadata{Body: reqRaw},
		Response: spec.ResponseMetadata{
			ModelID: wire.Model,
			Headers: respHdr,
			Body:    respBody,
		},
	}, nil
}

func (m *chatModel) DoStream(ctx context.Context, opts spec.CallOptions) (*spec.StreamResult, error) {
	payload, warnings, err := m.buildRequest(opts, true)
	if err != nil {
		return nil, err
	}
	authHdr, err := m.provider.authHeaders(ctx)
	if err != nil {
		return nil, err
	}

	resp, reqRaw, err := m.provider.client.DoStream(
		ctx, "ollama", m.modelID,
		http.MethodPost, m.provider.client.URL("/api/chat"),
		payload, authHdr, opts.Headers,
	)
	if err != nil {
		return nil, err
	}
	if err := httpx.ValidateNDJSONContentType("ollama", m.modelID, resp); err != nil {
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

		scanner := ndjson.NewScannerWithLimit(resp.Body, httpx.ResolveStreamLineLimit(opts.MaxStreamLineBytes, m.provider.client.MaxStreamLineBytes()))
		var (
			metaSent      bool
			reasonStarted bool
			textStarted   bool
			hasTools      bool
			finishReason  = spec.FinishReasonOther
			rawFinish     string
			usage         spec.Usage
			hasUsage      bool
			sawDone       bool
		)

		for {
			if err := ctx.Err(); err != nil {
				yield(spec.StreamPart{Type: spec.StreamPartError, Err: err}, err)
				return
			}
			line, err := scanner.Next()
			if errors.Is(err, io.EOF) {
				break
			}
			if err != nil {
				err = httpx.ClassifyStreamError(ctx, "ollama", m.modelID, resp, err)
				yield(spec.StreamPart{Type: spec.StreamPartError, Err: err}, err)
				return
			}
			if opts.IncludeRawChunks {
				if !yield(spec.StreamPart{Type: spec.StreamPartRaw, RawValue: json.RawMessage(line)}, nil) {
					return
				}
			}

			var chunk ollamaChatChunk
			if err := json.Unmarshal(line, &chunk); err != nil {
				pErr := httpx.StreamDecodeError("ollama", m.modelID, resp, "decode ndjson chunk", line, err)
				yield(spec.StreamPart{Type: spec.StreamPartError, Err: pErr}, pErr)
				return
			}

			if chunk.Error != "" {
				apiErr := httpx.ClassifyErrorBody("ollama", m.modelID, http.StatusOK, respMeta.Headers, line)
				yield(spec.StreamPart{Type: spec.StreamPartError, Err: apiErr}, apiErr)
				return
			}

			if !metaSent && chunk.Model != "" {
				metaSent = true
				rm := respMeta
				rm.ModelID = chunk.Model
				if !yield(spec.StreamPart{Type: spec.StreamPartResponseMetadata, Response: &rm}, nil) {
					return
				}
			}

			if chunk.Message.Thinking != "" {
				if !reasonStarted {
					reasonStarted = true
					if !yield(spec.StreamPart{Type: spec.StreamPartReasoningStart, ID: "reasoning-0"}, nil) {
						return
					}
				}
				if !yield(spec.StreamPart{Type: spec.StreamPartReasoningDelta, ID: "reasoning-0", Delta: chunk.Message.Thinking}, nil) {
					return
				}
			}

			if chunk.Message.Content != "" {
				if reasonStarted {
					reasonStarted = false
					if !yield(spec.StreamPart{Type: spec.StreamPartReasoningEnd, ID: "reasoning-0"}, nil) {
						return
					}
				}
				if !textStarted {
					textStarted = true
					if !yield(spec.StreamPart{Type: spec.StreamPartTextStart, ID: "text-0"}, nil) {
						return
					}
				}
				if !yield(spec.StreamPart{Type: spec.StreamPartTextDelta, ID: "text-0", Delta: chunk.Message.Content}, nil) {
					return
				}
			}

			for _, tc := range chunk.Message.ToolCalls {
				if reasonStarted {
					reasonStarted = false
					if !yield(spec.StreamPart{Type: spec.StreamPartReasoningEnd, ID: "reasoning-0"}, nil) {
						return
					}
				}
				if textStarted {
					textStarted = false
					if !yield(spec.StreamPart{Type: spec.StreamPartTextEnd, ID: "text-0"}, nil) {
						return
					}
				}
				hasTools = true
				id := tc.ID
				if id == "" {
					id = "ollama_call_" + uuidv7.New()
				}
				args := tc.Function.Arguments
				if len(args) == 0 {
					args = json.RawMessage(`{}`)
				}
				if !yield(spec.StreamPart{
					Type:       spec.StreamPartToolCall,
					ToolCallID: id,
					ToolName:   tc.Function.Name,
					ToolInput:  args,
				}, nil) {
					return
				}
			}

			if chunk.Done {
				sawDone = true
				rawFinish = chunk.DoneReason
				finishReason = mapOllamaFinish(chunk.DoneReason, hasTools)
				usage = spec.Usage{
					InputTokens:  chunk.PromptEvalCount,
					OutputTokens: chunk.EvalCount,
					TotalTokens:  chunk.PromptEvalCount + chunk.EvalCount,
				}
				hasUsage = true
				break
			}
		}

		if !sawDone {
			truncErr := httpx.TruncatedStreamError("ollama", m.modelID, resp.StatusCode, respMeta.Headers, "NDJSON stream ended at EOF without done=true")
			yield(spec.StreamPart{Type: spec.StreamPartError, Err: truncErr}, truncErr)
			return
		}
		if reasonStarted {
			if !yield(spec.StreamPart{Type: spec.StreamPartReasoningEnd, ID: "reasoning-0"}, nil) {
				return
			}
		}
		if textStarted {
			if !yield(spec.StreamPart{Type: spec.StreamPartTextEnd, ID: "text-0"}, nil) {
				return
			}
		}
		var uPtr *spec.Usage
		if hasUsage {
			uCopy := usage
			uPtr = &uCopy
		}
		yield(spec.StreamPart{
			Type:            spec.StreamPartFinish,
			FinishReason:    finishReason,
			RawFinishReason: rawFinish,
			Usage:           uPtr,
		}, nil)
	}

	return spec.NewStreamResult(seq, spec.RequestMetadata{Body: reqRaw}, respMeta, closeBody), nil
}

type ollamaChatChunk struct {
	Model   string `json:"model"`
	Error   string `json:"error"`
	Message struct {
		Role      string `json:"role"`
		Content   string `json:"content"`
		Thinking  string `json:"thinking"`
		ToolCalls []struct {
			ID       string `json:"id"`
			Function struct {
				Name      string          `json:"name"`
				Arguments json.RawMessage `json:"arguments"`
			} `json:"function"`
		} `json:"tool_calls"`
	} `json:"message"`
	Done            bool   `json:"done"`
	DoneReason      string `json:"done_reason"`
	PromptEvalCount int    `json:"prompt_eval_count"`
	EvalCount       int    `json:"eval_count"`
}

func mapOllamaFinish(raw string, hasTools bool) spec.FinishReason {
	if hasTools && (raw == "stop" || raw == "") {
		return spec.FinishReasonToolCalls
	}
	switch raw {
	case "stop", "load", "unload":
		return spec.FinishReasonStop
	case "length":
		return spec.FinishReasonLength
	default:
		return spec.FinishReasonOther
	}
}
