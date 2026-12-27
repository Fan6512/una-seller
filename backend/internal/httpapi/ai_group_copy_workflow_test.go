package httpapi

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/Fan6512/una-seller/backend/internal/aicore"
	"github.com/Fan6512/una-seller/backend/internal/collections"
	"github.com/Fan6512/una-seller/backend/migrations"
)

type groupCopyTestGenerator func(context.Context, aicore.GenerationRequest) (string, error)

func (f groupCopyTestGenerator) Generate(ctx context.Context, r aicore.GenerationRequest) (string, error) {
	return f(ctx, r)
}

type groupCopyTestResolver struct {
	owner string
	gen   groupCopyTestGenerator
}

func (r groupCopyTestResolver) ResolveTextGenerator(_ context.Context, owner string) (aicore.TextGenerator, error) {
	if owner != r.owner || r.gen == nil {
		return nil, aicore.ErrNotConfigured
	}
	return r.gen, nil
}

func (r groupCopyTestResolver) ResolveTranslator(context.Context, string) (aicore.Translator, error) {
	return nil, aicore.ErrNotConfigured
}

func TestAIGroupWorkflow(t *testing.T) {
	dsn := os.Getenv("TEST_DATABASE_URL")
	if dsn == "" {
		if os.Getenv("CI") != "" {
			t.Fatal("TEST_DATABASE_URL missing in CI")
		}
		t.Skip("requires isolated PG17")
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
	const owner = "f1790000-0000-4000-8000-000000000001"
	const other = "f1790000-0000-4000-8000-000000000002"
	defer func() {
		cleanup, stop := context.WithTimeout(context.Background(), 10*time.Second)
		defer stop()
		for _, table := range []string{"product_groups", "own_products", "source_products", "users"} {
			col := "owner_user_id"
			if table == "users" {
				col = "id"
			}
			if _, err := store.DB.Exec(cleanup, "DELETE FROM app."+table+" WHERE "+col+" IN ($1::uuid,$2::uuid)", owner, other); err != nil {
				t.Error(err)
			}
		}
	}()
	var ids []string
	for i := 1; i <= 3; i++ {
		ids = append(ids, saveHTTPProductGroupSource(t, ctx, store, owner, i).ID)
	}
	const privateTitle = "HTTP synthetic source 2 联系人：private-cn-title"
	const privateDescription = "联系人: private-cn-desc"
	const privateBullets = `["微信：private-cn-bullet","支持微信支付"]`
	if _, err = store.DB.Exec(ctx, "UPDATE app.source_products SET title=$1, description=$2, bullet_points=$3::jsonb WHERE id=$4::uuid",
		privateTitle, privateDescription, privateBullets, ids[1]); err != nil {
		t.Fatal(err)
	}
	foreign := saveHTTPProductGroupSource(t, ctx, store, other, 9)
	group, err := store.CreateProductGroup(ctx, owner, collections.ProductGroupInput{
		Name: "Synthetic AI group", ProcurementRawText: "Supplier says steel\nContact someone@example.com\nSupplier password: synthetic-raw-password\nOAuth_token=synthetic-oauth-token\n供应商密码：private-cn-raw\n包裝規格：可堆疊", ProcurementConfirmedFacts: json.RawMessage(`{"material":"steel","specifications":["2 litre",{"api_key":"synthetic-nested-secret"},"password: synthetic-fact-password","聯系方式：private-cn-fact","材料：不鏽鋼"],"color":"手機號＝private-cn-scalar","dimensions":12.5,"api_key":"synthetic-api-credential","supplier_password":"synthetic-supplier-credential","customer_name":"synthetic-customer-name"}`), SourceProductIDs: ids,
	})
	if err != nil {
		t.Fatal(err)
	}

	var calls int
	var response, fail string
	var repeat func()
	mock := groupCopyTestGenerator(func(ctx context.Context, req aicore.GenerationRequest) (string, error) {
		calls++
		got, _ := json.Marshal(req.Input)
		if strings.Contains(string(got), foreign.ID) || strings.Contains(string(got), ids[0]) || strings.Contains(string(got), owner) || strings.Contains(string(got), "someone@example.com") {
			t.Fatal("private metadata or contact field sent to mock")
		}
		for _, excluded := range []string{"private-cn-title", "private-cn-desc", "private-cn-bullet", "private-cn-raw", "private-cn-fact", "private-cn-scalar", "synthetic-oauth-token", "synthetic-raw-password", "synthetic-nested-secret", "synthetic-fact-password", "synthetic-api-credential", "synthetic-supplier-credential", "synthetic-customer-name", "api_key", "supplier_password", "customer_name"} {
			if strings.Contains(string(got), excluded) {
				t.Errorf("provider received private field or value %q", excluded)
			}
		}
		if req.SystemPrompt != aiCopyTranslationPrompt {
			for _, required := range []string{`"material":"steel"`, `"dimensions":12.5`, `"specifications":["2 litre","材料：不鏽鋼"]`, "包裝規格：可堆疊"} {
				if !strings.Contains(string(got), required) {
					t.Errorf("provider missing approved product facts %q: %s", required, got)
				}
			}
		}
		if req.SystemPrompt == aiGroupEnglishPrompt && !strings.Contains(string(got), "支持微信支付") {
			t.Error("nonprivate product fact mentioning WeChat was dropped")
		}
		if req.SystemPrompt == aiCopyTitlesPrompt && (!strings.Contains(string(got), "HTTP synthetic source 1") || strings.Contains(string(got), "HTTP synthetic source 2")) {
			t.Fatalf("title prompt sent unrelated group members: %s", got)
		}
		if req.SystemPrompt == aiCopyTranslationPrompt && string(got) != `{"english_description":"This container is made of steel."}` {
			t.Fatalf("translation source mismatch: %s", got)
		}
		if calls == 1 {
			snap, err := store.ReadProductGroupAI(ctx, owner, group.ID)
			if err != nil || !strings.Contains(snap.Facts.RawText, "private-cn-raw") ||
				!strings.Contains(string(snap.Facts.Facts), "private-cn-fact") {
				t.Fatal("provider filtering altered the local procurement facts")
			}
			found := false
			for _, source := range snap.Facts.Members {
				if source.ID == ids[1] {
					found = source.Title == privateTitle && source.Description == privateDescription &&
						strings.Contains(string(source.BulletPoints), "private-cn-bullet")
				}
			}
			if !found {
				t.Fatal("provider filtering altered the local source snapshot")
			}
		}
		if repeat != nil {
			repeat()
		}
		switch fail {
		case "rate":
			return "", aicore.ErrRateLimited
		case "provider":
			return "", errors.New("mock transient failure")
		}
		return response, nil
	})
	api := collectionAPI{store: store, verifier: stubVerifier{id: owner}, aiCore: aicore.NewService(groupCopyTestResolver{owner, mock})}
	rival := collectionAPI{store: store, verifier: stubVerifier{id: other}, aiCore: api.aiCore}
	path := "/api/v1/product-groups/" + group.ID + "/ai-copy"
	postInput := func(handler collectionAPI, expected int, in aiGroupCopyRequest) {
		t.Helper()
		op, step := in.Operation, in.Step
		body, _ := json.Marshal(in)
		r := httptest.NewRequest(http.MethodPost, path, strings.NewReader(string(body)))
		r.Header.Set("Authorization", "Bearer synthetic")
		r.Header.Set("Content-Type", "application/json")
		w := httptest.NewRecorder()
		handler.productGroups(w, r)
		if w.Code != expected {
			t.Fatalf("%s/%s returned %d, want %d: %s", op, step, w.Code, expected, w.Body.String())
		}
		if w.Code == 429 && w.Header().Get("Retry-After") == "" {
			t.Fatal("Retry-After missing")
		}
		if w.Code == 200 {
			var out struct{ Group collections.ProductGroup }
			if err := json.Unmarshal(w.Body.Bytes(), &out); err != nil {
				t.Fatal(err)
			}
			if out.Group.Revision != group.Revision+1 {
				t.Fatalf("non-monotonic candidate revision: %d", out.Group.Revision)
			}
			group = out.Group
		}
	}
	post := func(handler collectionAPI, expected int, op, step, source string, value json.RawMessage) {
		t.Helper()
		postInput(handler, expected, aiGroupCopyRequest{Operation: op, Step: step, SourceProductID: source, Revision: group.Revision, Value: value})
	}
	read := func() aiGroupCopyCandidates {
		t.Helper()
		got, err := store.GetProductGroup(ctx, owner, group.ID)
		if err != nil {
			t.Fatal(err)
		}
		var out struct {
			AI aiGroupCopyCandidates `json:"ai03"`
		}
		if err = json.Unmarshal(got.Candidates, &out); err != nil {
			t.Fatal(err)
		}
		return out.AI
	}

	post(rival, 404, "generate", "english", "", nil)
	post(api, 404, "generate", "titles", foreign.ID, nil)
	post(api, 422, "generate", "translate", "", nil)
	if calls != 0 {
		t.Fatal("rejected requests reached the provider")
	}
	unbound := api
	unbound.aiCore = nil
	post(unbound, 503, "generate", "english", "", nil)

	response = `{"titles":{"en":"Sturdy Steel Container for Kitchen Storage","es":"Recipiente de acero para cocina","pt":"Recipiente de aço para cozinha"}}`
	post(api, 200, "generate", "titles", ids[0], nil)
	post(api, 200, "adopt", "titles", ids[0], nil)
	unchanged, _ := json.Marshal(read())
	fail = "rate"
	post(api, 429, "generate", "english", "", nil)
	fail = "provider"
	post(api, 502, "generate", "english", "", nil)
	if after, _ := json.Marshal(read()); string(after) != string(unchanged) {
		t.Fatal("failed steps changed saved titles")
	}
	fail = ""
	response = `{"description":"This container is made of steel.","missing_facts":["Capacity"]}`
	post(api, 200, "generate", "english", "", nil)
	response = `{"es":"Este recipiente es de acero.","pt":"Este recipiente é de aço.","review_terms":[]}`
	post(api, 200, "generate", "translate", "", nil)
	batch := aiGroupCopyRequest{Operation: "adopt_batch", Step: "batch", Revision: group.Revision, Targets: []aiGroupCopyTarget{{Step: "english"}, {Step: "translate"}}}
	previousCalls := calls
	beforeBatch, _ := json.Marshal(read())
	postInput(rival, 404, batch)
	invalidBatch := batch
	invalidBatch.Targets = []aiGroupCopyTarget{{Step: "english"}, {Step: "titles", SourceProductID: foreign.ID}}
	postInput(api, 422, invalidBatch)
	invalidBatch.Targets = []aiGroupCopyTarget{{Step: "english"}, {Step: "titles", SourceProductID: ids[0]}} // already adopted
	postInput(api, 422, invalidBatch)
	staleBatch := batch
	staleBatch.Revision--
	postInput(api, 409, staleBatch)
	if after, _ := json.Marshal(read()); string(after) != string(beforeBatch) {
		t.Fatal("rejected batch changed saved state")
	}
	// No AI resolver is needed: selecting already saved group candidates only.
	postInput(unbound, 200, batch)
	if calls != previousCalls || !read().English.Adopted {
		t.Fatal("batch called provider or failed to adopt English")
	}
	postInput(api, 409, batch) // replay with old revision does not change state
	if st := read(); st.Translation == nil || !st.Translation.Adopted || st.Translation.SourceDigest != st.englishDigest() || !st.Titles[ids[0]].Adopted {
		t.Fatalf("candidate readback lost a successful or adopted step: %+v", st)
	}
	post(api, 200, "save", "english", "", json.RawMessage(`{"description":"Use this steel container in the kitchen.","missing_facts":["Capacity"]}`))
	if st := read(); st.Translation != nil {
		t.Fatal("editing English did not invalidate translation")
	}
	post(api, 422, "adopt", "translate", "", nil)
	if src, err := store.Get(ctx, owner, ids[0]); err != nil || src.Title != "HTTP synthetic source 1" {
		t.Fatalf("candidate adoption changed original source: %v", err)
	}

	// Race within the generation step: the returned output is valid but must
	// not write after a source edit invalidates the captured group revision.
	repeat = func() {
		if _, err := store.DB.Exec(ctx, "UPDATE app.source_products SET description=$1 WHERE id=$2::uuid", "Updated during generation", ids[1]); err != nil {
			t.Fatal(err)
		}
	}
	response = `{"description":"Late model output for old facts.","missing_facts":[]}`
	before := read().English.Description
	post(api, 409, "generate", "english", "", nil)
	if st := read(); st.English.Description != before {
		t.Fatalf("late result overwrote candidate: %s", st.English.Description)
	}
	repeat = nil
	post(api, 409, "generate", "english", "", nil)
	draft, err := store.SaveWorkingDraft(ctx, owner, ids[2], collections.WorkingDraftInput{Title: "Manually edited title", Description: "Existing product description"})
	if err != nil {
		t.Fatal(err)
	}
	own, _, err := store.Promote(ctx, owner, ids[2], draft.Revision)
	if err != nil {
		t.Fatal(err)
	}
	group, err = store.GetProductGroup(ctx, owner, group.ID)
	if err != nil {
		t.Fatal(err)
	}
	post(api, 404, "generate", "titles", ids[2], nil)
	response = `{"description":"New candidate for the remaining sources.","missing_facts":[]}`
	post(api, 200, "generate", "english", "", nil)
	post(api, 200, "adopt", "english", "", nil)
	after, err := store.GetOwnProduct(ctx, owner, own.ID)
	if err != nil || after.Title != own.Title || after.Description != own.Description || after.Revision != own.Revision {
		t.Fatalf("adoption modified a transferred product: %v", err)
	}
	// Keep user text local and fail before model resolution, without
	// associating a translation with a redacted English digest.
	const sensitiveEnglish = "The cup is made of steel. 供应商密码：private-cn-translation"
	value, err := json.Marshal(aiGroupEnglish{Description: sensitiveEnglish, MissingFacts: []string{}})
	if err != nil {
		t.Fatal(err)
	}
	post(api, 200, "save", "english", "", value)
	post(api, 422, "generate", "translate", "", nil)
	if st := read(); st.English.Description != sensitiveEnglish || st.Translation != nil {
		t.Fatal("private translation input was changed locally or gained a translation")
	}
	if calls != 7 {
		t.Fatalf("provider was called unexpectedly: %d", calls)
	}
}
