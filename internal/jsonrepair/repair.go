package jsonrepair

import (
	"encoding/json"
	"errors"
	"fmt"
	"strings"
)

// ErrNoJSON is returned when no recoverable JSON value is found in the input.
var ErrNoJSON = errors.New("jsonrepair: no valid JSON found")

// StripCodeFences extracts the content inside a markdown code fence (```json ... ```
// or ``` ... ```), including an unclosed leading fence for streaming responses.
// A "```" that sits inside a JSON string value is payload, not a fence, and is
// never treated as one.
func StripCodeFences(s string) string {
	trimmed := strings.TrimSpace(s)
	idx := fenceOutsideString(trimmed)
	if idx < 0 {
		return trimmed
	}
	rest := trimmed[idx+3:]
	// Skip optional language tag on the opening fence line (e.g. "json\n").
	if nl := strings.IndexByte(rest, '\n'); nl >= 0 {
		firstLine := strings.TrimSpace(rest[:nl])
		if firstLine == "" || isFenceLang(firstLine) {
			rest = rest[nl+1:]
		}
	} else if isFenceLang(strings.TrimSpace(rest)) {
		return ""
	}
	if end := fenceOutsideString(rest); end >= 0 {
		rest = rest[:end]
	}
	return strings.TrimSpace(rest)
}

// fenceOutsideString returns the index of the first "```" in s that is not
// inside a double-quoted JSON string, or -1. String tracking starts at the
// first '{' or '[' so that quotes in leading prose do not confuse the scan.
func fenceOutsideString(s string) int {
	start := strings.IndexAny(s, "{[")
	if start < 0 {
		return strings.Index(s, "```")
	}
	if i := strings.Index(s[:start], "```"); i >= 0 {
		return i
	}
	inStr, esc := false, false
	for i := start; i < len(s); i++ {
		c := s[i]
		if inStr {
			switch {
			case esc:
				esc = false
			case c == '\\':
				esc = true
			case c == '"':
				inStr = false
			}
			continue
		}
		if c == '"' {
			inStr = true
			continue
		}
		if c == '`' && strings.HasPrefix(s[i:], "```") {
			return i
		}
	}
	return -1
}

func isFenceLang(s string) bool {
	if len(s) == 0 || len(s) > 20 {
		return false
	}
	for i := 0; i < len(s); i++ {
		c := s[i]
		if !((c >= 'a' && c <= 'z') || (c >= 'A' && c <= 'Z') || (c >= '0' && c <= '9') || c == '-' || c == '_') {
			return false
		}
	}
	return true
}

// ExtractJSON strips markdown fences and leading prose before the first '{' or '['.
func ExtractJSON(s string) string {
	s = StripCodeFences(s)
	if len(s) == 0 {
		return ""
	}
	if s[0] == '{' || s[0] == '[' {
		return s
	}
	objIdx := strings.IndexByte(s, '{')
	arrIdx := strings.IndexByte(s, '[')
	start := -1
	switch {
	case objIdx >= 0 && arrIdx >= 0:
		start = min(objIdx, arrIdx)
	case objIdx >= 0:
		start = objIdx
	case arrIdx >= 0:
		start = arrIdx
	}
	if start >= 0 {
		return s[start:]
	}
	return s
}

// Repair applies syntactic fixes (markdown code fences, surrounding prose,
// trailing commas, single quotes, unquoted keys, comments, Python literals)
// to transform malformed LLM output into valid RFC 8259 JSON. It does NOT
// complete truncated JSON containers, strings, numbers, or escape sequences;
// use ParsePartial for streaming partial JSON recovery.
func Repair(input string) (string, error) {
	return repair(input, false)
}

