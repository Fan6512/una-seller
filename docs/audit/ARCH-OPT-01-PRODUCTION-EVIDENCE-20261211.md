
# ARCH-OPT-01 · 生产只读取证附录（2026-12-11）

> 状态：只读证据；没有生产 DDL/DML、迁移、重启或配置变更。  
> Supabase 项目：una-seller / project ref rwktwfxzfkzglxwaulcm；region ap-northeast-1；项目状态 ACTIVE_HEALTHY。  
> 数据库：postgres；PostgreSQL 17.11（项目元数据版本 17.11.0.019）。  
> 捕获窗口：2026-12-11 05:11:34–08:25:19 UTC；各查询的实际时间列在结果中。  
> 敏感性：不包含账号 ID、店铺 ID、seller ID、订单明细、完整 DSN、密码、token 或密钥。

## 1. 执行边界与身份

本附录的 SQL 查询均使用显式 BEGIN READ ONLY; ...; COMMIT; 事务。连接身份查询返回 transaction_read_only=on。本次 SQL 会话为 Supabase 项目管理只读连接，数据库角色是 postgres；它不是线上 Go API 的进程会话。此前通过 pg_stat_activity 未能确认 Go API 的 application_name，因此不据此推断运行时数据库角色。

### 1.1 数据库身份 SQL

~~~sql
BEGIN READ ONLY;
SELECT
  current_database() AS database_name,
  current_user AS sql_role,
  version() AS server_version,
  clock_timestamp() AT TIME ZONE 'UTC' AS observed_at_utc,
  current_setting('transaction_read_only') AS transaction_read_only;
COMMIT;
~~~

结果（2026-12-11 05:11:34.953851 UTC）：

| database_name | sql_role | server_version | transaction_read_only |
|---|---|---|---|
| postgres | postgres | PostgreSQL 17.11 x86_64 | on |

Supabase 项目元数据同时返回：project ref 与本附录头部一致、ACTIVE_HEALTHY、region ap-northeast-1、数据库版本 17.11.0.019。


### 1.2 pg_stat_activity 运行时连接归属观察

SQL（仅聚合 application_name / role / state；不读取 SQL 文本、client address 或连接参数）：

~~~sql
BEGIN READ ONLY;
SELECT
  clock_timestamp() AT TIME ZONE 'UTC' AS observed_at_utc,
  COALESCE(NULLIF(btrim(application_name),''),'(empty)') AS application_name,
  COALESCE(usename,'(null)') AS database_role,
  COALESCE(state,'(null)') AS session_state,
  count(*) AS sessions
FROM pg_stat_activity
WHERE datname=current_database()
GROUP BY 2,3,4
ORDER BY 2,3,4;
COMMIT;
~~~

结果（2026-12-11 08:14:43 UTC）：

| application_name | database_role | state | sessions |
|---|---|---|---:|
| (empty) | pgbouncer | idle | 1 |
| (empty) | supabase_admin | idle | 1 |
| mgmt-api | postgres | active | 1 |
| pg_cron scheduler | supabase_admin | (null) | 1 |
| pg_net 0.20.4 | postgres | idle | 1 |
| postgres_exporter | supabase_admin | idle | 1 |
| PostgREST 14.18 | authenticator | idle | 1 |
| Supavisor | postgres | idle | 2 |
| Supavisor | postgres | idle in transaction | 1 |
| Supavisor (auth_query) | pgbouncer | idle | 1 |

该快照没有可明确归属为 UNA Seller Go API 的 application_name；唯一 active 的 mgmt-api / postgres 是本次 Supabase 管理只读查询连接。Supavisor 的 idle session 不能单凭名称归属到 Go API，也不能据此确认 Go API 的运行时登录角色。此观察是单次快照，不证明其他时段没有 API 连接。

## 2. app Schema / RLS / Policy / owner 计数

### 2.1 SQL

~~~sql
BEGIN READ ONLY;
SELECT
  clock_timestamp() AT TIME ZONE 'UTC' AS observed_at_utc,
  count(*) AS app_base_tables,
  count(*) FILTER (WHERE c.relrowsecurity) AS rls_enabled_tables,
  count(*) FILTER (WHERE c.relforcerowsecurity) AS force_rls_tables,
  (SELECT count(*) FROM pg_policies WHERE schemaname='app') AS app_policy_count,
  count(*) FILTER (WHERE pg_get_userbyid(c.relowner)='postgres') AS postgres_owned_tables
