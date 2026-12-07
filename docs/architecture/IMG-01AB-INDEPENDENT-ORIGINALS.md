# IMG-01A/B: independent originals (first slice)

Parallel to WB-06 #194. Product-copy ends in the account-level library, not publication. Original images must survive source URL disappearance. Products with pending/failed required refs remain unpublishable.

0038 adds private original metadata and product/SKU-slot refs with composite owner FKs and immutable original metadata. Go validates JPEG/PNG bytes (16 MiB, 8192 pixels/edge, 16 million total), exact SHA-256 and owner-scoped object keys. Other formats explicitly unsupported in this slice. No asset writer or URL fetcher is exposed; database metadata alone is not proof an object exists.

Next: private COS/S3 adapter via maintained AWS SDK, conditional create/no overwrite and independent readback; restricted short-lived signed reads; secure official-source download (scheme/host/IP/redirect validation, deadlines, no credential forwarding), bounded per-image retries, reference fencing and transaction-local ready attachment. Test owner isolation, same-owner dedup, object mismatch, failed download, superseded slots, source disappearance and private COS compatibility. No public buckets or normal image proxy. No full thumbnail/collection subsystem.

0037 reserved by #194; both PRs register migrations.go. Integrate 0037 then 0038, each embed/Apply once, recheck concurrent migrations and double Apply in isolated PG17. No production migration, real bucket access, official Picture ID upload, route or automatic listing.
