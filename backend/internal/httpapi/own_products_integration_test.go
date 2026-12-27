package httpapi

import (
	"context"
	"encoding/json"
	"net/http/httptest"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/Fan6512/una-seller/backend/internal/collections"
	"github.com/Fan6512/una-seller/backend/migrations"
)

func TestProductBoxPromoteSnapshotOwnerIsolationAndEdit(t *testing.T) {
	dsn := os.Getenv("TEST_DATABASE_URL")
	if dsn == "" {
		if os.Getenv("CI") != "" {
			t.Fatal("TEST_DATABASE_URL missing")
		}
		t.Skip("requires disposable PostgreSQL")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	db, err := collections.Open(ctx, dsn)
	if err != nil {
		t.Fatal(err)
	}
	defer db.DB.Close()
	if err = migrations.Apply(ctx, db.DB); err != nil {
		t.Fatal(err)
	}
	owner := "2a9c0000-0000-4000-8000-000000000081"
	other := "2a9c0000-0000-4000-8000-000000000082"
	defer func() {
		cleanup := context.Background()
		db.DB.Exec(cleanup, "DELETE FROM app.own_products WHERE owner_user_id=$1::uuid", owner)
		db.DB.Exec(cleanup, "DELETE FROM app.source_products WHERE owner_user_id=$1::uuid", owner)
		db.DB.Exec(cleanup, "DELETE FROM app.users WHERE id=$1::uuid", owner)
	}()
	input := collections.Input{
		Platform: "amazon", Site: "US", SourceURL: "https://www.amazon.com/dp/B000000081", Status: "complete",
		Title:       collections.Field[string]{Present: true, Value: "Captured original"},
		Description: collections.Field[string]{Present: true, Value: "Captured description"},
		Price:       collections.Field[string]{Present: true, Value: "12.50"},
		Currency:    collections.Field[string]{Present: true, Value: "USD"},
		Images: collections.Field[[]collections.ImageInput]{Present: true, Value: []collections.ImageInput{
			{URL: "https://m.media-amazon.com/images/I/test081.jpg", Type: "main"},
		}},
	}
	source, _, err := db.Save(ctx, owner, input)
	if err != nil {
		t.Fatal(err)
	}
	call := func(user, method, path, body string) *httptest.ResponseRecorder {
		handler := HandlerWithCollections(db, stubVerifier{id: user})
		request := httptest.NewRequest(method, path, strings.NewReader(body))
		if user != "" {
			request.Header.Set("Authorization", "Bearer synthetic-session")
		}
		if body != "" {
			request.Header.Set("Content-Type", "application/json")
		}
		recorder := httptest.NewRecorder()
		handler.ServeHTTP(recorder, request)
		return recorder
	}
	approvePath := "/api/v1/collections/" + source.ID + "/approve"
	if w := call(other, "POST", approvePath, `{"expected_revision":0}`); w.Code != 404 {
		t.Fatalf("foreign approval %d", w.Code)
	}
	if w := call("", "GET", "/api/v1/products", ""); w.Code != 401 {
		t.Fatalf("unauthenticated %d", w.Code)
	}
	draftPath := "/api/v1/collections/" + source.ID + "/working-draft"
	draftBody := `{"title":"Curated title","description":"Curated description","notes":"Internal supplier","expected_revision":0,
"listing_fields":{"titles":{"en":"Curated English Title","es":"Título en español","pt":"Título em português"},"category_id":"CBT1055",
"category_attributes":[{"category_id":"CBT1055","id":"IS_DUAL_SIM","value_id":"242085","value":"Yes"},{"category_id":"CBT1055","id":"PACKAGE_WEIGHT","value":"850","unit_id":"g"}],
"brand":"Example Brand","seller_sku":"P-001","purchase_price":"25.50","purchase_currency":"CNY","target_net_proceeds_usd":"10.25",
"weight_g":"850","length_cm":"20.5","width_cm":"15","height_cm":"5",
"images":[{"url":"https://example.com/edited-main.jpg","type":"main"}],
"variants":[{"seller_sku":"P-BLACK","attributes":{"颜色":"黑色"},"price":"89.90","currency":"BRL","purchase_cost_cny":"24.50","target_net_proceeds_usd":"11.25","category_attributes":[{"category_id":"CBT1055","id":"COLOR","value_id":"52049","value":"Black"},{"category_id":"CBT1055","id":"INTERNAL_MEMORY","value":"64","unit_id":"GB"}],"image_urls":["https://example.com/black.jpg","https://example.com/shared.jpg"]}]}}`
	if w := call(owner, "PUT", draftPath, draftBody); w.Code != 200 {
		t.Fatalf("draft %d %s", w.Code, w.Body.String())
	}
	legacyVariant := `{"seller_sku":"P-BLACK","attributes":{"颜色":"黑色"},"price":"89.90","currency":"BRL","image_urls":["https://example.com/black.jpg","https://example.com/shared.jpg"]}`
	legacyDraft := `{"title":"Curated title","description":"Curated description","notes":"Internal supplier","expected_revision":1,
"listing_fields":{"titles":{"en":"Curated English Title","es":"Título en español","pt":"Título em português"},"category_id":"CBT1055",
"seller_sku":"P-001","purchase_price":"25.50","purchase_currency":"CNY","weight_g":"850","images":[{"url":"https://example.com/edited-main.jpg","type":"main"}],"variants":[` + legacyVariant + `]}}`
	unsafeDraft := strings.Replace(strings.Replace(legacyDraft, "P-BLACK", "P-NEW", 1), "黑色", "蓝色", 1)
	if w := call(owner, "PUT", draftPath, unsafeDraft); w.Code != 422 || !strings.Contains(w.Body.String(), "VARIANT_CLIENT_UPGRADE_REQUIRED") {
		t.Fatalf("unsafe legacy draft edit should request upgrade: %d %s", w.Code, w.Body.String())
	}
	if w := call(owner, "PUT", draftPath, legacyDraft); w.Code != 200 {
		t.Fatalf("legacy draft write %d %s", w.Code, w.Body.String())
	}
	if w := call(owner, "GET", draftPath, ""); w.Code != 200 ||
		!strings.Contains(w.Body.String(), `"purchase_cost_cny":"24.50"`) ||
		!strings.Contains(w.Body.String(), `"target_net_proceeds_usd":"10.25"`) ||
		!strings.Contains(w.Body.String(), `"value_id":"52049"`) ||
		!strings.Contains(w.Body.String(), `"unit_id":"GB"`) {
		t.Fatalf("legacy draft write lost new fields: %d %s", w.Code, w.Body.String())
	}
	if w := call(owner, "POST", approvePath, `{"expected_revision":0}`); w.Code != 409 {
		t.Fatalf("stale approval %d", w.Code)
	}
	approvals := make(chan *httptest.ResponseRecorder, 2)
	for range 2 {
		go func() { approvals <- call(owner, "POST", approvePath, `{"expected_revision":2}`) }()
	}
	first, repeated := <-approvals, <-approvals
	if repeated.Code == 201 {
		first, repeated = repeated, first
	}
	if first.Code != 201 || repeated.Code != 200 {
		t.Fatalf("concurrent approvals returned %d and %d", first.Code, repeated.Code)
	}
	var response struct {
		Result  string                 `json:"result"`
		Product collections.OwnProduct `json:"product"`
	}
	if err = json.Unmarshal(first.Body.Bytes(), &response); err != nil {
		t.Fatal(err)
	}
	id := response.Product.ID
	if err = json.Unmarshal(repeated.Body.Bytes(), &response); err != nil || response.Result != "already_approved" || response.Product.ID != id {
		t.Fatalf("concurrent approval did not return the same product: %s", repeated.Body.String())
	}
	if !collections.ValidUserID(id) || response.Product.Title != "Curated English Title" ||
		response.Product.SourceTitle != "Captured original" ||
		response.Product.Notes != "Internal supplier" ||
		len(response.Product.Images) != 1 ||
		response.Product.ListingFields.WeightG != "850" ||
		response.Product.ListingFields.SellerSKU != "P-001" ||
		response.Product.ListingFields.CategoryID != "CBT1055" || response.Product.ListingFields.Titles.Spanish != "Título en español" ||
		response.Product.ListingFields.Images == nil ||
		len(*response.Product.ListingFields.Images) != 1 ||
		response.Product.ListingFields.CategoryAttributes == nil ||
		(*response.Product.ListingFields.CategoryAttributes)[0].ValueID != "242085" ||
		(*response.Product.ListingFields.CategoryAttributes)[1].UnitID != "g" ||
		response.Product.ListingFields.TargetNetProceedsUSD == nil || *response.Product.ListingFields.TargetNetProceedsUSD != "10.25" ||
		response.Product.ListingFields.Variants == nil || len(*response.Product.ListingFields.Variants) != 1 ||
		(*response.Product.ListingFields.Variants)[0].PurchaseCostCNY == nil ||
		*(*response.Product.ListingFields.Variants)[0].PurchaseCostCNY != "24.50" ||
		(*response.Product.ListingFields.Variants)[0].TargetNetProceedsUSD == nil ||
		*(*response.Product.ListingFields.Variants)[0].TargetNetProceedsUSD != "11.25" ||
		(*response.Product.ListingFields.Variants)[0].Price != "89.90" ||
		(*response.Product.ListingFields.Variants)[0].CategoryAttributes == nil ||
		len(*(*response.Product.ListingFields.Variants)[0].CategoryAttributes) != 2 ||
		(*(*response.Product.ListingFields.Variants)[0].CategoryAttributes)[0].ValueID != "52049" ||
		(*(*response.Product.ListingFields.Variants)[0].CategoryAttributes)[0].Value != "Black" ||
		(*(*response.Product.ListingFields.Variants)[0].CategoryAttributes)[1].UnitID != "GB" ||
		len((*response.Product.ListingFields.Variants)[0].ImageURLs) != 2 {
		t.Fatalf("wrong snapshot or listing fields: %#v", response.Product)
	}
	again := call(owner, "POST", approvePath, `{"expected_revision":2}`)
	if again.Code != 200 || !strings.Contains(again.Body.String(), "already_approved") {
		t.Fatalf("duplicate approval %d", again.Code)
	}
	// Converted working drafts are permanently read-only; users must edit
	// app.own_products, never a stale working draft that will not be consumed.
	if w := call(owner, "PUT", draftPath,
		`{"title":"Invisible after approval","description":"wrong","notes":"wrong","expected_revision":2}`); w.Code != 409 || !strings.Contains(w.Body.String(), "read-only after product-box approval") {
		t.Fatalf("converted draft still writable: %d %s", w.Code, w.Body.String())
	}
	if w := call(other, "PUT", draftPath, draftBody); w.Code != 404 {
		t.Fatalf("foreign converted draft write: %d", w.Code)
	}
	if w := call(owner, "GET", "/api/v1/collections?inbox=1", ""); w.Code != 200 || strings.Contains(w.Body.String(), source.ID) {
		t.Fatalf("approved item leaked into inbox %d", w.Code)
	}
	if w := call(owner, "GET", "/api/v1/collections?inbox=0", ""); w.Code != 200 || !strings.Contains(w.Body.String(), source.ID) {
		t.Fatalf("source provenance disappeared %d", w.Code)
	}
	if w := call(owner, "GET", "/api/v1/collections?inbox=0", ""); w.Code != 200 ||
		!strings.Contains(w.Body.String(), `"own_product_id":"`+id+`"`) {
		t.Fatalf("converted source summary has no own product reference: %d %s", w.Code, w.Body.String())
	}
	if w := call(owner, "GET", "/api/v1/collections/"+source.ID, ""); w.Code != 200 ||
		!strings.Contains(w.Body.String(), `"own_product_id":"`+id+`"`) {
		t.Fatalf("converted source detail has no own product reference: %d %s", w.Code, w.Body.String())
	}
	list := call(owner, "GET", "/api/v1/products", "")
	if list.Code != 200 || !strings.Contains(list.Body.String(), id) {
		t.Fatalf("own list %d %s", list.Code, list.Body.String())
	}
	if w := call(other, "GET", "/api/v1/products/"+id, ""); w.Code != 404 {
		t.Fatalf("foreign own read %d", w.Code)
	}
	if w := call(other, "PUT", "/api/v1/products/"+id, `{"title":"Wrong","description":"","notes":"","expected_revision":1}`); w.Code != 404 {
		t.Fatalf("foreign own write %d", w.Code)
	}
	edited := call(owner, "PUT", "/api/v1/products/"+id, `{"title":"Edited product","description":"Own description","notes":"Own notes","expected_revision":1}`)
	if edited.Code != 200 {
		t.Fatalf("own edit %d %s", edited.Code, edited.Body.String())
	}
	if w := call(owner, "PUT", "/api/v1/products/"+id, `{"title":"Stale","description":"","notes":"","expected_revision":1}`); w.Code != 409 {
		t.Fatalf("stale own edit %d", w.Code)
	}
	unsafeVariant := strings.Replace(strings.Replace(legacyVariant, "P-BLACK", "P-NEW", 1), "黑色", "蓝色", 1)
	if w := call(owner, "PUT", "/api/v1/products/"+id,
		`{"title":"Edited product","description":"Own description","notes":"Own notes","expected_revision":2,"listing_fields":{"variants":[`+unsafeVariant+`]}}`); w.Code != 422 || !strings.Contains(w.Body.String(), "VARIANT_CLIENT_UPGRADE_REQUIRED") {
		t.Fatalf("unsafe legacy product edit should request upgrade: %d %s", w.Code, w.Body.String())
	}
	// The own-product editor can update merchant fields without changing source facts.
	updated := call(owner, "PUT", "/api/v1/products/"+id,
		`{"title":"Edited product","description":"Own description","notes":"Own notes","expected_revision":2,
		"listing_fields":{"seller_sku":"P-002","weight_g":"1200","length_cm":"23","width_cm":"19","height_cm":"9",
		"titles":{"en":"Edited English Title","es":"Otro título en español","pt":"Outro título em português"},"category_id":"CBT416197","variants":[`+legacyVariant+`]}}`)
	if updated.Code != 200 {
		t.Fatalf("listing fields edit %d %s", updated.Code, updated.Body.String())
	}
	var editedResponse struct {
		Product collections.OwnProduct `json:"product"`
	}
	if err = json.Unmarshal(updated.Body.Bytes(), &editedResponse); err != nil {
		t.Fatal(err)
	}
	if editedResponse.Product.ListingFields.WeightG != "1200" ||
		editedResponse.Product.ListingFields.SellerSKU != "P-002" ||
		editedResponse.Product.ListingFields.CategoryID != "CBT416197" || editedResponse.Product.ListingFields.Titles.Portuguese != "Outro título em português" ||
		editedResponse.Product.ListingFields.TargetNetProceedsUSD == nil || *editedResponse.Product.ListingFields.TargetNetProceedsUSD != "10.25" ||
		editedResponse.Product.ListingFields.Variants == nil || len(*editedResponse.Product.ListingFields.Variants) != 1 ||
		(*editedResponse.Product.ListingFields.Variants)[0].TargetNetProceedsUSD == nil ||
		*(*editedResponse.Product.ListingFields.Variants)[0].TargetNetProceedsUSD != "11.25" ||
		!strings.Contains(updated.Body.String(), `"purchase_cost_cny":"24.50"`) ||
		!strings.Contains(updated.Body.String(), `"value_id":"52049"`) {
		t.Fatalf("merchant listing edit not persisted: %#v", editedResponse.Product.ListingFields)
	}
	if w := call(owner, "PUT", "/api/v1/products/"+id,
		`{"title":"Invalid fields","description":"","notes":"","expected_revision":3,
		"listing_fields":{"weight_g":"-20"}}`); w.Code != 400 {
		t.Fatalf("invalid listing weight accepted: %d", w.Code)
	}

	input.Status = "partial"
	input.Title.Value = "Recaptured source"
	if _, _, err = db.Save(ctx, owner, input); err != nil {
		t.Fatal(err)
	}
	p, err := db.GetOwnProduct(ctx, owner, id)
	if err != nil || p.Title != "Edited English Title" || p.SourceTitle != "Captured original" || p.Revision != 3 || p.ListingFields.WeightG != "1200" {
		t.Fatalf("recapture polluted own product: %#v %v", p, err)
	}
	if w := call(owner, "DELETE", "/api/v1/collections/"+source.ID, ""); w.Code != 204 {
		t.Fatalf("source deletion %d", w.Code)
	}
	p, err = db.GetOwnProduct(ctx, owner, id)
	if err != nil || p.SourceProductID != nil || p.Title != "Edited English Title" {
		t.Fatalf("source deletion removed own product: %#v %v", p, err)
	}
	list = call(owner, "GET", "/api/v1/products", "")
	if list.Code != 200 || !strings.Contains(list.Body.String(), id) {
		t.Fatalf("orphaned own product disappeared: %d", list.Code)
	}
	// A deliberately emptied merchant image array must not resurrect the captured image.
	emptyImageEdit := call(owner, "PUT", "/api/v1/products/"+id,
		`{"title":"Edited English Title","description":"Own description","notes":"Own notes",
		"expected_revision":3,"listing_fields":{"titles":{"en":"Edited English Title"},
		"images":[]}}`)
	if emptyImageEdit.Code != 200 {
		t.Fatalf("empty image override save %d %s", emptyImageEdit.Code, emptyImageEdit.Body.String())
	}
	readback := call(owner, "GET", "/api/v1/products/"+id, "")
	if readback.Code != 200 || !strings.Contains(readback.Body.String(), `"value_id":"242085"`) ||
		!strings.Contains(readback.Body.String(), `"unit_id":"g"`) ||
		!strings.Contains(readback.Body.String(), `"value_id":"52049"`) {
		t.Fatalf("old editor or product readback lost official IDs: %d %s", readback.Code, readback.Body.String())
	}
	list = call(owner, "GET", "/api/v1/products", "")
	if list.Code != 200 {
		t.Fatalf("read own list after removing images: %d", list.Code)
	}
	var withImages struct {
		Items []collections.OwnProductSummary `json:"items"`
	}
	if err := json.Unmarshal(list.Body.Bytes(), &withImages); err != nil {
		t.Fatal(err)
	}
	found := false
	for _, item := range withImages.Items {
		if item.ID == id {
			found = true
			if item.MainImageURL != nil {
				t.Fatalf("removed all product images but list still shows source thumbnail %q", *item.MainImageURL)
			}
		}
	}
	if !found {
		t.Fatalf("edited own product missing after image removal")
	}
	clearVariant := strings.TrimSuffix(legacyVariant, "}") + `,"purchase_cost_cny":"","target_net_proceeds_usd":"","category_attributes":[]}`
	explicitClear := call(owner, "PUT", "/api/v1/products/"+id,
		`{"title":"Edited English Title","description":"Own description","notes":"Own notes",
		"expected_revision":4,"listing_fields":{"titles":{"en":"Edited English Title"},
		"target_net_proceeds_usd":"","variants":[`+clearVariant+`]}}`)
	if explicitClear.Code != 200 {
		t.Fatalf("explicit amount and spec clear failed: %d %s", explicitClear.Code, explicitClear.Body.String())
	}
	p, err = db.GetOwnProduct(ctx, owner, id)
	if err != nil || p.ListingFields.TargetNetProceedsUSD == nil || *p.ListingFields.TargetNetProceedsUSD != "" ||
		p.ListingFields.Variants == nil || len(*p.ListingFields.Variants) != 1 {
		t.Fatalf("explicit clear lost the variant or retained the product amount: %v", err)
	}
	cleared := (*p.ListingFields.Variants)[0]
	if cleared.PurchaseCostCNY == nil || *cleared.PurchaseCostCNY != "" ||
		cleared.TargetNetProceedsUSD == nil || *cleared.TargetNetProceedsUSD != "" ||
		cleared.CategoryAttributes == nil || len(*cleared.CategoryAttributes) != 0 ||
		cleared.Price != "89.90" || cleared.Currency != "BRL" || len(cleared.ImageURLs) != 2 {
		t.Fatalf("explicit clear retained old fields or changed source values: %+v", cleared)
	}
	// Use an independent capture; the fixture above deliberately deleted its source.
	input.SourceURL = "https://www.amazon.com/dp/B000000082"
	second, _, err := db.Save(ctx, owner, input)
	if err != nil {
		t.Fatal(err)
	}
	p, _, err = db.Promote(ctx, owner, second.ID, 0)
	if err != nil {
		t.Fatal(err)
	}
	approvePath = "/api/v1/collections/" + second.ID + "/approve"
	// A promoted source still points to its immutable original when archived.
	// Import replay is not an implicit permission to restore or create a copy.
	sel := []collections.ProductSelection{{ID: p.ID, Revision: p.Revision}}
	if err := db.SetProductArchive(ctx, owner, sel, true); err != nil {
		t.Fatal(err)
	}
	if w := call(owner, "POST", approvePath, `{"expected_revision":2}`); w.Code != 409 || !strings.Contains(w.Body.String(), "product_archived") {
		t.Fatalf("archived source reimport: %d %s", w.Code, w.Body)
	}
	if err := db.SetProductArchive(ctx, owner, []collections.ProductSelection{{ID: p.ID, Revision: p.Revision + 1}}, false); err != nil {
		t.Fatal(err)
	}
	if w := call(owner, "POST", approvePath, `{"expected_revision":2}`); w.Code != 200 || !strings.Contains(w.Body.String(), p.ProductNumber) || !strings.Contains(w.Body.String(), p.ID) {
		t.Fatalf("restored source identity: %d %s", w.Code, w.Body)
	}

}
