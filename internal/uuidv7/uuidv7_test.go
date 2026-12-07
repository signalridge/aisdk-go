package uuidv7_test

import (
	"regexp"
	"testing"
	"time"

	"github.com/signalridge/aisdk-go/internal/uuidv7"
)

var uuidv7Re = regexp.MustCompile(`^[0-9a-f]{8}-[0-9a-f]{4}-7[0-9a-f]{3}-[89ab][0-9a-f]{3}-[0-9a-f]{12}$`)

func TestUUIDv7FormatAndUniqueness(t *testing.T) {
	seen := make(map[string]bool, 100)
	for range 100 {
		id := uuidv7.New()
		if !uuidv7Re.MatchString(id) {
			t.Fatalf("invalid UUIDv7 format: %q", id)
		}
		if seen[id] {
			t.Fatalf("duplicate UUIDv7 generated: %q", id)
		}
		seen[id] = true
	}

	t1 := time.Date(2026, 12, 6, 0, 0, 0, 0, time.UTC)
	t2 := t1.Add(time.Second)
	u1 := uuidv7.NewAt(t1)
	u2 := uuidv7.NewAt(t2)
	if u1 >= u2 {
		t.Fatalf("expected time-ordered UUIDv7: %s >= %s", u1, u2)
	}
}
