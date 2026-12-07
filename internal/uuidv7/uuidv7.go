// Package uuidv7 implements pure-Go RFC 9562 UUID version 7 generation using crypto/rand.
package uuidv7

import (
	"crypto/rand"
	"encoding/binary"
	"fmt"
	"time"
)

// New generates a new RFC 9562 UUIDv7 string using the current UTC millisecond timestamp.
func New() string {
	return NewAt(time.Now())
}

// NewAt generates a new RFC 9562 UUIDv7 string for the given timestamp.
func NewAt(t time.Time) string {
	var b [16]byte
	_, _ = rand.Read(b[6:])

	ms := uint64(t.UnixMilli())
	var ts [8]byte
	binary.BigEndian.PutUint64(ts[:], ms)
	copy(b[0:6], ts[2:8]) // 48-bit big-endian Unix ms timestamp

	b[6] = (b[6] & 0x0f) | 0x70 // version 7
	b[8] = (b[8] & 0x3f) | 0x80 // RFC 4122/9562 variant 10xx

	return fmt.Sprintf("%08x-%04x-%04x-%04x-%012x",
		b[0:4], b[4:6], b[6:8], b[8:10], b[10:16])
}
