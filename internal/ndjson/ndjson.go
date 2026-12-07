package ndjson

import (
	"bufio"
	"bytes"
	"errors"
	"fmt"
	"io"
)

// DefaultMaxLineBytes is the default maximum length of a single NDJSON line (8 MiB),
// preventing unbounded memory growth on malformed streams.
const DefaultMaxLineBytes = 8 << 20

// ErrLineTooLong is returned (wrapped in *LineTooLongError) when an NDJSON line
// exceeds the configured maximum length.
var ErrLineTooLong = errors.New("ndjson: line exceeds maximum length")

// ErrInvalidStream is returned (wrapped in *InvalidStreamError) when the first
// non-empty line of a stream does not start with '{'.
var ErrInvalidStream = errors.New("ndjson: invalid stream format")

// LineTooLongError reports that an NDJSON line exceeded Limit bytes.
type LineTooLongError struct {
	Limit int
}

func (e *LineTooLongError) Error() string {
	return fmt.Sprintf("ndjson: line exceeds maximum length of %d bytes", e.Limit)
}

func (e *LineTooLongError) Unwrap() error { return ErrLineTooLong }

// InvalidStreamError reports an unexpected non-NDJSON first line with a bounded snippet.
type InvalidStreamError struct {
	Line string
}

func (e *InvalidStreamError) Error() string {
	return fmt.Sprintf("ndjson: invalid stream format: unexpected line %q", e.Line)
}

func (e *InvalidStreamError) Unwrap() error { return ErrInvalidStream }

// Scanner reads newline-delimited JSON objects from an io.Reader with a configurable
// line length cap (default DefaultMaxLineBytes).
type Scanner struct {
	br           *bufio.Reader
	maxLineBytes int
	bomChecked   bool
	sniffed      bool
}

// NewScanner constructs an NDJSON Scanner wrapping r with DefaultMaxLineBytes cap.
func NewScanner(r io.Reader) *Scanner {
	return NewScannerWithLimit(r, DefaultMaxLineBytes)
}

// NewScannerWithLimit constructs an NDJSON Scanner capping each line to maxLineBytes
// bytes (if <= 0, DefaultMaxLineBytes is used).
func NewScannerWithLimit(r io.Reader, maxLineBytes int) *Scanner {
	if maxLineBytes <= 0 {
		maxLineBytes = DefaultMaxLineBytes
	}
	return &Scanner{
		br:           bufio.NewReaderSize(r, 16*1024),
		maxLineBytes: maxLineBytes,
	}
}

func (s *Scanner) readLine() ([]byte, error) {
	frag, err := s.br.ReadSlice('\n')
	if err == nil || errors.Is(err, io.EOF) {
		if len(frag) > s.maxLineBytes {
			return nil, &LineTooLongError{Limit: s.maxLineBytes}
		}
		cp := make([]byte, len(frag))
		copy(cp, frag)
		return cp, err
	}
	if !errors.Is(err, bufio.ErrBufferFull) {
		return nil, err
	}

	var buf bytes.Buffer
	if len(frag) > s.maxLineBytes {
		return nil, &LineTooLongError{Limit: s.maxLineBytes}
	}
	buf.Write(frag)

	for {
		frag, err = s.br.ReadSlice('\n')
		if buf.Len()+len(frag) > s.maxLineBytes {
			return nil, &LineTooLongError{Limit: s.maxLineBytes}
		}
		buf.Write(frag)
		if err == nil || errors.Is(err, io.EOF) {
			return buf.Bytes(), err
		}
		if !errors.Is(err, bufio.ErrBufferFull) {
			return nil, err
		}
	}
}

// Next returns the next non-empty JSON line, or io.EOF at stream end.
func (s *Scanner) Next() ([]byte, error) {
	for {
		line, err := s.readLine()
		if err != nil && !errors.Is(err, io.EOF) {
			return nil, err
		}
		trimmed := bytes.TrimSpace(line)
		if !s.bomChecked && len(trimmed) > 0 {
			s.bomChecked = true
			trimmed = bytes.TrimSpace(bytes.TrimPrefix(trimmed, []byte{0xef, 0xbb, 0xbf}))
		}
		if len(trimmed) > 0 {
			if !s.sniffed {
				if trimmed[0] != '{' {
					snippet := string(trimmed)
					if len(snippet) > 256 {
						snippet = snippet[:256] + "...(truncated)"
					}
					return nil, &InvalidStreamError{Line: snippet}
				}
				s.sniffed = true
			}
			return trimmed, nil
		}
		if err != nil {
			return nil, err
		}
	}
}
