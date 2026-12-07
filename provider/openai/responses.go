package openai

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

type responsesModel struct {
	provider *Provider
	modelID  string
}

func (m *responsesModel) SpecVersion() string { return spec.SpecVersionV4 }
func (m *responsesModel) Provider() string    { return "openai.responses" }
func (m *responsesModel) ModelID() string     { return m.modelID }
func (m *responsesModel) Capabilities() spec.ModelCapabilities {
	return spec.ModelCapabilities{
		NativeJSONSchema: true,
		JSONObjectMode:   true,
		ToolCalling:      true,
		ForcedToolChoice: true,
		Vision:           true,
		PDF:              true,
		Reasoning:        true,
	}
}

func (m *responsesModel) buildRequest(opts spec.CallOptions, stream bool) (map[string]any, []spec.Warning, error) {
	var warnings []spec.Warning
	var instructions []string
	inputItems := make([]map[string]any, 0, len(opts.Prompt))

	for _, msg := range opts.Prompt {
		switch msg.Role {
		case spec.RoleSystem:
			for _, p := range msg.Content {
				if tp, ok := p.(spec.TextPart); ok && tp.Text != "" {
					instructions = append(instructions, tp.Text)
				}
			}

		case spec.RoleUser:
			content := make([]map[string]any, 0, len(msg.Content))
			for _, p := range msg.Content {
				switch v := p.(type) {
				case spec.TextPart:
					content = append(content, map[string]any{"type": "input_text", "text": v.Text})
				case spec.ImagePart:
					imgURL := v.URL
					if imgURL == "" && len(v.Data) > 0 {
						mt := v.MediaType
						if mt == "" {
							mt = "image/png"
						}
						imgURL = fmt.Sprintf("data:%s;base64,%s", mt, base64.StdEncoding.EncodeToString(v.Data))
					}
					item := map[string]any{"type": "input_image", "image_url": imgURL}
					if v.Detail != "" {
						item["detail"] = v.Detail
					}
					content = append(content, item)
				case spec.FilePart:
					item := map[string]any{"type": "input_file"}
					if v.Filename != "" {
						item["filename"] = v.Filename
					} else {
						item["filename"] = "document.pdf"
					}
					if len(v.Data) > 0 {
						mt := v.MediaType
						if mt == "" {
							mt = "application/pdf"
						}
						item["file_data"] = fmt.Sprintf("data:%s;base64,%s", mt, base64.StdEncoding.EncodeToString(v.Data))
					} else if v.URL != "" {
						item["file_url"] = v.URL
					}
					content = append(content, item)
				}
			}
			inputItems = append(inputItems, map[string]any{
				"role":    "user",
				"content": content,
			})

		case spec.RoleAssistant:
			var textParts []map[string]any
			for _, p := range msg.Content {
				switch v := p.(type) {
				case spec.TextPart:
					if v.Text != "" {
						textParts = append(textParts, map[string]any{"type": "output_text", "text": v.Text})
					}
				case spec.ToolCallPart:
					if len(textParts) > 0 {
						inputItems = append(inputItems, map[string]any{"role": "assistant", "content": textParts})
						textParts = nil
					}
					args := string(v.Input)
					if args == "" {
						args = "{}"
					}
					inputItems = append(inputItems, map[string]any{
						"type":      "function_call",
						"call_id":   v.ToolCallID,
						"name":      v.ToolName,
						"arguments": args,
					})
				}
			}
			if len(textParts) > 0 {
				inputItems = append(inputItems, map[string]any{"role": "assistant", "content": textParts})
			}

		case spec.RoleTool:
			for _, p := range msg.Content {
				if tr, ok := p.(spec.ToolResultPart); ok {
					inputItems = append(inputItems, map[string]any{
						"type":    "function_call_output",
						"call_id": tr.ToolCallID,
						"output":  tr.Output.String(),
					})
				}
			}
		}
	}

	body := map[string]any{
		"model": m.modelID,
		"input": inputItems,
	}
	if len(instructions) > 0 {
		body["instructions"] = strings.Join(instructions, "\n\n")
	}
	if stream {
		body["stream"] = true
	}
	if opts.MaxOutputTokens != nil {
		body["max_output_tokens"] = *opts.MaxOutputTokens
	}
	if opts.Temperature != nil {
		body["temperature"] = *opts.Temperature
	}
	if opts.TopP != nil {
		body["top_p"] = *opts.TopP
	}
	if opts.TopK != nil {
		warnings = append(warnings, spec.Warning{Type: "unsupported-setting", Setting: "topK", Message: "topK is not supported by OpenAI Responses API"})
	}

	if len(opts.Tools) > 0 {
		tools := make([]map[string]any, 0, len(opts.Tools))
		for _, td := range opts.Tools {
			tObj := map[string]any{
				"type": "function",
				"name": td.Name,
			}
			if td.Description != "" {
				tObj["description"] = td.Description
			}
			if len(td.InputSchema) > 0 {
				paramSchema := td.InputSchema
				if td.Strict != nil && *td.Strict {
					if s, sErr := schema.StrictifyOpenAI(paramSchema); sErr == nil {
						paramSchema = s
					}
					tObj["strict"] = true
				}
				tObj["parameters"] = paramSchema
			}
			tools = append(tools, tObj)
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
				"name": opts.ToolChoice.ToolName,
			}
		}
	}

	if opts.ResponseFormat != nil && opts.ResponseFormat.Type == spec.ResponseFormatJSON {
		if len(opts.ResponseFormat.Schema) > 0 {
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
			fmtObj := map[string]any{
				"type":   "json_schema",
				"name":   name,
				"schema": rawSchema,
				"strict": strict,
			}
			if opts.ResponseFormat.Description != "" {
				fmtObj["description"] = opts.ResponseFormat.Description
			}
			body["text"] = map[string]any{"format": fmtObj}
		} else {
			body["text"] = map[string]any{"format": map[string]any{"type": "json_object"}}
		}
	}

	if pOpts := opts.ProviderOptions.Namespace("openai"); pOpts != nil {
		reasoningObj := map[string]any{}
		if eff, ok := pOpts["reasoningEffort"]; ok {
			reasoningObj["effort"] = eff
		}
		if sum, ok := pOpts["reasoningSummary"]; ok {
			reasoningObj["summary"] = sum
		}
		if len(reasoningObj) > 0 {
			body["reasoning"] = reasoningObj
		}
		if prev, ok := pOpts["previousResponseId"]; ok {
			body["previous_response_id"] = prev
		}
		if store, ok := pOpts["store"]; ok {
			body["store"] = store
		}
		if ptc, ok := pOpts["parallelToolCalls"]; ok {
			body["parallel_tool_calls"] = ptc
		}
		if extra, ok := pOpts["extraBody"].(map[string]any); ok {
			maps.Copy(body, extra)
		}
	}

	return body, warnings, nil
}

