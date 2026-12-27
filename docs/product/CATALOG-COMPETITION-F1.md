# OPS-04 F1 · Catalog 竞争，只读候选

**已接线：本地资格检查，不是在线竞争监控。** 在「已刊登商品 → 具体站点 → 商品详情 → 查看 Catalog 跟卖资格」展开检查。复用原有已授权店铺、子卖家、站点、物流范围内的缓存列表，不增加主动同步或网络读取。旧缓存没有 Catalog 字段时显示未知；后续一次常规完整同步即可补充，无迁移、无历史回填。只有完整、物流一致的站点详情的 `catalog_listing=true` 加同站点 `catalog_product_id` 证明该次缓存属于 Catalog；明确 false 表示该次缓存不是 Catalog。部分/不可用详情、全球条目、单独 eligibility tag、目录 ID 或 UP ID 都不证明参与竞争。资格与当前胜负是两件事。

**隔离候选：** 包内 `observeCatalog` 无生产调用者；只供假传输验收。要求 Core 提供已核实 Catalog、owner/store/授权版本、parent/child seller、site/logistic/item、独立验证的 caller/client、已核实的刊登买家币种；前后精确复核。最多一次 GET、5 秒、32 KiB，仅 HTTP 200，禁止 fallback/retry。状态限 winning/competing/sharing_first_place/listed；其他未知。金额保留十进制原文，仅同币种 current_price / price_to_win；缺失/null 保持未知，listed 无建议价。建议价不是保证拿到首位，更不是 UP 净回款、利润、调价依据或自动写入许可。无通知订阅、记录、调价、授权刷新或后台轮询。

**阻断在线接线：** [Global Selling Catalog competition](https://global-selling.mercadolibre.com/devsite/en_us/support-for-integrators/catalog-competition-gs) 给 CBT 的路径是 GET /marketplace/items/{本地刊登}/price_to_win，参数 caller.id、client.id；普通 /items 路径的站点 seller 与商家 token 不同，不应 fallback。CBT 示例中两个值相同，不能据此把 child seller、parent merchant、应用 ID 互相替代；页面状态/价格示例主要是普通站点接口，不能作为 CBT 实测。订阅权限也没有实证。参照 [Catalog eligibility](https://global-selling.mercadolibre.com/devsite/en_us/authentication-and-authorization-global-selling/catalog-eligibility-gs)、[Publish items / net proceeds](https://global-selling.mercadolibre.com/devsite/global-listing)；不把公开买家价转换成 UP 卖家净回款。

**下一道门禁：** 单独批准一条归属已验证的 Catalog 站点刊登和账号，核对 CBT caller/client 官方映射与应用权限、真实响应 item/currency/status 及币种字段语义。成功后再把现有 Core listingScope 和派发时许可接到独立限流的只读适配器，禁重定向、核对响应前后撤权、到期及并发。只在这些门禁通过后开放在线查询。通知/调价另立项。当前不要求真实凭据，不发送平台请求。
