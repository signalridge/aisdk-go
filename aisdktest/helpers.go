package aisdktest

import (
	"encoding/json"
	"errors"
	"strconv"
	"sync"
	"sync/atomic"

	"github.com/signalridge/aisdk-go/spec"
)

// ErrNotImplemented is returned by mock model methods when no callback,
// repeating default response, or scripted response slice has been configured,
// mirroring Vercel AI SDK's notImplemented sentinel.
var ErrNotImplemented = errors.New("aisdktest: not implemented")

// MockID returns a concurrency-safe function that generates deterministic
// sequential identifiers prefixed with prefix (defaulting to "id-" when
// prefix is empty): "<prefix>0", "<prefix>1", "<prefix>2", ...
func MockID(prefix string) func() string {
	if prefix == "" {
		prefix = "id-"
	}
	var counter atomic.Int64
	return func() string {
		n := counter.Add(1) - 1
		return prefix + strconv.FormatInt(n, 10)
	}
}

// MockValues returns a concurrency-safe function that yields each value in
// values in order and repeats the final value on all subsequent calls, matching
// Vercel AI SDK's mockValues helper. If no values are supplied, it always
// returns the zero value of T.
func MockValues[T any](values ...T) func() T {
	copied := append([]T(nil), values...)
	var (
		mu  sync.Mutex
		idx int
	)
	return func() T {
		if len(copied) == 0 {
			var zero T
			return zero
		}
		mu.Lock()
		defer mu.Unlock()
		v := copied[idx]
		if idx < len(copied)-1 {
			idx++
		}
		return v
	}
}

func clonePtr[T any](p *T) *T {
	if p == nil {
		return nil
	}
	v := *p
	return &v
}

func cloneBytes(b []byte) []byte {
	if b == nil {
		return nil
	}
	cp := make([]byte, len(b))
	copy(cp, b)
	return cp
}

func cloneRawMessage(r json.RawMessage) json.RawMessage {
	if r == nil {
		return nil
	}
	cp := make(json.RawMessage, len(r))
	copy(cp, r)
	return cp
}

func cloneStringMap(m map[string]string) map[string]string {
	if m == nil {
		return nil
	}
	cp := make(map[string]string, len(m))
	for k, v := range m {
		cp[k] = v
	}
	return cp
}

func cloneAny(v any) any {
	switch x := v.(type) {
	case map[string]any:
		if x == nil {
			return nil
		}
		cp := make(map[string]any, len(x))
		for k, val := range x {
			cp[k] = cloneAny(val)
		}
		return cp
	case []any:
		if x == nil {
			return nil
		}
		cp := make([]any, len(x))
		for i, val := range x {
			cp[i] = cloneAny(val)
		}
		return cp
	case []string:
		if x == nil {
			return nil
		}
		return append([]string(nil), x...)
	case []byte:
		return cloneBytes(x)
	case json.RawMessage:
		return cloneRawMessage(x)
	default:
		// Best-effort JSON round-trip for nested structs/maps/slices that callers
		// may mutate through pointers after the call.
		b, err := json.Marshal(v)
		if err != nil {
			return v
		}
		var out any
		if err := json.Unmarshal(b, &out); err != nil {
			return v
		}
		// Preserve exact typed scalar values when JSON round-trip would widen numbers.
		switch v.(type) {
		case string, bool, int, int8, int16, int32, int64, uint, uint8, uint16, uint32, uint64, float32, float64:
			return v
		}
		return out
	}
}

func cloneProviderOptions(p spec.ProviderOptions) spec.ProviderOptions {
	if p == nil {
		return nil
	}
	out := make(spec.ProviderOptions, len(p))
	for ns, kv := range p {
		if kv == nil {
			out[ns] = nil
			continue
		}
		cp := make(map[string]any, len(kv))
		for k, v := range kv {
			cp[k] = cloneAny(v)
		}
		out[ns] = cp
	}
	return out
}

