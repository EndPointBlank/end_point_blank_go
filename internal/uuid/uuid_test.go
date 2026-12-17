package uuid

import (
	"crypto/rand"
	"errors"
	"testing"
)

func TestNewIsVersion4AndUnique(t *testing.T) {
	seen := map[string]bool{}
	for i := 0; i < 1000; i++ {
		id := New()
		if !IsV4(id) {
			t.Fatalf("%q is not a v4 uuid", id)
		}
		if seen[id] {
			t.Fatalf("duplicate %q", id)
		}
		seen[id] = true
	}
}

func TestIsV4RefusesOtherShapes(t *testing.T) {
	for _, s := range []string{"", "not-a-uuid", "123e4567-e89b-12d3-a456-426614174000", "123E4567-E89B-42D3-A456-426614174000"} {
		if IsV4(s) {
			t.Errorf("IsV4(%q) = true", s)
		}
	}
}

// A failing crypto/rand must not crash the host: the id falls back to one
// unique within the process, still shaped as a version 4 UUID (N1).
func TestNewFallsBackWhenRandomnessFails(t *testing.T) {
	randRead = func([]byte) (int, error) { return 0, errors.New("no entropy") }
	defer func() { randRead = rand.Read }()
	seen := map[string]bool{}
	for i := 0; i < 1000; i++ {
		id := New()
		if !IsV4(id) || seen[id] {
			t.Fatalf("%q: not a v4 uuid, or a duplicate", id)
		}
		seen[id] = true
	}
}
