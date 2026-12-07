package aisdk

import (
	"context"
	"fmt"
	"maps"
	"strings"

	"github.com/signalridge/aisdk-go/spec"
)

// CallType distinguishes generate vs stream calls in LanguageModelMiddleware.
type CallType string

const (
	CallTypeGenerate CallType = "generate"
	CallTypeStream   CallType = "stream"
)

type (
	GenerateFunc func(ctx context.Context, opts spec.CallOptions) (*spec.GenerateResult, error)
	StreamFunc   func(ctx context.Context, opts spec.CallOptions) (*spec.StreamResult, error)
)

// LanguageModelMiddleware wraps a spec.LanguageModel to intercept Generate and Stream calls.
type LanguageModelMiddleware struct {
	Name            string
	TransformParams func(ctx context.Context, callType CallType, opts spec.CallOptions, model spec.LanguageModel) (spec.CallOptions, error)
	WrapGenerate    func(ctx context.Context, doGenerate GenerateFunc, opts spec.CallOptions, model spec.LanguageModel) (*spec.GenerateResult, error)
	WrapStream      func(ctx context.Context, doStream StreamFunc, opts spec.CallOptions, model spec.LanguageModel) (*spec.StreamResult, error)
}

// WrapLanguageModel composes one or more middlewares around model.
// middlewares[0] is outermost: TransformParams runs 0..N-1 and WrapGenerate/WrapStream
// wrap 0 around 1 around ... around model.
func WrapLanguageModel(model spec.LanguageModel, middlewares ...LanguageModelMiddleware) spec.LanguageModel {
	if len(middlewares) == 0 {
		return model
	}
	wrapped := model
	for i := len(middlewares) - 1; i >= 0; i-- {
		wrapped = &wrappedLanguageModel{
			inner: wrapped,
			mw:    middlewares[i],
		}
	}
	return wrapped
}

type wrappedLanguageModel struct {
	inner spec.LanguageModel
	mw    LanguageModelMiddleware
}

func (w *wrappedLanguageModel) SpecVersion() string                  { return w.inner.SpecVersion() }
func (w *wrappedLanguageModel) Provider() string                     { return w.inner.Provider() }
func (w *wrappedLanguageModel) ModelID() string                      { return w.inner.ModelID() }
func (w *wrappedLanguageModel) Capabilities() spec.ModelCapabilities { return w.inner.Capabilities() }

func (w *wrappedLanguageModel) DoGenerate(ctx context.Context, opts spec.CallOptions) (*spec.GenerateResult, error) {
	var err error
	if w.mw.TransformParams != nil {
		opts, err = w.mw.TransformParams(ctx, CallTypeGenerate, opts, w.inner)
		if err != nil {
			return nil, err
		}
	}
	if w.mw.WrapGenerate != nil {
		return w.mw.WrapGenerate(ctx, w.inner.DoGenerate, opts, w.inner)
	}
	return w.inner.DoGenerate(ctx, opts)
}

func (w *wrappedLanguageModel) DoStream(ctx context.Context, opts spec.CallOptions) (*spec.StreamResult, error) {
	var err error
	if w.mw.TransformParams != nil {
		opts, err = w.mw.TransformParams(ctx, CallTypeStream, opts, w.inner)
		if err != nil {
			return nil, err
		}
	}
	if w.mw.WrapStream != nil {
		return w.mw.WrapStream(ctx, w.inner.DoStream, opts, w.inner)
	}
	return w.inner.DoStream(ctx, opts)
}

// DefaultSettingsMiddleware applies default CallOptions values whenever unset on a call.
func DefaultSettingsMiddleware(defaults spec.CallOptions) LanguageModelMiddleware {
	return LanguageModelMiddleware{
		Name: "default-settings",
		TransformParams: func(_ context.Context, _ CallType, opts spec.CallOptions, _ spec.LanguageModel) (spec.CallOptions, error) {
			if opts.MaxOutputTokens == nil {
				opts.MaxOutputTokens = defaults.MaxOutputTokens
			}
			if opts.Temperature == nil {
				opts.Temperature = defaults.Temperature
			}
			if opts.TopP == nil {
				opts.TopP = defaults.TopP
			}
			if opts.TopK == nil {
				opts.TopK = defaults.TopK
			}
			if opts.PresencePenalty == nil {
				opts.PresencePenalty = defaults.PresencePenalty
			}
			if opts.FrequencyPenalty == nil {
				opts.FrequencyPenalty = defaults.FrequencyPenalty
			}
			if opts.Seed == nil {
				opts.Seed = defaults.Seed
			}
			if len(opts.StopSequences) == 0 && len(defaults.StopSequences) > 0 {
				opts.StopSequences = append([]string(nil), defaults.StopSequences...)
			}
			if len(defaults.Headers) > 0 {
				merged := make(map[string]string, len(defaults.Headers)+len(opts.Headers))
				maps.Copy(merged, defaults.Headers)
				maps.Copy(merged, opts.Headers)
				opts.Headers = merged
			}
			if len(defaults.ProviderOptions) > 0 {
				merged := defaults.ProviderOptions.Clone()
				merged.Merge(opts.ProviderOptions)
				opts.ProviderOptions = merged
			}
			return opts, nil
		},
	}
}

