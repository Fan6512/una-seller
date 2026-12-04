package collections

import (
	"encoding/json"
	"testing"
)

func TestNormalizeGroupObjectPreservesExactNumbers(t *testing.T) {
	raw := json.RawMessage(`{"quantity":1234567890123456789,"nested":{"weight":0.1234567890123456789}}`)
	got, err := normalizeGroupObject(raw)
	if err != nil {
		t.Fatalf("normalize object: %v", err)
	}
	var values map[string]json.RawMessage
	if err = json.Unmarshal(got, &values); err != nil {
		t.Fatalf("decode normalized object: %v", err)
	}
	if string(values["quantity"]) != "1234567890123456789" {
		t.Fatalf("large integer lost precision: %s", values["quantity"])
	}
	var nested map[string]json.RawMessage
	if err = json.Unmarshal(values["nested"], &nested); err != nil {
		t.Fatalf("decode nested object: %v", err)
	}
	if string(nested["weight"]) != "0.1234567890123456789" {
		t.Fatalf("nested decimal lost precision: %s", nested["weight"])
	}
}

func TestNormalizeGroupObjectRequiresObject(t *testing.T) {
	if got, err := normalizeGroupObject(nil); err != nil || string(got) != "{}" {
		t.Fatalf("empty facts should normalize to object: got=%s err=%v", got, err)
	}
	for _, raw := range []json.RawMessage{[]byte("null"), []byte("[]"), []byte(`"text"`)} {
		if _, err := normalizeGroupObject(raw); err != ErrProductGroupInvalid {
			t.Fatalf("normalize %q error=%v, want ErrProductGroupInvalid", raw, err)
		}
	}
}
