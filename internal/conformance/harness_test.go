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
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

const (
	aimockVersion     = "1.49.3"
	aimockDockerImage = "ghcr.io/copilotkit/aimock:" + aimockVersion
	aimockNPMPackage  = "@copilotkit/aimock@" + aimockVersion
)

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
		"--name", containerName,
		"-p", fmt.Sprintf("127.0.0.1:%s:%s", portStr, portStr),
		"-v", mountSpec,
		aimockDockerImage,
		"-h", "0.0.0.0",
		"-p", portStr,
		"-f", "/fixtures",
		"--misbehavior",
		"--policy", "authErrors=native",
		"--journal-max", "0",
		"--log-level", "warn",
	}
	args = append(args, extraArgs...)

	var stderr bytes.Buffer
	cmd := exec.Command(dockerPath, args...)
	cmd.Stderr = &stderr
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
			if cmd.Process != nil {
				_ = cmd.Process.Kill()
			}
			select {
			case <-done:
			case <-time.After(3 * time.Second):
			}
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
		"llmock",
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
	if err := cmd.Start(); err != nil {
		return nil, fmt.Errorf("start npx aimock: %w", err)
	}

	done := make(chan error, 1)
	go func() { done <- cmd.Wait() }()

	var stopOnce sync.Once
	stop := func() {
		stopOnce.Do(func() {
			if cmd.Process != nil {
				_ = cmd.Process.Signal(os.Interrupt)
				select {
				case <-done:
					return
				case <-time.After(2 * time.Second):
					_ = cmd.Process.Kill()
				}
			}
			select {
			case <-done:
			case <-time.After(3 * time.Second):
			}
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
