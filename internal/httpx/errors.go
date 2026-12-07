package httpx

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"mime"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/signalridge/aisdk-go/internal/ndjson"
	"github.com/signalridge/aisdk-go/internal/sse"
	"github.com/signalridge/aisdk-go/spec"
)

const maxRawBodyLen = 16 * 1024

// ParseRetryAfter extracts a retry delay and optional absolute timestamp from HTTP headers.
func ParseRetryAfter(h http.Header, now time.Time) (time.Duration, time.Time) {
	d, at, _ := ParseRetryAfterHeader(h, now)
	return d, at
}

// ParseRetryAfterHeader extracts a retry delay and optional absolute timestamp from HTTP headers,
// reporting ok=true whenever a valid header was present (including explicit 0 delays).
func ParseRetryAfterHeader(h http.Header, now time.Time) (time.Duration, time.Time, bool) {
	if h == nil {
		return 0, time.Time{}, false
	}
	if msStr := strings.TrimSpace(h.Get("retry-after-ms")); msStr != "" {
		if ms, err := strconv.ParseFloat(msStr, 64); err == nil && ms >= 0 {
			d := time.Duration(ms * float64(time.Millisecond))
			return d, now.Add(d), true
		}
	}
	if ra := strings.TrimSpace(h.Get("Retry-After")); ra != "" {
		if secs, err := strconv.ParseFloat(ra, 64); err == nil && secs >= 0 {
			d := time.Duration(secs * float64(time.Second))
			return d, now.Add(d), true
		}
		if t, err := http.ParseTime(ra); err == nil {
			d := t.Sub(now)
			if d < 0 {
				d = 0
			}
			return d, t, true
		}
	}
	// OpenAI style duration string e.g. "1s", "500ms", "1m2s".
	for _, key := range []string{"x-ratelimit-reset-requests", "x-ratelimit-reset-tokens"} {
		if v := strings.TrimSpace(h.Get(key)); v != "" {
			if d, err := time.ParseDuration(v); err == nil && d >= 0 {
				return d, now.Add(d), true
			}
		}
	}
	// Anthropic RFC3339 reset timestamp.
	if v := strings.TrimSpace(h.Get("anthropic-ratelimit-requests-reset")); v != "" {
		if t, err := time.Parse(time.RFC3339, v); err == nil {
			d := t.Sub(now)
			if d < 0 {
				d = 0
			}
			return d, t, true
		}
	}
	return 0, time.Time{}, false
}

// ValidateSSEContentType rejects clearly non-streaming 2xx Content-Types (such as
// text/html or text/xml) immediately without reading the response body, closing
// resp.Body and returning *spec.InvalidResponseError. Generic or missing Content-Types
// (application/json, text/plain, application/octet-stream, "") are permitted so the
// SSE scanner can sniff the first line as the stream is consumed.
func ValidateSSEContentType(provider, modelID string, resp *http.Response) error {
	return validateStreamContentType(provider, modelID, resp, "text/event-stream")
}

// ValidateNDJSONContentType rejects clearly non-streaming 2xx Content-Types (such as
// text/html or text/xml) immediately without reading the response body, closing
// resp.Body and returning *spec.InvalidResponseError. Generic or missing Content-Types
// (application/json, text/plain, application/octet-stream, "") are permitted so the
// NDJSON scanner can sniff the first line as the stream is consumed.
func ValidateNDJSONContentType(provider, modelID string, resp *http.Response) error {
	return validateStreamContentType(provider, modelID, resp, "application/x-ndjson")
}

func validateStreamContentType(provider, modelID string, resp *http.Response, expected string) error {
	if resp == nil {
		return nil
	}
	ct := strings.TrimSpace(resp.Header.Get("Content-Type"))
	if ct == "" {
		return nil
	}
	mediaType, _, err := mime.ParseMediaType(ct)
	if err != nil || !isClearlyWrongStreamContentType(mediaType) {
		return nil
	}
	if resp.Body != nil {
		_ = resp.Body.Close()
	}
	return &spec.InvalidResponseError{
		Provider:   provider,
		ModelID:    modelID,
		StatusCode: resp.StatusCode,
		Message:    fmt.Sprintf("expected %s content-type, got %q", expected, ct),
		Headers:    RedactHeaders(resp.Header),
	}
}