func (m *responsesModel) DoGenerate(ctx context.Context, opts spec.CallOptions) (*spec.GenerateResult, error) {
	payload, warnings, err := m.buildRequest(opts, false)
	if err != nil {
		return nil, err
	}
	authHdr, err := m.provider.authHeaders(ctx)
	if err != nil {
		return nil, err
	}

	respBody, respHdr, reqRaw, err := m.provider.client.DoJSON(
		ctx, "openai.responses", m.modelID,
		http.MethodPost, m.provider.client.URL("/responses"),
		payload, authHdr, httpx.SessionHeaders(m.provider.client, m.provider.cfg.sessionHeader, m.provider.cfg.sessionID, opts), opts.Headers,
	)
	if err != nil {
		return nil, err
	}

	var wire responsesWire
	if err := json.Unmarshal(respBody, &wire); err != nil {
		return nil, fmt.Errorf("openai.responses: decode response: %w", err)
	}
	if wire.Error != nil || wire.Status == "failed" {
		return nil, httpx.ClassifyErrorBody("openai.responses", m.modelID, http.StatusOK, respHdr, respBody)
	}

	var content spec.ContentParts
	hasToolCall := false
	for _, item := range wire.Output {
		switch item.Type {
		case "reasoning":
			var sb strings.Builder
			for _, s := range item.Summary {
				sb.WriteString(s.Text)
			}
			if sb.Len() > 0 {
				content = append(content, spec.ReasoningPart{Text: sb.String()})
			}
		case "message":
			for _, c := range item.Content {
				switch c.Type {
				case "output_text":
					if c.Text != "" {
						content = append(content, spec.TextPart{Text: c.Text})
					}
					for _, ann := range c.Annotations {
						if ann.Type == "url_citation" {
							content = append(content, spec.SourcePart{
								SourceType: "url",
								URL:        ann.URL,
								Title:      ann.Title,
							})
						}
					}
				case "refusal":
					return nil, &spec.ContentFilterError{
						APIError: &spec.APIError{
							Provider: "openai.responses",
							ModelID:  m.modelID,
							Message:  c.Refusal,
							Err:      spec.ErrContentFilter,
						},
						Category: "refusal",
						Reason:   c.Refusal,
					}
				}
			}
		case "function_call":
			hasToolCall = true
			args := strings.TrimSpace(item.Arguments)
			if args == "" {
				args = "{}"
			}
			callID := item.CallID
			if callID == "" {
				callID = item.ID
			}
			content = append(content, spec.ToolCallPart{
				ToolCallID: callID,
				ToolName:   item.Name,
				Input:      json.RawMessage(args),
			})
		}
	}

	finishReason, rawFinish := mapResponsesFinish(wire.Status, wire.IncompleteDetails, hasToolCall)
	var ts time.Time
	if wire.CreatedAt > 0 {
		ts = time.Unix(wire.CreatedAt, 0).UTC()
	}

	return &spec.GenerateResult{
		Content:         content,
		FinishReason:    finishReason,
		RawFinishReason: rawFinish,
		Usage:           mapResponsesUsage(wire.Usage),
		Warnings:        warnings,
		Request:         spec.RequestMetadata{Body: reqRaw},
		Response: spec.ResponseMetadata{
			ID:        wire.ID,
			Timestamp: ts,
			ModelID:   wire.Model,
			Headers:   respHdr,
			Body:      respBody,
		},
		ProviderMetadata: spec.ProviderMetadata{
			"openai": {"responseId": wire.ID},
		},
	}, nil
}

