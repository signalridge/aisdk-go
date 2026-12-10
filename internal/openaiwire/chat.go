package openaiwire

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
	"time"

	"github.com/signalridge/aisdk-go/internal/httpx"
	"github.com/signalridge/aisdk-go/internal/schema"
	"github.com/signalridge/aisdk-go/internal/sse"
	"github.com/signalridge/aisdk-go/spec"
)

// ChatConfig configures a Chat Completions compatible LanguageModel.
type ChatConfig struct {
	ProviderName       string
	ProviderNamespace  string // Key in spec.ProviderOptions / ProviderMetadata (e.g. "openai", "openaicompat")
	ModelID            string
	Client             *httpx.Client
	Capabilities       spec.ModelCapabilities
	IncludeStreamUsage bool   // Send stream_options.include_usage=true when streaming
	MaxTokensField     string // "max_tokens" (default) or "max_completion_tokens"
	SessionHeader      string // Optional session header name (e.g. "x-opencode-session" for OpenCode Go)
	DefaultSessionID   string // Optional provider-level default session ID
	AuthHeaders        func(ctx context.Context) (map[string]string, error)
}

// ChatModel implements spec.LanguageModel against OpenAI Chat Completions (/chat/completions).
type ChatModel struct {
	cfg ChatConfig
}

// NewChatModel constructs a ChatModel.
func NewChatModel(cfg ChatConfig) *ChatModel {
	if cfg.MaxTokensField == "" {
		cfg.MaxTokensField = "max_tokens"
	}
	if cfg.ProviderNamespace == "" {
		cfg.ProviderNamespace = cfg.ProviderName
	}
	return &ChatModel{cfg: cfg}
}

func (m *ChatModel) SpecVersion() string                  { return spec.SpecVersionV4 }
func (m *ChatModel) Provider() string                     { return m.cfg.ProviderName }
func (m *ChatModel) ModelID() string                      { return m.cfg.ModelID }
func (m *ChatModel) Capabilities() spec.ModelCapabilities { return m.cfg.Capabilities }

func (m *ChatModel) authHeaders(ctx context.Context) (map[string]string, error) {
	if m.cfg.AuthHeaders == nil {
		return nil, nil
	}
	return m.cfg.AuthHeaders(ctx)
}

func (m *ChatModel) sessionHeaders(opts spec.CallOptions) map[string]string {
	return httpx.SessionHeaders(m.cfg.Client, m.cfg.SessionHeader, m.cfg.DefaultSessionID, opts)
}

