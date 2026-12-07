//go:build aimock

package conformance_test

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

const (
	aimockVersion     = "1.49.3"
	aimockImageDigest = "sha256:efa90eaa041bf4587a5328c70f2ae9c2a6edc267b90ee2c309d37d0ae7c86516"
	aimockDockerImage = "ghcr.io/copilotkit/aimock:" + aimockVersion + "@" + aimockImageDigest
	aimockNPMPackage  = "@copilotkit/aimock@" + aimockVersion
	aimockDockerLabel = "aisdk-go-aimock=1"
	aimockPIDLabelKey = "aisdk-go-aimock-pid"
)

// aimockStdinWatchdogJS spawns llmock and terminates it immediately with SIGKILL
// if stdin closes (for example when `go test -timeout` panics and bypasses
// TestMain cleanup) or on SIGTERM/SIGINT.
const aimockStdinWatchdogJS = `
const { spawn } = require("node:child_process");
const child = spawn("llmock", process.argv.slice(1), {
  stdio: ["ignore", "inherit", "inherit"],
  shell: process.platform === "win32",
});
let done = false;
const die = () => {
  if (done) return;
  done = true;
  try { child.kill("SIGKILL"); } catch {}
  process.exit(0);
};
process.stdin.resume();
process.stdin.on("end", die);
process.stdin.on("close", die);
process.on("SIGTERM", die);
process.on("SIGINT", die);
child.on("error", (err) => { console.error(err); process.exit(1); });
child.on("exit", (code) => { done = true; process.exit(code ?? 0); });
`

var (
	aimockBaseURL    string
	aimockRunner     string
	aimockSkipReason string
)

type aimockProcess struct {
	baseURL string
	runner  string
	stop    func()
}

func TestMain(m *testing.M) {
	fixturesDir, err := filepath.Abs(filepath.Join("..", "..", "testdata", "aimock"))
	if err != nil {
		fmt.Fprintf(os.Stderr, "conformance: resolve fixtures dir: %v\n", err)
		os.Exit(1)
	}

	if dockerPath, err := exec.LookPath("docker"); err == nil && dockerDaemonReady(dockerPath) {
		sweepStaleDockerContainers(dockerPath)
	}

	proc, skipReason, err := startAimockServer(fixturesDir, nil)
	if err != nil {
		fmt.Fprintf(os.Stderr, "conformance: failed to start aimock: %v\n", err)
		os.Exit(1)
	}
	if proc != nil {
		aimockBaseURL = proc.baseURL
		aimockRunner = proc.runner
		defer proc.stop()
	} else {
		if os.Getenv("CI") != "" || os.Getenv("AIMOCK_REQUIRED") != "" {
			fmt.Fprintf(os.Stderr, "conformance: aimock is required (CI/AIMOCK_REQUIRED set) but unavailable: %s\n", skipReason)
			os.Exit(1)
		}
		aimockSkipReason = skipReason
	}

	code := m.Run()
	if proc != nil {
		proc.stop()
	}
	os.Exit(code)
}

func requireAimock(t *testing.T) string {
	t.Helper()
	if aimockBaseURL == "" {
		t.Skip(aimockSkipReason)
	}
	return aimockBaseURL
}

func startAimockServer(fixturesDir string, extraArgs []string) (*aimockProcess, string, error) {
	return startAimockServerWithMode(fixturesDir, false, extraArgs)
}

func startAimockRecordServer(fixturesDir string, extraArgs []string) (*aimockProcess, string, error) {
	return startAimockServerWithMode(fixturesDir, true, extraArgs)
}

