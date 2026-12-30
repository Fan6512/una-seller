# 0071: listing binding cutover (offline release gate)

This draft does not authorize a migration or an API/worker rollover. Test first on a disposable PostgreSQL 17 restore, using the release candidate binary and the intended database role. Do not point QA at a real store. Keep a paired pre-change database recovery point and application build until the rollback rehearsal passes.

## Before cutover
- Measure only aggregate sizes/counts (including missing seller IDs) for `meli_published_listings`, `meli_listing_syncs`, and `meli_listing_tasks`. Preserve rows without seller evidence; never infer seller from the current binding. Exercise old and new sellers sharing an item, task and sync scope. Measure table rewrite, WAL, disk headroom and lock wait on a volume-matched restore, not a small fixture.
- Stop **all** old API/worker writers; block new traffic. Generated-column backfill and the three key changes require table locks. 0071 is one transaction with a five-second lock-wait limit. Rehearse `api migrate --timeout 5m` (example, choose a measured bounded budget) and then run the same command again. For 0071 the deployment rehearsal and cutover must pass an explicitly approved `--timeout` duration; the CLI default remains 15 seconds for older flows. A skipped discovery item records only the fixed `snapshot_rejected` reason (when the clock/identity policy rejected the write); the status counters expose its subset within skipped, not an extra processed item. A timed-out full replay is not proof the database is unchanged: previous scripts and the copy maintenance gate may already have committed. Inspect actual database state; keep workers disabled pending a successful replay.
- Verify counts and keys before/after, and run the schema preflight as the actual API role. The archive is private, RLS-enabled and has no PUBLIC table privileges; a preflight under the schema owner does not prove the runtime role can insert through RLS. Rehearse a confirmed reassignment in a transaction under that role, inspect exactly one archived OLD row, then roll back. Check that ambiguous or stale updates return no persisted receipt. Do not fix permissions by granting PUBLIC access or disabling RLS.

## Recovery and retention
- Old binaries have old three-/four-column conflict targets and cannot run against 0071. Turning features off is not a schema downgrade. Never delete records, aggregate sellers, or recreate an old unique index to force a rollback. A plain app-only rollback is unsupported.
- Before admitting new writes, rehearse restoring the matched pre-change backup into a new isolated database, check the prior code can serve the restored data, and verify sample counts/identity/retention. After new writes, a pre-change restore would lose them: first stop writers and agree on recovery/forward-fix with an exact replay plan. No blind restore or automated down migration.
- Archive retention is indefinite in this candidate. An archived snapshot is evidence, not an instruction to republish a stale variant. Do not purge protected history or create a public restore endpoint. Explicit retention/disposal and any real release remain owner approvals.

## Isolated regression evidence (2026-12-30)

PostgreSQL 17.6, loopback only. The old CLI at `a2b0760d` created a 0070 database. Seeded 192,000 synthetic item snapshots (192 deliberately missing seller evidence), one sync and one task. Saved a custom-format backup, then ran the candidate CLI at `901e32ef` twice. Full first migration: 3.303 s; replay: 0.278 s on this fixture. Aggregate count, missing-evidence count and an unordered content checksum were identical pre/post. A transaction proved the old UPSERT target fails with SQLSTATE 42P10, and that both sellers can retain the same legacy item key. Restoring the pre-change backup into a separate empty database preserved all three aggregates; the old CLI and old conflict target worked there. Synthetic row sizes, disk, concurrency and credentials are not production evidence; the maintenance/real-role release gates above remain open.

## 0072：刊登批次未登记封口（随本候选离线切换）

- 与 0071 一并在停写的 PG17 代表性恢复库使用已批准的显式 `api migrate --timeout ...` 完整迁移、重放。0072 为新增 owner/batch 主键私有封口表及 admission 插入触发器，不删除、重写旧业务记录。确保 RLS 已启用、PUBLIC 无权限、触发器启用且绑定正确函数。
- 运行角色须具备 `app.cbt_publication_batch_seals` 的 SELECT/INSERT、原队列权限并能读取完整受信范围；服务显式设置 `row_security=off`，使不能读取完整范围的 RLS 角色报错（不是绕过 RLS）。真实部署角色取证尚未完成。确认封存与旧批次 INSERT 竞争只能有一方成功；提交未知保留原回执。历史回执只读查询不取消原任务。
- 封口 UUID 是防止迟到登记的持久凭证，不能定期清理或仅恢复旧应用/旧表。生产恢复、真实刊登与角色授权仍需独立批准。
