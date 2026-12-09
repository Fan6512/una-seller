package meli

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"os"
	"reflect"
	"runtime"
	"slices"
	"strings"
	"testing"
	"time"
)

func wb06D33EvidenceOnly(t *testing.T) {
	t.Helper()
	if os.Getenv("WB06D33_FULL_MATRIX") != "1" {
		t.Skip("D3.3 performance evidence runs once in the path-triggered verbose CI step")
	}
}

func wb06D33RequirePostgres(t *testing.T) bool {
	t.Helper()
	required := os.Getenv("WB06D33_REQUIRE_PG") == "1"
	if required && os.Getenv("TEST_DATABASE_URL") == "" {
		t.Fatal("WB06D33_REQUIRE_PG=1 requires TEST_DATABASE_URL")
	}
	return required
}

func wb06D33SkipOrFailPostgres(t *testing.T, required bool, reason string) {
	t.Helper()
	if required {
		t.Fatal(reason)
	}
	t.Skip(reason)
}


const (
	wb06D33Owner    = "11111111-1111-4111-8111-111111111111"
	wb06D33Merchant = "987650"
)

type wb06D33Selection struct {
	Scope    ListingScope
	Child    string
	Item     string
	Parent   string
	UP       string
	SiteUP   string
	FamilyID string
}

type wb06D33Sample struct {
	Owner    string
	Merchant string
	Markets  []Marketplace
	Rows     []wb06D33Selection
	Fixtures map[string]json.RawMessage
	SKUs     int
	Sites    int
}

type wb06D33Metrics struct {
	Calls  int
	Bytes  int64
	ByPath map[string]int
}

func (m *wb06D33Metrics) record(path string, raw []byte) {
	m.Calls++
	m.Bytes += int64(len(raw))
	if m.ByPath == nil {
		m.ByPath = make(map[string]int)
	}
	switch {
	case strings.Contains(path, "/description?"):
		m.ByPath["description"]++
	case strings.Contains(path, "/mapping"):
		m.ByPath["mapping"]++
	case strings.Contains(path, "/user-products-families/"):
		m.ByPath["family"]++
	case strings.HasPrefix(path, "/user-products/"):
		m.ByPath["user_product"]++
	case strings.HasPrefix(path, "/items/"):
		m.ByPath["legacy_mapping"]++
	case strings.HasSuffix(path, "/migration_live_listing"):
		m.ByPath["migration"]++
	case strings.Contains(path, "/marketplace/items/"):
		m.ByPath["marketplace_item"]++
	default:
		m.ByPath["other"]++
	}
}

var wb06D33PathCategories = []string{
	"description", "mapping", "family", "user_product",
	"legacy_mapping", "migration", "marketplace_item", "other",
}

func (m *wb06D33Metrics) pathSummary() string {
	parts := make([]string, 0, len(wb06D33PathCategories))
	for _, category := range wb06D33PathCategories {
		parts = append(parts, fmt.Sprintf("%s=%d", category, m.ByPath[category]))
	}
	return strings.Join(parts, ",")
}

func wb06D33AddPathCounts(total map[string]int64, metrics *wb06D33Metrics) {
	for _, category := range wb06D33PathCategories {
		total[category] += int64(metrics.ByPath[category])
	}
}

func wb06D33ReportPathMetrics(b *testing.B, total map[string]int64) {
	for _, category := range wb06D33PathCategories {
		b.ReportMetric(float64(total[category])/float64(b.N), category+"-GET/op")
	}
}

func wb06D33BuildSample(tb testing.TB, skuCount, siteCount, maxRows, familyNumber, skuBase int) wb06D33Sample {
	tb.Helper()
	sites := []string{"MLM", "MLB", "MCO", "MLC", "MLU"}
	children := []string{"987654", "987655", "987656", "987657", "987658"}
	if skuCount < 1 || skuCount > 100 || siteCount < 1 || siteCount > len(sites) {
		tb.Fatalf("invalid D3.3 fixture dimensions: sku=%d sites=%d", skuCount, siteCount)
	}
	if maxRows <= 0 || maxRows > maxCopyBatchSelections {
		maxRows = maxCopyBatchSelections
	}
	familyID := fmt.Sprint(familyNumber)
	sample := wb06D33Sample{
		Owner: wb06D33Owner, Merchant: wb06D33Merchant,
		Fixtures: make(map[string]json.RawMessage), SKUs: skuCount, Sites: siteCount,
	}
	for siteIndex := 0; siteIndex < siteCount; siteIndex++ {
		sample.Markets = append(sample.Markets, Marketplace{
			UserID: json.Number(children[siteIndex]), SiteID: sites[siteIndex], LogisticType: "remote",
		})
	}
	put := func(path string, value any) {
		tb.Helper()
		raw, err := json.Marshal(value)
		if err != nil {
			tb.Fatalf("marshal fixture %s: %v", path, err)
		}
		sample.Fixtures[path] = raw
	}
	members := make([]string, 0, skuCount)
	for skuIndex := 0; skuIndex < skuCount; skuIndex++ {
		suffix := fmt.Sprintf("%06d", skuBase+skuIndex+1)
		upID := "U" + suffix
		parentID := "CBT" + suffix
		members = append(members, upID)
		links := make([]importLink, 0, siteCount)
		for siteIndex := 0; siteIndex < siteCount; siteIndex++ {
			site, child := sites[siteIndex], children[siteIndex]
			itemID := site + suffix
			siteUPID := site + "U" + suffix
			siteFamilyID := fmt.Sprint(700 + siteIndex)
			link := importLink{
				Item: itemID, Site: site, Logistic: "remote", Seller: json.Number(child),
				Siteless: upID, UP: siteUPID, Parent: parentID,
				ParentSeller: json.Number(wb06D33Merchant), ParentUP: expectedCBTParentUPID(upID), SellerID: json.Number(child),
			}
			links = append(links, link)
			local := ImportSourceItem{
				ID: itemID, Site: site, Seller: json.Number(child), Logistic: "remote",
				Global: parentID, UP: siteUPID, Siteless: upID,
				Family: json.Number(familyID), SiteFamily: json.Number(siteFamilyID),
				Status: "active", Title: "Synthetic product " + suffix, Category: "CBT123",
				Permalink: "https://example.invalid/" + itemID,
				Pictures:  json.RawMessage("[]"), Attributes: json.RawMessage("[]"),
				Variations: json.RawMessage("[]"), Price: json.RawMessage("1000"),
				Currency: json.RawMessage("\"USD\""), SKU: json.RawMessage("\"SKU-" + suffix + "\""),
			}
			put("/marketplace/items/"+itemID+"?include_attributes=all", local)
			put("/user-products/"+siteUPID, struct {
				ID     string      "json:\"id\""
				Seller json.Number "json:\"user_id\""
				Family json.Number "json:\"family_id\""
			}{siteUPID, json.Number(child), json.Number(siteFamilyID)})
			description := "Synthetic description " + parentID + " " + site
			put("/marketplace/items/"+parentID+"/description?logistic_type=remote&site_id="+site, ImportSourceDescription{Plain: &description})
			if len(sample.Rows) < maxRows {
				sample.Rows = append(sample.Rows, wb06D33Selection{
					Scope: ListingScope{Site: site, Logistic: "remote"}, Child: child,
					Item: itemID, Parent: parentID, UP: upID, SiteUP: siteUPID, FamilyID: familyID,
				})
			}
		}
		parent := ImportSourceItem{
			ID: parentID, Site: "CBT", Seller: json.Number(wb06D33Merchant),
			UP: expectedCBTParentUPID(upID), Siteless: upID, Family: json.Number(familyID),
			Status: "active", Category: "CBT123", Markets: links,
			Pictures: json.RawMessage("[]"), Attributes: json.RawMessage("[]"),
		}
		put("/marketplace/items/"+parentID+"?include_attributes=all", parent)
		put("/user-products/"+upID, ImportSourceUP{
			ID: upID, Seller: json.Number(wb06D33Merchant), Family: json.Number(familyID),
			Category: "CBT123", Pictures: json.RawMessage("[]"), Attributes: json.RawMessage("[]"),
		})
		put("/marketplace/user-products/"+upID+"/mapping", []importUPMapping{{
			Item: parentID, Owner: json.Number(wb06D33Merchant), Site: "CBT",
			Siteless: upID, Links: links,
		}})
	}
	put("/sites/CBT/user-products-families/"+familyID, importSegmentFamily{
		ID: json.Number(familyID), Seller: json.Number(wb06D33Merchant), Members: members,
	})
	return sample
}