func startAimockServerWithMode(fixturesDir string, writable bool, extraArgs []string) (*aimockProcess, string, error) {
	var reasons []string

	// Prefer Docker when a running Docker daemon is available.
	if dockerPath, err := exec.LookPath("docker"); err == nil {
		if dockerDaemonReady(dockerPath) {
			proc, derr := startAimockDocker(dockerPath, fixturesDir, writable, extraArgs)
			if derr == nil {
				return proc, "", nil
			}
			reasons = append(reasons, fmt.Sprintf("docker failed: %v", derr))
		} else {
			reasons = append(reasons, "docker daemon not running")
		}
	} else {
		reasons = append(reasons, "docker not found")
	}

	// Fall back to pinned npx package.
	if npxPath, err := exec.LookPath("npx"); err == nil {
		proc, nerr := startAimockNPX(npxPath, fixturesDir, extraArgs)
		if nerr == nil {
			return proc, "", nil
		}
		reasons = append(reasons, fmt.Sprintf("npx failed: %v", nerr))
	} else {
		reasons = append(reasons, "npx not found")
	}

	return nil, "skipping aimock conformance suite (" + strings.Join(reasons, "; ") + ")", nil
}

func dockerDaemonReady(dockerPath string) bool {
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, dockerPath, "info", "--format", "{{.ServerVersion}}")
	return cmd.Run() == nil
}

// sweepStaleDockerContainers removes any leftover containers created by prior
// aborted test runs whose owning Go test PID is no longer alive.
func sweepStaleDockerContainers(dockerPath string) {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	out, err := exec.CommandContext(ctx, dockerPath,
		"ps", "-a",
		"--filter", "label="+aimockDockerLabel,
		"--format", `{{.ID}} {{.Label "`+aimockPIDLabelKey+`"}}`,
	).Output()
	if err != nil {
		return
	}
	for _, line := range strings.Split(strings.TrimSpace(string(out)), "\n") {
		fields := strings.Fields(line)
		if len(fields) == 0 {
			continue
		}
		cid := fields[0]
		ownerAlive := false
		if len(fields) >= 2 {
			if pid, pErr := strconv.Atoi(fields[1]); pErr == nil && processAlive(pid) {
				ownerAlive = true
			}
		}
		if !ownerAlive {
			rmCtx, rmCancel := context.WithTimeout(context.Background(), 5*time.Second)
			_ = exec.CommandContext(rmCtx, dockerPath, "rm", "-f", cid).Run()
			rmCancel()
		}
	}
}

func pickFreePort() (int, error) {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		return 0, err
	}
	defer ln.Close()
	addr, ok := ln.Addr().(*net.TCPAddr)
	if !ok {
		return 0, fmt.Errorf("unexpected listener addr %T", ln.Addr())
	}
	return addr.Port, nil
}

func startAimockDocker(dockerPath, fixturesDir string, writable bool, extraArgs []string) (*aimockProcess, error) {
	port, err := pickFreePort()
	if err != nil {
		return nil, err
	}
	containerName := fmt.Sprintf("aisdk-go-aimock-%d-%d", os.Getpid(), time.Now().UnixNano())
	portStr := strconv.Itoa(port)
	mountSpec := fixturesDir + ":/fixtures:ro"
	if writable {
		mountSpec = fixturesDir + ":/fixtures"
	}

	args := []string{
		"run", "--rm",
		"--label", aimockDockerLabel,
		"--label", fmt.Sprintf("%s=%d", aimockPIDLabelKey, os.Getpid()),
		"--name", containerName,
		"-p", fmt.Sprintf("127.0.0.1:%s:%s", portStr, portStr),
		"-v", mountSpec,
	}
	if writable {
		args = append(args, dockerUserArgs()...)
	}
	args = append(args,
		aimockDockerImage,
		"-h", "0.0.0.0",
		"-p", portStr,
		"-f", "/fixtures",
		"--misbehavior",
		"--policy", "authErrors=native",
		"--journal-max", "0",
		"--log-level", "warn",
	)
	args = append(args, extraArgs...)

	var stderr bytes.Buffer
	cmd := exec.Command(dockerPath, args...)
	cmd.Stderr = &stderr
	configureCmdProcessGroup(cmd)
	if err := cmd.Start(); err != nil {
		return nil, fmt.Errorf("start docker container: %w", err)
	}

	done := make(chan error, 1)
	go func() { done <- cmd.Wait() }()

	var stopOnce sync.Once
	stop := func() {
		stopOnce.Do(func() {
			rmCtx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
			defer cancel()
			_ = exec.CommandContext(rmCtx, dockerPath, "rm", "-f", containerName).Run()
			killCmdProcessGroup(cmd, done)
		})
	}

	baseURL := "http://127.0.0.1:" + portStr
	if err := waitAimockHealthy(baseURL, done, 45*time.Second); err != nil {
		stop()
		return nil, fmt.Errorf("%w (stderr: %s)", err, strings.TrimSpace(stderr.String()))
	}
	return &aimockProcess{baseURL: baseURL, runner: "docker:" + aimockDockerImage, stop: stop}, nil
}

