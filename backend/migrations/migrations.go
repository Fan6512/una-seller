package migrations

import (
	"context"
	_ "embed"
	"fmt"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/Fan6512/una-seller/backend/internal/copycontrol"
)

//go:embed 0001_source_collections.sql
var initialSQL string

//go:embed 0002_meli_store_connections.sql
var meliOauthSQL string

//go:embed 0003_published_listings.sql
var publishedListingsSQL string

//go:embed 0004_meli_orders.sql
var ordersSQL string

//go:embed 0005_meli_order_purchases.sql
var orderPurchasesSQL string

//go:embed 0006_order_dispatch_sla.sql
var orderDispatchSLASQL string

//go:embed 0007_collection_working_drafts.sql
var collectionWorkingDraftSQL string

//go:embed 0008_own_products.sql
var ownProductsSQL string

//go:embed 0009_listing_editor_fields.sql
var listingEditorFieldsSQL string

//go:embed 0010_order_shipment_snapshot.sql
var orderShipmentSnapshotSQL string

//go:embed 0011_user_service_credentials.sql
var userServiceCredentialsSQL string

//go:embed 0012_cbt_c0_evidence.sql
var cbtC0EvidenceSQL string

//go:embed 0013_order_billing_snapshot.sql
var orderBillingSnapshotSQL string

//go:embed 0014_meli_notification_inbox.sql
var notificationInboxSQL string

//go:embed 0015_meli_order_read_coordination.sql
var orderReadCoordinationSQL string

//go:embed 0016_meli_customer_notifications.sql
var customerNotificationSQL string

//go:embed 0017_meli_status_notifications.sql
var statusNotificationSQL string

//go:embed 0018_meli_compensation_source.sql
var compensationSourceSQL string

//go:embed 0019_meli_order_discovery.sql
var orderDiscoverySQL string

//go:embed 0020_meli_missed_feed_replay.sql
var missedFeedReplaySQL string

//go:embed 0021_cbt_publication.sql
var cbtPublicationSQL string

//go:embed 0022_cbt_publication_recovery.sql
var cbtPublicationRecoverySQL string

//go:embed 0023_daily_usd_cny_rates.sql
var dailyUSDCNYRatesSQL string

//go:embed 0024_order_expected_profit.sql
var orderExpectedProfitSQL string

//go:embed 0025_order_billing_estimates.sql
var orderBillingEstimatesSQL string

//go:embed 0026_order_profit.sql
var orderProfitSQL string

//go:embed 0027_claim_responsibility.sql
var claimResponsibilitySQL string

//go:embed 0028_meli_listing_tasks.sql
var listingTasksSQL string

//go:embed 0029_meli_listing_sync_runs.sql
var listingSyncRunsSQL string

//go:embed 0030_fin02a_billing_estimate_reset.sql
var billingEstimateResetSQL string

//go:embed 0031_user_product_pricing_settings.sql
var userProductPricingSettingsSQL string

//go:embed 0032_product_groups.sql
var productGroupsSQL string

//go:embed 0033_own_product_created_at_filter.sql
var ownProductCreatedAtFilterSQL string

//go:embed 0034_wb06_import_identities.sql
var wb06ImportIdentitiesSQL string

//go:embed 0035_meli_listing_cursor_lifecycle.sql
var listingCursorLifecycleSQL string

//go:embed 0036_finance_image_evidence.sql
var financeImageEvidenceSQL string

//go:embed 0038_media_assets.sql
var mediaAssetsSQL string

//go:embed 0039_wb06_copy_tasks.sql
var wb06CopyTasksSQL string

//go:embed 0040_copy_image_worker.sql
var copyImageWorkerSQL string

//go:embed 0041_copy_image_editor.sql
var copyImageEditorSQL string

//go:embed 0042_store_display_name.sql
var storeDisplayNameSQL string

//go:embed 0043_wb06_batch_schema.sql
var wb06BatchSchemaSQL string

//go:embed 0044_store_site_visibility.sql
var storeSiteVisibilitySQL string

//go:embed 0045_after_sales_replies.sql
var afterSalesRepliesSQL string

//go:embed 0046_meli_claim_actions.sql
var meliClaimActionsSQL string

