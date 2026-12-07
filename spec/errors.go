package spec

import (
	"errors"
	"fmt"
	"net/http"
	"time"
)

// Sentinel errors for classification via errors.Is.
var (
	ErrAPI                = errors.New("aisdk: api error")
	ErrRateLimit          = errors.New("aisdk: rate limit exceeded")
	ErrAuth               = errors.New("aisdk: authentication failed")
	ErrContextLength      = errors.New("aisdk: context length exceeded")
	ErrContentFilter      = errors.New("aisdk: content filtered")
	ErrInvalidRequest     = errors.New("aisdk: invalid request")
	ErrMissingSession     = errors.New("aisdk: missing session header")
	ErrModelNotFound      = errors.New("aisdk: model not found")
	ErrOverloaded         = errors.New("aisdk: provider overloaded")
	ErrNoObjectGenerated  = errors.New("aisdk: no object generated")
	ErrSchemaValidation   = errors.New("aisdk: schema validation failed")
	ErrUnsupportedFeature = errors.New("aisdk: unsupported feature")
	ErrInvalidResponse    = errors.New("aisdk: invalid response")
)

// APIError is the base error for HTTP and wire-level provider failures.
type APIError struct {
	Provider   string
	ModelID    string
	StatusCode int
	Code       string
	Type       string
	Message    string
	RequestID  string
	Headers    http.Header
	RawBody    string
	Retryable  bool
	Err        error
}

func (e *APIError) Error() string {
	if e == nil {
		return "<nil>"
	}
	prefix := "aisdk"
	if e.Provider != "" {
		prefix = e.Provider
	}
	if e.StatusCode > 0 {
		if e.Code != "" {
			return fmt.Sprintf("%s: HTTP %d (%s): %s", prefix, e.StatusCode, e.Code, e.Message)
		}
		return fmt.Sprintf("%s: HTTP %d: %s", prefix, e.StatusCode, e.Message)
	}
	if e.Code != "" {
		return fmt.Sprintf("%s (%s): %s", prefix, e.Code, e.Message)
	}
	return fmt.Sprintf("%s: %s", prefix, e.Message)
}

func (e *APIError) Unwrap() error {
	if e == nil {
		return nil
	}
	if e.Err != nil {
		return e.Err
	}
	return ErrAPI
}

func (e *APIError) Is(target error) bool {
	if target == ErrAPI {
		return true
	}
	return e != nil && e.Err != nil && errors.Is(e.Err, target)
}

// RateLimitError indicates HTTP 429 or provider rate-limit throttling.
type RateLimitError struct {
	*APIError
	RetryAfter   time.Duration
	RetryAfterAt time.Time
	Limit        int
	Remaining    int
}

func (e *RateLimitError) Error() string {
	if e == nil {
		return "<nil>"
	}
	base := "rate limit exceeded"
	if e.APIError != nil {
		base = e.APIError.Error()
	}
	if e.RetryAfter > 0 {
		return fmt.Sprintf("%s (retry after %s)", base, e.RetryAfter)
	}
	return base
}

func (e *RateLimitError) Unwrap() error {
	if e == nil {
		return nil
	}
	return e.APIError
}

func (e *RateLimitError) Is(target error) bool {
	return target == ErrRateLimit || target == ErrAPI
}

// AuthError indicates 401/403 authentication or authorization failures.
type AuthError struct {
	*APIError
}

func (e *AuthError) Unwrap() error {
	if e == nil {
		return nil
	}
	return e.APIError
}

func (e *AuthError) Is(target error) bool {
	return target == ErrAuth || target == ErrAPI
}

// MissingSessionError indicates a provider rejected a request because a required
// conversation session header (e.g. x-opencode-session) was missing or invalid.
type MissingSessionError struct {
	*APIError
	Header string
}

func (e *MissingSessionError) Unwrap() error {
	if e == nil {
		return nil
	}
	return e.APIError
}

func (e *MissingSessionError) Is(target error) bool {
	return target == ErrMissingSession || target == ErrInvalidRequest || target == ErrAPI
}

// ContextLengthError indicates the prompt/request exceeded the model's context window.
type ContextLengthError struct {
	*APIError
	PromptTokens int
	MaxTokens    int
}

func (e *ContextLengthError) Unwrap() error {
	if e == nil {
		return nil
	}
	return e.APIError
}

