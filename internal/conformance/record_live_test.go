//go:build live && aimock

package conformance_test

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
	"time"

	"github.com/signalridge/aisdk-go"
	"github.com/signalridge/aisdk-go/provider/anthropic"
	"github.com/signalridge/aisdk-go/provider/gemini"
	"github.com/signalridge/aisdk-go/provider/openai"
	"github.com/signalridge/aisdk-go/provider/openaicompat"
)

const (
	openCodeGoOpenAIUpstream    = "https://opencode.ai/inference/go/openai"
	openCodeGoAnthropicUpstream = "https://opencode.ai/inference/go/anthropic"
	openCodeGoGeminiUpstream    = "https://opencode.ai/inference/go/google"
)

var (
	recordTraceIDRe    = regexp.MustCompile(`\b(?:gw-[A-Za-z0-9_-]{6,}|chatcmpl-[A-Za-z0-9_-]{8,}|msg_[A-Za-z0-9_-]{8,}|resp_[A-Za-z0-9_-]{8,})\b`)
	recordHexIDRe      = regexp.MustCompile(`"id"\s*:\s*"[0-9a-f]{24,}"`)
	recordResponseIDRe = regexp.MustCompile(`"responseId"\s*:\s*"[A-Za-z0-9_-]{12,}"`)
	recordCreatedRe    = regexp.MustCompile(`"(created(?:_at)?|completed_at)"\s*:\s*[0-9]{9,}`)
	recordCreateTimeRe = regexp.MustCompile(`"createTime"\s*:\s*"[0-9]{4}-[0-9]{2}-[0-9]{2}T[^"]+"`)
)