FROM pg_class c
JOIN pg_namespace n ON n.oid=c.relnamespace
WHERE n.nspname='app' AND c.relkind='r';
COMMIT;
~~~

### 2.2 结果

捕获时间：2026-12-11 05:13:04.823595 UTC。

| 检查 | 结果 |
|---|---:|
| app base tables | 39 |
| RLS enabled | 39/39 |
| FORCE RLS | 0 |
| app policies | 0 |
| owner = postgres | 39/39 |

### 2.3 anon / authenticated / service_role 权限 SQL

~~~sql
BEGIN READ ONLY;
SELECT
  r.rolname,
  has_schema_privilege(r.rolname,'app','USAGE') AS schema_usage,
  (
    SELECT count(*)
    FROM pg_class c
    JOIN pg_namespace n ON n.oid=c.relnamespace
    WHERE n.nspname='app'
      AND c.relkind='r'
      AND has_table_privilege(r.rolname,c.oid,'SELECT')
  ) AS app_tables_selectable
FROM pg_roles r
WHERE r.rolname IN ('anon','authenticated','service_role')
ORDER BY r.rolname;
COMMIT;
~~~

结果：

| role | app Schema USAGE | app tables SELECT count |
|---|---:|---:|
| anon | false | 0 |
| authenticated | false | 0 |
| service_role | false | 0 |

该结果与 backend/README.md 的私有 app Schema 契约一致；不能将 RLS no-policy 单独解释为对外开放。

## 3. 生产 Schema parity

### 3.1 预期存在但生产缺失的表

SQL：

~~~sql
BEGIN READ ONLY;
WITH expected(table_name,migration) AS (
  VALUES
    ('media_assets','0038'),
    ('media_refs','0038'),
    ('meli_copy_tasks','0039'),
    ('meli_copy_batches','0043'),
    ('meli_copy_batch_groups','0043'),
    ('meli_copy_batch_selections','0043'),
    ('meli_copy_batch_group_evidence','0043')
)
SELECT
  e.migration,
  e.table_name,
  to_regclass('app.'||e.table_name) IS NOT NULL AS present
FROM expected e
ORDER BY e.migration,e.table_name;
COMMIT;
~~~

结果：7/7 均为 present=false。

| migration | table | present |
|---|---|---:|
| 0038 | media_assets | false |
| 0038 | media_refs | false |
| 0039 | meli_copy_tasks | false |
| 0043 | meli_copy_batch_group_evidence | false |
| 0043 | meli_copy_batch_groups | false |
| 0043 | meli_copy_batch_selections | false |
| 0043 | meli_copy_batches | false |

### 3.2 字段 / 已知迁移对象核对

SQL：

~~~sql
BEGIN READ ONLY;
SELECT
  EXISTS (
    SELECT 1 FROM information_schema.columns
    WHERE table_schema='app'
      AND table_name='meli_store_connections'
      AND column_name='display_name'
  ) AS display_name_present,
  EXISTS (
    SELECT 1 FROM information_schema.columns
    WHERE table_schema='app'
      AND table_name='meli_listing_tasks'
      AND column_name='scroll_id_updated_at'
  ) AS scroll_id_updated_at_present,
  EXISTS (
    SELECT 1 FROM information_schema.columns
    WHERE table_schema='app'
      AND table_name='meli_listing_tasks'
      AND column_name='cursor_expiry_restarts'
  ) AS cursor_expiry_restarts_present,
  to_regclass('app.meli_import_identities') IS NOT NULL
    AS meli_import_identities_present;
COMMIT;
~~~

结果：

| object | present |
|---|---:|
| meli_store_connections.display_name | false |
| meli_listing_tasks.scroll_id_updated_at | true |
| meli_listing_tasks.cursor_expiry_restarts | true |
| meli_import_identities | true |

结论：生产当前为 39 张 app 表；main 的迁移定义为 46 张表（42 个 SQL 迁移文件，0037 保留缺号），缺少 7 张表和 0042 的 display_name。本附录未执行迁移。Supabase CLI migration ledger 不作为 Go migrations.Apply 的业务迁移状态依据。