func (e *ContextLengthError) Is(target error) bool {
	return target == ErrContextLength || target == ErrAPI
}

// ContentFilterError indicates provider safety/moderation filtering or refusal.
type ContentFilterError struct {
	*APIError
	Category string
	Reason   string
}

func (e *ContentFilterError) Error() string {
	if e == nil {
		return "<nil>"
	}
	if e.APIError != nil && e.APIError.Message != "" {
		return e.APIError.Error()
	}
	if e.Reason != "" {
		return fmt.Sprintf("aisdk: content filtered (%s)", e.Reason)
	}
	if e.Category != "" {
		return fmt.Sprintf("aisdk: content filtered (%s)", e.Category)
	}
	return ErrContentFilter.Error()
}

func (e *ContentFilterError) Unwrap() error {
	if e == nil {
		return nil
	}
	return e.APIError
}

func (e *ContentFilterError) Is(target error) bool {
	return target == ErrContentFilter || (e != nil && e.APIError != nil && target == ErrAPI)
}

// NoObjectGeneratedError is returned when structured output cannot be decoded into type T.
type NoObjectGeneratedError struct {
	Message      string
	RawText      string
	FinishReason FinishReason
	Usage        Usage
	Cause        error
}

func (e *NoObjectGeneratedError) Error() string {
	if e == nil {
		return "<nil>"
	}
	if e.Cause != nil {
		return fmt.Sprintf("aisdk: no object generated: %s: %v", e.Message, e.Cause)
	}
	return fmt.Sprintf("aisdk: no object generated: %s", e.Message)
}

func (e *NoObjectGeneratedError) Unwrap() error {
	if e == nil {
		return nil
	}
	return e.Cause
}

func (e *NoObjectGeneratedError) Is(target error) bool {
	return target == ErrNoObjectGenerated
}

// SchemaValidationError reports invalid JSON schema construction or output validation failures.
type SchemaValidationError struct {
	Path    string
	Message string
	RawJSON string
	Cause   error
}

func (e *SchemaValidationError) Error() string {
	if e == nil {
		return "<nil>"
	}
	if e.Path != "" {
		return fmt.Sprintf("aisdk: schema validation failed at %s: %s", e.Path, e.Message)
	}
	return fmt.Sprintf("aisdk: schema validation failed: %s", e.Message)
}

func (e *SchemaValidationError) Unwrap() error {
	if e == nil {
		return nil
	}
	return e.Cause
}

func (e *SchemaValidationError) Is(target error) bool {
	return target == ErrSchemaValidation
}

// UnsupportedFeatureError indicates a provider or model does not support a requested feature or modality.
type UnsupportedFeatureError struct {
	Provider string
	ModelID  string
	Feature  string
	Message  string
}

func (e *UnsupportedFeatureError) Error() string {
	if e == nil {
		return "<nil>"
	}
	if e.Message != "" {
		return fmt.Sprintf("%s: unsupported feature %q: %s", e.Provider, e.Feature, e.Message)
	}
	return fmt.Sprintf("%s: unsupported feature %q", e.Provider, e.Feature)
}

func (e *UnsupportedFeatureError) Is(target error) bool {
	return target == ErrUnsupportedFeature
}

// InvalidResponseError indicates a provider returned an unexpected, non-SSE/non-NDJSON,
// malformed, or prematurely terminated (truncated without a finish event) response.
type InvalidResponseError struct {
	Provider   string
	ModelID    string
	StatusCode int
	Message    string
	RawBody    string
	Headers    http.Header
	Cause      error
}

func (e *InvalidResponseError) Error() string {
	if e == nil {
		return "<nil>"
	}
	prefix := "aisdk"
	if e.Provider != "" {
		prefix = e.Provider
	}
	if e.Cause != nil {
		return fmt.Sprintf("%s: invalid response: %s: %v", prefix, e.Message, e.Cause)
	}
	if e.Message != "" {
		return fmt.Sprintf("%s: invalid response: %s", prefix, e.Message)
	}
	return ErrInvalidResponse.Error()
}

func (e *InvalidResponseError) Unwrap() error {
	if e == nil {
		return nil
	}
	return e.Cause
}

func (e *InvalidResponseError) Is(target error) bool {
	return target == ErrInvalidResponse
}