func (m *ChatModel) buildRequest(opts spec.CallOptions, stream bool) (map[string]any, []spec.Warning, error) {
	var warnings []spec.Warning
	msgs, err := encodeMessages(opts.Prompt, m.cfg.ProviderName, m.cfg.ProviderNamespace, m.cfg.ModelID, m.cfg.Capabilities)
	if err != nil {
		return nil, nil, err
	}

	body := map[string]any{
		"model":    m.cfg.ModelID,
		"messages": msgs,
	}
	if stream {
		body["stream"] = true
		if m.cfg.IncludeStreamUsage {
			body["stream_options"] = map[string]any{"include_usage": true}
		}
	}
	if opts.MaxOutputTokens != nil {
		body[m.cfg.MaxTokensField] = *opts.MaxOutputTokens
	}
	if opts.Temperature != nil {
		body["temperature"] = *opts.Temperature
	}
	if opts.TopP != nil {
		body["top_p"] = *opts.TopP
	}
	if opts.TopK != nil {
		warnings = append(warnings, spec.Warning{Type: "unsupported-setting", Setting: "topK", Message: "topK is not supported by OpenAI Chat Completions"})
	}
	if opts.PresencePenalty != nil {
		body["presence_penalty"] = *opts.PresencePenalty
	}
	if opts.FrequencyPenalty != nil {
		body["frequency_penalty"] = *opts.FrequencyPenalty
	}
	if len(opts.StopSequences) > 0 {
		body["stop"] = opts.StopSequences
	}
	if opts.Seed != nil {
		body["seed"] = *opts.Seed
	}

	if len(opts.Tools) > 0 {
		tools := make([]map[string]any, 0, len(opts.Tools))
		for _, td := range opts.Tools {
			fn := map[string]any{
				"name": td.Name,
			}
			if td.Description != "" {
				fn["description"] = td.Description
			}
			if len(td.InputSchema) > 0 {
				paramSchema := td.InputSchema
				if td.Strict != nil && *td.Strict {
					if strictified, sErr := schema.StrictifyOpenAI(paramSchema); sErr == nil {
						paramSchema = strictified
					}
					fn["strict"] = true
				}
				fn["parameters"] = paramSchema
			}
			tools = append(tools, map[string]any{
				"type":     "function",
				"function": fn,
			})
		}
		body["tools"] = tools
	}

	if opts.ToolChoice != nil {
		switch opts.ToolChoice.Type {
		case spec.ToolChoiceAuto:
			body["tool_choice"] = "auto"
		case spec.ToolChoiceNone:
			body["tool_choice"] = "none"
		case spec.ToolChoiceRequired:
			body["tool_choice"] = "required"
		case spec.ToolChoiceTool:
			body["tool_choice"] = map[string]any{
				"type": "function",
				"function": map[string]any{
					"name": opts.ToolChoice.ToolName,
				},
			}
		}
	}

	if opts.ResponseFormat != nil && opts.ResponseFormat.Type == spec.ResponseFormatJSON {
		if len(opts.ResponseFormat.Schema) > 0 && m.cfg.Capabilities.NativeJSONSchema {
			strict := opts.ResponseFormat.Strict == nil || *opts.ResponseFormat.Strict
			rawSchema := opts.ResponseFormat.Schema
			if strict {
				if s, sErr := schema.StrictifyOpenAI(rawSchema); sErr == nil {
					rawSchema = s
				}
			}
			name := opts.ResponseFormat.Name
			if name == "" {
				name = "response"
			}
			js := map[string]any{
				"name":   name,
				"schema": rawSchema,
				"strict": strict,
			}
			if opts.ResponseFormat.Description != "" {
				js["description"] = opts.ResponseFormat.Description
			}
			body["response_format"] = map[string]any{
				"type":        "json_schema",
				"json_schema": js,
			}
		} else {
			body["response_format"] = map[string]any{"type": "json_object"}
		}
	}

	// Apply provider-specific options from ProviderOptions[namespace] or "openai".
	for _, ns := range []string{"openai", m.cfg.ProviderNamespace} {
		if pOpts := opts.ProviderOptions.Namespace(ns); pOpts != nil {
			for k, v := range pOpts {
				switch k {
				case "reasoningEffort", "reasoning_effort":
					body["reasoning_effort"] = v
				case "store":
					body["store"] = v
				case "user":
					body["user"] = v
				case "parallelToolCalls", "parallel_tool_calls":
					body["parallel_tool_calls"] = v
				case "enableThinking", "enable_thinking":
					body["enable_thinking"] = v
				case "extraBody":
					if extra, ok := v.(map[string]any); ok {
						maps.Copy(body, extra)
					}
				}
			}
		}
	}

	return body, warnings, nil
}

