package aisdk_test

import (
	"encoding/json"
	"go/ast"
	"go/parser"
	"go/token"
	"io/fs"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"testing"

	"github.com/signalridge/aisdk-go/internal/httpx"
)

// TestHardRuleNoGetenvInLibraryCode statically enforces the hard rule that
// library code never calls os.Getenv, os.LookupEnv, or os.Environ.
// Only integration test files explicitly tagged `//go:build live` or
// `//go:build aimock` (`_test.go`) may read environment variables.
func TestHardRuleNoGetenvInLibraryCode(t *testing.T) {
	fset := token.NewFileSet()
	err := filepath.WalkDir(".", func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if d.IsDir() {
			if d.Name() == ".git" || d.Name() == "testdata" {
				return filepath.SkipDir
			}
			return nil
		}
		if !strings.HasSuffix(path, ".go") {
			return nil
		}
		src, err := os.ReadFile(path)
		if err != nil {
			return err
		}
		hdr := string(src[:min(256, len(src))])
		if strings.Contains(hdr, "//go:build live") {
			return nil
		}
		if strings.HasSuffix(path, "_test.go") && strings.Contains(hdr, "//go:build aimock") {
			return nil
		}
		file, err := parser.ParseFile(fset, path, src, 0)
		if err != nil {
			t.Fatalf("parse %s: %v", path, err)
		}
		ast.Inspect(file, func(n ast.Node) bool {
			sel, ok := n.(*ast.SelectorExpr)
			if !ok {
				return true
			}
			ident, ok := sel.X.(*ast.Ident)
			if !ok || ident.Name != "os" {
				return true
			}
			switch sel.Sel.Name {
			case "Getenv", "LookupEnv", "Environ":
				t.Errorf("hard rule violation: %s calls os.%s", path, sel.Sel.Name)
			}
			return true
		})
		return nil
	})
	if err != nil {
		t.Fatalf("walk failed: %v", err)
	}
}

// TestHardRuleNoProxyFromEnvironment verifies that library code never references
// http.ProxyFromEnvironment and that the default HTTP transport sets Proxy == nil
// and ignores HTTP_PROXY / HTTPS_PROXY environment variables.
func TestHardRuleNoProxyFromEnvironment(t *testing.T) {
	fset := token.NewFileSet()
	err := filepath.WalkDir(".", func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if d.IsDir() {
			if d.Name() == ".git" || d.Name() == "testdata" {
				return filepath.SkipDir
			}
			return nil
		}
		if !strings.HasSuffix(path, ".go") || strings.HasSuffix(path, "_test.go") {
			return nil
		}
		src, err := os.ReadFile(path)
		if err != nil {
			return err
		}
		if strings.Contains(string(src[:min(256, len(src))]), "//go:build live") {
			return nil
		}
		file, err := parser.ParseFile(fset, path, src, 0)
		if err != nil {
			t.Fatalf("parse %s: %v", path, err)
		}
		ast.Inspect(file, func(n ast.Node) bool {
			sel, ok := n.(*ast.SelectorExpr)
			if !ok {
				return true
			}
			ident, ok := sel.X.(*ast.Ident)
			if !ok || ident.Name != "http" {
				return true
			}
			if sel.Sel.Name == "ProxyFromEnvironment" {
				t.Errorf("hard rule violation: %s references http.ProxyFromEnvironment", path)
			}
			return true
		})
		return nil
	})
	if err != nil {
		t.Fatalf("walk failed: %v", err)
	}

	// Runtime check: DefaultHTTPClient transport must have Proxy == nil and ignore HTTP_PROXY.
	hc := httpx.DefaultHTTPClient()
	tr, ok := hc.Transport.(*http.Transport)
	if !ok {
		t.Fatalf("DefaultHTTPClient().Transport = %T, want *http.Transport", hc.Transport)
	}
	if tr.Proxy != nil {
		t.Fatal("DefaultHTTPClient().Transport.Proxy must be nil (no environment proxy reads)")
	}

	proxyHits := 0
	proxySrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		proxyHits++
		w.WriteHeader(http.StatusBadGateway)
	}))
	defer proxySrv.Close()

	targetHits := 0
	targetSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		targetHits++
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte(`{"ok":true}`))
	}))
	defer targetSrv.Close()

	t.Setenv("HTTP_PROXY", proxySrv.URL)
	t.Setenv("HTTPS_PROXY", proxySrv.URL)
	t.Setenv("NO_PROXY", "")

	resp, err := hc.Get(targetSrv.URL)
	if err != nil {
		t.Fatalf("DefaultHTTPClient GET failed: %v", err)
	}
	_ = resp.Body.Close()
	if proxyHits != 0 {
		t.Fatalf("DefaultHTTPClient sent %d requests to HTTP_PROXY, want 0", proxyHits)
	}
	if targetHits != 1 {
		t.Fatalf("DefaultHTTPClient sent %d requests to target, want 1", targetHits)
	}
}