func repair(input string, allowTruncated bool) (string, error) {
	cleaned := strings.TrimSpace(StripCodeFences(input))
	if cleaned == "" {
		return "", ErrNoJSON
	}
	if json.Valid([]byte(cleaned)) {
		return cleaned, nil
	}

	candidate := ExtractJSON(cleaned)
	if candidate == "" {
		return "", ErrNoJSON
	}
	if json.Valid([]byte(candidate)) {
		return candidate, nil
	}

	p := &parser{src: candidate, allowTruncated: allowTruncated}
	p.skipWSAndComments()
	if p.truncated || p.pos >= len(p.src) {
		return "", ErrNoJSON
	}
	if !p.parseValue() || p.truncated {
		return "", ErrNoJSON
	}
	out := p.out.String()
	if !json.Valid([]byte(out)) {
		return "", fmt.Errorf("%w: repaired output invalid", ErrNoJSON)
	}
	return out, nil
}

type parser struct {
	src            string
	pos            int
	out            strings.Builder
	allowTruncated bool
	truncated      bool
}

func (p *parser) skipWSAndComments() {
	for p.pos < len(p.src) {
		c := p.src[p.pos]
		if c == ' ' || c == '\t' || c == '\n' || c == '\r' {
			p.pos++
			continue
		}
		if c == '/' && p.pos+1 < len(p.src) {
			next := p.src[p.pos+1]
			if next == '/' {
				p.pos += 2
				for p.pos < len(p.src) && p.src[p.pos] != '\n' {
					p.pos++
				}
				continue
			}
			if next == '*' {
				p.pos += 2
				for p.pos+1 < len(p.src) && !(p.src[p.pos] == '*' && p.src[p.pos+1] == '/') {
					p.pos++
				}
				if p.pos+1 < len(p.src) {
					p.pos += 2
				} else {
					p.pos = len(p.src)
					if !p.allowTruncated {
						p.truncated = true
					}
				}
				continue
			}
		}
		break
	}
}

func (p *parser) parseValue() bool {
	p.skipWSAndComments()
	if p.pos >= len(p.src) {
		return false
	}
	switch p.src[p.pos] {
	case '{':
		return p.parseObject()
	case '[':
		return p.parseArray()
	case '"', '\'':
		return p.parseString()
	case '-', '0', '1', '2', '3', '4', '5', '6', '7', '8', '9':
		return p.parseNumber()
	default:
		return p.parseKeywordOrIdentifier()
	}
}

func (p *parser) parseObject() bool {
	p.pos++ // skip '{'
	p.out.WriteByte('{')
	first := true
	closed := false

	for {
		p.skipWSAndComments()
		if p.truncated {
			return false
		}
		if p.pos >= len(p.src) {
			break
		}
		if p.src[p.pos] == '}' {
			p.pos++
			closed = true
			break
		}
		if p.src[p.pos] == ',' {
			p.pos++
			continue
		}

		// Save checkpoint so an incomplete trailing key (e.g. `{"a":1, "b"`) can be dropped cleanly in partial mode.
		savedOut := p.out.String()
		if !first {
			p.out.WriteByte(',')
		}

		if !p.parseKey() {
			if !p.allowTruncated {
				return false
			}
			p.restore(savedOut)
			break
		}

		p.skipWSAndComments()
		if p.truncated {
			return false
		}
		if p.pos >= len(p.src) {
			if !p.allowTruncated {
				return false
			}
			p.restore(savedOut)
			break
		}
		if p.src[p.pos] == ':' {
			p.pos++
		} else if p.src[p.pos] == '}' || p.src[p.pos] == ',' {
			if !p.allowTruncated {
				return false
			}
			// Key without value; drop incomplete entry in partial mode.
			p.restore(savedOut)
			if p.src[p.pos] == '}' {
				p.pos++
				closed = true
				break
			}
			p.pos++
			continue
		} else if !p.allowTruncated {
			return false
		}
		p.out.WriteByte(':')

		p.skipWSAndComments()
		if p.truncated {
			return false
		}
		if p.pos >= len(p.src) || p.src[p.pos] == '}' {
			if !p.allowTruncated {
				return false
			}
			p.restore(savedOut)
			if p.pos < len(p.src) && p.src[p.pos] == '}' {
				p.pos++
				closed = true
			}
			break
		}
		if !p.parseValue() {
			if !p.allowTruncated {
				return false
			}
			p.restore(savedOut)
			break
		}

		first = false
		p.skipWSAndComments()
		if p.truncated {
			return false
		}
		if p.pos < len(p.src) && p.src[p.pos] == ',' {
			p.pos++
		}
	}

	if !closed && !p.allowTruncated {
		return false
	}
	p.out.WriteByte('}')
	return true
}

