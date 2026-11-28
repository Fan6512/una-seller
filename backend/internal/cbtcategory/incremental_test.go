package cbtcategory

import (
	"maps"
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

func prepareIncrementalFixture(t *testing.T) (string, snapshot, []byte, *httptest.Server, *fixtureVersion) {
	t.Helper()
	dir := t.TempDir()
	initialTree := fixtureTree()
	oldLeaf := PathNode{ID: "CBT202", Name: "Old"}
	initialTree["CBT200"] = fixtureNode(petsPath[:1], []PathNode{petsPath[1], oldLeaf}, "enabled")
	initialTree["CBT202"] = fixtureNode([]PathNode{petsPath[0], oldLeaf}, nil, "enabled")
	initial := generatedVersion(t, version1, initialTree)
	active, err := readDump(bytes.NewReader(initial.body), initial.version)
	if err != nil {
		t.Fatal(err)
	}
	active.Categories["CBT100"] = categoryWithLabel(active.Categories["CBT100"], "家居")
	active.Categories["CBT101"] = categoryWithLabel(active.Categories["CBT101"], "其他")
	active.Categories["CBT200"] = categoryWithLabel(active.Categories["CBT200"], "宠物")
	active.Categories["CBT201"] = categoryWithLabel(active.Categories["CBT201"], "其他")
	active.Categories["CBT202"] = categoryWithLabel(active.Categories["CBT202"], "旧分类")
	if err := saveJSON(dir, activeFile, active); err != nil {
		t.Fatal(err)
	}
	activeRaw, err := os.ReadFile(filepath.Join(dir, activeFile))
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, llmReleaseManagedFile), []byte("{\"managed\":true}\n"), 0600); err != nil {
		t.Fatal(err)
	}
	if _, err := ReconcileLLMUsage(dir, 1000); err != nil {
		t.Fatal(err)
	}
	tree := fixtureTree()
	jugs := PathNode{ID: "CBT102", Name: "Jugs"}
	tree["CBT100"] = fixtureNode(homePath[:1], []PathNode{homePath[1], jugs}, "enabled")
	tree["CBT102"] = fixtureNode([]PathNode{homePath[0], jugs}, nil, "enabled")
	cats := PathNode{ID: "CBT201", Name: "Cats"}
	tree["CBT200"] = fixtureNode(petsPath[:1], []PathNode{cats}, "enabled")
	tree["CBT201"] = fixtureNode([]PathNode{petsPath[0], cats}, nil, "enabled")
	next := generatedVersion(t, version2, tree)
	server, latest := fixtureServer(t)
	latest.Store(next)
	manual := []override{{Path: []PathNode{homePath[0], jugs}, Zh: "水壶"}}
	if err := saveJSON(dir, overrideFile, manual); err != nil {
		t.Fatal(err)
	}
	return dir, active, activeRaw, server, next
}

func categoryWithLabel(item category, label string) category {
	item.Zh = label
	return item
}

func runIncrementalPlanFixture(t *testing.T, dir string, server *httptest.Server) IncrementalPlanReport {
	t.Helper()
	result, err := planIncremental(context.Background(), dir, server.Client(), server.URL+"/sites/CBT/categories/all")
	if err != nil {
		t.Fatal(err)
	}
	return result
}