### 3.3 meli_import_identities 精确行数

SQL：

~~~sql
BEGIN READ ONLY;
SELECT
  clock_timestamp() AT TIME ZONE 'UTC' AS observed_at_utc,
  count(*) AS meli_import_identities_rows
FROM app.meli_import_identities;
COMMIT;
~~~

结果（2026-12-11 08:25:19.812639 UTC）：表存在，精确 COUNT(*) = 0。该结果仅描述本次快照；不表示该私有 helper 已被活动复制 API / Worker 调用。

## 4. 可复现的 21 项 owner/store 与 marketplace 检查

### 4.1 原始证据边界

早先报告写有“21 项检查均为 0 mismatch”，但那次临时 SQL 原文没有进入 PR、仓库或已检索到的历史取证文件。为避免把一套新查询冒充成旧查询的原样重放，本节明确记录：**以下是 2026-12-11 根据当前生产 Schema 重建并重新执行的 21 项检查集，不声称与先前未保存的 SQL 逐字节相同。**

检查覆盖：
- 12 项 owner ↔ store；
- 1 项 CBT publication own-product ↔ owner（inputs + attempts）；
- 3 项 source-product ↔ owner；
- 1 项 product-group ↔ owner；
- 1 项 working-draft ↔ owner；
- 3 项订单/刊登/通知的 store + site + logistic/seller marketplace 作用域。

### 4.2 完整 SQL

