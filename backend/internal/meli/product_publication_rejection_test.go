package meli

import (
	"testing"

	"github.com/Fan6512/una-seller/backend/internal/publication"
)

func TestGlobalPublicationRejectionProof(t *testing.T) {
	const valid = `{"error":"body.required_fields","status":400,"message":"Missing fields","cause":[]}`
	for _, path := range []string{publication.SinglePath, publication.FamilyPath} {
		if p := classifyGlobalPublicationRejection(path, 400, "application/json; charset=utf-8", []byte(valid)); p == nil || p.code != "body.required_fields" || len(p.digest) != 64 {
			t.Fatalf("documented global envelope not recognized: %+v", p)
		}
	}
	for _, body := range []string{
		`{"error":"validation_error","status":400,"message":"generic"}`,
		`{"error":"body.required_fields","status":400,"message":"missing","site_items":[]}`,
		`{"error":"body.required_fields","status":400,"message":"missing","siteless_user_product_id":"U1"}`,
		`{"error":"body.required_fields","status":400,"message":"missing","cause":[{"code":"unknown"}]}`,
		`{"error":"validation_error","error":"body.required_fields","status":400,"message":"duplicate"}`,
		`{"error":"body.required_fields","status":422,"message":"mismatch"}`,
		`{"error":"body.required_fields","message":"missing status"}`,
		`[{"error":"body.required_fields","status":400,"message":"array"}]`,
		valid + " {}",
		`{"error":"body.required_fields","status":400,"message":"missing"`,
	} {
		if p := classifyGlobalPublicationRejection(publication.SinglePath, 400, "application/json", []byte(body)); p != nil {
			t.Fatalf("ambiguous response released: %s", body)
		}
	}
	for _, status := range []int{200, 201, 403, 409, 422, 429, 500, 503} {
		if p := classifyGlobalPublicationRejection(publication.SinglePath, status, "application/json", []byte(valid)); p != nil {
			t.Fatalf("unexpected status released: %d", status)
		}
	}
	if p := classifyGlobalPublicationRejection(publication.SinglePath, 400, "text/html", []byte(valid)); p != nil {
		t.Fatal("non-JSON response released")
	}
	if p := classifyGlobalPublicationRejection("/unknown", 400, "application/json", []byte(valid)); p != nil {
		t.Fatal("unknown endpoint released")
	}
}