func wb06D33Getter(fixtures map[string]json.RawMessage, metrics *wb06D33Metrics) importGetter {
	return func(path string, target any) error {
		raw, ok := fixtures[path]
		if !ok {
			return fmt.Errorf("D3.3 fixture missing GET %s", path)
		}
		metrics.record(path, raw)
		return json.Unmarshal(raw, target)
	}
}

func wb06D33ReadAll(tb testing.TB, sample wb06D33Sample, metrics *wb06D33Metrics) {
	tb.Helper()
	for _, row := range sample.Rows {
		_, err := readImportSource(sample.Owner, sample.Merchant, sample.Markets, row.Scope, row.Child, row.Item,
			wb06D33Getter(sample.Fixtures, metrics))
		if err != nil {
			tb.Fatalf("full read %s: %v", row.Item, err)
		}
	}
}

func wb06D33IdentityThenFull(tb testing.TB, sample wb06D33Sample, metrics *wb06D33Metrics) {
	tb.Helper()
	var first *importIdentityCandidate
	candidatesByUP := make(map[string]importIdentityCandidate)
	for _, row := range sample.Rows {
		candidate, err := readImportIdentityCandidate(sample.Owner, sample.Merchant, sample.Markets, row.Scope, row.Child, row.Item,
			wb06D33Getter(sample.Fixtures, metrics))
		if err != nil {
			tb.Fatalf("identity read %s: %v", row.Item, err)
		}
		if !validCopyBatchIdentity(sample.Owner, sample.Merchant, candidate) {
			tb.Fatalf("identity candidate invalid for %s", row.Item)
		}
		if first == nil {
			copy := candidate
			first = &copy
		} else if candidate.Key != first.Key || !slices.Equal(candidate.Members, first.Members) {
			tb.Fatalf("same Family produced inconsistent identity for %s", row.Item)
		}
		if previous, ok := candidatesByUP[candidate.Siteless]; ok {
			if !reflect.DeepEqual(previous.Mappings, candidate.Mappings) {
				tb.Fatalf("same UP produced inconsistent mapping evidence for %s", candidate.Siteless)
			}
		} else {
			candidatesByUP[candidate.Siteless] = candidate
		}
	}
	if len(sample.Rows) == 0 {
		tb.Fatal("sample has no selections")
	}
	row := sample.Rows[0]
	source, err := readImportSource(sample.Owner, sample.Merchant, sample.Markets, row.Scope, row.Child, row.Item,
		wb06D33Getter(sample.Fixtures, metrics))
	if err != nil {
		tb.Fatalf("complete Family read: %v", err)
	}
	if first == nil || source.Key != first.Key || len(source.Variants) != sample.SKUs {
		tb.Fatalf("complete read disagrees with identity plan: key=%+v variants=%d", source.Key, len(source.Variants))
	}

	sourceMembers := make([]string, 0, len(source.Variants))
	variantByUP := make(map[string]ImportSourceVariant, len(source.Variants))
	totalAliases := 0
	for _, variant := range source.Variants {
		if _, exists := variantByUP[variant.UP.ID]; exists {
			tb.Fatalf("complete reader returned duplicate UP member %s", variant.UP.ID)
		}
		sourceMembers = append(sourceMembers, variant.UP.ID)
		variantByUP[variant.UP.ID] = variant
		totalAliases += len(variant.Aliases)
	}
	slices.Sort(sourceMembers)
	if !slices.Equal(sourceMembers, first.Members) {
		tb.Fatalf("identity Family members differ from complete reader: identity=%v complete=%v", first.Members, sourceMembers)
	}
	if totalAliases != sample.SKUs*sample.Sites {
		tb.Fatalf("complete Family alias count=%d want=%d", totalAliases, sample.SKUs*sample.Sites)
	}

	for upID, candidate := range candidatesByUP {
		variant, ok := variantByUP[upID]
		if !ok {
			tb.Fatalf("selected identity UP %s is absent from complete Family", upID)
		}
		expected := importIdentityMapping{UP: upID, Complete: true}
		for _, parent := range variant.Parents {
			expected.Roots = append(expected.Roots, parent.ID)
		}
		for _, alias := range variant.Aliases {
			root, err := importParent(alias.Item)
			if err != nil {
				tb.Fatalf("complete alias %s parent: %v", alias.Item.ID, err)
			}
			expected.Aliases = append(expected.Aliases, importIdentityAlias{
				Root: root, Item: alias.Item.ID, Site: alias.Item.Site, Logistic: alias.Item.Logistic,
			})
		}
		sortIdentityMapping(&expected)
		if len(candidate.Mappings) != 1 || !reflect.DeepEqual(candidate.Mappings[0], expected) {
			tb.Fatalf("identity mapping differs from complete reader for UP %s: identity=%+v complete=%+v", upID, candidate.Mappings, expected)
		}
	}
}

type wb06D33ReadCache struct {
	entries map[string]json.RawMessage
	Hits    int
	Misses  int
}

func wb06D33CacheScope(owner, merchant string, accessHash, marketsHash [32]byte, apiVersion string) string {
	return fmt.Sprintf("%s|%s|%x|%x|%s", owner, merchant, accessHash, marketsHash, apiVersion)
}

// Test-only cache prototype. It is not used by production code. Callers must
// bypass selected identity anchors; only successful exact GET coordinates are reusable.
func (c *wb06D33ReadCache) getter(scope string, fetch importGetter, bypass func(string) bool) importGetter {
	if c.entries == nil {
		c.entries = make(map[string]json.RawMessage)
	}
	return func(path string, target any) error {
		key := scope + "|GET|" + path
		if bypass == nil || !bypass(path) {
			if raw, ok := c.entries[key]; ok {
				c.Hits++
				return json.Unmarshal(raw, target)
			}
		}
		var raw json.RawMessage
		if err := fetch(path, &raw); err != nil {
			return err
		}
		c.Misses++
		if bypass == nil || !bypass(path) {
			c.entries[key] = append(json.RawMessage(nil), raw...)
		}
		return json.Unmarshal(raw, target)
	}
}

func wb06D33FreshAnchor(row wb06D33Selection) func(string) bool {
	fresh := map[string]bool{
		"/marketplace/items/" + row.Item + "?include_attributes=all":   true,
		"/marketplace/items/" + row.Parent + "?include_attributes=all": true,
		"/user-products/" + row.UP:                                     true,
		"/sites/CBT/user-products-families/" + row.FamilyID:            true,
		"/marketplace/user-products/" + row.UP + "/mapping":            true,
		"/user-products/" + row.SiteUP:                                 true,
	}
	return func(path string) bool { return fresh[path] || strings.HasSuffix(path, "/migration_live_listing") }
}