// TestNoSecretsInTestdata scans committed cassettes and aimock fixtures for
// leaked credentials, cookies, or traceable IDs.
func TestNoSecretsInTestdata(t *testing.T) {
	if _, err := os.Stat("testdata"); os.IsNotExist(err) {
		return
	}
	err := filepath.WalkDir("testdata", func(path string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			return err
		}
		data, err := os.ReadFile(path)
		if err != nil {
			return err
		}
		for _, finding := range scanTestdataHygiene(filepath.ToSlash(path), data) {
			t.Errorf("%s: %s", path, finding)
		}
		return nil
	})
	if err != nil {
		t.Fatalf("walk testdata failed: %v", err)
	}
}

var (
	hygieneJWTRe        = regexp.MustCompile(`\beyJ[A-Za-z0-9_-]{8,}\.[A-Za-z0-9_-]{8,}\.[A-Za-z0-9_-]{8,}\b`)
	hygieneQueryKeyRe   = regexp.MustCompile(`(?i)[?&](?:key|api_key|apikey|token)=([^&#"\s]+)`)
	hygieneCookieHeader = map[string]bool{
		"cookie":     true,
		"set-cookie": true,
	}
	hygieneAuthHeader = map[string]bool{
		"authorization":       true,
		"proxy-authorization": true,
		"x-api-key":           true,
		"x-goog-api-key":      true,
		"api-key":             true,
		"xi-api-key":          true,
	}
	hygieneTraceHeader = map[string]bool{
		"cf-ray":                    true,
		"cf-placement":              true,
		"x-opencode-log-id":         true,
		"x-opencode-session":        true,
		"x-request-id":              true,
		"request-id":                true,
		"x-trace-id":                true,
		"traceparent":               true,
		"tracestate":                true,
		"x-amzn-requestid":          true,
		"x-amz-request-id":          true,
		"x-cloud-trace-context":     true,
		"x-correlation-id":          true,
		"anthropic-organization-id": true,
		"openai-organization":       true,
		"openai-project":            true,
	}
)

func isRedactedPlaceholder(v string) bool {
	trimmed := strings.TrimSpace(v)
	if trimmed == "" || trimmed == "REDACTED" || trimmed == "[REDACTED]" {
		return true
	}
	if strings.HasPrefix(trimmed, "Bearer ") {
		rest := strings.TrimSpace(strings.TrimPrefix(trimmed, "Bearer "))
		return rest == "REDACTED" || rest == "[REDACTED]"
	}
	return false
}

