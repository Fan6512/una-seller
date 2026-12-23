package meli

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"regexp"
	"time"
)

const pictureDiagnosticPath = "/moderations/pictures/diagnostic"

var diagnosticPictureID = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9_-]{0,127}$`)

type pictureDiagnosticRequest struct {
	PictureID string `json:"picture_id"`
	Context   struct {
		CategoryID  string `json:"category_id"`
		PictureType string `json:"picture_type"`
	} `json:"context"`
}

type PictureDiagnosticResult struct {
	State string   `json:"state"`
	Codes []string `json:"codes,omitempty"`
}

// Only complete, exact marketplace snapshots may identify a main picture.
// Partial merge order, missing ID, private URL, and inferred category are not
// sufficient evidence. Never send source URLs or image bytes in this slice.
func mainPictureDiagnosticRequest(snap publishedDraftSnapshot, scope ListingScope) (pictureDiagnosticRequest, error) {
	var out pictureDiagnosticRequest
	var complete struct {
		Partial *bool `json:"partial"`
	}
	if json.Unmarshal(snap.raw, &complete) != nil || complete.Partial == nil || *complete.Partial ||
		snap.source.Partial || snap.detail.Logistic != scope.Logistic || snap.detail.Category == nil ||
		!listingID.MatchString(*snap.detail.Category) || (*snap.detail.Category)[:3] != scope.Site {
		return out, ErrListingIdentity
	}
	pictures, err := decodeImportPictures(snap.detail.Pictures)
	if err != nil || len(pictures) == 0 || len(pictures) > 60 {
		return out, ErrListingIdentity
	}
	seen := map[string]bool{}
	for _, p := range pictures {
		if !diagnosticPictureID.MatchString(p.ID) || seen[p.ID] {
			return out, ErrListingIdentity
		}
		seen[p.ID] = true
	}
	out.PictureID = pictures[0].ID
	out.Context.CategoryID = *snap.detail.Category
	out.Context.PictureType = "thumbnail"
	return out, nil
}

// Official diagnostics only. A success requires evidence explicitly scoped to
// thumbnail; errors, omissions and unknown detection types never imply pass.
func parseMainPictureDiagnostic(status int, data []byte) PictureDiagnosticResult {
	failed := PictureDiagnosticResult{State: "unverified"}
	if status != http.StatusOK || len(data) == 0 || len(data) > 64<<10 {
		return failed
	}
	var response struct {
		PictureHash string `json:"picture_hash"`
		Diagnostics []struct {
			Type       string  `json:"picture_type"`
			Action     *string `json:"action"`
			Detections []struct {
				Name string `json:"name"`
			} `json:"detections"`
		} `json:"diagnostics"`
	}
	if json.Unmarshal(data, &response) != nil || response.PictureHash == "" || len(response.Diagnostics) != 1 {
		return failed
	}
	d := response.Diagnostics[0]
	if d.Type != "thumbnail" || d.Action == nil || d.Detections == nil {
		return failed
	}
	if *d.Action == "" && len(d.Detections) == 0 {
		return PictureDiagnosticResult{State: "official_pass"}
	}
	if *d.Action != "diagnostic" || len(d.Detections) == 0 || len(d.Detections) > 3 {
		return failed
	}
	codes := []string{}
	for _, v := range d.Detections {
		switch v.Name {
		case "minimum_size", "text_logo", "watermark":
		default:
			return failed
		}
		for _, code := range codes {
			if code == v.Name {
				return failed
			}
		}
		codes = append(codes, v.Name)
	}
	return PictureDiagnosticResult{State: "official_issue", Codes: codes}
}

// pictureDiagnosticSender is a deliberately disconnected seam for the
// isolated contract. No production transport, route, worker or config invokes
// it. The future caller must provide a paced one-shot sender and secure
// authorization to transmit the official picture ID.
type pictureDiagnosticSender func(context.Context, string, string, pictureDiagnosticRequest) (int, []byte, error)

func (s *Service) readMainPictureSnapshot(ctx context.Context, owner, store string, scope ListingScope, item string) (publishedDraftSnapshot, error) {
	tx, err := s.db.Begin(ctx)
	if err != nil {
		return publishedDraftSnapshot{}, err
	}
	snap, err := s.readPublishedDraftSnapshot(ctx, tx, owner, store, scope, item)
	rollbackErr := tx.Rollback(ctx)
	if err != nil {
		return publishedDraftSnapshot{}, err
	}
	return snap, rollbackErr
}

// Explicit single selection only; no use of expired token or background IO.
// Compare complete cache + auth snapshots again after the isolated dispatch.
func (s *Service) diagnosePublishedMainPicture(ctx context.Context, owner, store string, scope ListingScope, item string, send pictureDiagnosticSender) (PictureDiagnosticResult, error) {
	unknown := PictureDiagnosticResult{State: "unverified"}
	if send == nil {
		return PictureDiagnosticResult{State: "not_run"}, nil
	}
	if !validUUID(owner) || !validUUID(store) || !listingID.MatchString(item) || scope.Site == "CBT" || scope.Site != item[:3] || scope.Logistic == "" || len(scope.Logistic) > 80 {
		return unknown, ErrListingIdentity
	}
	ctx, cancel := context.WithTimeout(ctx, 12*time.Second)
	defer cancel()
	first, err := s.readMainPictureSnapshot(ctx, owner, store, scope, item)
	if err != nil {
		return unknown, err
	}
	req, err := mainPictureDiagnosticRequest(first, scope)
	if err != nil {
		return unknown, err
	}
	auth, err := s.accessFromSnapshot(owner, first.row)
	if err != nil {
		return unknown, err
	}
	if !auth.Verified || first.row.expires == nil || !first.row.expires.After(time.Now().Add(12*time.Second)) {
		return unknown, ErrListingTokenExpired
	}
	recheck := func() error {
		current, err := s.readMainPictureSnapshot(ctx, owner, store, scope, item)
		if err != nil {
			return err
		}
		if !bytes.Equal(current.raw, first.raw) || current.source.Partial != first.source.Partial || current.source.SellerID != first.source.SellerID ||
			priceAutomationAuthorization(current.row) != priceAutomationAuthorization(first.row) {
			return ErrListingAuthorizationChanged
		}
		return nil
	}
	if err = recheck(); err != nil {
		return unknown, err
	}
	status, data, sendErr := send(ctx, auth.AccessToken, pictureDiagnosticPath, req)
	if err = recheck(); err != nil {
		return unknown, err
	}
	if sendErr != nil || ctx.Err() != nil {
		return unknown, nil
	}
	return parseMainPictureDiagnostic(status, data), nil
}