//go:embed 0047_store_mode_evidence.sql
var storeModeEvidenceSQL string

//go:embed 0048_wb06e_worker_control_foundation.sql
var wb06eWorkerControlFoundationSQL string

//go:embed 0049_wb06e_batch_continuation.sql
var wb06eBatchContinuationSQL string

//go:embed 0050_after_sales_unread_hints.sql
var afterSalesUnreadHintsSQL string

//go:embed 0051_store_operation_settings.sql
var storeOperationSettingsSQL string

//go:embed 0052_published_listing_drafts.sql
var publishedListingDraftsSQL string

//go:embed 0053_order_listing_backfills.sql
var orderListingBackfillsSQL string

//go:embed 0054_listing_notification_patch.sql
var listingNotificationPatchSQL string

//go:embed 0055_operating_reminders.sql
var operatingRemindersSQL string

//go:embed 0056_operating_reminder_robots.sql
var operatingReminderRobotsSQL string

//go:embed 0057_user_title_preferences.sql
var userTitlePreferencesSQL string

//go:embed 0058_store_information.sql
var storeInformationSQL string

//go:embed 0059_tracking_purchase.sql
var trackingPurchaseSQL string

//go:embed 0060_store_unbind.sql
var storeUnbindSQL string

//go:embed 0061_product_number_archive.sql
var productNumberArchiveSQL string

//go:embed 0062_store_publication_rules.sql
var storePublicationRulesSQL string

//go:embed 0063_size_chart_uploads.sql
var sizeChartUploadsSQL string

//go:embed 0064_publication_sites.sql
var publicationSitesSQL string

//go:embed 0065_publication_skips.sql
var publicationSkipsSQL string

//go:embed 0066_publication_jobs.sql
var publicationJobsSQL string

//go:embed 0067_publication_verification.sql
var publicationVerificationSQL string

//go:embed 0068_publication_category.sql
var publicationCategorySQL string

//go:embed 0069_listing_continuity.sql
var listingContinuitySQL string

//go:embed 0070_listing_actions.sql
var listingActionsSQL string

//go:embed 0071_listing_binding_archive.sql
var listingBindingArchiveSQL string

//go:embed 0072_publication_batch_seals.sql
var publicationBatchSealsSQL string

//go:embed 0073_procurement_generation.sql
var procurementGenerationSQL string

//go:embed 0074_publication_image_review.sql
var imageReviewSQL string

//go:embed 0075_manual_procurement.sql
var manualProcurementSQL string

//go:embed 0078_publication_uploads.sql
var pictureGrantsSQL string

//go:embed 0079_collected_images.sql
var collectedImagesSQL string

//go:embed 0080_managed_image_review.sql
var managedImageReviewSQL string

//go:embed 0081_media_cos_daily_usage.sql
var cosDailyUsageSQL string

//go:embed 0082_collected_source_materials.sql
var collectedSourceMaterialsSQL string

//go:embed 0083_source_variant_identity.sql
var sourceVariantIdentitySQL string

// One database-wide session lock serializes all cooperating migration runners.
const migrationLockKey int64 = 0x554e415f4d494752