func scanTestdataHygiene(path string, data []byte) []string {
	var findings []string
	s := string(data)

	forbidden := []string{"sk-ant-", "sk-proj-", "AIzaSy", "jina_", "ghp_", "github_pat_", "AKIA", "xoxb-", "xoxp-"}
	for _, pat := range forbidden {
		if strings.Contains(s, pat) {
			findings = append(findings, "potential leaked secret pattern "+pat)
		}
	}
	if m := hygieneJWTRe.FindString(s); m != "" {
		findings = append(findings, "potential leaked JWT token")
	}

	// Check short key prefixes ("sk-", "pa-") at non-identifier boundaries so words like "task-" or "alpha-" don't false-positive.
	for _, pat := range []string{"sk-", "pa-"} {
		for off := 0; off < len(s); {
			idx := strings.Index(s[off:], pat)
			if idx < 0 {
				break
			}
			pos := off + idx
			if pos == 0 || !isIdentChar(s[pos-1]) {
				findings = append(findings, "potential leaked secret pattern "+pat)
				break
			}
			off = pos + len(pat)
		}
	}

	if strings.Contains(s, "Bearer ") {
		for off := 0; off < len(s); {
			idx := strings.Index(s[off:], "Bearer ")
			if idx < 0 {
				break
			}
			rest := s[off+idx+len("Bearer "):]
			if !strings.HasPrefix(rest, "REDACTED") && !strings.HasPrefix(rest, "[REDACTED]") {
				findings = append(findings, "potential unredacted Bearer token")
				break
			}
			off += idx + len("Bearer ")
		}
	}

	for _, m := range hygieneQueryKeyRe.FindAllStringSubmatch(s, -1) {
		if !isRedactedPlaceholder(m[1]) {
			findings = append(findings, "unredacted sensitive query parameter "+m[0])
		}
	}

	if !strings.HasSuffix(path, ".json") {
		return findings
	}

	// Inspect JSON structure for unredacted credentials, cookies, and traceable headers/IDs.
	var doc any
	if err := json.Unmarshal(data, &doc); err == nil {
		scanJSONHygiene(path, doc, &findings)
	}

	// Check raw JSON text for leaked provider trace IDs across cassettes and aimock fixtures.
	if strings.HasPrefix(path, "testdata/cassettes/") || strings.HasPrefix(path, "testdata/aimock/") {
		isLiveOrRecorded := strings.Contains(filepath.Base(path), "live_") || strings.Contains(path, "testdata/aimock/recorded/")
		checkPath := path
		if isLiveOrRecorded && !strings.Contains(filepath.Base(path), "live_") {
			checkPath = "live_" + filepath.Base(path)
		}
		findings = append(findings, findLeakedBodyTraceIDs(checkPath, s)...)
	}

	return findings
}

func scanJSONHygiene(path string, node any, findings *[]string) {
	switch v := node.(type) {
	case map[string]any:
		for k, val := range v {
			lower := strings.ToLower(k)
			if hygieneCookieHeader[lower] {
				checkRedactedJSONValue(lower, "cookie", val, findings)
			} else if hygieneAuthHeader[lower] {
				checkRedactedJSONValue(lower, "credential", val, findings)
			} else if hygieneTraceHeader[lower] {
				checkRedactedJSONValue(lower, "traceable header", val, findings)
			}
			scanJSONHygiene(path, val, findings)
		}
	case []any:
		for _, item := range v {
			scanJSONHygiene(path, item, findings)
		}
	}
}

func checkRedactedJSONValue(key, kind string, val any, findings *[]string) {
	switch tv := val.(type) {
	case string:
		if !isRedactedPlaceholder(tv) {
			*findings = append(*findings, "unredacted "+kind+" "+key)
		}
	case []any:
		for _, item := range tv {
			if s, ok := item.(string); ok && !isRedactedPlaceholder(s) {
				*findings = append(*findings, "unredacted "+kind+" "+key)
			}
		}
	}
}

