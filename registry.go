package aisdk

import (
	"fmt"
	"maps"
	"strings"
	"sync"

	"github.com/signalridge/aisdk-go/spec"
)

// Registry resolves "provider:model" string identifiers to concrete models.
// All providers must be registered explicitly (no global init() or env auto-discovery).
type Registry struct {
	mu          sync.RWMutex
	separator   string
	providers   map[string]spec.Provider
	aliases     map[string]string
	middlewares []LanguageModelMiddleware
}

// RegistryOption configures a Registry.
type RegistryOption func(*Registry)

// WithProvider registers p under p.ProviderID().
func WithProvider(p spec.Provider) RegistryOption {
	return func(r *Registry) {
		if p != nil && p.ProviderID() != "" {
			r.providers[p.ProviderID()] = p
		}
	}
}

// WithNamedProvider registers p under an explicit custom provider ID.
func WithNamedProvider(id string, p spec.Provider) RegistryOption {
	return func(r *Registry) {
		if id != "" && p != nil {
			r.providers[id] = p
		}
	}
}

// WithSeparator sets the separator between provider ID and model ID (default ":").
func WithSeparator(sep string) RegistryOption {
	return func(r *Registry) {
		if sep != "" {
			r.separator = sep
		}
	}
}

// WithAliases registers shorthand model aliases (e.g. "fast" -> "openai:gpt-4o-mini").
func WithAliases(aliases map[string]string) RegistryOption {
	return func(r *Registry) {
		maps.Copy(r.aliases, aliases)
	}
}

// WithLanguageMiddleware attaches middlewares to every LanguageModel resolved from this Registry.
func WithLanguageMiddleware(mw ...LanguageModelMiddleware) RegistryOption {
	return func(r *Registry) {
		r.middlewares = append(r.middlewares, mw...)
	}
}

// NewRegistry creates a new thread-safe Provider Registry.
func NewRegistry(opts ...RegistryOption) *Registry {
	r := &Registry{
		separator: ":",
		providers: make(map[string]spec.Provider),
		aliases:   make(map[string]string),
	}
	for _, opt := range opts {
		opt(r)
	}
	return r
}

// Register adds or replaces a provider under id.
func (r *Registry) Register(id string, p spec.Provider) {
	if id == "" || p == nil {
		return
	}
	r.mu.Lock()
	r.providers[id] = p
	r.mu.Unlock()
}

// RegisterAlias adds or replaces a model alias.
func (r *Registry) RegisterAlias(alias, target string) {
	if alias == "" || target == "" {
		return
	}
	r.mu.Lock()
	r.aliases[alias] = target
	r.mu.Unlock()
}

func (r *Registry) resolve(id string) (spec.Provider, string, []LanguageModelMiddleware, error) {
	r.mu.RLock()
	defer r.mu.RUnlock()

	resolved := id
	const maxAliasDepth = 8
	for depth := 0; depth < maxAliasDepth; depth++ {
		next, ok := r.aliases[resolved]
		if !ok {
			break
		}
		if next == resolved {
			return nil, "", nil, fmt.Errorf("registry: cyclic alias %q: %w", id, spec.ErrInvalidRequest)
		}
		resolved = next
		if depth == maxAliasDepth-1 {
			if _, still := r.aliases[resolved]; still {
				return nil, "", nil, fmt.Errorf("registry: alias cycle or depth exceeded for %q: %w", id, spec.ErrInvalidRequest)
			}
		}
	}

	providerID, modelID, ok := strings.Cut(resolved, r.separator)
	if !ok || providerID == "" || modelID == "" {
		return nil, "", nil, fmt.Errorf("registry: invalid model id %q (expected <provider>%s<model>): %w",
			id, r.separator, spec.ErrInvalidRequest)
	}
	p, exists := r.providers[providerID]
	if !exists {
		return nil, "", nil, fmt.Errorf("registry: unknown provider %q in %q: %w",
			providerID, id, spec.ErrModelNotFound)
	}
	mws := append([]LanguageModelMiddleware(nil), r.middlewares...)
	return p, modelID, mws, nil
}

// LanguageModel resolves "provider:model" to a spec.LanguageModel.
func (r *Registry) LanguageModel(id string) (spec.LanguageModel, error) {
	p, modelID, mws, err := r.resolve(id)
	if err != nil {
		return nil, err
	}
	m, err := p.LanguageModel(modelID)
	if err != nil {
		return nil, err
	}
	if len(mws) > 0 {
		m = WrapLanguageModel(m, mws...)
	}
	return m, nil
}

// EmbeddingModel resolves "provider:model" to a spec.EmbeddingModel.
func (r *Registry) EmbeddingModel(id string) (spec.EmbeddingModel, error) {
	p, modelID, _, err := r.resolve(id)
	if err != nil {
		return nil, err
	}
	return p.EmbeddingModel(modelID)
}

// RerankingModel resolves "provider:model" to a spec.RerankingModel.
func (r *Registry) RerankingModel(id string) (spec.RerankingModel, error) {
	p, modelID, _, err := r.resolve(id)
	if err != nil {
		return nil, err
	}
	return p.RerankingModel(modelID)
}

// ImageModel resolves "provider:model" to a spec.ImageModel.
func (r *Registry) ImageModel(id string) (spec.ImageModel, error) {
	p, modelID, _, err := r.resolve(id)
	if err != nil {
		return nil, err
	}
	return p.ImageModel(modelID)
}

// SpeechModel resolves "provider:model" to a spec.SpeechModel.
func (r *Registry) SpeechModel(id string) (spec.SpeechModel, error) {
	p, modelID, _, err := r.resolve(id)
	if err != nil {
		return nil, err
	}
	return p.SpeechModel(modelID)
}

// TranscriptionModel resolves "provider:model" to a spec.TranscriptionModel.
func (r *Registry) TranscriptionModel(id string) (spec.TranscriptionModel, error) {
	p, modelID, _, err := r.resolve(id)
	if err != nil {
		return nil, err
	}
	return p.TranscriptionModel(modelID)
}