func TestIncrementalPlanProtectsManagedSnapshotAndDetectsDelta(t *testing.T) {
	dir, _, activeRaw, server, _ := prepareIncrementalFixture(t)
	result := runIncrementalPlanFixture(t, dir, server)
	if result.Counts.Added != 1 || result.Counts.ChangedPath != 1 || result.Counts.Removed != 1 ||
		result.Counts.TranslationNeeded != 1 || result.Counts.ReviewRequired != 2 ||
		!slices.Contains(result.AddedIDs, "CBT102") || !slices.Contains(result.ChangedPathIDs, "CBT201") ||
		!slices.Contains(result.RemovedIDs, "CBT202") {
		t.Fatalf("unexpected incremental plan: %+v", result)
	}
	if result.SourceChars != len([]rune("Pets | Cats")) || result.BudgetRemaining != LLMReviewHardLimit-1000 || !result.BudgetFits {
		t.Fatalf("incorrect incremental quota estimate: %+v", result)
	}
	if _, err := planIncremental(context.Background(), dir, server.Client(), server.URL+"/sites/CBT/categories/all"); err == nil ||
		!strings.Contains(err.Error(), "unfinished incremental plan already exists") {
		t.Fatalf("a plan with no LLM progress was overwritten: %v", err)
	}
	after, err := os.ReadFile(filepath.Join(dir, activeFile))
	if err != nil || !bytes.Equal(activeRaw, after) {
		t.Fatal("incremental plan modified active dictionary")
	}
	if _, err := os.Stat(filepath.Join(dir, stagingFile)); !os.IsNotExist(err) {
		t.Fatal("incremental plan reused ordinary staging state")
	}
	if _, err := os.Stat(filepath.Join(dir, progressFile)); !os.IsNotExist(err) {
		t.Fatal("incremental plan reused ordinary progress journal")
	}
	var manifest incrementalManifest
	if err := readJSONFile(filepath.Join(dir, incrementalManifestFile), &manifest); err != nil {
		t.Fatal(err)
	}
	if manifest.Rows[0].ID != "CBT102" || manifest.Rows[0].Origin != "manual" ||
		manifest.Rows[0].NeedsTranslation || manifest.Rows[1].ID != "CBT201" ||
		manifest.Rows[1].Origin != "pending" || !manifest.Rows[1].NeedsTranslation {
		t.Fatalf("manual override priority or path delta incorrect: %+v", manifest.Rows)
	}
	if err := os.WriteFile(filepath.Join(dir, incrementalCandidatesFile), []byte("{}"), 0600); err != nil {
		t.Fatal(err)
	}
	if _, err := planIncremental(context.Background(), dir, server.Client(), server.URL+"/sites/CBT/categories/all"); err == nil ||
		!strings.Contains(err.Error(), "unfinished incremental plan already exists") {
		t.Fatalf("a new plan overwrote an in-progress incremental run: %v", err)
	}
	if err := os.Remove(filepath.Join(dir, incrementalCandidatesFile)); err != nil {
		t.Fatal(err)
	}
	if err := os.Remove(filepath.Join(dir, llmReleaseManagedFile)); err != nil {
		t.Fatal(err)
	}
	if _, err := planIncremental(context.Background(), dir, server.Client(), server.URL+"/sites/CBT/categories/all"); err == nil {
		t.Fatal("incremental plan accepted missing managed marker")
	}
}