func wb06D33RunSegmentedRead(tb testing.TB, sample wb06D33Sample) (ImportSource, wb06D33Metrics, int, [][]byte, []byte, int64) {
	tb.Helper()
	if len(sample.Rows) == 0 {
		tb.Fatal("sample has no selections")
	}
	row := sample.Rows[0]
	p := importSelectedCheckpoint{
		Version: importSegmentVersion, Owner: sample.Owner, Store: "33333333-3333-4333-8333-333333333333",
		Merchant: sample.Merchant, Child: row.Child, Item: row.Item, Scope: row.Scope,
		Started: time.Now().Add(-time.Minute), Expires: time.Now().Add(time.Hour),
		AccessHash:  sha256.Sum256([]byte("synthetic-access-snapshot")),
		MarketsHash: sha256.Sum256([]byte("synthetic-market-snapshot")),
	}
	var metrics wb06D33Metrics
	fresh := wb06D33Getter(sample.Fixtures, &metrics)
	anchor := func(path string, target any) error {
		return fresh(path, target)
	}
	var snapshots [][]byte
	var source ImportSource
	segments := 0
	var checkpointWriteBytes int64
	for segments < 100 {
		if len(p.Reads) != 0 {
			if err := p.verifyAnchors(anchor); err != nil {
				tb.Fatalf("segment %d anchor verification: %v", segments+1, err)
			}
		}
		cursor := 0
		segments++
		got, err := readImportSource(sample.Owner, sample.Merchant, sample.Markets, row.Scope, row.Child, row.Item,
			p.getter(fresh, &cursor))
		if errors.Is(err, ErrImportSourceBudgetExceeded) {
			encoded, encodeErr := p.encode()
			if encodeErr != nil {
				tb.Fatalf("segment %d checkpoint encode: %v", segments, encodeErr)
			}
			snapshots = append(snapshots, append([]byte(nil), encoded...))
			checkpointWriteBytes += int64(len(encoded))
			var restored importSelectedCheckpoint
			if err := json.Unmarshal(encoded, &restored); err != nil {
				tb.Fatalf("segment %d checkpoint restore: %v", segments, err)
			}
			p = restored
			continue
		}
		if err != nil {
			tb.Fatalf("segment %d full read: %v", segments, err)
		}
		if cursor != len(p.Reads) {
			tb.Fatalf("segment %d replay cursor=%d records=%d", segments, cursor, len(p.Reads))
		}
		if err := p.verifyAnchors(anchor); err != nil {
			tb.Fatalf("final anchor verification: %v", err)
		}
		source = got
		final, err := p.encode()
		if err != nil {
			tb.Fatalf("final checkpoint size: %v", err)
		}
		return source, metrics, segments, snapshots, final, checkpointWriteBytes
	}
	tb.Fatal("segmented read exceeded 100 passes")
	return ImportSource{}, metrics, segments, snapshots, nil, checkpointWriteBytes
}

func TestWB06D33EvidenceReadCostSameFamily(t *testing.T) {
	wb06D33EvidenceOnly(t)
	sample := wb06D33BuildSample(t, 10, 5, 100, 500, 0)
	var baseline wb06D33Metrics
	wb06D33ReadAll(t, sample, &baseline)
	fullCalls := 1 + 3*sample.SKUs + 3*sample.SKUs*sample.Sites
	wantBaseline := len(sample.Rows) * fullCalls
	if baseline.Calls != wantBaseline {
		t.Fatalf("baseline GETs=%d want=%d (rows=%d full-read=%d)", baseline.Calls, wantBaseline, len(sample.Rows), fullCalls)
	}
	var staged wb06D33Metrics
	wb06D33IdentityThenFull(t, sample, &staged)
	wantStaged := len(sample.Rows)*6 + fullCalls
	if staged.Calls != wantStaged {
		t.Fatalf("identity + one complete read GETs=%d want=%d", staged.Calls, wantStaged)
	}
	if staged.Calls >= baseline.Calls {
		t.Fatalf("same-Family pre-grouping did not reduce GETs: staged=%d baseline=%d", staged.Calls, baseline.Calls)
	}
	t.Logf("synthetic same-Family sample: rows=%d SKUs=%d sites=%d baseline_GET=%d staged_GET=%d reduction=%.2f%% baseline_bytes=%d staged_bytes=%d baseline_path_GET={%s} staged_path_GET={%s}",
		len(sample.Rows), sample.SKUs, sample.Sites, baseline.Calls, staged.Calls,
		100*(1-float64(staged.Calls)/float64(baseline.Calls)), baseline.Bytes, staged.Bytes, baseline.pathSummary(), staged.pathSummary())
}

func TestWB06D33EvidenceDistinctFamilyOverhead(t *testing.T) {
	wb06D33EvidenceOnly(t)
	const families = 10
	var sample wb06D33Sample
	for i := 0; i < families; i++ {
		one := wb06D33BuildSample(t, 1, 1, 1, 500+i, i*100)
		if i == 0 {
			sample = one
			continue
		}
		for path, raw := range one.Fixtures {
			sample.Fixtures[path] = raw
		}
		sample.Rows = append(sample.Rows, one.Rows...)
	}
	var baseline wb06D33Metrics
	wb06D33ReadAll(t, sample, &baseline)
	var staged wb06D33Metrics
	for _, row := range sample.Rows {
		candidate, err := readImportIdentityCandidate(sample.Owner, sample.Merchant, sample.Markets, row.Scope, row.Child, row.Item,
			wb06D33Getter(sample.Fixtures, &staged))
		if err != nil {
			t.Fatal(err)
		}
		source, err := readImportSource(sample.Owner, sample.Merchant, sample.Markets, row.Scope, row.Child, row.Item,
			wb06D33Getter(sample.Fixtures, &staged))
		if err != nil {
			t.Fatal(err)
		}
		if candidate.Key != source.Key {
			t.Fatalf("selection %s identity/full key mismatch: identity=%+v full=%+v", row.Item, candidate.Key, source.Key)
		}
	}
	if baseline.Calls != families*7 || staged.Calls != families*13 {
		t.Fatalf("distinct-family GETs baseline=%d staged=%d; want %d and %d", baseline.Calls, staged.Calls, families*7, families*13)
	}
	t.Logf("synthetic distinct-Family sample: families=%d baseline_GET=%d identity_plus_full_GET=%d overhead=%.2f%% baseline_path_GET={%s} staged_path_GET={%s}",
		families, baseline.Calls, staged.Calls, 100*(float64(staged.Calls)/float64(baseline.Calls)-1), baseline.pathSummary(), staged.pathSummary())
}

func TestWB06D33LegacyAndMigratedReadCosts(t *testing.T) {
	markets := []Marketplace{{UserID: json.Number("987654"), SiteID: "MLB", LogisticType: "remote"}}
	legacyFixture := wb06D32Fixture(wb06D33Merchant)
	convert := func(in map[string]string) map[string]json.RawMessage {
		out := make(map[string]json.RawMessage, len(in))
		for path, body := range in {
			out[path] = json.RawMessage(body)
		}
		return out
	}
	t.Run("legacy", func(t *testing.T) {
		fixtures := convert(legacyFixture)
		var metrics wb06D33Metrics
		source, err := readImportSource(wb06D33Owner, wb06D33Merchant, markets,
			ListingScope{Site: "MLB", Logistic: "remote"}, "987654", "MLB90",
			wb06D33Getter(fixtures, &metrics))
		if err != nil {
			t.Fatal(err)
		}
		if source.Key.Model != "legacy" || source.Key.ID != "CBT90" || len(source.Aliases) != 1 || metrics.Calls != 5 {
			t.Fatalf("Legacy result/cost: key=%+v aliases=%d GETs=%d", source.Key, len(source.Aliases), metrics.Calls)
		}
		t.Logf("synthetic Legacy read: GET=%d response_bytes=%d", metrics.Calls, metrics.Bytes)
	})
	t.Run("migrated Legacy resolves to current UP Family", func(t *testing.T) {
		fixtures := convert(legacyFixture)
		fixtures["/marketplace/items/CBT90/migration_live_listing"] = json.RawMessage(
			"{\"item_id\":\"CBT90\",\"site_id\":\"CBT\",\"migration_completed\":\"2026-04-20T20:16:14Z\",\"activation_completed\":\"2026-04-20T20:16:14Z\",\"new_items\":[{\"variation_id\":10,\"new_item_id\":\"CBT1\",\"new_user_product_id\":\"U1\",\"migration_status\":\"completed\",\"migration_completed\":\"2026-04-20T20:16:14Z\"},{\"variation_id\":20,\"new_item_id\":\"CBT2\",\"new_user_product_id\":\"U2\",\"migration_status\":\"completed\",\"migration_completed\":\"2026-04-20T20:16:14Z\"}]}")
		var fullMetrics, identityMetrics wb06D33Metrics
		scope := ListingScope{Site: "MLB", Logistic: "remote"}
		source, err := readImportSource(wb06D33Owner, wb06D33Merchant, markets, scope, "987654", "MLB90",
			wb06D33Getter(fixtures, &fullMetrics))
		if err != nil {
			t.Fatal(err)
		}
		candidate, err := readImportIdentityCandidate(wb06D33Owner, wb06D33Merchant, markets, scope, "987654", "MLB90",
			wb06D33Getter(fixtures, &identityMetrics))
		if err != nil {
			t.Fatal(err)
		}
		if source.Key.Model != "up" || source.Key.ID != "500" || source.Migration == nil ||
			candidate.Key != source.Key || !validCopyBatchIdentity(wb06D33Owner, wb06D33Merchant, candidate) ||
			len(source.Variants) != 2 {
			t.Fatalf("migrated source/candidate mismatch: source=%+v candidate=%+v", source.Key, candidate.Key)
		}
		if fullMetrics.Calls != 17 || identityMetrics.Calls != fullMetrics.Calls {
			t.Fatalf("migrated Legacy read costs changed: full_GET=%d identity_GET=%d; expected both 17", fullMetrics.Calls, identityMetrics.Calls)
		}
		t.Logf("synthetic migrated Legacy: full_GET=%d identity_only_GET=%d identity_then_full_GET=%d variants=%d full_path_GET={%s} identity_path_GET={%s}",
			fullMetrics.Calls, identityMetrics.Calls, identityMetrics.Calls+fullMetrics.Calls, len(source.Variants), fullMetrics.pathSummary(), identityMetrics.pathSummary())
	})
}

