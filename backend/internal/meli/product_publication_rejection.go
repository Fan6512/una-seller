package meli

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"io"
	"mime"
	"net/http"

	"github.com/Fan6512/una-seller/backend/internal/publication"
)

// The official Global Selling creation contract (effective 2026-10-16)
// distinguishes global request errors from destination results. Only this
// narrow, documented pre-processing error envelope is accepted. A generic
// validation_error, a site error, a lost response, or a search miss is not
// proof of absence. Never infer absence from ExtractCreateHints alone.
// https://global-selling.mercadolibre.com/devsite/zh_cn/yong-hu-chan-pin-ji-chi-ma-biao
type globalPublicationRejection struct {
	code, digest, path string
}

func classifyGlobalPublicationRejection(path string, status int, contentType string, body []byte) *globalPublicationRejection {
	if path != publication.SinglePath && path != publication.FamilyPath {
		return nil
	}
	return classifyPublicationBodyRejection(path, status, contentType, body)
}

func classifyPublicationBodyRejection(path string, status int, contentType string, body []byte) *globalPublicationRejection {
	if status != http.StatusBadRequest {
		return nil
	}
	media, _, err := mime.ParseMediaType(contentType)
	if err != nil || media != "application/json" || len(body) > 2<<20 {
		return nil
	}
	d := json.NewDecoder(bytes.NewReader(body))
	start, err := d.Token()
	if err != nil || start != json.Delim('{') {
		return nil
	}
	fields := map[string]json.RawMessage{}
	for d.More() {
		token, err := d.Token()
		key, ok := token.(string)
		if err != nil || !ok || fields[key] != nil {
			return nil
		}
		switch key {
		case "error", "status", "message", "cause":
		default:
			// Reject all extra fields, even empty site_items or identity
			// fields. The absence of destination processing is essential.
			return nil
		}
		var raw json.RawMessage
		if err := d.Decode(&raw); err != nil {
			return nil
		}
		fields[key] = raw
	}
	end, err := d.Token()
	if err != nil || end != json.Delim('}') || d.Decode(new(any)) != io.EOF {
		return nil
	}
	var code, message string
	var reportedStatus int
	if json.Unmarshal(fields["error"], &code) != nil ||
		json.Unmarshal(fields["status"], &reportedStatus) != nil || reportedStatus != status ||
		json.Unmarshal(fields["message"], &message) != nil || message == "" ||
		(code != "body.required_fields" && code != "body.invalid_fields") {
		return nil
	}
	if cause, exists := fields["cause"]; exists {
		var entries []json.RawMessage
		if len(cause) == 0 || cause[0] != '[' || json.Unmarshal(cause, &entries) != nil || len(entries) != 0 {
			return nil
		}
	}
	digest := sha256.Sum256(body)
	return &globalPublicationRejection{code: code, digest: hex.EncodeToString(digest[:]), path: path}
}

// Release only in the original submitting call after a complete, classified
// response. Persist receipt, release and revision invalidation atomically.
// There is no client-controlled release action or automatic second POST.
func (s *Service) releaseGlobalPublicationRejection(ctx context.Context, owner, product, store string,
	a publicationAttempt, proof globalPublicationRejection, hints publication.CreateHints) (PublicationResult, error) {
	tx, err := s.db.Begin(ctx)
	if err != nil {
		return PublicationResult{}, ErrPublicationReadback
	}
	defer tx.Rollback(ctx)
	var revision int64
	if err := tx.QueryRow(ctx, `SELECT revision FROM app.own_products WHERE id=$1::uuid AND owner_user_id=$2::uuid FOR UPDATE`, product, owner).Scan(&revision); err != nil {
		return PublicationResult{}, ErrPublicationReadback
	}
	encoded, err := json.Marshal(hints)
	if err != nil {
		return PublicationResult{}, ErrPublicationReadback
	}
	tag, err := tx.Exec(ctx, `UPDATE app.cbt_publication_attempts a
 SET candidates=$5::jsonb,platform_http_status=400,platform_error_code=$6,
 state='pending_verify',completed_at=now(),released_at=now(),
 recovery_audit=recovery_audit || jsonb_build_array(jsonb_build_object(
 'at',now(),'action','confirmed_not_created','operator','service_global_rejection',
 'contract','global-request-error-2026-10-16','response_sha256',$7::text,'endpoint',$8::text,'error_code',$6::text))
 WHERE (request_id=$1::uuid OR primary_request=$1::uuid) AND owner_user_id=$2::uuid AND own_product_id=$3::uuid AND store_id=$4::uuid
 AND state='submitting' AND candidates IS NULL AND released_at IS NULL
 AND NOT EXISTS (SELECT 1 FROM app.cbt_publication_identities i WHERE i.request_id=a.request_id AND i.verified_listing IS NOT NULL)`,
		a.id, owner, product, store, string(encoded), proof.code, proof.digest, proof.path)
	if err != nil || tag.RowsAffected() != int64(1+len(a.siblings)) {
		return PublicationResult{}, ErrPublicationReadback
	}
	tag, err = tx.Exec(ctx, `UPDATE app.own_products SET revision=revision+1,updated_at=now()
 WHERE id=$1::uuid AND owner_user_id=$2::uuid AND revision=$3`, product, owner, revision)
	if err != nil || tag.RowsAffected() != 1 || tx.Commit(ctx) != nil {
		return PublicationResult{}, ErrPublicationReadback
	}
	return PublicationResult{RequestID: a.id, Site: a.scope.Site, State: "rejected",
		Variants: []publication.MatchedVariant{}, Pending: []string{},
		PlatformHTTPStatus: 400, PlatformErrorCode: proof.code}, nil
}
