package aisdk

import (
	"context"
	"encoding/json"
	"fmt"
	"iter"
	"strings"
	"sync"

	"github.com/signalridge/aisdk-go/internal/jsonrepair"
	"github.com/signalridge/aisdk-go/internal/uuidv7"
	"github.com/signalridge/aisdk-go/spec"
)

// StreamObjectResult streams partial decoded objects of type T and produces the final validated object.
type StreamObjectResult[T any] struct {
	ctx       context.Context
	cancel    context.CancelFunc
	cfg       objectConfig
	mode      OutputMode
	rawSchema json.RawMessage

	mu      sync.Mutex
	stream  *spec.StreamResult
	started bool
	done    bool
	result  *GenerateObjectResult[T]
	err     error
}

// StreamObject starts a streaming structured-output generation for Go type T.
func StreamObject[T any](ctx context.Context, model spec.LanguageModel, opts ...ObjectOption) (*StreamObjectResult[T], error) {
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

	sctx, cancel := context.WithCancel(ctx)
	sr, err := doWithRetry(sctx, cfg.call.retryPolicy, model.Provider(), model.ModelID(), func(ctx context.Context) (*spec.StreamResult, error) {
		return model.DoStream(ctx, callOpts)
	})
	if err != nil && shouldFallbackToPromptJSON(cfg.mode, mode, err) {
		mode = OutputModePromptJSON
		fallbackOpts, fErr := prepareObjectCallOptions(cfg, model, mode, rawSchema)
		if fErr != nil {
			cancel()
			return nil, fErr
		}
		sr, err = doWithRetry(sctx, cfg.call.retryPolicy, model.Provider(), model.ModelID(), func(ctx context.Context) (*spec.StreamResult, error) {
			return model.DoStream(ctx, fallbackOpts)
		})
	}
	if err != nil {
		cancel()
		return nil, err
	}

	return &StreamObjectResult[T]{
		ctx:       sctx,
		cancel:    cancel,
		cfg:       cfg,
		mode:      mode,
		rawSchema: rawSchema,
		stream:    sr,
	}, nil
}

// Close cancels the stream context and closes the underlying HTTP response body.
func (r *StreamObjectResult[T]) Close() error {
	if r == nil {
		return nil
	}
	r.cancel()
	r.mu.Lock()
	sr := r.stream
	r.stream = nil
	r.mu.Unlock()
	if sr != nil {
		return sr.Close()
	}
	return nil
}

// Partials yields progressively refined *T snapshots as JSON tokens arrive.
func (r *StreamObjectResult[T]) Partials() iter.Seq2[*T, error] {
	return func(yield func(*T, error) bool) {
		r.mu.Lock()
		if r.started {
			r.mu.Unlock()
			return
		}
		r.started = true
		sr := r.stream
		r.mu.Unlock()

		defer func() {
			_ = r.Close()
		}()

		var (
			rawBuf       strings.Builder
			lastRepaired string
			finishReason = spec.FinishReasonOther
			rawFinish    string
			usage        spec.Usage
			warnings     []spec.Warning
			respMeta     = sr.Response
			provMeta     spec.ProviderMetadata
			aborted      bool
		)

		for part, streamErr := range sr.Stream {
			if streamErr != nil {
				r.setDone(nil, streamErr)
				yield(nil, streamErr)
				return
			}

			var deltaAdded bool
			switch part.Type {
			case spec.StreamPartStreamStart:
				warnings = append(warnings, part.Warnings...)
			case spec.StreamPartResponseMetadata:
				if part.Response != nil {
					respMeta = *part.Response
				}
			case spec.StreamPartTextDelta:
				if r.mode != OutputModeToolCall && part.Delta != "" {
					rawBuf.WriteString(part.Delta)
					deltaAdded = true
				}
			case spec.StreamPartToolInputDelta:
				if r.mode == OutputModeToolCall && part.Delta != "" {
					rawBuf.WriteString(part.Delta)
					deltaAdded = true
				}
			case spec.StreamPartToolCall:
				if r.mode == OutputModeToolCall && len(part.ToolInput) > 0 && rawBuf.Len() == 0 {
					rawBuf.Write(part.ToolInput)
					deltaAdded = true
				}
			case spec.StreamPartFinish:
				if part.FinishReason != "" {
					finishReason = part.FinishReason
				}
				rawFinish = part.RawFinishReason
				if part.Usage != nil {
					usage = *part.Usage
				}
				if part.ProviderMetadata != nil {
					provMeta = part.ProviderMetadata
				}
			}

			if deltaAdded {
				if repaired, ok := jsonrepair.ParsePartial(rawBuf.String()); ok && repaired != lastRepaired {
					var partial T
					if err := json.Unmarshal([]byte(repaired), &partial); err == nil {
						lastRepaired = repaired
						if !yield(&partial, nil) {
							aborted = true
							break
						}
					}
				}
			}
		}

		if aborted {
			return
		}

		rawText := rawBuf.String()
		if finishReason == spec.FinishReasonLength {
			noObjErr := &spec.NoObjectGeneratedError{
				Message:      "streamed output truncated by max tokens limit (finish=length)",
				RawText:      rawText,
				FinishReason: finishReason,
				Usage:        usage,
			}
			r.setDone(nil, noObjErr)
			yield(nil, noObjErr)
			return
		}
		finalObj, err := decodeObjectText[T](r.ctx, rawText, r.rawSchema, r.cfg.repairJSON, r.cfg.repairText)
		if err != nil {
			noObjErr := &spec.NoObjectGeneratedError{
				Message:      "failed to decode streamed structured object",
				RawText:      rawText,
				FinishReason: finishReason,
				Usage:        usage,
				Cause:        err,
			}
			r.setDone(nil, noObjErr)
			yield(nil, noObjErr)
			return
		}

		r.setDone(&GenerateObjectResult[T]{
			Object:           finalObj,
			RawText:          rawText,
			ModeUsed:         r.mode,
			FinishReason:     finishReason,
			RawFinishReason:  rawFinish,
			Usage:            usage,
			Warnings:         warnings,
			Request:          sr.Request,
			Response:         respMeta,
			ProviderMetadata: provMeta,
		}, nil)
	}
}

func (r *StreamObjectResult[T]) setDone(res *GenerateObjectResult[T], err error) {
	r.mu.Lock()
	r.result = res
	r.err = err
	r.done = true
	r.mu.Unlock()
}

// Object returns the final decoded GenerateObjectResult[T], draining Partials() if not yet consumed.
func (r *StreamObjectResult[T]) Object() (*GenerateObjectResult[T], error) {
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
		for _, streamErr := range r.Partials() {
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
		return nil, fmt.Errorf("aisdk: object stream ended before completion")
	}
	return r.result, nil
}
