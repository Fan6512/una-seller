# 刊登记录市场资料（PUB-01 / PUB-03 / PUB-07 / PUB-08）

本批 K 为只读研发候选。不改变已有 #351 的刊登记录、分页、拦截重复创建或记录恢复权限。历史记录只描述当次提交，新增 SKU 资料来自**现在可核实的本地线上缓存**，不是当次刊登价格，也不是实时平台保证。

## 数据与归属

- 只有成功、未释放、当前店铺映射仍经核实的提交，才从原有 `cbt_publication_identities` 取经回读绑定到该 request 的 Item ID / Site UP / SKU。scope 必须完全匹配 owner、store、parent seller、site seller、site、logistic；不按标题、裸 SKU、Family 或父商品猜测。
- 每页已有历史记录查询之后，最多再执行一次有界本地只读查询：每目标最多 100 个 SKU（取第 101 项用来拒绝越界），现有分页最多 50 项与一项下一页探测。缓存必须 exact item ID + 当前 site/seller/logistic + Site UP、完整非 partial、未标 unavailable、无其他变体歧义。历史依然可查看；映射失效、未成功/重复/缺失身份、异常或缓存不可证时隐藏相关市场字段并标未知。可选投影失败不擦除已有历史。
- 展示每个确切 SKU 的一张 HTTPS 官方图片（不会采用草稿或历史源图作替代）、平台返回 price 与 currency、available_quantity、sold_quantity、USD net_proceeds。金额用十进制字符串，0 库存/销量真实保留；缺项/不合法格式不填 0。不同 SKU 不聚合库存、销量或币种，不把价格拆分/相加，不拿采购成本、目标净回款或订单账单替代。平台销量可能是平台返回口径，不承诺已完成订单的精确累计。
- 现有逐商品详情 GET 同步只添加两个可选的窄投影字段 sold_quantity 和 net_proceeds；不发起任何新请求。净回款必须在同一次完整的 GET 中返回 active、`net_proceeds_prices` 标签、无动态价格标签、USD 金额，才允许保留。旧缓存或缺字段需等待既有正常同步，暂显示未知；本次没有触发同步、历史全扫或数据库迁移。
- 现有已刊登商品详情已经提供本机编辑草稿、类目属性验证、保存/恢复和 #270 价格自动化保护；保留不扩大。不新增官方 PUT/POST、改价、重发、写入权限或自动任务。真实二次编辑、真实首次刊登分别等待后续合同及审批。

## 证据

- 合成 Chrome fixture：真实刊登历史组件、仅 GET、精确十进制、零库存、SKU 独立、失效映射、未成功、旧 API、重复/异站身份、恶意图片来源及未知字段。
- 隔离 PostgreSQL 17：原记录接口和防重合同、现代字段窄投影、完整缓存/partial/unavailable、错误 seller/site/item/Site UP、其他物流与跨 owner 无匹配，映射变更之后隐藏、全程零平台请求。
- TypeScript/Vite 和现有刊登历史浏览器回归要求通过。Windows WebView2/WKWebView、本机安装版、真实平台样本、生产数据库及正式发布 NOT RUN。
