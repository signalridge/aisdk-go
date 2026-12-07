package httpx

import (
	"strings"

	"github.com/signalridge/aisdk-go/internal/uuidv7"
	"github.com/signalridge/aisdk-go/spec"
)

// SessionHeaders builds the optional per-conversation session header map (for example,
// x-opencode-session for OpenCode Go). Caller-supplied headers on the request or
// provider client take precedence; otherwise SessionID -> defaultID -> CallID -> fresh UUIDv7.
func SessionHeaders(client *Client, headerName, defaultID string, opts spec.CallOptions) map[string]string {
	if headerName == "" {
		return nil
	}
	for k := range opts.Headers {
		if strings.EqualFold(k, headerName) {
			return nil
		}
	}
	if client != nil && client.HasHeader(headerName) {
		return nil
	}
	id := opts.SessionID
	if id == "" {
		id = defaultID
	}
	if id == "" {
		id = opts.CallID
	}
	if id == "" {
		id = uuidv7.New()
	}
	return map[string]string{headerName: id}
}
