"use strict";
// Everything that knows credentials lives in the isolated MV3 service worker.
// Tokens are never returned to a content script or injected into a web page.
const AUTH = "https://rwktwfxzfkzglxwaulcm.supabase.co";
const API = "https://mkd.186512.xyz";
const PUBLISHABLE_KEY = "sb_publishable_KUDh1isf3-EknWx-rviV0A_w3lm-u0z";
const AMAZON = new Set(["amazon.com", "www.amazon.com"]);
const sessionStorageReady = Promise.resolve()
  .then(() => chrome.storage.local.setAccessLevel({ accessLevel: "TRUSTED_CONTEXTS" }))
  .then(() => true, () => false);
const refreshes = new Map();
const captures = new Map();
let sessionIntent = 0;
let sessionQueue = Promise.resolve();

// Serialize local session reads/mutations and the synchronous start of a request,
// never the remote request itself. An already dispatched write is not retractable.
function withSessionLock(fn) {
  const result = sessionQueue.then(fn);
  sessionQueue = result.catch(() => {});
  return result;
}
function requireGeneration(current, generation) {
  if (!current || current.generation !== generation) throw new Error("登录状态已变化，请重新采集");
  return current;
}
function captureBinding(sender) {
  if (!fromAmazonContent(sender)) throw new Error("只允许 Amazon.com 页面发起采集");
  return JSON.stringify([sender.tab.id, sender.frameId, sender.documentId, sender.url]);
}
async function beginCollection(rawURL, sender) {
  const url = amazonProductURL(rawURL);
  if (!url) throw new Error("采集来源校验失败");
  const binding = captureBinding(sender);
  return withSessionLock(async () => {
    let current = await loadSession();
    if (!current) throw new Error("请先在 Una Seller 插件弹窗登录");
    // Upgrade an existing trusted local session only; refresh preserves this generation.
    if (!current.generation) {
      current = { ...current, generation: crypto.randomUUID() };
      await saveSession(current);
    }
    const now = Date.now();
    for (const [key, capture] of captures) if (capture.until <= now) captures.delete(key);
    if (captures.size >= 1000) throw new Error("采集任务过多，请稍后重试");
    const nonce = crypto.randomUUID();
    captures.set(nonce, { generation: current.generation, binding, url, until: now + 120000 });
    return { ok: true, nonce };
  });
}
function getCapture(nonce, rawURL, sender, consume) {
  const capture = typeof nonce === "string" && captures.get(nonce);
  if (!capture || capture.until <= Date.now() || capture.binding !== captureBinding(sender) ||
      capture.url !== amazonProductURL(rawURL)) throw new Error("采集会话已失效，请重新采集");
  if (consume) captures.delete(nonce);
  return capture;
}