~~~sql
BEGIN READ ONLY;
WITH owner_store AS (
 SELECT '01 meli_cbt_c0_evidence owner/store' AS check_id,
        count(*)::bigint AS rows_checked,
        count(*) FILTER (
          WHERE s.id IS NULL OR t.owner_user_id IS DISTINCT FROM s.owner_user_id
        )::bigint AS mismatch_count
 FROM app.meli_cbt_c0_evidence t
 LEFT JOIN app.meli_store_connections s ON s.id=t.store_id
 UNION ALL
 SELECT '02 meli_notification_inbox owner/store',count(*)::bigint,
        count(*) FILTER (
          WHERE s.id IS NULL OR t.owner_user_id IS DISTINCT FROM s.owner_user_id
        )::bigint
 FROM app.meli_notification_inbox t
 LEFT JOIN app.meli_store_connections s ON s.id=t.store_id
 UNION ALL
 SELECT '03 meli_notification_jobs owner/store',count(*)::bigint,
        count(*) FILTER (
          WHERE s.id IS NULL OR t.owner_user_id IS DISTINCT FROM s.owner_user_id
        )::bigint
 FROM app.meli_notification_jobs t
 LEFT JOIN app.meli_store_connections s ON s.id=t.store_id
 UNION ALL
 SELECT '04 meli_notification_cooldowns owner/store',count(*)::bigint,
        count(*) FILTER (
          WHERE s.id IS NULL OR t.owner_user_id IS DISTINCT FROM s.owner_user_id
        )::bigint
 FROM app.meli_notification_cooldowns t
 LEFT JOIN app.meli_store_connections s ON s.id=t.store_id
 UNION ALL
 SELECT '05 meli_customer_notifications owner/store',count(*)::bigint,
        count(*) FILTER (
          WHERE s.id IS NULL OR t.owner_user_id IS DISTINCT FROM s.owner_user_id
        )::bigint
 FROM app.meli_customer_notifications t
 LEFT JOIN app.meli_store_connections s ON s.id=t.store_id
 UNION ALL
 SELECT '06 meli_claim_notifications owner/store',count(*)::bigint,
        count(*) FILTER (
          WHERE s.id IS NULL OR t.owner_user_id IS DISTINCT FROM s.owner_user_id
        )::bigint
 FROM app.meli_claim_notifications t
 LEFT JOIN app.meli_store_connections s ON s.id=t.store_id
 UNION ALL
 SELECT '07 meli_item_notifications owner/store',count(*)::bigint,
        count(*) FILTER (
          WHERE s.id IS NULL OR t.owner_user_id IS DISTINCT FROM s.owner_user_id
        )::bigint
 FROM app.meli_item_notifications t
 LEFT JOIN app.meli_store_connections s ON s.id=t.store_id
 UNION ALL
 SELECT '08 meli_order_discovery owner/store',count(*)::bigint,
        count(*) FILTER (
          WHERE s.id IS NULL OR t.owner_user_id IS DISTINCT FROM s.owner_user_id
        )::bigint
 FROM app.meli_order_discovery t
 LEFT JOIN app.meli_store_connections s ON s.id=t.store_id
 UNION ALL
 SELECT '09 cbt_publication_inputs owner/store',count(*)::bigint,
        count(*) FILTER (
          WHERE s.id IS NULL OR t.owner_user_id IS DISTINCT FROM s.owner_user_id
        )::bigint
 FROM app.cbt_publication_inputs t
 LEFT JOIN app.meli_store_connections s ON s.id=t.store_id
 UNION ALL
 SELECT '10 cbt_publication_attempts owner/store',count(*)::bigint,
        count(*) FILTER (
          WHERE s.id IS NULL OR t.owner_user_id IS DISTINCT FROM s.owner_user_id
        )::bigint
 FROM app.cbt_publication_attempts t
 LEFT JOIN app.meli_store_connections s ON s.id=t.store_id
 UNION ALL
 SELECT '11 meli_listing_tasks owner/store',count(*)::bigint,
        count(*) FILTER (
          WHERE s.id IS NULL OR t.owner_user_id IS DISTINCT FROM s.owner_user_id
        )::bigint
 FROM app.meli_listing_tasks t
 LEFT JOIN app.meli_store_connections s ON s.id=t.store_id
 UNION ALL
 SELECT '12 meli_listing_sync_runs owner/store',count(*)::bigint,
        count(*) FILTER (
          WHERE s.id IS NULL OR t.owner_user_id IS DISTINCT FROM s.owner_user_id
        )::bigint
 FROM app.meli_listing_sync_runs t
 LEFT JOIN app.meli_store_connections s ON s.id=t.store_id
),
product_owner AS (
 SELECT
   '13 CBT publication own-product owner (inputs + attempts)' AS check_id,
   (SELECT count(*) FROM app.cbt_publication_inputs)
     +(SELECT count(*) FROM app.cbt_publication_attempts) AS rows_checked,
   (SELECT count(*)
    FROM app.cbt_publication_inputs t
    LEFT JOIN app.own_products p ON p.id=t.own_product_id
    WHERE p.id IS NULL OR p.owner_user_id IS DISTINCT FROM t.owner_user_id)
   +(SELECT count(*)
    FROM app.cbt_publication_attempts t
    LEFT JOIN app.own_products p ON p.id=t.own_product_id
    WHERE p.id IS NULL OR p.owner_user_id IS DISTINCT FROM t.owner_user_id)
     AS mismatch_count
),
source_owner AS (
 SELECT '14 own_products source-product owner' AS check_id,
        count(*)::bigint AS rows_checked,
        count(*) FILTER (
          WHERE sp.id IS NULL OR sp.owner_user_id IS DISTINCT FROM p.owner_user_id
        )::bigint AS mismatch_count
 FROM app.own_products p
 LEFT JOIN app.source_products sp ON sp.id=p.source_product_id
 WHERE p.source_product_id IS NOT NULL
 UNION ALL
 SELECT '15 collection_working_drafts source-product owner',
        count(*)::bigint,
        count(*) FILTER (
          WHERE sp.id IS NULL OR sp.owner_user_id IS DISTINCT FROM d.owner_user_id
        )::bigint
 FROM app.collection_working_drafts d
 LEFT JOIN app.source_products sp ON sp.id=d.source_product_id
 UNION ALL
 SELECT '16 product_group_members source-product owner',
        count(*)::bigint,
        count(*) FILTER (
          WHERE sp.id IS NULL OR sp.owner_user_id IS DISTINCT FROM m.owner_user_id
        )::bigint
 FROM app.product_group_members m
 LEFT JOIN app.source_products sp ON sp.id=m.source_product_id
),
group_owner AS (
 SELECT '17 product_group_members group owner' AS check_id,
        count(*)::bigint AS rows_checked,
        count(*) FILTER (
          WHERE g.id IS NULL OR g.owner_user_id IS DISTINCT FROM m.owner_user_id
        )::bigint AS mismatch_count
 FROM app.product_group_members m
 LEFT JOIN app.product_groups g ON g.id=m.group_id
),
draft_owner AS (
 SELECT '18 product_group_members working-draft owner' AS check_id,
        count(*)::bigint AS rows_checked,
        count(*) FILTER (
          WHERE d.source_product_id IS NULL OR d.owner_user_id IS DISTINCT FROM m.owner_user_id
        )::bigint AS mismatch_count
 FROM app.product_group_members m
 LEFT JOIN app.collection_working_drafts d
   ON d.source_product_id=m.working_draft_source_product_id
 WHERE m.working_draft_source_product_id IS NOT NULL
),
order_scope AS (
 SELECT store_id,site_id,logistic_type,seller_id FROM app.meli_orders
 UNION ALL
 SELECT store_id,site_id,logistic_type,seller_id FROM app.meli_order_syncs
 UNION ALL
 SELECT store_id,site_id,logistic_type,seller_id FROM app.meli_order_skips
 UNION ALL
 SELECT store_id,site_id,logistic_type,seller_id FROM app.meli_order_resets
 UNION ALL
 SELECT store_id,site_id,logistic_type,seller_id FROM app.meli_order_discovery
),
order_scope_result AS (
 SELECT '19 orders/discovery scope: store + site + logistic + seller' AS check_id,
        count(*)::bigint AS rows_checked,
        count(*) FILTER (
          WHERE s.id IS NULL OR NOT EXISTS (
            SELECT 1
            FROM jsonb_array_elements(s.marketplaces) m
            WHERE m->>'site_id'=t.site_id
              AND m->>'logistic_type'=t.logistic_type
              AND m->>'user_id'=t.seller_id
          )
        )::bigint AS mismatch_count
 FROM order_scope t
 LEFT JOIN app.meli_store_connections s ON s.id=t.store_id
),
listing_scope AS (
 SELECT store_id,site_id,logistic_type,seller_id FROM app.meli_listing_tasks
 UNION ALL
 SELECT store_id,site_id,logistic_type,seller_id FROM app.meli_listing_syncs
 UNION ALL
 SELECT store_id,site_id,logistic_type,NULL::text FROM app.meli_published_listings
),
listing_scope_result AS (
 SELECT '20 listings scope: store + site + logistic + seller when present' AS check_id,
        count(*)::bigint AS rows_checked,
        count(*) FILTER (
          WHERE s.id IS NULL OR NOT EXISTS (
            SELECT 1
            FROM jsonb_array_elements(s.marketplaces) m
            WHERE m->>'site_id'=t.site_id
              AND m->>'logistic_type'=t.logistic_type
              AND (t.seller_id IS NULL OR m->>'user_id'=t.seller_id)
          )
        )::bigint AS mismatch_count
 FROM listing_scope t
 LEFT JOIN app.meli_store_connections s ON s.id=t.store_id
),
notification_scope AS (
 SELECT store_id,site_id,seller_id FROM app.meli_customer_notifications
 UNION ALL
 SELECT store_id,site_id,seller_id FROM app.meli_claim_notifications
 UNION ALL
 SELECT store_id,site_id,seller_id FROM app.meli_item_notifications
),
notification_scope_result AS (
 SELECT '21 customer/claim/item notification scope: store + site + seller' AS check_id,
        count(*)::bigint AS rows_checked,
        count(*) FILTER (
          WHERE s.id IS NULL OR NOT EXISTS (
            SELECT 1
            FROM jsonb_array_elements(s.marketplaces) m
            WHERE m->>'site_id'=t.site_id
              AND m->>'user_id'=t.seller_id
          )
        )::bigint AS mismatch_count
 FROM notification_scope t
 LEFT JOIN app.meli_store_connections s ON s.id=t.store_id
),
all_checks AS (
 SELECT * FROM owner_store
 UNION ALL SELECT * FROM product_owner
 UNION ALL SELECT * FROM source_owner
 UNION ALL SELECT * FROM group_owner
 UNION ALL SELECT * FROM draft_owner
 UNION ALL SELECT * FROM order_scope_result
 UNION ALL SELECT * FROM listing_scope_result
 UNION ALL SELECT * FROM notification_scope_result
)
SELECT
  clock_timestamp() AT TIME ZONE 'UTC' AS observed_at_utc,
  check_id,rows_checked,mismatch_count,
  (SELECT count(*) FROM all_checks) AS checks_total,
  (SELECT sum(rows_checked) FROM all_checks) AS rows_checked_total,
  (SELECT sum(mismatch_count) FROM all_checks) AS mismatch_total,
  (SELECT count(*) FROM all_checks WHERE rows_checked=0) AS zero_row_checks