func TestWB06D33EvidenceCheckpointSegmentCapacity(t *testing.T) {
	wb06D33EvidenceOnly(t)
	for _, sites := range []int{3, 5} {
		t.Run(fmt.Sprintf("sites=%d", sites), func(t *testing.T) {
			sample := wb06D33BuildSample(t, 100, sites, 100, 500, 0)
			source, metrics, segments, snapshots, final, writeBytes := wb06D33RunSegmentedRead(t, sample)
			aliases := 0
			for _, variant := range source.Variants {
				aliases += len(variant.Aliases)
			}
			if len(source.Variants) != 100 || aliases != 100*sites {
				t.Fatalf("incomplete Family: variants=%d aliases=%d", len(source.Variants), aliases)
			}
			wantSourceGETs := 1 + 3*100 + 3*100*sites
			wantSegments := (wantSourceGETs + (maxImportSourceCalls - importSegmentReserve) - 1) /
				(maxImportSourceCalls - importSegmentReserve)
			if segments != wantSegments || len(snapshots) != wantSegments-1 {
				t.Fatalf("segments=%d checkpoints=%d; want %d and %d", segments, len(snapshots), wantSegments, wantSegments-1)
			}
			var checkpoint importSelectedCheckpoint
			if err := json.Unmarshal(final, &checkpoint); err != nil {
				t.Fatal(err)
			}
			if len(checkpoint.Reads) != wantSourceGETs || len(checkpoint.Reads) > importSegmentReads || len(final) > importSegmentBytes {
				t.Fatalf("checkpoint records=%d want=%d bytes=%d", len(checkpoint.Reads), wantSourceGETs, len(final))
			}
			wantAnchorGETs := segments * 4
			if metrics.Calls != wantSourceGETs+wantAnchorGETs {
				t.Fatalf("actual GETs including fresh anchors=%d want=%d", metrics.Calls, wantSourceGETs+wantAnchorGETs)
			}
			t.Logf("synthetic 100-SKU x %d-site Family: segments=%d source_GET=%d anchor_GET=%d total_GET=%d checkpoint_records=%d final_checkpoint_bytes=%d intermediate_checkpoint_write_bytes=%d response_bytes=%d path_GET={%s}",
				sites, segments, wantSourceGETs, wantAnchorGETs, metrics.Calls, len(checkpoint.Reads), len(final), writeBytes, metrics.Bytes, metrics.pathSummary())
		})
	}
}

func TestWB06D33CheckpointLimitsFailClosed(t *testing.T) {
	p := importSelectedCheckpoint{Version: importSegmentVersion}
	for i := 0; i < importSegmentReads; i++ {
		p.Reads = append(p.Reads, importSegmentRead{Path: fmt.Sprintf("/probe/%d", i), Body: json.RawMessage("{}")})
	}
	cursor := len(p.Reads)
	get := p.getter(func(string, any) error { return errors.New("unexpected fresh read") }, &cursor)
	var raw json.RawMessage
	if err := get("/overflow", &raw); !errors.Is(err, ErrImportCheckpointLimit) {
		t.Fatalf("read-count limit error=%v", err)
	}
	tooLarge := importSelectedCheckpoint{Version: importSegmentVersion, Reads: []importSegmentRead{{
		Path: "/probe/large", Body: json.RawMessage("\"" + strings.Repeat("x", importSegmentBytes) + "\""),
	}}}
	if _, err := tooLarge.encode(); !errors.Is(err, ErrImportCheckpointLimit) {
		t.Fatalf("encoded checkpoint limit error=%v", err)
	}
}

func TestWB06D33ReadCacheScopeAndErrorRules(t *testing.T) {
	accessA, marketsA := sha256.Sum256([]byte("access-a")), sha256.Sum256([]byte("markets-a"))
	scopeA := wb06D33CacheScope(wb06D33Owner, wb06D33Merchant, accessA, marketsA, "v2")
	var cache wb06D33ReadCache
	var calls int
	fetch := func(path string, target any) error {
		calls++
		return json.Unmarshal(json.RawMessage("{\"id\":\"U1\"}"), target)
	}
	for i := 0; i < 2; i++ {
		var got map[string]string
		if err := cache.getter(scopeA, fetch, nil)("/user-products/U1", &got); err != nil {
			t.Fatal(err)
		}
	}
	if calls != 1 || cache.Hits != 1 {
		t.Fatalf("same-scope cache calls=%d hits=%d", calls, cache.Hits)
	}
	scopeB := wb06D33CacheScope("22222222-2222-4222-8222-222222222222", wb06D33Merchant, accessA, marketsA, "v2")
	scopeC := wb06D33CacheScope(wb06D33Owner, wb06D33Merchant, sha256.Sum256([]byte("access-b")), marketsA, "v2")
	scopeD := wb06D33CacheScope(wb06D33Owner, wb06D33Merchant, accessA, sha256.Sum256([]byte("markets-b")), "v2")
	scopeE := wb06D33CacheScope(wb06D33Owner, wb06D33Merchant, accessA, marketsA, "v3")
	for _, scope := range []string{scopeB, scopeC, scopeD, scopeE} {
		var got map[string]string
		if err := cache.getter(scope, fetch, nil)("/user-products/U1", &got); err != nil {
			t.Fatal(err)
		}
	}
	if calls != 5 {
		t.Fatalf("cache crossed owner/token/markets/API-version boundary: calls=%d", calls)
	}
	var failedCache wb06D33ReadCache
	attempts := 0
	flaky := func(_ string, target any) error {
		attempts++
		if attempts == 1 {
			return ErrListingTransport
		}
		return json.Unmarshal(json.RawMessage("{\"id\":\"U1\"}"), target)
	}
	var got map[string]string
	if err := failedCache.getter(scopeA, flaky, nil)("/probe", &got); !errors.Is(err, ErrListingTransport) {
		t.Fatalf("first error=%v", err)
	}
	if err := failedCache.getter(scopeA, flaky, nil)("/probe", &got); err != nil {
		t.Fatalf("second fetch after error: %v", err)
	}
	if attempts != 2 {
		t.Fatalf("error response was cached: attempts=%d", attempts)
	}
}

