package sse_test

import (
	"errors"
	"io"
	"strings"
	"testing"
	"testing/iotest"

	"github.com/signalridge/aisdk-go/internal/sse"
)

func TestSSEScannerEventsAndLargeLines(t *testing.T) {
	largePayload := strings.Repeat("a", 100*1024) // >64 KiB exceeds bufio.Scanner default limit
	raw := ": keep-alive\r\n" +
		"event: message_start\r\n" +
		"id: 1\r\n" +
		"data: {\"a\":1}\r\n\r\n" +
		"data: line1\n" +
		"data: line2\n\n" +
		"data: " + largePayload + "\n\n" +
		"data: [DONE]"

	sc := sse.NewScanner(strings.NewReader(raw))

	ev1, err := sc.Next()
	if err != nil {
		t.Fatalf("ev1 error: %v", err)
	}
	if ev1.Event != "message_start" || ev1.ID != "1" || ev1.Data != `{"a":1}` {
		t.Fatalf("unexpected ev1: %+v", ev1)
	}

	ev2, err := sc.Next()
	if err != nil || ev2.Data != "line1\nline2" {
		t.Fatalf("unexpected ev2: %+v, err=%v", ev2, err)
	}

	ev3, err := sc.Next()
	if err != nil || len(ev3.Data) != len(largePayload) {
		t.Fatalf("unexpected ev3 len=%d err=%v", len(ev3.Data), err)
	}

	ev4, err := sc.Next()
	if err != nil || ev4.Data != "[DONE]" {
		t.Fatalf("unexpected ev4: %+v, err=%v", ev4, err)
	}

	_, err = sc.Next()
	if !errors.Is(err, io.EOF) {
		t.Fatalf("expected io.EOF, got %v", err)
	}

	// Blank lines before data, trailing comment at EOF after data, and read error.
	sc2 := sse.NewScanner(strings.NewReader("\n\ndata: hi\n: trailing"))
	ev, err := sc2.Next()
	if err != nil || ev.Data != "hi" {
		t.Fatalf("sc2 ev=%+v err=%v", ev, err)
	}
	sc3 := sse.NewScanner(strings.NewReader(": only comment"))
	if _, err := sc3.Next(); !errors.Is(err, io.EOF) {
		t.Fatalf("expected EOF on comment-only stream, got %v", err)
	}
	boom := errors.New("read failed")
	scErr := sse.NewScanner(errReader{err: boom})
	if _, err := scErr.Next(); !errors.Is(err, boom) {
		t.Fatalf("expected read error, got %v", err)
	}
}

type errReader struct{ err error }

func (e errReader) Read([]byte) (int, error) { return 0, e.err }

func TestSSEScannerMaxLineLengthCap(t *testing.T) {
	// Line exceeding configured cap fails with typed *sse.LineTooLongError.
	oversized := "data: " + strings.Repeat("x", 2048) + "\n\n"
	sc := sse.NewScannerWithLimit(strings.NewReader(oversized), 1024)
	_, err := sc.Next()
	var tooLong *sse.LineTooLongError
	if !errors.Is(err, sse.ErrLineTooLong) || !errors.As(err, &tooLong) || tooLong.Limit != 1024 {
		t.Fatalf("expected *sse.LineTooLongError(1024), got %T: %v", err, err)
	}

	// Oversized line exceeding default 8 MiB cap fails without buffering the whole stream.
	huge := "data: " + strings.Repeat("y", sse.DefaultMaxLineBytes+4096) + "\n\n"
	scDef := sse.NewScanner(strings.NewReader(huge))
	if _, err := scDef.Next(); !errors.Is(err, sse.ErrLineTooLong) {
		t.Fatalf("expected ErrLineTooLong on >8MiB line, got %v", err)
	}
}

func TestSSEScannerSniffsFirstLine(t *testing.T) {
	validPrefixes := []string{
		"data: {\"a\":1}\n\n",
		"event: ping\ndata: {\"a\":1}\n\n",
		"id: 42\ndata: {\"a\":1}\n\n",
		"retry: 1000\ndata: {\"a\":1}\n\n",
		": keep-alive\ndata: {\"a\":1}\n\n",
		"\n\n\xef\xbb\xbfdata: {\"a\":1}\n\n",
	}
	for _, raw := range validPrefixes {
		sc := sse.NewScanner(strings.NewReader(raw))
		ev, err := sc.Next()
		if err != nil || ev.Data != `{"a":1}` {
			t.Fatalf("valid SSE %q failed: ev=%+v err=%v", raw, ev, err)
		}
	}

	invalidBodies := []string{
		"<html><body>error</body></html>\n",
		"<?xml version=\"1.0\"?><err/>\n",
		"{\"error\":\"not sse\"}\n",
		"plain text error",
	}
	for _, raw := range invalidBodies {
		sc := sse.NewScanner(strings.NewReader(raw))
		if _, err := sc.Next(); !errors.Is(err, sse.ErrInvalidStream) {
			t.Fatalf("non-SSE %q: expected ErrInvalidStream, got %v", raw, err)
		}
	}
}

func TestSSEScannerLoneCRAndSplitCRLF(t *testing.T) {
	input := "data: one\r\rdata: two\r\n\r\nevent: x\rdata: three\n\n"
	for name, r := range map[string]io.Reader{
		"whole":    strings.NewReader(input),
		"1-byte":   iotest.OneByteReader(strings.NewReader(input)),
		"data-err": iotest.DataErrReader(strings.NewReader(input)),
	} {
		sc := sse.NewScanner(r)
		var got []string
		for {
			ev, err := sc.Next()
			if err != nil {
				if !errors.Is(err, io.EOF) {
					t.Fatalf("%s: %v", name, err)
				}
				break
			}
			got = append(got, ev.Event+"|"+ev.Data)
		}
		if want := "|one,|two,x|three"; strings.Join(got, ",") != want {
			t.Fatalf("%s: got %q want %q", name, strings.Join(got, ","), want)
		}
	}
}

func TestSSEScannerStaysFailedAfterError(t *testing.T) {
	sc := sse.NewScanner(strings.NewReader("<html>not sse</html>\ndata: late\n\n"))
	_, err := sc.Next()
	if !errors.Is(err, sse.ErrInvalidStream) {
		t.Fatalf("first error: %v", err)
	}
	ev, err2 := sc.Next()
	if !errors.Is(err2, sse.ErrInvalidStream) {
		t.Fatalf("Next after a terminal error must keep returning it, got ev=%+v err=%v", ev, err2)
	}
}
