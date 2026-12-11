package meli

import (
	"context"
	"errors"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/Fan6512/una-seller/backend/migrations"
	"github.com/jackc/pgx/v5/pgxpool"
)

func TestOperationsSummaryOwnerScopedAndAccuratePostgres(t *testing.T) {
	dsn := os.Getenv("TEST_DATABASE_URL")
	if dsn == "" {
		t.Skip("PostgreSQL integration requires TEST_DATABASE_URL")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	db, err := pgxpool.New(ctx, dsn)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	if err := migrations.Apply(ctx, db); err != nil {
		t.Fatal(err)
	}
	var ownerA, ownerB, storeA, storeB string
	for _, target := range []*string{&ownerA, &ownerB, &storeA, &storeB} {
		if err := db.QueryRow(ctx, `SELECT gen_random_uuid()::text`).Scan(target); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := db.Exec(ctx, `INSERT INTO app.users(id) VALUES($1),($2)`, ownerA, ownerB); err != nil {
		t.Fatal(err)
	}
	defer db.Exec(ctx, `DELETE FROM app.users WHERE id IN ($1,$2)`, ownerA, ownerB)
	defer db.Exec(ctx, `DELETE FROM app.meli_store_connections WHERE id IN ($1,$2)`, storeA, storeB)
	mapping := `[{"user_id":"111","site_id":"MLB","logistic_type":"remote"}]`
	for _, row := range [][4]string{{storeA, ownerA, "900", "connected"}, {storeB, ownerB, "901", "connected"}} {
		if _, err := db.Exec(ctx, `INSERT INTO app.meli_store_connections
			(id,owner_user_id,seller_id,nickname,display_name,marketplaces,marketplaces_status,status,
			 access_token_ciphertext,refresh_token_ciphertext,access_token_expires_at)
			VALUES($1,$2,$3,$4,CASE WHEN $3='900' THEN '运营测试店' ELSE NULL END,$5::jsonb,'verified',$6,decode('aa','hex'),decode('aa','hex'),now()+interval '1 hour')`,
			row[0], row[1], row[2], "store-"+row[2], mapping, row[3]); err != nil {
			t.Fatal(err)
		}
	}
	// The database independently enforces the same Unicode code-point limit as the service.
	if _, err := db.Exec(ctx, `UPDATE app.meli_store_connections SET display_name=$2 WHERE id=$1`,
		storeB, strings.Repeat("界", 32)); err != nil {
		t.Fatalf("32-character display name rejected by database: %v", err)
	}
	if _, err := db.Exec(ctx, `UPDATE app.meli_store_connections SET display_name=$2 WHERE id=$1`,
		storeB, strings.Repeat("界", 33)); err == nil {
		t.Fatal("database accepted a 33-character display name")
	}
	if _, err := db.Exec(ctx, `UPDATE app.meli_store_connections SET display_name=NULL WHERE id=$1`, storeB); err != nil {
		t.Fatal(err)
	}
	// Fix the order creation time and the sales read clock to the same Beijing day.
	// The other operations assertions intentionally keep their live timestamps.
	salesTime := time.Date(2026, 11, 26, 16, 0, 0, 0, time.UTC)
	// Owner A has one row of each counted state plus rows that must be excluded.
	if _, err := db.Exec(ctx, `INSERT INTO app.meli_orders
		(store_id,site_id,logistic_type,seller_id,order_id,status,currency_id,total_amount,date_created,last_updated,updated_at)
		VALUES($1,'MLB','remote','111','901','paid','USD',10,$2,now(),now()),
		($1,'MLB','remote','111','902','cancelled','USD',10,$2,now(),now())`, storeA, salesTime); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(ctx, `INSERT INTO app.meli_customer_notifications
		(store_id,owner_user_id,parent_seller_id,seller_id,site_id,topic,resource_id,related_id,status,direction,created_at,checked_at)
		VALUES($1,$2,'900','111','MLB','marketplace_questions','1','CBT1','UNANSWERED','',now(),now()),
		($1,$2,'900','111','MLB','marketplace_questions','2','CBT1','ANSWERED','',now(),now()),
		($1,$2,'900','111','MLB','marketplace_messages','aaaaaaaaaaaaaaaa','700','available','incoming',now()-interval '2 days',now()),
		($1,$2,'900','111','MLB','marketplace_messages','bbbbbbbbbbbbbbbb','700','available','outgoing',now()-interval '1 day',now())`,
		storeA, ownerA); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(ctx, `INSERT INTO app.meli_claim_notifications
		(store_id,owner_user_id,parent_seller_id,seller_id,site_id,claim_id,resource_type,related_id,status,stage,claim_type,reason_code,last_updated,checked_at)
		VALUES($1,$2,'900','111','MLB','1','order','1','opened','claim','mediations','PNR1',now(),now()),
		($1,$2,'900','111','MLB','2','order','2','closed','claim','mediations','PNR1',now(),now())`, storeA, ownerA); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(ctx, `INSERT INTO app.meli_item_notifications
		(store_id,owner_user_id,parent_seller_id,seller_id,site_id,item_id,status,last_updated,checked_at)
		VALUES($1,$2,'900','111','MLB','MLB1','paused',now(),now()),
		($1,$2,'900','111','MLB','MLB2','active',now(),now())`, storeA, ownerA); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(ctx, `INSERT INTO app.meli_notification_jobs
		(store_id,owner_user_id,parent_seller_id,application_id,notification_user_id,topic,resource_id,dead_at)
		VALUES($1,$2,'900','test-client','900','marketplace_orders','1',NULL),
		($1,$2,'900','test-client','111','marketplace_orders','2',NULL),
		($1,$2,'900','test-client','111','marketplace_orders','3',now())`, storeA, ownerA); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(ctx, `UPDATE app.meli_customer_notifications SET
		answer=CASE WHEN topic='marketplace_questions' AND resource_id='2' THEN 'fixture seller answer' ELSE answer END,
		body=CASE WHEN topic='marketplace_messages' AND direction='outgoing' THEN 'fixture outgoing reply' ELSE body END
		WHERE store_id=$1`, storeA); err != nil {
		t.Fatal(err)
	}
	svc := &Service{db: db, cfg: Config{ClientID: "test-client"}}
	questions, err := svc.ListAfterSales(ctx, ownerA, storeA, "MLB", "question", "", 50, "")
	if err != nil || len(questions.Items) != 2 || questions.NextCursor != "" {
		t.Fatalf("question projection list: %+v %v", questions, err)
	}
	if questions.Items[0].ResourceID != "2" || questions.Items[0].Answer != "fixture seller answer" || questions.Items[1].Answer != "" {
		t.Fatalf("stored question reply not preserved: %+v", questions)
	}
	messages, err := svc.ListAfterSales(ctx, ownerA, storeA, "MLB", "message", "", 50, "")
	if err != nil || len(messages.Items) != 2 || messages.NextCursor != "" {
		t.Fatalf("message projection list: %+v %v", messages, err)
	}
	if messages.Items[0].Direction != "outgoing" || messages.Items[0].Body != "fixture outgoing reply" || messages.Items[1].Direction != "incoming" {
		t.Fatalf("stored seller reply and buyer message are not distinct: %+v", messages)
	}
	claims, err := svc.ListAfterSales(ctx, ownerA, storeA, "MLB", "claim", "", 50, "")
	if err != nil || len(claims.Items) != 2 || claims.Items[0].EvidenceCurrent ||
		claims.Items[0].ClaimEvidence != "unknown" || claims.Items[0].DueAt != nil ||
		claims.Items[1].EvidenceCurrent || claims.Items[1].ClaimEvidence != "unknown" ||
		claims.Items[1].DueAt != nil {
		t.Fatalf("claim projection list: %+v %v", claims, err)
	}
	first, err := svc.ListAfterSales(ctx, ownerA, storeA, "MLB", "", "", 2, "")
	if err != nil || len(first.Items) != 2 || first.NextCursor == "" {
		t.Fatalf("first after-sales page: %+v %v", first, err)
	}
	second, err := svc.ListAfterSales(ctx, ownerA, storeA, "MLB", "", "", 2, first.NextCursor)
	if err != nil || len(second.Items) != 2 || second.NextCursor == "" ||
		(first.Items[0].ResourceID == second.Items[0].ResourceID && first.Items[0].Kind == second.Items[0].Kind) {
		t.Fatalf("second after-sales page or cursor: %+v %v", second, err)
	}
	foreignAfterSales, err := svc.ListAfterSales(ctx, ownerB, storeA, "", "", "", 50, "")
	if err != nil || len(foreignAfterSales.Items) != 0 {
		t.Fatalf("foreign after-sales projection leaked: %+v %v", foreignAfterSales, err)
	}
	if _, err := svc.ListAfterSales(ctx, ownerA, storeA, "mlb", "", "", 50, ""); !errors.Is(err, ErrInvalidAfterSalesFilter) {
		t.Fatalf("invalid site filter accepted: %v", err)
	}
	got, err := svc.OperationsSummary(ctx, ownerA)
	if err != nil {
		t.Fatal(err)
	}
	if len(got.Stores) != 1 {
		t.Fatalf("stores=%d", len(got.Stores))
	}
	s := got.Stores[0]
	if s.Nickname != "运营测试店" || s.OfficialNickname != "store-900" || !s.Connected || s.PaidOrders != 1 || s.CachedUnanswered == nil || *s.CachedUnanswered != 1 ||
		s.PendingMessages == nil || *s.PendingMessages != 0 || s.OpenClaims == nil || *s.OpenClaims != 1 ||
		s.PausedItems == nil || *s.PausedItems != 1 || s.PendingJobs != 2 || s.DeadJobs != 1 {
		t.Fatalf("summary mismatch: %+v", s)
	}
	other, err := svc.OperationsSummary(ctx, ownerB)
	if err != nil {
		t.Fatal(err)
	}
	if len(other.Stores) != 1 || other.Stores[0].StoreID != storeB || other.Stores[0].Nickname != "store-901" || other.Stores[0].OfficialNickname != "store-901" || other.Stores[0].PaidOrders != 0 {
		t.Fatalf("owner isolation failed: %+v", other.Stores)
	}
	empty, err := svc.OperationsSummary(ctx, "00000000-0000-4000-8000-000000000099")
	if err != nil {
		t.Fatal(err)
	}
	if len(empty.Stores) != 0 || !empty.CacheOnly {
		t.Fatalf("empty state failed: %+v", empty)
	}
	if other.Stores[0].CachedUnanswered != nil || other.Stores[0].OpenClaims != nil {
		t.Fatal("no observations were displayed as zero")
	}
	// Keep the work-list fixture outside the fixed Beijing sales window.
	// A printed label without an official dispatch SLA remains activity only.
	if _, err := db.Exec(ctx, `INSERT INTO app.meli_orders
		(store_id,site_id,logistic_type,seller_id,order_id,status,currency_id,total_amount,date_created,last_updated,updated_at,shipment_id,shipment_snapshot)
		VALUES($1,'MLB','remote','111','9900000001','paid','USD',10,$2,now(),now(),'shipment-9900000001',
			jsonb_build_object('shipment_id','shipment-9900000001','status','ready_to_ship','substatus','printed'))`, storeA, salesTime.Add(-48*time.Hour)); err != nil {
		t.Fatal(err)
	}
	overview, err := svc.OperationsOverview(ctx, ownerA, storeA, "MLB")
	if err != nil {
		t.Fatal(err)
	}
	if overview.Messages.ScopeCount != 1 || overview.Messages.Questions.Pending == nil || *overview.Messages.Questions.Pending != 1 ||
		overview.Messages.Messages.Pending == nil || *overview.Messages.Messages.Pending != 0 ||
		overview.Messages.Claims.Pending != nil || overview.Messages.Claims.Uncertain != 1 {
		t.Fatalf("scoped customer metrics: %+v", overview.Messages)
	}
	printedLabelInActivity, printedLabelInTodos := false, false
	for _, row := range overview.Activity {
		if row.Kind == "order" && row.ResourceID == "9900000001" && row.Status == "label_printed" {
			printedLabelInActivity = true
		}
	}
	for _, row := range overview.Todos {
		if row.Kind == "order" && row.ResourceID == "9900000001" && row.Status == "label_printed" {
			printedLabelInTodos = true
		}
	}
	if !printedLabelInActivity || printedLabelInTodos {
		t.Fatalf("printed label must remain visible in activity but not todos: activity=%v todos=%v", printedLabelInActivity, printedLabelInTodos)
	}

	// The shared claim deadline predicate includes a verified detail-only seller date,
	// but must not surface a due date for a closed claim even if its legacy due_at is set.
	if _, err := db.Exec(ctx, `UPDATE app.meli_claim_notifications SET
		action_responsible=CASE WHEN claim_id='1' THEN 'seller' ELSE '' END,
		detail_due_at=CASE WHEN claim_id='1' THEN now()+interval '1 day' END,
		claim_evidence=CASE WHEN claim_id='1' THEN 'verified' ELSE 'unknown' END,
		claim_evidence_checked_at=CASE WHEN claim_id='1' THEN checked_at END,
		due_at=CASE WHEN claim_id='2' THEN now()+interval '1 day' END
		WHERE store_id=$1`, storeA); err != nil {
		t.Fatal(err)
	}
	claimPage, err := svc.ListAfterSales(ctx, ownerA, storeA, "MLB", "claim", "", 50, "")
	if err != nil || len(claimPage.Items) != 2 ||
		claimPage.Items[0].ResourceID != "2" || claimPage.Items[0].DueAt != nil || claimPage.Items[0].DueKind != "" ||
		claimPage.Items[1].ResourceID != "1" || !claimPage.Items[1].EvidenceCurrent ||
		claimPage.Items[1].ClaimEvidence != "verified" || claimPage.Items[1].DueAt == nil || claimPage.Items[1].DueKind != "detail" {
		t.Fatalf("detail-only deadline or closed-claim exclusion: %+v %v", claimPage, err)
	}
	if _, err := db.Exec(ctx, `UPDATE app.meli_claim_notifications SET
		due_at=now()+interval '1 day',detail_due_at=NULL,claim_evidence='incomplete',
		claim_evidence_checked_at=checked_at,action_responsible='seller'
		WHERE store_id=$1 AND claim_id='1'`, storeA); err != nil {
		t.Fatal(err)
	}
	resourceDeadlinePage, err := svc.ListAfterSales(ctx, ownerA, storeA, "MLB", "claim", "", 50, "")
	if err != nil || len(resourceDeadlinePage.Items) != 2 ||
		resourceDeadlinePage.Items[1].ResourceID != "1" || resourceDeadlinePage.Items[1].DueAt == nil ||
		resourceDeadlinePage.Items[1].DueKind != "resource" || resourceDeadlinePage.Items[1].ClaimEvidence != "incomplete" {
		t.Fatalf("resource deadline was not preserved with incomplete detail evidence: %+v %v", resourceDeadlinePage, err)
	}
	if _, err := db.Exec(ctx, `UPDATE app.meli_claim_notifications SET action_responsible='',
		detail_due_at=NULL,claim_evidence='unknown',claim_evidence_checked_at=NULL,due_at=NULL
		WHERE store_id=$1`, storeA); err != nil {
		t.Fatal(err)
	}
	// An opened claim alone is not evidence of new pending action.
	if _, err := db.Exec(ctx, `UPDATE app.meli_claim_notifications SET due_at=now()+interval '1 day'
		WHERE store_id=$1 AND claim_id='1'`, storeA); err != nil {
		t.Fatal(err)
	}
	claimMetrics, err := svc.operationsMessages(ctx, ownerA, storeA, "MLB", got)
	if err != nil || claimMetrics.Claims.Pending == nil || *claimMetrics.Claims.Pending != 1 {
		t.Fatalf("mandatory claim deadline count: %+v %v", claimMetrics, err)
	}
	// Detail-only seller responsibility remains a todo without a fabricated deadline.
	if _, err := db.Exec(ctx, `UPDATE app.meli_claim_notifications SET due_at=NULL,
		action_responsible='seller',claim_evidence='incomplete',claim_evidence_checked_at=checked_at
		WHERE store_id=$1 AND claim_id='1'`, storeA); err != nil {
		t.Fatal(err)
	}
	pending, err := svc.OperationsOverview(ctx, ownerA, storeA, "MLB")
	if err != nil || pending.Messages.Claims.Pending == nil || *pending.Messages.Claims.Pending != 1 ||
		pending.Messages.Claims.Uncertain != 1 || len(pending.Todos) != 3 {
		t.Fatalf("seller responsibility without deadline: %+v %v", pending, err)
	}
	for _, row := range pending.Todos {
		if row.Kind == "claim" && (!row.Pending || row.DueAt != nil || row.ClaimEvidence != "incomplete") {
			t.Fatalf("claim todo evidence: %+v", row)
		}
	}
	if _, err := db.Exec(ctx, `UPDATE app.meli_claim_notifications SET action_responsible='buyer',
		claim_evidence='verified' WHERE store_id=$1 AND claim_id='1'`, storeA); err != nil {
		t.Fatal(err)
	}
	waiting, err := svc.OperationsOverview(ctx, ownerA, storeA, "MLB")
	if err != nil || waiting.Messages.Claims.Pending == nil || *waiting.Messages.Claims.Pending != 0 || len(waiting.Todos) != 2 {
		t.Fatalf("buyer responsibility must not be a seller todo: %+v %v", waiting, err)
	}
	// A legacy writer changes checked_at without the new evidence marker.
	if _, err := db.Exec(ctx, `UPDATE app.meli_claim_notifications SET checked_at=checked_at+interval '1 second'
		WHERE store_id=$1 AND claim_id='1'`, storeA); err != nil {
		t.Fatal(err)
	}
	legacy, err := svc.operationsMessages(ctx, ownerA, storeA, "MLB", got)
	if err != nil || legacy.Claims.Pending != nil || legacy.Claims.Uncertain != 1 {
		t.Fatalf("legacy writer must not reuse stale detail: %+v %v", legacy, err)
	}
	emptySite, err := svc.operationsMessages(ctx, ownerA, storeA, "MLM", got)
	if err != nil || emptySite.ScopeCount != 0 || emptySite.Questions.Pending != nil {
		t.Fatalf("unavailable site: %+v %v", emptySite, err)
	}
	// A second authorized site with no observations must not turn a partial
	// zero into a complete all-clear. A known positive remains a lower bound.
	if _, err := db.Exec(ctx, `UPDATE app.meli_store_connections
		SET marketplaces=marketplaces||'[{"user_id":"112","site_id":"MLM","logistic_type":"remote"}]'::jsonb
		WHERE id=$1`, storeA); err != nil {
		t.Fatal(err)
	}
	partial, err := svc.OperationsOverview(ctx, ownerA, storeA, "")
	if err != nil || partial.Messages.ScopeCount != 2 ||
		partial.Messages.Messages.ObservedScopes != 1 || partial.Messages.Messages.Pending != nil ||
		partial.Messages.Questions.ObservedScopes != 1 || partial.Messages.Questions.Pending == nil ||
		*partial.Messages.Questions.Pending != 1 {
		t.Fatalf("partial customer metrics: %+v %v", partial.Messages, err)
	}
	if _, err := db.Exec(ctx, `UPDATE app.meli_store_connections SET marketplaces=$2::jsonb WHERE id=$1`, storeA, mapping); err != nil {
		t.Fatal(err)
	}
	// Deliberately different raw total: the official USD merchandise line wins.
	if _, err := db.Exec(ctx, `UPDATE app.meli_orders SET order_items='[{"item_id":"MLB1","quantity":2,"unit_price":"3.25","currency_id":"USD"}]'::jsonb WHERE store_id=$1 AND order_id='901'`, storeA); err != nil {
		t.Fatal(err)
	}
	// The public overview still wires sales to its own current read date.
	day, _, _ := salesDay(overview.CheckedAt)
	if overview.Sales.Day != day || !overview.Sales.ScopeAvailable {
		t.Fatalf("overview sales scope or day: %+v", overview.Sales)
	}
	// Test the same production sales query at a fixed instant without adding
	// a production clock override or relying on a test not crossing midnight.
	fixedSummary := got
	fixedSummary.CheckedAt = salesTime
	sales, err := svc.operationsSales(ctx, ownerA, storeA, "MLB", fixedSummary)
	if err != nil || sales.AmountUSD == nil || *sales.AmountUSD != "6.50" || sales.PaidOrders != 1 ||
		sales.IncludedOrders != 1 || sales.ReviewOrders != 0 || sales.CancelledOrders != 1 {
		t.Fatalf("daily cached merchandise sales: %+v %v", sales, err)
	}
	// Synthetic confirmed net: production never substitutes the fee subtotal.
	if _, err := db.Exec(ctx, `UPDATE app.meli_orders SET billing_snapshot=jsonb_build_object(
		'shipment_id','','preview',jsonb_build_object('order_id','901','available',true,'checked_at',now()))
		WHERE store_id=$1 AND order_id='901'`, storeA); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(ctx, `INSERT INTO app.meli_order_purchases
		(store_id,site_id,logistic_type,seller_id,order_id,purchase_order_id,cost_cny)
		VALUES($1,'MLB','remote','111','901','12345678',30)`, storeA); err != nil {
		t.Fatal(err)
	}
	rateWrite, err := db.Exec(ctx, `INSERT INTO app.daily_usd_cny_rates
		(accounting_day,observation_day,raw_rate,locked_rate,source)
		VALUES('2026-11-27','2026-11-26',6.68,6.6,'frankfurter_v2_ecb') ON CONFLICT DO NOTHING`)
	if err != nil {
		t.Fatal(err)
	}
	if rateWrite.RowsAffected() == 1 {
		defer db.Exec(ctx, `DELETE FROM app.daily_usd_cny_rates WHERE accounting_day='2026-11-27'`)
	}
	ps := OrderScope{Site: "MLB", Logistic: "remote"}
	initial, err := svc.GetExpectedOrderProfit(ctx, ownerA, storeA, ps, "901")
	if err != nil || initial.Profit != nil || !initial.CanConfirm || initial.FX == nil {
		t.Fatalf("initial expected profit: %+v %v", initial, err)
	}
	confirmed, err := svc.ConfirmExpectedOrderProfit(ctx, ownerA, storeA, ps, "901", initial.Revision, "7.90", "2", false)
	if err != nil || confirmed.Profit == nil || confirmed.Profit.Kind != "expected" {
		t.Fatalf("confirmed expected profit: %+v %v", confirmed, err)
	}
	rollup, err := svc.operationsSales(ctx, ownerA, storeA, "MLB", fixedSummary)
	if err != nil || rollup.ProfitOrders != 1 || rollup.ExpectedProfitCNY == nil || *rollup.ExpectedProfitCNY != confirmed.Profit.ProfitCNY {
		t.Fatalf("profit rollup: %+v %v", rollup, err)
	}
	if _, err := svc.GetExpectedOrderProfit(ctx, ownerB, storeA, ps, "901"); err == nil {
		t.Fatal("foreign owner read profit")
	}
	if _, err := svc.ConfirmExpectedOrderProfit(ctx, ownerB, storeA, ps, "901", confirmed.Revision, "9", "0", false); err == nil {
		t.Fatal("foreign owner wrote confirmation")
	}
	if _, err := svc.ConfirmExpectedOrderProfit(ctx, ownerA, storeA, ps, "901", initial.Revision, "9", "0", false); err == nil {
		t.Fatal("stale confirmation revision accepted")
	}
	if _, err := db.Exec(ctx, `UPDATE app.meli_orders SET billing_snapshot=jsonb_set(billing_snapshot,'{preview,charges}','[{"type":"CHARGE","amount":"1"}]') WHERE store_id=$1 AND order_id='901'`, storeA); err != nil {
		t.Fatal(err)
	}
	stale, err := svc.GetExpectedOrderProfit(ctx, ownerA, storeA, ps, "901")
	if err != nil || stale.Profit != nil || stale.Reason != "confirmation_stale" {
		t.Fatalf("changed evidence reused confirmation: %+v %v", stale, err)
	}
	if _, err := svc.ConfirmExpectedOrderProfit(ctx, ownerA, storeA, ps, "901", confirmed.Revision, "9", "0", false); err == nil {
		t.Fatal("changed billing evidence accepted old revision")
	}
	if len(overview.Activity) != 10 || len(overview.Todos) != 2 {
		t.Fatalf("filtered activity/todos: %+v", overview)
	}
	for _, row := range overview.Todos {
		if row.StoreID != storeA || row.Site != "MLB" {
			t.Fatalf("out-of-scope todo: %+v", row)
		}
	}
	// A cached reply closes the conversation; a new incoming message reopens it.
	// A delayed older incoming observation cannot change the latest message time.
	if _, err := db.Exec(ctx, `INSERT INTO app.meli_customer_notifications
		(store_id,owner_user_id,parent_seller_id,seller_id,site_id,topic,resource_id,related_id,status,direction,created_at,checked_at)
		VALUES($1,$2,'900','111','MLB','marketplace_messages','cccccccccccccccc','700','available','incoming',now()-interval '3 days',now())`, storeA, ownerA); err != nil {
		t.Fatal(err)
	}
	processed, err := svc.OperationsOverview(ctx, ownerA, storeA, "MLB")
	if err != nil || len(processed.Todos) != 2 || processed.Stores[0].PendingMessages == nil || *processed.Stores[0].PendingMessages != 0 {
		t.Fatalf("late old message reopened replied conversation: %+v %v", processed, err)
	}
	if _, err := db.Exec(ctx, `INSERT INTO app.meli_customer_notifications
		(store_id,owner_user_id,parent_seller_id,seller_id,site_id,topic,resource_id,related_id,status,direction,created_at,checked_at)
		VALUES($1,$2,'900','111','MLB','marketplace_messages','dddddddddddddddd','700','available','incoming',now(),now()),
		($1,$2,'900','111','MLB','marketplace_messages','eeeeeeeeeeeeeeee','700','available','incoming',now(),now())`, storeA, ownerA); err != nil {
		t.Fatal(err)
	}
	reopened, err := svc.OperationsOverview(ctx, ownerA, storeA, "MLB")
	if err != nil || len(reopened.Todos) != 3 || reopened.Stores[0].PendingMessages == nil || *reopened.Stores[0].PendingMessages != 1 {
		t.Fatalf("new messages did not reopen exactly one conversation: %+v %v", reopened, err)
	}
	if reopened.Messages.Messages.Pending == nil || *reopened.Messages.Messages.Pending != 1 {
		t.Fatalf("new incoming messages must count once per conversation: %+v", reopened.Messages)
	}
	for _, row := range reopened.Todos {
		if row.Kind == "message" && (row.ResourceID != "700" || row.Status != "pending_reply") {
			t.Fatalf("incorrect conversation todo: %+v", row)
		}
	}
	// The card counts are independent of the bounded activity and todo lists.
	if _, err := db.Exec(ctx, `INSERT INTO app.meli_customer_notifications
		(store_id,owner_user_id,parent_seller_id,seller_id,site_id,topic,resource_id,related_id,status,direction,created_at,checked_at)
		SELECT $1::uuid,$2::uuid,'900','111','MLB','marketplace_questions',i::text,'CBT1','UNANSWERED','',now(),now()
		FROM generate_series(1001,1031) i
		UNION ALL
		SELECT $1::uuid,$2::uuid,'900','111','MLB','marketplace_messages',lpad(i::text,16,'0'),i::text,'available','incoming',now(),now()
		FROM generate_series(1001,1031) i`, storeA, ownerA); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(ctx, `INSERT INTO app.meli_claim_notifications
		(store_id,owner_user_id,parent_seller_id,seller_id,site_id,claim_id,resource_type,related_id,status,stage,claim_type,reason_code,due_at,last_updated,checked_at)
		SELECT $1::uuid,$2::uuid,'900','111','MLB',i::text,'order',i::text,'opened','claim','mediations','PNR1',
			now()+interval '1 day',now(),now() FROM generate_series(1001,1031) i`, storeA, ownerA); err != nil {
		t.Fatal(err)
	}
	bounded, err := svc.OperationsOverview(ctx, ownerA, storeA, "MLB")
	if err != nil || len(bounded.Activity) != 30 || len(bounded.Todos) != 30 ||
		bounded.Messages.Questions.Pending == nil || *bounded.Messages.Questions.Pending != 32 ||
		bounded.Messages.Messages.Pending == nil || *bounded.Messages.Messages.Pending != 32 ||
		bounded.Messages.Claims.Pending == nil || *bounded.Messages.Claims.Pending != 31 {
		t.Fatalf("message counts must not inherit list limits: %+v %v", bounded, err)
	}
	foreign, err := svc.OperationsOverview(ctx, ownerB, storeA, "")
	if err != nil || len(foreign.Activity) != 0 || len(foreign.Todos) != 0 || foreign.Sales.ScopeAvailable || foreign.Sales.AmountUSD != nil {
		t.Fatalf("foreign operations rows: %+v %v", foreign, err)
	}
	if foreign.Messages.ScopeCount != 0 || foreign.Messages.Questions.Pending != nil || foreign.Messages.Messages.Pending != nil || foreign.Messages.Claims.Pending != nil {
		t.Fatalf("foreign customer metrics leaked: %+v", foreign.Messages)
	}
	// FIN-02A retains a manual Seller Center expected-net fallback when the
	// Billing snapshot is unavailable, limited to the former single-order
	// MLB/MLM remote USD scope.
	if _, err := db.Exec(ctx, `INSERT INTO app.meli_orders
		(store_id,site_id,logistic_type,seller_id,order_id,pack_id,shipment_id,status,currency_id,total_amount,
		 date_created,last_updated,packing_cost_cny)
		VALUES
		($1,'MLB','remote','111','903','pack-903','shipment-903','paid','USD',10,$2,now(),2),
		($1,'MLB','remote','111','904','pack-904','shipment-904','paid','BRL',10,$2,now(),2)`, storeA, salesTime); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(ctx, `INSERT INTO app.meli_order_purchases
		(store_id,site_id,logistic_type,seller_id,order_id,purchase_order_id,cost_cny)
		VALUES($1,'MLB','remote','111','903','12345679',10)`, storeA); err != nil {
		t.Fatal(err)
	}
	fallback, err := svc.GetExpectedOrderProfit(ctx, ownerA, storeA, ps, "903")
	if err != nil || !fallback.CanConfirm || fallback.NetUSD != nil || fallback.Profit != nil {
		t.Fatalf("manual fallback eligibility: %+v %v", fallback, err)
	}
	fallback, err = svc.ConfirmExpectedOrderProfit(ctx, ownerA, storeA, ps, "903", fallback.Revision, "8.00", "2", false)
	if err != nil || fallback.NetUSD == nil || *fallback.NetUSD != "8.00" ||
		fallback.NetSource != ExpectedNetSellerCenter || fallback.Profit == nil ||
		fallback.Profit.ProfitCNY != "40.80" {
		t.Fatalf("manual net fallback without Billing snapshot: %+v %v", fallback, err)
	}
	nonUSD, err := svc.GetExpectedOrderProfit(ctx, ownerA, storeA, ps, "904")
	if err != nil || nonUSD.CanConfirm || !nonUSD.CanSetPackingCost {
		t.Fatalf("manual net fallback must remain USD-only: %+v %v", nonUSD, err)
	}

	if _, err := db.Exec(ctx, `UPDATE app.meli_store_connections SET status='disconnected' WHERE id=$1`, storeA); err != nil {
		t.Fatal(err)
	}
	revoked, err := svc.OperationsSummary(ctx, ownerA)
	if err != nil {
		t.Fatal(err)
	}
	s = revoked.Stores[0]
	if s.Connected || s.PaidOrders != 0 || s.CachedUnanswered != nil || s.PendingMessages != nil ||
		s.OpenClaims != nil || s.PausedItems != nil || s.PendingJobs != 0 || s.DeadJobs != 0 {
		t.Fatalf("revoked authorization leaked cached metrics: %+v", s)
	}
}

func TestOperationsOverviewPrintedLabelDeadlineAndOrderTodoStatesPostgres(t *testing.T) {
	dsn := os.Getenv("TEST_DATABASE_URL")
	if dsn == "" {
		t.Skip("PostgreSQL integration requires TEST_DATABASE_URL")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	db, err := pgxpool.New(ctx, dsn)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	if err := migrations.Apply(ctx, db); err != nil {
		t.Fatal(err)
	}
	var owner, store string
	for _, target := range []*string{&owner, &store} {
		if err := db.QueryRow(ctx, `SELECT gen_random_uuid()::text`).Scan(target); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := db.Exec(ctx, `INSERT INTO app.users(id) VALUES($1)`, owner); err != nil {
		t.Fatal(err)
	}
	defer db.Exec(ctx, `DELETE FROM app.users WHERE id=$1`, owner)
	defer db.Exec(ctx, `DELETE FROM app.meli_store_connections WHERE id=$1`, store)
	mapping := `[{"user_id":"111","site_id":"MLB","logistic_type":"remote"}]`
	if _, err := db.Exec(ctx, `INSERT INTO app.meli_store_connections
		(id,owner_user_id,seller_id,nickname,marketplaces,marketplaces_status,status,
		 access_token_ciphertext,refresh_token_ciphertext,access_token_expires_at)
		VALUES($1,$2,'900','dispatch-test',$3::jsonb,'verified','connected',
		 decode('aa','hex'),decode('aa','hex'),now()+interval '1 hour')`, store, owner, mapping); err != nil {
		t.Fatal(err)
	}
	createdAt := time.Now().UTC().Add(-48 * time.Hour)
	if _, err := db.Exec(ctx, `INSERT INTO app.meli_orders
		(store_id,site_id,logistic_type,seller_id,order_id,status,currency_id,total_amount,
		 date_created,last_updated,updated_at,shipment_id,shipment_snapshot)
		VALUES
		($1,'MLB','remote','111','9900000001','paid','USD',10,$2,now(),now(),'10001',
		 jsonb_build_object('shipment_id','10001','status','ready_to_ship','substatus','printed')),
		($1,'MLB','remote','111','9900000002','paid','USD',10,$2,now(),now(),'10002',
		 jsonb_build_object('shipment_id','10002','status','ready_to_ship','substatus','printed')),
		($1,'MLB','remote','111','9900000003','paid','USD',10,$2,now(),now(),'10003',
		 jsonb_build_object('shipment_id','10003','status','ready_to_ship','substatus','printed')),
		($1,'MLB','remote','111','9900000004','paid','USD',10,$2,now(),now(),'10004',
		 jsonb_build_object('shipment_id','10004','status','handling')),
		($1,'MLB','remote','111','9900000005','paid','USD',10,$2,now(),now(),'10005',
		 jsonb_build_object('shipment_id','10005','status','not_delivered')),
		($1,'MLB','remote','111','9900000006','paid','USD',10,$2,now(),now(),'10006',
		 jsonb_build_object('shipment_id','10006','status','cancelled'))`, store, createdAt); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(ctx, `INSERT INTO app.meli_order_dispatch_sla
		(store_id,site_id,logistic_type,seller_id,order_id,shipment_id,sla_status,expected_date)
		VALUES
		($1,'MLB','remote','111','9900000001','10001','on_time',now()+interval '1 hour'),
		($1,'MLB','remote','111','9900000002','10002','delayed',now()-interval '1 hour')`, store); err != nil {
		t.Fatal(err)
	}

	svc := &Service{db: db, cfg: Config{ClientID: "test-client"}}
	overview, err := svc.OperationsOverview(ctx, owner, store, "MLB")
	if err != nil {
		t.Fatal(err)
	}
	activity := make(map[string]OperationsRow, len(overview.Activity))
	for _, row := range overview.Activity {
		if row.Kind != "order" {
			t.Fatalf("unexpected activity kind: %+v", row)
		}
		activity[row.ResourceID] = row
	}
	if len(activity) != 6 {
		t.Fatalf("expected all six observed orders in activity, got %d: %+v", len(activity), overview.Activity)
	}
	wantStatus := map[string]string{
		"9900000001": "label_printed",
		"9900000002": "label_printed",
		"9900000003": "label_printed",
		"9900000004": "awaiting_dispatch",
		"9900000005": "logistics_exception",
		"9900000006": "shipment_cancelled",
	}
	for id, status := range wantStatus {
		if row, ok := activity[id]; !ok || row.Status != status {
			t.Fatalf("activity status for %s: got %+v, want %s", id, row, status)
		}
	}
	if activity["9900000001"].DueAt == nil || !activity["9900000001"].DueAt.After(time.Now().UTC()) {
		t.Fatalf("future official SLA missing from activity: %+v", activity["9900000001"])
	}
	if activity["9900000002"].DueAt == nil || !activity["9900000002"].DueAt.Before(time.Now().UTC()) {
		t.Fatalf("expired official SLA missing from activity: %+v", activity["9900000002"])
	}
	if activity["9900000003"].DueAt != nil {
		t.Fatalf("unknown SLA must not fabricate a deadline: %+v", activity["9900000003"])
	}

	todos := make(map[string]OperationsRow, len(overview.Todos))
	for _, row := range overview.Todos {
		if row.Kind != "order" {
			t.Fatalf("unexpected todo kind: %+v", row)
		}
		todos[row.ResourceID] = row
	}
	if len(todos) != 4 {
		t.Fatalf("expected overdue printed label and three existing order todo states, got %+v", overview.Todos)
	}
	for _, id := range []string{"9900000002", "9900000004", "9900000005", "9900000006"} {
		if _, ok := todos[id]; !ok {
			t.Fatalf("expected order %s in todos: %+v", id, overview.Todos)
		}
	}
	for _, id := range []string{"9900000001", "9900000003"} {
		if _, ok := todos[id]; ok {
			t.Fatalf("non-overdue or unknown-deadline printed label %s must stay out of todos: %+v", id, overview.Todos)
		}
	}
	if todos["9900000002"].Status != "label_printed" || todos["9900000002"].DueAt == nil ||
		!todos["9900000002"].DueAt.Before(time.Now().UTC()) {
		t.Fatalf("overdue printed label todo must carry its official expired cutoff: %+v", todos["9900000002"])
	}
}
