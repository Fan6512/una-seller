package meli

import (
	"encoding/json"
	"testing"
)

func TestOrderPurchaseEvidenceIsExact(t *testing.T) {
	const thumbnail = "https://http2.mlstatic.com/p-I.jpg"
	const original = "https://http2.mlstatic.com/p-O.jpg"
	for _, tc := range []struct{ raw, want string }{
		{`{"secure_url":"https://http2.mlstatic.com/p-O.jpg","size":"1200x1200","max_size":"1200x1200"}`, original},
		{`{"secure_url":"https://http2.mlstatic.com/p-O.jpg","size":"600x600","max_size":"1200x1200"}`, ""},
		{`{"secure_url":"https://http2.mlstatic.com/p-I.jpg","size":"1200x1200","max_size":"1200x1200"}`, ""},
		{`{"secure_url":"https://another.example/p-O.jpg","size":"1200x1200","max_size":"1200x1200"}`, ""},
		{`{"secure_url":"https://mlstatic.com:444/p-O.jpg","size":"1200x1200","max_size":"1200x1200"}`, ""},
	} {
		if got := verifiedOrderOriginalPicture(json.RawMessage(tc.raw), thumbnail); got != tc.want {
			t.Fatalf("unexpected original projection %q", got)
		}
	}
	variant := json.RawMessage(`{"id":9007199254740993,"attribute_combinations":[{"name":" Color ","value_name":"Blue"}]}`)
	if got := verifiedOrderCachedVariation(variant, "9007199254740993"); len(got) != 1 || got[0].Name != "Color" || got[0].ValueName != "Blue" {
		t.Fatalf("exact variant not selected %+v", got)
	}
	if got := verifiedOrderCachedVariation(variant, "9007199254740992"); len(got) != 0 {
		t.Fatalf("wrong ID matched %+v", got)
	}
	if got := verifiedOrderCachedVariation(json.RawMessage(`{"id":12,"attribute_combinations":[{"name":"Color","value_name":"Blue"},{"name":"Size"}]}`), "12"); len(got) != 0 {
		t.Fatalf("mixed variant evidence confirmed %+v", got)
	}
}
