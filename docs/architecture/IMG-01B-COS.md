# IMG-01B · Tencent COS private originals

This is the COS implementation note for [IMG-01AB](IMG-01AB-INDEPENDENT-ORIGINALS.md). The owner selected COS for image management. No region, bucket, credentials, public ACL, real service calls, migration, activation or release are approved here.

## Runtime boundary

The existing AssetService owns validated PNG/JPEG bytes, per-owner content keys, immutable metadata, duplicate handling and read authorization. The copy worker and confirmed local edits keep that service. The publication stack (#400–402) supplies reviewed source bytes and digests for collected images and existing asset IDs for managed copies. The original is read and rechecked by the server before the separately confirmed platform upload. A COS URL is never a marketplace picture ID. No browser credentials, additional product fields, notification registry, external fetch route or second publication queue are added.

Tencent's [PUT Object](https://cloud.tencent.com/document/product/436/7749) requires the native signed create-only header for this contract. The existing generic S3 conditional PUT does not supply it. COS uses the official Go SDK v0.7.77 (MIT, backend only) for request and GET URL signatures. The adapter owns bounded HTTP, redirect refusal, versioning and ACL checks, conflict mapping and anonymous access checks. All calls use the caller context. There is no automatic cloud fallback. The original S3 driver rejects Tencent provider endpoints to prevent bypassing the native checks.

## Operator contract (disabled by default)

- Existing server variables use the UNA_SELLER_MEDIA_ prefix. ENABLED remains off until separately approved. DRIVER=cos requires REGION, BUCKET (including APPID), PATH_STYLE unset or 0, and ENDPOINT exactly https://<bucket-appid>.cos.<region>.myqcloud.com without a trailing slash. COS_ACCEPTED_ENDPOINT must match that endpoint. This is an explicit operator acknowledgement only. Supply ACCESS_KEY_ID, SECRET_ACCESS_KEY and optional SESSION_TOKEN through trusted secret configuration. Do not log signed URLs, headers or object paths.
- Before acknowledging any endpoint, independently verify a dedicated private bucket, anonymous denial, no versioning history, effective policy including object grants and no permission for the runtime principal to change versioning, ACLs, policy or delete objects. Enforce the [no-overwrite condition](https://cloud.tencent.com/document/product/436/71307) in policy. Runtime needs reads of bucket versioning and ACL, plus object PUT and GET. No bucket creation or ACL changes. A preflight cannot prevent concurrent administrator changes.
- Each create checks versioning and owner-only bucket ACL before conditional PUT. Only FileAlreadyExists permits conflict readback. The existing service compares exact length and SHA-256 before persistence. Anonymous GET must return AccessDenied before object readback or issuing a private GET signature. This increases request count and requires separate cost approval. A rejected result never authorizes deletion of a possible orphan or overwriting the object.
- Signed reads use the existing authenticated owner endpoint with a 60-second TTL. Validate embedded thumbnails and large previews in WebView2 and WKWebView before enablement. [Default domain restrictions](https://cloud.tencent.com/document/faq/436/102489) can affect browser display. Do not make objects public to resolve a preview failure.
- Namespace changes fail closed for older asset IDs. Do not switch an existing store with unmigrated assets. Rollback disables media access or restores the exact prior profile, preserving objects and metadata. No schema change.

## Private preview on a custom origin

Set the optional server variable `UNA_SELLER_MEDIA_COS_PREVIEW_ORIGIN` to the exact lowercase HTTPS origin (for example `https://img.example.com`) without a path, port or trailing slash. Keep ENDPOINT and COS_ACCEPTED_ENDPOINT set to the official bucket endpoint. Changing the preview origin preserves asset IDs and storage profiles. Clearing the variable explicitly restores the previous official-domain signing behavior.

For the custom origin, add only `name/cos:GetBucketDomain` to the existing bucket-level Allow statement alongside GetBucketACL and GetBucketVersioning. Scope the statement to the exact bucket ARN, without an object suffix. Do not grant domain changes, ACL changes, object deletion or account-wide access. See [GET Bucket domain](https://intl.cloud.tencent.com/zh/document/product/436/35869) and [presigned URLs](https://cloud.tencent.com/document/faq/436/106517).

Verify the CNAME, HTTPS certificate, ownership and private REST binding before use. Each owner-authorized custom preview checks anonymous denial on the official domain, queries the signed bucket domain configuration, then checks anonymous denial on the custom origin. Budget for the two additional GETs per preview. Only an enabled REST rule with an exact hostname match is eligible. No fallback URL is emitted on a failed check. Keep the signed host intact and exclude query strings from logs. Uploads and original readback for publication do not depend on preview availability.

## Isolation evidence

Run TestCOSPrivateOriginals, TestCOSPreviewOrigin, TestCOSRefusesUnsafeBucket and TestAssetServicePostgresVerifiedLifecycle with a disposable PG17 database. The COS transport is in memory, uses synthetic owner IDs and does not resolve a real storage host. Verify concurrent deduplication, wrong bytes, unsafe ACL, versioning, anonymous access, signed GET bounds and profile isolation. The additional local publication exercise overlays this driver on QA commit 092271502 with both platform and COS transports isolated. That QA overlay predates the formal publication integration in [#409](https://github.com/Fan6512/una-seller/pull/409); the QA branch itself was not merged. No claims of real provider compatibility or production acceptance follow from these tests.

## IMG-01B · Product image management

Apply migration 0079 before deploying this code. In the product box, save edits before confirming import. Only the owner’s saved image URLs on the approved Amazon and Mercado Libre hosts are eligible. Import accepts at most 120 distinct URLs and 128 MiB per request. A version conflict or partial failure leaves the product untouched. Verified originals may remain unattached and count towards storage. Manual activation starts with an empty managed wall and preserves the source snapshot. Copied products use their existing wall.

The private store retains original bytes. Reuse requires a matching owner, storage profile and verified digest. Thumbnails are generated locally at 200 and 600 px maximum edge. The service keeps at most 512 pairs and 32 MiB in memory. The desktop session keeps up to 128 previews and 16 MiB in memory, cleared at logout. Opening the full image uses a fresh authorized signed read. No CDN or cloud image processing is required.

Usage reports original bytes recorded in this profile, including unattached uploads. References can share one original. Local byte and hit counters cover this login's thumbnails only. They exclude transport overhead, original reads, provider requests and billing.

Publication depends on the separate V2 stack. Its review must select managed references whenever collected_images_managed is true, even without a copy task. Keep publication disabled until the integration change has landed. Never fall back to the source snapshot.

## Collected import capacity and read-only cost review

At most two distinct owners may have an admitted batch per API process, one batch per owner. Those batches share one download/verify slot **per image**, under the existing two-slot intake ceiling. A waiting batch holds neither bytes nor a database connection. Cancellation leaves no worker running or queue to drain. Additional owners or repeat clicks may receive 429; this is not a persistent multi-process fairness or billing quota. Every explicit retry fetches the current source bytes again. An existing same-owner/profile/digest row is reused only after a private length and hash check; it is not PUT again. Distinct bytes, source GETs and private verification GETs can still cost money.

For a failed batch or attachment revision conflict, use the owner's existing media usage view first. Zero slot references **does not mean deletable**: a grant, a still-open editor or an in-flight attachment may retain the asset. For separately authorized investigation, the following PG17 snapshot reports aggregate metadata only. Use psql variables for one owner and one active storage profile. Seven days is an example observation window, **not** a retention policy. It does not enumerate the bucket, reveal URLs, or classify any object as safe to delete.

```sql
BEGIN TRANSACTION READ ONLY;
SET LOCAL statement_timeout = '3s';
WITH grant_assets AS (
 SELECT entry.value AS asset FROM app.cbt_picture_grants g
 CROSS JOIN LATERAL jsonb_each_text(g.assets) entry
 WHERE g.owner_user_id = :'owner'::uuid
 UNION
 SELECT pending_asset::text FROM app.cbt_picture_grants
 WHERE owner_user_id = :'owner'::uuid AND pending_asset IS NOT NULL
 UNION
 SELECT entry.key FROM app.cbt_picture_grants g
 CROSS JOIN LATERAL jsonb_each(g.receipts) entry
 WHERE g.owner_user_id = :'owner'::uuid
)
SELECT count(*) AS unattached_aged_assets,
       coalesce(sum(a.byte_size), 0) AS unattached_aged_bytes,
       count(ga.asset) AS held_by_grant_or_receipt
FROM app.media_assets a LEFT JOIN grant_assets ga ON ga.asset = a.id::text
WHERE a.owner_user_id = :'owner'::uuid AND a.storage_profile = :'profile'
 AND a.created_at < current_timestamp - interval '7 days'
 AND NOT EXISTS (SELECT FROM app.media_refs r WHERE r.owner_user_id = a.owner_user_id AND r.asset_id = a.id);
ROLLBACK;
```

The report cannot see object-only writes without a committed metadata row, nor certify a quiescent client or another process. Do not subtract the held count to construct a delete list. Migration 0038 explicitly prohibits deleting immutable originals, and the runtime principal must not gain delete privileges. Real COS activation remains on hold until a durable account-level request/byte budget and a separately reviewed recovery/cleanup policy are approved. Do not disable per-request privacy or integrity checks to meet a budget.