func TestIncrementalBuildAssemblePublishAndRollback(t *testing.T) {
	dir, _, activeRaw, server, _ := prepareIncrementalFixture(t)
	plan := runIncrementalPlanFixture(t, dir, server)
	var calls int
	translator := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		calls++
		var body llmReviewRequest
		if err := json.NewDecoder(req.Body).Decode(&body); err != nil {
			t.Error(err)
		}
		if body.Query != "Pets | Cats" || body.From != "en" || body.To != "zh" || body.ModelType != "llm" {
			t.Errorf("unexpected incremental LLM request: %+v", body)
		}
		_ = json.NewEncoder(w).Encode(map[string]any{
			"from": "en", "to": "zh",
			"trans_result": []map[string]string{{"src": body.Query, "dst": "宠物 | 猫"}},
		})
	}))
	defer translator.Close()
	provider := llmReviewProvider{
		appID: "fixture", key: "fixture", endpoint: translator.URL,
		client: translator.Client(), limit: LLMReviewHardLimit,
	}
	build, err := runIncrementalBuild(context.Background(), dir, 200, LLMReviewHardLimit, provider)
	if err != nil || calls != 1 || build.Completed != 1 || build.RemainingRows != 0 ||
		build.UsageChars != 1000+len([]rune("Pets | Cats")) {
		t.Fatalf("incremental build failed: %+v calls=%d err=%v", build, calls, err)
	}
	assembled, err := AssembleIncremental(dir)
	if err != nil || assembled.ReviewRows != 2 || assembled.RemovedRows != 1 || assembled.DeferredEnglish != 0 {
		t.Fatalf("incremental assemble failed: %+v %v", assembled, err)
	}
	approvalTemplatePath := filepath.Join(dir, incrementalApprovalFile)
	approvalTemplateRaw, err := os.ReadFile(approvalTemplatePath)
	if err != nil {
		t.Fatal(err)
	}
	operatorEdit := []byte("{\"reviewer\":\"operator-edit\"}\n")
	if err := os.WriteFile(approvalTemplatePath, operatorEdit, 0600); err != nil {
		t.Fatal(err)
	}
	if _, err := AssembleIncremental(dir); err == nil ||
		!strings.Contains(err.Error(), "approval file has been edited") {
		t.Fatalf("assemble overwrote or accepted an operator-edited approval: %v", err)
	}
	preservedApproval, err := os.ReadFile(approvalTemplatePath)
	if err != nil || !bytes.Equal(preservedApproval, operatorEdit) {
		t.Fatal("reassemble overwrote the operator-edited approval file")
	}
	if err := os.WriteFile(approvalTemplatePath, approvalTemplateRaw, 0600); err != nil {
		t.Fatal(err)
	}
	currentActive, err := os.ReadFile(filepath.Join(dir, activeFile))
	if err != nil || !bytes.Equal(activeRaw, currentActive) {
		t.Fatal("incremental build or assemble modified active.json")
	}
	for _, name := range []string{stagingFile, progressFile} {
		if _, err := os.Stat(filepath.Join(dir, name)); !os.IsNotExist(err) {
			t.Fatalf("incremental workflow reused legacy state file %s", name)
		}
	}
	if assembled.ActiveSHA256 != plan.ActiveSHA256 || assembled.SourceSHA256 != plan.SourceSHA256 {
		t.Fatal("assembled evidence does not bind to plan")
	}
	var approval incrementalApproval
	if err := readJSONFile(filepath.Join(dir, incrementalApprovalFile), &approval); err != nil {
		t.Fatal(err)
	}
	approval.Reviewer = "fixture-reviewer"
	for i := range approval.Rows {
		approval.Rows[i].Accepted = true
	}
	if len(approval.RemovedRows) != 1 || approval.RemovedRows[0].ID != "CBT202" {
		t.Fatalf("removed category is missing from approval template: %+v", approval.RemovedRows)
	}
	approval.RemovedRows[0].Accepted = true
	invalidLabelApproval := approval
	invalidLabelApproval.Rows = slices.Clone(approval.Rows)
	for i := range invalidLabelApproval.Rows {
		if invalidLabelApproval.Rows[i].ID == "CBT201" {
			invalidLabelApproval.Rows[i].FinalLabel = "猫\ninvalid"
		}
	}
	invalidLabelRaw, _, err := incrementalJSON(invalidLabelApproval)
	if err != nil {
		t.Fatal(err)
	}
	invalidLabelPath := filepath.Join(dir, "invalid-label-approval.json")
	if err := os.WriteFile(invalidLabelPath, invalidLabelRaw, 0600); err != nil {
		t.Fatal(err)
	}
	if _, err := PublishIncremental(dir, IncrementalPublishInput{
		ApprovalPath: invalidLabelPath, ApprovalSHA256: incrementalHash(invalidLabelRaw),
		ActiveSHA256: plan.ActiveSHA256,
	}, false); err == nil {
		t.Fatal("publish accepted an invalid corrected LLM label")
	}
	approvalRaw, _, err := incrementalJSON(approval)
	if err != nil {
		t.Fatal(err)
	}
	approvalPath := filepath.Join(dir, "approved-incremental.json")
	if err := os.WriteFile(approvalPath, approvalRaw, 0600); err != nil {
		t.Fatal(err)
	}
	input := IncrementalPublishInput{
		ApprovalPath: approvalPath, ApprovalSHA256: incrementalHash(approvalRaw),
		ActiveSHA256: plan.ActiveSHA256,
	}
	rejected := approval
	rejected.RemovedRows = slices.Clone(approval.RemovedRows)
	rejected.RemovedRows[0].Accepted = false
	rejectedRaw, _, err := incrementalJSON(rejected)
	if err != nil {
		t.Fatal(err)
	}
	rejectedPath := filepath.Join(dir, "rejected-incremental.json")
	if err := os.WriteFile(rejectedPath, rejectedRaw, 0600); err != nil {
		t.Fatal(err)
	}
	if _, err := PublishIncremental(dir, IncrementalPublishInput{
		ApprovalPath: rejectedPath, ApprovalSHA256: incrementalHash(rejectedRaw),
		ActiveSHA256: plan.ActiveSHA256,
	}, false); err == nil {
		t.Fatal("publish accepted a removed category without explicit approval")
	}
	dryRun, err := PublishIncremental(dir, input, false)
	if err != nil || dryRun.Applied || dryRun.ReviewRows != 2 || dryRun.RemovedRows != 1 {
		t.Fatalf("incremental publish dry-run failed: %+v %v", dryRun, err)
	}
	if _, err := os.Stat(filepath.Join(dir, releaseBackupName(plan.ActiveSHA256))); !os.IsNotExist(err) {
		t.Fatal("incremental dry-run created a backup")
	}
	published, err := PublishIncremental(dir, input, true)
	if err != nil || !published.Applied || published.RemovedRows != 1 {
		t.Fatalf("incremental publish failed: %+v %v", published, err)
	}
	approvedEvidence, err := os.ReadFile(filepath.Join(dir, incrementalApprovedFile))
	if err != nil || !bytes.Equal(approvedEvidence, approvalRaw) {
		t.Fatal("publish did not preserve the exact externally supplied approval evidence")
	}
	var publishedReceipt incrementalPublishedReceipt
	if err := readJSONFile(filepath.Join(dir, incrementalPublishedFile), &publishedReceipt); err != nil ||
		publishedReceipt.BeforeSHA256 != plan.ActiveSHA256 || publishedReceipt.AfterSHA256 != published.AfterSHA256 ||
		publishedReceipt.ApprovalSHA256 != incrementalHash(approvalRaw) {
		t.Fatalf("publish receipt does not bind the exact approved active switch: %+v %v", publishedReceipt, err)
	}
	publishedActiveRaw, err := os.ReadFile(filepath.Join(dir, activeFile))
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, activeFile), append(slices.Clone(publishedActiveRaw), ' '), 0600); err != nil {
		t.Fatal(err)
	}
	if _, err := planIncremental(context.Background(), dir, server.Client(), server.URL+"/sites/CBT/categories/all"); err == nil ||
		!strings.Contains(err.Error(), "does not match the previous incremental publish receipt") {
		t.Fatalf("plan accepted an active snapshot modified after publication: %v", err)
	}
	if err := os.WriteFile(filepath.Join(dir, activeFile), publishedActiveRaw, 0600); err != nil {
		t.Fatal(err)
	}
	active, err := loadSnapshot(filepath.Join(dir, activeFile))
	if err != nil {
		t.Fatal(err)
	}
	if active.Version.Created != version2 || active.Categories["CBT101"].Zh != "其他" ||
		active.Categories["CBT102"].Zh != "水壶" || active.Categories["CBT201"].Zh != "猫" ||
		active.Categories["CBT202"].ID != "" || len(active.Retired["CBT202"]) != 1 ||
		active.Retired["CBT202"][0].Zh != "旧分类" {
		t.Fatalf("published snapshot lost translations or official version: %+v", active)
	}
	if err := ensureIncrementalManaged(dir); err != nil {
		t.Fatalf("managed marker was removed: %v", err)
	}
	if _, err := update(context.Background(), dir, nil, "", nil, 0); err == nil ||
		!strings.Contains(err.Error(), "ordinary CBT dictionary updater disabled") {
		t.Fatalf("ordinary updater was not blocked after incremental release: %v", err)
	}
	fakeBackup := active
	fakeBackup.Categories = maps.Clone(active.Categories)
	fakeCategory := fakeBackup.Categories["CBT101"]
	fakeCategory.Zh = "不属于本轮的备份"
	fakeBackup.Categories["CBT101"] = fakeCategory
	fakeBackupRaw, fakeBackupHash, err := incrementalJSON(fakeBackup)
	if err != nil {
		t.Fatal(err)
	}
	if err := writeReleaseBytes(dir, releaseBackupName(fakeBackupHash), fakeBackupRaw); err != nil {
		t.Fatal(err)
	}
	if _, err := RollbackIncremental(dir, published.AfterSHA256, fakeBackupHash, true); err == nil {
		t.Fatal("rollback applied a backup that does not match the current round")
	}
	stillPublished, err := os.ReadFile(filepath.Join(dir, activeFile))
	if err != nil || !bytes.Equal(stillPublished, publishedActiveRaw) {
		t.Fatal("rejected rollback target changed active.json")
	}
	rolled, err := RollbackIncremental(dir, published.AfterSHA256, plan.ActiveSHA256, true)
	if err != nil || !rolled.Applied {
		t.Fatalf("incremental rollback failed: %+v %v", rolled, err)
	}
	restored, err := os.ReadFile(filepath.Join(dir, activeFile))
	if err != nil || !bytes.Equal(restored, activeRaw) {
		t.Fatal("incremental rollback did not restore exact original bytes")
	}
	if err := ensureIncrementalManaged(dir); err != nil {
		t.Fatalf("rollback removed managed marker: %v", err)
	}
	if _, err := os.Stat(filepath.Join(dir, incrementalManifestFile)); !os.IsNotExist(err) {
		t.Fatal("successful rollback did not archive the completed incremental manifest")
	}
	if _, err := os.Stat(filepath.Join(dir, "incremental-archive")); err != nil {
		t.Fatal("successful rollback did not archive incremental evidence")
	}
	archivedApproval := filepath.Join(dir, "incremental-archive", plan.ManifestSHA256[:12]+"-"+incrementalApprovedFile)
	archivedApprovalRaw, err := os.ReadFile(archivedApproval)
	if err != nil || !bytes.Equal(archivedApprovalRaw, approvalRaw) {
		t.Fatal("successful rollback did not archive the exact approved evidence")
	}
	archivedPublish := filepath.Join(dir, "incremental-archive", plan.ManifestSHA256[:12]+"-"+incrementalPublishedFile)
	if _, err := os.Stat(archivedPublish); err != nil {
		t.Fatal("successful rollback did not archive the exact active-switch receipt")
	}
	if _, err := planIncremental(context.Background(), dir, server.Client(), server.URL+"/sites/CBT/categories/all"); err != nil {
		t.Fatalf("new incremental plan after rollback failed: %v", err)
	}
}

