package meli

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/url"
	"regexp"
	"strings"
	"time"
	"unicode/utf8"
)

// Synthetic cache metadata. Never accept a provider-supplied UNA marker.
type catalogEvidence string

func (*catalogEvidence) UnmarshalJSON([]byte) error { return nil }

func cachedCatalogEvidence(status int, scope ListingScope, actualLogistic string, flag, product json.RawMessage) catalogEvidence {
	if status != http.StatusOK || scope.Site == "CBT" || scope.Logistic == "" || actualLogistic != scope.Logistic {
		return "unknown"
	}
	switch string(bytes.TrimSpace(flag)) {
	case "false":
		return "not_catalog"
	case "true":
		var id string
		if json.Unmarshal(product, &id) == nil && listingID.MatchString(id) && strings.HasPrefix(id, scope.Site) {
			return "catalog"
		}
	}
	return "unknown"
}

// Isolated, test-only dispatch contract. No production adapter, public route,
// credential or notifier is wired until CBT caller/client mappings are attested.
type catalogReadScope struct {
	expiresAt                                             time.Time
	owner, store, parentSeller, childSeller, authRevision string
	site, logistic, item, currency, callerID, clientID    string
	verifiedCatalog, verifiedCBTCaller                    bool
}

var errCatalogUnknown = errors.New("catalog competition not verified")
var catalogCurrency = regexp.MustCompile(`^[A-Z]{3}$`)
var catalogAmount = regexp.MustCompile(`^(0|[1-9][0-9]{0,14})(\.[0-9]{1,6})?$`)

func (s catalogReadScope) valid() bool {
	return s.expiresAt.After(time.Now()) && s.owner != "" && s.store != "" && s.authRevision != "" && s.logistic != "" &&
		len(s.site) == 3 && s.site != "CBT" && listingID.MatchString(s.item) && strings.HasPrefix(s.item, s.site) &&
		sellerID.MatchString(s.parentSeller) && sellerID.MatchString(s.childSeller) &&
		sellerID.MatchString(s.callerID) && sellerID.MatchString(s.clientID) &&
		catalogCurrency.MatchString(s.currency) && s.verifiedCatalog && s.verifiedCBTCaller
}

// Only publication-currency buyer prices. Never accept top-level price,
// competitor/winner prices, exchange rates, or UP net proceeds as substitutes.
type catalogObservation struct{ status, currency, currentBuyerPrice, suggestedBuyerPrice string }

const maxCatalogResponse = 32 << 10

func observeCatalog(ctx context.Context, scope catalogReadScope,
	current func(context.Context) (catalogReadScope, error),
	get func(context.Context, string) (int, io.ReadCloser, error)) (catalogObservation, error) {
	var zero catalogObservation
	if !scope.valid() || current == nil || get == nil {
		return zero, errCatalogUnknown
	}
	ctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	valid := func() bool { s, e := current(ctx); return ctx.Err() == nil && e == nil && s == scope && s.valid() }
	if !valid() {
		return zero, errCatalogUnknown
	}
	query := url.Values{"caller.id": {scope.callerID}, "client.id": {scope.clientID}}
	path := "/marketplace/items/" + scope.item + "/price_to_win?" + query.Encode()
	code, body, err := get(ctx, path) // one dispatch; no fallback, pagination or retry
	if body != nil {
		defer body.Close()
	}
	if err != nil || code != http.StatusOK || body == nil {
		return zero, errCatalogUnknown
	}
	raw, err := io.ReadAll(io.LimitReader(body, maxCatalogResponse+1))
	if err != nil || len(raw) > maxCatalogResponse {
		return zero, errCatalogUnknown
	}
	out, err := projectCatalog(scope, raw)
	if err != nil || !valid() {
		return zero, errCatalogUnknown
	}
	return out, nil
}

func projectCatalog(scope catalogReadScope, data []byte) (catalogObservation, error) {
	var zero catalogObservation
	if !scope.valid() || len(data) > maxCatalogResponse || !utf8.Valid(data) || !json.Valid(data) {
		return zero, errCatalogUnknown
	}
	dec := json.NewDecoder(bytes.NewReader(data))
	t, _ := dec.Token()
	if t != json.Delim('{') {
		return zero, errCatalogUnknown
	}
	fields := map[string]json.RawMessage{}
	for dec.More() {
		key, e := dec.Token()
		k, ok := key.(string)
		if e != nil || !ok {
			return zero, errCatalogUnknown
		}
		if _, ok = fields[k]; ok {
			return zero, errCatalogUnknown
		}
		var val json.RawMessage
		if dec.Decode(&val) != nil {
			return zero, errCatalogUnknown
		}
		fields[k] = val
	}
	var id, cur, status string
	if json.Unmarshal(fields["item_id"], &id) != nil || id != scope.item || json.Unmarshal(fields["currency_id"], &cur) != nil || cur != scope.currency || json.Unmarshal(fields["status"], &status) != nil {
		return zero, errCatalogUnknown
	}
	switch status {
	case "winning", "competing", "sharing_first_place", "listed":
	default:
		return zero, errCatalogUnknown
	}
	amount := func(field string) (string, bool) {
		val := string(fields[field])
		if val == "" || val == "null" {
			return "", true
		}
		return val, catalogAmount.MatchString(val) && strings.Trim(val, "0.") != ""
	}
	current, ok1 := amount("current_price")
	suggested, ok2 := amount("price_to_win")
	if !ok1 || !ok2 {
		return zero, errCatalogUnknown
	}
	if status == "listed" {
		suggested = ""
	}
	return catalogObservation{status: status, currency: cur, currentBuyerPrice: current, suggestedBuyerPrice: suggested}, nil
}
