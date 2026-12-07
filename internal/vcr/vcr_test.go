package vcr_test

import (
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/signalridge/aisdk-go/internal/vcr"
)

type stubRT struct{}

func (stubRT) RoundTrip(r *http.Request) (*http.Response, error) {
	return &http.Response{
		StatusCode: 200,
		Header: http.Header{
			"Content-Type":      {"application/json"},
			"Set-Cookie":        {"sess=secret"},
			"Cf-Ray":            {"deadbeef-NRT"},
			"X-Opencode-Log-Id": {"log-uuid-123"},
			"X-Request-Id":      {"req-secret-456"},
		},
		Body: io.NopCloser(strings.NewReader(`{"id":"gw-ec357c6dc14-3830c78","alt":"chatcmpl-9AbCdEfGhIjKlMnO","msg":"msg_01XFDUDYJgAACzvnptvVoYEL","resp":"resp_68a1b2c3d4e5f67890","responseId":"pVQWa-S_EZnYodAP6fXmoA4","created":1796561571,"completed_at":1796561572,"createTime":"2026-12-07T06:39:33.286692Z","ok":true}`)),
	}, nil
}

func TestVCRRecordRedactAndReplay(t *testing.T) {
	cassette := filepath.Join(t.TempDir(), "test.json")

	rec, err := vcr.New(cassette, vcr.ModeRecord, vcr.WithRealTransport(stubRT{}))
	if err != nil {
		t.Fatalf("vcr record init failed: %v", err)
	}
	req, _ := http.NewRequest(http.MethodPost, "https://api.example.com/v1/chat?key=AIzaSecret123", strings.NewReader(`{"msg":"hi"}`))
	req.Header.Set("Authorization", "Bearer sk-real-secret")
	req.Header.Set("X-Opencode-Session", "sess-uuid-789")
	resp, err := rec.Client().Do(req)
	if err != nil {
		t.Fatalf("record request failed: %v", err)
	}
	_, _ = io.ReadAll(resp.Body)
	_ = resp.Body.Close()

	if err := rec.Save(); err != nil {
		t.Fatalf("save failed: %v", err)
	}

	raw, err := os.ReadFile(cassette)
	if err != nil {
		t.Fatalf("read saved cassette: %v", err)
	}
	for _, leak := range []string{
		"sk-real-secret",
		"AIzaSecret123",
		"sess=secret",
		"deadbeef-NRT",
		"log-uuid-123",
		"req-secret-456",
		"sess-uuid-789",
		"gw-ec357c6dc14-3830c78",
		"chatcmpl-9AbCdEfGhIjKlMnO",
		"msg_01XFDUDYJgAACzvnptvVoYEL",
		"resp_68a1b2c3d4e5f67890",
		"pVQWa-S_EZnYodAP6fXmoA4",
		"1796561571",
		"1796561572",
		"2026-12-07T06:39:33.286692Z",
	} {
		if strings.Contains(string(raw), leak) {
			t.Fatalf("cassette leaked %q: %s", leak, string(raw))
		}
	}

	rep, err := vcr.New(cassette, vcr.ModeReplay, vcr.WithChunkSize(3))
	if err != nil {
		t.Fatalf("vcr replay init failed: %v", err)
	}
	req2, _ := http.NewRequest(http.MethodPost, "https://api.example.com/v1/chat?key=different", strings.NewReader(`{"msg":"hi"}`))
	req2.Header.Set("Authorization", "Bearer other")
	resp2, err := rep.Client().Do(req2)
	if err != nil {
		t.Fatalf("replay request failed: %v", err)
	}
	body, _ := io.ReadAll(resp2.Body)
	_ = resp2.Body.Close()
	if string(body) != `{"id":"REDACTED","alt":"REDACTED","msg":"REDACTED","resp":"REDACTED","responseId":"REDACTED","created":0,"completed_at":0,"createTime":"1970-01-01T00:00:00Z","ok":true}` {
		t.Fatalf("unexpected replay body: %q", string(body))
	}
	if rep.BodiesOpened() != 1 || rep.BodiesClosed() != 1 || rep.Remaining() != 0 {
		t.Fatalf("unexpected body stats: opened=%d closed=%d rem=%d", rep.BodiesOpened(), rep.BodiesClosed(), rep.Remaining())
	}
}