// TestNoPersonalPathsOrTraceIDs verifies that git-tracked repository files contain
// no personal home paths or internal project references, and that committed VCR
// cassettes contain no unredacted request/trace/session headers or live response-body
// IDs (gw-..., chatcmpl-..., msg_...) and timestamps.
func TestNoPersonalPathsOrTraceIDs(t *testing.T) {
	forbiddenBrand := "arm" + "ari"
	forbiddenHomeMac := "/Users" + "/"
	forbiddenHomeLinux := "/home" + "/"

	tracked := gitTrackedFiles(t)
	for _, path := range tracked {
		data, err := os.ReadFile(path)
		if err != nil {
			t.Fatalf("read tracked file %s: %v", path, err)
		}
		s := string(data)
		lower := strings.ToLower(s)
		if strings.Contains(lower, forbiddenBrand) {
			t.Errorf("forbidden project reference found in %s", path)
		}
		if strings.Contains(s, forbiddenHomeMac) || strings.Contains(s, forbiddenHomeLinux) {
			t.Errorf("personal home path found in %s", path)
		}
	}

	traceHeaders := map[string]bool{
		"cf-ray":                    true,
		"cf-placement":              true,
		"x-opencode-log-id":         true,
		"x-opencode-session":        true,
		"x-request-id":              true,
		"request-id":                true,
		"x-trace-id":                true,
		"traceparent":               true,
		"tracestate":                true,
		"x-amzn-requestid":          true,
		"x-amz-request-id":          true,
		"x-cloud-trace-context":     true,
		"x-correlation-id":          true,
		"anthropic-organization-id": true,
		"openai-organization":       true,
		"openai-project":            true,
	}

	for _, path := range tracked {
		if !strings.HasPrefix(path, "testdata/cassettes/") || !strings.HasSuffix(path, ".json") {
			continue
		}
		data, err := os.ReadFile(path)
		if err != nil {
			t.Fatalf("read cassette %s: %v", path, err)
		}
		var cas struct {
			Interactions []struct {
				Request struct {
					Headers map[string][]string `json:"headers"`
				} `json:"request"`
				Response struct {
					Headers map[string][]string `json:"headers"`
					Body    string              `json:"body"`
				} `json:"response"`
			} `json:"interactions"`
		}
		if err := json.Unmarshal(data, &cas); err != nil {
			t.Fatalf("parse cassette %s: %v", path, err)
		}
		checkHeaders := func(side string, hdrs map[string][]string) {
			for k, vals := range hdrs {
				if !traceHeaders[strings.ToLower(k)] {
					continue
				}
				for _, v := range vals {
					if v != "REDACTED" {
						t.Errorf("%s (%s): unredacted trace/request header %s=%q", path, side, k, v)
					}
				}
			}
		}
		for _, inter := range cas.Interactions {
			checkHeaders("request", inter.Request.Headers)
			checkHeaders("response", inter.Response.Headers)
			for _, finding := range findLeakedBodyTraceIDs(path, inter.Response.Body) {
				t.Errorf("%s (response body): %s", path, finding)
			}
		}
	}
}

var (
	bodyLeakIDRe         = regexp.MustCompile(`\b(?:gw-[A-Za-z0-9_-]{6,}|chatcmpl-[A-Za-z0-9_-]{8,}|msg_[A-Za-z0-9_-]{8,}|resp_[A-Za-z0-9_-]{8,})\b`)
	bodyLeakHexIDRe      = regexp.MustCompile(`"id"\s*:\s*"[0-9a-f]{24,}"`)
	bodyLeakResponseIDRe = regexp.MustCompile(`"responseId"\s*:\s*"[A-Za-z0-9_-]{12,}"`)
	bodyLeakCreatedRe    = regexp.MustCompile(`"(created(?:_at)?|completed_at)"\s*:\s*([0-9]{9,})`)
	bodyLeakCreateTimeRe = regexp.MustCompile(`"createTime"\s*:\s*"(20[0-9]{2}-[0-9]{2}-[0-9]{2}T[^"]+)"`)
)

