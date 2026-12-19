package procurement

import (
	"encoding/json"
	"errors"
	"testing"
)

func TestPUR01B1AQuantityAndIdentifiers(t *testing.T) {
	for _, raw := range []string{"-1", "1.5", "1e3", "9223372036854775808", "\"0\"", "+1", "00", "true"} {
		if _, err := ParseQuantity(json.RawMessage(raw)); !errors.Is(err, ErrInvalid) {
			t.Fatalf("accepted invalid quantity %q: %v", raw, err)
		}
	}
	for _, raw := range []string{"", "null"} {
		if got, err := ParseQuantity(json.RawMessage(raw)); err != nil || got != nil {
			t.Fatalf("unknown quantity became known: %q", raw)
		}
	}
	for _, raw := range []string{"0", "9223372036854775807"} {
		if got, err := ParseQuantity(json.RawMessage(raw)); err != nil || got == nil {
			t.Fatalf("rejected integer %q", raw)
		}
	}
	for _, id := range []string{"", " a", "a b", "a\tb", "a\nb", "a\u00a0b", "a\x00b"} {
		if validID(id) {
			t.Fatalf("accepted invalid ID %q", id)
		}
	}
	if !validID("0007") || !validID("Ab-01") {
		t.Fatal("valid opaque ID rejected")
	}
}