FROM all_checks
ORDER BY check_id;
COMMIT;
~~~

### 4.3 逐项结果

捕获时间：2026-12-11 05:17:34.740005 UTC。

| # | 检查 | rows_checked | mismatch |
|---:|---|---:|---:|
| 01 | meli_cbt_c0_evidence owner/store | 7 | 0 |
| 02 | meli_notification_inbox owner/store | 1,841 | 0 |
| 03 | meli_notification_jobs owner/store | 3 | 0 |
| 04 | meli_notification_cooldowns owner/store | 0 | 0 |
| 05 | meli_customer_notifications owner/store | 0 | 0 |
| 06 | meli_claim_notifications owner/store | 5 | 0 |
| 07 | meli_item_notifications owner/store | 0 | 0 |
| 08 | meli_order_discovery owner/store | 35 | 0 |
| 09 | cbt_publication_inputs owner/store | 0 | 0 |
| 10 | cbt_publication_attempts owner/store | 0 | 0 |
| 11 | meli_listing_tasks owner/store | 10 | 0 |
| 12 | meli_listing_sync_runs owner/store | 2 | 0 |
| 13 | CBT publication own-product owner（inputs + attempts） | 0 | 0 |
| 14 | own_products source-product owner | 1 | 0 |
| 15 | collection_working_drafts source-product owner | 3 | 0 |
| 16 | product_group_members source-product owner | 0 | 0 |
| 17 | product_group_members group owner | 0 | 0 |
| 18 | product_group_members working-draft owner | 0 | 0 |
| 19 | orders/discovery scope：store + site + logistic + seller | 381 | 0 |
| 20 | listings scope：store + site + logistic + seller（如存在） | 18,891 | 0 |
| 21 | customer/claim/item notification scope：store + site + seller | 5 | 0 |
| **合计** | **21 checks** | **21,184（含检查间重复计数）** | **0** |

