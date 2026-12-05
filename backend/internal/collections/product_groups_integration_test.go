package collections_test

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"sync"
	"testing"
	"time"

	"github.com/Fan6512/una-seller/backend/internal/collections"
	"github.com/Fan6512/una-seller/backend/migrations"
)

func saveProductGroupSource(t *testing.T, ctx context.Context, store *collections.Store, owner string, n int) collections.Product {
	t.Helper()
	input := collections.Input{
		Platform: "amazon", Site: "US",
		SourceURL:    fmt.Sprintf("https://www.amazon.com/dp/B0G%07d", n),
		Status:       "complete",
		Title:        collections.Field[string]{Present: true, Value: fmt.Sprintf("Synthetic same-product source %d", n)},
		Description:  collections.Field[string]{Present: true, Value: "Synthetic source description"},
		BulletPoints: collections.Field[[]string]{Present: true, Value: []string{"Synthetic feature one", "Synthetic feature two"}},
		Images: collections.Field[[]collections.ImageInput]{Present: true, Value: []collections.ImageInput{
			{URL: fmt.Sprintf("https://example.com/group-%d-main.jpg", n), Type: "main"},
		}},
	}
	product, _, err := store.Save(ctx, owner, input)
	if err != nil {
		t.Fatalf("save source %d: %v", n, err)
	}
	return product
}

func productGroupStringPtr(value string) *string { return &value }

