# IMG-01A/B: independent originals (first slice)

Parallel to WB-06 #199 (replacement for frozen #194). Product-copy ends in the account-level library, not publication. Original images must survive source URL disappearance. Products with pending/failed required refs remain unpublishable.

0038 adds private original metadata and product/SKU-slot refs with composite owner FKs and immutable original metadata. Go validates JPEG/PNG bytes (16 MiB, 8192 pixels/edge, 16 million total), exact SHA-256 and owner-scoped object keys. Other formats explicitly unsupported in this slice. No live asset writer or URL fetcher is exposed; database metadata alone is not proof an object exists.

Next: private S3/COS adapters via maintained SDKs, conditional create/no overwrite and independent readback; restricted short-lived signed reads; secure official-source download (scheme/host/IP/redirect validation, deadlines, no credential forwarding), bounded per-image retries, reference fencing and transaction-local ready attachment. Test owner isolation, same-owner dedup, object mismatch, failed download, superseded slots, source disappearance and private COS compatibility. No public buckets or normal image proxy. No full thumbnail/collection subsystem.

0037 remains reserved by frozen #194; do not apply it solely to fill the numbering gap. Reconcile migrations.go with current main, register 0038 once, and recheck concurrent migrations and double Apply in isolated PG17. No production migration, real bucket access, official Picture ID upload, route or automatic listing.


## Conditional private storage contract (2026-12-07)

The common Go boundary `PrivateOriginalObjects` / `StoreVerifiedOriginal` now owns validated immutable bytes, owner-scoped content keys, atomic create-if-absent semantics, and a separate bounded GET with exact byte size and SHA-256 verification even on an existing-object response. Only a successful result can be considered for metadata insertion. Unknown provider errors, failed GET, mismatched bytes and interrupted operations fail closed; conditional conflicts require a bounded retry by the future worker. No database writer or signed-read endpoint is wired yet.

Provider adapter requirements (not yet implemented):

- S3: AWS SDK for Go v2, pinned modules and checksums; `PutObject` with `If-None-Match: *`, explicit classification of 412 PreconditionFailed as existing and 409 ConditionalRequestConflict as retryable. No HEAD-then-PUT or unconditional fallback. Require private bucket and provider policy enforcing conditional writes where available. Reference: https://docs.aws.amazon.com/AmazonS3/latest/userguide/conditional-writes.html.
- Tencent COS: do not assume S3 signature/header parity. Official native PUT documents `x-cos-forbid-overwrite: true` for buckets without versioning; versioning renders this protection ineffective. Verify an isolated COS bucket with a maintained SDK or verified compatible adapter, enforce native no-overwrite and fail closed if bucket configuration or provider capability is not proven. Reference: https://www.tencentcloud.com/document/product/436/7749. Do not permit ACL changes or production bucket access in this PR.
- Credentials and endpoint/bucket/region are trusted server configuration; no user-supplied endpoint, public ACL, permanent URL, or credential in logs. Bind a stable storage-profile identifier to its bucket/endpoint; do not silently remap existing assets. Restrict object permissions to the original prefix and required PUT/GET. Authenticated, owner-checked short-lived signed reads are a subsequent slice.
- Adapter acceptance: real signed requests against disposable S3-compatible storage plus separately authorized COS test bucket; concurrent identical writes and deliberately conflicting bytes; provider error mapping; bounded deadlines/cancellation; no overwrite; private anonymous GET denied; no cross-owner signed read; no credentials in failure output. Provider behavior not verified means NOT_ACCEPTED, not PASS.

WB-06 #199 can proceed with pure product mapping in parallel. It must not mark image refs ready or publishable based solely on source URLs. #194 is frozen per its replacement plan; retain the 0037 reservation and do not apply that historical migration merely to fill the numbering gap. Reconcile current main and verify 0038 registration once before merge.
