package spec

import (
	"context"
	"maps"
	"net/http"
)

// RequestHook is invoked once per outbound HTTP hop (initial request and every
// followed redirect hop, for both default and caller-injected *http.Client values).
// Cross-origin redirects are refused by default unless explicitly opted in; when
// enabled, sensitive authentication headers are stripped stickily before the hook
// runs. Returning a non-nil error aborts the hop before any network I/O occurs
// (for example, to enforce local-only egress or SSRF policies).
type RequestHook func(ctx context.Context, req *http.Request) error

// TokenSource dynamically supplies a bearer or API token per request without
// relying on environment variables.
type TokenSource func(ctx context.Context) (string, error)

// ProviderOptions carries provider-specific request settings keyed by provider namespace,
// e.g. ProviderOptions{"openai": {"reasoningEffort": "high"}}.
type ProviderOptions map[string]map[string]any

// ProviderMetadata carries provider-specific response metadata keyed by provider namespace.
type ProviderMetadata map[string]map[string]any

// Clone returns a shallow two-level copy of ProviderOptions.
func (p ProviderOptions) Clone() ProviderOptions {
	if len(p) == 0 {
		return nil
	}
	out := make(ProviderOptions, len(p))
	for ns, kv := range p {
		cp := make(map[string]any, len(kv))
		maps.Copy(cp, kv)
		out[ns] = cp
	}
	return out
}

// Set writes key=val under namespace, initializing nested maps as needed.
func (p *ProviderOptions) Set(namespace, key string, val any) {
	if *p == nil {
		*p = make(ProviderOptions)
	}
	if (*p)[namespace] == nil {
		(*p)[namespace] = make(map[string]any)
	}
	(*p)[namespace][key] = val
}

// Merge merges src into p (overwriting matching keys).
func (p *ProviderOptions) Merge(src ProviderOptions) {
	if len(src) == 0 {
		return
	}
	if *p == nil {
		*p = make(ProviderOptions, len(src))
	}
	for ns, kv := range src {
		if (*p)[ns] == nil {
			(*p)[ns] = make(map[string]any, len(kv))
		}
		maps.Copy((*p)[ns], kv)
	}
}

// Namespace returns the provider-specific map for ns, or nil if absent.
func (p ProviderOptions) Namespace(ns string) map[string]any {
	if p == nil {
		return nil
	}
	return p[ns]
}

// Get retrieves a value from ProviderOptions[ns][key].
func (p ProviderOptions) Get(ns, key string) (any, bool) {
	m := p.Namespace(ns)
	if m == nil {
		return nil, false
	}
	v, ok := m[key]
	return v, ok
}

// Namespace returns the provider-specific metadata map for ns, or nil if absent.
func (m ProviderMetadata) Namespace(ns string) map[string]any {
	if m == nil {
		return nil
	}
	return m[ns]
}

// Get retrieves a value from ProviderMetadata[ns][key].
func (m ProviderMetadata) Get(ns, key string) (any, bool) {
	nsMap := m.Namespace(ns)
	if nsMap == nil {
		return nil, false
	}
	v, ok := nsMap[key]
	return v, ok
}