// ExtractReasoningMiddleware parses inline reasoning tags (e.g. "<think>...</think>")
// from text parts into first-class ReasoningPart / reasoning-delta events, including
// tags split across arbitrary streaming chunk boundaries.
func ExtractReasoningMiddleware(tagName string) LanguageModelMiddleware {
	if tagName == "" {
		tagName = "think"
	}
	openTag := "<" + tagName + ">"
	closeTag := "</" + tagName + ">"

	return LanguageModelMiddleware{
		Name: "extract-reasoning",
		WrapGenerate: func(ctx context.Context, doGenerate GenerateFunc, opts spec.CallOptions, _ spec.LanguageModel) (*spec.GenerateResult, error) {
			res, err := doGenerate(ctx, opts)
			if err != nil || res == nil {
				return res, err
			}
			var newParts spec.ContentParts
			for _, part := range res.Content {
				tp, ok := part.(spec.TextPart)
				if !ok {
					newParts = append(newParts, part)
					continue
				}
				extracted := splitTaggedText(tp.Text, openTag, closeTag)
				newParts = append(newParts, extracted...)
			}
			res.Content = newParts
			return res, nil
		},
		WrapStream: func(ctx context.Context, doStream StreamFunc, opts spec.CallOptions, _ spec.LanguageModel) (*spec.StreamResult, error) {
			sr, err := doStream(ctx, opts)
			if err != nil || sr == nil {
				return sr, err
			}
			wrappedSeq := func(yield func(spec.StreamPart, error) bool) {
				defer sr.Close()
				sm := &tagStreamSplitter{openTag: openTag, closeTag: closeTag}

				closeReasoning := func() bool {
					if !sm.reasoningOpen {
						return true
					}
					sm.reasoningOpen = false
					return yield(spec.StreamPart{Type: spec.StreamPartReasoningEnd, ID: sm.activeReasonID}, nil)
				}
				closeText := func() bool {
					if !sm.textOpen {
						return true
					}
					sm.textOpen = false
					return yield(spec.StreamPart{Type: spec.StreamPartTextEnd, ID: sm.activeTextID}, nil)
				}
				emit := func(isReasoning bool, text string) bool {
					if text == "" {
						return true
					}
					if isReasoning {
						if !closeText() {
							return false
						}
						if !sm.reasoningOpen {
							sm.activeReasonID = fmt.Sprintf("reasoning-%d", sm.reasonSeq)
							sm.reasonSeq++
							sm.reasoningOpen = true
							if !yield(spec.StreamPart{Type: spec.StreamPartReasoningStart, ID: sm.activeReasonID}, nil) {
								return false
							}
						}
						return yield(spec.StreamPart{Type: spec.StreamPartReasoningDelta, ID: sm.activeReasonID, Delta: text}, nil)
					}
					if !closeReasoning() {
						return false
					}
					if !sm.textOpen {
						if sm.textSeq == 0 && sm.baseTextID != "" {
							sm.activeTextID = sm.baseTextID
						} else {
							sm.activeTextID = fmt.Sprintf("text-%d", sm.textSeq)
						}
						sm.textSeq++
						sm.textOpen = true
						if !yield(spec.StreamPart{Type: spec.StreamPartTextStart, ID: sm.activeTextID}, nil) {
							return false
						}
					}
					return yield(spec.StreamPart{Type: spec.StreamPartTextDelta, ID: sm.activeTextID, Delta: text}, nil)
				}
				onTagClose := func(wasReasoning bool) bool {
					if wasReasoning {
						return closeReasoning()
					}
					return closeText()
				}

				for part, streamErr := range sr.Stream {
					if streamErr != nil {
						yield(part, streamErr)
						return
					}
					switch part.Type {
					case spec.StreamPartTextStart:
						// Defer emitting text-start until the first non-empty text delta arrives.
						if sm.baseTextID == "" {
							sm.baseTextID = part.ID
						}
					case spec.StreamPartTextDelta:
						if sm.baseTextID == "" {
							sm.baseTextID = part.ID
						}
						if !sm.feed(part.Delta, emit, onTagClose) {
							return
						}
					case spec.StreamPartTextEnd:
						if !sm.flush(emit) || !closeReasoning() || !closeText() {
							return
						}
					case spec.StreamPartToolInputStart, spec.StreamPartToolCall, spec.StreamPartFinish:
						if !sm.flush(emit) || !closeReasoning() || !closeText() {
							return
						}
						if !yield(part, nil) {
							return
						}
					default:
						if !yield(part, nil) {
							return
						}
					}
				}
			}
			return spec.NewStreamResult(wrappedSeq, sr.Request, sr.Response, sr.Close), nil
		},
	}
}