func TestIncrementalBuildBudgetAndPendingFailClosed(t *testing.T) {
	dir, _, _, server, _ := prepareIncrementalFixture(t)
	runIncrementalPlanFixture(t, dir, server)
	var calls int
	translator := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		calls++
		_, _ = w.Write([]byte("{}"))
	}))
	defer translator.Close()
	provider := llmReviewProvider{
		appID: "fixture", key: "fixture", endpoint: translator.URL,
		client: translator.Client(), limit: 1001,
	}
	if _, err := runIncrementalBuild(context.Background(), dir, 1, 1001, provider); err == nil || calls != 0 {
		t.Fatal("incomplete remaining budget was not rejected before the first request")
	}
	if err := os.WriteFile(filepath.Join(dir, incrementalPendingFile), []byte("{}"), 0600); err != nil {
		t.Fatal(err)
	}
	provider.limit = LLMReviewHardLimit
	if _, err := runIncrementalBuild(context.Background(), dir, 1, LLMReviewHardLimit, provider); err == nil || calls != 0 {
		t.Fatal("unresolved incremental pending attempt did not block a retry")
	}
	if _, err := AssembleIncremental(dir); err == nil {
		t.Fatal("assemble accepted unresolved incremental pending attempt")
	}
}

func TestIncrementalPlanNoOpAndSameTimestampCollision(t *testing.T) {
	dir := t.TempDir()
	fixture := generatedVersion(t, version1, fixtureTree())
	active, err := readDump(bytes.NewReader(fixture.body), fixture.version)
	if err != nil {
		t.Fatal(err)
	}
	active.Categories["CBT101"] = categoryWithLabel(active.Categories["CBT101"], "其他")
	if err := saveJSON(dir, activeFile, active); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, llmReleaseManagedFile), []byte("{\"managed\":true}\n"), 0600); err != nil {
		t.Fatal(err)
	}
	if _, err := ReconcileLLMUsage(dir, 100); err != nil {
		t.Fatal(err)
	}
	server, latest := fixtureServer(t)
	result, err := planIncremental(context.Background(), dir, server.Client(), server.URL+"/sites/CBT/categories/all")
	if err != nil || !result.NoOp || result.Counts.Added+result.Counts.ChangedPath+
		result.Counts.MetadataChanged+result.Counts.Removed+result.Counts.TranslationNeeded != 0 {
		t.Fatalf("same official version should be a no-op: %+v %v", result, err)
	}
	if _, err := AssembleIncremental(dir); err == nil ||
		!strings.Contains(err.Error(), "dictionary is unchanged") {
		t.Fatalf("unchanged official dictionary should not be assembled: %v", err)
	}
	tree := fixtureTree()
	leaf := tree["CBT101"]
	allowed := false
	leaf.Settings.ListingAllowed = &allowed
	tree["CBT101"] = leaf
	latest.Store(generatedVersion(t, version1, tree))
	if _, err := planIncremental(context.Background(), dir, server.Client(), server.URL+"/sites/CBT/categories/all"); err == nil ||
		!strings.Contains(err.Error(), "same creation time but a different MD5") {
		t.Fatalf("same timestamp with different official dump must fail closed: %v", err)
	}
}

