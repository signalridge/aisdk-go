package sse

import (
	"bufio"
	"bytes"
	"errors"
	"fmt"
	"io"
	"strings"
)

// DefaultMaxLineBytes is the default maximum length of a single SSE line or event
// payload (8 MiB), preventing unbounded memory growth on malformed streams.
const DefaultMaxLineBytes = 8 << 20

// ErrLineTooLong is returned (wrapped in *LineTooLongError) when an SSE line or
// event payload exceeds the configured maximum length.
var ErrLineTooLong = errors.New("sse: line exceeds maximum length")

// ErrInvalidStream is returned (wrapped in *InvalidStreamError) when the first
// non-empty line of a stream does not start with a recognized SSE prefix.
var ErrInvalidStream = errors.New("sse: invalid stream format")

// LineTooLongError reports that an SSE line or event exceeded Limit bytes.
type LineTooLongError struct {
	Limit int
}

func (e *LineTooLongError) Error() string {
	return fmt.Sprintf("sse: line exceeds maximum length of %d bytes", e.Limit)
}

func (e *LineTooLongError) Unwrap() error { return ErrLineTooLong }

// InvalidStreamError reports an unexpected non-SSE first line with a bounded snippet.
type InvalidStreamError struct {
	Line string
}

func (e *InvalidStreamError) Error() string {
	return fmt.Sprintf("sse: invalid stream format: unexpected line %q", e.Line)
}

func (e *InvalidStreamError) Unwrap() error { return ErrInvalidStream }

// Event represents a single Server-Sent Event frame.
type Event struct {
	Event string
	Data  string
	ID    string
}

// Scanner reads Server-Sent Events from an io.Reader with a configurable line cap
// (default DefaultMaxLineBytes, exceeding bufio.Scanner's 64 KiB token limit safely).
type Scanner struct {
	br           *bufio.Reader
	maxLineBytes int
	bomChecked   bool
	sniffed      bool
	err          error
}

// NewScanner constructs an SSE Scanner wrapping r with DefaultMaxLineBytes cap.
func NewScanner(r io.Reader) *Scanner {
	return NewScannerWithLimit(r, DefaultMaxLineBytes)
}

// NewScannerWithLimit constructs an SSE Scanner capping each line and event payload
// to maxLineBytes bytes (if <= 0, DefaultMaxLineBytes is used).
func NewScannerWithLimit(r io.Reader, maxLineBytes int) *Scanner {
	if maxLineBytes <= 0 {
		maxLineBytes = DefaultMaxLineBytes
	}
	return &Scanner{
		br:           bufio.NewReaderSize(&eolReader{r: r}, 16*1024),
		maxLineBytes: maxLineBytes,
	}
}

// eolReader normalizes the SSE line terminators CRLF and lone CR to LF so the
// scanner only has to split on '\n'. A CR at a read boundary is handled with
// skipLF so a following LF is not turned into an extra blank line.
type eolReader struct {
	r      io.Reader
	skipLF bool
}

func (e *eolReader) Read(p []byte) (int, error) {
	for {
		n, err := e.r.Read(p)
		w := 0
		for i := 0; i < n; i++ {
			c := p[i]
			if e.skipLF {
				e.skipLF = false
				if c == '\n' {
					continue
				}
			}
			if c == '\r' {
				c = '\n'
				e.skipLF = true
			}
			p[w] = c
			w++
		}
		if w > 0 || err != nil || n == 0 {
			return w, err
		}
	}
}

func (s *Scanner) readLine() (string, bool, error) {
	frag, err := s.br.ReadSlice('\n')
	if err == nil || errors.Is(err, io.EOF) {
		if len(frag) > s.maxLineBytes {
			return "", false, &LineTooLongError{Limit: s.maxLineBytes}
		}
		return string(frag), errors.Is(err, io.EOF), nil
	}
	if !errors.Is(err, bufio.ErrBufferFull) {
		return "", false, err
	}

	var buf bytes.Buffer
	if len(frag) > s.maxLineBytes {
		return "", false, &LineTooLongError{Limit: s.maxLineBytes}
	}
	buf.Write(frag)

	for {
		frag, err = s.br.ReadSlice('\n')
		if buf.Len()+len(frag) > s.maxLineBytes {
			return "", false, &LineTooLongError{Limit: s.maxLineBytes}
		}
		buf.Write(frag)
		if err == nil || errors.Is(err, io.EOF) {
			return buf.String(), errors.Is(err, io.EOF), nil
		}
		if !errors.Is(err, bufio.ErrBufferFull) {
			return "", false, err
		}
	}
}

// Next reads the next complete SSE Event. Returns (Event{}, io.EOF) cleanly on stream end.
func (s *Scanner) Next() (Event, error) {
	if s.err != nil {
		return Event{}, s.err
	}
	var (
		ev        Event
		data      []string
		dataBytes int
		hasData   bool
	)

	for {
		line, eof, err := s.readLine()
		if err != nil {
			s.err = err
			return Event{}, err
		}

		line = strings.TrimSuffix(line, "\n")
		line = strings.TrimSuffix(line, "\r")
		if !s.bomChecked && line != "" {
			s.bomChecked = true
			line = strings.TrimPrefix(line, "\xef\xbb\xbf")
		}

		if line == "" {
			if hasData {
				ev.Data = strings.Join(data, "\n")
				return ev, nil
			}
			if eof {
				return Event{}, io.EOF
			}
			// Reset event metadata on blank line without data.
			ev = Event{}
			continue
		}

		if !s.sniffed {
			if !isValidSSEFirstLine(line) {
				err := &InvalidStreamError{Line: truncateSnippet(line, 256)}
				s.err = err
				return Event{}, err
			}
			s.sniffed = true
		}

		// Comment line (e.g. ": keep-alive").
		if line[0] == ':' {
			if eof {
				if hasData {
					ev.Data = strings.Join(data, "\n")
					return ev, nil
				}
				return Event{}, io.EOF
			}
			continue
		}

		field, value, hasColon := strings.Cut(line, ":")
		if hasColon && strings.HasPrefix(value, " ") {
			value = value[1:]
		}

		switch field {
		case "event":
			ev.Event = value
		case "data":
			dataBytes += len(value)
			if dataBytes > s.maxLineBytes {
				err := &LineTooLongError{Limit: s.maxLineBytes}
				s.err = err
				return Event{}, err
			}
			data = append(data, value)
			hasData = true
		case "id":
			if !strings.ContainsRune(value, 0) {
				ev.ID = value
			}
		}

		if eof {
			if hasData {
				ev.Data = strings.Join(data, "\n")
				return ev, nil
			}
			return Event{}, io.EOF
		}
	}
}

func isValidSSEFirstLine(line string) bool {
	return strings.HasPrefix(line, ":") ||
		strings.HasPrefix(line, "data:") ||
		strings.HasPrefix(line, "event:") ||
		strings.HasPrefix(line, "id:") ||
		strings.HasPrefix(line, "retry:")
}

func truncateSnippet(s string, max int) string {
	if len(s) <= max {
		return s
	}
	return s[:max] + "...(truncated)"
}
