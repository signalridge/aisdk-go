package gemini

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
	"github.com/signalridge/aisdk-go/internal/uuidv7"
	"github.com/signalridge/aisdk-go/spec"
)

type chatModel struct {
	provider *Provider
	modelID  string
}

func (m *chatModel) SpecVersion() string { return spec.SpecVersionV4 }
func (m *chatModel) Provider() string    { return "gemini" }
func (m *chatModel) ModelID() string     { return m.modelID }
func (m *chatModel) Capabilities() spec.ModelCapabilities {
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

func (m *chatModel) buildRequest(opts spec.CallOptions) (map[string]any, []spec.Warning, error) {
	var warnings []spec.Warning
	var systemParts []map[string]any
	var contents []map[string]any

	for _, msg := range opts.Prompt {
		switch msg.Role {
		case spec.RoleSystem:
			for _, p := range msg.Content {
				if tp, ok := p.(spec.TextPart); ok && tp.Text != "" {
					systemParts = append(systemParts, map[string]any{"text": tp.Text})
				}
			}

		case spec.RoleUser:
			var parts []map[string]any
			for _, p := range msg.Content {
				switch v := p.(type) {
				case spec.TextPart:
					parts = append(parts, map[string]any{"text": v.Text})
				case spec.ImagePart:
					if len(v.Data) > 0 {
						mt := v.MediaType
						if mt == "" {
							mt = "image/png"
						}
						parts = append(parts, map[string]any{
							"inlineData": map[string]any{
								"mimeType": mt,
								"data":     base64.StdEncoding.EncodeToString(v.Data),
							},
						})
					} else if v.URL != "" {
						mt := v.MediaType
						if mt == "" {
							mt = "image/png"
						}
						parts = append(parts, map[string]any{
							"fileData": map[string]any{
								"mimeType": mt,
								"fileUri":  v.URL,
							},
						})
					}
				case spec.FilePart:
					mt := v.MediaType
					if mt == "" {
						mt = "application/pdf"
					}
					if len(v.Data) > 0 {
						parts = append(parts, map[string]any{
							"inlineData": map[string]any{
								"mimeType": mt,
								"data":     base64.StdEncoding.EncodeToString(v.Data),
							},
						})
					} else if v.URL != "" {
						parts = append(parts, map[string]any{
							"fileData": map[string]any{
								"mimeType": mt,
								"fileUri":  v.URL,
							},
						})
					}
				}
			}
			if len(parts) > 0 {
				contents = append(contents, map[string]any{"role": "user", "parts": parts})
			}

		case spec.RoleAssistant:
			var parts []map[string]any
			for _, p := range msg.Content {
				switch v := p.(type) {
				case spec.ReasoningPart:
					if v.Text == "" && v.Signature == "" {
						continue
					}
					part := map[string]any{"thought": true, "text": v.Text}
					if v.Signature != "" {
						part["thoughtSignature"] = v.Signature
					}
					parts = append(parts, part)
				case spec.TextPart:
					if v.Text != "" {
						parts = append(parts, map[string]any{"text": v.Text})
					}
				case spec.ToolCallPart:
					var args any = map[string]any{}
					if len(v.Input) > 0 {
						var parsed any
						if json.Unmarshal(v.Input, &parsed) == nil {
							args = parsed
						}
					}
					fc := map[string]any{"name": v.ToolName, "args": args}
					if v.ToolCallID != "" {
						fc["id"] = v.ToolCallID
					}
					part := map[string]any{"functionCall": fc}
					if sig, ok := v.ProviderMetadata.Get("gemini", "thoughtSignature"); ok {
						if s, ok := sig.(string); ok && s != "" {
							part["thoughtSignature"] = s
						}
					}
					parts = append(parts, part)
				}
			}
			if len(parts) > 0 {
				contents = append(contents, map[string]any{"role": "model", "parts": parts})
			}

		case spec.RoleTool:
			var parts []map[string]any
			for _, p := range msg.Content {
				if tr, ok := p.(spec.ToolResultPart); ok {
					var respVal any
					if tr.Output.Type == "json" && len(tr.Output.JSON) > 0 {
						var obj map[string]any
						if json.Unmarshal(tr.Output.JSON, &obj) == nil && obj != nil {
							respVal = obj
						} else {
							var anyVal any
							_ = json.Unmarshal(tr.Output.JSON, &anyVal)
							respVal = map[string]any{"result": anyVal}
						}
					} else {
						respVal = map[string]any{"result": tr.Output.String()}
					}
					fr := map[string]any{"name": tr.ToolName, "response": respVal}
					if tr.ToolCallID != "" {
						fr["id"] = tr.ToolCallID
					}
					parts = append(parts, map[string]any{"functionResponse": fr})
				}
			}
			if len(parts) > 0 {
				contents = append(contents, map[string]any{"role": "user", "parts": parts})
			}
		}
	}

	body := map[string]any{"contents": contents}
	if len(systemParts) > 0 {
		body["systemInstruction"] = map[string]any{"parts": systemParts}
	}

	genCfg := map[string]any{}
	if opts.MaxOutputTokens != nil {
		genCfg["maxOutputTokens"] = *opts.MaxOutputTokens
	}
	if opts.Temperature != nil {
		genCfg["temperature"] = *opts.Temperature
	}
	if opts.TopP != nil {
		genCfg["topP"] = *opts.TopP
	}
	if opts.TopK != nil {
		genCfg["topK"] = *opts.TopK
	}
	if opts.PresencePenalty != nil {
		genCfg["presencePenalty"] = *opts.PresencePenalty
	}
	if opts.FrequencyPenalty != nil {
		genCfg["frequencyPenalty"] = *opts.FrequencyPenalty
	}
	if len(opts.StopSequences) > 0 {
		genCfg["stopSequences"] = opts.StopSequences
	}
	if opts.Seed != nil {
		genCfg["seed"] = *opts.Seed
	}

	if opts.ResponseFormat != nil && opts.ResponseFormat.Type == spec.ResponseFormatJSON {
		genCfg["responseMimeType"] = "application/json"
		if len(opts.ResponseFormat.Schema) > 0 {
			sanitized, err := schema.SanitizeGemini(opts.ResponseFormat.Schema)
			if err != nil {
				return nil, nil, fmt.Errorf("gemini: sanitize response schema: %w", err)
			}
			if m.provider.cfg.useLegacyResponseSchema {
				genCfg["responseSchema"] = sanitized
			} else {
				genCfg["responseJsonSchema"] = sanitized
			}
		}
	}

	if len(opts.Tools) > 0 {
		decls := make([]map[string]any, 0, len(opts.Tools))
		for _, td := range opts.Tools {
			d := map[string]any{"name": td.Name}
			if td.Description != "" {
				d["description"] = td.Description
			}
			if len(td.InputSchema) > 0 {
				sanitized, err := schema.SanitizeGemini(td.InputSchema)
				if err == nil {
					d["parameters"] = sanitized
				} else {
					d["parameters"] = td.InputSchema
				}
			}
			decls = append(decls, d)
		}
		body["tools"] = []map[string]any{{"functionDeclarations": decls}}
	}

	if opts.ToolChoice != nil {
		fcc := map[string]any{}
		switch opts.ToolChoice.Type {
		case spec.ToolChoiceAuto:
			fcc["mode"] = "AUTO"
		case spec.ToolChoiceNone:
			fcc["mode"] = "NONE"
		case spec.ToolChoiceRequired:
			fcc["mode"] = "ANY"
		case spec.ToolChoiceTool:
			fcc["mode"] = "ANY"
			fcc["allowedFunctionNames"] = []string{opts.ToolChoice.ToolName}
		}
		body["toolConfig"] = map[string]any{"functionCallingConfig": fcc}
	}

	if pOpts := opts.ProviderOptions.Namespace("gemini"); pOpts != nil {
		if tc, ok := pOpts["thinkingConfig"]; ok && tc != nil {
			genCfg["thinkingConfig"] = tc
		}
		if ss, ok := pOpts["safetySettings"]; ok && ss != nil {
			body["safetySettings"] = ss
		}
		if cc, ok := pOpts["cachedContent"]; ok && cc != "" {
			body["cachedContent"] = cc
		}
	}

	if len(genCfg) > 0 {
		body["generationConfig"] = genCfg
	}
	return body, warnings, nil
}

func (m *chatModel) DoGenerate(ctx context.Context, opts spec.CallOptions) (*spec.GenerateResult, error) {
	payload, warnings, err := m.buildRequest(opts)
	if err != nil {
		return nil, err
	}
	authHdr, err := m.provider.authHeaders(ctx)
	if err != nil {
		return nil, err
	}

	endpoint := m.provider.client.URL("/" + modelPath(m.modelID) + ":generateContent")
	respBody, respHdr, reqRaw, err := m.provider.client.DoJSON(
		ctx, "gemini", m.modelID,
		http.MethodPost, endpoint,
		payload, authHdr, httpx.SessionHeaders(m.provider.client, m.provider.cfg.sessionHeader, m.provider.cfg.sessionID, opts), opts.Headers,
	)
	if err != nil {
		return nil, err
	}

	var wire geminiResponse
	if err := json.Unmarshal(respBody, &wire); err != nil {
		return nil, fmt.Errorf("gemini: decode response: %w", err)
	}

	if wire.PromptFeedback != nil && wire.PromptFeedback.BlockReason != "" {
		return nil, &spec.ContentFilterError{
			APIError: &spec.APIError{
				Provider: "gemini",
				ModelID:  m.modelID,
				Code:     wire.PromptFeedback.BlockReason,
				Message:  fmt.Sprintf("prompt blocked by Gemini safety filter (%s)", wire.PromptFeedback.BlockReason),
				Headers:  respHdr,
				RawBody:  string(respBody),
				Err:      spec.ErrContentFilter,
			},
			Category: wire.PromptFeedback.BlockReason,
			Reason:   wire.PromptFeedback.BlockReason,
		}
	}

	var content spec.ContentParts
	finishReason := spec.FinishReasonOther
	rawFinish := ""
	hasToolCall := false

	if len(wire.Candidates) > 0 {
		cand := wire.Candidates[0]
		rawFinish = cand.FinishReason
		if cand.Content != nil {
			for _, p := range cand.Content.Parts {
				if p.Thought {
					content = append(content, spec.ReasoningPart{Text: p.Text, Signature: p.ThoughtSignature})
				} else if p.Text != "" {
					content = append(content, spec.TextPart{Text: p.Text})
				}
				if p.FunctionCall != nil {
					hasToolCall = true
					id := p.FunctionCall.ID
					if id == "" {
						id = "call_" + uuidv7.New()
					}
					args := p.FunctionCall.Args
					if len(args) == 0 {
						args = json.RawMessage(`{}`)
					}
					var pm spec.ProviderMetadata
					if p.ThoughtSignature != "" {
						pm = spec.ProviderMetadata{"gemini": {"thoughtSignature": p.ThoughtSignature}}
					}
					content = append(content, spec.ToolCallPart{
						ToolCallID:       id,
						ToolName:         p.FunctionCall.Name,
						Input:            args,
						ProviderMetadata: pm,
					})
				}
			}
		}
		if cand.GroundingMetadata != nil {
			for i, ch := range cand.GroundingMetadata.GroundingChunks {
				if ch.Web != nil && ch.Web.URI != "" {
					content = append(content, spec.SourcePart{
						SourceType: "url",
						ID:         fmt.Sprintf("source-%d", i),
						URL:        ch.Web.URI,
						Title:      ch.Web.Title,
					})
				}
			}
		}

		finishReason = mapGeminiFinish(cand.FinishReason, hasToolCall)
		if finishReason == spec.FinishReasonContentFilter && len(content) == 0 {
			return nil, &spec.ContentFilterError{
				APIError: &spec.APIError{
					Provider: "gemini",
					ModelID:  m.modelID,
					Code:     cand.FinishReason,
					Message:  fmt.Sprintf("response blocked by Gemini safety filter (%s)", cand.FinishReason),
					Headers:  respHdr,
					RawBody:  string(respBody),
					Err:      spec.ErrContentFilter,
				},
				Category: cand.FinishReason,
				Reason:   cand.FinishReason,
			}
		}
	}

	return &spec.GenerateResult{
		Content:         content,
		FinishReason:    finishReason,
		RawFinishReason: rawFinish,
		Usage:           mapGeminiUsage(wire.UsageMetadata),
		Warnings:        warnings,
		Request:         spec.RequestMetadata{Body: reqRaw},
		Response: spec.ResponseMetadata{
			ID:      wire.ResponseID,
			ModelID: wire.ModelVersion,
			Headers: respHdr,
			Body:    respBody,
		},
	}, nil
}

func (m *chatModel) DoStream(ctx context.Context, opts spec.CallOptions) (*spec.StreamResult, error) {
	payload, warnings, err := m.buildRequest(opts)
	if err != nil {
		return nil, err
	}
	authHdr, err := m.provider.authHeaders(ctx)
	if err != nil {
		return nil, err
	}

	endpoint := m.provider.client.URL("/" + modelPath(m.modelID) + ":streamGenerateContent?alt=sse")
	resp, reqRaw, err := m.provider.client.DoStream(
		ctx, "gemini", m.modelID,
		http.MethodPost, endpoint,
		payload, authHdr, httpx.SessionHeaders(m.provider.client, m.provider.cfg.sessionHeader, m.provider.cfg.sessionID, opts), opts.Headers,
	)
	if err != nil {
		return nil, err
	}
	if err := httpx.ValidateSSEContentType("gemini", m.modelID, resp); err != nil {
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
			metaSent      bool
			reasonStarted bool
			textStarted   bool
			hasToolCall   bool
			emittedAny    bool
			finishReason  = spec.FinishReasonOther
			rawFinish     string
			usage         spec.Usage
			hasUsage      bool
			sawFinish     bool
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
				err = httpx.ClassifyStreamError(ctx, "gemini", m.modelID, resp, err)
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

			var chunk geminiResponse
			if err := json.Unmarshal([]byte(data), &chunk); err != nil {
				pErr := fmt.Errorf("gemini: decode stream chunk: %w", err)
				yield(spec.StreamPart{Type: spec.StreamPartError, Err: pErr}, pErr)
				return
			}

			if chunk.PromptFeedback != nil && chunk.PromptFeedback.BlockReason != "" {
				cfErr := &spec.ContentFilterError{
					APIError: &spec.APIError{
						Provider: "gemini",
						ModelID:  m.modelID,
						Code:     chunk.PromptFeedback.BlockReason,
						Message:  fmt.Sprintf("prompt blocked by Gemini safety filter (%s)", chunk.PromptFeedback.BlockReason),
						Err:      spec.ErrContentFilter,
					},
					Category: chunk.PromptFeedback.BlockReason,
					Reason:   chunk.PromptFeedback.BlockReason,
				}
				yield(spec.StreamPart{Type: spec.StreamPartError, Err: cfErr}, cfErr)
				return
			}

			if !metaSent && (chunk.ResponseID != "" || chunk.ModelVersion != "") {
				metaSent = true
				rm := respMeta
				rm.ID = chunk.ResponseID
				rm.ModelID = chunk.ModelVersion
				if !yield(spec.StreamPart{Type: spec.StreamPartResponseMetadata, Response: &rm}, nil) {
					return
				}
			}

			if chunk.UsageMetadata != nil {
				usage = mapGeminiUsage(chunk.UsageMetadata)
				hasUsage = true
			}

			if len(chunk.Candidates) > 0 {
				cand := chunk.Candidates[0]
				if cand.Content != nil {
					for _, p := range cand.Content.Parts {
						if p.Thought {
							emittedAny = true
							if !reasonStarted {
								reasonStarted = true
								if !yield(spec.StreamPart{Type: spec.StreamPartReasoningStart, ID: "reasoning-0"}, nil) {
									return
								}
							}
							if !yield(spec.StreamPart{
								Type:      spec.StreamPartReasoningDelta,
								ID:        "reasoning-0",
								Delta:     p.Text,
								Signature: p.ThoughtSignature,
							}, nil) {
								return
							}
						} else if p.Text != "" {
							emittedAny = true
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
							if !yield(spec.StreamPart{Type: spec.StreamPartTextDelta, ID: "text-0", Delta: p.Text}, nil) {
								return
							}
						}
						if p.FunctionCall != nil {
							emittedAny = true
							hasToolCall = true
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
							id := p.FunctionCall.ID
							if id == "" {
								id = "call_" + uuidv7.New()
							}
							args := p.FunctionCall.Args
							if len(args) == 0 {
								args = json.RawMessage(`{}`)
							}
							var pm spec.ProviderMetadata
							if p.ThoughtSignature != "" {
								pm = spec.ProviderMetadata{"gemini": {"thoughtSignature": p.ThoughtSignature}}
							}
							if !yield(spec.StreamPart{
								Type:             spec.StreamPartToolCall,
								ToolCallID:       id,
								ToolName:         p.FunctionCall.Name,
								ToolInput:        args,
								ProviderMetadata: pm,
							}, nil) {
								return
							}
						}
					}
				}
				if cand.GroundingMetadata != nil {
					for i, ch := range cand.GroundingMetadata.GroundingChunks {
						if ch.Web != nil && ch.Web.URI != "" {
							src := spec.SourcePart{
								SourceType: "url",
								ID:         fmt.Sprintf("source-%d", i),
								URL:        ch.Web.URI,
								Title:      ch.Web.Title,
							}
							if !yield(spec.StreamPart{Type: spec.StreamPartSource, Source: &src}, nil) {
								return
							}
						}
					}
				}
				if cand.FinishReason != "" {
					sawFinish = true
					rawFinish = cand.FinishReason
					finishReason = mapGeminiFinish(cand.FinishReason, hasToolCall)
					if finishReason == spec.FinishReasonContentFilter && !emittedAny {
						cfErr := &spec.ContentFilterError{
							APIError: &spec.APIError{
								Provider: "gemini",
								ModelID:  m.modelID,
								Code:     cand.FinishReason,
								Message:  fmt.Sprintf("response blocked by Gemini safety filter (%s)", cand.FinishReason),
								Err:      spec.ErrContentFilter,
							},
							Category: cand.FinishReason,
							Reason:   cand.FinishReason,
						}
						yield(spec.StreamPart{Type: spec.StreamPartError, Err: cfErr}, cfErr)
						return
					}
				}
			}
		}

		if !sawFinish {
			truncErr := httpx.TruncatedStreamError("gemini", m.modelID, resp.StatusCode, respMeta.Headers, "SSE stream ended at EOF without a finishReason")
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

type geminiResponse struct {
	ResponseID     string `json:"responseId"`
	ModelVersion   string `json:"modelVersion"`
	PromptFeedback *struct {
		BlockReason string `json:"blockReason"`
	} `json:"promptFeedback"`
	Candidates []struct {
		FinishReason string `json:"finishReason"`
		Content      *struct {
			Role  string `json:"role"`
			Parts []struct {
				Text             string `json:"text"`
				Thought          bool   `json:"thought"`
				ThoughtSignature string `json:"thoughtSignature"`
				FunctionCall     *struct {
					ID   string          `json:"id"`
					Name string          `json:"name"`
					Args json.RawMessage `json:"args"`
				} `json:"functionCall"`
			} `json:"parts"`
		} `json:"content"`
		GroundingMetadata *struct {
			GroundingChunks []struct {
				Web *struct {
					URI   string `json:"uri"`
					Title string `json:"title"`
				} `json:"web"`
			} `json:"groundingChunks"`
		} `json:"groundingMetadata"`
	} `json:"candidates"`
	UsageMetadata *geminiUsage `json:"usageMetadata"`
}

type geminiUsage struct {
	PromptTokenCount        int `json:"promptTokenCount"`
	CandidatesTokenCount    int `json:"candidatesTokenCount"`
	TotalTokenCount         int `json:"totalTokenCount"`
	ThoughtsTokenCount      int `json:"thoughtsTokenCount"`
	CachedContentTokenCount int `json:"cachedContentTokenCount"`
}

func mapGeminiUsage(u *geminiUsage) spec.Usage {
	if u == nil {
		return spec.Usage{}
	}
	out := u.CandidatesTokenCount + u.ThoughtsTokenCount
	total := u.TotalTokenCount
	if total == 0 {
		total = u.PromptTokenCount + out
	}
	return spec.Usage{
		InputTokens:       u.PromptTokenCount,
		OutputTokens:      out,
		TotalTokens:       total,
		ReasoningTokens:   u.ThoughtsTokenCount,
		CachedInputTokens: u.CachedContentTokenCount,
		CacheReadTokens:   u.CachedContentTokenCount,
	}
}

func mapGeminiFinish(raw string, hasToolCall bool) spec.FinishReason {
	if hasToolCall && (raw == "STOP" || raw == "") {
		return spec.FinishReasonToolCalls
	}
	switch raw {
	case "STOP":
		return spec.FinishReasonStop
	case "MAX_TOKENS":
		return spec.FinishReasonLength
	case "SAFETY", "RECITATION", "PROHIBITED_CONTENT", "BLOCKLIST", "SPII", "IMAGE_SAFETY":
		return spec.FinishReasonContentFilter
	case "MALFORMED_FUNCTION_CALL", "UNEXPECTED_TOOL_CALL":
		return spec.FinishReasonError
	default:
		return spec.FinishReasonOther
	}
}