func startAimockNPX(npxPath, fixturesDir string, extraArgs []string) (*aimockProcess, error) {
	port, err := pickFreePort()
	if err != nil {
		return nil, err
	}
	portStr := strconv.Itoa(port)

	args := []string{
		"-y",
		"-p", aimockNPMPackage,
		"node", "-e", aimockStdinWatchdogJS, "--",
		"-h", "127.0.0.1",
		"-p", portStr,
		"-f", fixturesDir,
		"--misbehavior",
		"--policy", "authErrors=native",
		"--journal-max", "0",
		"--log-level", "warn",
	}
	args = append(args, extraArgs...)

	var stderr bytes.Buffer
	cmd := exec.Command(npxPath, args...)
	cmd.Stderr = &stderr
	configureCmdProcessGroup(cmd)
	stdinPipe, err := cmd.StdinPipe()
	if err != nil {
		return nil, fmt.Errorf("stdin pipe for npx aimock: %w", err)
	}
	if err := cmd.Start(); err != nil {
		_ = stdinPipe.Close()
		return nil, fmt.Errorf("start npx aimock: %w", err)
	}

	done := make(chan error, 1)
	go func() { done <- cmd.Wait() }()

	var stopOnce sync.Once
	stop := func() {
		stopOnce.Do(func() {
			_ = stdinPipe.Close()
			killCmdProcessGroup(cmd, done)
		})
	}

	baseURL := "http://127.0.0.1:" + portStr
	if err := waitAimockHealthy(baseURL, done, 45*time.Second); err != nil {
		stop()
		return nil, fmt.Errorf("%w (stderr: %s)", err, strings.TrimSpace(stderr.String()))
	}
	return &aimockProcess{baseURL: baseURL, runner: "npx:" + aimockNPMPackage, stop: stop}, nil
}

func waitAimockHealthy(baseURL string, exited <-chan error, timeout time.Duration) error {
	client := &http.Client{Timeout: 1 * time.Second}
	deadline := time.Now().Add(timeout)
	for time.Now().Before(deadline) {
		select {
		case err := <-exited:
			return fmt.Errorf("aimock exited before becoming healthy: %v", err)
		default:
		}
		resp, err := client.Get(baseURL + "/__aimock/health")
		if err == nil {
			_, _ = io.Copy(io.Discard, resp.Body)
			_ = resp.Body.Close()
			if resp.StatusCode == http.StatusOK {
				return nil
			}
		}
		time.Sleep(150 * time.Millisecond)
	}
	return fmt.Errorf("timed out waiting for aimock health at %s", baseURL)
}

type journalEntry struct {
	ID       string            `json:"id"`
	Method   string            `json:"method"`
	Path     string            `json:"path"`
	Headers  map[string]string `json:"headers"`
	Body     json.RawMessage   `json:"body"`
	Response struct {
		Status          int    `json:"status"`
		Interrupted     bool   `json:"interrupted"`
		InterruptReason string `json:"interruptReason"`
		ChaosAction     string `json:"chaosAction"`
		Source          string `json:"source"`
		Misbehavior     *struct {
			Applied bool   `json:"applied"`
			Fault   string `json:"fault"`
		} `json:"misbehavior"`
	} `json:"response"`
}