func TestWB06D33MigrationErrorClassificationMatrix(t *testing.T) {
	now := time.Now()
	path := "/marketplace/items/CBT90/migration_live_listing"
	cases := []struct {
		name string
		code int
		body string
		wait bool
	}{
		{"exact UPTIN pending", http.StatusBadRequest, "{\"message\":\"The item variations are not migrated yet\"}", true},
		{"other 400", http.StatusBadRequest, "{\"message\":\"Other bad request\"}", false},
		{"unauthorized", http.StatusUnauthorized, "{\"message\":\"Unauthorized\"}", false},
		{"not found", http.StatusNotFound, "{\"message\":\"Not found\"}", false},
		{"rate limited", http.StatusTooManyRequests, "{\"message\":\"Rate limited\"}", false},
		{"server error", http.StatusServiceUnavailable, "{\"message\":\"Unavailable\"}", false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			err := classifyImportMigrationWait(path, tc.code, []byte(tc.body), "120", now)
			_, wait := importMigrationWaitDelay(err, now)
			if wait != tc.wait {
				t.Fatalf("wait=%v want=%v err=%v", wait, tc.wait, err)
			}
		})
	}
}

// Separate gate values in one process do not share Retry-After state. This
// does not model shared coordination across processes or replicas.
func TestWB06D33CooldownIsProcessLocal(t *testing.T) {
	var first, second importSourceRequestGate
	first.interval, second.interval = time.Nanosecond, time.Nanosecond
	ctx, cancel := context.WithTimeout(context.Background(), time.Second)
	defer cancel()
	if err := first.acquire(ctx); err != nil {
		t.Fatal(err)
	}
	first.release(http.StatusTooManyRequests, "30")
	started := time.Now()
	if err := second.acquire(ctx); err != nil {
		t.Fatal(err)
	}
	elapsed := time.Since(started)
	second.release(http.StatusOK, "")
	if !first.retryUntil.After(time.Now()) || !second.retryUntil.IsZero() {
		t.Fatal("independent gate unexpectedly shared cooldown state")
	}
	t.Logf("two independent in-process gate values: second proceeded after %s while first retained 30s Retry-After; cross-process/shared-quota coordination remains unproven", elapsed)
}

// GET/op, response-B/op and per-path GET/op are deterministic fixture counters.
// ns/op is host- and scheduler-sensitive; treat it as diagnostic, not a decision metric.
func BenchmarkWB06D33ReadCost(b *testing.B) {
	for _, skus := range []int{1, 10, 20, 50, 100} {
		for _, sites := range []int{1, 3, 5} {
			sample := wb06D33BuildSample(b, skus, sites, 100, 500, 0)
			b.Run(fmt.Sprintf("sku=%d/sites=%d/full-per-selection", skus, sites), func(b *testing.B) {
				var totalGETs int64
				var totalBytes int64
				totalPathGETs := make(map[string]int64, len(wb06D33PathCategories))
				b.ResetTimer()
				for i := 0; i < b.N; i++ {
					var metrics wb06D33Metrics
					wb06D33ReadAll(b, sample, &metrics)
					totalGETs += int64(metrics.Calls)
					totalBytes += metrics.Bytes
					wb06D33AddPathCounts(totalPathGETs, &metrics)
				}
				b.ReportMetric(float64(totalGETs)/float64(b.N), "GET/op")
				b.ReportMetric(float64(totalBytes)/float64(b.N), "response-B/op")
				wb06D33ReportPathMetrics(b, totalPathGETs)
			})
			b.Run(fmt.Sprintf("sku=%d/sites=%d/identity-plus-one-full", skus, sites), func(b *testing.B) {
				var totalGETs int64
				var totalBytes int64
				totalPathGETs := make(map[string]int64, len(wb06D33PathCategories))
				b.ResetTimer()
				for i := 0; i < b.N; i++ {
					var metrics wb06D33Metrics
					wb06D33IdentityThenFull(b, sample, &metrics)
					totalGETs += int64(metrics.Calls)
					totalBytes += metrics.Bytes
					wb06D33AddPathCounts(totalPathGETs, &metrics)
				}
				b.ReportMetric(float64(totalGETs)/float64(b.N), "GET/op")
				b.ReportMetric(float64(totalBytes)/float64(b.N), "response-B/op")
				wb06D33ReportPathMetrics(b, totalPathGETs)
			})
			b.Run(fmt.Sprintf("sku=%d/sites=%d/cache-prototype", skus, sites), func(b *testing.B) {
				var totalGETs int64
				var totalBytes int64
				var totalHits int64
				var totalMisses int64
				totalPathGETs := make(map[string]int64, len(wb06D33PathCategories))
				b.ResetTimer()
				for i := 0; i < b.N; i++ {
					var metrics wb06D33Metrics
					var cache wb06D33ReadCache
					accessHash := sha256.Sum256([]byte("synthetic-access-snapshot"))
					marketsHash := sha256.Sum256([]byte("synthetic-market-snapshot"))
					scope := wb06D33CacheScope(sample.Owner, sample.Merchant, accessHash, marketsHash, "v2")
					for _, row := range sample.Rows {
						get := cache.getter(scope, wb06D33Getter(sample.Fixtures, &metrics), wb06D33FreshAnchor(row))
						_, err := readImportSource(sample.Owner, sample.Merchant, sample.Markets, row.Scope, row.Child, row.Item, get)
						if err != nil {
							b.Fatalf("cached full read %s: %v", row.Item, err)
						}
					}
					totalGETs += int64(metrics.Calls)
					totalBytes += metrics.Bytes
					totalHits += int64(cache.Hits)
					totalMisses += int64(cache.Misses)
					wb06D33AddPathCounts(totalPathGETs, &metrics)
				}
				b.ReportMetric(float64(totalGETs)/float64(b.N), "GET/op")
				b.ReportMetric(float64(totalBytes)/float64(b.N), "response-B/op")
				b.ReportMetric(float64(totalHits)/float64(b.N), "cache-hit/op")
				b.ReportMetric(float64(totalMisses)/float64(b.N), "cache-miss/op")
				wb06D33ReportPathMetrics(b, totalPathGETs)
			})
		}
	}
}

func TestWB06D33EvidenceReadCostMatrix(t *testing.T) {
	wb06D33EvidenceOnly(t)
	const repeats = 3
	for _, skus := range []int{1, 10, 20, 50, 100} {
		for _, sites := range []int{1, 3, 5} {
			sample := wb06D33BuildSample(t, skus, sites, 100, 500, 0)
			t.Run(fmt.Sprintf("sku=%d/sites=%d", skus, sites), func(t *testing.T) {
				runStrategy := func(name string, run func(*wb06D33Metrics) (int, int)) int64 {
					var totalGETs int64
					var totalBytes int64
					var totalHits int64
					var totalMisses int64
					totalPathGETs := make(map[string]int64, len(wb06D33PathCategories))
					var before, after runtime.MemStats
					runtime.ReadMemStats(&before)
					started := time.Now()
					for i := 0; i < repeats; i++ {
						var metrics wb06D33Metrics
						hits, misses := run(&metrics)
						totalGETs += int64(metrics.Calls)
						totalBytes += metrics.Bytes
						totalHits += int64(hits)
						totalMisses += int64(misses)
						wb06D33AddPathCounts(totalPathGETs, &metrics)
					}
					elapsed := time.Since(started)
					runtime.ReadMemStats(&after)
					pathParts := make([]string, 0, len(wb06D33PathCategories))
					for _, category := range wb06D33PathCategories {
						pathParts = append(pathParts, fmt.Sprintf("%s=%.1f", category, float64(totalPathGETs[category])/repeats))
					}
					t.Logf("%s: GET/op=%.1f response-B/op=%.1f alloc-B/op=%.1f allocs/op=%.1f ns/op=%.0f cache-hit/op=%.1f cache-miss/op=%.1f path_GET/op={%s}",
						name, float64(totalGETs)/repeats, float64(totalBytes)/repeats,
						float64(after.TotalAlloc-before.TotalAlloc)/repeats,
						float64(after.Mallocs-before.Mallocs)/repeats,
						float64(elapsed.Nanoseconds())/repeats,
						float64(totalHits)/repeats, float64(totalMisses)/repeats, strings.Join(pathParts, ","))
					return totalGETs / repeats
				}

				fullGETsPerFamily := int64(1 + 3*skus + 3*skus*sites)
				wantFull := int64(len(sample.Rows)) * fullGETsPerFamily
				wantStaged := int64(len(sample.Rows)*6) + fullGETsPerFamily
				baseline := runStrategy("full-per-selection", func(metrics *wb06D33Metrics) (int, int) {
					wb06D33ReadAll(t, sample, metrics)
					return 0, 0
				})
				staged := runStrategy("identity-plus-one-full", func(metrics *wb06D33Metrics) (int, int) {
					wb06D33IdentityThenFull(t, sample, metrics)
					return 0, 0
				})
				cached := runStrategy("cache-prototype", func(metrics *wb06D33Metrics) (int, int) {
					var cache wb06D33ReadCache
					accessHash := sha256.Sum256([]byte("synthetic-access-snapshot"))
					marketsHash := sha256.Sum256([]byte("synthetic-market-snapshot"))
					scope := wb06D33CacheScope(sample.Owner, sample.Merchant, accessHash, marketsHash, "v2")
					for _, row := range sample.Rows {
						get := cache.getter(scope, wb06D33Getter(sample.Fixtures, metrics), wb06D33FreshAnchor(row))
						if _, err := readImportSource(sample.Owner, sample.Merchant, sample.Markets, row.Scope, row.Child, row.Item, get); err != nil {
							t.Fatalf("cached full read %s: %v", row.Item, err)
						}
					}
					return cache.Hits, cache.Misses
				})
				if baseline != wantFull || staged != wantStaged {
					t.Fatalf("GET matrix mismatch: baseline=%d staged=%d; want baseline=%d staged=%d", baseline, staged, wantFull, wantStaged)
				}
				if cached <= 0 {
					t.Fatalf("cache prototype made no successful GETs: %d", cached)
				}
			})
		}
	}
}