func encodeMessages(msgs []spec.Message, provider, namespace, modelID string, caps spec.ModelCapabilities) ([]map[string]any, error) {
	out := make([]map[string]any, 0, len(msgs))
	for _, msg := range msgs {
		switch msg.Role {
		case spec.RoleSystem:
			out = append(out, map[string]any{
				"role":    "system",
				"content": joinTextParts(msg.Content),
			})

		case spec.RoleUser:
			if isAllText(msg.Content) {
				out = append(out, map[string]any{
					"role":    "user",
					"content": joinTextParts(msg.Content),
				})
				continue
			}
			parts := make([]map[string]any, 0, len(msg.Content))
			for _, p := range msg.Content {
				switch v := p.(type) {
				case spec.TextPart:
					parts = append(parts, map[string]any{"type": "text", "text": v.Text})
				case spec.ImagePart:
					imgURL := v.URL
					if imgURL == "" && len(v.Data) > 0 {
						mt := v.MediaType
						if mt == "" {
							mt = "image/png"
						}
						imgURL = fmt.Sprintf("data:%s;base64,%s", mt, base64.StdEncoding.EncodeToString(v.Data))
					}
					imgObj := map[string]any{"url": imgURL}
					if v.Detail != "" {
						imgObj["detail"] = v.Detail
					}
					parts = append(parts, map[string]any{"type": "image_url", "image_url": imgObj})
				case spec.FilePart:
					if !caps.PDF && v.MediaType == "application/pdf" {
						return nil, &spec.UnsupportedFeatureError{
							Provider: provider,
							ModelID:  modelID,
							Feature:  "pdf",
							Message:  "PDF file inputs are not supported by this provider/model",
						}
					}
					fileObj := map[string]any{}
					if v.Filename != "" {
						fileObj["filename"] = v.Filename
					} else {
						fileObj["filename"] = "document.pdf"
					}
					if len(v.Data) > 0 {
						mt := v.MediaType
						if mt == "" {
							mt = "application/pdf"
						}
						fileObj["file_data"] = fmt.Sprintf("data:%s;base64,%s", mt, base64.StdEncoding.EncodeToString(v.Data))
					} else if v.URL != "" {
						fileObj["file_id"] = v.URL
					}
					parts = append(parts, map[string]any{"type": "file", "file": fileObj})
				}
			}
			out = append(out, map[string]any{
				"role":    "user",
				"content": parts,
			})

		case spec.RoleAssistant:
			m := map[string]any{"role": "assistant"}
			text := joinTextParts(msg.Content)
			var reasonBuf strings.Builder
			var toolCalls []map[string]any
			for _, p := range msg.Content {
				switch v := p.(type) {
				case spec.ReasoningPart:
					if v.Text != "" {
						reasonBuf.WriteString(v.Text)
					}
				case spec.ToolCallPart:
					args := string(v.Input)
					if args == "" {
						args = "{}"
					}
					toolCalls = append(toolCalls, map[string]any{
						"id":   v.ToolCallID,
						"type": "function",
						"function": map[string]any{
							"name":      v.ToolName,
							"arguments": args,
						},
					})
				}
			}
			// DeepSeek, Moonshot/Kimi, Qwen, and OpenCode Go require reasoning_content
			// on assistant messages in multi-step tool loops when step 1 emitted reasoning.
			if reasonBuf.Len() > 0 && namespace != "openai" {
				m["reasoning_content"] = reasonBuf.String()
			}
			if text != "" || len(toolCalls) == 0 {
				m["content"] = text
			}
			if len(toolCalls) > 0 {
				m["tool_calls"] = toolCalls
			}
			out = append(out, m)

		case spec.RoleTool:
			for _, p := range msg.Content {
				if tr, ok := p.(spec.ToolResultPart); ok {
					out = append(out, map[string]any{
						"role":         "tool",
						"tool_call_id": tr.ToolCallID,
						"content":      tr.Output.String(),
					})
				}
			}
		}
	}
	return out, nil
}

func isAllText(parts spec.ContentParts) bool {
	for _, p := range parts {
		if _, ok := p.(spec.TextPart); !ok {
			return false
		}
	}
	return true
}

func joinTextParts(parts spec.ContentParts) string {
	var sb strings.Builder
	for _, p := range parts {
		if tp, ok := p.(spec.TextPart); ok {
			sb.WriteString(tp.Text)
		}
	}
	return sb.String()
}