func fetchJournal(t *testing.T, baseURL, testID string) []journalEntry {
	t.Helper()
	client := &http.Client{Timeout: 5 * time.Second}
	u := baseURL + "/__aimock/journal?testId=" + url.QueryEscape(testID)
	resp, err := client.Get(u)
	if err != nil {
		t.Fatalf("GET %s: %v", u, err)
	}
	defer resp.Body.Close()
	data, err := io.ReadAll(resp.Body)
	if err != nil {
		t.Fatalf("read journal body: %v", err)
	}
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("GET %s status %d: %s", u, resp.StatusCode, string(data))
	}
	var entries []journalEntry
	if err := json.Unmarshal(data, &entries); err != nil {
		t.Fatalf("decode journal JSON: %v (raw=%s)", err, string(data))
	}
	return entries
}

// waitJournalInterrupted polls the journal briefly after a client disconnect or
// cancel so aimock has time to observe TCP FIN/RST and mark interrupted=true.
func waitJournalInterrupted(t *testing.T, baseURL, testID string, timeout time.Duration) ([]journalEntry, bool) {
	t.Helper()
	deadline := time.Now().Add(timeout)
	for {
		entries := fetchJournal(t, baseURL, testID)
		for _, e := range entries {
			if e.Response.Interrupted {
				return entries, true
			}
		}
		if time.Now().After(deadline) {
			return entries, false
		}
		time.Sleep(30 * time.Millisecond)
	}
}

type closeTrackingTransport struct {
	base   http.RoundTripper
	opened atomic.Int64
	closed atomic.Int64

	mu      sync.Mutex
	reqBody [][]byte
}

func (tr *closeTrackingTransport) RoundTrip(req *http.Request) (*http.Response, error) {
	if req.Body != nil {
		b, err := io.ReadAll(req.Body)
		_ = req.Body.Close()
		if err != nil {
			return nil, err
		}
		req.Body = io.NopCloser(bytes.NewReader(b))
		tr.mu.Lock()
		tr.reqBody = append(tr.reqBody, b)
		tr.mu.Unlock()
	}

	base := tr.base
	if base == nil {
		base = &http.Transport{Proxy: nil}
	}
	resp, err := base.RoundTrip(req)
	if err != nil {
		return nil, err
	}
	tr.opened.Add(1)
	resp.Body = &trackedReadCloser{
		ReadCloser: resp.Body,
		onClose:    func() { tr.closed.Add(1) },
	}
	return resp, nil
}

func (tr *closeTrackingTransport) requestBodies() [][]byte {
	tr.mu.Lock()
	defer tr.mu.Unlock()
	out := make([][]byte, len(tr.reqBody))
	for i, b := range tr.reqBody {
		out[i] = append([]byte(nil), b...)
	}
	return out
}

type trackedReadCloser struct {
	io.ReadCloser
	once    sync.Once
	onClose func()
}

func (tc *trackedReadCloser) Close() error {
	err := tc.ReadCloser.Close()
	tc.once.Do(func() {
		if tc.onClose != nil {
			tc.onClose()
		}
	})
	return err
}

var (
	recordTraceIDRe    = regexp.MustCompile(`\b(?:gw-[A-Za-z0-9_-]{6,}|chatcmpl-[A-Za-z0-9_-]{8,}|msg_[A-Za-z0-9_-]{8,}|resp_[A-Za-z0-9_-]{8,})\b`)
	recordToolCallIDRe = regexp.MustCompile(`\b(?:call|toolu|fc)_[A-Za-z0-9_-]{6,}\b`)
	recordHexIDStrRe   = regexp.MustCompile(`^[0-9a-f]{24,}$`)
	recordISOTimeRe    = regexp.MustCompile(`^20[0-9]{2}-[0-9]{2}-[0-9]{2}T`)
)

var sensitiveFixtureKeys = map[string]bool{
	"authorization":             true,
	"proxy-authorization":       true,
	"cookie":                    true,
	"set-cookie":                true,
	"x-api-key":                 true,
	"x-goog-api-key":            true,
	"api-key":                   true,
	"xi-api-key":                true,
	"cf-ray":                    true,
	"cf-placement":              true,
	"x-opencode-log-id":         true,
	"x-opencode-session":        true,
	"x-request-id":              true,
	"request-id":                true,
	"x-trace-id":                true,
	"traceparent":               true,
	"tracestate":                true,
	"anthropic-organization-id": true,
	"openai-organization":       true,
	"openai-project":            true,
}

