package ndjson_test

import (
	"errors"
	"io"
	"strings"
	"testing"

	"github.com/signalridge/aisdk-go/internal/ndjson"
)

func TestNDJSONScanner(t *testing.T) {
	large := `{"big":"` + strings.Repeat("x", 90*1024) + `"}`
	input := "\n  \n{\"a\":1}\r\n\n" + large + "\n{\"done\":true}"
	sc := ndjson.NewScanner(strings.NewReader(input))

	l1, err := sc.Next()
	if err != nil || string(l1) != `{"a":1}` {
		t.Fatalf("l1=%q err=%v", l1, err)
	}
	l2, err := sc.Next()
	if err != nil || string(l2) != large {
		t.Fatalf("l2 len=%d err=%v", len(l2), err)
	}
	l3, err := sc.Next()
	if err != nil || string(l3) != `{"done":true}` {
		t.Fatalf("l3=%q err=%v", l3, err)
	}
	_, err = sc.Next()
	if !errors.Is(err, io.EOF) {
		t.Fatalf("expected io.EOF, got %v", err)
	}
}

func TestNDJSONScannerMaxLineLengthCap(t *testing.T) {
	oversized := `{"x":"` + strings.Repeat("a", 2048) + "\"}\n"
	sc := ndjson.NewScannerWithLimit(strings.NewReader(oversized), 1024)
	_, err := sc.Next()
	var tooLong *ndjson.LineTooLongError
	if !errors.Is(err, ndjson.ErrLineTooLong) || !errors.As(err, &tooLong) || tooLong.Limit != 1024 {
		t.Fatalf("expected *ndjson.LineTooLongError(1024), got %T: %v", err, err)
	}

	huge := `{"x":"` + strings.Repeat("b", ndjson.DefaultMaxLineBytes+4096) + "\"}\n"
	scDef := ndjson.NewScanner(strings.NewReader(huge))
	if _, err := scDef.Next(); !errors.Is(err, ndjson.ErrLineTooLong) {
		t.Fatalf("expected ErrLineTooLong on >8MiB line, got %v", err)
	}
}

func TestNDJSONScannerSniffsFirstLine(t *testing.T) {
	for _, raw := range []string{
		"{\"ok\":true}\n",
		"\n  \xef\xbb\xbf {\"ok\":true}\r\n",
	} {
		sc := ndjson.NewScanner(strings.NewReader(raw))
		line, err := sc.Next()
		if err != nil || string(line) != `{"ok":true}` {
			t.Fatalf("valid NDJSON %q failed: line=%q err=%v", raw, line, err)
		}
	}

	for _, raw := range []string{
		"<html><body>error</body></html>\n",
		"<?xml version=\"1.0\"?><err/>\n",
		"[1,2,3]\n",
		"plain text error",
	} {
		sc := ndjson.NewScanner(strings.NewReader(raw))
		if _, err := sc.Next(); !errors.Is(err, ndjson.ErrInvalidStream) {
			t.Fatalf("non-NDJSON %q: expected ErrInvalidStream, got %v", raw, err)
		}
	}
}