func splitTaggedText(text, openTag, closeTag string) spec.ContentParts {
	var parts spec.ContentParts
	rest := text
	for len(rest) > 0 {
		openIdx := strings.Index(rest, openTag)
		if openIdx < 0 {
			if rest != "" {
				parts = append(parts, spec.TextPart{Text: rest})
			}
			break
		}
		if openIdx > 0 {
			parts = append(parts, spec.TextPart{Text: rest[:openIdx]})
		}
		afterOpen := rest[openIdx+len(openTag):]
		closeIdx := strings.Index(afterOpen, closeTag)
		if closeIdx < 0 {
			if afterOpen != "" {
				parts = append(parts, spec.ReasoningPart{Text: afterOpen})
			}
			break
		}
		reasoning := afterOpen[:closeIdx]
		if reasoning != "" {
			parts = append(parts, spec.ReasoningPart{Text: reasoning})
		}
		rest = afterOpen[closeIdx+len(closeTag):]
	}
	return parts
}

type tagStreamSplitter struct {
	openTag        string
	closeTag       string
	inReasoning    bool
	reasoningOpen  bool
	textOpen       bool
	reasonSeq      int
	textSeq        int
	baseTextID     string
	activeReasonID string
	activeTextID   string
	buf            string
}

func (s *tagStreamSplitter) feed(chunk string, emit func(isReasoning bool, text string) bool, onTagClose func(wasReasoning bool) bool) bool {
	s.buf += chunk
	for len(s.buf) > 0 {
		target := s.openTag
		if s.inReasoning {
			target = s.closeTag
		}
		if idx := strings.Index(s.buf, target); idx >= 0 {
			if idx > 0 {
				if !emit(s.inReasoning, s.buf[:idx]) {
					return false
				}
			}
			s.buf = s.buf[idx+len(target):]
			wasReasoning := s.inReasoning
			s.inReasoning = !s.inReasoning
			if onTagClose != nil && !onTagClose(wasReasoning) {
				return false
			}
			continue
		}
		// Keep a suffix that could be a prefix of target across chunk boundaries.
		keep := longestPrefixSuffix(s.buf, target)
		safeLen := len(s.buf) - keep
		if safeLen > 0 {
			if !emit(s.inReasoning, s.buf[:safeLen]) {
				return false
			}
			s.buf = s.buf[safeLen:]
		}
		break
	}
	return true
}

func (s *tagStreamSplitter) flush(emit func(isReasoning bool, text string) bool) bool {
	if s.buf == "" {
		return true
	}
	rem := s.buf
	s.buf = ""
	return emit(s.inReasoning, rem)
}

func longestPrefixSuffix(s, target string) int {
	maxLen := min(len(s), len(target)-1)
	for l := maxLen; l > 0; l-- {
		if strings.HasSuffix(s, target[:l]) {
			return l
		}
	}
	return 0
}

