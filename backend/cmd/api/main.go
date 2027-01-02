package main

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"log"
	"net/http"
	"os"
	"os/signal"
	"slices"
	"strings"
	"syscall"
	"time"

	"github.com/Fan6512/una-seller/backend/internal/cbtcategory"
	"github.com/Fan6512/una-seller/backend/internal/collections"
	"github.com/Fan6512/una-seller/backend/internal/dbdiagnostic"
	"github.com/Fan6512/una-seller/backend/internal/httpapi"
	"github.com/Fan6512/una-seller/backend/internal/media"
	"github.com/Fan6512/una-seller/backend/internal/meli"
	"github.com/Fan6512/una-seller/backend/internal/notifications"
	"github.com/Fan6512/una-seller/backend/internal/publication"
	"github.com/Fan6512/una-seller/backend/migrations"
	"github.com/jackc/pgx/v5/pgxpool"
)

func main() {
	batchRequested, batchErr := batchCopyRequested(os.Getenv("UNA_SELLER_BATCH_COPY_TASKS_ENABLED"))
	if batchErr != nil {
		log.Printf("batch copy remains disabled: %v", batchErr)
	}
	copyControl, copyControlErr := meli.ParseCopyControlConfig(os.Getenv, isolatedBatchBuild)
	if copyControlErr != nil {
		// Fixed, non-sensitive reason only; never echo configured values.
		log.Printf("copy control disabled: %v", copyControlErr)
	}
	formalBatch := copyControlErr == nil && copyControl.Configured && copyControl.Mode != "off"
	translator := configuredTranslator()
	dictionaryDir := os.Getenv("CBT_CATEGORY_DICTIONARY_DIR")
	if len(os.Args) > 1 && os.Args[1] == "cbt-categories" {
		if err := updateCBTCategories(os.Args[2:], dictionaryDir, translator); err != nil {
			log.Fatal(err)
		}
		return
	}
	// Bind to loopback in both local and cloud mode; public HTTPS is served by Nginx.
	const addr = "127.0.0.1:8787"
	local, err := loadLocalAPIConfig()
	if err != nil {
		log.Fatalf("local API configuration: %v", err)
	}
	dsn := configValue("DATABASE_URL", local.DatabaseURL)
	if len(os.Args) > 1 && os.Args[1] == "copy-session-preflight" {
		if len(os.Args) != 3 {
			log.Fatal("usage: api copy-session-preflight inspect|direct|verified_session")
		}
		if err := runCopySessionPreflight(dsn, os.Args[2]); err != nil {
			log.Fatal(err) // probe reports only stage names, never connection errors or DSN
		}
		return
	}
	if len(os.Args) > 1 && (os.Args[1] == "copy-contract-open" || os.Args[1] == "copy-contract-reopen") {
		if len(os.Args) != 3 {
			log.Fatal("usage: api copy-contract-open|copy-contract-reopen check|apply-after-offline-approval")
		}
		if err := runCopyContract(dsn, os.Args[1], os.Args[2], copyControl, copyControlErr); err != nil {
			log.Fatal(err)
		}
		return
	}
	supabaseURL := configValue("SUPABASE_URL", local.SupabaseURL)
	publishableKey := configValue("SUPABASE_PUBLISHABLE_KEY", local.SupabasePublishableKey)
	if len(os.Args) > 1 && os.Args[1] == "migrate" {
		if dsn == "" {
			log.Fatal("DATABASE_URL required for migrations")
		}
		timeout, err := offlineMigrationTimeout(os.Args[2:])
		if err != nil {
			log.Fatal(err)
		}
		ctx, cancel := context.WithTimeout(context.Background(), timeout)
		defer cancel()
		store, err := collections.Open(ctx, dsn)
		if err != nil {
			log.Fatal(err)
		}
		defer store.DB.Close()
		if err = migrations.Apply(ctx, store.DB); err != nil {
			log.Fatal(err)
		}
		log.Print("source collections migration applied")
		return
	}
	pictureCommand := len(os.Args) == 3 && os.Args[1] == "approve-publication-pictures" && os.Args[2] == "after-offline-review"
	replayCommand := len(os.Args) > 1 && os.Args[1] == "missed-feeds-replay"
	billingProbeCommand := len(os.Args) > 1 && os.Args[1] == "billing-probe"
	billingPackGroupCommand := len(os.Args) > 1 && os.Args[1] == "billing-pack-group-probe"
	if len(os.Args) > 1 && !pictureCommand && !replayCommand && !billingProbeCommand && !billingPackGroupCommand {
		log.Fatal("usage: api [migrate | cbt-categories update [-max-batches N] | cbt-categories review | cbt-categories incremental {plan|build|assemble|publish|rollback} | missed-feeds-replay OWNER_UUID STORE_UUID TOPIC | billing-probe OWNER_UUID STORE_UUID SITE LOGISTIC PACK_ID | billing-pack-group-probe {inventory | OWNER_UUID STORE_UUID SITE LOGISTIC PACK_ID}]")
	}
	if os.Getenv("UNA_SELLER_CLOUD") == "1" && (dsn == "" || supabaseURL == "" || publishableKey == "") {
		log.Fatal("cloud API requires DATABASE_URL, SUPABASE_URL and SUPABASE_PUBLISHABLE_KEY")
	}
	var store *collections.Store
	var verifier httpapi.IdentityVerifier
	if dsn != "" {
		var err error
		verifier, err = httpapi.NewSupabaseVerifier(supabaseURL, publishableKey)
		if err != nil {
			log.Fatal(err)
		}
		ctx, cancel := context.WithTimeout(context.Background(), 8*time.Second)
		defer cancel()
		poolMax := int32(3)
		if !replayCommand && !billingProbeCommand && !billingPackGroupCommand {
			var poolErr error
			poolMax, poolErr = runtimePoolMax(os.Getenv("UNA_SELLER_DB_MAX_CONNS"), formalBatch || batchRequested)
			if poolErr != nil {
				log.Fatal(poolErr)
			}
		}
		store, err = collections.OpenWithMaxConns(ctx, dsn, poolMax)
		if err != nil {
			log.Fatal(err)
		}
		if replayCommand || billingProbeCommand || billingPackGroupCommand {
			defer store.DB.Close()
		}
	}
	var meliService *meli.Service
	// Formal ON/DRAIN own the request decision; OAuth/schema/runtime
	// readiness still gate startup. Invalid formal config never falls back.
	copyTasksRequested := copyTasksRequestedForControl(os.Getenv("UNA_SELLER_COPY_TASKS_ENABLED") == "1", copyControl, copyControlErr)
	id, secret, redirect, key := os.Getenv("MELI_CLIENT_ID"), os.Getenv("MELI_CLIENT_SECRET"), os.Getenv("MELI_REDIRECT_URI"), os.Getenv("MELI_TOKEN_ENCRYPTION_KEY")
	if strings.TrimSpace(id+secret+redirect+key) != "" {
		if store == nil {
			log.Fatal("Mercado Libre OAuth needs configured database and Supabase Auth")
		}
		explicitOpenRequested := os.Getenv("MELI_AFTER_SALES_EXPLICIT_OPEN_ENABLED") == "1"
		explicitOpenReady := false
		if explicitOpenRequested {
			check, stop := context.WithTimeout(context.Background(), 5*time.Second)
			checkErr := store.DB.QueryRow(check, `SELECT relrowsecurity
				AND has_table_privilege(oid,'SELECT') AND has_table_privilege(oid,'INSERT')
				AND has_table_privilege(oid,'UPDATE')
				FROM pg_class WHERE oid=to_regclass('app.meli_after_sales_unread_hints')`).Scan(&explicitOpenReady)
			stop()
			if checkErr != nil || !explicitOpenReady {
				explicitOpenReady = false
				log.Print("after-sales explicit open disabled: unread hint schema or role preflight failed")
			}
		}
		meliService, err = meli.NewService(store.DB, meli.Config{
			ClientID:                          id,
			ClientSecret:                      secret,
			RedirectURI:                       redirect,
			TokenEncryptionKey:                key,
			PublicationWorkerEnabled:          os.Getenv("MELI_PUBLICATION_WORKER_ENABLED") == "1",
			ListingTasksEnabled:               os.Getenv("MELI_LISTING_SYNC_WORKER_ENABLED") == "1",
			PictureUploadsEnabled:             os.Getenv("MELI_PUBLICATION_PICTURE_UPLOADS_ENABLED") == "1",
			ListingActionsEnabled:             os.Getenv("MELI_LISTING_ACTIONS_ENABLED") == "1",
			ListingContinuityEnabled:          os.Getenv("MELI_LISTING_CONTINUITY_ENABLED") == "1",
			CopyTasksEnabled:                  copyTasksRequested,
			BatchCopyTasksEnabled:             batchRequested || formalBatch,
			AfterSalesPackRepliesEnabled:      os.Getenv("MELI_AFTER_SALES_PACK_REPLIES_ENABLED") == "1",
			AfterSalesClaimRepliesEnabled:     os.Getenv("MELI_AFTER_SALES_CLAIM_REPLIES_ENABLED") == "1",
			AfterSalesAnswersEnabled:          os.Getenv("MELI_AFTER_SALES_ANSWERS_ENABLED") == "1",
			AfterSalesClaimMessagesEnabled:    os.Getenv("MELI_AFTER_SALES_CLAIM_MESSAGES_ENABLED") == "1",
			AfterSalesClaimActionsEnabled:     os.Getenv("MELI_AFTER_SALES_CLAIM_ACTIONS_ENABLED") == "1",
			AfterSalesConversationSyncEnabled: os.Getenv("MELI_AFTER_SALES_CONVERSATION_SYNC_ENABLED") == "1" && !explicitOpenRequested,
			AfterSalesExplicitOpenEnabled:     explicitOpenReady,
			PKCE:                              os.Getenv("MELI_PKCE_ENABLED") == "1",
		})
		if err != nil {
			log.Fatalf("invalid Mercado Libre OAuth config: %v", err)
		}
		check, stop := context.WithTimeout(context.Background(), 5*time.Second)
		schemaErr := meliService.CheckProcurementGenerationSchema(check)
		stop()
		if schemaErr != nil {
			log.Fatal("Mercado Libre startup requires completed procurement authorization generation migration")
		}
		if copyControlErr == nil && copyControl.Configured {
			if err := meliService.ConfigureCopyControl(copyControl); err != nil {
				log.Printf("copy control disabled: %v", err)
				meliService.DisableCopyTasks()
				copyTasksRequested = false
			}
		}
	}
	if pictureCommand {
		if store == nil || meliService == nil {
			log.Fatal("picture approval needs configured services")
		}
		defer store.DB.Close()
		assets, err := configuredMediaAssets(store.DB)
		if err != nil || assets == nil {
			log.Fatal("private originals unavailable")
		}
		var a meli.PictureApproval
		input := &io.LimitedReader{R: os.Stdin, N: 64 << 20}
		dec := json.NewDecoder(input)
		dec.DisallowUnknownFields()
		if dec.Decode(&a) != nil || dec.Decode(new(any)) != io.EOF || input.N == 0 {
			log.Fatal("invalid picture review")
		}
		ctx, stop := context.WithTimeout(context.Background(), 2*time.Minute)
		defer stop()
		if err := meliService.RegisterPictureApproval(ctx, a, assets); err != nil {
			if errors.Is(err, publication.ErrPictureTooLarge) {
				log.Fatal("商品图片超过 10 MB；请替换原图后重新审批")
			}
			log.Fatal("cannot confirm picture approval; check the original scope before retrying")
		}
		log.Print("picture approval saved; no platform upload performed")
		return
	}
	copyTasksSchemaReady := false
	if copyTasksRequested && meliService != nil {
		check, stopCheck := context.WithTimeout(context.Background(), 5*time.Second)
		schemaErr := meliService.CheckCopyTaskSchema(check)
		stopCheck()
		if schemaErr != nil {
			reason := dbdiagnostic.Classify(schemaErr)
			if errors.Is(schemaErr, meli.ErrCopyTaskSchemaUnavailable) {
				reason = "schema_contract_missing"
			}
			log.Printf("product copy disabled: phase=schema_preflight category=%s", reason)
		} else {
			copyTasksSchemaReady = true
		}
	} else if copyTasksRequested {
		log.Print("product copy disabled: Mercado Libre OAuth service is unavailable")
	}
	var disableCopyTasks func()
	if meliService != nil {
		disableCopyTasks = meliService.DisableCopyTasks
	}
	copyTasksEnabled := applyCopyTasksStartupGate(copyTasksRequested, meliService != nil, copyTasksSchemaReady, disableCopyTasks)

	if billingPackGroupCommand {
		if store == nil || os.Getenv("UNA_SELLER_BILLING_PACK_GROUP_PROBE_ENABLED") != "1" {
			log.Fatal("pack group diagnostic requires configured database and explicit operator enablement")
		}
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Minute)
		defer cancel()
		var report any
		var err error
		if len(os.Args) == 3 && os.Args[2] == "inventory" {
			// Inventory does not need OAuth configuration or access credentials.
			report, err = meli.InventoryBillingGroups(ctx, store.DB)
		} else if len(os.Args) == 7 && meliService != nil {
			report, err = meliService.ProbeBillingPackGroup(ctx, os.Args[2], os.Args[3], meli.OrderScope{Site: os.Args[4], Logistic: os.Args[5]}, os.Args[6])
		} else {
			log.Fatal("usage: api billing-pack-group-probe {inventory | OWNER_UUID STORE_UUID SITE LOGISTIC PACK_ID}")
		}
		if err != nil {
			reason := "database_or_provider_contract"
			switch {
			case errors.Is(err, meli.ErrSiteNotAuthorized):
				reason = "site_not_authorized"
			case errors.Is(err, meli.ErrReauthorizationRequired), errors.Is(err, meli.ErrRefreshUnknown):
				reason = "authorization_unavailable_no_refresh"
			case errors.Is(err, meli.ErrOrderBillingInvalid):
				reason = "invalid_group_or_billing_evidence"
			case errors.Is(err, meli.ErrOrderNotFound):
				reason = "scoped_order_not_found"
			case errors.Is(err, meli.ErrOrderBusy):
				reason = "billing_pass_busy"
			case errors.Is(err, meli.ErrBillingPackGroupRateLimited):
				reason = "rate_limited_incomplete"
			case errors.Is(err, meli.ErrBillingPackGroupSnapshotUnavailable):
				reason = "snapshot_unavailable"
			case errors.Is(err, meli.ErrBillingPackGroupSharedCoordinationEnabled):
				reason = "shared_coordination_read_only_guard"
			case errors.Is(err, meli.ErrOrderAuthorizationChanged):
				reason = "authorization_or_group_changed"
			}
			if report != nil {
				if encodeErr := json.NewEncoder(os.Stdout).Encode(report); encodeErr != nil {
					log.Fatal("pack group report unavailable")
				}
			}
			log.Fatal("pack group diagnostic blocked: " + reason)
		}
		if err := json.NewEncoder(os.Stdout).Encode(report); err != nil {
			log.Fatal("pack group report unavailable")
		}
		return
	}
	if billingProbeCommand {
		if len(os.Args) != 7 || store == nil || meliService == nil ||
			os.Getenv("UNA_SELLER_BILLING_PROBE_ENABLED") != "1" {
			log.Fatal("billing probe requires explicit operator enablement, configured OAuth and OWNER_UUID STORE_UUID SITE LOGISTIC PACK_ID")
		}
		ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
		defer cancel()
		report, err := meliService.ProbeBillingByPack(ctx, os.Args[2], os.Args[3],
			meli.OrderScope{Site: os.Args[4], Logistic: os.Args[5]}, os.Args[6])
		if err != nil {
			log.Fatal("billing probe failed; review scoped order, authorization, provider and database")
		}
		if err := json.NewEncoder(os.Stdout).Encode(report); err != nil {
			log.Fatal("billing probe report unavailable")
		}
		return
	}
	if replayCommand {
		if len(os.Args) != 5 || store == nil || meliService == nil ||
			os.Getenv("MELI_WEBHOOK_ENABLED") != "1" || os.Getenv("MELI_MISSED_FEEDS_REPLAY_ENABLED") != "1" {
			log.Fatal("missed feed replay requires explicit operator enablement, configured worker and OWNER_UUID STORE_UUID TOPIC")
		}
		topics, err := notifications.ParseEnabledTopics(os.Getenv("MELI_WEBHOOK_TOPICS"))
		if err != nil || !slices.Contains(topics, os.Args[4]) {
			log.Fatal("missed feed replay topic is not enabled")
		}
		ctx, cancel := context.WithTimeout(context.Background(), 25*time.Second)
		defer cancel()
		inbox := notifications.PostgresInbox{DB: store.DB}
		if err := inbox.CheckActivationSchema(ctx); err != nil {
			log.Fatal("notification activation schema preflight failed")
		}
		if err := meliService.EnableSharedOrderCoordination(ctx); err != nil {
			log.Fatal("shared order coordination unavailable")
		}
		result, err := inbox.ReplayMissedFeedPage(ctx, id, os.Args[4], os.Args[3], func(ctx context.Context, topic string, offset int) ([]byte, error) {
			return meliService.FetchMissedFeedPage(ctx, os.Args[2], os.Args[3], topic, offset)
		})
		if err != nil {
			// No provider body, token, resource ID or buyer data in operator logs.
			log.Fatal("missed feed replay failed; reread durable checkpoint before retry, review authorization, contract, capacity and database")
		}
		log.Printf("missed feed replay offset=%d next_offset=%d records=%d cycle_complete=%t", result.Offset, result.NextOffset, result.Records, result.CycleComplete)
		return
	}
	// All normal HTTP startup modes share one lifecycle. Register workers
	// without starting them until all startup checks have passed.
	workerCtx, stopWorker := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stopWorker()
	var workers []func(context.Context)
	if meliService != nil && meliService.PublicationWorkerEnabled() {
		ctx, cancel := context.WithTimeout(workerCtx, 5*time.Second)
		err := meliService.CheckPublicationWorkerSchema(ctx)
		cancel()
		if err != nil {
			log.Fatal("publication worker enabled but required publication and listing schema is unavailable")
		}
		workers = append(workers, meliService.RunPublicationJobs)
	}
	if meliService != nil && meliService.ListingTasksEnabled() {
		ctx, cancel := context.WithTimeout(workerCtx, 5*time.Second)
		err := meliService.CheckListingTaskSchema(ctx)
		cancel()
		if err != nil {
			log.Fatal("background listing sync enabled but required migrations 0028/0029/0035 final schema is not ready")
		}
		workers = append(workers, func(ctx context.Context) { meliService.RunListingWorker(ctx, log.Default()) })
	}
	log.Printf("Una Seller API at http://%s (collections configured: %t; Mercado Libre OAuth configured: %t)", addr, store != nil, meliService != nil)
	dictionary := cbtcategory.NewReader(dictionaryDir)
	status := dictionary.Status()
	log.Printf("CBT category dictionary: state=%s translated=%d version=%s (paths use official English if untranslated)", status.State, status.Translated, status.Version)
	aiCopy, err := httpapi.NewAICopyService(os.Getenv("AI_BASE_URL"), os.Getenv("AI_API_KEY"), os.Getenv("AI_MODEL"))
	if err != nil {
		log.Printf("AI listing copy disabled: %v", err)
	}
	var db *pgxpool.Pool
	if store != nil {
		db = store.DB
	}
	if os.Getenv("AI_ALLOWED_BASE_URLS") != "" {
		log.Print("WARNING: AI_ALLOWED_BASE_URLS is deprecated and ignored; account AI endpoints are restricted by public HTTPS destination validation, not a domain allowlist")
	}
	accounts, err := httpapi.NewAccountServices(db, os.Getenv("UNA_SELLER_SERVICE_CREDENTIALS_KEY"), os.Getenv("UNA_SELLER_SERVICE_CREDENTIALS_KEY_ID"))
	if err != nil {
		log.Fatalf("account credentials config: %v", err)
	}
	if accounts == nil && os.Getenv("UNA_SELLER_CLOUD") == "1" {
		log.Print("WARNING: account AI/translation key management is disabled: UNA_SELLER_SERVICE_CREDENTIALS_KEY is not configured")
	}
	mediaAssets, err := configuredMediaAssets(db)
	if err != nil {
		log.Fatalf("media storage startup rejected: %v", err)
	}
	if accounts != nil && os.Getenv("UNA_SELLER_OPERATING_REMINDERS_ENABLED") == "1" {
		checkCtx, stopCheck := context.WithTimeout(workerCtx, 5*time.Second)
		reminderErr := accounts.ConfigureOperatingReminders(checkCtx)
		stopCheck()
		if reminderErr != nil {
			log.Print("operating reminders disabled: schema preflight failed")
		} else {
			workers = append(workers, accounts.RunOperatingReminders)
		}
	}
	handler := httpapi.HandlerWithMediaAssets(store, verifier, meliService, translator, dictionary, aiCopy, accounts, mediaAssets, workerCtx)
	if os.Getenv("MELI_COMPENSATION_ENABLED") == "1" && os.Getenv("MELI_WEBHOOK_ENABLED") != "1" {
		log.Fatal("compensation requires the enabled notification worker")
	}
	if os.Getenv("MELI_WEBHOOK_ENABLED") == "1" {
		if db == nil || meliService == nil {
			log.Fatal("notifications need configured database and Mercado Libre OAuth")
		}
		ctx, cancel := context.WithTimeout(workerCtx, 5*time.Second)
		err := meliService.EnableSharedOrderCoordination(ctx)
		cancel()
		if err != nil {
			log.Fatal("shared order coordination unavailable: ", err)
		}
		observations := notifications.NewReceiptObservations()
		inbox := notifications.PostgresInbox{DB: db, Observations: observations}
		topics, err := notifications.ParseEnabledTopics(os.Getenv("MELI_WEBHOOK_TOPICS"))
		if err != nil {
			log.Fatal(err)
		}
		all := meliService.NotificationHandlers()
		enabled := make(map[string]notifications.Prepare)
		for _, topic := range topics {
			enabled[topic] = all[topic]
		}
		if os.Getenv("MELI_COMPENSATION_ENABLED") == "1" &&
			(enabled["marketplace_orders"] == nil || enabled["marketplace_shipments"] == nil) {
			log.Fatal("compensation requires order and shipment topics")
		}
		checkCtx, checkCancel := context.WithTimeout(workerCtx, 5*time.Second)
		err = inbox.CheckActivationSchema(checkCtx)
		checkCancel()
		if err != nil {
			log.Fatal("notification activation schema preflight failed")
		}
		worker := notifications.NewWorker(inbox, id, enabled)
		if err := worker.ValidateTopicsActivation(topics); err != nil {
			log.Fatal(err)
		}
		receiver, err := notifications.NewReceiverForTopics(id, os.Getenv("MELI_WEBHOOK_INGRESS_TOKEN"), inbox, topics)
		if err != nil {
			log.Fatal(err)
		}
		mux := http.NewServeMux()
		mux.Handle(notifications.Path, receiver)
		mux.Handle("/", handler)
		handler = mux
		// The receipt reporter is independent of admission and resource work.
		// A separate logger avoids sharing the default logger's mutex.
		workers = append(workers, func(ctx context.Context) { observations.Run(ctx, log.New(log.Writer(), log.Prefix(), log.Flags())) })
		workers = append(workers, func(ctx context.Context) { worker.Run(ctx, log.Default()) })
		if os.Getenv("MELI_COMPENSATION_ENABLED") == "1" {
			checkCtx, checkCancel := context.WithTimeout(workerCtx, 5*time.Second)
			var ready bool
			err := db.QueryRow(checkCtx, `SELECT to_regclass('app.meli_order_discovery') IS NOT NULL
				AND EXISTS (SELECT 1 FROM information_schema.columns WHERE table_schema='app'
					AND table_name='meli_notification_inbox' AND column_name='source')`).Scan(&ready)
			checkCancel()
			if err != nil || !ready {
				log.Fatal("order compensation migrations required")
			}
			workers = append(workers, func(ctx context.Context) {
				inbox.RunCompensation(ctx, id, log.Default(), meliService.SearchDiscoveryOrders)
			})
		}
	}
	// Receipt recovery is independent of notification ingestion and send switches.
	recoveryEnabled := os.Getenv("MELI_AFTER_SALES_RECEIPT_RECOVERY_ENABLED") == "1"
	if (os.Getenv("MELI_AFTER_SALES_ANSWERS_ENABLED") == "1" || os.Getenv("MELI_AFTER_SALES_PACK_REPLIES_ENABLED") == "1" || os.Getenv("MELI_AFTER_SALES_CLAIM_REPLIES_ENABLED") == "1" || os.Getenv("MELI_AFTER_SALES_CLAIM_ACTIONS_ENABLED") == "1") && !recoveryEnabled {
		log.Fatal("after-sales sending requires receipt recovery")
	}
	if recoveryEnabled {
		if db == nil || meliService == nil {
			log.Fatal("receipt recovery requires database and Mercado Libre OAuth")
		}
		checkCtx, checkCancel := context.WithTimeout(workerCtx, 5*time.Second)
		recoveryPhase := "schema_preflight"
		_, err := db.Exec(checkCtx, "SELECT state,attempt,checks,source_hash,content_hash,retry_at,check_reason,manual_checks,last_manual_check_at,last_manual_check_state FROM app.after_sales_replies LIMIT 0")
		if err == nil && os.Getenv("MELI_WEBHOOK_ENABLED") != "1" {
			recoveryPhase = "coordination_preflight"
			err = meliService.EnableSharedOrderCoordination(checkCtx)
		}
		checkCancel()
		if err != nil {
			reason := dbdiagnostic.Classify(err)
			if errors.Is(err, meli.ErrOrderCoordinationSchemaUnavailable) {
				reason = "schema_contract_missing"
			}
			log.Fatalf("receipt recovery unavailable: phase=%s category=%s", recoveryPhase, reason)
		}
		workers = append(workers, func(ctx context.Context) {
			ticker := time.NewTicker(time.Minute)
			defer ticker.Stop()
			for {
				select {
				case <-ctx.Done():
					return
				case <-ticker.C:
					if ctx.Err() != nil {
						return
					}
					if err := meliService.RecoverReply(ctx); err != nil && ctx.Err() == nil && !errors.Is(err, meli.ErrReplyUnknown) {
						log.Printf("after-sales receipt recovery failed: phase=recover category=%s", dbdiagnostic.Classify(err))
					}
				}
			}
		})
	}
	// Independent public reference data; never on the notification ACK path.
	if db != nil && os.Getenv("UNA_SELLER_DAILY_FX_ENABLED") == "1" {
		workers = append(workers, func(ctx context.Context) { meli.RunDailyFX(ctx, db, log.Default()) })
	}
	// Billing reconciliation is independent and disabled unless explicitly enabled.
	if os.Getenv("UNA_SELLER_BILLING_COLLECTOR_ENABLED") == "1" {
		if meliService != nil {
			workers = append(workers, func(ctx context.Context) { meliService.RunBillingCollector(ctx, log.Default()) })
		} else {
			log.Print("billing collector disabled: Mercado Libre OAuth unavailable")
		}
	}
	var imageWorker *media.CopyImageWorker
	if os.Getenv("UNA_SELLER_COPY_IMAGE_WORKER_ENABLED") == "1" {
		switch {
		case !copyTasksEnabled:
			log.Print("copy image worker disabled: product copy service is unavailable")
		case mediaAssets == nil:
			log.Print("copy image worker disabled: media storage is unavailable")
		default:
			candidate, workerErr := media.NewCopyImageWorker(db, mediaAssets)
			if workerErr != nil {
				log.Printf("copy image worker disabled: configuration rejected: %v", workerErr)
				break
			}
			checkCtx, checkCancel := context.WithTimeout(workerCtx, 5*time.Second)
			workerErr = candidate.CheckSchema(checkCtx)
			checkCancel()
			if workerErr != nil {
				reason := dbdiagnostic.Classify(workerErr)
				if errors.Is(workerErr, media.ErrCopyImageSchemaUnavailable) {
					reason = "schema_contract_missing"
				}
				log.Printf("copy image worker disabled: phase=schema_preflight category=%s", reason)
			} else {
				imageWorker = candidate
			}
		}
	}
	if db != nil {
		workers = append(workers, func(ctx context.Context) { runPoolObservation(ctx, db, log.Default()) })
	}
	server := &http.Server{Addr: addr, Handler: httpapi.RecoverHTTP(handler, log.Default()), ReadHeaderTimeout: 5 * time.Second, IdleTimeout: 60 * time.Second}
	// Copy stays opt-in until image processing and product readiness are
	// delivered. A normal startup never creates a copy task.
	if !copyTasksEnabled {
		log.Print("product copy workers not started: copy is disabled or required schema is unavailable")
	} else {
		workers = append(workers, func(ctx context.Context) { meliService.RunCopyWorker(ctx, log.Default()) })
		if imageWorker != nil {
			workers = append(workers, func(ctx context.Context) { imageWorker.Run(ctx, log.Default()) })
		}
	}
	var closeDB func()
	if db != nil {
		closeDB = db.Close
	}
	if err := runHTTPServer(workerCtx, stopWorker, server, server.ListenAndServe, workers, closeDB, shutdownBudget); err != nil {
		// A timed-out drain is not successful. Existing persistence and
		// recovery contracts decide the fate of unfinished operations.
		log.Printf("API shutdown failed: %v", err)
		os.Exit(1)
	}
}

// Longer migrations are an explicit offline operator choice, never a server startup change.
func offlineMigrationTimeout(args []string) (time.Duration, error) {
	const defaultTimeout = 15 * time.Second
	if len(args) == 0 {
		return defaultTimeout, nil
	}
	if len(args) == 2 && args[0] == "--timeout" {
		if d, err := time.ParseDuration(args[1]); err == nil && d >= time.Second && d <= time.Hour {
			return d, nil
		}
	}
	return 0, errors.New("usage: api migrate [--timeout DURATION (1s to 1h)]")
}