9 项检查在该快照中为 0 行。检查结果只说明本次实际存在的关联行未发现错配；不能把空表的 0 mismatch 解释成已有非空样本覆盖。

## 5. 全部 39 张生产表的估算行数与大小

SQL：

~~~sql
BEGIN READ ONLY;
SELECT
  clock_timestamp() AT TIME ZONE 'UTC' AS observed_at_utc,
  c.relname AS table_name,
  s.n_live_tup AS estimated_live_rows,
  s.n_dead_tup AS estimated_dead_rows,
  pg_total_relation_size(c.oid) AS total_bytes,
  pg_size_pretty(pg_total_relation_size(c.oid)) AS total_size
FROM pg_class c
JOIN pg_namespace n ON n.oid=c.relnamespace
LEFT JOIN pg_stat_user_tables s ON s.relid=c.oid
WHERE n.nspname='app' AND c.relkind='r'
ORDER BY pg_total_relation_size(c.oid) DESC;
COMMIT;
~~~

捕获时间：2026-12-11 05:18:30 UTC。n_live_tup / n_dead_tup 是 PostgreSQL 统计估算，不是精确 COUNT；大小为 pg_total_relation_size。

| table | estimated live | estimated dead | total size |
|---|---:|---:|---:|
| meli_published_listings | 18,869 | 28 | 40 MB |
| meli_notification_inbox | 1,841 | 178 | 13 MB |
| meli_listing_task_items | 18,611 | 2,910 | 4,232 kB |
| meli_orders | 339 | 83 | 1,304 kB |
| meli_notification_jobs | 7 | 29 | 240 kB |
| source_products | 6 | 12 | 112 kB |
| meli_order_discovery | 35 | 6 | 112 kB |
| meli_listing_tasks | 10 | 0 | 96 kB |
| own_products | 1 | 3 | 96 kB |
| meli_store_connections | 7 | 33 | 96 kB |
| source_product_images | 33 | 48 | 80 kB |
| meli_order_dispatch_sla | 112 | 20 | 80 kB |
| meli_listing_syncs | 13 | 6 | 64 kB |
| meli_order_read_coordination | 1 | 23 | 64 kB |
| collection_working_drafts | 3 | 0 | 64 kB |
| source_product_variants | 0 | 1 | 64 kB |
| meli_cbt_c0_evidence | 7 | 3 | 48 kB |
| meli_listing_sync_runs | 2 | 0 | 48 kB |
| product_group_members | 0 | 0 | 48 kB |
| meli_listing_sync_run_tasks | 10 | 0 | 48 kB |
| meli_claim_notifications | 5 | 26 | 48 kB |
| cbt_publication_identities | 0 | 0 | 48 kB |
| meli_oauth_states | 4 | 12 | 48 kB |
| meli_import_identities | 0 | 0 | 40 kB |
| meli_order_purchases | 5 | 1 | 32 kB |
| product_groups | 0 | 0 | 32 kB |
| daily_usd_cny_rates | 71 | 0 | 32 kB |
| user_product_pricing_settings | 2 | 2 | 32 kB |
| cbt_publication_attempts | 0 | 0 | 32 kB |
| meli_order_syncs | 7 | 34 | 32 kB |
| meli_item_notifications | 0 | 0 | 24 kB |
| meli_customer_notifications | 0 | 0 | 24 kB |
| users | 3 | 1 | 24 kB |
| meli_order_skips | 0 | 0 | 24 kB |
| meli_notification_cooldowns | 0 | 0 | 24 kB |
| user_service_credentials | 0 | 0 | 16 kB |
| meli_missed_feed_replay | 0 | 0 | 16 kB |
| meli_order_resets | 0 | 0 | 16 kB |
| cbt_publication_inputs | 0 | 0 | 16 kB |