// SimulateStreamingMiddleware implements DoStream by invoking DoGenerate and emitting
// synthetic StreamPart lifecycle events.
func SimulateStreamingMiddleware() LanguageModelMiddleware {
	return LanguageModelMiddleware{
		Name: "simulate-streaming",
		WrapStream: func(ctx context.Context, _ StreamFunc, opts spec.CallOptions, model spec.LanguageModel) (*spec.StreamResult, error) {
			res, err := model.DoGenerate(ctx, opts)
			if err != nil {
				return nil, err
			}
			seq := func(yield func(spec.StreamPart, error) bool) {
				if !yield(spec.StreamPart{Type: spec.StreamPartStreamStart, Warnings: res.Warnings}, nil) {
					return
				}
				if res.Response.ID != "" || res.Response.ModelID != "" {
					respCopy := res.Response
					if !yield(spec.StreamPart{Type: spec.StreamPartResponseMetadata, Response: &respCopy}, nil) {
						return
					}
				}
				for _, part := range res.Content {
					switch p := part.(type) {
					case spec.ReasoningPart:
						if !yield(spec.StreamPart{Type: spec.StreamPartReasoningStart, ID: "r0"}, nil) {
							return
						}
						if p.Text != "" {
							if !yield(spec.StreamPart{Type: spec.StreamPartReasoningDelta, ID: "r0", Delta: p.Text}, nil) {
								return
							}
						}
						if !yield(spec.StreamPart{Type: spec.StreamPartReasoningEnd, ID: "r0", Signature: p.Signature, RedactedData: p.RedactedData}, nil) {
							return
						}
					case spec.TextPart:
						if !yield(spec.StreamPart{Type: spec.StreamPartTextStart, ID: "t0"}, nil) {
							return
						}
						if p.Text != "" {
							if !yield(spec.StreamPart{Type: spec.StreamPartTextDelta, ID: "t0", Delta: p.Text}, nil) {
								return
							}
						}
						if !yield(spec.StreamPart{Type: spec.StreamPartTextEnd, ID: "t0"}, nil) {
							return
						}
					case spec.ToolCallPart:
						if !yield(spec.StreamPart{
							Type:             spec.StreamPartToolCall,
							ToolCallID:       p.ToolCallID,
							ToolName:         p.ToolName,
							ToolInput:        p.Input,
							ProviderExecuted: p.ProviderExecuted,
						}, nil) {
							return
						}
					case spec.SourcePart:
						cp := p
						if !yield(spec.StreamPart{Type: spec.StreamPartSource, Source: &cp}, nil) {
							return
						}
					}
				}
				usage := res.Usage
				yield(spec.StreamPart{
					Type:             spec.StreamPartFinish,
					FinishReason:     res.FinishReason,
					RawFinishReason:  res.RawFinishReason,
					Usage:            &usage,
					ProviderMetadata: res.ProviderMetadata,
				}, nil)
			}
			return spec.NewStreamResult(seq, res.Request, res.Response, nil), nil
		},
	}
}

// ObserveHooks provides opt-in observability callbacks without built-in telemetry deps.
type ObserveHooks struct {
	BeforeCall    func(ctx context.Context, callType CallType, model spec.LanguageModel, opts spec.CallOptions)
	AfterGenerate func(ctx context.Context, model spec.LanguageModel, res *spec.GenerateResult, err error)
	OnStreamPart  func(ctx context.Context, model spec.LanguageModel, part spec.StreamPart)
	OnError       func(ctx context.Context, callType CallType, model spec.LanguageModel, err error)
}

// ObserveMiddleware wraps a LanguageModel with opt-in observability callbacks.
func ObserveMiddleware(hooks ObserveHooks) LanguageModelMiddleware {
	return LanguageModelMiddleware{
		Name: "observe",
		WrapGenerate: func(ctx context.Context, doGenerate GenerateFunc, opts spec.CallOptions, model spec.LanguageModel) (*spec.GenerateResult, error) {
			if hooks.BeforeCall != nil {
				hooks.BeforeCall(ctx, CallTypeGenerate, model, opts)
			}
			res, err := doGenerate(ctx, opts)
			if err != nil && hooks.OnError != nil {
				hooks.OnError(ctx, CallTypeGenerate, model, err)
			}
			if hooks.AfterGenerate != nil {
				hooks.AfterGenerate(ctx, model, res, err)
			}
			return res, err
		},
		WrapStream: func(ctx context.Context, doStream StreamFunc, opts spec.CallOptions, model spec.LanguageModel) (*spec.StreamResult, error) {
			if hooks.BeforeCall != nil {
				hooks.BeforeCall(ctx, CallTypeStream, model, opts)
			}
			sr, err := doStream(ctx, opts)
			if err != nil {
				if hooks.OnError != nil {
					hooks.OnError(ctx, CallTypeStream, model, err)
				}
				return nil, err
			}
			seq := func(yield func(spec.StreamPart, error) bool) {
				defer sr.Close()
				for part, streamErr := range sr.Stream {
					if streamErr != nil && hooks.OnError != nil {
						hooks.OnError(ctx, CallTypeStream, model, streamErr)
					}
					if hooks.OnStreamPart != nil {
						hooks.OnStreamPart(ctx, model, part)
					}
					if !yield(part, streamErr) {
						return
					}
				}
			}
			return spec.NewStreamResult(seq, sr.Request, sr.Response, sr.Close), nil
		},
	}
}