func isClearlyWrongStreamContentType(mediaType string) bool {
	mt := strings.ToLower(strings.TrimSpace(mediaType))
	switch mt {
	case "text/html",
		"application/xhtml+xml",
		"text/xml",
		"application/xml",
		"text/css",
		"text/javascript",
		"application/javascript",
		"application/pdf",
		"application/zip":
		return true
	}
	return strings.HasSuffix(mt, "+xml") ||
		strings.HasPrefix(mt, "image/") ||
		strings.HasPrefix(mt, "audio/") ||
		strings.HasPrefix(mt, "video/") ||
		strings.HasPrefix(mt, "font/")
}

func responseStatusAndHeaders(resp *http.Response) (int, http.Header) {
	if resp == nil {
		return 0, nil
	}
	return resp.StatusCode, RedactHeaders(resp.Header)
}

// ClassifyStreamError normalizes stream scanner errors (context cancellation,
// line-too-long, invalid stream first-line sniffing) into context errors or
// *spec.InvalidResponseError.
func ClassifyStreamError(ctx context.Context, provider, modelID string, resp *http.Response, err error) error {
	if ctxErr := ctx.Err(); ctxErr != nil {
		return ctxErr
	}
	status, hdr := responseStatusAndHeaders(resp)
	if errors.Is(err, sse.ErrLineTooLong) || errors.Is(err, ndjson.ErrLineTooLong) {
		return &spec.InvalidResponseError{
			Provider:   provider,
			ModelID:    modelID,
			StatusCode: status,
			Message:    "stream line exceeds maximum length (configure WithMaxStreamLineBytes to increase)",
			Headers:    hdr,
			Cause:      err,
		}
	}
	var sseInv *sse.InvalidStreamError
	if errors.As(err, &sseInv) {
		return &spec.InvalidResponseError{
			Provider:   provider,
			ModelID:    modelID,
			StatusCode: status,
			Message:    "unexpected non-SSE response body",
			RawBody:    sseInv.Line,
			Headers:    hdr,
			Cause:      err,
		}
	}
	var ndInv *ndjson.InvalidStreamError
	if errors.As(err, &ndInv) {
		return &spec.InvalidResponseError{
			Provider:   provider,
			ModelID:    modelID,
			StatusCode: status,
			Message:    "unexpected non-NDJSON response body",
			RawBody:    ndInv.Line,
			Headers:    hdr,
			Cause:      err,
		}
	}
	return err
}

// StreamDecodeError wraps a stream frame decode failure as *spec.InvalidResponseError.
func StreamDecodeError(provider, modelID string, resp *http.Response, detail string, raw []byte, cause error) error {
	status, hdr := responseStatusAndHeaders(resp)
	rawStr := string(raw)
	if len(rawStr) > maxRawBodyLen {
		rawStr = rawStr[:maxRawBodyLen] + "...(truncated)"
	}
	return &spec.InvalidResponseError{
		Provider:   provider,
		ModelID:    modelID,
		StatusCode: status,
		Message:    detail,
		RawBody:    rawStr,
		Headers:    hdr,
		Cause:      cause,
	}
}

// TruncatedStreamError constructs a typed *spec.InvalidResponseError for a stream
// that reached clean EOF without receiving its protocol finish event.
func TruncatedStreamError(provider, modelID string, statusCode int, hdr http.Header, detail string) error {
	msg := "stream ended unexpectedly without a finish event"
	if detail != "" {
		msg = detail
	}
	return &spec.InvalidResponseError{
		Provider:   provider,
		ModelID:    modelID,
		StatusCode: statusCode,
		Message:    msg,
		Headers:    RedactHeaders(hdr),
	}
}

// ClassifyHTTPError maps an HTTP non-2xx response from any supported provider into
// a typed spec error usable with errors.Is / errors.As.
func ClassifyHTTPError(provider, modelID string, resp *http.Response, body []byte) error {
	var hdr http.Header
	status := 0
	if resp != nil {
		status = resp.StatusCode
		hdr = resp.Header
	}
	return ClassifyErrorBody(provider, modelID, status, hdr, body)
}

