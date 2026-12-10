package aisdk_test

import (
	"context"
	"errors"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"syscall"
	"testing"

	"github.com/signalridge/aisdk-go"
	"github.com/signalridge/aisdk-go/internal/httpx"
)

func TestIsRetryableErrorTransientNetwork(t *testing.T) {
	connect := func(inner error) error {
		return &url.Error{Op: "Post", URL: "http://x", Err: &net.OpError{Op: "dial", Net: "tcp", Err: os.NewSyscallError("connect", inner)}}
	}
	cases := []struct {
		name string
		err  error
		want bool
	}{
		{"pre-response EOF", &httpx.PreResponseError{Err: &url.Error{Op: "Post", URL: "http://x", Err: io.EOF}}, true},
		{"pre-response ECONNRESET", &httpx.PreResponseError{Err: connect(syscall.ECONNRESET)}, true},
		{"pre-response ECONNREFUSED", &httpx.PreResponseError{Err: connect(syscall.ECONNREFUSED)}, true},
		{"pre-response other", &httpx.PreResponseError{Err: errors.New("tls: bad certificate")}, false},
		{"bare EOF (body already read)", io.EOF, false},
		{"bare ECONNRESET (mid-body)", syscall.ECONNRESET, false},
	}
	for _, tc := range cases {
		if got := aisdk.IsRetryableError(tc.err); got != tc.want {
			t.Errorf("%s: IsRetryableError = %v, want %v", tc.name, got, tc.want)
		}
	}
}

func TestDoStreamWrapsTransportErrorsAsPreResponse(t *testing.T) {
	srv := httptest.NewServer(http.NotFoundHandler())
	url := srv.URL
	srv.Close() // listener gone: connection refused

	c := httpx.NewClient(httpx.Config{BaseURL: url})
	_, _, err := c.DoStream(context.Background(), "p", "m", http.MethodPost, url+"/x", map[string]any{"a": 1})
	var pre *httpx.PreResponseError
	if !errors.As(err, &pre) {
		t.Fatalf("expected PreResponseError, got %T: %v", err, err)
	}
	if !errors.Is(err, syscall.ECONNREFUSED) {
		t.Fatalf("expected ECONNREFUSED in chain: %v", err)
	}
	if !aisdk.IsRetryableError(err) {
		t.Fatal("connection refused should be retryable")
	}
}