function amazonProductURL(raw) {
  try {
    const u = new URL(raw);
    if (u.protocol !== "https:" || !AMAZON.has(u.hostname) || u.port || u.username || u.password) return null;
    const m = u.pathname.match(/\/(?:dp|gp\/product)\/([a-z0-9]{10})(?:\/|$)/i);
    return m ? "https://www.amazon.com/dp/" + m[1].toUpperCase() : null;
  } catch { return null; }
}
function fromAmazonContent(sender) {
  try { return Boolean(sender.tab && sender.url && AMAZON.has(new URL(sender.url).hostname) && new URL(sender.url).protocol === "https:"); }
  catch { return false; }
}
function fromPopup(sender) {
  return typeof sender.url === "string" && sender.url === chrome.runtime.getURL("popup.html");
}
async function loadSession() {
  const data = await chrome.storage.local.get("unaSession");
  return data.unaSession || null;
}
async function saveSession(s) {
  await chrome.storage.local.set({ unaSession: s });
}
async function tokenRequest(type, data) {
  const response = await fetch(AUTH + "/auth/v1/token?grant_type=" + type, {
    method: "POST", headers: { apikey: PUBLISHABLE_KEY, "Content-Type": "application/json" },
    body: JSON.stringify(data), cache: "no-store"
  });
  if (!response.ok) {
    if (response.status === 429) throw new Error("登录请求过于频繁，请稍后重试");
    if (type === "password") throw new Error("邮箱、密码错误或账号尚未验证");
    throw new Error("会话已过期，请在插件弹窗重新登录");
  }
  const value = await response.json();
  if (!value.access_token || !value.refresh_token || !value.user?.id || !Number.isFinite(value.expires_in)) {
    throw new Error("身份服务返回无效会话");
  }
  return {
    access_token: value.access_token, refresh_token: value.refresh_token,
    expires_at: Math.floor(Date.now() / 1000) + value.expires_in,
    email: value.user.email || "", user_id: value.user.id
  };
}
async function getAccessToken(generation, rejectedToken = null) {
  const current = await withSessionLock(async () => requireGeneration(await loadSession(), generation));
  if ((!rejectedToken || current.access_token !== rejectedToken) &&
      current.expires_at > Math.floor(Date.now() / 1000) + 60) return current.access_token;
  if (!refreshes.has(generation)) {
    const pending = (async () => {
      const fresh = await dispatchForGeneration(generation, () => tokenRequest("refresh_token", { refresh_token: current.refresh_token }));
      return withSessionLock(async () => {
        const latest = requireGeneration(await loadSession(), generation);
        if (latest.refresh_token !== current.refresh_token || (latest.user_id && latest.user_id !== fresh.user_id)) {
          throw new Error("登录状态已变化，请重新采集");
        }
        await saveSession({ ...fresh, generation });
        return fresh.access_token;
      });
    })().finally(() => { refreshes.delete(generation); });
    refreshes.set(generation, pending);
  }
  const token = await refreshes.get(generation);
  await withSessionLock(async () => requireGeneration(await loadSession(), generation));
  return token;
}
async function dispatchForGeneration(generation, request) {
  const started = await withSessionLock(async () => {
    requireGeneration(await loadSession(), generation);
    return { response: request() };
  });
  return started.response;
}
async function readAmazonDetail(rawURL, sender, nonce) {
  if (!fromAmazonContent(sender)) throw new Error("只允许 Amazon.com 页面发起采集");
  const productURL = amazonProductURL(rawURL);
  if (!productURL) throw new Error("不是受支持的 Amazon.com 商品详情链接");
  const { generation } = getCapture(nonce, rawURL, sender, false);
  await getAccessToken(generation); // No remote detail fetch before extension login.
  const ctrl = new AbortController();
  const timeout = setTimeout(() => ctrl.abort(), 12000);
  try {
    const res = await dispatchForGeneration(generation, () => fetch(productURL, {
      method: "GET", credentials: "include", redirect: "follow", signal: ctrl.signal,
      headers: { Accept: "text/html" }
    }));
    if (!res.ok) throw new Error("Amazon 详情请求失败（HTTP " + res.status + "），请手动查看页面后重试");
    if (amazonProductURL(res.url) !== productURL || !String(res.headers.get("content-type") || "").includes("text/html")) {
      throw new Error("商品详情被重定向或不是网页，请手动检查");
    }
    if (Number(res.headers.get("content-length") || "0") > 6 * 1024 * 1024) throw new Error("商品详情过大，已停止采集");
    const html = await res.text();
    if (html.length > 6 * 1024 * 1024) throw new Error("商品详情过大，已停止采集");
    await withSessionLock(async () => requireGeneration(await loadSession(), generation));
    return { html };
  } finally { clearTimeout(timeout); }
}
async function saveCollection(collection, sender, nonce, sendResponse) {
  if (!fromAmazonContent(sender)) throw new Error("只允许 Amazon.com 页面发起采集");
  if (!collection || collection.source_platform !== "amazon" || collection.source_site !== "US" ||
      !amazonProductURL(collection.source_url)) throw new Error("采集来源校验失败");
  const body = JSON.stringify(collection);
  if (body.length > 800000) throw new Error("采集数据过大");
  const { generation } = getCapture(nonce, collection.source_url, sender, true);
  async function submit(token) {
    return dispatchForGeneration(generation, () => fetch(API + "/api/v1/collections", {
      method: "POST", cache: "no-store",
      headers: { "Content-Type": "application/json", Authorization: "Bearer " + token },
      body
    }));
  }
  const token = await getAccessToken(generation);
  let response = await submit(token);
  if (response.status === 401) response = await submit(await getAccessToken(generation, token));
  if (response.status === 401) throw new Error("账号登录已失效，请在插件弹窗重新登录");
  // Only deliver a receipt while its original session still owns the capture.
  // The old request may already have written; never reconcile it under a new login.
  function requireReceiptSession(current) {
    if (!current || current.generation !== generation) {
      throw new Error("登录状态已变化，旧会话的保存请求已发送，结果不属于当前账号；请勿重复提交");
    }
  }
  await withSessionLock(async () => requireReceiptSession(await loadSession()));
  let receipt;
  if (response.status === 202) {
    receipt = { ok: true, status: "unverified", action: "unverified", message: "服务端已提交，回读待确认；请在采集箱核对" };
  } else if (!response.ok) {
    receipt = { ok: false, error: "商品未确认保存（HTTP " + response.status + "），请检查后重试" };
  } else {
    try {
      const result = await response.json();
      if ((result.result !== "created" && result.result !== "updated") || !result.collection?.id) {
        throw new Error("服务端返回缺少保存确认，暂不标记成功");
      }
      receipt = { ok: true, status: result.collection.collection_status || collection.collection_status, action: result.result, id: result.collection.id };
    } finally {
      await withSessionLock(async () => requireReceiptSession(await loadSession()));
    }
  }
  await withSessionLock(async () => {
    requireReceiptSession(await loadSession());
    sendResponse(receipt);
  });
}