## 6. pg_stat_statements 观察

统计重置时间：2026-11-16 05:56:56.468278 UTC。下列查询只返回 queryid 与统计值，不保存 SQL literal 或参数值。

SQL：

~~~sql
BEGIN READ ONLY;
SELECT
  s.queryid,
  s.calls,
  round(s.mean_exec_time::numeric,3) AS mean_ms,
  round(s.max_exec_time::numeric,3) AS max_ms,
  s.rows,
  i.stats_reset AT TIME ZONE 'UTC' AS stats_reset_utc
FROM pg_stat_statements s
CROSS JOIN pg_stat_statements_info i
WHERE s.queryid IN (
  2393794063548838323,
  6078907016020712735,
  -4646313938504551592,
  8544861452540762037,
  8902363205517336578,
  -4248858456371297444
)
ORDER BY s.calls DESC;
COMMIT;
~~~

| 类别（按 queryid 的归一化 SQL 形态识别） | queryid | calls | mean ms | max ms |
|---|---:|---:|---:|---:|
| store seller 映射 | 2393794063548838323 | 340,399 | 0.426 | 527.323 |
| meli_orders upsert | 6078907016020712735 | 96,397 | 0.778 | 241.176 |
| notification admission | -4646313938504551592 | 95,073 | 2.470 | 758.626 |
| listing task status 汇总 | 8544861452540762037 | 29,085 | 2.565 | 1,085.032 |
| order/dispatch 汇总 | 8902363205517336578 | 16,068 | 7.370 | 348.366 |
| notification receipt 清理/补偿 | -4248858456371297444 | 12,936 | 8.104 | 1,282.106 |

这些是从统计重置以来的累计聚合值，包含后台 Worker、运维与历史请求；不是单一用户请求的 p95，也不能单凭 max 推断线上用户体验。

## 7. Supabase Issues / Advisor 快照

捕获时间：2026-12-11 05:14:24 UTC。Security / Performance / Health 三类检查状态均为 complete。

| 类型 | ID | severity | affected count |
|---|---|---|---:|
| Leaked Password Protection Disabled | auth_leaked_password_protection | warning | 1 |
| Function Search Path Mutable | function_search_path_mutable | warning | 5 |
| RLS Enabled No Policy | rls_enabled_no_policy | info | 39 |
| Unindexed Foreign Keys | unindexed_foreign_keys | info | 16 |
| Unused Index | unused_index | info | 7 |