func TestValidIncrementalCandidateLabel(t *testing.T) {
	item := category{ID: "CBT101", Name: "Cats"}
	if !validIncrementalCandidateLabel("猫 Nintendo", item) {
		t.Fatal("valid Chinese label containing an ordinary Latin character was rejected")
	}
	for _, label := range []string{"猫|狗", "猫｜狗", "猫\n", "猫\r"} {
		if validIncrementalCandidateLabel(label, item) {
			t.Fatalf("unsafe incremental candidate label was accepted: %q", label)
		}
	}
}

func TestSafeIncrementalLLMSourceRejectsAmbiguousPaths(t *testing.T) {
	if !safeIncrementalLLMSource([]PathNode{{ID: "CBT1", Name: "Home"}, {ID: "CBT2", Name: "Kettles"}}) {
		t.Fatal("valid full category path was rejected")
	}
	if safeIncrementalLLMSource([]PathNode{{ID: "CBT1", Name: "Home | Pets"}}) {
		t.Fatal("category name containing the path separator was accepted")
	}
	if safeIncrementalLLMSource([]PathNode{{ID: "CBT1", Name: strings.Repeat("a", 1200)}, {ID: "CBT2", Name: strings.Repeat("b", 1200)}}) {
		t.Fatal("oversized full category path was accepted")
	}
}