func (m *responsesModel) DoStream(ctx context.Context, opts spec.CallOptions) (*spec.StreamResult, error) {
	payload, warnings, err := m.buildRequest(opts, true)
	if err != nil {
		return nil, err
	}
	authHdr, err := m.provider.authHeaders(ctx)
	if err != nil {
		return nil, err
	}

	resp, reqRaw, err := m.provider.client.DoStream(
		ctx, "openai.responses", m.modelID,
		http.MethodPost, m.provider.client.URL("/responses"),
		payload, authHdr, httpx.SessionHeaders(m.provider.client, m.provider.cfg.sessionHeader, m.provider.cfg.sessionID, opts), opts.Headers,
	)
	if err != nil {
		return nil, err
	}
	if err := httpx.ValidateSSEContentType("openai.responses", m.modelID, resp); err != nil {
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
		var (
			textStarted   bool
			reasonStarted bool
			hasToolCall   bool
			responseID    string
			finishReason  = spec.FinishReasonOther
			rawFinish     string
			usage         spec.Usage
			hasUsage      bool
			sawFinish     bool
		)
		type fnState struct {
			callID string
			name   string
			buf    strings.Builder
		}
		fnByItemID := make(map[string]*fnState)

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
				err = httpx.ClassifyStreamError(ctx, "openai.responses", m.modelID, resp, err)
				yield(spec.StreamPart{Type: spec.StreamPartError, Err: err}, err)
				return
			}
			data := strings.TrimSpace(ev.Data)
			if data == "" || data == "[DONE]" {
				continue
			}
			if opts.IncludeRawChunks {
				if !yield(spec.StreamPart{Type: spec.StreamPartRaw, RawValue: json.RawMessage(data)}, nil) {
					return
				}
			}

			var evt responsesStreamEvent
			if err := json.Unmarshal([]byte(data), &evt); err != nil {
				pErr := fmt.Errorf("openai.responses: decode stream event: %w", err)
				yield(spec.StreamPart{Type: spec.StreamPartError, Err: pErr}, pErr)
				return
			}
			evType := evt.Type
			if evType == "" {
				evType = ev.Event
			}

			switch evType {
			case "response.created":
				if evt.Response != nil {
					responseID = evt.Response.ID
					rm := respMeta
					rm.ID = evt.Response.ID
					rm.ModelID = evt.Response.Model
					if evt.Response.CreatedAt > 0 {
						rm.Timestamp = time.Unix(evt.Response.CreatedAt, 0).UTC()
					}
					if !yield(spec.StreamPart{Type: spec.StreamPartResponseMetadata, Response: &rm}, nil) {
						return
					}
				}

			case "response.reasoning_summary_text.delta":
				if !reasonStarted {
					reasonStarted = true
					if !yield(spec.StreamPart{Type: spec.StreamPartReasoningStart, ID: "reasoning-0"}, nil) {
						return
					}
				}
				if !yield(spec.StreamPart{Type: spec.StreamPartReasoningDelta, ID: "reasoning-0", Delta: evt.Delta}, nil) {
					return
				}

			case "response.reasoning_summary_text.done":
				if reasonStarted {
					reasonStarted = false
					if !yield(spec.StreamPart{Type: spec.StreamPartReasoningEnd, ID: "reasoning-0"}, nil) {
						return
					}
				}

			case "response.output_text.delta":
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
				if !yield(spec.StreamPart{Type: spec.StreamPartTextDelta, ID: "text-0", Delta: evt.Delta}, nil) {
					return
				}

			case "response.output_text.done":
				if textStarted {
					textStarted = false
					if !yield(spec.StreamPart{Type: spec.StreamPartTextEnd, ID: "text-0"}, nil) {
						return
					}
				}

			case "response.output_item.added":
				if evt.Item != nil && evt.Item.Type == "function_call" {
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
					hasToolCall = true
					callID := evt.Item.CallID
					if callID == "" {
						callID = evt.Item.ID
					}
					fnByItemID[evt.Item.ID] = &fnState{callID: callID, name: evt.Item.Name}
					if !yield(spec.StreamPart{
						Type:       spec.StreamPartToolInputStart,
						ID:         callID,
						ToolCallID: callID,
						ToolName:   evt.Item.Name,
					}, nil) {
						return
					}
				}

			case "response.function_call_arguments.delta":
				if st, ok := fnByItemID[evt.ItemID]; ok {
					st.buf.WriteString(evt.Delta)
					if !yield(spec.StreamPart{
						Type:       spec.StreamPartToolInputDelta,
						ID:         st.callID,
						ToolCallID: st.callID,
						ToolName:   st.name,
						Delta:      evt.Delta,
					}, nil) {
						return
					}
				}

			case "response.function_call_arguments.done":
				if st, ok := fnByItemID[evt.ItemID]; ok {
					args := strings.TrimSpace(evt.Arguments)
					if args == "" {
						args = strings.TrimSpace(st.buf.String())
					}
					if args == "" {
						args = "{}"
					}
					if !yield(spec.StreamPart{Type: spec.StreamPartToolInputEnd, ID: st.callID, ToolCallID: st.callID}, nil) {
						return
					}
					if !yield(spec.StreamPart{
						Type:       spec.StreamPartToolCall,
						ToolCallID: st.callID,
						ToolName:   st.name,
						ToolInput:  json.RawMessage(args),
					}, nil) {
						return
					}
				}

			case "response.completed", "response.incomplete":
				sawFinish = true
				if evt.Response != nil {
					responseID = evt.Response.ID
					finishReason, rawFinish = mapResponsesFinish(evt.Response.Status, evt.Response.IncompleteDetails, hasToolCall)
					if evt.Response.Usage != nil {
						usage = mapResponsesUsage(evt.Response.Usage)
						hasUsage = true
					}
				}

			case "response.failed", "error":
				errBody := []byte(data)
				if evt.Response != nil && evt.Response.Error != nil {
					if b, mErr := json.Marshal(map[string]any{"error": evt.Response.Error}); mErr == nil {
						errBody = b
					}
				}
				apiErr := httpx.ClassifyErrorBody("openai.responses", m.modelID, http.StatusOK, respMeta.Headers, errBody)
				yield(spec.StreamPart{Type: spec.StreamPartError, Err: apiErr}, apiErr)
				return
			}
		}

		if !sawFinish {
			truncErr := httpx.TruncatedStreamError("openai.responses", m.modelID, resp.StatusCode, respMeta.Headers, "SSE stream ended at EOF without response.completed or response.incomplete")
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
		var pm spec.ProviderMetadata
		if responseID != "" {
			pm = spec.ProviderMetadata{"openai": {"responseId": responseID}}
		}
		yield(spec.StreamPart{
			Type:             spec.StreamPartFinish,
			FinishReason:     finishReason,
			RawFinishReason:  rawFinish,
			Usage:            uPtr,
			ProviderMetadata: pm,
		}, nil)
	}

	return spec.NewStreamResult(seq, spec.RequestMetadata{Body: reqRaw}, respMeta, closeBody), nil
}