func TestPostgresProductGroupLifecycleConcurrencyAndTransfer(t *testing.T) {
	dsn := os.Getenv("TEST_DATABASE_URL")
	if dsn == "" {
		if os.Getenv("CI") != "" {
			t.Fatal("TEST_DATABASE_URL missing in CI")
		}
		t.Skip("requires disposable PostgreSQL 17")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
	defer cancel()
	store, err := collections.Open(ctx, dsn)
	if err != nil {
		t.Fatal(err)
	}
	defer store.DB.Close()
	if err = migrations.Apply(ctx, store.DB); err != nil {
		t.Fatal(err)
	}
	var indexOIDBefore, indexOIDAfter string
	if err = store.DB.QueryRow(ctx, `SELECT oid::text FROM pg_class
		WHERE oid=to_regclass('app.product_group_members_source_active_unique')`).Scan(&indexOIDBefore); err != nil {
		t.Fatalf("read active member index OID before repeat migration: %v", err)
	}
	if err = migrations.Apply(ctx, store.DB); err != nil {
		t.Fatalf("repeat idempotent migration: %v", err)
	}
	if err = store.DB.QueryRow(ctx, `SELECT oid::text FROM pg_class
		WHERE oid=to_regclass('app.product_group_members_source_active_unique')`).Scan(&indexOIDAfter); err != nil {
		t.Fatalf("read active member index OID after repeat migration: %v", err)
	}
	if indexOIDBefore != indexOIDAfter {
		t.Fatalf("repeated migration rebuilt active member index: OID %s -> %s", indexOIDBefore, indexOIDAfter)
	}
	var activeOnlyPredicate bool
	if err = store.DB.QueryRow(ctx, `SELECT pg_get_expr(indpred, indrelid) LIKE '%lifecycle = ''active''%'
		AND pg_get_expr(indpred, indrelid) NOT LIKE '%transferred%'
		FROM pg_index WHERE indexrelid=to_regclass('app.product_group_members_source_active_unique')`).Scan(&activeOnlyPredicate); err != nil {
		t.Fatalf("read active member index predicate: %v", err)
	}
	if !activeOnlyPredicate {
		t.Fatal("active member unique index must exclude transferred history")
	}

	owner := "2a9c0000-0000-4000-8000-000000000161"
	otherOwner := "2a9c0000-0000-4000-8000-000000000162"
	defer func() {
		cleanup := context.Background()
		store.DB.Exec(cleanup, "DELETE FROM app.product_groups WHERE owner_user_id=$1::uuid", owner)
		store.DB.Exec(cleanup, "DELETE FROM app.own_products WHERE owner_user_id=$1::uuid", owner)
		store.DB.Exec(cleanup, "DELETE FROM app.source_products WHERE owner_user_id=$1::uuid", owner)
		store.DB.Exec(cleanup, "DELETE FROM app.source_products WHERE owner_user_id=$1::uuid", otherOwner)
		store.DB.Exec(cleanup, "DELETE FROM app.users WHERE id IN ($1::uuid,$2::uuid)", owner, otherOwner)
	}()

	sources := []collections.Product{
		saveProductGroupSource(t, ctx, store, owner, 1),
		saveProductGroupSource(t, ctx, store, owner, 2),
		saveProductGroupSource(t, ctx, store, owner, 3),
		saveProductGroupSource(t, ctx, store, owner, 4),
		saveProductGroupSource(t, ctx, store, owner, 5),
	}
	foreignSource := saveProductGroupSource(t, ctx, store, otherOwner, 9)
	draft, err := store.SaveWorkingDraft(ctx, owner, sources[1].ID, collections.WorkingDraftInput{
		Title: "Draft title for source two",
	})
	if err != nil {
		t.Fatalf("save working draft: %v", err)
	}
	input := collections.ProductGroupInput{
		Name:                      "  Same product group  ",
		ProcurementRawText:        "supplier original text",
		ProcurementConfirmedFacts: json.RawMessage("{\"material\":\"steel\"}"),
		PackageWeightG:            productGroupStringPtr("850"),
		PackageLengthCM:           productGroupStringPtr("32"),
		PackageWidthCM:            productGroupStringPtr("22"),
		PackageHeightCM:           productGroupStringPtr("12"),
		PurchaseCostCNY:           productGroupStringPtr("16.80"),
		SourceProductIDs:          []string{sources[0].ID, sources[1].ID, sources[2].ID},
	}
	group, err := store.CreateProductGroup(ctx, owner, input)
	if err != nil {
		t.Fatalf("create group: %v", err)
	}
	if group.Name != "Same product group" || len(group.Members) != 3 || group.Revision != 1 || group.FactsVersion != 1 || string(group.Candidates) != "{}" || len(group.InputDigest) != 64 {
		t.Fatalf("unexpected created group: %+v", group)
	}

	aiInput, err := store.GetProductGroupAIInput(ctx, owner, group.ID)
	if err != nil || len(aiInput.Members) != 3 || aiInput.Group.InputDigest != group.InputDigest {
		t.Fatalf("read group AI input: members=%d group=%+v err=%v", len(aiInput.Members), aiInput.Group, err)
	}
	memberID := aiInput.Members[0].ID
	memberTitles := json.RawMessage(`{"titles":{"en":"Kitchen Storage Rack","es":"Estante Organizador","pt":"Prateleira Organizadora"}}`)
	group, err = store.SaveProductGroupAICandidate(ctx, owner, group.ID, group.InputDigest, group.FactsVersion,
		collections.ProductGroupAIStepMemberTitles, memberID, memberTitles)
	if err != nil || group.Revision != 1 || group.FactsVersion != 1 {
		t.Fatalf("save member title candidate must not change business revision: group=%+v err=%v", group, err)
	}
	var candidateState map[string]json.RawMessage
	if err = json.Unmarshal(group.Candidates, &candidateState); err != nil {
		t.Fatalf("decode group candidates: %v", err)
	}
	var savedTitles map[string]json.RawMessage
	if err = json.Unmarshal(candidateState["member_titles"], &savedTitles); err != nil || len(savedTitles) != 1 || len(savedTitles[memberID]) == 0 {
		t.Fatalf("member title candidate not persisted: %s err=%v", candidateState["member_titles"], err)
	}
	oldDigest, oldFactsVersion := group.InputDigest, group.FactsVersion
	if _, err = store.SaveProductGroupAICandidate(ctx, owner, group.ID, oldDigest, oldFactsVersion,
		collections.ProductGroupAIStepGroupEnglish, "", json.RawMessage(`{"description":"Group English description."}`)); err != nil {
		t.Fatalf("save group English candidate: %v", err)
	}
	if _, err = store.SaveProductGroupAICandidate(ctx, owner, group.ID, oldDigest, oldFactsVersion,
		collections.ProductGroupAIStepGroupTranslations, "", json.RawMessage(`{"es":"Descripción del producto.","pt":"Descrição do produto.","review_terms":[]}`)); err != nil {
		t.Fatalf("save group translations candidate: %v", err)
	}
	workingDraftLinked := false
	for _, member := range group.Members {
		if member.SourceProductID != nil && *member.SourceProductID == sources[1].ID &&
			member.WorkingDraftID != nil && *member.WorkingDraftID == draft.SourceProductID {
			workingDraftLinked = true
		}
	}
	if !workingDraftLinked {
		t.Fatalf("working draft not linked to group member: %+v", group.Members)
	}

	summaries, err := store.ListWithInboxFilter(ctx, owner, "", 100, 0, false)
	if err != nil {
		t.Fatalf("list collection summaries with group membership: %v", err)
	}
	for _, summary := range summaries {
		if summary.ID == sources[0].ID && (summary.GroupID == nil || *summary.GroupID != group.ID) {
			t.Fatalf("effective group id missing from collection summary: %+v", summary)
		}
	}
	duplicateGroupInput := input
	duplicateGroupInput.Name = "duplicate effective group"
	if _, err = store.CreateProductGroup(ctx, owner, duplicateGroupInput); !errors.Is(err, collections.ErrSourceAlreadyGrouped) {
		t.Fatalf("source already in an effective group must conflict, got %v", err)
	}
	if _, err = store.GetProductGroup(ctx, otherOwner, group.ID); err != collections.ErrNotFound {
		t.Fatalf("foreign owner read: %v", err)
	}
	if _, err = store.AddProductGroupMember(ctx, owner, group.ID, foreignSource.ID, group.Revision); err != collections.ErrNotFound {
		t.Fatalf("foreign source add: %v", err)
	}
	if _, err = store.AddProductGroupMember(ctx, owner, group.ID, sources[0].ID, group.Revision); !errors.Is(err, collections.ErrSourceAlreadyGrouped) {
		t.Fatalf("duplicate member must conflict, got %v", err)
	}

	group, err = store.AddProductGroupMember(ctx, owner, group.ID, sources[3].ID, group.Revision)
	if err != nil || len(group.Members) != 4 || group.Revision != 2 || group.FactsVersion != 2 {
		t.Fatalf("add member: group=%+v err=%v", group, err)
	}
	var removableID string
	for _, member := range group.Members {
		if member.SourceProductID != nil && *member.SourceProductID == sources[3].ID {
			removableID = member.ID
		}
	}
	if removableID == "" {
		t.Fatal("new member id missing")
	}
	if err = store.RemoveProductGroupMember(ctx, owner, group.ID, removableID, group.Revision); err != nil {
		t.Fatalf("remove member: %v", err)
	}
	group, err = store.GetProductGroup(ctx, owner, group.ID)
	if err != nil {
		t.Fatal(err)
	}
	removedFound := false
	for _, member := range group.Members {
		if member.ID == removableID && member.Lifecycle == "removed" {
			removedFound = true
		}
	}
	if !removedFound || len(group.Members) != 4 || group.Revision != 3 || group.FactsVersion != 3 {
		t.Fatalf("removed member history not retained: %+v", group)
	}
	group, err = store.AddProductGroupMember(ctx, owner, group.ID, sources[3].ID, group.Revision)
	if err != nil || group.Revision != 4 || group.FactsVersion != 4 {
		t.Fatalf("re-add removed member: group=%+v err=%v", group, err)
	}
	activeFour := 0
	for _, member := range group.Members {
		if member.Lifecycle == "active" {
			activeFour++
		}
	}
	if activeFour != 4 {
		t.Fatalf("re-added member not active: %+v", group.Members)
	}

	// Source title/description/bullets are part of the group candidate input.
	initialDigest := group.InputDigest
	updatedSource := collections.Input{
		Platform: "amazon", Site: "US", SourceURL: sources[0].SourceURL, Status: "complete",
		Title:        collections.Field[string]{Present: true, Value: "Updated source title"},
		Description:  collections.Field[string]{Present: true, Value: "Updated source description"},
		BulletPoints: collections.Field[[]string]{Present: true, Value: []string{"Updated feature one", "Updated feature two"}},
	}
	if _, _, err = store.Save(ctx, owner, updatedSource); err != nil {
		t.Fatalf("update effective source content: %v", err)
	}
	group, err = store.GetProductGroup(ctx, owner, group.ID)
	if err != nil || group.Revision != 5 || group.FactsVersion != 5 ||
		len(group.InputDigest) != 64 || group.InputDigest == initialDigest {
		t.Fatalf("source content change did not invalidate group inputs: group=%+v err=%v", group, err)
	}

	if _, err = store.SaveProductGroupAICandidate(ctx, owner, group.ID, oldDigest, oldFactsVersion,
		collections.ProductGroupAIStepGroupEnglish, "", json.RawMessage(`{"description":"Late stale candidate."}`)); !errors.Is(err, collections.ErrProductGroupConflict) {
		t.Fatalf("late candidate for changed source facts must conflict, got %v", err)
	}
	freshAIInput, err := store.GetProductGroupAIInput(ctx, owner, group.ID)
	if err != nil {
		t.Fatalf("read refreshed AI input: %v", err)
	}
	group, err = store.SaveProductGroupAICandidate(ctx, owner, group.ID, freshAIInput.Group.InputDigest,
		freshAIInput.Group.FactsVersion, collections.ProductGroupAIStepGroupEnglish, "",
		json.RawMessage(`{"description":"Fresh group English description."}`))
	if err != nil {
		t.Fatalf("save candidate for refreshed input: %v", err)
	}
	if err = json.Unmarshal(group.Candidates, &candidateState); err != nil {
		t.Fatalf("decode refreshed candidate state: %v", err)
	}
	if len(candidateState["member_titles"]) > 0 {
		t.Fatalf("stale member titles must be cleared after source facts change: %s", candidateState["member_titles"])
	}
	liveSourceTitle := false
	for _, member := range group.Members {
		if member.SourceProductID != nil && *member.SourceProductID == sources[0].ID &&
			member.SourceTitle == "Updated source title" {
			liveSourceTitle = true
		}
	}
	if !liveSourceTitle {
		t.Fatalf("group member did not show live source title: %+v", group.Members)
	}
	changedDigest := group.InputDigest
	if _, _, err = store.Save(ctx, owner, updatedSource); err != nil {
		t.Fatalf("repeat unchanged source capture: %v", err)
	}
	group, err = store.GetProductGroup(ctx, owner, group.ID)
	if err != nil || group.Revision != 5 || group.FactsVersion != 5 || group.InputDigest != changedDigest {
		t.Fatalf("unchanged source capture changed digest/version: group=%+v err=%v", group, err)
	}

	updates := []collections.ProductGroupInput{
		{Name: "Concurrent writer A", ProcurementRawText: "A", ProcurementConfirmedFacts: json.RawMessage("{\"material\":\"steel\"}"), PackageWeightG: productGroupStringPtr("850"), PurchaseCostCNY: productGroupStringPtr("16.80"), ExpectedRevision: group.Revision},
		{Name: "Concurrent writer B", ProcurementRawText: "B", ProcurementConfirmedFacts: json.RawMessage("{\"material\":\"steel\"}"), PackageWeightG: productGroupStringPtr("850"), PurchaseCostCNY: productGroupStringPtr("16.80"), ExpectedRevision: group.Revision},
	}
	type updateResult struct {
		err error
	}
	results := make(chan updateResult, 2)
	var wg sync.WaitGroup
	for _, update := range updates {
		wg.Add(1)
		go func(in collections.ProductGroupInput) {
			defer wg.Done()
			_, updateErr := store.UpdateProductGroup(ctx, owner, group.ID, in)
			results <- updateResult{err: updateErr}
		}(update)
	}
	wg.Wait()
	close(results)
	successes, conflicts := 0, 0
	for result := range results {
		switch {
		case result.err == nil:
			successes++
		case result.err == collections.ErrProductGroupConflict:
			conflicts++
		default:
			t.Fatalf("unexpected concurrent update error: %v", result.err)
		}
	}
	if successes != 1 || conflicts != 1 {
		t.Fatalf("concurrent CAS results: successes=%d conflicts=%d", successes, conflicts)
	}
	group, err = store.GetProductGroup(ctx, owner, group.ID)
	if err != nil || group.Revision != 6 || group.FactsVersion != 6 {
		t.Fatalf("concurrent revision result: group=%+v err=%v", group, err)
	}

	beforeFactsVersion := group.FactsVersion
	beforeTransferDigest := group.InputDigest
	promoted, created, err := store.Promote(ctx, owner, sources[1].ID, draft.Revision)
	if err != nil || !created || !collections.ValidUserID(promoted.ID) {
		t.Fatalf("independent promote: created=%t product=%+v err=%v", created, promoted, err)
	}
	group, err = store.GetProductGroup(ctx, owner, group.ID)
	if err != nil {
		t.Fatal(err)
	}
	transferredFound, activeOthers := false, 0
	for _, member := range group.Members {
		if member.SourceProductID == nil {
			continue
		}
		if *member.SourceProductID == sources[1].ID && member.Lifecycle == "transferred" {
			transferredFound = true
		} else if member.Lifecycle == "active" {
			activeOthers++
		}
	}
	if !transferredFound || activeOthers != 3 || group.FactsVersion != beforeFactsVersion+1 ||
		group.Revision != 7 || len(group.InputDigest) != 64 || group.InputDigest == beforeTransferDigest {
		t.Fatalf("promotion did not remove the source from AI inputs and advance versions: %+v", group)
	}
	if again, createdAgain, promoteErr := store.Promote(ctx, owner, sources[1].ID, draft.Revision); promoteErr != nil || createdAgain || again.ID != promoted.ID {
		t.Fatalf("duplicate promote was not idempotent: created=%t product=%+v err=%v", createdAgain, again, promoteErr)
	}

	// Changes to a transferred source no longer invalidate or recompute the
	// collection-only group's AI inputs.
	digestAfterTransferredSave := group.InputDigest
	_, _, saveErr := store.Save(ctx, owner, collections.Input{
		Platform: "amazon", Site: "US", SourceURL: sources[1].SourceURL, Status: "partial",
		Title: collections.Field[string]{Present: true, Value: "Changed after transfer"},
	})
	if saveErr != nil {
		t.Fatalf("update transferred source: %v", saveErr)
	}
	group, err = store.GetProductGroup(ctx, owner, group.ID)
	if err != nil || group.Revision != 7 || group.FactsVersion != beforeFactsVersion+1 || group.InputDigest != digestAfterTransferredSave {
		t.Fatalf("transferred source update changed active AI inputs: group=%+v err=%v", group, err)
	}

	// A promoted source cannot be included in a new group, even when the other
	// selected sources are otherwise valid. The batch must fail atomically.
	promotedCreate := input
	promotedCreate.Name = "must reject already promoted source"
	promotedCreate.SourceProductIDs = []string{sources[1].ID, sources[0].ID, sources[2].ID}
	_, promoteErr := store.CreateProductGroup(ctx, owner, promotedCreate)
	var promotedSourceErr *collections.SourceAlreadyPromotedError
	if !errors.Is(promoteErr, collections.ErrSourceAlreadyPromoted) ||
		!errors.As(promoteErr, &promotedSourceErr) || promotedSourceErr.SourceProductID != sources[1].ID {
		t.Fatalf("CreateProductGroup must identify an already-promoted source, got %v", promoteErr)
	}
	listed, listErr := store.ListProductGroups(ctx, owner, 100, 0)
	if listErr != nil || len(listed) != 1 || listed[0].ID != group.ID {
		t.Fatalf("failed promoted-source batch partially created a group: groups=%+v err=%v", listed, listErr)
	}
	if _, promoteErr = store.AddProductGroupMember(ctx, owner, group.ID, sources[1].ID, group.Revision); !errors.Is(promoteErr, collections.ErrSourceAlreadyPromoted) {
		t.Fatalf("AddProductGroupMember must reject an already-promoted member: %v", promoteErr)
	}
	promotedOutsideGroup, outsideCreated, outsideErr := store.Promote(ctx, owner, sources[4].ID, 0)
	if outsideErr != nil || !outsideCreated || !collections.ValidUserID(promotedOutsideGroup.ID) {
		t.Fatalf("promote source outside group: created=%t product=%+v err=%v", outsideCreated, promotedOutsideGroup, outsideErr)
	}
	if _, promoteErr = store.AddProductGroupMember(ctx, owner, group.ID, sources[4].ID, group.Revision); !errors.Is(promoteErr, collections.ErrSourceAlreadyPromoted) {
		t.Fatalf("AddProductGroupMember must reject a promoted source outside this group: %v", promoteErr)
	}
	summaries, err = store.ListWithInboxFilter(ctx, owner, "", 100, 0, false)
	if err != nil {
		t.Fatal(err)
	}
	for _, summary := range summaries {
		if summary.ID == sources[1].ID && (summary.GroupID != nil || summary.OwnProductID == nil || *summary.OwnProductID != promoted.ID) {
			t.Fatalf("promoted source must leave active group summary and retain OwnProduct: %+v", summary)
		}
	}

	if err = store.Delete(ctx, owner, sources[1].ID); err != nil {
		t.Fatalf("delete source: %v", err)
	}
	group, err = store.GetProductGroup(ctx, owner, group.ID)
	if err != nil {
		t.Fatal(err)
	}
	transferredSnapshotFound := false
	for _, member := range group.Members {
		if member.SourceProductID == nil && member.SourceTitle == sources[1].Title &&
			member.MainImageURL != nil && *member.MainImageURL == "https://example.com/group-2-main.jpg" &&
			member.Lifecycle == "transferred" && member.WorkingDraftID == nil {
			transferredSnapshotFound = true
		}
	}
	if !transferredSnapshotFound || group.Revision != 7 || group.FactsVersion != beforeFactsVersion+1 || len(group.InputDigest) != 64 {
		t.Fatalf("source deletion must preserve transferred history without changing active AI facts: group=%+v members=%+v", group, group.Members)
	}
	if own, getErr := store.GetOwnProduct(ctx, owner, promoted.ID); getErr != nil || own.ID != promoted.ID {
		t.Fatalf("source deletion affected independent OwnProduct: product=%+v err=%v", own, getErr)
	}

	// Removing a transferred historical member changes history, not the active
	// AI input set or its facts version.
	var transferredMemberID string
	for _, member := range group.Members {
		if member.SourceProductID == nil && member.Lifecycle == "transferred" {
			transferredMemberID = member.ID
		}
	}
	if transferredMemberID == "" {
		t.Fatal("transferred historical member id missing")
	}
	transferredDigest := group.InputDigest
	if err = store.RemoveProductGroupMember(ctx, owner, group.ID, transferredMemberID, group.Revision); err != nil {
		t.Fatalf("remove transferred history: %v", err)
	}
	group, err = store.GetProductGroup(ctx, owner, group.ID)
	if err != nil || group.Revision != 8 || group.FactsVersion != beforeFactsVersion+1 ||
		group.InputDigest != transferredDigest {
		t.Fatalf("removing transferred history changed active AI facts: group=%+v err=%v", group, err)
	}

	// A source removed by the user stays removed even if the source row is later deleted.
	var removedMemberID string
	for _, member := range group.Members {
		if member.SourceProductID != nil && *member.SourceProductID == sources[3].ID {
			removedMemberID = member.ID
		}
	}
	if removedMemberID == "" {
		t.Fatal("fourth source member missing")
	}
	if err = store.RemoveProductGroupMember(ctx, owner, group.ID, removedMemberID, group.Revision); err != nil {
		t.Fatalf("remove fourth source: %v", err)
	}
	if err = store.Delete(ctx, owner, sources[3].ID); err != nil {
		t.Fatalf("delete removed source: %v", err)
	}
	group, err = store.GetProductGroup(ctx, owner, group.ID)
	if err != nil {
		t.Fatal(err)
	}
	removedSourcePreserved := false
	for _, member := range group.Members {
		if member.ID == removedMemberID && member.SourceProductID == nil && member.Lifecycle == "removed" {
			removedSourcePreserved = true
		}
	}
	if !removedSourcePreserved || group.Revision != 9 || group.FactsVersion != beforeFactsVersion+2 || len(group.InputDigest) != 64 {
		t.Fatalf("source deletion overwrote removed lifecycle or bumped facts: %+v", group)
	}

	// Once every remaining active source is promoted, the group disappears from
	// the active workspace while its member history remains readable.
	for _, sourceID := range []string{sources[0].ID, sources[2].ID} {
		if _, created, promoteErr := store.Promote(ctx, owner, sourceID, 0); promoteErr != nil || !created {
			t.Fatalf("promote remaining group source %s: created=%t err=%v", sourceID, created, promoteErr)
		}
	}
	listed, err = store.ListProductGroups(ctx, owner, 100, 0)
	if err != nil || len(listed) != 0 {
		t.Fatalf("group with no active collection sources must be hidden: groups=%+v err=%v", listed, err)
	}
	history, err := store.GetProductGroup(ctx, owner, group.ID)
	if err != nil || len(history.Members) != 4 {
		t.Fatalf("hidden group history must remain available: group=%+v err=%v", history, err)
	}
	for _, member := range history.Members {
		if member.Lifecycle == "active" {
			t.Fatalf("hidden group still has an active member: %+v", history.Members)
		}
	}

	// An idempotent Promote also repairs a stale active membership left by an
	// older writer, without creating or overwriting the existing OwnProduct.
	var existingOwnProductID string
	if err = store.DB.QueryRow(ctx, `SELECT id::text FROM app.own_products
		WHERE owner_user_id=$1::uuid AND source_product_id=$2::uuid`, owner, sources[0].ID).Scan(&existingOwnProductID); err != nil {
		t.Fatal(err)
	}
	beforeRepairRevision, beforeRepairFacts := history.Revision, history.FactsVersion
	if _, err = store.DB.Exec(ctx, `UPDATE app.product_group_members SET lifecycle='active'
		WHERE group_id=$1::uuid AND source_product_id=$2::uuid`, group.ID, sources[0].ID); err != nil {
		t.Fatal(err)
	}
	stale, err := store.GetProductGroup(ctx, owner, group.ID)
	if err != nil || stale.InputDigest != "" {
		t.Fatalf("direct stale lifecycle must invalidate digest: group=%+v err=%v", stale, err)
	}
	reused, createdAgain, err := store.Promote(ctx, owner, sources[0].ID, 0)
	if err != nil || createdAgain || reused.ID != existingOwnProductID {
		t.Fatalf("idempotent Promote did not reuse OwnProduct and repair membership: created=%t product=%+v err=%v", createdAgain, reused, err)
	}
	repaired, err := store.GetProductGroup(ctx, owner, group.ID)
	if err != nil || repaired.Revision != beforeRepairRevision+1 ||
		repaired.FactsVersion != beforeRepairFacts+1 || len(repaired.InputDigest) != 64 {
		t.Fatalf("idempotent Promote did not rebuild group digest/version: group=%+v err=%v", repaired, err)
	}
	listed, err = store.ListProductGroups(ctx, owner, 100, 0)
	if err != nil || len(listed) != 0 {
		t.Fatalf("idempotently repaired group must remain hidden: groups=%+v err=%v", listed, err)
	}
}

func TestPostgresProductGroupDigestFailsClosedOnDirectInputChanges(t *testing.T) {
	dsn := os.Getenv("TEST_DATABASE_URL")
	if dsn == "" {
		if os.Getenv("CI") != "" {
			t.Fatal("TEST_DATABASE_URL missing in CI")
		}
		t.Skip("requires disposable PostgreSQL 17")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
	defer cancel()
	store, err := collections.Open(ctx, dsn)
	if err != nil {
		t.Fatal(err)
	}
	defer store.DB.Close()
	if err = migrations.Apply(ctx, store.DB); err != nil {
		t.Fatal(err)
	}

	owner := "2a9c0000-0000-4000-8000-000000000163"
	defer func() {
		cleanup := context.Background()
		store.DB.Exec(cleanup, "DELETE FROM app.product_groups WHERE owner_user_id=$1::uuid", owner)
		store.DB.Exec(cleanup, "DELETE FROM app.source_products WHERE owner_user_id=$1::uuid", owner)
		store.DB.Exec(cleanup, "DELETE FROM app.users WHERE id=$1::uuid", owner)
	}()

	sources := []collections.Product{
		saveProductGroupSource(t, ctx, store, owner, 11),
		saveProductGroupSource(t, ctx, store, owner, 12),
		saveProductGroupSource(t, ctx, store, owner, 13),
	}
	group, err := store.CreateProductGroup(ctx, owner, collections.ProductGroupInput{
		Name:                      "Direct mutation guard",
		ProcurementRawText:        "original supplier note",
		ProcurementConfirmedFacts: json.RawMessage(`{"material":"steel"}`),
		SourceProductIDs:          []string{sources[0].ID, sources[1].ID, sources[2].ID},
	})
	if err != nil || len(group.InputDigest) != 64 {
		t.Fatalf("create guard group: group=%+v err=%v", group, err)
	}

	// A direct SQL write to group-owned inputs must clear the digest.
	if _, err = store.DB.Exec(ctx, `UPDATE app.product_groups
		SET purchase_cost_cny='17.25' WHERE id=$1::uuid AND owner_user_id=$2::uuid`, group.ID, owner); err != nil {
		t.Fatal(err)
	}
	group, err = store.GetProductGroup(ctx, owner, group.ID)
	if err != nil || group.InputDigest != "" {
		t.Fatalf("direct group input mutation did not fail closed: group=%+v err=%v", group, err)
	}

	// The Store API repairs the digest atomically after validating its revision.
	group, err = store.UpdateProductGroup(ctx, owner, group.ID, collections.ProductGroupInput{
		Name:                      group.Name,
		ProcurementRawText:        group.ProcurementRawText,
		ProcurementConfirmedFacts: group.ProcurementConfirmedFacts,
		PurchaseCostCNY:           productGroupStringPtr("17.25"),
		ExpectedRevision:          group.Revision,
	})
	if err != nil || len(group.InputDigest) != 64 || group.FactsVersion != 2 {
		t.Fatalf("Store update did not rebuild invalidated digest: group=%+v err=%v", group, err)
	}

	// A direct SQL promotion must fail closed until the Store path rebuilds the
	// digest; active -> transferred removes an AI input and cannot preserve it.
	if _, err = store.DB.Exec(ctx, `UPDATE app.product_group_members
		SET lifecycle='transferred' WHERE group_id=$1::uuid AND source_product_id=$2::uuid`, group.ID, sources[0].ID); err != nil {
		t.Fatal(err)
	}
	group, err = store.GetProductGroup(ctx, owner, group.ID)
	if err != nil || group.InputDigest != "" {
		t.Fatalf("direct promotion must invalidate the digest: group=%+v err=%v", group, err)
	}

	// A subsequent direct lifecycle mutation must not restore the invalidated digest.
	if _, err = store.DB.Exec(ctx, `UPDATE app.product_group_members
		SET lifecycle='removed' WHERE group_id=$1::uuid AND source_product_id=$2::uuid`, group.ID, sources[0].ID); err != nil {
		t.Fatal(err)
	}
	group, err = store.GetProductGroup(ctx, owner, group.ID)
	if err != nil || group.InputDigest != "" {
		t.Fatalf("direct member-set mutation did not fail closed: group=%+v err=%v", group, err)
	}
}