func TestIncrementalEnglishFallbackRequiresSeparateApproval(t *testing.T) {
	dir, _, _, server, _ := prepareIncrementalFixture(t)
	plan := runIncrementalPlanFixture(t, dir, server)
	translator := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		var body llmReviewRequest
		if err := json.NewDecoder(req.Body).Decode(&body); err != nil {
			t.Error(err)
		}
		_ = json.NewEncoder(w).Encode(map[string]any{
			"from": "en", "to": "zh",
			"trans_result": []map[string]string{{"src": body.Query, "dst": body.Query}},
		})
	}))
	defer translator.Close()
	provider := llmReviewProvider{
		appID: "fixture", key: "fixture", endpoint: translator.URL,
		client: translator.Client(), limit: LLMReviewHardLimit,
	}
	build, err := runIncrementalBuild(context.Background(), dir, 200, LLMReviewHardLimit, provider)
	if err != nil || build.Deferred != 1 || build.RemainingRows != 0 {
		t.Fatalf("English fallback was not recorded as deferred: %+v %v", build, err)
	}
	if _, err := AssembleIncremental(dir); err != nil {
		t.Fatal(err)
	}
	var approval incrementalApproval
	if err := readJSONFile(filepath.Join(dir, incrementalApprovalFile), &approval); err != nil {
		t.Fatal(err)
	}
	approval.Reviewer = "fixture-reviewer"
	for i := range approval.Rows {
		approval.Rows[i].Accepted = true
		if approval.Rows[i].ID == "CBT201" && approval.Rows[i].AcceptEnglishFallback {
			t.Fatal("approval template pre-accepted an English fallback")
		}
	}
	for i := range approval.RemovedRows {
		approval.RemovedRows[i].Accepted = true
	}
	approvalRaw, _, err := incrementalJSON(approval)
	if err != nil {
		t.Fatal(err)
	}
	approvalPath := filepath.Join(dir, "fallback-approval.json")
	if err := os.WriteFile(approvalPath, approvalRaw, 0600); err != nil {
		t.Fatal(err)
	}
	input := IncrementalPublishInput{
		ApprovalPath: approvalPath, ApprovalSHA256: incrementalHash(approvalRaw),
		ActiveSHA256: plan.ActiveSHA256,
	}
	if _, err := PublishIncremental(dir, input, false); err == nil {
		t.Fatal("publish accepted an English fallback without its separate acceptance flag")
	}
	for i := range approval.Rows {
		if approval.Rows[i].ID == "CBT201" {
			approval.Rows[i].AcceptEnglishFallback = true
		}
	}
	approvalRaw, _, err = incrementalJSON(approval)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(approvalPath, approvalRaw, 0600); err != nil {
		t.Fatal(err)
	}
	input.ApprovalSHA256 = incrementalHash(approvalRaw)
	if _, err := PublishIncremental(dir, input, false); err != nil {
		t.Fatalf("explicit English fallback acceptance was not honored: %v", err)
	}
}