type responsesWire struct {
	ID                string `json:"id"`
	Model             string `json:"model"`
	CreatedAt         int64  `json:"created_at"`
	Status            string `json:"status"`
	IncompleteDetails *struct {
		Reason string `json:"reason"`
	} `json:"incomplete_details"`
	Error *struct {
		Code    string `json:"code"`
		Message string `json:"message"`
	} `json:"error"`
	Output []responsesOutputItem `json:"output"`
	Usage  *responsesUsage       `json:"usage"`
}

type responsesOutputItem struct {
	ID        string `json:"id"`
	Type      string `json:"type"`
	CallID    string `json:"call_id"`
	Name      string `json:"name"`
	Arguments string `json:"arguments"`
	Summary   []struct {
		Type string `json:"type"`
		Text string `json:"text"`
	} `json:"summary"`
	Content []struct {
		Type        string `json:"type"`
		Text        string `json:"text"`
		Refusal     string `json:"refusal"`
		Annotations []struct {
			Type  string `json:"type"`
			URL   string `json:"url"`
			Title string `json:"title"`
		} `json:"annotations"`
	} `json:"content"`
}

type responsesUsage struct {
	InputTokens        int `json:"input_tokens"`
	OutputTokens       int `json:"output_tokens"`
	TotalTokens        int `json:"total_tokens"`
	InputTokensDetails *struct {
		CachedTokens int `json:"cached_tokens"`
	} `json:"input_tokens_details"`
	OutputTokensDetails *struct {
		ReasoningTokens int `json:"reasoning_tokens"`
	} `json:"output_tokens_details"`
}