type fixtureSanitizer struct {
	toolIDMap map[string]string
	toolSeq   int
}

func (s *fixtureSanitizer) redactToolID(orig string) string {
	if strings.HasPrefix(orig, "call_redacted_") {
		return orig
	}
	if mapped, ok := s.toolIDMap[orig]; ok {
		return mapped
	}
	s.toolSeq++
	mapped := fmt.Sprintf("call_redacted_%d", s.toolSeq)
	s.toolIDMap[orig] = mapped
	return mapped
}

func (s *fixtureSanitizer) scrubString(val string) string {
	out := recordTraceIDRe.ReplaceAllString(val, "REDACTED")
	out = recordToolCallIDRe.ReplaceAllStringFunc(out, s.redactToolID)
	return out
}

func (s *fixtureSanitizer) walk(node any) any {
	switch v := node.(type) {
	case map[string]any:
		isToolObj := false
		if _, hasName := v["name"]; hasName {
			if _, hasArgs := v["arguments"]; hasArgs {
				isToolObj = true
			} else if _, hasIn := v["input"]; hasIn {
				isToolObj = true
			}
		}
		if typ, ok := v["type"].(string); ok && (typ == "toolCall" || typ == "customToolCall" || typ == "custom") {
			isToolObj = true
		}

		out := make(map[string]any, len(v))
		for k, val := range v {
			lower := strings.ToLower(k)
			if sensitiveFixtureKeys[lower] {
				continue
			}
			switch k {
			case "reasoningSignature":
				if str, ok := val.(string); ok && str != "" {
					out[k] = "REDACTED"
					continue
				}
			case "redactedThinking":
				if arr, ok := val.([]any); ok {
					redacted := make([]any, len(arr))
					for i, item := range arr {
						if str, ok := item.(string); ok && str != "" {
							redacted[i] = "REDACTED"
						} else {
							redacted[i] = item
						}
					}
					out[k] = redacted
					continue
				}
			case "toolCallId":
				if str, ok := val.(string); ok && str != "" {
					out[k] = s.redactToolID(str)
					continue
				}
			case "id":
				if str, ok := val.(string); ok && str != "" {
					if isToolObj || recordToolCallIDRe.MatchString(str) {
						out[k] = s.redactToolID(str)
						continue
					}
					if recordTraceIDRe.MatchString(str) || recordHexIDStrRe.MatchString(str) {
						out[k] = "REDACTED"
						continue
					}
				}
			case "responseId":
				if str, ok := val.(string); ok && len(str) >= 12 {
					out[k] = "REDACTED"
					continue
				}
			case "created", "created_at", "completed_at":
				if num, ok := val.(float64); ok && num >= 1e8 {
					out[k] = 0
					continue
				}
			case "createTime":
				if str, ok := val.(string); ok && recordISOTimeRe.MatchString(str) {
					out[k] = "1970-01-01T00:00:00Z"
					continue
				}
			}
			out[k] = s.walk(val)
		}
		return out
	case []any:
		out := make([]any, len(v))
		for i, item := range v {
			out[i] = s.walk(item)
		}
		return out
	case string:
		return s.scrubString(v)
	default:
		return node
	}
}

// sanitizeRecordedFixtureJSON structurally scrubs upstream traceable IDs,
// tool-call IDs (call_/toolu_/fc_), reasoning signatures, redacted thinking
// blobs, timestamps, and sensitive headers from an aimock recorded fixture.
func sanitizeRecordedFixtureJSON(raw []byte) []byte {
	var doc any
	if err := json.Unmarshal(raw, &doc); err != nil {
		s := &fixtureSanitizer{toolIDMap: make(map[string]string)}
		return []byte(s.scrubString(string(raw)))
	}
	s := &fixtureSanitizer{toolIDMap: make(map[string]string)}
	cleaned := s.walk(doc)
	b, err := json.Marshal(cleaned)
	if err != nil {
		return raw
	}
	return b
}

type recordedSlugSpec struct {
	FileName string
	Upstream string
}

type fixtureProvenance struct {
	Kind       string `json:"kind"`
	Upstream   string `json:"upstream,omitempty"`
	RecordedBy string `json:"recordedBy,omitempty"`
}