// DoGenerate performs a non-streaming Chat Completions request.
func (m *ChatModel) DoGenerate(ctx context.Context, opts spec.CallOptions) (*spec.GenerateResult, error) {
	payload, warnings, err := m.buildRequest(opts, false)
	if err != nil {
		return nil, err
	}
	authHdr, err := m.authHeaders(ctx)
	if err != nil {
		return nil, err
	}

	respBody, respHdr, reqRaw, err := m.cfg.Client.DoJSON(
		ctx, m.cfg.ProviderName, m.cfg.ModelID,
		http.MethodPost, m.cfg.Client.URL("/chat/completions"),
		payload, authHdr, m.sessionHeaders(opts), opts.Headers,
	)
	if err != nil {
		return nil, err
	}

	var wire chatCompletionResponse
	if err := json.Unmarshal(respBody, &wire); err != nil {
		return nil, fmt.Errorf("%s: decode response: %w", m.cfg.ProviderName, err)
	}
	if len(wire.Error) > 0 && string(wire.Error) != "null" {
		return nil, httpx.ClassifyErrorBody(m.cfg.ProviderName, m.cfg.ModelID, http.StatusOK, respHdr, respBody)
	}

	var content spec.ContentParts
	finishReason := spec.FinishReasonOther
	rawFinish := ""

	if len(wire.Choices) > 0 {
		ch := wire.Choices[0]
		rawFinish = ch.FinishReason
		finishReason = mapFinishReason(ch.FinishReason)
		if ch.Message.Refusal != "" && ch.Message.Content == "" && len(ch.Message.ToolCalls) == 0 {
			return nil, &spec.ContentFilterError{
				APIError: &spec.APIError{
					Provider: m.cfg.ProviderName,
					ModelID:  m.cfg.ModelID,
					Code:     "refusal",
					Message:  ch.Message.Refusal,
					Headers:  respHdr,
					RawBody:  string(respBody),
					Err:      spec.ErrContentFilter,
				},
				Category: "refusal",
				Reason:   ch.Message.Refusal,
			}
		}
		reasoning := ch.Message.ReasoningContent
		if reasoning == "" {
			reasoning = ch.Message.Reasoning
		}
		if reasoning == "" {
			reasoning = ch.Message.ReasoningText
		}
		if reasoning != "" {
			content = append(content, spec.ReasoningPart{Text: reasoning})
		}
		if ch.Message.Content != "" {
			content = append(content, spec.TextPart{Text: ch.Message.Content})
		}
		for _, tc := range ch.Message.ToolCalls {
			args := strings.TrimSpace(tc.Function.Arguments)
			if args == "" {
				args = "{}"
			}
			content = append(content, spec.ToolCallPart{
				ToolCallID: tc.ID,
				ToolName:   tc.Function.Name,
				Input:      json.RawMessage(args),
			})
		}
	}

	var ts time.Time
	if wire.Created > 0 {
		ts = time.Unix(wire.Created, 0).UTC()
	}

	return &spec.GenerateResult{
		Content:         content,
		FinishReason:    finishReason,
		RawFinishReason: rawFinish,
		Usage:           mapUsage(wire.Usage),
		Warnings:        warnings,
		Request:         spec.RequestMetadata{Body: reqRaw},
		Response: spec.ResponseMetadata{
			ID:        wire.ID,
			Timestamp: ts,
			ModelID:   wire.Model,
			Headers:   respHdr,
			Body:      respBody,
		},
	}, nil
}