// ClassifyErrorBody maps either a non-2xx HTTP response or an HTTP-200 / in-band SSE
// error payload into a typed spec error usable with errors.Is / errors.As.
func ClassifyErrorBody(provider, modelID string, statusCode int, hdr http.Header, body []byte) error {
	rawStr := string(body)
	if len(rawStr) > maxRawBodyLen {
		rawStr = rawStr[:maxRawBodyLen] + "...(truncated)"
	}

	code, errType, msg := extractProviderErrorFields(body)
	if msg == "" {
		trimmed := strings.TrimSpace(rawStr)
		if trimmed != "" {
			msg = trimmed
		} else if statusCode > 0 {
			msg = http.StatusText(statusCode)
		} else {
			msg = "provider error"
		}
	}

	reqID := ""
	if hdr != nil {
		reqID = firstNonEmpty(
			hdr.Get("x-request-id"),
			hdr.Get("request-id"),
			hdr.Get("x-amzn-requestid"),
			hdr.Get("x-cloud-trace-context"),
		)
	}

	base := &spec.APIError{
		Provider:   provider,
		ModelID:    modelID,
		StatusCode: statusCode,
		Code:       code,
		Type:       errType,
		Message:    msg,
		RequestID:  reqID,
		Headers:    RedactHeaders(hdr),
		RawBody:    rawStr,
		Err:        spec.ErrAPI,
	}

	lowerCode := strings.ToLower(code)
	lowerType := strings.ToLower(errType)
	lowerMsg := strings.ToLower(msg)

	// 1. Auth errors (401, 403, or explicit auth status/type)
	if statusCode == http.StatusUnauthorized ||
		statusCode == http.StatusForbidden ||
		lowerType == "authentication_error" ||
		lowerType == "permission_error" ||
		lowerCode == "invalid_api_key" ||
		lowerCode == "unauthenticated" ||
		lowerCode == "permission_denied" {
		base.Retryable = false
		base.Err = spec.ErrAuth
		return &spec.AuthError{APIError: base}
	}

	// 2. Rate limit errors (429 or explicit rate_limit code/type)
	if statusCode == http.StatusTooManyRequests ||
		lowerType == "rate_limit_error" ||
		lowerCode == "rate_limit_exceeded" ||
		lowerCode == "resource_exhausted" {
		base.Retryable = true
		base.Err = spec.ErrRateLimit
		delay, retryAt := ParseRetryAfter(hdr, time.Now())
		var limit, remaining int
		if hdr != nil {
			limit, _ = strconv.Atoi(hdr.Get("x-ratelimit-limit-requests"))
			remaining, _ = strconv.Atoi(hdr.Get("x-ratelimit-remaining-requests"))
		}
		return &spec.RateLimitError{
			APIError:     base,
			RetryAfter:   delay,
			RetryAfterAt: retryAt,
			Limit:        limit,
			Remaining:    remaining,
		}
	}

	// 3. Context length overflow
	if isContextLengthError(lowerCode, lowerMsg) {
		base.Retryable = false
		base.Err = spec.ErrContextLength
		return &spec.ContextLengthError{APIError: base}
	}

	// 4. Content filter / safety block
	if isContentFilterError(lowerCode, lowerType, lowerMsg) {
		base.Retryable = false
		base.Err = spec.ErrContentFilter
		return &spec.ContentFilterError{
			APIError: base,
			Category: code,
			Reason:   msg,
		}
	}

	// 4b. Missing required session header (e.g. OpenCode Go HTTP 400 "Request is missing x-opencode-session")
	if (statusCode == http.StatusBadRequest || statusCode == 0 || statusCode == http.StatusOK) && isMissingSessionError(lowerCode, lowerMsg) {
		base.Retryable = false
		base.Err = spec.ErrMissingSession
		return &spec.MissingSessionError{
			APIError: base,
			Header:   "x-opencode-session",
		}
	}

	// 5. Model not found (404 or explicit error code/message)
	if statusCode == http.StatusNotFound ||
		lowerCode == "model_not_found" ||
		lowerType == "not_found_error" ||
		lowerCode == "not_found" ||
		(strings.Contains(lowerMsg, "model") && strings.Contains(lowerMsg, "not found")) {
		base.Retryable = false
		base.Err = spec.ErrModelNotFound
		return base
	}

	// 6. Overloaded (Anthropic 529, HTTP 503)
	if statusCode == 529 ||
		statusCode == http.StatusServiceUnavailable ||
		lowerType == "overloaded_error" ||
		lowerCode == "unavailable" {
		base.Retryable = true
		base.Err = spec.ErrOverloaded
		return base
	}

	// 7. Other retryable HTTP status codes
	switch statusCode {
	case http.StatusRequestTimeout,
		http.StatusConflict,
		http.StatusInternalServerError,
		http.StatusBadGateway,
		http.StatusGatewayTimeout:
		base.Retryable = true
		return base
	case http.StatusBadRequest, http.StatusUnprocessableEntity:
		base.Retryable = false
		base.Err = spec.ErrInvalidRequest
		return base
	default:
		base.Retryable = statusCode >= 500
		return base
	}
}

