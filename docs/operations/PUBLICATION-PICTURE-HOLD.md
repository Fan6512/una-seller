# 图片上传回执待核实（只读处置）

在刊登面板复制“核对编号”（上传授权 ID）给有本店查询权限的管理员。不要复制凭据、私有图片或完整商家数据。在现有授权的只读数据库会话中，使用核对编号与已独立核对的账号 UUID 绑定下列 psql 参数，切勿从不可信请求自动执行此查询：

~~~sql
BEGIN READ ONLY;
SELECT g.id AS grant_id, g.store_id, g.site_id, g.own_product_id,
       g.product_revision, g.parent_seller_id, g.site_seller_id, g.listing_type_id, g.pending_asset, g.completed_at,
       (SELECT count(*) FROM jsonb_object_keys(g.receipts)) AS confirmed_count
FROM app.cbt_picture_grants g
WHERE g.id = :'grant_id'::uuid AND g.owner_user_id = :'owner_id'::uuid;
ROLLBACK;
~~~

无记录不等于上传失败。pending_asset 非空表示原请求已预留且尚未获得可确认的终局（可能尚在途）。若原请求后来持久化了有效平台回执，再刷新本地刊登面板；刷新只读取本地记录，不调用上传。若回执已丢失，保留核对编号和商品修订，交管理员联系平台核对，禁止手工清 pending、换版本重发或猜测图片 ID。没有唯一关联原请求的证据时，本授权不能恢复；没有提供手工“清除并重试”按钮。其他账号、商品和无关图片不会被这个挂起标记全局封锁。

[Global Selling · Pictures](https://global-selling.mercadolibre.com/devsite/api-docs/pictures) 规定通过 multipart POST 上传并从返回值取得图片 ID。按已知图片 ID 查看信息或错误，不等于能按 ERP grant、源图 SHA 或请求时间反查丢失的上传结果。未核实存在这样的官方接口。

**如果平台客服回复“未生成图片”**（只读取证，不是解锁流程）：

1. 在内部受限工单固定这一条预约：核对编号、owner、商品与修订、店铺、站点、父/子卖家、刊登类型和 pending 资产。保留首次观察及最后复核时间（UTC）。不要把授权有效期或本地预约时间当作平台派发时间。
2. 从已有记录区分“本地已预约”和“已派发”。仅在确有记录时保存原请求的时间窗口、官方请求/追踪号及返回状态；没有就标“未知”。不要为了补证再上传。提交平台工单须经授权，只提供区分本次请求所必需的信息；不发送 Token、私有 URL、图片原件或其他账号资料。
3. 留存可回查的官方工单编号、回复时间、明确结论及其关联**这一次请求**的依据。图片相同、时间相近、列表查无、404、通用“未找到”或只有 ERP 核对编号，都不能证明未生成。无法唯一匹配或平台表示仍可能在途时继续挂起。
4. 第二位有权复核的人只读重查，记录操作者、复核者、证据引用、复核时的 pending 与回执状态及结论。若有效回执已由原请求持久化，按正常读回处理；若状态已变化，不沿用旧结论。即使取得唯一关联、明确未生成的书面回复，**本版本仍只登记证据并维持挂起**；任何后续恢复能力须单独设计、审查和批准。工单不是重试许可，不手工改库、不清 pending、不改商品版本重发。

**两个不同的入口**：新刊登批准图片以 multipart 发往平台，限制 10,000,000 字节。已刊登编辑在 ERP 入口使用 Base64 JSON；5 MiB 原图约编码为 6.67 MiB，所以该入口另设 5 MiB 限额和 8 MiB 的请求体上限，并非平台限额。代理模板仅为精确的店铺 UUID／站点商品 ID／picture 路由放宽至 8m；其余店铺路由仍为 1m。模板更新不等于生产已部署。
