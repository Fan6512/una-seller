package httpapi

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/Fan6512/una-seller/backend/internal/collections"
	"github.com/Fan6512/una-seller/backend/migrations"
)

func TestProductGroupHTTPAuthorizationAndValidation(t *testing.T) {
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

	owner := "2a9c0000-0000-4000-8000-000000000171"
	otherOwner := "2a9c0000-0000-4000-8000-000000000172"
	defer func() {
		cleanup := context.Background()
		store.DB.Exec(cleanup, "DELETE FROM app.product_groups WHERE owner_user_id=$1::uuid", owner)
		store.DB.Exec(cleanup, "DELETE FROM app.own_products WHERE owner_user_id=$1::uuid", owner)
		store.DB.Exec(cleanup, "DELETE FROM app.source_products WHERE owner_user_id=$1::uuid", owner)
		store.DB.Exec(cleanup, "DELETE FROM app.source_products WHERE owner_user_id=$1::uuid", otherOwner)
		store.DB.Exec(cleanup, "DELETE FROM app.users WHERE id IN ($1::uuid,$2::uuid)", owner, otherOwner)
	}()

	ownedSources := make([]collections.Product, 0, 3)
	for i := 1; i <= 3; i++ {
		ownedSources = append(ownedSources, saveHTTPProductGroupSource(t, ctx, store, owner, i))
	}
	foreignSource := saveHTTPProductGroupSource(t, ctx, store, otherOwner, 9)
	ownerHandler := HandlerWithCollections(store, stubVerifier{id: owner})
	otherHandler := HandlerWithCollections(store, stubVerifier{id: otherOwner})
	request := func(handler http.Handler, method, path, body, bearer, contentType string) *httptest.ResponseRecorder {
		req := httptest.NewRequest(method, path, strings.NewReader(body))
		if bearer != "" {
			req.Header.Set("Authorization", bearer)
		}
		if contentType != "" {
			req.Header.Set("Content-Type", contentType)
		}
		w := httptest.NewRecorder()
		handler.ServeHTTP(w, req)
		return w
	}
	input := map[string]any{
		"name":                        "HTTP same-product group",
		"procurement_raw_text":        "supplier original text",
		"procurement_confirmed_facts": map[string]any{"material": "steel"},
		"package_weight_g":            "850",
		"purchase_cost_cny":           "16.80",
		"source_product_ids":          []string{ownedSources[0].ID, ownedSources[1].ID, ownedSources[2].ID},
	}
	bodyBytes, err := json.Marshal(input)
	if err != nil {
		t.Fatal(err)
	}
	body := string(bodyBytes)
	created := request(ownerHandler, http.MethodPost, "/api/v1/product-groups", body, "Bearer owner-session", "application/json")
	if created.Code != http.StatusCreated || created.Header().Get("Cache-Control") != "no-store" {
		t.Fatalf("owner create status=%d headers=%v body=%s", created.Code, created.Header(), created.Body.String())
	}
	var createdResponse struct {
		Group collections.ProductGroup `json:"group"`
	}
	if err = json.Unmarshal(created.Body.Bytes(), &createdResponse); err != nil || !collections.ValidUserID(createdResponse.Group.ID) {
		t.Fatalf("invalid create response: %s err=%v", created.Body.String(), err)
	}
	groupID := createdResponse.Group.ID
	groupPath := "/api/v1/product-groups/" + groupID
	if got := request(ownerHandler, http.MethodPost, "/api/v1/product-groups", body, "Bearer owner-session", "application/json"); got.Code != http.StatusConflict {
		t.Fatalf("source already in an effective group status=%d body=%s", got.Code, got.Body.String())
	}

	var groupedConflict struct {
		Error           string `json:"error"`
		Code            string `json:"code"`
		SourceProductID string `json:"source_product_id"`
	}
	groupedCreate := request(ownerHandler, http.MethodPost, "/api/v1/product-groups", body,
		"Bearer owner-session", "application/json")
	if err = json.Unmarshal(groupedCreate.Body.Bytes(), &groupedConflict); err != nil ||
		groupedConflict.Code != "SOURCE_ALREADY_GROUPED" || groupedConflict.SourceProductID == "" || !strings.Contains(body, groupedConflict.SourceProductID) {
		t.Fatalf("create should identify an already-grouped source: %+v err=%v", groupedConflict, err)
	}

	if got := request(ownerHandler, http.MethodGet, groupPath, "", "Bearer owner-session", ""); got.Code != http.StatusOK {
		t.Fatalf("owner read status=%d body=%s", got.Code, got.Body.String())
	}
	if got := request(ownerHandler, http.MethodGet, "/api/v1/product-groups", "", "Bearer owner-session", ""); got.Code != http.StatusOK || !strings.Contains(got.Body.String(), groupID) {
		t.Fatalf("owner list status=%d body=%s", got.Code, got.Body.String())
	}
	// A one-row exact page avoids hydrating the second group, while the
	// legacy request still returns that lookahead. Both counts are owner-scoped.
	pageSources := make([]string, 0, 3)
	for i := 11; i <= 13; i++ {
		pageSources = append(pageSources, saveHTTPProductGroupSource(t, ctx, store, owner, i).ID)
	}
	pageBody, _ := json.Marshal(map[string]any{"name": "pagination fixture", "procurement_raw_text": "", "procurement_confirmed_facts": map[string]any{}, "source_product_ids": pageSources})
	pageCreated := request(ownerHandler, http.MethodPost, "/api/v1/product-groups", string(pageBody), "Bearer owner-session", "application/json")
	var pageGroup struct {
		Group collections.ProductGroup `json:"group"`
	}
	if pageCreated.Code != http.StatusCreated || json.Unmarshal(pageCreated.Body.Bytes(), &pageGroup) != nil {
		t.Fatalf("pagination group create: status=%d body=%s", pageCreated.Code, pageCreated.Body.String())
	}
	for _, tc := range []struct {
		query       string
		limit, rows int
		count       bool
	}{
		{"limit=2", 2, 2, false},
		{"limit=2&include_total=1", 2, 2, true},
		{"limit=2&page_size=1&include_total=1", 1, 1, true},
	} {
		got := request(ownerHandler, http.MethodGet, "/api/v1/product-groups?"+tc.query, "", "Bearer owner-session", "")
		var page struct {
			Items []collections.ProductGroup `json:"items"`
			Limit int                        `json:"limit"`
			Total *int                       `json:"total"`
		}
		if got.Code != http.StatusOK || json.Unmarshal(got.Body.Bytes(), &page) != nil || page.Limit != tc.limit || len(page.Items) != tc.rows || (page.Total != nil) != tc.count || (tc.count && *page.Total != 2) {
			t.Fatalf("group page contract %s: status=%d body=%s", tc.query, got.Code, got.Body.String())
		}
	}
	if got := request(ownerHandler, http.MethodGet, "/api/v1/product-groups?limit=25&page_size=23&include_total=1", "", "Bearer owner-session", ""); got.Code != http.StatusBadRequest {
		t.Fatalf("invalid compatibility page size: %d", got.Code)
	}
	if got := request(ownerHandler, http.MethodDelete, "/api/v1/product-groups/"+pageGroup.Group.ID+"?expected_revision=1", "", "Bearer owner-session", ""); got.Code != http.StatusNoContent {
		t.Fatalf("pagination group cleanup: status=%d body=%s", got.Code, got.Body.String())
	}
	collectionList := request(ownerHandler, http.MethodGet, "/api/v1/collections?limit=100", "",
		"Bearer owner-session", "")
	if collectionList.Code != http.StatusOK ||
		!strings.Contains(collectionList.Body.String(), `"group_id":"`+groupID+`"`) {
		t.Fatalf("collection list should expose effective group id: status=%d body=%s", collectionList.Code, collectionList.Body.String())
	}

	if got := request(otherHandler, http.MethodGet, groupPath, "", "Bearer other-session", ""); got.Code != http.StatusNotFound {
		t.Fatalf("foreign read status=%d body=%s", got.Code, got.Body.String())
	}
	if got := request(otherHandler, http.MethodPut, groupPath, "{\"name\":\"stolen\",\"procurement_raw_text\":\"\",\"procurement_confirmed_facts\":{},\"expected_revision\":1}", "Bearer other-session", "application/json"); got.Code != http.StatusNotFound {
		t.Fatalf("foreign update status=%d body=%s", got.Code, got.Body.String())
	}
	if got := request(otherHandler, http.MethodDelete, groupPath+"?expected_revision=1", "", "Bearer other-session", ""); got.Code != http.StatusNotFound {
		t.Fatalf("foreign delete status=%d body=%s", got.Code, got.Body.String())
	}
	if got := request(otherHandler, http.MethodPost, groupPath+"/members", fmt.Sprintf("{\"source_product_id\":%q,\"expected_revision\":1}", foreignSource.ID), "Bearer other-session", "application/json"); got.Code != http.StatusNotFound {
		t.Fatalf("foreign member write status=%d body=%s", got.Code, got.Body.String())
	}

	duplicateBody := fmt.Sprintf("{\"source_product_id\":%q,\"expected_revision\":1}", ownedSources[0].ID)
	duplicateMember := request(ownerHandler, http.MethodPost, groupPath+"/members", duplicateBody, "Bearer owner-session", "application/json")
	if duplicateMember.Code != http.StatusConflict {
		t.Fatalf("duplicate member status=%d body=%s", duplicateMember.Code, duplicateMember.Body.String())
	}
	groupedConflict = struct {
		Error           string `json:"error"`
		Code            string `json:"code"`
		SourceProductID string `json:"source_product_id"`
	}{}
	if err = json.Unmarshal(duplicateMember.Body.Bytes(), &groupedConflict); err != nil ||
		groupedConflict.Code != "SOURCE_ALREADY_GROUPED" || groupedConflict.SourceProductID != ownedSources[0].ID {
		t.Fatalf("member add should identify the already-grouped source: %+v err=%v", groupedConflict, err)
	}

	fourthSource := saveHTTPProductGroupSource(t, ctx, store, owner, 4)
	addBody := fmt.Sprintf("{\"source_product_id\":%q,\"expected_revision\":1}", fourthSource.ID)
	added := request(ownerHandler, http.MethodPost, groupPath+"/members", addBody, "Bearer owner-session", "application/json")
	if added.Code != http.StatusOK || added.Header().Get("Cache-Control") != "no-store" {
		t.Fatalf("owner member add status=%d headers=%v body=%s", added.Code, added.Header(), added.Body.String())
	}
	var addedResponse struct {
		Group collections.ProductGroup `json:"group"`
	}
	if err = json.Unmarshal(added.Body.Bytes(), &addedResponse); err != nil {
		t.Fatalf("decode member add response: %v", err)
	}
	var addedMemberID string
	for _, member := range addedResponse.Group.Members {
		if member.SourceProductID != nil && *member.SourceProductID == fourthSource.ID {
			addedMemberID = member.ID
		}
	}
	if addedMemberID == "" {
		t.Fatal("added member id missing from response")
	}
	removed := request(ownerHandler, http.MethodDelete,
		groupPath+"/members/"+addedMemberID+"?expected_revision=2", "", "Bearer owner-session", "")
	if removed.Code != http.StatusNoContent || removed.Header().Get("Cache-Control") != "no-store" {
		t.Fatalf("owner member removal status=%d headers=%v body=%s", removed.Code, removed.Header(), removed.Body.String())
	}

	// A product-box source is rejected by both Add and batch Create, and the
	// response identifies the exact source so the picker can recover locally.
	promoted, createdPromoted, promoteErr := store.Promote(ctx, owner, fourthSource.ID, 0)
	if promoteErr != nil || !createdPromoted || !collections.ValidUserID(promoted.ID) {
		t.Fatalf("promote fourth source: created=%t product=%+v err=%v", createdPromoted, promoted, promoteErr)
	}
	promotedAdd := request(ownerHandler, http.MethodPost, groupPath+"/members",
		fmt.Sprintf("{\"source_product_id\":%q,\"expected_revision\":3}", fourthSource.ID),
		"Bearer owner-session", "application/json")
	var promotedAddConflict struct {
		Code            string `json:"code"`
		SourceProductID string `json:"source_product_id"`
	}
	if promotedAdd.Code != http.StatusConflict ||
		json.Unmarshal(promotedAdd.Body.Bytes(), &promotedAddConflict) != nil ||
		promotedAddConflict.Code != "SOURCE_ALREADY_PROMOTED" || promotedAddConflict.SourceProductID != fourthSource.ID {
		t.Fatalf("Add must identify already-promoted source: status=%d body=%s", promotedAdd.Code, promotedAdd.Body.String())
	}

	fifthSource := saveHTTPProductGroupSource(t, ctx, store, owner, 5)
	sixthSource := saveHTTPProductGroupSource(t, ctx, store, owner, 6)
	promotedCreateInput := map[string]any{
		"name":                        "must reject promoted source",
		"procurement_raw_text":        "",
		"procurement_confirmed_facts": map[string]any{},
		"source_product_ids":          []string{fifthSource.ID, fourthSource.ID, sixthSource.ID},
	}
	promotedCreateBody, _ := json.Marshal(promotedCreateInput)
	promotedCreate := request(ownerHandler, http.MethodPost, "/api/v1/product-groups", string(promotedCreateBody),
		"Bearer owner-session", "application/json")
	var promotedCreateConflict struct {
		Code            string `json:"code"`
		SourceProductID string `json:"source_product_id"`
	}
	if promotedCreate.Code != http.StatusConflict ||
		json.Unmarshal(promotedCreate.Body.Bytes(), &promotedCreateConflict) != nil ||
		promotedCreateConflict.Code != "SOURCE_ALREADY_PROMOTED" || promotedCreateConflict.SourceProductID != fourthSource.ID {
		t.Fatalf("Create batch must identify already-promoted source: status=%d body=%s", promotedCreate.Code, promotedCreate.Body.String())
	}
	var listedGroups struct {
		Items []collections.ProductGroup `json:"items"`
	}
	listedResponse := request(ownerHandler, http.MethodGet, "/api/v1/product-groups", "", "Bearer owner-session", "")
	if json.Unmarshal(listedResponse.Body.Bytes(), &listedGroups) != nil || len(listedGroups.Items) != 1 || listedGroups.Items[0].ID != groupID {
		t.Fatalf("failed create batch partially created a group: %s", listedResponse.Body.String())
	}
	collectionList = request(ownerHandler, http.MethodGet, "/api/v1/collections?limit=100", "", "Bearer owner-session", "")
	if !strings.Contains(collectionList.Body.String(), "\"own_product_id\":\""+promoted.ID+"\"") {
		t.Fatalf("collection picker summary must expose promoted OwnProduct id: %s", collectionList.Body.String())
	}
	if got := request(ownerHandler, http.MethodPost, "/api/v1/product-groups", "{\"name\":\"bad\",\"purchase_info\":{},\"default_package\":{},\"source_product_ids\":[],\"unexpected\":true}", "Bearer owner-session", "application/json"); got.Code != http.StatusBadRequest {
		t.Fatalf("unknown field status=%d body=%s", got.Code, got.Body.String())
	}
	if got := request(ownerHandler, http.MethodPost, "/api/v1/product-groups", body, "Bearer owner-session", "text/plain"); got.Code != http.StatusUnsupportedMediaType {
		t.Fatalf("content type status=%d body=%s", got.Code, got.Body.String())
	}
	if got := request(ownerHandler, http.MethodGet, groupPath, "", "", ""); got.Code != http.StatusUnauthorized {
		t.Fatalf("anonymous read status=%d body=%s", got.Code, got.Body.String())
	}

	foreignInput := map[string]any{
		"name":                        "cross-owner source must be rejected",
		"procurement_raw_text":        "",
		"procurement_confirmed_facts": map[string]any{},
		"source_product_ids":          []string{ownedSources[0].ID, ownedSources[1].ID, foreignSource.ID},
	}
	foreignBody, _ := json.Marshal(foreignInput)
	if got := request(ownerHandler, http.MethodPost, "/api/v1/product-groups", string(foreignBody), "Bearer owner-session", "application/json"); got.Code != http.StatusNotFound {
		t.Fatalf("foreign source create status=%d body=%s", got.Code, got.Body.String())
	}

	memberID := createdResponse.Group.Members[0].ID
	if got := request(otherHandler, http.MethodDelete, groupPath+"/members/"+memberID+"?expected_revision=1", "", "Bearer other-session", ""); got.Code != http.StatusNotFound {
		t.Fatalf("foreign member removal status=%d body=%s", got.Code, got.Body.String())
	}
	updateBody := `{"name":"HTTP group updated","procurement_raw_text":"updated supplier note","procurement_confirmed_facts":{"material":"steel"},"package_weight_g":"900","purchase_cost_cny":"18.20","expected_revision":3}`
	updated := request(ownerHandler, http.MethodPut, groupPath, updateBody, "Bearer owner-session", "application/json")
	if updated.Code != http.StatusOK || updated.Header().Get("Cache-Control") != "no-store" {
		t.Fatalf("owner update status=%d headers=%v body=%s", updated.Code, updated.Header(), updated.Body.String())
	}
	var updatedResponse struct {
		Group collections.ProductGroup `json:"group"`
	}
	if err = json.Unmarshal(updated.Body.Bytes(), &updatedResponse); err != nil ||
		updatedResponse.Group.Revision != 4 || updatedResponse.Group.Name != "HTTP group updated" {
		t.Fatalf("invalid update response: %s err=%v", updated.Body.String(), err)
	}
	staleBody := `{"name":"stale","procurement_raw_text":"","procurement_confirmed_facts":{},"expected_revision":2}`
	staleUpdate := request(ownerHandler, http.MethodPut, groupPath, staleBody, "Bearer owner-session", "application/json")
	if staleUpdate.Code != http.StatusConflict || !strings.Contains(staleUpdate.Body.String(), `"code":"PRODUCT_GROUP_REVISION_CONFLICT"`) {
		t.Fatalf("stale owner update must identify revision conflict: status=%d body=%s", staleUpdate.Code, staleUpdate.Body.String())
	}
	if got := request(ownerHandler, http.MethodDelete, groupPath+"?expected_revision=4", "", "Bearer owner-session", ""); got.Code != http.StatusNoContent {
		t.Fatalf("owner group delete status=%d body=%s", got.Code, got.Body.String())
	}
	if source, getErr := store.Get(ctx, owner, ownedSources[0].ID); getErr != nil || source.ID != ownedSources[0].ID {
		t.Fatalf("group deletion affected source product: source=%+v err=%v", source, getErr)
	}
}

func saveHTTPProductGroupSource(t *testing.T, ctx context.Context, store *collections.Store, owner string, n int) collections.Product {
	t.Helper()
	input := collections.Input{
		Platform: "amazon", Site: "US",
		SourceURL: fmt.Sprintf("https://www.amazon.com/dp/B0H%07d", n),
		Status:    "complete",
		Title:     collections.Field[string]{Present: true, Value: fmt.Sprintf("HTTP synthetic source %d", n)},
		Images: collections.Field[[]collections.ImageInput]{Present: true, Value: []collections.ImageInput{
			{URL: fmt.Sprintf("https://example.com/http-group-%d-main.jpg", n), Type: "main"},
		}},
	}
	product, _, err := store.Save(ctx, owner, input)
	if err != nil {
		t.Fatalf("save HTTP source %d: %v", n, err)
	}
	return product
}