// DoStream performs a streaming SSE Chat Completions request.
func (m *ChatModel) DoStream(ctx context.Context, opts spec.CallOptions) (*spec.StreamResult, error) {
	payload, warnings, err := m.buildRequest(opts, true)
	if err != nil {
		return nil, err
	}
	authHdr, err := m.authHeaders(ctx)
	if err != nil {
		return nil, err
	}

	resp, reqRaw, err := m.cfg.Client.DoStream(
		ctx, m.cfg.ProviderName, m.cfg.ModelID,
		http.MethodPost, m.cfg.Client.URL("/chat/completions"),
		payload, authHdr, m.sessionHeaders(opts), opts.Headers,
	)
	if err != nil {
		return nil, err
	}
	if err := httpx.ValidateSSEContentType(m.cfg.ProviderName, m.cfg.ModelID, resp); err != nil {
		return nil, err
	}

	respMeta := spec.ResponseMetadata{
		Headers: httpx.RedactHeaders(resp.Header),
	}

	closeBody := func() error {
		return resp.Body.Close()
	}

	seq := func(yield func(spec.StreamPart, error) bool) {
		stopCancel := context.AfterFunc(ctx, func() { _ = resp.Body.Close() })
		defer func() {
			stopCancel()
			_ = resp.Body.Close()
		}()

		if !yield(spec.StreamPart{Type: spec.StreamPartStreamStart, Warnings: warnings}, nil) {
			return
		}

		scanner := sse.NewScannerWithLimit(resp.Body, httpx.ResolveStreamLineLimit(opts.MaxStreamLineBytes, m.cfg.Client.MaxStreamLineBytes()))
		var (
			metaSent      bool
			textStarted   bool
			reasonStarted bool
			refusalBuf    strings.Builder
			finishReason  = spec.FinishReasonOther
			rawFinish     string
			usage         spec.Usage
			hasUsage      bool
			sawFinish     bool
		)

		type pendingTool struct {
			id      string
			name    string
			argsBuf strings.Builder
			started bool
			unsent  []string
		}
		toolsByIdx := make(map[int]*pendingTool)
		var toolOrder []int
		// emitTool emits tool-input-start (once) and any buffered argument
		// deltas for pt. It returns false when the consumer stopped.
		emitTool := func(idx int, pt *pendingTool) bool {
			if !pt.started {
				if pt.id == "" {
					pt.id = fmt.Sprintf("call_%d", idx)
				}
				pt.started = true
				if !yield(spec.StreamPart{
					Type:       spec.StreamPartToolInputStart,
					ID:         pt.id,
					ToolCallID: pt.id,
					ToolName:   pt.name,
				}, nil) {
					return false
				}
			}
			for _, d := range pt.unsent {
				if !yield(spec.StreamPart{
					Type:       spec.StreamPartToolInputDelta,
					ID:         pt.id,
					ToolCallID: pt.id,
					ToolName:   pt.name,
					Delta:      d,
				}, nil) {
					return false
				}
			}
			pt.unsent = nil
			return true
		}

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
				err = httpx.ClassifyStreamError(ctx, m.cfg.ProviderName, m.cfg.ModelID, resp, err)
				yield(spec.StreamPart{Type: spec.StreamPartError, Err: err}, err)
				return
			}
			data := strings.TrimSpace(ev.Data)
			if data == "" {
				continue
			}
			if data == "[DONE]" {
				sawFinish = true
				break
			}
			if opts.IncludeRawChunks {
				if !yield(spec.StreamPart{Type: spec.StreamPartRaw, RawValue: json.RawMessage(data)}, nil) {
					return
				}
			}

			var chunk chatStreamChunk
			if err := json.Unmarshal([]byte(data), &chunk); err != nil {
				parseErr := fmt.Errorf("%s: decode stream chunk: %w", m.cfg.ProviderName, err)
				yield(spec.StreamPart{Type: spec.StreamPartError, Err: parseErr}, parseErr)
				return
			}
			if len(chunk.Error) > 0 && string(chunk.Error) != "null" {
				apiErr := httpx.ClassifyErrorBody(m.cfg.ProviderName, m.cfg.ModelID, http.StatusOK, respMeta.Headers, []byte(data))
				yield(spec.StreamPart{Type: spec.StreamPartError, Err: apiErr}, apiErr)
				return
			}

			if !metaSent && (chunk.ID != "" || chunk.Model != "") {
				metaSent = true
				rm := respMeta
				rm.ID = chunk.ID
				rm.ModelID = chunk.Model
				if chunk.Created > 0 {
					rm.Timestamp = time.Unix(chunk.Created, 0).UTC()
				}
				if !yield(spec.StreamPart{Type: spec.StreamPartResponseMetadata, Response: &rm}, nil) {
					return
				}
			}

			if chunk.Usage != nil {
				usage = mapUsage(chunk.Usage)
				hasUsage = true
			}

			if len(chunk.Choices) > 0 {
				ch := chunk.Choices[0]
				if ch.FinishReason != "" {
					sawFinish = true
					rawFinish = ch.FinishReason
					finishReason = mapFinishReason(ch.FinishReason)
				}

				reasoning := ch.Delta.ReasoningContent
				if reasoning == "" {
					reasoning = ch.Delta.Reasoning
				}
				if reasoning == "" {
					reasoning = ch.Delta.ReasoningText
				}
				if reasoning != "" {
					if !reasonStarted {
						reasonStarted = true
						if !yield(spec.StreamPart{Type: spec.StreamPartReasoningStart, ID: "reasoning-0"}, nil) {
							return
						}
					}
					if !yield(spec.StreamPart{Type: spec.StreamPartReasoningDelta, ID: "reasoning-0", Delta: reasoning}, nil) {
						return
					}
				}

				if ch.Delta.Content != "" {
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
					if !yield(spec.StreamPart{Type: spec.StreamPartTextDelta, ID: "text-0", Delta: ch.Delta.Content}, nil) {
						return
					}
				}

				if ch.Delta.Refusal != "" {
					refusalBuf.WriteString(ch.Delta.Refusal)
				}

				for _, tc := range ch.Delta.ToolCalls {
					// Close active reasoning/text blocks before emitting tool-input events.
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
					pt, exists := toolsByIdx[tc.Index]
					if !exists {
						pt = &pendingTool{name: tc.Function.Name}
						toolsByIdx[tc.Index] = pt
						toolOrder = append(toolOrder, tc.Index)
					}
					if tc.ID != "" && pt.id == "" {
						pt.id = tc.ID
					}
					if tc.Function.Name != "" && pt.name == "" {
						pt.name = tc.Function.Name
					}
					if tc.Function.Arguments != "" {
						pt.argsBuf.WriteString(tc.Function.Arguments)
						pt.unsent = append(pt.unsent, tc.Function.Arguments)
					}
					// tool-input-start is held back until the provider ID is
					// known so every later event carries the same ID.
					if pt.id != "" && !emitTool(tc.Index, pt) {
						return
					}
				}
			}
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
		for _, idx := range toolOrder {
			pt := toolsByIdx[idx]
			if !emitTool(idx, pt) {
				return
			}
			if !yield(spec.StreamPart{Type: spec.StreamPartToolInputEnd, ID: pt.id, ToolCallID: pt.id}, nil) {
				return
			}
			args := strings.TrimSpace(pt.argsBuf.String())
			if args == "" {
				args = "{}"
			}
			if !yield(spec.StreamPart{
				Type:       spec.StreamPartToolCall,
				ToolCallID: pt.id,
				ToolName:   pt.name,
				ToolInput:  json.RawMessage(args),
			}, nil) {
				return
			}
		}

		if !sawFinish {
			truncErr := httpx.TruncatedStreamError(m.cfg.ProviderName, m.cfg.ModelID, resp.StatusCode, respMeta.Headers, "SSE stream ended at EOF without a finish_reason or [DONE] marker")
			yield(spec.StreamPart{Type: spec.StreamPartError, Err: truncErr}, truncErr)
			return
		}
		if refusalBuf.Len() > 0 && !textStarted && len(toolOrder) == 0 {
			cfErr := &spec.ContentFilterError{
				APIError: &spec.APIError{
					Provider: m.cfg.ProviderName,
					ModelID:  m.cfg.ModelID,
					Code:     "refusal",
					Message:  refusalBuf.String(),
					Headers:  respMeta.Headers,
					Err:      spec.ErrContentFilter,
				},
				Category: "refusal",
				Reason:   refusalBuf.String(),
			}
			yield(spec.StreamPart{Type: spec.StreamPartError, Err: cfErr}, cfErr)
			return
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

// Wire types for OpenAI Chat Completions.
type chatCompletionResponse struct {
	ID      string          `json:"id"`
	Model   string          `json:"model"`
	Created int64           `json:"created"`
	Error   json.RawMessage `json:"error"`
	Choices []struct {
		Index        int    `json:"index"`
		FinishReason string `json:"finish_reason"`
		Message      struct {
			Role             string `json:"role"`
			Content          string `json:"content"`
			Refusal          string `json:"refusal"`
			ReasoningContent string `json:"reasoning_content"`
			Reasoning        string `json:"reasoning"`
			ReasoningText    string `json:"reasoning_text"`
			ToolCalls        []struct {
				ID       string `json:"id"`
				Type     string `json:"type"`
				Function struct {
					Name      string `json:"name"`
					Arguments string `json:"arguments"`
				} `json:"function"`
			} `json:"tool_calls"`
		} `json:"message"`
	} `json:"choices"`
	Usage *chatUsage `json:"usage"`
}

type chatStreamChunk struct {
	ID      string          `json:"id"`
	Model   string          `json:"model"`
	Created int64           `json:"created"`
	Error   json.RawMessage `json:"error"`
	Choices []struct {
		Index        int    `json:"index"`
		FinishReason string `json:"finish_reason"`
		Delta        struct {
			Role             string `json:"role"`
			Content          string `json:"content"`
			Refusal          string `json:"refusal"`
			ReasoningContent string `json:"reasoning_content"`
			Reasoning        string `json:"reasoning"`
			ReasoningText    string `json:"reasoning_text"`
			ToolCalls        []struct {
				Index    int    `json:"index"`
				ID       string `json:"id"`
				Type     string `json:"type"`
				Function struct {
					Name      string `json:"name"`
					Arguments string `json:"arguments"`
				} `json:"function"`
			} `json:"tool_calls"`
		} `json:"delta"`
	} `json:"choices"`
	Usage *chatUsage `json:"usage"`
}

type chatUsage struct {
	PromptTokens         int `json:"prompt_tokens"`
	CompletionTokens     int `json:"completion_tokens"`
	TotalTokens          int `json:"total_tokens"`
	PromptCacheHitTokens int `json:"prompt_cache_hit_tokens"` // DeepSeek
	PromptTokensDetails  *struct {
		CachedTokens int `json:"cached_tokens"`
	} `json:"prompt_tokens_details"`
	CompletionTokensDetails *struct {
		ReasoningTokens int `json:"reasoning_tokens"`
	} `json:"completion_tokens_details"`
}

func mapUsage(u *chatUsage) spec.Usage {
	if u == nil {
		return spec.Usage{}
	}
	cached := u.PromptCacheHitTokens
	if u.PromptTokensDetails != nil && u.PromptTokensDetails.CachedTokens > 0 {
		cached = u.PromptTokensDetails.CachedTokens
	}
	reasoning := 0
	if u.CompletionTokensDetails != nil {
		reasoning = u.CompletionTokensDetails.ReasoningTokens
	}
	total := u.TotalTokens
	if total == 0 {
		total = u.PromptTokens + u.CompletionTokens
	}
	return spec.Usage{
		InputTokens:       u.PromptTokens,
		OutputTokens:      u.CompletionTokens,
		TotalTokens:       total,
		ReasoningTokens:   reasoning,
		CachedInputTokens: cached,
		CacheReadTokens:   cached,
	}
}

func mapFinishReason(raw string) spec.FinishReason {
	switch raw {
	case "stop":
		return spec.FinishReasonStop
	case "length", "max_tokens":
		return spec.FinishReasonLength
	case "tool_calls", "function_call":
		return spec.FinishReasonToolCalls
	case "content_filter":
		return spec.FinishReasonContentFilter
	default:
		return spec.FinishReasonOther
	}
}