func wb06D33MeasureGateContention(tb testing.TB, interval time.Duration, largeRequests, samples int) ([]int64, []int64) {
	tb.Helper()
	waitNanos := make([]int64, 0, samples)
	largeNanos := make([]int64, 0, samples)
	for i := 0; i < samples; i++ {
		gate := importSourceRequestGate{interval: interval}
		start := make(chan struct{})
		longAcquired := make(chan struct{})
		smallAttempting := make(chan struct{})
		done := make(chan struct{}, 2)
		var smallWait int64
		var largeElapsed int64
		go func() {
			<-start
			longStarted := time.Now()
			if gate.acquire(context.Background()) != nil {
				tb.Error("large task initial gate acquire failed")
				close(longAcquired)
				done <- struct{}{}
				return
			}
			close(longAcquired)
			// The short goroutine signals immediately before acquire. Keep the
			// first request slot held briefly so it can queue before the long
			// task attempts its next request.
			<-smallAttempting
			time.Sleep(5 * time.Millisecond)
			gate.release(http.StatusOK, "")
			for n := 1; n < largeRequests; n++ {
				if gate.acquire(context.Background()) != nil {
					tb.Error("large task gate acquire failed")
					break
				}
				gate.release(http.StatusOK, "")
			}
			largeElapsed = time.Since(longStarted).Nanoseconds()
			done <- struct{}{}
		}()
		go func() {
			<-longAcquired
			close(smallAttempting)
			at := time.Now()
			if gate.acquire(context.Background()) != nil {
				tb.Error("small task gate acquire failed")
			} else {
				smallWait = time.Since(at).Nanoseconds()
				gate.release(http.StatusOK, "")
			}
			done <- struct{}{}
		}()
		close(start)
		<-done
		<-done
		waitNanos = append(waitNanos, smallWait)
		largeNanos = append(largeNanos, largeElapsed)
	}
	slices.Sort(waitNanos)
	slices.Sort(largeNanos)
	return waitNanos, largeNanos
}

func wb06D33P95Index(n int) int {
	if n <= 0 {
		return 0
	}
	index := (n*95+99)/100 - 1
	if index >= n {
		return n - 1
	}
	if index < 0 {
		return 0
	}
	return index
}

func TestWB06D33EvidenceGateContentionMatrix(t *testing.T) {
	wb06D33EvidenceOnly(t)
	for _, interval := range []time.Duration{25 * time.Millisecond, importSourceRequestInterval} {
		for _, largeRequests := range []int{10, 50} {
			t.Run(fmt.Sprintf("interval=%s/large-task-requests=%d", interval, largeRequests), func(t *testing.T) {
				waitNanos, largeNanos := wb06D33MeasureGateContention(t, interval, largeRequests, 5)
				if len(waitNanos) != 5 || len(largeNanos) != 5 {
					t.Fatalf("gate samples short=%d large=%d; want 5", len(waitNanos), len(largeNanos))
				}
				minimumShortWait := int64(interval / 2)
				maximumShortWait := int64(3*interval + 50*time.Millisecond)
				minimumLargeDuration := int64(time.Duration(largeRequests-1) * interval * 3 / 4)
				for sample, wait := range waitNanos {
					if wait < minimumShortWait || wait > maximumShortWait {
						t.Fatalf("short waiter sample %d=%s; want pacing wait in [%s,%s], indicating it queued ahead of the remaining long-task requests",
							sample+1, time.Duration(wait), time.Duration(minimumShortWait), time.Duration(maximumShortWait))
					}
				}
				for sample, elapsed := range largeNanos {
					if elapsed < minimumLargeDuration {
						t.Fatalf("large task sample %d=%s; want at least %s for %d paced requests",
							sample+1, time.Duration(elapsed), time.Duration(minimumLargeDuration), largeRequests)
					}
				}
				index := wb06D33P95Index(len(waitNanos))
				t.Logf("long-task-first FIFO gate contention: interval=%s large_requests=%d samples=%d small_p50_ms=%.2f small_p95_ms=%.2f large_p50_ms=%.2f large_p95_ms=%.2f (five samples; p95 is the sample maximum, diagnostic only; each short wait must stay within three pacing intervals)",
					interval, largeRequests, len(waitNanos),
					float64(waitNanos[(len(waitNanos)-1)/2])/float64(time.Millisecond),
					float64(waitNanos[index])/float64(time.Millisecond),
					float64(largeNanos[(len(largeNanos)-1)/2])/float64(time.Millisecond),
					float64(largeNanos[index])/float64(time.Millisecond))
			})
		}
	}
}

func BenchmarkWB06D33GateContention(b *testing.B) {
	for _, interval := range []time.Duration{25 * time.Millisecond, importSourceRequestInterval} {
		for _, largeRequests := range []int{10, 50} {
			b.Run(fmt.Sprintf("interval=%s/large-task-requests=%d", interval, largeRequests), func(b *testing.B) {
				waitNanos, largeNanos := wb06D33MeasureGateContention(b, interval, largeRequests, b.N)
				if len(waitNanos) == 0 {
					return
				}
				index := wb06D33P95Index(len(waitNanos))
				b.ReportMetric(float64(waitNanos[(len(waitNanos)-1)/2])/float64(time.Millisecond), "small-p50-ms/op")
				b.ReportMetric(float64(waitNanos[index])/float64(time.Millisecond), "small-p95-ms/op")
				b.ReportMetric(float64(largeNanos[(len(largeNanos)-1)/2])/float64(time.Millisecond), "large-p50-ms/op")
				b.ReportMetric(float64(largeNanos[index])/float64(time.Millisecond), "large-p95-ms/op")
			})
		}
	}
}

func wb06D33SQLState(err error) string {
	var state interface{ SQLState() string }
	if errors.As(err, &state) {
		return state.SQLState()
	}
	return ""
}