chrome.runtime.onMessage.addListener((msg, sender, sendResponse) => {
  (async () => {
    if (!msg || typeof msg !== "object") throw new Error("无效请求");
    if (!await sessionStorageReady) throw new Error("无法保护扩展会话存储，请更新 Chrome 后重试");
    switch (msg.type) {
      case "SESSION_STATUS": {
        if (!fromPopup(sender)) throw new Error("操作不允许");
        const current = await loadSession();
        return { ok: true, email: current?.email || "" };
      }
      case "SIGN_IN": {
        if (!fromPopup(sender)) throw new Error("操作不允许");
        if (typeof msg.email !== "string" || typeof msg.password !== "string" ||
            msg.email.length > 254 || msg.password.length > 1000) throw new Error("登录资料无效");
        const intent = ++sessionIntent;
        const session = await tokenRequest("password", { email: msg.email.trim(), password: msg.password });
        await withSessionLock(async () => {
          if (intent !== sessionIntent) throw new Error("登录请求已失效");
          await saveSession({ ...session, generation: crypto.randomUUID() });
          captures.clear();
        });
        return { ok: true, email: session.email };
      }
      case "SIGN_OUT": {
        if (!fromPopup(sender)) throw new Error("操作不允许");
        ++sessionIntent;
        await withSessionLock(async () => {
          await chrome.storage.local.remove("unaSession");
          captures.clear();
        });
        return { ok: true };
      }
      case "BEGIN_COLLECTION":
        return await beginCollection(msg.url, sender);
      case "FETCH_AMAZON_HTML":
        return { ok: true, ...(await readAmazonDetail(msg.url, sender, msg.nonce)) };
      case "SAVE_COLLECTION":
        await saveCollection(msg.collection, sender, msg.nonce, sendResponse);
        return undefined;
      default: throw new Error("未知操作");
    }
  })().then(result => { if (result !== undefined) sendResponse(result); }).catch(error => sendResponse({ ok: false, error: error instanceof Error ? error.message : "插件操作失败" }));
  return true; // Keep MV3 async message channel open.
});