// Apply is explicit (the API never migrates automatically). The SQL is idempotent.
func Apply(ctx context.Context, db *pgxpool.Pool) error {
	pooled, err := db.Acquire(ctx)
	if err != nil {
		return err
	}
	// Do not return a session carrying an advisory lock (or uncertain lock
	// acquisition after cancellation) to the pool. Closing this dedicated
	// physical connection releases the lock on success and every failure path.
	conn := pooled.Hijack()
	defer func() {
		closeCtx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		_ = conn.Close(closeCtx)
	}()
	if _, err := conn.Exec(ctx, "SELECT pg_advisory_lock($1::bigint)", migrationLockKey); err != nil {
		return fmt.Errorf("acquire migration lock: %w", err)
	}
	// The migration lock serializes migrators. The separate copy-worker lock
	// excludes cooperating workers before any historical SQL is replayed.
	// Old binaries do not participate: deployment must stop them first.
	workerSession, err := copycontrol.TryWorkerLock(ctx, conn)
	if err != nil {
		return fmt.Errorf("enter copy worker maintenance: %w", err)
	}
	// Commit maintenance before replay, so a failure in any later SQL file
	// leaves the contract closed. A fresh database gets the inert row in 0048.
	// This B1 foundation intentionally does not publish a usable contract.
	var hasControl bool
	if err := conn.QueryRow(ctx, "SELECT to_regclass('app.meli_copy_worker_epoch') IS NOT NULL").Scan(&hasControl); err != nil {
		return fmt.Errorf("inspect copy worker maintenance schema: %w", err)
	}
	if hasControl {
		tag, err := conn.Exec(ctx, `UPDATE app.meli_copy_worker_epoch
 SET maintenance=true,mode='off',healthy_until=NULL WHERE singleton`)
		if err != nil {
			return fmt.Errorf("persist copy worker maintenance: %w", err)
		}
		if tag.RowsAffected() != 1 {
			return fmt.Errorf("persist copy worker maintenance: expected one control row")
		}
	}
	if err := copycontrol.VerifyWorkerLock(ctx, conn, workerSession); err != nil {
		return err
	}
	_, err = conn.PgConn().Exec(ctx, initialSQL).ReadAll()
	if err != nil {
		return fmt.Errorf("apply source-collection schema: %w", err)
	}
	_, err = conn.PgConn().Exec(ctx, meliOauthSQL).ReadAll()
	if err != nil {
		return fmt.Errorf("apply Mercado Libre OAuth schema: %w", err)
	}
	_, err = conn.PgConn().Exec(ctx, publishedListingsSQL).ReadAll()
	if err != nil {
		return fmt.Errorf("apply published listings schema: %w", err)
	}
	_, err = conn.PgConn().Exec(ctx, ordersSQL).ReadAll()
	if err != nil {
		return fmt.Errorf("apply orders schema: %w", err)
	}
	_, err = conn.PgConn().Exec(ctx, orderPurchasesSQL).ReadAll()
	if err != nil {
		return fmt.Errorf("apply order purchases schema: %w", err)
	}
	_, err = conn.PgConn().Exec(ctx, orderDispatchSLASQL).ReadAll()
	if err != nil {
		return fmt.Errorf("apply order dispatch SLA schema: %w", err)
	}
	_, err = conn.PgConn().Exec(ctx, collectionWorkingDraftSQL).ReadAll()
	if err != nil {
		return fmt.Errorf("apply collection working draft schema: %w", err)
	}
	_, err = conn.PgConn().Exec(ctx, ownProductsSQL).ReadAll()
	if err != nil {
		return fmt.Errorf("apply own product-box schema: %w", err)
	}
	_, err = conn.PgConn().Exec(ctx, listingEditorFieldsSQL).ReadAll()
	if err != nil {
		return fmt.Errorf("apply listing editor fields schema: %w", err)
	}
	_, err = conn.PgConn().Exec(ctx, orderShipmentSnapshotSQL).ReadAll()
	if err != nil {
		return fmt.Errorf("apply order shipment snapshot schema: %w", err)
	}
	_, err = conn.PgConn().Exec(ctx, userServiceCredentialsSQL).ReadAll()
	if err != nil {
		return fmt.Errorf("apply user service credentials schema: %w", err)
	}
	_, err = conn.PgConn().Exec(ctx, cbtC0EvidenceSQL).ReadAll()
	if err != nil {
		return fmt.Errorf("apply CBT C0 evidence schema: %w", err)
	}
	_, err = conn.PgConn().Exec(ctx, orderBillingSnapshotSQL).ReadAll()
	if err != nil {
		return fmt.Errorf("apply order billing snapshot schema: %w", err)
	}
	_, err = conn.PgConn().Exec(ctx, notificationInboxSQL).ReadAll()
	if err != nil {
		return fmt.Errorf("apply notification inbox schema: %w", err)
	}
	_, err = conn.PgConn().Exec(ctx, orderReadCoordinationSQL).ReadAll()
	if err != nil {
		return fmt.Errorf("apply order read coordination schema: %w", err)
	}
	_, err = conn.PgConn().Exec(ctx, customerNotificationSQL).ReadAll()
	if err != nil {
		return fmt.Errorf("apply customer notification schema: %w", err)
	}
	_, err = conn.PgConn().Exec(ctx, statusNotificationSQL).ReadAll()
	if err != nil {
		return fmt.Errorf("apply status notification schema: %w", err)
	}
	_, err = conn.PgConn().Exec(ctx, compensationSourceSQL).ReadAll()
	if err != nil {
		return fmt.Errorf("apply compensation source schema: %w", err)
	}
	_, err = conn.PgConn().Exec(ctx, orderDiscoverySQL).ReadAll()
	if err != nil {
		return fmt.Errorf("apply order discovery schema: %w", err)
	}
	_, err = conn.PgConn().Exec(ctx, missedFeedReplaySQL).ReadAll()
	if err != nil {
		return fmt.Errorf("apply missed feed replay schema: %w", err)
	}
	_, err = conn.PgConn().Exec(ctx, cbtPublicationSQL).ReadAll()
	if err != nil {
		return fmt.Errorf("apply CBT publication schema: %w", err)
	}
	_, err = conn.PgConn().Exec(ctx, cbtPublicationRecoverySQL).ReadAll()
	if err != nil {
		return fmt.Errorf("apply CBT publication recovery schema: %w", err)
	}
	_, err = conn.PgConn().Exec(ctx, dailyUSDCNYRatesSQL).ReadAll()
	if err != nil {
		return fmt.Errorf("apply daily USD/CNY reference rates schema: %w", err)
	}
	_, err = conn.PgConn().Exec(ctx, orderExpectedProfitSQL).ReadAll()
	if err != nil {
		return fmt.Errorf("apply order expected profit schema: %w", err)
	}
	_, err = conn.PgConn().Exec(ctx, orderBillingEstimatesSQL).ReadAll()
	if err != nil {
		return fmt.Errorf("apply order billing estimate schema: %w", err)
	}
	_, err = conn.PgConn().Exec(ctx, orderProfitSQL).ReadAll()
	if err != nil {
		return fmt.Errorf("apply order profit schema: %w", err)
	}
	_, err = conn.PgConn().Exec(ctx, claimResponsibilitySQL).ReadAll()
	if err != nil {
		return fmt.Errorf("apply claim responsibility schema: %w", err)
	}
	_, err = conn.PgConn().Exec(ctx, listingTasksSQL).ReadAll()
	if err != nil {
		return fmt.Errorf("apply durable listing task schema: %w", err)
	}
	_, err = conn.PgConn().Exec(ctx, listingSyncRunsSQL).ReadAll()
	if err != nil {
		return fmt.Errorf("apply all-site listing initialization schema: %w", err)
	}
	_, err = conn.PgConn().Exec(ctx, billingEstimateResetSQL).ReadAll()
	if err != nil {
		return fmt.Errorf("reset legacy FIN-02A Billing estimates: %w", err)
	}
	_, err = conn.PgConn().Exec(ctx, userProductPricingSettingsSQL).ReadAll()
	if err != nil {
		return fmt.Errorf("apply user product pricing settings schema: %w", err)
	}
	_, err = conn.PgConn().Exec(ctx, productGroupsSQL).ReadAll()
	if err != nil {
		return fmt.Errorf("apply product groups schema: %w", err)
	}
	_, err = conn.PgConn().Exec(ctx, ownProductCreatedAtFilterSQL).ReadAll()
	if err != nil {
		return fmt.Errorf("apply own product added-time index: %w", err)
	}
	_, err = conn.PgConn().Exec(ctx, wb06ImportIdentitiesSQL).ReadAll()
	if err != nil {
		return fmt.Errorf("apply WB-06 import identities: %w", err)
	}
	_, err = conn.PgConn().Exec(ctx, listingCursorLifecycleSQL).ReadAll()
	if err != nil {
		return fmt.Errorf("apply listing cursor lifecycle schema: %w", err)
	}
	_, err = conn.PgConn().Exec(ctx, financeImageEvidenceSQL).ReadAll()
	if err != nil {
		return fmt.Errorf("migrate finance image-independent evidence: %w", err)
	}
	_, err = conn.PgConn().Exec(ctx, mediaAssetsSQL).ReadAll()
	if err != nil {
		return fmt.Errorf("apply independent media assets: %w", err)
	}
	_, err = conn.PgConn().Exec(ctx, wb06CopyTasksSQL).ReadAll()
	if err != nil {
		return fmt.Errorf("apply WB-06 copy task schema: %w", err)
	}
	_, err = conn.PgConn().Exec(ctx, copyImageWorkerSQL).ReadAll()
	if err != nil {
		return fmt.Errorf("apply copy image worker schema: %w", err)
	}
	_, err = conn.PgConn().Exec(ctx, copyImageEditorSQL).ReadAll()
	if err != nil {
		return fmt.Errorf("apply copy image editor schema: %w", err)
	}
	_, err = conn.PgConn().Exec(ctx, storeDisplayNameSQL).ReadAll()
	if err != nil {
		return fmt.Errorf("apply store display name schema: %w", err)
	}
	_, err = conn.PgConn().Exec(ctx, wb06BatchSchemaSQL).ReadAll()
	if err != nil {
		return fmt.Errorf("apply WB-06D-3.4B batch schema: %w", err)
	}
	_, err = conn.PgConn().Exec(ctx, storeSiteVisibilitySQL).ReadAll()
	if err != nil {
		return fmt.Errorf("apply store site visibility schema: %w", err)
	}
	if _, err = conn.PgConn().Exec(ctx, afterSalesRepliesSQL).ReadAll(); err != nil {
		return fmt.Errorf("apply after-sales reply reservations: %w", err)
	}
	if _, err = conn.PgConn().Exec(ctx, meliClaimActionsSQL).ReadAll(); err != nil {
		return fmt.Errorf("apply Mercado Libre claim action receipts: %w", err)
	}
	if _, err = conn.PgConn().Exec(ctx, storeModeEvidenceSQL).ReadAll(); err != nil {
		return fmt.Errorf("apply independent store mode evidence: %w", err)
	}
	if err := copycontrol.VerifyWorkerLock(ctx, conn, workerSession); err != nil {
		return err
	}
	if _, err = conn.PgConn().Exec(ctx, wb06eWorkerControlFoundationSQL).ReadAll(); err != nil {
		return fmt.Errorf("apply WB-06E worker control foundation: %w", err)
	}
	if _, err = conn.PgConn().Exec(ctx, wb06eBatchContinuationSQL).ReadAll(); err != nil {
		return fmt.Errorf("apply WB-06E continuation schema: %w", err)
	}
	if _, err = conn.PgConn().Exec(ctx, afterSalesUnreadHintsSQL).ReadAll(); err != nil {
		return fmt.Errorf("apply after-sales unread hints: %w", err)
	}
	if _, err = conn.PgConn().Exec(ctx, storeOperationSettingsSQL).ReadAll(); err != nil {
		return fmt.Errorf("apply store operation settings: %w", err)
	}
	if _, err = conn.PgConn().Exec(ctx, publishedListingDraftsSQL).ReadAll(); err != nil {
		return fmt.Errorf("apply published listing drafts: %w", err)
	}
	if _, err = conn.PgConn().Exec(ctx, orderListingBackfillsSQL).ReadAll(); err != nil {
		return fmt.Errorf("apply order listing backfills: %w", err)
	}
	if _, err = conn.PgConn().Exec(ctx, listingNotificationPatchSQL).ReadAll(); err != nil {
		return fmt.Errorf("apply listing notification patch: %w", err)
	}
	if _, err = conn.PgConn().Exec(ctx, operatingRemindersSQL).ReadAll(); err != nil {
		return fmt.Errorf("apply operating reminders: %w", err)
	}
	if _, err = conn.PgConn().Exec(ctx, operatingReminderRobotsSQL).ReadAll(); err != nil {
		return fmt.Errorf("apply operating reminder robots: %w", err)
	}
	if _, err = conn.PgConn().Exec(ctx, userTitlePreferencesSQL).ReadAll(); err != nil {
		return fmt.Errorf("apply user title preferences: %w", err)
	}
	if _, err = conn.PgConn().Exec(ctx, storeInformationSQL).ReadAll(); err != nil {
		return fmt.Errorf("apply store information snapshots: %w", err)
	}
	if _, err = conn.PgConn().Exec(ctx, trackingPurchaseSQL).ReadAll(); err != nil {
		return fmt.Errorf("apply manual tracking purchase: %w", err)
	}
	if _, err = conn.PgConn().Exec(ctx, storeUnbindSQL).ReadAll(); err != nil {
		return fmt.Errorf("apply store unbind: %w", err)
	}
	if _, err = conn.PgConn().Exec(ctx, productNumberArchiveSQL).ReadAll(); err != nil {
		return fmt.Errorf("apply product number and archive: %w", err)
	}
	if _, err = conn.PgConn().Exec(ctx, storePublicationRulesSQL).ReadAll(); err != nil {
		return fmt.Errorf("apply store publication rules: %w", err)
	}
	if _, err = conn.PgConn().Exec(ctx, sizeChartUploadsSQL).ReadAll(); err != nil {
		return fmt.Errorf("apply size chart uploads: %w", err)
	}
	if _, err = conn.PgConn().Exec(ctx, publicationSitesSQL).ReadAll(); err != nil {
		return fmt.Errorf("apply publication sites: %w", err)
	}
	if _, err = conn.PgConn().Exec(ctx, publicationSkipsSQL).ReadAll(); err != nil {
		return fmt.Errorf("apply publication skips: %w", err)
	}
	if _, err = conn.PgConn().Exec(ctx, publicationJobsSQL).ReadAll(); err != nil {
		return fmt.Errorf("apply publication jobs: %w", err)
	}
	if _, err = conn.PgConn().Exec(ctx, publicationVerificationSQL).ReadAll(); err != nil {
		return fmt.Errorf("apply publication verification: %w", err)
	}
	if _, err = conn.PgConn().Exec(ctx, publicationCategorySQL).ReadAll(); err != nil {
		return fmt.Errorf("apply publication category retry: %w", err)
	}
	if _, err = conn.PgConn().Exec(ctx, listingContinuitySQL).ReadAll(); err != nil {
		return fmt.Errorf("apply listing continuity: %w", err)
	}
	if _, err = conn.PgConn().Exec(ctx, listingActionsSQL).ReadAll(); err != nil {
		return fmt.Errorf("apply listing actions: %w", err)
	}
	if _, err = conn.PgConn().Exec(ctx, listingBindingArchiveSQL).ReadAll(); err != nil {
		return fmt.Errorf("apply listing binding archive: %w", err)
	}
	if _, err = conn.PgConn().Exec(ctx, publicationBatchSealsSQL).ReadAll(); err != nil {
		return fmt.Errorf("apply publication batch seals: %w", err)
	}
	if _, err = conn.PgConn().Exec(ctx, procurementGenerationSQL).ReadAll(); err != nil {
		return fmt.Errorf("apply procurement authorization generation: %w", err)
	}
	if _, err = conn.PgConn().Exec(ctx, imageReviewSQL).ReadAll(); err != nil {
		return fmt.Errorf("apply publication image review: %w", err)
	}
	if _, err = conn.PgConn().Exec(ctx, manualProcurementSQL).ReadAll(); err != nil {
		return fmt.Errorf("apply manual procurement: %w", err)
	}
	if _, err = conn.PgConn().Exec(ctx, pictureGrantsSQL).ReadAll(); err != nil {
		return fmt.Errorf("apply picture grants: %w", err)
	}
	if _, err = conn.PgConn().Exec(ctx, collectedImagesSQL).ReadAll(); err != nil {
		return fmt.Errorf("apply collected images: %w", err)
	}
	if _, err = conn.PgConn().Exec(ctx, managedImageReviewSQL).ReadAll(); err != nil {
		return fmt.Errorf("apply managed image review: %w", err)
	}
	if _, err = conn.PgConn().Exec(ctx, cosDailyUsageSQL).ReadAll(); err != nil {
		return fmt.Errorf("apply COS technical budget: %w", err)
	}
	if _, err = conn.PgConn().Exec(ctx, collectedSourceMaterialsSQL).ReadAll(); err != nil {
		return fmt.Errorf("apply collected source materials: %w", err)
	}
	if _, err = conn.PgConn().Exec(ctx, sourceVariantIdentitySQL).ReadAll(); err != nil {
		return fmt.Errorf("apply source variant identity: %w", err)
	}
	return copycontrol.VerifyWorkerLock(ctx, conn, workerSession)
}