func TestIncrementalManualOverridePrecedesGlossary(t *testing.T) {
	item := category{
		ID: "CBT900", Name: "Electric Kettles",
		Path:  []PathNode{{ID: "CBT900", Name: "Electric Kettles"}},
		Depth: 1, Status: "enabled",
	}
	active := snapshot{Version: version{Created: version1}, Categories: map[string]category{}}
	source := snapshot{Version: version{Created: version2}, Categories: map[string]category{"CBT900": item}}
	plain := buildIncrementalManifest(active, source, strings.Repeat("a", 64), nil)
	if len(plain.Rows) != 1 || plain.Rows[0].Origin != "glossary" || plain.Rows[0].Label != "电水壶" {
		t.Fatalf("incremental glossary was not applied: %+v", plain.Rows)
	}
	overrides := map[string]string{pathKey(item.Path): "手动水壶"}
	manual := buildIncrementalManifest(active, source, strings.Repeat("a", 64), overrides)
	if len(manual.Rows) != 1 || manual.Rows[0].Origin != "manual" || manual.Rows[0].Label != "手动水壶" {
		t.Fatalf("manual override did not take priority over glossary: %+v", manual.Rows)
	}
}

func TestIncrementalBuildFailureReportsReservationAndPendingRow(t *testing.T) {
	dir, _, _, server, _ := prepareIncrementalFixture(t)
	runIncrementalPlanFixture(t, dir, server)
	translator := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		http.Error(w, "upstream unavailable", http.StatusBadGateway)
	}))
	defer translator.Close()
	provider := llmReviewProvider{
		appID: "fixture", key: "fixture", endpoint: translator.URL,
		client: translator.Client(), limit: LLMReviewHardLimit,
	}
	report, err := runIncrementalBuild(context.Background(), dir, 200, LLMReviewHardLimit, provider)
	if err == nil || report.PendingID != "CBT201" ||
		report.ReservedChars != len([]rune("Pets | Cats")) ||
		report.UsageChars != 1000+len([]rune("Pets | Cats")) {
		t.Fatalf("failed attempt did not report its reservation and pending row: %+v %v", report, err)
	}
	if _, err := os.Stat(filepath.Join(dir, incrementalPendingFile)); err != nil {
		t.Fatalf("failed upstream attempt did not retain its pending marker: %v", err)
	}
}

func TestIncrementalMetadataPreservesPublishedLabel(t *testing.T) {
	item := category{
		ID: "CBT900", Name: "Electric Kettles",
		Path:  []PathNode{{ID: "CBT900", Name: "Electric Kettles"}},
		Depth: 1, Status: "enabled", Zh: "已复核电热水壶",
	}
	active := snapshot{Version: version{Created: version1}, Categories: map[string]category{item.ID: item}}
	official := item
	official.Zh = ""
	official.ListingAllowed = true
	source := snapshot{Version: version{Created: version2}, Categories: map[string]category{item.ID: official}}
	overrides := map[string]string{pathKey(item.Path): "人工水壶"}
	manifest := buildIncrementalManifest(active, source, strings.Repeat("a", 64), overrides)
	if len(manifest.Rows) != 1 || manifest.Rows[0].Origin != "existing" || manifest.Rows[0].Label != item.Zh {
		t.Fatalf("metadata-only change replaced a published translation: %+v", manifest.Rows)
	}
	candidate := snapshot{Version: source.Version, Categories: map[string]category{item.ID: categoryWithLabel(official, item.Zh)}}
	if err := validateIncrementalCandidateIdentity(active, source, candidate, manifest); err != nil {
		t.Fatal(err)
	}
	candidate.Categories[item.ID] = categoryWithLabel(official, "人工水壶")
	if err := validateIncrementalCandidateIdentity(active, source, candidate, manifest); err == nil {
		t.Fatal("metadata-only candidate overwrote a published translation")
	}

	item.Zh = ""
	active.Categories[item.ID] = item
	manifest = buildIncrementalManifest(active, source, strings.Repeat("a", 64), overrides)
	if len(manifest.Rows) != 1 || manifest.Rows[0].Origin != "manual" || manifest.Rows[0].Label != "人工水壶" {
		t.Fatalf("metadata-only untranslated category did not accept an explicit manual override: %+v", manifest.Rows)
	}
	candidate.Categories[item.ID] = categoryWithLabel(official, "人工水壶")
	if err := validateIncrementalCandidateIdentity(active, source, candidate, manifest); err != nil {
		t.Fatalf("metadata-only manual correction was rejected: %v", err)
	}

	item.Status, item.Zh = "disabled", ""
	active.Categories[item.ID] = item
	manifest = buildIncrementalManifest(active, source, strings.Repeat("a", 64), overrides)
	if len(manifest.Rows) != 1 || manifest.Rows[0].Origin != "manual" || manifest.Rows[0].NeedsTranslation {
		t.Fatalf("newly enabled untranslated category did not use its manual override: %+v", manifest.Rows)
	}
	if err := validateIncrementalCandidateIdentity(active, source, candidate, manifest); err != nil {
		t.Fatalf("newly enabled manual translation was rejected: %v", err)
	}
}