func isContextLengthError(code, msg string) bool {
	switch code {
	case "context_length_exceeded", "string_above_max_length", "context_window_exceeded":
		return true
	}
	patterns := []string{
		"maximum context length",
		"context_length_exceeded",
		"prompt is too long",
		"exceeds the maximum number of tokens",
		"exceed context limit",
		"input token count",
		"too many tokens",
		"context window",
		"maximum prompt length",
		"token limit",
	}
	for _, p := range patterns {
		if strings.Contains(msg, p) {
			return true
		}
	}
	return false
}

func isMissingSessionError(code, msg string) bool {
	if code == "missing_session_id" || code == "missing_session" {
		return true
	}
	return strings.Contains(msg, "x-opencode-session") ||
		strings.Contains(msg, "missing session")
}

func isContentFilterError(code, errType, msg string) bool {
	switch code {
	case "content_filter", "content_policy_violation", "safety", "prohibited_content":
		return true
	}
	if errType == "content_filter" {
		return true
	}
	patterns := []string{
		"content_policy_violation",
		"content policy",
		"safety filter",
		"blocked by safety",
		"output blocked by content filtering",
	}
	for _, p := range patterns {
		if strings.Contains(msg, p) {
			return true
		}
	}
	return false
}

func extractProviderErrorFields(body []byte) (code, errType, message string) {
	if len(body) == 0 {
		return "", "", ""
	}
	// Handle OpenAI / Anthropic / Gemini nested `{"error": {...}}` and flat `{"error": "...", "message": "..."}`.
	var envelope struct {
		Error   json.RawMessage `json:"error"`
		Message string          `json:"message"`
		Detail  string          `json:"detail"`
		Code    any             `json:"code"`
		Type    string          `json:"type"`
	}
	if err := json.Unmarshal(body, &envelope); err != nil {
		return "", "", ""
	}
	if len(envelope.Error) > 0 {
		var errStr string
		if json.Unmarshal(envelope.Error, &errStr) == nil && errStr != "" {
			return stringifyCode(envelope.Code), envelope.Type, errStr
		}
		var nested struct {
			Message string `json:"message"`
			Type    string `json:"type"`
			Code    any    `json:"code"`
			Status  string `json:"status"`
		}
		if json.Unmarshal(envelope.Error, &nested) == nil {
			c := stringifyCode(nested.Code)
			if c == "" {
				c = nested.Status
			}
			return c, nested.Type, nested.Message
		}
	}
	msg := firstNonEmpty(envelope.Message, envelope.Detail)
	return stringifyCode(envelope.Code), envelope.Type, msg
}

func stringifyCode(v any) string {
	switch x := v.(type) {
	case string:
		return x
	case float64:
		return strconv.FormatInt(int64(x), 10)
	default:
		return ""
	}
}

func firstNonEmpty(vals ...string) string {
	for _, v := range vals {
		if v != "" {
			return v
		}
	}
	return ""
}