func findLeakedBodyTraceIDs(path, body string) []string {
	var findings []string
	if m := bodyLeakIDRe.FindString(body); m != "" {
		findings = append(findings, "unredacted response-body ID "+m)
	}
	if strings.Contains(filepath.Base(path), "live_") {
		if m := bodyLeakHexIDRe.FindString(body); m != "" {
			findings = append(findings, "unredacted live hex ID "+m)
		}
		if m := bodyLeakResponseIDRe.FindString(body); m != "" {
			findings = append(findings, "unredacted live responseId "+m)
		}
		if m := bodyLeakCreatedRe.FindString(body); m != "" {
			findings = append(findings, "unredacted live timestamp "+m)
		}
		if m := bodyLeakCreateTimeRe.FindString(body); m != "" {
			findings = append(findings, "unredacted live createTime "+m)
		}
	}
	return findings
}

func gitTrackedFiles(t *testing.T) []string {
	t.Helper()
	if _, statErr := os.Stat(".git"); statErr == nil {
		cmd := exec.Command("git", "ls-files", "-z")
		if out, err := cmd.Output(); err == nil {
			rawParts := strings.Split(string(out), "\x00")
			files := make([]string, 0, len(rawParts))
			for _, p := range rawParts {
				if p != "" {
					files = append(files, p)
				}
			}
			return files
		}
	}
	// Fallback for exported source trees without .git metadata.
	var files []string
	walkErr := filepath.WalkDir(".", func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if d.IsDir() {
			if d.Name() == ".git" {
				return filepath.SkipDir
			}
			return nil
		}
		files = append(files, filepath.ToSlash(path))
		return nil
	})
	if walkErr != nil {
		t.Fatalf("walk failed: %v", walkErr)
	}
	return files
}

func hasGitTrackedFiles(t *testing.T) bool {
	t.Helper()
	if _, err := os.Stat(".git"); err != nil {
		return false
	}
	return exec.Command("git", "ls-files", "-z").Run() == nil
}

func TestCassetteBodyTraceIDScannerAndGitTrackedScope(t *testing.T) {
	// Unredacted response-body IDs and live timestamps must be flagged.
	cases := []struct {
		name string
		path string
		body string
	}{
		{"gw id", "testdata/cassettes/openaicompat/live_a.json", `{"id":"gw-ec357c6dc14-3830c78"}`},
		{"chatcmpl id", "testdata/cassettes/openai/live_a.json", `{"id":"chatcmpl-9AbCdEfGhIjKlMnO"}`},
		{"msg id", "testdata/cassettes/anthropic/live_a.json", `{"id":"msg_01XFDUDYJgAACzvnptvVoYEL"}`},
		{"live created timestamp", "testdata/cassettes/openaicompat/live_a.json", `{"id":"REDACTED","created":1796561571}`},
	}
	for _, tc := range cases {
		if findings := findLeakedBodyTraceIDs(tc.path, tc.body); len(findings) == 0 {
			t.Errorf("%s: expected leak finding, got none", tc.name)
		}
	}
	if findings := findLeakedBodyTraceIDs("testdata/cassettes/openaicompat/live_a.json", `{"id":"REDACTED","created":0}`); len(findings) != 0 {
		t.Errorf("redacted live body flagged unexpectedly: %v", findings)
	}

	// Hygiene scanner must catch credentials, cookies, and traceable headers/IDs across cassettes and aimock fixtures.
	hygieneCases := []struct {
		name    string
		path    string
		payload string
	}{
		{"cookie header", "testdata/cassettes/openai/a.json", `{"headers":{"Set-Cookie":["sid=abc123; HttpOnly"]}}`},
		{"request cookie", "testdata/aimock/recorded/a.json", `{"headers":{"Cookie":"session=xyz"}}`},
		{"unredacted api key header", "testdata/cassettes/anthropic/a.json", `{"headers":{"x-api-key":["real-key-value"]}}`},
		{"unredacted trace header", "testdata/cassettes/openai/a.json", `{"headers":{"cf-ray":["9123abc-NRT"]}}`},
		{"unredacted recorded fixture id", "testdata/aimock/recorded/anthropic.json", `{"fixtures":[{"response":{"id":"msg_01XFDUDYJgAACzvnptvVoYEL","content":"PONG"}}]}`},
		{"unredacted recorded created ts", "testdata/aimock/recorded/openai_chat.json", `{"fixtures":[{"response":{"created":1796561571,"content":"PONG"}}]}`},
		{"query string api key", "testdata/cassettes/gemini/a.json", `{"url":"https://example.com/v1beta/models/m:generateContent?key=secret123"}`},
	}
	for _, tc := range hygieneCases {
		if findings := scanTestdataHygiene(tc.path, []byte(tc.payload)); len(findings) == 0 {
			t.Errorf("hygiene %s: expected violation finding, got none", tc.name)
		}
	}
	cleanPayload := `{"headers":{"Authorization":["Bearer REDACTED"],"Set-Cookie":["REDACTED"],"X-Request-Id":["REDACTED"]},"fixtures":[{"response":{"id":"REDACTED","created":0,"content":"PONG"}}]}`
	if findings := scanTestdataHygiene("testdata/aimock/recorded/clean.json", []byte(cleanPayload)); len(findings) != 0 {
		t.Errorf("clean redacted payload flagged unexpectedly: %v", findings)
	}

	// Verify gitTrackedFiles skips untracked files even if present on disk.
	t.Run("untracked_file_skipped", func(t *testing.T) {
		if !hasGitTrackedFiles(t) {
			t.Skip("git unavailable or .git absent; skipping untracked-file assertion")
		}
		untracked := filepath.Join("testdata", ".tmp_untracked_compliance_check")
		if err := os.WriteFile(untracked, []byte("/"+"Users/fake/"+"arm"+"ari"), 0o644); err != nil {
			t.Fatalf("write temp untracked file: %v", err)
		}
		defer os.Remove(untracked)

		for _, f := range gitTrackedFiles(t) {
			if f == filepath.ToSlash(untracked) {
				t.Fatalf("gitTrackedFiles included untracked file %s", untracked)
			}
		}
	})
}