func TestExpectedIncrementalRetiredKeepsLatestReintroducedCategory(t *testing.T) {
	path := []PathNode{{ID: "CBT900", Name: "Electric Kettles"}}
	older := category{ID: "CBT900", Name: "Electric Kettles", Path: path, Depth: 1, Status: "enabled", Zh: "旧电水壶"}
	latest := category{ID: "CBT900", Name: "Electric Kettles", Path: path, Depth: 1, Status: "enabled", Zh: "新电水壶"}
	active := snapshot{
		Categories: map[string]category{"CBT900": latest},
		Retired:    map[string][]category{"CBT900": {older}},
	}
	result := expectedIncrementalRetired(active, incrementalManifest{RemovedIDs: []string{"CBT900"}})
	if len(result["CBT900"]) != 2 || result["CBT900"][1].Zh != "新电水壶" {
		t.Fatalf("latest removed category revision was not appended to retired history: %+v", result["CBT900"])
	}
}

func TestIncrementalProgressDetectsOrphanedSource(t *testing.T) {
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, incrementalSourceFile), []byte("{}\n"), 0600); err != nil {
		t.Fatal(err)
	}
	progress, err := incrementalProgressExists(dir)
	if err != nil || !progress {
		t.Fatalf("orphaned incremental source was not treated as unfinished evidence: progress=%v err=%v", progress, err)
	}
}

func TestIncrementalCorrectionAppliesToUnchangedUntranslatedAndKnownBadRows(t *testing.T) {
	path := []PathNode{{ID: "CBT900", Name: "Space Heaters"}}
	item := category{
		ID: "CBT900", Name: "Space Heaters", Path: path,
		Depth: 1, Status: "enabled", Zh: "太空加热器",
	}
	active := snapshot{Version: version{Created: version1}, Categories: map[string]category{item.ID: item}}
	source := snapshot{Version: version{Created: version2}, Categories: map[string]category{item.ID: item}}

	glossary := buildIncrementalManifest(active, source, strings.Repeat("a", 64), nil)
	if len(glossary.Rows) != 1 || glossary.Rows[0].Kind != "unchanged" ||
		glossary.Rows[0].Origin != "glossary" || glossary.Rows[0].Label != "取暖器" ||
		glossary.Rows[0].NeedsTranslation {
		t.Fatalf("known-bad unchanged label was not corrected by glossary: %+v", glossary.Rows)
	}

	item.Zh = ""
	active.Categories[item.ID] = item
	source.Categories[item.ID] = item
	overrides := map[string]string{pathKey(path): "空间取暖器"}
	manual := buildIncrementalManifest(active, source, strings.Repeat("a", 64), overrides)
	if len(manual.Rows) != 1 || manual.Rows[0].Kind != "unchanged" ||
		manual.Rows[0].Origin != "manual" || manual.Rows[0].Label != "空间取暖器" ||
		manual.Rows[0].NeedsTranslation {
		t.Fatalf("unchanged untranslated label was not filled by manual override: %+v", manual.Rows)
	}
}
