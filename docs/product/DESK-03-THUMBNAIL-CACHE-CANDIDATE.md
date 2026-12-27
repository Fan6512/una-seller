# DESK-03 本地缩略图候选

本切片接入现有 ProductImage 的列表/图库缩略图模式；原来的高清预览、链接顺序、缺图与失败区分、有限 fallback 及两次手动重试保持。不会上传、持久化或替换原图、访问商品写接口，也不创建图片资产链路。

- 仅明确 HTTPS 公共路径 `https://http2.mlstatic.com/D_…`（JPEG/PNG/简单 WebP，拒绝查询、片段、显式端口、用户信息及其他 host）尝试缓存。列表图片进入视窗附近后才按需读取；高保真/eager 和其他合法 HTTPS 来源（含签名 URL）沿用原始显示路径，不主动入应用缓存。
- 真实读取必须为匿名 CORS GET：credentials omit、referrer no-referrer、禁止重定向、HTTP cache no-store，精确原地址与 200、显式 `Cache-Control: public` 和正有效期。private/no-store/no-cache/不明或矛盾缓存政策、非图片或超限内容拒绝。生产/dev/loopback QA 的 connect-src 只新增精确 `https://http2.mlstatic.com`，原 API、认证、img-src 与其他策略不变；无通配、代理或新增权限。
- 单次源文件 ≤4 MiB、最长 4096、总像素 ≤1200 万，检查常用静态格式的尺寸/边界后浏览器解码。缩略图最长 320，保持比例；输出仅内部数据 URL。派生内容最大 512 KiB（UTF-16 上界）。PNG/WebP 透明度保留；扩展/动画 WebP、APNG、未知格式及无法安全解码的内容仅按原路径显示。
- LRU 每个有效认证会话最多 64 条、8 MiB，单项 TTL ≤5 分钟且不超过响应公共有效期；同 URL 在途合并，整个 WebView 最多 3 个实际读取/解码，即使切换账号也不提前释放槽。8 秒读取时限；失败直接回退原 URL，仅一次原显示链，不做隐藏循环重试；30 秒会话级探测冷却抑制不支持 CORS 的重复探测，手动重试继续原 URL。
- 切换账号/退出立即取消旧读取并清空应用缓存；旧组件不吸收新认证会话，已撤销会话的迟到解码不会写入新缓存或更新视图。原浏览器 HTTP 缓存行为保留，不声称擦除 WebView 自身缓存或跨重启离线可用。

**验收范围。** 合成 Chromium 使用实际浏览器解码、Canvas、交互和虚拟 HTTP 响应；所有 CDN/无效域名通过本地解析规则阻断，不读取真实商品、授权数据或平台服务。验证懒加载、源请求合并、尺寸、像素/透明度、内存/时限、来源拒绝、失败冷却、账号取消/旧结果隔离及高清路径。真实 CDN CORS/响应缓存策略、Cache hit/性能变化、Windows WebView2 与 macOS WKWebView 原生窗口/DPI/IME/读屏仍 NOT RUN；不将合成通过当作真实提速证明。无生产部署或冷启动持久缓存。