type responsesStreamEvent struct {
	Type      string               `json:"type"`
	Delta     string               `json:"delta"`
	ItemID    string               `json:"item_id"`
	Arguments string               `json:"arguments"`
	Item      *responsesOutputItem `json:"item"`
	Response  *responsesWire       `json:"response"`
	Error     *struct {
		Code    string `json:"code"`
		Message string `json:"message"`
	} `json:"error"`
}

func mapResponsesUsage(u *responsesUsage) spec.Usage {
	if u == nil {
		return spec.Usage{}
	}
	cached := 0
	if u.InputTokensDetails != nil {
		cached = u.InputTokensDetails.CachedTokens
	}
	reasoning := 0
	if u.OutputTokensDetails != nil {
		reasoning = u.OutputTokensDetails.ReasoningTokens
	}
	total := u.TotalTokens
	if total == 0 {
		total = u.InputTokens + u.OutputTokens
	}
	return spec.Usage{
		InputTokens:       u.InputTokens,
		OutputTokens:      u.OutputTokens,
		TotalTokens:       total,
		ReasoningTokens:   reasoning,
		CachedInputTokens: cached,
		CacheReadTokens:   cached,
	}
}

func mapResponsesFinish(status string, incomplete *struct {
	Reason string `json:"reason"`
}, hasToolCall bool) (spec.FinishReason, string) {
	if status == "incomplete" && incomplete != nil {
		switch incomplete.Reason {
		case "max_output_tokens":
			return spec.FinishReasonLength, incomplete.Reason
		case "content_filter":
			return spec.FinishReasonContentFilter, incomplete.Reason
		default:
			return spec.FinishReasonOther, incomplete.Reason
		}
	}
	if hasToolCall {
		return spec.FinishReasonToolCalls, status
	}
	if status == "completed" {
		return spec.FinishReasonStop, status
	}
	if status == "failed" {
		return spec.FinishReasonError, status
	}
	return spec.FinishReasonOther, status
}