func (p *parser) parseKey() bool {
	p.skipWSAndComments()
	if p.pos >= len(p.src) {
		return false
	}
	if p.src[p.pos] == '"' || p.src[p.pos] == '\'' {
		return p.parseString()
	}
	// Unquoted identifier key.
	start := p.pos
	for p.pos < len(p.src) {
		c := p.src[p.pos]
		if c == ':' || c == '}' || c == ',' || c == ' ' || c == '\t' || c == '\n' || c == '\r' {
			break
		}
		p.pos++
	}
	if p.pos == start {
		return false
	}
	key := p.src[start:p.pos]
	writeQuotedString(&p.out, key)
	return true
}

func (p *parser) parseArray() bool {
	p.pos++ // skip '['
	p.out.WriteByte('[')
	first := true
	closed := false

	for {
		p.skipWSAndComments()
		if p.truncated {
			return false
		}
		if p.pos >= len(p.src) {
			break
		}
		if p.src[p.pos] == ']' {
			p.pos++
			closed = true
			break
		}
		if p.src[p.pos] == ',' {
			p.pos++
			continue
		}

		savedOut := p.out.String()
		if !first {
			p.out.WriteByte(',')
		}
		if !p.parseValue() {
			if !p.allowTruncated {
				return false
			}
			p.restore(savedOut)
			break
		}
		first = false

		p.skipWSAndComments()
		if p.truncated {
			return false
		}
		if p.pos < len(p.src) && p.src[p.pos] == ',' {
			p.pos++
		}
	}

	if !closed && !p.allowTruncated {
		return false
	}
	p.out.WriteByte(']')
	return true
}

func (p *parser) parseString() bool {
	quote := p.src[p.pos]
	p.pos++ // skip opening quote
	p.out.WriteByte('"')
	closed := false

	for p.pos < len(p.src) {
		c := p.src[p.pos]
		if c == '\\' {
			if p.pos+1 >= len(p.src) {
				if !p.allowTruncated {
					return false
				}
				// Truncated trailing backslash at EOF; drop it cleanly in partial mode.
				p.pos++
				break
			}
			next := p.src[p.pos+1]
			switch next {
			case '"', '\\', '/', 'b', 'f', 'n', 'r', 't':
				p.out.WriteByte('\\')
				p.out.WriteByte(next)
				p.pos += 2
			case '\'':
				// \' is not a valid JSON escape; emit raw single quote.
				p.out.WriteByte('\'')
				p.pos += 2
			case 'u':
				if p.pos+6 <= len(p.src) && isHex4(p.src[p.pos+2:p.pos+6]) {
					p.out.WriteString(p.src[p.pos : p.pos+6])
					p.pos += 6
				} else {
					if !p.allowTruncated {
						return false
					}
					// Truncated \uXXXX escape at EOF; stop cleanly in partial mode.
					p.pos = len(p.src)
				}
			default:
				// Invalid escape sequence: escape the backslash.
				p.out.WriteString(`\\`)
				p.pos++
			}
			continue
		}
		if c == quote {
			if quote == '"' && !p.isValidStringTerminator(p.pos+1) {
				// Likely an unescaped inner double quote.
				p.out.WriteString(`\"`)
				p.pos++
				continue
			}
			p.pos++
			closed = true
			break
		}
		switch c {
		case '"':
			p.out.WriteString(`\"`)
		case '\n':
			p.out.WriteString(`\n`)
		case '\r':
			p.out.WriteString(`\r`)
		case '\t':
			p.out.WriteString(`\t`)
		default:
			if c < 0x20 {
				fmt.Fprintf(&p.out, `\u%04x`, c)
			} else {
				p.out.WriteByte(c)
			}
		}
		p.pos++
	}

	if !closed && !p.allowTruncated {
		return false
	}
	p.out.WriteByte('"')
	return true
}