因此是 6 条 warning、0 条 critical（本次结果没有返回 critical）。5 个 mutable search_path 函数为：
- bump_product_group_source_content
- bump_product_group_source_facts
- invalidate_product_group_member_inputs
- invalidate_product_group_owned_inputs
- mark_product_group_source_unavailable

RLS no-policy 属 informational，符合仓库当前 private app schema / 无 Data API grants 或 policies 的访问模型；16 条 unindexed FK 与 7 条 unused index 也只是 informational 观察，不在本审计中直接改索引或策略。

## 8. meli_store_connections 父表组合唯一键

SQL：

~~~sql
BEGIN READ ONLY;
SELECT
  conname,
  contype,
  pg_get_constraintdef(oid) AS definition
FROM pg_constraint
WHERE conrelid='app.meli_store_connections'::regclass
ORDER BY contype,conname;
COMMIT;
~~~

相关结果：

| constraint | definition |
|---|---|
| meli_store_connections_pkey | PRIMARY KEY (id) |
| meli_store_connections_seller_id_key | UNIQUE (seller_id) |
| meli_store_connections_owner_user_id_fkey | FOREIGN KEY (owner_user_id) REFERENCES app.users(id) |

其余为 status / marketplace / seller_id CHECK。当前没有 UNIQUE(id, owner_user_id)。因此后续若为引用店铺的子表增加 owner + store 组合 FK，父表需先增加匹配的组合唯一键；#220/0042 与 0043 当前没有建立这条 store 组合 FK。


## 9. meli_notification_inbox vacuum / analyze 观察

SQL：

~~~sql
BEGIN READ ONLY;
SELECT
  clock_timestamp() AT TIME ZONE 'UTC' AS observed_at_utc,
  pg_size_pretty(pg_relation_size('app.meli_notification_inbox'::regclass)) AS heap_size,
  pg_size_pretty(pg_indexes_size('app.meli_notification_inbox'::regclass)) AS index_size,
  pg_size_pretty(pg_total_relation_size('app.meli_notification_inbox'::regclass)) AS total_size,
  s.n_live_tup AS estimated_live_rows,
  s.n_dead_tup AS estimated_dead_rows,
  s.last_autovacuum AT TIME ZONE 'UTC' AS last_autovacuum_utc,
  s.autovacuum_count,
  s.last_autoanalyze AT TIME ZONE 'UTC' AS last_autoanalyze_utc
FROM pg_stat_user_tables s
WHERE s.relid='app.meli_notification_inbox'::regclass;
COMMIT;
~~~

结果（2026-12-11 05:38:14.975397 UTC）：

| heap | indexes | total | estimated live | estimated dead | last autovacuum UTC | autovacuum count | last autoanalyze UTC |
|---:|---:|---:|---:|---:|---|---:|---|
| 568 kB | 12 MB | 13 MB | 1,841 | 331 | 2026-12-11 04:56:37.131154 | 288 | 2026-12-11 05:33:37.128215 |

n_live_tup / n_dead_tup 仍是统计估算；autovacuum_count 为累计次数。该快照支持“近期发生过 autovacuum / autoanalyze”，但不意味着 dead tuples 会持续为零，也不构成重建索引的依据。

## 10. 可复现性与限制

1. 本附录固化的是 2026-12-11 新建的 21 项检查集；原始审计临时 SQL 未保存，不能声称与旧查询逐字节相同。
2. 21 项检查的 rows_checked 为逐项计数之和，存在关系重叠；不是去重后的数据库行总数。9 项当时为空表/空关系，不能算作非空样本覆盖。
3. pg_stat_user_tables.n_live_tup / n_dead_tup 是估算统计；pg_stat_statements 是自上次 reset 起累计，不能视为请求 p95。
4. Supabase Issues / Advisor 是单次快照，不是持续监控或安全证明。
5. 当前 SQL 角色是 postgres 管理连接；线上 Go API 运行时数据库角色仍需在主机受控只读核验。
6. 本附录未执行任何业务写入、DDL、迁移、Worker、平台 API 或部署操作。