func TestWB06D33EvidencePostgresCheckpointToastStorage(t *testing.T) {
	wb06D33EvidenceOnly(t)
	requirePostgres := wb06D33RequirePostgres(t)
	_, db, _, _ := setupRefreshTest(t)
	ctx, cancel := context.WithTimeout(context.Background(), 45*time.Second)
	defer cancel()
	var version int
	if err := db.QueryRow(ctx, "SELECT current_setting('server_version_num')::int").Scan(&version); err != nil {
		t.Fatal(err)
	}
	if version < 170000 || version >= 180000 {
		wb06D33SkipOrFailPostgres(t, requirePostgres, fmt.Sprintf("D3.3 TOAST sample requires PostgreSQL 17; got server_version_num=%d", version))
	}
	sample := wb06D33BuildSample(t, 100, 5, 100, 500, 0)
	_, _, _, snapshots, _, _ := wb06D33RunSegmentedRead(t, sample)
	if len(snapshots) == 0 {
		t.Fatal("100 SKU sample did not produce checkpoint evidence")
	}
	conn, err := db.Acquire(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Release()
	table := fmt.Sprintf("wb06d33_checkpoint_toast_%d", time.Now().UnixNano())
	qualified := "pg_temp." + table
	if _, err := conn.Exec(ctx, "CREATE TEMP TABLE "+table+" (id text PRIMARY KEY, body bytea NOT NULL)"); err != nil {
		if wb06D33SQLState(err) == "42501" {
			wb06D33SkipOrFailPostgres(t, requirePostgres, fmt.Sprintf("TOAST probe requires TEMP privilege on the test database: %v", err))
		}
		t.Fatal(err)
	}
	defer func() {
		if _, err := conn.Exec(context.Background(), "DROP TABLE IF EXISTS "+qualified); err != nil {
			t.Errorf("drop temporary D3.3 TOAST probe: %v", err)
		}
	}()
	// A temporary table is sufficient for TOAST/compression and relation-size
	// measurements; it avoids requiring CREATE on the shared app schema.
	for i, snapshot := range snapshots {
		var err error
		if i == 0 {
			_, err = conn.Exec(ctx, "INSERT INTO "+qualified+" (id,body) VALUES ('checkpoint',$1)", snapshot)
		} else {
			_, err = conn.Exec(ctx, "UPDATE "+qualified+" SET body=$1 WHERE id='checkpoint'", snapshot)
		}
		if err != nil {
			t.Fatal(err)
		}
	}
	var plainBytes, storedBytes, relationBytes, totalRelationBytes, toastBytes int64
	if err := conn.QueryRow(ctx, fmt.Sprintf(
		"SELECT octet_length(body)::bigint, pg_column_size(body)::bigint FROM %s WHERE id='checkpoint'", qualified,
	)).Scan(&plainBytes, &storedBytes); err != nil {
		t.Fatal(err)
	}
	if err := conn.QueryRow(ctx, "SELECT pg_relation_size(c.oid), pg_total_relation_size(c.oid), CASE WHEN c.reltoastrelid = 0::oid THEN 0 ELSE pg_relation_size(c.reltoastrelid) END FROM pg_class c WHERE c.oid=$1::regclass", qualified).Scan(
		&relationBytes, &totalRelationBytes, &toastBytes,
	); err != nil {
		t.Fatal(err)
	}
	var allocated runtime.MemStats
	runtime.ReadMemStats(&allocated)
	t.Logf("PG17 checkpoint TOAST sample: snapshots=%d last_persisted_encoded_bytes=%d stored_column_bytes=%d table_bytes=%d total_relation_bytes=%d toast_bytes=%d process_heap_alloc_after_bytes=%d (process-wide snapshot; not attributable to this probe)",
		len(snapshots), plainBytes, storedBytes, relationBytes, totalRelationBytes, toastBytes, allocated.HeapAlloc)
}

func TestWB06D33EvidencePostgresCheckpointWALCost(t *testing.T) {
	wb06D33EvidenceOnly(t)
	requirePostgres := wb06D33RequirePostgres(t)
	_, db, _, _ := setupRefreshTest(t)
	ctx, cancel := context.WithTimeout(context.Background(), 45*time.Second)
	defer cancel()
	var version int
	if err := db.QueryRow(ctx, "SELECT current_setting('server_version_num')::int").Scan(&version); err != nil {
		t.Fatal(err)
	}
	if version < 170000 || version >= 180000 {
		wb06D33SkipOrFailPostgres(t, requirePostgres, fmt.Sprintf("D3.3 WAL sample requires PostgreSQL 17; got server_version_num=%d", version))
	}
	sample := wb06D33BuildSample(t, 100, 5, 100, 500, 0)
	_, _, _, snapshots, _, _ := wb06D33RunSegmentedRead(t, sample)
	if len(snapshots) == 0 {
		t.Fatal("100 SKU sample did not produce checkpoint evidence")
	}
	conn, err := db.Acquire(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Release()
	table := fmt.Sprintf("wb06d33_checkpoint_wal_%d", time.Now().UnixNano())
	qualified := "pg_temp." + table
	if _, err := conn.Exec(ctx, "CREATE TEMP TABLE "+table+" (id text PRIMARY KEY, body bytea NOT NULL)"); err != nil {
		if wb06D33SQLState(err) == "42501" {
			wb06D33SkipOrFailPostgres(t, requirePostgres, fmt.Sprintf("WAL probe requires TEMP privilege on the test database: %v", err))
		}
		t.Fatal(err)
	}
	defer func() {
		if _, err := conn.Exec(context.Background(), "DROP TABLE IF EXISTS "+qualified); err != nil {
			t.Errorf("drop temporary D3.3 WAL probe: %v", err)
		}
	}()
	var totalWAL int64
	for i, snapshot := range snapshots {
		statement := fmt.Sprintf("EXPLAIN (ANALYZE, WAL, FORMAT JSON) INSERT INTO %s (id,body) VALUES ('checkpoint',$1)", qualified)
		if i > 0 {
			statement = fmt.Sprintf("EXPLAIN (ANALYZE, WAL, FORMAT JSON) UPDATE %s SET body=$1 WHERE id='checkpoint'", qualified)
		}
		var explainJSON []byte
		if err := conn.QueryRow(ctx, statement, snapshot).Scan(&explainJSON); err != nil {
			t.Fatalf("checkpoint write %d EXPLAIN WAL: %v", i+1, err)
		}
		var explain []map[string]any
		if err := json.Unmarshal(explainJSON, &explain); err != nil || len(explain) == 0 {
			t.Fatalf("checkpoint write %d invalid EXPLAIN JSON %q: %v", i+1, explainJSON, err)
		}
		plan, ok := explain[0]["Plan"].(map[string]any)
		if !ok {
			t.Fatalf("checkpoint write %d EXPLAIN plan missing: %s", i+1, explainJSON)
		}
		walBytes, ok := plan["WAL Bytes"].(float64)
		if !ok {
			t.Fatalf("checkpoint write %d EXPLAIN WAL Bytes missing: %s", i+1, explainJSON)
		}
		totalWAL += int64(walBytes)
	}
	t.Logf("PG17 checkpoint WAL sample: snapshots=%d wal_bytes_sum_from_per_statement_explain=%d (excludes table DDL and transaction commit records; no server-wide LSN delta)",
		len(snapshots), totalWAL)
}

func TestWB06D33CachedSourceEquivalence(t *testing.T) {
	sample := wb06D33BuildSample(t, 10, 3, 30, 500, 0)
	var baselineMetrics, cachedMetrics wb06D33Metrics
	var cache wb06D33ReadCache
	hash := sha256.Sum256([]byte("synthetic"))
	scope := wb06D33CacheScope(sample.Owner, sample.Merchant, hash, hash, "v2")
	for _, row := range sample.Rows {
		want, err := readImportSource(sample.Owner, sample.Merchant, sample.Markets, row.Scope, row.Child, row.Item, wb06D33Getter(sample.Fixtures, &baselineMetrics))
		if err != nil {
			t.Fatal(err)
		}
		got, err := readImportSource(sample.Owner, sample.Merchant, sample.Markets, row.Scope, row.Child, row.Item, cache.getter(scope, wb06D33Getter(sample.Fixtures, &cachedMetrics), wb06D33FreshAnchor(row)))
		if err != nil || !reflect.DeepEqual(want, got) {
			t.Fatalf("cached source mismatch for %s: %v", row.Item, err)
		}
	}
	if cachedMetrics.Calls >= baselineMetrics.Calls || cache.Hits == 0 {
		t.Fatal("cache prototype did not reduce fixed-fixture GETs")
	}
	t.Logf("synthetic cached full-source equivalence: rows=%d full_GET=%d cached_GET=%d hits=%d misses=%d full_path_GET={%s} cached_path_GET={%s}", len(sample.Rows), baselineMetrics.Calls, cachedMetrics.Calls, cache.Hits, cache.Misses, baselineMetrics.pathSummary(), cachedMetrics.pathSummary())
}

func TestWB06D33EvidenceRawSelectionMatrix(t *testing.T) {
	wb06D33EvidenceOnly(t)
	for _, count := range []int{1, 10, 20, 50, 100} {
		t.Run(fmt.Sprintf("selections=%d", count), func(t *testing.T) {
			sample := wb06D33BuildSample(t, 20, 5, count, 500, 0)
			var baseline, staged wb06D33Metrics
			wb06D33ReadAll(t, sample, &baseline)
			wb06D33IdentityThenFull(t, sample, &staged)
			if len(sample.Rows) != count {
				t.Fatal("incorrect selection count")
			}
			t.Logf("fixed 20-SKU/5-site Family: selections=%d full_GET=%d staged_GET=%d delta=%.2f%% full_bytes=%d staged_bytes=%d full_path_GET={%s} staged_path_GET={%s}", count, baseline.Calls, staged.Calls, 100*(float64(staged.Calls)/float64(baseline.Calls)-1), baseline.Bytes, staged.Bytes, baseline.pathSummary(), staged.pathSummary())
		})
	}
}

func TestWB06D33EvidenceFamilyDistributionCrossover(t *testing.T) {
	wb06D33EvidenceOnly(t)
	cases := []struct {
		rows     int
		families int
		skus     int
		sites    int
	}{
		// Earlier 20-SKU/5-site batch-distribution samples.
		{1, 1, 20, 5},
		{3, 1, 20, 5},
		{3, 3, 20, 5},
		{10, 1, 20, 5},
		{10, 2, 20, 5},
		{10, 5, 20, 5},
		{10, 10, 20, 5},
		// Single-selection overhead across small, typical and large Families.
		{1, 1, 1, 1},
		{1, 1, 1, 5},
		{1, 1, 10, 5},
		{1, 1, 100, 5},
		// Two selected rows in the same Family.
		{2, 1, 1, 5},
		{2, 1, 10, 5},
		{2, 1, 20, 5},
		{2, 1, 100, 5},
		// Two selected rows in distinct Families.
		{2, 2, 1, 1},
		{2, 2, 1, 5},
		{2, 2, 10, 5},
		{2, 2, 20, 5},
		{2, 2, 100, 5},
	}
	for _, tc := range cases {
		t.Run(fmt.Sprintf("rows=%d/families=%d/skus=%d/sites=%d", tc.rows, tc.families, tc.skus, tc.sites), func(t *testing.T) {
			if tc.rows%tc.families != 0 {
				t.Fatalf("rows=%d not divisible by Family groups=%d", tc.rows, tc.families)
			}
			rowsPerFamily := tc.rows / tc.families
			merged := wb06D33Sample{
				Owner: wb06D33Owner, Merchant: wb06D33Merchant,
				Fixtures: make(map[string]json.RawMessage), SKUs: tc.skus, Sites: tc.sites,
			}
			groups := make([]wb06D33Sample, 0, tc.families)
			for i := 0; i < tc.families; i++ {
				group := wb06D33BuildSample(t, tc.skus, tc.sites, rowsPerFamily, 500+i, i*100)
				if len(group.Rows) != rowsPerFamily {
					t.Fatalf("Family group %d generated %d rows; want %d", i, len(group.Rows), rowsPerFamily)
				}
				if i == 0 {
					merged.Markets = group.Markets
				}
				for path, raw := range group.Fixtures {
					if _, exists := merged.Fixtures[path]; exists {
						t.Fatalf("fixture collision across Family groups: %s", path)
					}
					merged.Fixtures[path] = raw
				}
				merged.Rows = append(merged.Rows, group.Rows...)
				groups = append(groups, group)
			}
			var baseline, staged wb06D33Metrics
			wb06D33ReadAll(t, merged, &baseline)
			for _, group := range groups {
				wb06D33IdentityThenFull(t, group, &staged)
			}
			fullGETsPerFamily := 1 + 3*tc.skus + 3*tc.skus*tc.sites
			wantBaseline := tc.rows * fullGETsPerFamily
			wantStaged := tc.rows*6 + tc.families*fullGETsPerFamily
			if baseline.Calls != wantBaseline || staged.Calls != wantStaged {
				t.Fatalf("rows=%d families=%d SKU=%d sites=%d GET baseline=%d staged=%d; want %d and %d",
					tc.rows, tc.families, tc.skus, tc.sites, baseline.Calls, staged.Calls, wantBaseline, wantStaged)
			}
			delta := 100 * (float64(staged.Calls)/float64(baseline.Calls) - 1)
			t.Logf("synthetic Family-distribution crossover: rows=%d families=%d rows_per_family=%d family_SKUs=%d sites=%d full_GET_per_family=%d baseline_GET=%d identity_plus_group_full_GET=%d delta=%.2f%% baseline_path_GET={%s} staged_path_GET={%s}",
				tc.rows, tc.families, rowsPerFamily, tc.skus, tc.sites, fullGETsPerFamily,
				baseline.Calls, staged.Calls, delta, baseline.pathSummary(), staged.pathSummary())
		})
	}
}

func TestWB06D33EvidenceMigrationPollCost(t *testing.T) {
	wb06D33EvidenceOnly(t)
	const migrationPath = "/marketplace/items/CBT90/migration_live_listing"
	const pendingBody = "{\"message\":\"The item variations are not migrated yet\"}"
	markets := []Marketplace{{UserID: json.Number("987654"), SiteID: "MLB", LogisticType: "remote"}}
	scope := ListingScope{Site: "MLB", Logistic: "remote"}
	fixtures := make(map[string]json.RawMessage)
	for path, body := range wb06D32Fixture(wb06D33Merchant) {
		fixtures[path] = json.RawMessage(body)
	}
	for _, tc := range []struct {
		name        string
		priorClaims int
		retryAfter  string
	}{
		{"default", 0, ""},
		{"prior-six-claims", 6, ""},
		{"longer-provider-delay", 0, "3600"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var metrics wb06D33Metrics
			start := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
			now := start
			polls := 0
			for {
				fetch := wb06D33Getter(fixtures, &metrics)
				get := func(path string, target any) error {
					if path == migrationPath {
						metrics.record(path, []byte(pendingBody))
						return classifyImportMigrationWait(path, http.StatusBadRequest, []byte(pendingBody), tc.retryAfter, now)
					}
					return fetch(path, target)
				}
				_, err := readImportSource(wb06D33Owner, wb06D33Merchant, markets, scope, "987654", "MLB90", get)
				delay, waiting := importMigrationWaitDelay(err, now)
				if !waiting {
					t.Fatalf("expected pending migration, got %v", err)
				}
				polls++
				delay = max(delay, importMigrationPollBackoff(tc.priorClaims+polls))
				next := now.Add(delay)
				if !next.Before(start.Add(importMigrationLifetime)) {
					break
				}
				now = next
			}
			if metrics.Calls != polls*3 || polls < 1 || polls > 1440 {
				t.Fatalf("polls=%d GETs=%d", polls, metrics.Calls)
			}
			t.Logf("synthetic migration schedule: prior_claims=%d retry_after=%q polls=%d GET=%d GET_per_poll=3 last_poll_age=%s path_GET={%s} (100 parallel tasks projected_GET=%d; excludes network/429/auth overhead)", tc.priorClaims, tc.retryAfter, polls, metrics.Calls, now.Sub(start), metrics.pathSummary(), metrics.Calls*100)
		})
	}
}