// TestRecordAimockFixtures refreshes real upstream recordings under
// testdata/aimock/recorded/ by running tiny prompts through aimock --record
// pointed at OpenCode Go native protocol endpoints. The API key is read only
// from OPENCODE_GO_API_KEY, forwarded to upstream, and verified never persisted.
func TestRecordAimockFixtures(t *testing.T) {
	apiKey := strings.TrimSpace(os.Getenv("OPENCODE_GO_API_KEY"))
	if apiKey == "" {
		t.Skip("OPENCODE_GO_API_KEY not set; skipping live aimock recording")
	}

	tmpDir := t.TempDir()
	proc, skipReason, err := startAimockRecordServer(tmpDir, []string{
		"--record",
		"--provider-openai", openCodeGoOpenAIUpstream,
		"--provider-anthropic", openCodeGoAnthropicUpstream,
		"--provider-gemini", openCodeGoGeminiUpstream,
		"--upstream-timeout-ms", "90000",
		"--body-timeout-ms", "90000",
	})
	if err != nil {
		t.Fatalf("start aimock record server: %v", err)
	}
	if proc == nil {
		t.Skip(skipReason)
	}
	defer proc.stop()
	t.Logf("recording live fixtures via %s (%s)", proc.baseURL, proc.runner)

	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Minute)
	defer cancel()

	// 1. Anthropic native Messages protocol (claude-haiku-5-5)
	t.Run("anthropic", func(t *testing.T) {
		p := anthropic.New(
			anthropic.WithBaseURL(proc.baseURL+"/v1"),
			anthropic.WithAPIKey(apiKey),
			anthropic.WithSessionHeader(openaicompat.OpenCodeGoSessionHeader),
			anthropic.WithRequestHook(testIDHook("recorded-anthropic", nil)),
		)
		res, err := aisdk.GenerateText(ctx, p.Chat("claude-haiku-5-5"),
			aisdk.WithPrompt("recorded:anthropic-ping Reply with exactly one word: PONG"),
			aisdk.WithMaxOutputTokens(64),
			aisdk.WithMaxRetries(0),
		)
		if err != nil {
			t.Fatalf("anthropic generate record failed: %v", err)
		}
		if !strings.Contains(strings.ToUpper(res.Text), "PONG") {
			t.Fatalf("unexpected anthropic text: %q", res.Text)
		}

		st, err := aisdk.StreamText(ctx, p.Chat("claude-haiku-5-5"),
			aisdk.WithPrompt("recorded:anthropic-stream Reply with: 1,2,3"),
			aisdk.WithMaxOutputTokens(64),
			aisdk.WithMaxRetries(0),
		)
		if err != nil {
			t.Fatalf("anthropic stream record init failed: %v", err)
		}
		defer st.Close()
		sRes, err := st.Result()
		if err != nil {
			t.Fatalf("anthropic stream record failed: %v", err)
		}
		if strings.TrimSpace(sRes.Text) == "" {
			t.Fatal("anthropic stream returned empty text")
		}
	})

	// 2. OpenAI Chat Completions protocol via OpenCode Go inference (glm-5.3)
	t.Run("openai_chat", func(t *testing.T) {
		p := openaicompat.OpenCodeGo(
			openaicompat.WithBaseURL(proc.baseURL+"/v1"),
			openaicompat.WithAPIKey(apiKey),
			openaicompat.WithRequestHook(testIDHook("recorded-openai-chat", nil)),
		)
		res, err := aisdk.GenerateText(ctx, p.Chat("glm-5.3"),
			aisdk.WithPrompt("recorded:chat-ping Reply with exactly one word: PONG"),
			aisdk.WithMaxOutputTokens(256),
			aisdk.WithMaxRetries(0),
		)
		if err != nil {
			t.Fatalf("openai_chat record failed: %v", err)
		}
		if !strings.Contains(strings.ToUpper(res.Text), "PONG") {
			t.Fatalf("unexpected openai_chat text: %q", res.Text)
		}
	})

	// 3. OpenAI Responses protocol (gpt-5.6-luna)
	t.Run("openai_responses", func(t *testing.T) {
		p := openai.New(
			openai.WithBaseURL(proc.baseURL+"/v1"),
			openai.WithAPIKey(apiKey),
			openai.WithSessionHeader(openaicompat.OpenCodeGoSessionHeader),
			openai.WithRequestHook(testIDHook("recorded-openai-responses", nil)),
		)
		res, err := aisdk.GenerateText(ctx, p.Responses("gpt-5.6-luna"),
			aisdk.WithPrompt("recorded:responses-ping Reply with exactly one word: PONG"),
			aisdk.WithMaxOutputTokens(256),
			aisdk.WithMaxRetries(0),
		)
		if err != nil {
			t.Fatalf("openai_responses record failed: %v", err)
		}
		if !strings.Contains(strings.ToUpper(res.Text), "PONG") {
			t.Fatalf("unexpected openai_responses text: %q", res.Text)
		}
	})

	// 4. Gemini GenerateContent protocol (gemini-4-argon)
	t.Run("gemini", func(t *testing.T) {
		p := gemini.New(
			gemini.WithBaseURL(proc.baseURL+"/v1beta"),
			gemini.WithAPIKey(apiKey),
			gemini.WithSessionHeader(openaicompat.OpenCodeGoSessionHeader),
			gemini.WithRequestHook(testIDHook("recorded-gemini", nil)),
		)
		res, err := aisdk.GenerateText(ctx, p.Chat("gemini-4-argon"),
			aisdk.WithPrompt("recorded:gemini-ping Reply with exactly one word: PONG"),
			aisdk.WithMaxOutputTokens(256),
			aisdk.WithMaxRetries(0),
		)
		if err != nil {
			t.Fatalf("gemini record failed: %v", err)
		}
		if !strings.Contains(strings.ToUpper(res.Text), "PONG") {
			t.Fatalf("unexpected gemini text: %q", res.Text)
		}
	})

	if t.Failed() {
		t.Fatal("aborting fixture save because one or more live recordings failed")
	}

	outDir, err := filepath.Abs(filepath.Join("..", "..", "testdata", "aimock", "recorded"))
	if err != nil {
		t.Fatalf("resolve recorded dir: %v", err)
	}
	if err := os.MkdirAll(outDir, 0o755); err != nil {
		t.Fatalf("mkdir recorded dir: %v", err)
	}

	slugToFile := map[string]string{
		"recorded-anthropic":        "anthropic.json",
		"recorded-openai-chat":      "openai_chat.json",
		"recorded-openai-responses": "openai_responses.json",
		"recorded-gemini":           "gemini.json",
	}

	written := 0
	for slug, outName := range slugToFile {
		slugDir := filepath.Join(tmpDir, slug)
		entries, err := os.ReadDir(slugDir)
		if err != nil {
			t.Fatalf("read recorded subdir %s: %v", slug, err)
		}
		var merged []json.RawMessage
		for _, e := range entries {
			if e.IsDir() || !strings.HasSuffix(e.Name(), ".json") {
				continue
			}
			raw, err := os.ReadFile(filepath.Join(slugDir, e.Name()))
			if err != nil {
				t.Fatalf("read %s: %v", e.Name(), err)
			}
			if strings.Contains(string(raw), apiKey) {
				t.Fatalf("SECURITY VIOLATION: aimock persisted API key into %s", e.Name())
			}
			sanitized := sanitizeRecordedFixtureJSON(raw)
			if strings.Contains(string(sanitized), apiKey) {
				t.Fatalf("SECURITY VIOLATION: sanitized fixture still contains API key")
			}
			var file struct {
				Fixtures []json.RawMessage `json:"fixtures"`
			}
			if err := json.Unmarshal(sanitized, &file); err != nil {
				t.Fatalf("decode recorded file %s: %v", e.Name(), err)
			}
			merged = append(merged, file.Fixtures...)
		}
		if len(merged) == 0 {
			t.Fatalf("no recorded fixtures captured for %s", slug)
		}
		doc := struct {
			Fixtures []json.RawMessage `json:"fixtures"`
		}{Fixtures: merged}
		pretty, err := json.MarshalIndent(doc, "", "  ")
		if err != nil {
			t.Fatalf("marshal %s: %v", outName, err)
		}
		pretty = append(pretty, '\n')
		dest := filepath.Join(outDir, outName)
		if err := os.WriteFile(dest, pretty, 0o644); err != nil {
			t.Fatalf("write %s: %v", dest, err)
		}
		t.Logf("saved %d sanitized real fixture(s) -> %s", len(merged), dest)
		written++
	}
	if written != len(slugToFile) {
		t.Fatalf("written=%d, want %d", written, len(slugToFile))
	}
}

func sanitizeRecordedFixtureJSON(raw []byte) []byte {
	s := string(raw)
	s = recordTraceIDRe.ReplaceAllString(s, "REDACTED")
	s = recordHexIDRe.ReplaceAllString(s, `"id":"REDACTED"`)
	s = recordResponseIDRe.ReplaceAllString(s, `"responseId":"REDACTED"`)
	s = recordCreatedRe.ReplaceAllString(s, `"$1":0`)
	s = recordCreateTimeRe.ReplaceAllString(s, `"createTime":"1970-01-01T00:00:00Z"`)
	return []byte(s)
}