// TestDocsAndCommentsHygiene ensures all tracked Go and Markdown files remain
// free of internal review jargon and legacy spec-version, finish-reason, or Go-version tokens.
func TestDocsAndCommentsHygiene(t *testing.T) {
	staleLiteralTokens := []string{
		"MUST-" + "FIX",
		"SHOULD-" + "FIX",
		"Orchestrator " + "Review",
		"SpecVersion" + "V" + "3",
		"LanguageModel" + "V" + "3",
		"EmbeddingModel" + "V" + "3",
		"RerankingModel" + "V" + "3",
		"FinishReason" + "Unknown",
	}
	staleSpecVerWordRe := regexp.MustCompile(`\b` + "V" + `3\b`)
	staleGo123Re := regexp.MustCompile(`(?i)\bgo\s+1\.` + `23\b`)
	staleMDUnknownFinishRe := regexp.MustCompile("(?i)(?:`\"?" + "unknown" + "\"?`|finish(?:_reason|reason)[^\\n]*\\b" + "unknown" + "\\b)")

	for _, path := range gitTrackedFiles(t) {
		isGo := strings.HasSuffix(path, ".go")
		isMD := strings.HasSuffix(path, ".md")
		if !isGo && !isMD {
			continue
		}
		raw, err := os.ReadFile(path)
		if err != nil {
			t.Fatalf("read %s: %v", path, err)
		}
		s := string(raw)
		for _, tok := range staleLiteralTokens {
			if strings.Contains(s, tok) {
				t.Errorf("%s contains stale/jargon token %q", path, tok)
			}
		}
		if m := staleSpecVerWordRe.FindString(s); m != "" {
			t.Errorf("%s contains stale spec-version token %q", path, m)
		}
		if m := staleGo123Re.FindString(s); m != "" {
			t.Errorf("%s contains stale Go version token %q", path, m)
		}
		if isMD {
			if m := staleMDUnknownFinishRe.FindString(s); m != "" {
				t.Errorf("%s contains stale finish-reason token %q", path, m)
			}
		}
	}

	for _, docPath := range []string{"docs/design.md", "docs/report.md", "docs/structure.md"} {
		raw, err := os.ReadFile(docPath)
		if err != nil {
			t.Fatalf("read %s: %v", docPath, err)
		}
		s := string(raw)
		if !strings.Contains(s, "1.26") {
			t.Errorf("%s does not reference Go 1.26", docPath)
		}
		if !strings.Contains(s, "V4") {
			t.Errorf("%s does not reference V4", docPath)
		}
	}
}