// collectRecordedFixtures walks recordRoot recursively for aimock-generated
// *.json fixture files (aimock writes under <recordRoot>/recorded/<testId-slug>/...),
// verifies apiKey never appears in any file, scrubs traceable upstream IDs,
// tool-call IDs, reasoning signatures, redacted thinking payloads, and
// timestamps, and writes deterministic per-protocol fixture files into outDir.
func collectRecordedFixtures(t *testing.T, recordRoot, apiKey string, slugSpecs map[string]recordedSlugSpec, outDir string) int {
	t.Helper()

	bySlug := make(map[string][]json.RawMessage, len(slugSpecs))
	var discovered []string

	err := filepath.WalkDir(recordRoot, func(path string, d os.DirEntry, walkErr error) error {
		if walkErr != nil || d.IsDir() || !strings.HasSuffix(path, ".json") {
			return walkErr
		}
		rel, err := filepath.Rel(recordRoot, path)
		if err != nil {
			return err
		}
		discovered = append(discovered, filepath.ToSlash(rel))

		raw, err := os.ReadFile(path)
		if err != nil {
			return fmt.Errorf("read %s: %w", rel, err)
		}
		if apiKey != "" && strings.Contains(string(raw), apiKey) {
			return fmt.Errorf("SECURITY VIOLATION: aimock persisted API key into %s", rel)
		}
		sanitized := sanitizeRecordedFixtureJSON(raw)
		if apiKey != "" && strings.Contains(string(sanitized), apiKey) {
			return fmt.Errorf("SECURITY VIOLATION: sanitized fixture %s still contains API key", rel)
		}

		var file struct {
			Fixtures []json.RawMessage `json:"fixtures"`
		}
		if err := json.Unmarshal(sanitized, &file); err != nil {
			return fmt.Errorf("decode recorded file %s: %w", rel, err)
		}

		// Match path segment against known slugs (e.g. recorded/<slug>/<provider>.json).
		segments := strings.Split(filepath.ToSlash(rel), "/")
		matchedSlug := ""
		for _, seg := range segments {
			if _, ok := slugSpecs[seg]; ok {
				matchedSlug = seg
				break
			}
		}
		if matchedSlug == "" {
			return fmt.Errorf("recorded fixture %s did not match any expected slug in %v", rel, slugSpecs)
		}
		bySlug[matchedSlug] = append(bySlug[matchedSlug], file.Fixtures...)
		return nil
	})
	if err != nil {
		t.Fatalf("collect recorded fixtures under %s: %v (discovered=%v)", recordRoot, err, discovered)
	}

	if err := os.MkdirAll(outDir, 0o755); err != nil {
		t.Fatalf("mkdir %s: %v", outDir, err)
	}

	slugs := make([]string, 0, len(slugSpecs))
	for slug := range slugSpecs {
		slugs = append(slugs, slug)
	}
	sort.Strings(slugs)

	written := 0
	for _, slug := range slugs {
		spec := slugSpecs[slug]
		merged := bySlug[slug]
		if len(merged) == 0 {
			t.Fatalf("no recorded fixtures captured for slug %q (discovered files: %v)", slug, discovered)
		}
		doc := struct {
			Provenance fixtureProvenance `json:"_provenance"`
			Fixtures   []json.RawMessage `json:"fixtures"`
		}{
			Provenance: fixtureProvenance{
				Kind:       "real",
				Upstream:   spec.Upstream,
				RecordedBy: "aimock@" + aimockVersion,
			},
			Fixtures: merged,
		}
		pretty, err := json.MarshalIndent(doc, "", "  ")
		if err != nil {
			t.Fatalf("marshal %s: %v", spec.FileName, err)
		}
		pretty = append(pretty, '\n')
		dest := filepath.Join(outDir, spec.FileName)
		if err := os.WriteFile(dest, pretty, 0o644); err != nil {
			t.Fatalf("write %s: %v", dest, err)
		}
		t.Logf("saved %d sanitized real fixture(s) -> %s", len(merged), dest)
		written++
	}
	return written
}