func (p *parser) isValidStringTerminator(idx int) bool {
	for idx < len(p.src) {
		c := p.src[idx]
		if c == ' ' || c == '\t' || c == '\n' || c == '\r' {
			idx++
			continue
		}
		if c == ',' || c == '}' || c == ']' || c == ':' || c == '/' {
			return true
		}
		return false
	}
	return true
}

func (p *parser) parseNumber() bool {
	start := p.pos
	if p.src[p.pos] == '-' {
		p.pos++
	}
	intStart := p.pos
	for p.pos < len(p.src) && p.src[p.pos] >= '0' && p.src[p.pos] <= '9' {
		p.pos++
	}
	if p.pos == intStart {
		// Standalone '-' (e.g. truncated stream).
		return false
	}
	if p.pos < len(p.src) && p.src[p.pos] == '.' {
		dotPos := p.pos
		p.pos++
		fracStart := p.pos
		for p.pos < len(p.src) && p.src[p.pos] >= '0' && p.src[p.pos] <= '9' {
			p.pos++
		}
		if p.pos == fracStart {
			if !p.allowTruncated {
				return false
			}
			// Truncated trailing decimal point like "12." -> emit "12" in partial mode.
			p.pos = dotPos
		}
	}
	if p.pos < len(p.src) && (p.src[p.pos] == 'e' || p.src[p.pos] == 'E') {
		expPos := p.pos
		p.pos++
		if p.pos < len(p.src) && (p.src[p.pos] == '+' || p.src[p.pos] == '-') {
			p.pos++
		}
		expStart := p.pos
		for p.pos < len(p.src) && p.src[p.pos] >= '0' && p.src[p.pos] <= '9' {
			p.pos++
		}
		if p.pos == expStart {
			if !p.allowTruncated {
				return false
			}
			// Truncated exponent like "1e" or "1e+" -> drop incomplete exponent in partial mode.
			p.pos = expPos
		}
	}

	numStr := p.src[start:p.pos]
	// Strip invalid leading zeros (e.g. "007" -> "7") while keeping "0" and "0.x".
	numStr = normalizeLeadingZeros(numStr)
	p.out.WriteString(numStr)
	return true
}

func normalizeLeadingZeros(s string) string {
	neg := false
	if strings.HasPrefix(s, "-") {
		neg = true
		s = s[1:]
	}
	for len(s) > 1 && s[0] == '0' && s[1] >= '0' && s[1] <= '9' {
		s = s[1:]
	}
	if neg {
		return "-" + s
	}
	return s
}

func (p *parser) parseKeywordOrIdentifier() bool {
	start := p.pos
	for p.pos < len(p.src) {
		c := p.src[p.pos]
		if (c >= 'a' && c <= 'z') || (c >= 'A' && c <= 'Z') || (c >= '0' && c <= '9') || c == '_' {
			p.pos++
		} else {
			break
		}
	}
	if p.pos == start {
		return false
	}
	word := p.src[start:p.pos]
	switch word {
	case "true", "True", "TRUE":
		p.out.WriteString("true")
		return true
	case "false", "False", "FALSE":
		p.out.WriteString("false")
		return true
	case "null", "None", "NULL", "undefined":
		p.out.WriteString("null")
		return true
	default:
		// If truncated prefix of true/false/null at EOF (streaming), drop cleanly.
		if p.pos == len(p.src) && (strings.HasPrefix("true", strings.ToLower(word)) ||
			strings.HasPrefix("false", strings.ToLower(word)) ||
			strings.HasPrefix("null", strings.ToLower(word))) {
			return false
		}
		writeQuotedString(&p.out, word)
		return true
	}
}

func (p *parser) restore(saved string) {
	p.out.Reset()
	p.out.WriteString(saved)
}

func writeQuotedString(b *strings.Builder, s string) {
	enc, _ := json.Marshal(s)
	b.Write(enc)
}

func isHex4(s string) bool {
	if len(s) != 4 {
		return false
	}
	for i := 0; i < 4; i++ {
		c := s[i]
		if !((c >= '0' && c <= '9') || (c >= 'a' && c <= 'f') || (c >= 'A' && c <= 'F')) {
			return false
		}
	}
	return true
}