// TestReleasePleaseTracksVersionConstant verifies that release-please-config.json
// tracks internal/httpx/client.go in extra-files and that the Version constant
// carries the x-release-please-version marker.
func TestReleasePleaseTracksVersionConstant(t *testing.T) {
	cfgRaw, err := os.ReadFile("release-please-config.json")
	if err != nil {
		t.Fatalf("read release-please-config.json: %v", err)
	}
	var cfg struct {
		Packages map[string]struct {
			ExtraFiles []struct {
				Type string `json:"type"`
				Path string `json:"path"`
			} `json:"extra-files"`
		} `json:"packages"`
	}
	if err := json.Unmarshal(cfgRaw, &cfg); err != nil {
		t.Fatalf("parse release-please-config.json: %v", err)
	}
	found := false
	for _, ef := range cfg.Packages["."].ExtraFiles {
		if ef.Path == "internal/httpx/client.go" && ef.Type == "generic" {
			found = true
			break
		}
	}
	if !found {
		t.Fatal("release-please-config.json extra-files must include generic internal/httpx/client.go")
	}

	clientSrc, err := os.ReadFile("internal/httpx/client.go")
	if err != nil {
		t.Fatalf("read internal/httpx/client.go: %v", err)
	}
	hasMarker := false
	for _, line := range strings.Split(string(clientSrc), "\n") {
		if strings.Contains(line, "Version") && strings.Contains(line, "x-release-please-version") {
			hasMarker = true
			break
		}
	}
	if !hasMarker {
		t.Fatal("internal/httpx/client.go Version constant must carry x-release-please-version marker")
	}
}

// TestCIWorkflowHardeningAndGoVersionPolicy verifies SHA-pinned CI actions across
// all GitHub workflows and the Go version support policy (go 1.26 + CI matrix 1.26.x / 1.27.x).
func TestCIWorkflowHardeningAndGoVersionPolicy(t *testing.T) {
	goMod, err := os.ReadFile("go.mod")
	if err != nil {
		t.Fatalf("read go.mod: %v", err)
	}
	if !strings.Contains(string(goMod), "\ngo 1.26\n") && !strings.HasSuffix(strings.TrimSpace(string(goMod)), "go 1.26") {
		t.Errorf("go.mod must declare 'go 1.26', got:\n%s", string(goMod))
	}

	ciRaw, err := os.ReadFile(".github/workflows/ci.yml")
	if err != nil {
		t.Fatalf("read ci.yml: %v", err)
	}
	ci := string(ciRaw)
	for _, want := range []string{
		"1.26.x",
		"1.27.x",
		"oven-sh/setup-bun@0c5077e51419868618aeaa5fe8019c62421857d6",
	} {
		if !strings.Contains(ci, want) {
			t.Errorf(".github/workflows/ci.yml missing %q", want)
		}
	}

	usesRe := regexp.MustCompile(`uses:\s*([^\s#]+)`)
	shaRe := regexp.MustCompile(`@[0-9a-f]{40}$`)
	workflows, err := filepath.Glob(".github/workflows/*.y*ml")
	if err != nil || len(workflows) == 0 {
		t.Fatalf("glob workflows: files=%v err=%v", workflows, err)
	}
	for _, wf := range workflows {
		raw, err := os.ReadFile(wf)
		if err != nil {
			t.Fatalf("read %s: %v", wf, err)
		}
		for _, m := range usesRe.FindAllStringSubmatch(string(raw), -1) {
			ref := m[1]
			if !shaRe.MatchString(ref) {
				t.Errorf("%s action %q is not pinned to a 40-char commit SHA", wf, ref)
			}
		}
	}
}