func cloneProviderMetadata(m spec.ProviderMetadata) spec.ProviderMetadata {
	if m == nil {
		return nil
	}
	out := make(spec.ProviderMetadata, len(m))
	for ns, kv := range m {
		if kv == nil {
			out[ns] = nil
			continue
		}
		cp := make(map[string]any, len(kv))
		for k, v := range kv {
			cp[k] = cloneAny(v)
		}
		out[ns] = cp
	}
	return out
}

func cloneContentParts(parts spec.ContentParts) spec.ContentParts {
	if parts == nil {
		return nil
	}
	out := make(spec.ContentParts, len(parts))
	for i, part := range parts {
		out[i] = cloneContentPart(part)
	}
	return out
}

func cloneContentPart(part spec.ContentPart) spec.ContentPart {
	switch v := part.(type) {
	case spec.TextPart:
		v.ProviderMetadata = cloneProviderMetadata(v.ProviderMetadata)
		v.ProviderOptions = cloneProviderOptions(v.ProviderOptions)
		return v
	case *spec.TextPart:
		if v == nil {
			return nil
		}
		cp := *v
		cp.ProviderMetadata = cloneProviderMetadata(cp.ProviderMetadata)
		cp.ProviderOptions = cloneProviderOptions(cp.ProviderOptions)
		return &cp
	case spec.ImagePart:
		v.Data = cloneBytes(v.Data)
		v.ProviderOptions = cloneProviderOptions(v.ProviderOptions)
		return v
	case *spec.ImagePart:
		if v == nil {
			return nil
		}
		cp := *v
		cp.Data = cloneBytes(cp.Data)
		cp.ProviderOptions = cloneProviderOptions(cp.ProviderOptions)
		return &cp
	case spec.FilePart:
		v.Data = cloneBytes(v.Data)
		v.ProviderOptions = cloneProviderOptions(v.ProviderOptions)
		return v
	case *spec.FilePart:
		if v == nil {
			return nil
		}
		cp := *v
		cp.Data = cloneBytes(cp.Data)
		cp.ProviderOptions = cloneProviderOptions(cp.ProviderOptions)
		return &cp
	case spec.ReasoningPart:
		v.ProviderMetadata = cloneProviderMetadata(v.ProviderMetadata)
		return v
	case *spec.ReasoningPart:
		if v == nil {
			return nil
		}
		cp := *v
		cp.ProviderMetadata = cloneProviderMetadata(cp.ProviderMetadata)
		return &cp
	case spec.ToolCallPart:
		v.Input = cloneRawMessage(v.Input)
		v.ProviderMetadata = cloneProviderMetadata(v.ProviderMetadata)
		return v
	case *spec.ToolCallPart:
		if v == nil {
			return nil
		}
		cp := *v
		cp.Input = cloneRawMessage(cp.Input)
		cp.ProviderMetadata = cloneProviderMetadata(cp.ProviderMetadata)
		return &cp
	case spec.ToolResultPart:
		v.Output.JSON = cloneRawMessage(v.Output.JSON)
		v.Output.Parts = cloneContentParts(v.Output.Parts)
		v.ProviderOptions = cloneProviderOptions(v.ProviderOptions)
		return v
	case *spec.ToolResultPart:
		if v == nil {
			return nil
		}
		cp := *v
		cp.Output.JSON = cloneRawMessage(cp.Output.JSON)
		cp.Output.Parts = cloneContentParts(cp.Output.Parts)
		cp.ProviderOptions = cloneProviderOptions(cp.ProviderOptions)
		return &cp
	case spec.SourcePart:
		v.ProviderMetadata = cloneProviderMetadata(v.ProviderMetadata)
		return v
	case *spec.SourcePart:
		if v == nil {
			return nil
		}
		cp := *v
		cp.ProviderMetadata = cloneProviderMetadata(cp.ProviderMetadata)
		return &cp
	default:
		return part
	}
}