func isIdentChar(b byte) bool {
	return (b >= 'a' && b <= 'z') || (b >= 'A' && b <= 'Z') || (b >= '0' && b <= '9') || b == '_'
}

// TestNoInternalTypesInExportedSignatures verifies that no exported function,
// method, or struct field in any public package exposes a type imported from internal/.
func TestNoInternalTypesInExportedSignatures(t *testing.T) {
	fset := token.NewFileSet()
	err := filepath.WalkDir(".", func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if d.IsDir() {
			switch d.Name() {
			case ".git", "testdata", "internal", "examples":
				return filepath.SkipDir
			}
			return nil
		}
		if !strings.HasSuffix(path, ".go") || strings.HasSuffix(path, "_test.go") {
			return nil
		}
		file, parseErr := parser.ParseFile(fset, path, nil, 0)
		if parseErr != nil {
			t.Fatalf("parse %s: %v", path, parseErr)
		}

		internalAliases := make(map[string]string)
		for _, imp := range file.Imports {
			impPath := strings.Trim(imp.Path.Value, `"`)
			if !strings.Contains(impPath, "/internal/") {
				continue
			}
			alias := filepath.Base(impPath)
			if imp.Name != nil {
				alias = imp.Name.Name
			}
			if alias != "_" && alias != "." {
				internalAliases[alias] = impPath
			}
		}
		if len(internalAliases) == 0 {
			return nil
		}

		checkTypeExpr := func(owner string, expr ast.Expr) {
			if expr == nil {
				return
			}
			ast.Inspect(expr, func(n ast.Node) bool {
				sel, ok := n.(*ast.SelectorExpr)
				if !ok {
					return true
				}
				pkgIdent, ok := sel.X.(*ast.Ident)
				if !ok {
					return true
				}
				if impPath, isInternal := internalAliases[pkgIdent.Name]; isInternal {
					t.Errorf("%s: exported signature %s exposes internal type %s.%s (%s)",
						path, owner, pkgIdent.Name, sel.Sel.Name, impPath)
				}
				return true
			})
		}

		checkFieldList := func(owner string, fl *ast.FieldList) {
			if fl == nil {
				return
			}
			for _, field := range fl.List {
				checkTypeExpr(owner, field.Type)
			}
		}

		for _, decl := range file.Decls {
			switch d := decl.(type) {
			case *ast.FuncDecl:
				if !d.Name.IsExported() {
					continue
				}
				if d.Recv != nil && len(d.Recv.List) > 0 && !isExportedReceiver(d.Recv.List[0].Type) {
					continue
				}
				checkFieldList(d.Name.Name, d.Type.Params)
				checkFieldList(d.Name.Name, d.Type.Results)
			case *ast.GenDecl:
				if d.Tok != token.TYPE {
					continue
				}
				for _, sp := range d.Specs {
					ts, ok := sp.(*ast.TypeSpec)
					if !ok || !ts.Name.IsExported() {
						continue
					}
					if st, ok := ts.Type.(*ast.StructType); ok && st.Fields != nil {
						for _, f := range st.Fields.List {
							exportedField := len(f.Names) == 0
							for _, fn := range f.Names {
								if fn.IsExported() {
									exportedField = true
								}
							}
							if exportedField {
								checkTypeExpr(ts.Name.Name, f.Type)
							}
						}
					} else {
						checkTypeExpr(ts.Name.Name, ts.Type)
					}
				}
			}
		}
		return nil
	})
	if err != nil {
		t.Fatalf("walk failed: %v", err)
	}
}

func isExportedReceiver(expr ast.Expr) bool {
	switch t := expr.(type) {
	case *ast.StarExpr:
		return isExportedReceiver(t.X)
	case *ast.IndexExpr:
		return isExportedReceiver(t.X)
	case *ast.IndexListExpr:
		return isExportedReceiver(t.X)
	case *ast.Ident:
		return t.IsExported()
	default:
		return false
	}
}
