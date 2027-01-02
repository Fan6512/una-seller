import { useConfirmation } from "./uiInteractions";
import { useCloudTitlePreference } from "./titleModeCloud";
import { StoreSitePreferences } from "./StoreSitePreferences";
import Icon from "./Icon";
import { ProductImage } from "./ProductImage";
import { useCallback, useEffect, useLayoutEffect, useRef, useState, type ComponentProps } from "react";
import { isTauri } from "@tauri-apps/api/core";
import { getCurrentWindow } from "@tauri-apps/api/window";
import type { WorkbenchLeaveRequest, WorkbenchSaveAction } from "./workbenchGuard";
import { ProductPagination, lastProductPageOffset, validProductTotal } from "./ProductPagination";
import { MotionValue } from "./motion";
import { OperationFeedbackToaster, renderOperationFeedback } from "./OperationFeedbackToaster";
import { OperationFeedbackContext } from "./operationFeedbackContext";
import { createFeedback } from "./operationFeedback";
import DesktopSidebar, { ConnectionAlert, desktopSections, useDesktopSidebar, type DesktopSection } from "./DesktopSidebar";
import DesktopToolbar, { revealToolbarFocus } from "./DesktopToolbar";
import "./desktopShell.css";
import { restoreSession, signOut, type AuthSession } from "./auth";
import Login from "./Login";
import DevelopmentDiagnostics, { diagnosticsEnabled } from "./DevelopmentDiagnostics";
import StoresPage from "./StoresPage";
import AccountSettingsPage from "./AccountSettingsPage";
import ProductShortcutSettings from "./ProductShortcutSettings";
import TitleModeSettingsPage from "./TitleModeSettingsPage";
import ProductPricingSettingsPage from "./ProductPricingSettingsPage";
import { useWorkbenchSplit, WorkbenchSplitter, WorkbenchViewControls } from "./workbenchSplit";
import { workbenchGridTemplateColumns } from "./workbenchSplitLayout";
import { effectiveWorkbenchView } from "./workbenchPresentation";
import SourceProductLink, { SourceProductHeading } from "./SourceProductMaterials";
import { siteName } from "./marketplaceLabels";
import { cachedStores, checkStoreConnection, listStores, watchStoreList, type AfterSalesConversation } from "./stores";
import { checkStoresOnLogin, resolveManualStoreCheck, storeHealthFromList, type StoreHealth } from "./storeLoginCheck";
import { PublicationOwner } from "./publicationReceipts";
import PublicationHistory from "./PublicationHistory";
import PublishedListingsPage from "./PublishedListingsPage";
import ListingSyncMonitor from "./ListingSyncMonitor";
import BackgroundTaskIsland from "./BackgroundTaskIsland";
import { createBackgroundTaskStore } from "./backgroundTaskStore";
import { createCopyTaskStore } from "./copyTaskStore";
import OrdersPage from "./OrdersPage";
import { useOrderSyncRetention } from "./orderSyncRetention";
import OperationsPage from "./OperationsPage";
import AfterSalesPage from "./AfterSalesPage";
import WorkingDraftEditor from "./WorkingDraftEditor";
import OwnProductsPage from "./OwnProductsPage";
import { ProductWorkbookAction } from "./ProductWorkbookAction";
import ProductGroupsPage from "./ProductGroupsPage";
import { approveCollection } from "./ownProducts";
import { approvalBlockReason, closeRequestDecision, countApprovalOutcomes, createLeaveGuard, WINDOW_DESTROY_TIMEOUT_MS, type ApprovalOutcome } from "./workbenchRules";
import DesktopUpdates, { useDesktopUpdates } from "./DesktopUpdates";
import {
  apiBase, deleteCollection, formatDate, formatShortDate, formatMoney, getCollection, getCollectionPage, getWorkingDraft, getHealth, PAGE_SIZE,
  type CollectionDetail, type CollectionSummary,
} from "./collections";

type ServiceStatus = "checking" | "online" | "offline";

function CapturePill({ status }: { status: string }) {
  const label = status === "complete" ? "已采集" : status === "partial" ? "部分采集" : "状态待确认";
  const style = status === "complete" ? "complete" : status === "partial" ? "partial" : "unknown";
  return <span className={"capture-pill " + style}>{label}</span>;
}

// The cloud database retains original source URLs for auditability. Displaying a
// low-resolution transform and its high-resolution sibling as separate photos
// makes an image gallery misleading. Collapse display-only duplicates.
function distinctGalleryImages(images: CollectionDetail["images"]): CollectionDetail["images"] {
  const selected: Array<{ image: CollectionDetail["images"][number]; score: number }> = [];
  const seen = new Map<string, number>();
  for (const image of images) {
    let identity = image.url;
    let score = 1;
    try {
      const url = new URL(image.url);
      if (/\.(mp4|webm|m3u8)$/i.test(url.pathname)) continue;
      const match = url.pathname.match(/\/images\/I\/([^/]+?)\.(jpe?g|png|webp)$/i);
      if (match && /^(?:m\.media-amazon\.com|images-(?:na|eu|fe)\.ssl-images-amazon\.com)$/i.test(url.hostname)) {
        if (/(?:play[-_]?(?:button|icon)|video[-_]?(?:icon|thumb|poster)|sprite)/i.test(match[1])) continue;
        const photo = match[1].split("._", 1)[0];
        identity = "/images/I/" + photo;
        const transform = match[1].slice(photo.length);
        const size = transform.match(/_(?:SL|SX|SY|SS|US|UL|UX|UY|SR)(\d+)/i);
        score = size ? Number(size[1]) : transform ? 0 : Number.POSITIVE_INFINITY;
      }
    } catch { /* Keep non-Amazon URLs untouched. */ }
    const position = seen.get(identity);
    if (position === undefined) {
      seen.set(identity, selected.length);
      selected.push({ image, score });
    } else if (score > selected[position].score) {
      selected[position] = { image, score };
    }
  }
  return selected.map(x => x.image);
}

function ProductGallery({ images, title }: { images: CollectionDetail["images"]; title: string }) {
  const [active, setActive] = useState(0);
  if (images.length === 0) {
    return <div className="gallery"><ProductImage src={null} alt={title} className="gallery-main" /></div>;
  }
  const selected = images[active] ?? images[0];
  return (
    <div className="gallery">
      <div className="gallery-stage">
        <ProductImage key={selected.url} src={selected.url} alt={title + "，图片 " + (active + 1)} className="gallery-main" eager reveal retryable />
        {images.length > 1 && (
          <>
            <span className="gallery-count"><MotionValue value={`${active + 1} / ${images.length}`} /></span>
            <div className="gallery-arrows">
              <button type="button" aria-label="上一张图片" disabled={active === 0} onClick={() => setActive((n) => Math.max(0, n - 1))}><Icon name="left" size={16} /></button>
              <button type="button" aria-label="下一张图片" disabled={active === images.length - 1} onClick={() => setActive((n) => Math.min(images.length - 1, n + 1))}><Icon name="right" size={16} /></button>
            </div>
          </>
        )}
      </div>
      {images.length > 1 && (
        <div className="gallery-thumbs" aria-label="商品图片列表">
          {images.map((image, index) => (
            <button key={image.url + index} type="button" className={"gallery-thumb " + (index === active ? "active" : "")} aria-label={"查看第 " + (index + 1) + " 张图片"} aria-pressed={index === active} onClick={() => setActive(index)}>
              <ProductImage src={image.url} alt={"图片 " + (index + 1)} />
            </button>
          ))}
        </div>
      )}
    </div>
  );
}

function ProductDetail({ product, onDelete, deleting, deleteError, onDraftDirtyChange, onRegisterDraftSave, onRequestLeave, approving, openProduct }: {
  openProduct:(id:string)=>void;
  product: CollectionDetail; onDelete: () => void; deleting: boolean; deleteError: string | null;
  onDraftDirtyChange: (dirty:boolean)=>void; onRegisterDraftSave: (save: WorkbenchSaveAction | null)=>void;
  onRequestLeave: WorkbenchLeaveRequest; approving: boolean;
}) {
  return (
    <article className="product-detail">
      <div className="detail-toolbar">
        <span className="detail-eyebrow">商品详情</span>
        <div className="detail-actions">
          <button type="button" className="delete-source-button" onClick={onDelete} disabled={deleting || approving}>{deleting ? "删除中…" : "删除商品"}</button>
        </div>
      </div>
      {deleteError && <p className="delete-source-error" role="alert">{deleteError}</p>}
      <div className="product-top">
        <ProductGallery key={product.id + ":" + product.last_collected_at} images={distinctGalleryImages(product.images)} title={product.title} />
        <div className="product-summary">
          <p className="source-name">
            <SourceProductLink url={product.source_url} label={siteName(product.source_platform, product.source_site)}/>
          </p>
          <SourceProductHeading title={product.title} converted={Boolean(product.own_product_id)} />
          <div className="product-price">{formatMoney(product.price, product.currency)}</div>
          {product.category && <p className="date-note">采集来源分类：{product.category}（仅供参考，非美客多正式类目）</p>}
          <div className="product-status"><CapturePill status={product.collection_status} /></div>
          <p className="date-note">最近更新 {formatDate(product.last_collected_at)}</p>
        </div>
      </div>

      {product.own_product_id
        ? <div className="converted-draft-hint">此商品已移入产品箱，原工作稿停止编辑。
          <button type="button" disabled={deleting||approving} onClick={()=>openProduct(product.own_product_id!)}>编辑并准备刊登</button></div>
        : <WorkingDraftEditor key={product.id} collectionId={product.id}
            sourceTitle={product.title} sourceDescription={product.description} sourceProduct={product} locked={approving}
            onDirtyChange={onDraftDirtyChange} onRegisterSave={onRegisterDraftSave} onRequestLeave={onRequestLeave} />}

      {product.collection_warnings.length > 0 && (
        <details className="capture-notice">
          <summary><Icon name="warning" size={16} /><span>有 {product.collection_warnings.length} 项信息需要留意</span><span className="notice-hint">查看</span></summary>
          <ul>{product.collection_warnings.map((warning, index) => <li key={index}>{warning}</li>)}</ul>
        </details>
      )}

      {product.variants.length > 0 && (
        <section className="detail-section">
          <h3>商品规格 <span className="section-count">{product.variants.length}</span></h3>
          <div className="variant-list">
            {product.variants.map((variant, index) => (
              <div className="variant-card" key={index}>
                <div className="variant-head">
                  <div className="variant-attrs">
                    {Object.entries(variant.attributes).map(([key, value]) => (
                      <span className="variant-attribute" key={key}><small>{key}</small><strong>{value}</strong></span>
                    ))}
                  </div>
                  <strong className="variant-price">{formatMoney(variant.price, variant.currency)}</strong>
                </div>
                {variant.image_urls.length > 0 && (
                  <div className="variant-images">
                    {variant.image_urls.map((src, imageIndex) => <ProductImage key={src + imageIndex} src={src} alt={"规格图片 " + (imageIndex + 1)} />)}
                  </div>
                )}
              </div>
            ))}
          </div>
        </section>
      )}

      <p className="detail-footer">首次采集 {formatDate(product.first_collected_at)}</p>
    </article>
  );
}

function EmptyState({ searching }: { searching: boolean }) {
  return (
    <div className="empty-state">
      <div className="empty-illustration"><Icon name={searching ? "search" : "box"} size={24} /></div>
      <h2>{searching ? "没有找到匹配的商品" : "这里还没有商品"}</h2>
      <p>{searching ? "试试其他关键词，或清空搜索条件。" : "采集的商品会显示在这里。"}</p>
    </div>
  );
}

function LoadError({ detail, onRetry, isDetail = false }: { detail: string; onRetry: () => void; isDetail?: boolean }) {
  return (
    <div className="load-error" role="alert">
      <div className="error-illustration"><Icon name="warning" size={24} /></div>
      <h2>{isDetail ? "商品详情暂时无法打开" : "商品暂时无法加载"}</h2>
      <p>请确认本地服务正常运行，然后重试。</p>
      <button type="button" className="primary-button" onClick={onRetry}>重新加载</button>
      <details className="error-details"><summary>查看错误详情</summary><code>{detail}</code><code>服务地址：{apiBase}</code></details>
    </div>
  );
}

function CollectionWorkspace({ accountId, email, onPasswordChanged, onLogout, updates, beginSync, syncCount, feedbackSound, setFeedbackSound }: {
  accountId: string; email: string; onPasswordChanged: () => void; onLogout: () => void; updates: ReturnType<typeof useDesktopUpdates>;
  beginSync: () => (() => void) | undefined; syncCount: number;
  feedbackSound: boolean; setFeedbackSound: (enabled: boolean) => void;
}) {
  const ask = useConfirmation();
  const sidebar = useDesktopSidebar();
  const [backgroundTasks] = useState(createBackgroundTaskStore);
  const [copyTasks] = useState(() => createCopyTaskStore(accountId));
  const [initialOwnProductId,setInitialOwnProductId] = useState<string|null>(null);
  const [taskPanelOpen,setTaskPanelOpen] = useState(false);
  useLayoutEffect(() => {
    const root = document.documentElement;
    root.classList.add("una-desktop-toolbar-document");
    return () => root.classList.remove("una-desktop-toolbar-document");
  }, []);
  const [section, setSection] = useState<DesktopSection>("operations");
  const { active: orderSyncActive, begin: beginOrderSync } = useOrderSyncRetention(beginSync);
  const [orderConversation, setOrderConversation] = useState<{scope:AfterSalesConversation; intent:{consumed:boolean}} | null>(null);
  useEffect(() => { if (section !== "afterSales") setOrderConversation(null); }, [section]);

  const [workspaceTab,setWorkspaceTab] = useState<"inbox"|"products"|"groups">("inbox");
  const inboxWorkspaceRef = useRef<HTMLDivElement>(null);
  const [groupHeaderActions,setGroupHeaderActions]=useState<HTMLDivElement|null>(null);
  const inboxSplit = useWorkbenchSplit("una-seller:workbench-split:inbox");
  const [showTransferred,setShowTransferred] = useState(false);
  const [checked,setChecked] = useState<Set<string>>(()=>new Set());
  const [approving,setApproving] = useState(false);
  const [processed,setProcessed] = useState(0);
  const [approveNotice,setApproveNotice] = useState("");
  const [transferred,setTransferred]=useState<{id:string;title:string}[]>([]);
  const [draftDirty,setDraftDirty] = useState(false);
  const [ownDirty,setOwnDirty] = useState(false);
  const [groupDirty,setGroupDirty] = useState(false);
  const draftDirtyRef = useRef(false);
  const ownDirtyRef = useRef(false);
  const groupDirtyRef = useRef(false);
  const closeGuardState = useRef({ workspaceTab, draftDirty: false, ownDirty: false, groupDirty: false, approving: false });
  useLayoutEffect(() => {
    closeGuardState.current = {
      workspaceTab,
      draftDirty: draftDirtyRef.current,
      ownDirty: ownDirtyRef.current,
      groupDirty: groupDirtyRef.current,
      approving,
    };
  }, [workspaceTab, draftDirty, ownDirty, groupDirty, approving]);
  const updateDraftDirty = useCallback((dirty: boolean) => {
    draftDirtyRef.current = dirty;
    closeGuardState.current.draftDirty = dirty;
    setDraftDirty(dirty);
  }, []);
  const updateOwnDirty = useCallback((dirty: boolean) => {
    ownDirtyRef.current = dirty;
    closeGuardState.current.ownDirty = dirty;
    setOwnDirty(dirty);
  }, []);
  const updateGroupDirty = useCallback((dirty: boolean) => {
    groupDirtyRef.current = dirty;
    closeGuardState.current.groupDirty = dirty;
    setGroupDirty(dirty);
  }, []);
  const inboxSaveAction = useRef<WorkbenchSaveAction | null>(null);
  const ownSaveAction = useRef<WorkbenchSaveAction | null>(null);
  const groupSaveAction = useRef<WorkbenchSaveAction | null>(null);
  const [leaveGuard] = useState(createLeaveGuard);
  const [leaveDialogOpen,setLeaveDialogOpen] = useState(false);
  const [leaveBusy,setLeaveBusy] = useState(false);
  const [leaveError,setLeaveError] = useState("");
  const [closeFailureAvailable,setCloseFailureAvailable] = useState(false);
  const closeFailureAvailableRef = useRef(false);
  const [forceCloseConfirm,setForceCloseConfirm] = useState(false);
  const [destroyPending,setDestroyPending] = useState(false);
  const destroyInFlight = useRef(false);
  const forceCloseBypass = useRef(false);
  const forceCloseRequestInFlight = useRef(false);
  const destroyAction = useRef<() => boolean>(() => false);
  const markCloseFailureAvailable = (available:boolean) => {
    closeFailureAvailableRef.current = available;
    setCloseFailureAvailable(available);
  };
  const [settings, setSettings] = useState(false);
  const [settingsSection, setSettingsSection] = useState<"updates" | "stores" | "account" | "titles" | "pricing">("updates");
  const [storeHealth, setStoreHealth] = useState<StoreHealth>({
    status: "checking", message: "正在核实店铺连接状态",
  });
  const failedStoreChecks = useRef(new Set<string>());
  const [service, setService] = useState<ServiceStatus>("checking");
  const [healthRefresh, setHealthRefresh] = useState(0);
  const [searchDraft, setSearchDraft] = useState("");
  const [isComposing, setIsComposing] = useState(false);
  const [search, setSearch] = useState("");
  const [offset, setOffset] = useState(0);
  const [refresh, setRefresh] = useState(0);
  const [items, setItems] = useState<CollectionSummary[]>([]);
  const [hasMore, setHasMore] = useState(false);
  const [total,setTotal]=useState<number|null>(null);
  const [listLoading, setListLoading] = useState(true);
  const [listError, setListError] = useState<string | null>(null);
  const [selectedId, setSelectedId] = useState<string | null>(null);
  const [detail, setDetail] = useState<CollectionDetail | null>(null);
  const [detailLoading, setDetailLoading] = useState(false);
  const [detailError, setDetailError] = useState<string | null>(null);
  const [deletingId, setDeletingId] = useState<string | null>(null);
  const [deleteError, setDeleteError] = useState<string | null>(null);
  const detailCache = useRef(new Map<string, { value: CollectionDetail; savedAt: number }>());

  useEffect(() => {
    if (!isTauri()) return;
    let active = true;
    let unlisten: (() => void) | undefined;
    const currentWindow = getCurrentWindow();
    const showDestroyFailure = (error: unknown) => {
      if (!active) return;
      leaveGuard.closeFailed();
      markCloseFailureAvailable(true);
      setForceCloseConfirm(false);
      console.error("Desktop window destruction failed", error);
      setLeaveError("窗口关闭未完成。可以重试关闭、返回应用，或在二次确认后强制关闭。");
      setLeaveDialogOpen(true);
    };
    const destroy = (): boolean => {
      if (destroyInFlight.current) {
        markCloseFailureAvailable(true);
        setLeaveError("上一关闭请求仍在等待系统响应。可以等待结果，或选择强制关闭。");
        setLeaveDialogOpen(true);
        return false;
      }
      if (!leaveGuard.beginClose()) return false;
      markCloseFailureAvailable(false);
      setForceCloseConfirm(false);
      let request: Promise<void>;
      try {
        request = currentWindow.destroy();
      } catch (error) {
        // Defer the dialog until finishPendingLeave has completed its current
        // state transition; otherwise its success cleanup could hide the error.
        void Promise.resolve().then(() => showDestroyFailure(error));
        return true;
      }
      destroyInFlight.current = true;
      setDestroyPending(true);
      void request.finally(() => {
        destroyInFlight.current = false;
        if (active) setDestroyPending(false);
      }).catch(() => {});
      let timeoutId: ReturnType<typeof window.setTimeout> | undefined;
      const timeout = new Promise<never>((_, reject) => {
        timeoutId = window.setTimeout(() => reject(new Error("Window destruction timed out")), WINDOW_DESTROY_TIMEOUT_MS);
      });
      void Promise.race([request, timeout]).catch(showDestroyFailure).finally(() => {
        if (timeoutId !== undefined) window.clearTimeout(timeoutId);
      });
      return true;
    };
    destroyAction.current = destroy;
    void currentWindow.onCloseRequested(event => {
      // The listener is being torn down; allow the native close to proceed.
      if (!active) return;
      if (forceCloseBypass.current) {
        forceCloseBypass.current = false;
        // Keep the in-flight lock until close() settles or the watchdog expires.
        return;
      }
      if (forceCloseRequestInFlight.current) {
        event.preventDefault();
        return;
      }
      const state = closeGuardState.current;
      const dirty = (state.workspaceTab === "inbox" && state.draftDirty) ||
        state.ownDirty ||
        (state.workspaceTab === "groups" && state.groupDirty);
      const decision = closeRequestDecision({
        approving: state.approving,
        phase: leaveGuard.phase(),
        dirty,
        closeFailureAvailable: closeFailureAvailableRef.current,
      });
      if (decision === "allow-native") {
        // The native fallback is one-shot; if it fails, the next close can retry destroy.
        markCloseFailureAvailable(false);
        return;
      }
      event.preventDefault();
      if (decision === "blocked-approval") {
        setApproveNotice("商品正在转入产品箱，完成前不能关闭窗口。");
        return;
      }
      if (decision === "blocked-transition") return;
      if (decision === "show-close-failure") {
        setLeaveDialogOpen(true);
        return;
      }
      if (decision === "destroy") {
        destroy();
        return;
      }
      if (decision === "confirm" && leaveGuard.confirm({kind:"close",run:destroy})) {
        setLeaveError("");
        setLeaveDialogOpen(true);
      }
    }).then(stop => {
      if (active) unlisten = stop;
      else stop();
    }).catch(error => { console.error("Desktop close listener registration failed", error); });
    return () => {
      active = false;
      destroyAction.current = () => false;
      unlisten?.();
    };
  }, []);

  // One nonblocking verification round per authenticated workspace mount.
  // A later plain GET must never turn a failed POST verification green.
  useEffect(() => {
    let active = true;
    let finished = false;
    const unwatch = watchStoreList((items) => {
      if (active && finished) setStoreHealth(storeHealthFromList(items, failedStoreChecks.current));
    });
    void checkStoresOnLogin(listStores, checkStoreConnection).then(({ health, failedStoreIds }) => {
      if (!active) return;
      failedStoreChecks.current = failedStoreIds;
      finished = true;
      setStoreHealth(health);
    }).catch(() => {
      if (!active) return;
      finished = true;
      failedStoreChecks.current.add("__initial_read_failed__");
      setStoreHealth({
        status: "attention", message: "店铺连接状态暂时无法确认，请检查网络或进入设置重试",
      });
    });
    return () => { active = false; unwatch(); };
  }, []);

  const registerInboxSave = useCallback((save: WorkbenchSaveAction | null) => {
    inboxSaveAction.current = save;
  }, []);
  const registerOwnSave = useCallback((save: WorkbenchSaveAction | null) => {
    ownSaveAction.current = save;
  }, []);
  const registerGroupSave = useCallback((save: WorkbenchSaveAction | null) => {
    groupSaveAction.current = save;
  }, []);
  const editingOwn=section==="history"||workspaceTab==="products";
  const requestLeave: WorkbenchLeaveRequest = (action, dirtyOverride) => {
    if (closeGuardState.current.approving || leaveGuard.phase() !== "idle") return;
    const dirty = dirtyOverride ?? (editingOwn ? ownDirtyRef.current : workspaceTab === "inbox" ? draftDirtyRef.current : groupDirtyRef.current);
    if (dirty) {
      leaveGuard.confirm({kind:"navigate",run:action});
      setLeaveError("");
      setLeaveDialogOpen(true);
      return;
    }
    try {
      if (action() === false) {
        setLeaveError("目标操作未能完成，当前页面和修改均已保留。");
        setLeaveDialogOpen(true);
      }
    } catch {
      setLeaveError("目标操作未能完成，当前页面和修改均已保留。");
      setLeaveDialogOpen(true);
    }
  };
  // Settings overlays the current business page; do not discard its draft.
  const openStoreSettings = () => requestLeave(() => { setSettings(true); setSettingsSection("stores"); });
  const openOwnProduct = (id:string, guard:()=>boolean) => requestLeave(() => {
    if(!guard())return false;
    setSettings(false);setSection("collections");setWorkspaceTab("products");setInitialOwnProductId(id);
    return true;
  });
  const finishPendingLeave = (saved: boolean) => {
    const intent = leaveGuard.take(saved);
    if (!intent) return false;
    let completed: boolean | void;
    try {
      completed = intent.run();
    } catch {
      completed = false;
    }
    if (completed === false) {
      leaveGuard.restore(intent);
      setLeaveError("操作未完成，当前修改仍保留。请重试或取消。");
      setLeaveDialogOpen(true);
      return false;
    }
    // Discard only after the requested navigation has actually succeeded.
    if (intent.kind === "navigate" && !saved) {
      if (editingOwn) updateOwnDirty(false);
      else if (workspaceTab === "inbox") updateDraftDirty(false);
      else updateGroupDirty(false);
    }
    setLeaveDialogOpen(false);
    setLeaveError("");
    return true;
  };
  const cancelPendingLeave = () => {
    if (leaveGuard.cancel() || (leaveGuard.phase() === "idle" && !leaveGuard.hasPending())) {
      // Keep the clean-state native fallback available after returning to the app.
      setForceCloseConfirm(false);
      setLeaveDialogOpen(false);
      setLeaveError("");
    }
  };
  const retryWindowClose = () => {
    const started = destroyAction.current();
    if (started) {
      setLeaveDialogOpen(false);
      setLeaveError("");
    }
  };
  const confirmForceClose = () => {
    if (!forceCloseConfirm || !isTauri() || forceCloseRequestInFlight.current || forceCloseBypass.current) return;
    const currentWindow = getCurrentWindow();
    const showFailure = (error: unknown) => {
      forceCloseBypass.current = false;
      forceCloseRequestInFlight.current = false;
      markCloseFailureAvailable(true);
      setForceCloseConfirm(false);
      setLeaveError("强制关闭请求失败。可以重试关闭，或返回应用保留当前修改。");
      setLeaveDialogOpen(true);
      console.error("Desktop forced close failed", error);
    };
    forceCloseRequestInFlight.current = true;
    forceCloseBypass.current = true;
    // Tauri normally emits CloseRequested before close() settles. This timer
    // prevents a stale one-shot bypass if the native event is not delivered.
    window.setTimeout(() => {
      forceCloseBypass.current = false;
      forceCloseRequestInFlight.current = false;
    }, 2_000);
    try {
      void currentWindow.close().catch(showFailure);
    } catch (error) {
      showFailure(error);
    }
  };
  const saveAndLeave = async () => {
    if (closeGuardState.current.approving || leaveGuard.phase() !== "confirming" || !leaveGuard.hasPending()) return;
    const save = editingOwn ? ownSaveAction.current : workspaceTab === "inbox" ? inboxSaveAction.current : groupSaveAction.current;
    if (!save) {
      setLeaveError("编辑器尚未准备好保存，请稍后重试或取消离开。");
      return;
    }
    if (!leaveGuard.beginSave()) return;
    setLeaveBusy(true);
    setLeaveError("");
    try {
      const saved = await save();
      if (saved) finishPendingLeave(true);
      else setLeaveError("保存未完成，当前修改仍保留。请检查编辑区的提示，修正后重试，或选择取消。");
    } catch {
      setLeaveError("保存结果未确认，当前修改仍保留。请重新读取核实后再离开。");
    } finally {
      leaveGuard.saveFailed();
      setLeaveBusy(false);
    }
  };
  const chooseSource = (id:string) => {
    if (id === selectedId) { inboxSplit.revealDetail(); return; }
    requestLeave(() => { setSelectedId(id); inboxSplit.revealDetail(); }, draftDirtyRef.current);
  };
  const approveSelected=async()=>{
    if (closeGuardState.current.approving || leaveGuard.phase() !== "idle" || listLoading || deletingId) return;
    const reason=approvalBlockReason(checked.size,draftDirtyRef.current);
    if(reason){setApproveNotice(reason);return;}
    closeGuardState.current.approving = true;
    setProcessed(0);setApproving(true);setApproveNotice("");setTransferred([]);
    try {
      const outcomes:ApprovalOutcome[]=[];
      const confirmed:{id:string;title:string}[]=[];
      const errors:string[]=[];
      const failed=new Set<string>();
      for(const id of checked) {
        try {
          // Read the revision immediately before POST; unknown saves are never
          // retried automatically and a concurrent edit is rejected by the API.
          const {draft}=await getWorkingDraft(id,AbortSignal.timeout(15_000));
          const result=await approveCollection(id,draft?.revision??0,AbortSignal.timeout(20_000));
          if(!result.product?.id||result.product.source_product_id!==id||!["created","already_approved"].includes(result.result))
            throw new Error("转入结果不匹配，请在产品箱核实");
          outcomes.push(result.result);
          if(!result.product.archived)confirmed.push({id:result.product.id,title:result.product.title});
        } catch(e) {
          outcomes.push("failed");
          failed.add(id);
          const item=items.find(x=>x.id===id);
          errors.push((item?.title.slice(0,24)??id)+": "+(e instanceof Error && e.name !== "TimeoutError" ? e.message : "转入结果未确认，请刷新产品箱后再决定是否重试"));
        }
        setProcessed(outcomes.length);
      }
      const summary=countApprovalOutcomes(outcomes);
      setChecked(failed);setTransferred(confirmed);
      setApproveNotice(`本次新转入 ${summary.created} 件；此前已转入 ${summary.alreadyApproved} 件；${summary.failed} 件未确认。`+(errors.length?" "+errors.join("；"):""));
      if(summary.created>0||summary.alreadyApproved>0)reload();
    } finally {
      closeGuardState.current.approving = false;
      setApproving(false);
    }
  };
  const reload = () => {
    detailCache.current.clear();
    setRefresh((n) => n + 1);
  };

  async function removeCollection(product: CollectionDetail, afterGuard = false) {
    if (deletingId) return;
    if (!afterGuard && draftDirtyRef.current) {
      requestLeave(() => { void removeCollection(product, true); }, true);
      return;
    }
    if (!await ask("确定永久删除采集商品“" + product.title + "”吗？采集图片、规格以及该商品尚未转库的人工整理工作稿都会一并永久删除，无法恢复。", "永久删除", true)) return;
    setDeletingId(product.id);
    setDeleteError(null);
    try {
      await deleteCollection(product.id, new AbortController().signal);
      detailCache.current.delete(product.id);
      setItems((previous) => previous.filter((item) => item.id !== product.id));
      setSelectedId((current) => current === product.id ? null : current);
      setDetail((current) => current?.id === product.id ? null : current);
      if (items.length <= 1 && offset > 0) {
        setOffset(Math.max(0, offset - PAGE_SIZE));
      } else {
        setRefresh((n) => n + 1);
      }
    } catch (error) {
      setDeleteError(error instanceof Error ? error.message : "删除商品失败，请重试");
    } finally {
      setDeletingId(null);
    }
  }

  const checkHealth = useCallback(async (signal: AbortSignal) => {
    try {
      const result = await getHealth(signal);
      if (result.status !== "ok" || result.service !== "una-seller-api") throw new Error("服务响应格式不正确");
      if (!signal.aborted) {
        setService("online");
      }
    } catch (error) {
      if (!signal.aborted) {
        setService("offline");
      }
    }
  }, []);

  useEffect(() => {
    const controller = new AbortController();
    void checkHealth(controller.signal);
    return () => controller.abort();
  }, [checkHealth, refresh, healthRefresh]);

  useEffect(() => {
    if (isComposing || approving || draftDirty) return;
    const next = searchDraft.trim();
    if (next === search) return;
    const timer = window.setTimeout(() => {
      setOffset(0);
      setChecked(new Set());
      setSearch(next);
    }, 280);
    return () => window.clearTimeout(timer);
  }, [searchDraft, isComposing, search, approving, draftDirty]);

  useEffect(() => {
    const controller = new AbortController();
    setListLoading(true);
    setTotal(null);
    setListError(null);
    void getCollectionPage(search, offset, controller.signal,!showTransferred).then((page) => {
      if (controller.signal.aborted) return;
      const count=validProductTotal(page.total);
      if (offset > 0 && page.items.length === 0) {
        setOffset(count===null?Math.max(0,offset-PAGE_SIZE):lastProductPageOffset(count,PAGE_SIZE));
        return;
      }
      // A new collection timestamp invalidates any previously viewed detail.
      for (const item of page.items) {
        const cached = detailCache.current.get(item.id);
        if (cached && cached.value.last_collected_at !== item.last_collected_at) detailCache.current.delete(item.id);
      }
      setItems(page.items);
      setHasMore(page.hasMore);
      setTotal(count);
      setSelectedId((old) => page.items.some((item) => item.id === old) ? old : page.items[0]?.id ?? null);
    }).catch((error: unknown) => {
      if (controller.signal.aborted) return;
      setItems([]);
      setHasMore(false);
      setSelectedId(null);
      setListError(error instanceof Error ? error.message : "商品加载失败");
    }).finally(() => {
      if (!controller.signal.aborted) setListLoading(false);
    });
    return () => controller.abort();
  }, [search, offset, refresh, showTransferred]);

  useEffect(() => {
    setDeleteError(null);
    if (!selectedId) {
      setDetail(null);
      setDetailError(null);
      setDetailLoading(false);
      return;
    }
    const cached = detailCache.current.get(selectedId);
    setDetail(cached?.value ?? null);
    setDetailError(null);
    setDetailLoading(!cached);
    // No new network/Auth round trip when returning to a recently viewed product.
    if (cached && Date.now() - cached.savedAt < 90_000) return;
    const controller = new AbortController();
    void getCollection(selectedId, controller.signal).then((product) => {
      if (controller.signal.aborted) return;
      detailCache.current.set(selectedId, { value: product, savedAt: Date.now() });
      // Bound memory usage: a small, per-login in-memory cache, never persisted.
      if (detailCache.current.size > 16) {
        const oldest = detailCache.current.keys().next().value;
        if (oldest) detailCache.current.delete(oldest);
      }
      setDetail(product);
    }).catch((error: unknown) => {
      if (!controller.signal.aborted) setDetailError(error instanceof Error ? error.message : "商品详情加载失败");
    }).finally(() => {
      if (!controller.signal.aborted) setDetailLoading(false);
    });
    return () => controller.abort();
  }, [selectedId, refresh]);

  const showDetail = items.length > 0 && !listError;
  const detailAvailable = showDetail && selectedId!==null;

  return (
    <div className="app-shell desktop-shell" data-sidebar-collapsed={sidebar.collapsed} data-window-narrow={sidebar.narrow}>
      <DesktopSidebar email={email} collapsed={sidebar.collapsed} narrow={sidebar.narrow} onToggle={sidebar.toggle} section={settings ? null : section}
        accountSelected={settings && settingsSection === "account"}
        settingsSelected={settings && settingsSection !== "account"}
        updateAvailable={Boolean(updates.update)}
        onNavigate={target => { if (settings || target !== section) requestLeave(() => { setSettings(false); setSection(target); }); }}
        onAccount={() => requestLeave(() => { setSettings(true); setSettingsSection("account"); })}
        onSettings={() => requestLeave(() => { setSettings(true); setSettingsSection("updates"); })} />
      <div className="desktop-content">
      <OperationFeedbackToaster sound={feedbackSound} position={taskPanelOpen?"bottom-center":"top-center"} />
      <ListingSyncMonitor accountId={accountId} taskStore={backgroundTasks} copyTaskStore={copyTasks} />
      <DesktopToolbar pageLabel={settings ? (settingsSection === "account" ? "个人中心" : "设置") : desktopSections.find(item => item.id === section)?.label ?? "UNA Seller"}
        task={<BackgroundTaskIsland store={backgroundTasks} accountId={accountId} copyDisabled={updates.phase==="installing"} onOpenProduct={id=>openOwnProduct(id,()=>true)} onDismissAttention={id=>copyTasks.dismissAttention(id)} onOpenChange={setTaskPanelOpen} onOpenListings={() => requestLeave(() => { setSettings(false); setSection("published"); })} />}>
      <main className="main-content" onFocusCapture={revealToolbarFocus}>
        {settings && <>
          <nav className="settings-navigation" aria-label="设置分类">
            <button type="button" aria-pressed={settingsSection === "updates"}
              onClick={() => setSettingsSection("updates")}>客户端与更新</button>
            <button type="button" aria-pressed={settingsSection === "stores"}
              onClick={() => setSettingsSection("stores")}>店铺管理</button>
            <button type="button" aria-pressed={settingsSection === "account"}
              onClick={() => setSettingsSection("account")}>账号管理</button>
            <button type="button" aria-pressed={settingsSection === "titles"}
              onClick={() => setSettingsSection("titles")}>刊登与标题</button>
            <button type="button" aria-pressed={settingsSection === "pricing"}
              onClick={() => setSettingsSection("pricing")}>商品定价</button>
          </nav>
          {settingsSection === "updates" && <>
            <DesktopUpdates updates={updates} syncCount={syncCount} onLater={() => setSettings(false)} />
            <section className="detail-section" aria-label="操作反馈">
              <h2>操作反馈</h2>
              <label className="desktop-test-updates-toggle">
                <input type="checkbox" checked={feedbackSound} onChange={e => setFeedbackSound(e.target.checked)} />
                <span>本次登录播放操作提示音</span>
              </label>
            </section>
            <ProductShortcutSettings key={accountId} owner={accountId}/>
            {diagnosticsEnabled && <DevelopmentDiagnostics />}
          </>}
          {settingsSection === "account" && <>
            <AccountSettingsPage email={email} onPasswordChanged={onPasswordChanged} />
            <div className="desktop-account-actions"><button type="button" className="logout-action" onClick={() => requestLeave(onLogout)}>退出登录</button></div>
          </>}
          {settingsSection === "titles" && <TitleModeSettingsPage />}
          {settingsSection === "pricing" && <ProductPricingSettingsPage />}
          {settingsSection === "stores" && <StoresPage onConnectionChecked={(id) => {
            const latest = cachedStores();
            if (latest) {
              failedStoreChecks.current = resolveManualStoreCheck(failedStoreChecks.current, latest, id);
              setStoreHealth(storeHealthFromList(latest, failedStoreChecks.current));
            }
          }} />}
        </>}
        {(section === "orders" || orderSyncActive) && <div hidden={settings || section !== "orders"} data-motion-view="true">
          <OrdersPage beginSync={beginOrderSync} installingUpdate={updates.phase === "installing"} visible={!settings && section === "orders"} onOpenStoreSettings={openStoreSettings}
            onOpenAfterSales={conversation => requestLeave(() => { setOrderConversation({scope:conversation,intent:{consumed:false}}); setSection("afterSales"); })} /></div>}
        {section === "published" ? <div hidden={settings} data-motion-view="true"><PublishedListingsPage beginSync={beginSync} installingUpdate={updates.phase === "installing"} visible={!settings}
            copyTaskStore={copyTasks} onOpenOwnProduct={openOwnProduct} onOpenStoreSettings={openStoreSettings} /></div>
          : section === "history" ? (!settings && <PublicationHistory key={accountId} open={openOwnProduct} editor={{onDirtyChange:updateOwnDirty,onRegisterSave:registerOwnSave,onRequestLeave:requestLeave,copyTaskStore:copyTasks}}/>)
          : section === "orders" ? null
          : section === "operations" ? (!settings && <OperationsPage onNavigate={target => requestLeave(() => setSection(target))} availableVersion={updates.update?.version ?? null} />)
          : section === "afterSales" ? (!settings && <AfterSalesPage initialConversation={orderConversation?.scope} initialOpenIntent={orderConversation?.intent} />)
          : !settings && <>
        <div className="workbench-header">
          <h1 className="una-visually-hidden">工作台</h1>
          <div className="workbench-tabs" role="tablist" aria-label="工作台分区">
            <button type="button" role="tab" aria-selected={workspaceTab==="inbox"} onClick={()=>workspaceTab!=="inbox"&&requestLeave(()=>{setChecked(new Set());setWorkspaceTab("inbox");})}>采集箱</button>
            <button type="button" role="tab" aria-selected={workspaceTab==="groups"} onClick={()=>workspaceTab!=="groups"&&requestLeave(()=>{setChecked(new Set());setWorkspaceTab("groups");})}>同款组</button>
            <button type="button" role="tab" aria-selected={workspaceTab==="products"} onClick={()=>workspaceTab!=="products"&&requestLeave(()=>{setChecked(new Set());setWorkspaceTab("products");})}>产品箱</button>
          </div>
          {workspaceTab==="products" && <ProductWorkbookAction accountId={accountId} disabled={ownDirty} />}
          {workspaceTab==="groups" && <div className="workbench-header-actions" ref={setGroupHeaderActions} />}
          {workspaceTab==="inbox" && <>
            <WorkbenchViewControls view={inboxSplit.view} onChange={inboxSplit.setView} detailAvailable={detailAvailable} />
            <button type="button" className="refresh-button" onClick={reload} disabled={listLoading || draftDirty || approving} aria-label="刷新采集箱"><Icon name="refresh" size={16} /> 刷新</button>
          </>}
        </div>
        {workspaceTab==="products"
          ? <OwnProductsPage onViewRecords={()=>requestLeave(()=>setSection("history"))} onDirtyChange={updateOwnDirty} onRegisterSave={registerOwnSave} onRequestLeave={requestLeave} copyTaskStore={copyTasks}
              initialSelectedId={initialOwnProductId} onInitialSelectionHandled={()=>setInitialOwnProductId(null)} />
          : workspaceTab==="groups"
            ? <ProductGroupsPage onDirtyChange={updateGroupDirty} onRegisterSave={registerGroupSave} onRequestLeave={requestLeave} headerActions={groupHeaderActions} />
            : <>
        <div className="workbench-approval">
          <label><input type="checkbox" checked={showTransferred} disabled={approving}
            onClick={e=>{if(draftDirtyRef.current){e.preventDefault();requestLeave(()=>{setShowTransferred(v=>!v);setOffset(0);setChecked(new Set());},true);}}}
            onChange={e=>{setShowTransferred(e.target.checked);setOffset(0);setChecked(new Set());}} /> 包含已转入来源</label>
          <span id="approval-status" role="status">{approving ? "已处理 "+processed+" / "+checked.size+" 件"
            : !checked.size ? "请先勾选商品" : draftDirty ? "请先保存工作稿" : <>已勾选 <MotionValue value={checked.size} /> 件</>}</span>
          <button type="button" className="approval-select-current" disabled={!selectedId||approving||!items.some(item=>item.id===selectedId)}
            aria-pressed={selectedId!==null&&checked.has(selectedId)}
            onClick={()=>{
              if(!selectedId)return;
              setChecked(prev=>{const next=new Set(prev);if(next.has(selectedId))next.delete(selectedId);else next.add(selectedId);return next;});
              setApproveNotice("");
            }}>{selectedId&&checked.has(selectedId)?"取消勾选当前商品":"勾选当前商品"}</button>
          <button type="button" className="primary-button" aria-describedby="approval-status"
            disabled={!checked.size || draftDirty || approving || listLoading || deletingId !== null}
            onClick={()=>void approveSelected()}>{approving?"转入中…":"通过并移入产品箱"}</button>
        </div>
        {approveNotice&&<div className="workspace-feedback"><span role="status">{approveNotice}</span>
          {transferred.map(item=><button key={item.id} type="button" className="approval-select-current" disabled={approving||!!deletingId}
            onClick={()=>openOwnProduct(item.id,()=>true)}>编辑并准备刊登 · {item.title.slice(0,32)}</button>)}
        </div>}
        <div ref={inboxWorkspaceRef} className={"workspace " + (!showDetail ? "workspace-single" : "")} data-workbench-view={effectiveWorkbenchView(inboxSplit.view,detailAvailable)}
          style={{ gridTemplateColumns: showDetail ? workbenchGridTemplateColumns(inboxSplit.ratio,275,300) : "minmax(0,1fr)", columnGap: 0, rowGap: 0 }}>
          <section className="list-pane" aria-label="采集商品列表">
            <div className="list-toolbar">
              <label className="search-box">
                <Icon name="search" size={18} />
                <input type="search" placeholder="搜索商品名称" aria-label="搜索商品名称" value={searchDraft} disabled={approving || draftDirty} onChange={(event) => setSearchDraft(event.target.value)} onCompositionStart={() => setIsComposing(true)} onCompositionEnd={(event) => { setIsComposing(false); setSearchDraft(event.currentTarget.value); }} maxLength={200} />
              </label>
              <div className="list-meta">
                <span>{listLoading ? "正在更新…" : listError ? "加载失败" : search ? "搜索结果" : "全部商品"}</span>
                {!listLoading && !listError && items.length > 0 && <span>{items.length} 件</span>}
              </div>
            </div>

            <div className="list-body" aria-busy={listLoading}>
              {listError ? (
                <LoadError detail={listError} onRetry={reload} />
              ) : listLoading && items.length === 0 ? (
                <div className="loading-state" role="status"><span className="spinner" />正在加载商品…</div>
              ) : items.length === 0 ? (
                <EmptyState searching={Boolean(search)} />
              ) : (
                <div className="product-card-grid">
                  {items.map((item) => (
                    <article key={item.id} className={"product-card-tile " + (selectedId===item.id?"selected":"")}>
                      <label className="product-card-check" title="勾选待通过商品">
                        <input type="checkbox" aria-label={"选择 "+item.title} checked={checked.has(item.id)} disabled={approving}
                          onChange={event=>{setChecked(prev=>{const next=new Set(prev);if(event.target.checked)next.add(item.id);else next.delete(item.id);return next;});setApproveNotice("");}} />
                      </label>
                      <button type="button" onClick={()=>chooseSource(item.id)} aria-label={"查看采集商品 "+item.title}>
                        <ProductImage src={item.main_image_url} alt={item.title} className="card-image" />
                        <strong title={item.title}>{item.title}</strong>
                        <small>{formatMoney(item.price,item.currency)}</small>
                        <small>{siteName(item.source_platform,item.source_site)} · {formatShortDate(item.last_collected_at)}</small>
                        {item.own_product_id && <span className="converted-card-label">已转入产品箱</span>}
                        {item.collection_status!=="complete"&&<CapturePill status={item.collection_status}/>}
                      </button>
                    </article>
                  ))}
                </div>
              )}
            </div>
            {!listError && (items.length>0 || total!==null || offset>0) && <ProductPagination
              offset={offset} pageSize={PAGE_SIZE} total={total} hasMore={hasMore}
              disabled={listLoading||draftDirty||approving} onChange={value=>{setChecked(new Set());setOffset(value);}} />}
          </section>

          {showDetail && <WorkbenchSplitter containerRef={inboxWorkspaceRef} ratio={inboxSplit.ratio} onRatioChange={inboxSplit.update} onCommit={inboxSplit.commit} />}
          {showDetail && (
            <section className="detail-pane" aria-label="选中商品的详情">
              {detailError ? (
                <LoadError detail={detailError} onRetry={reload} isDetail />
              ) : detailLoading || !detail || detail.id !== selectedId ? (
                <div className="loading-state detail-loading" role="status"><span className="spinner" />正在加载详情…</div>
              ) : (
                <ProductDetail key={detail.id} product={detail} onDelete={() => void removeCollection(detail)} deleting={deletingId !== null} deleteError={deleteError} onDraftDirtyChange={updateDraftDirty} onRegisterDraftSave={registerInboxSave} onRequestLeave={requestLeave} approving={approving} openProduct={id=>openOwnProduct(id,()=>true)} />
              )}
            </section>
          )}
        </div>
        </>}
        </>}
      </main>
      </DesktopToolbar>
      </div>
      {leaveDialogOpen && <div className="workbench-guard-backdrop">
        <section className="workbench-guard-dialog" role="dialog" aria-modal="true" aria-labelledby="workbench-guard-title">
          <h2 id="workbench-guard-title">{closeFailureAvailable ? "窗口关闭未完成" : leaveGuard.hasPending() ? "当前有未保存的修改" : "操作未完成"}</h2>
          <p>{closeFailureAvailable
            ? "窗口未能正常关闭。你可以重试、返回应用，或在二次确认后强制关闭。"
            : leaveGuard.hasPending()
              ? "先保存再继续，或放弃本次修改。取消会留在当前页面。"
              : "目标操作未能完成，当前页面和修改均已保留。"}</p>
          {leaveError && <p className="workbench-guard-error" role="alert">{leaveError}</p>}
          <div className="workbench-guard-actions">
            {closeFailureAvailable ? (forceCloseConfirm ? <>
              <p role="alert">强制关闭会立即结束桌面窗口，可能丢失所有尚未保存的修改。确认继续？</p>
              <button type="button" className="workbench-guard-save" onClick={confirmForceClose}>确认强制关闭</button>
              <button type="button" onClick={() => setForceCloseConfirm(false)}>返回</button>
            </> : <>
              <button type="button" className="workbench-guard-save" onClick={retryWindowClose} disabled={destroyPending}>
                {destroyPending ? "关闭请求仍在等待…" : "重试关闭"}
              </button>
              <button type="button" onClick={() => setForceCloseConfirm(true)}>强制关闭…</button>
              <button type="button" onClick={cancelPendingLeave} disabled={destroyPending}>返回应用</button>
            </>) : <>
              {leaveGuard.hasPending() && <>
                <button type="button" className="workbench-guard-save" onClick={() => void saveAndLeave()} disabled={leaveBusy || approving}>
                  {leaveBusy ? "正在保存…" : "保存并继续"}
                </button>
                <button type="button" onClick={() => finishPendingLeave(false)} disabled={leaveBusy || approving}>放弃修改</button>
              </>}
              <button type="button" onClick={cancelPendingLeave} disabled={leaveBusy}>取消</button>
            </>}
          </div>
        </section>
      </div>}
      {service === "offline" && <ConnectionAlert key="service"
        title="服务连接异常" message="暂时无法连接 UNA Seller 服务，请检查网络后重试。"
        actionLabel="重新检查" onAction={() => { setService("checking"); setHealthRefresh(n => n + 1); return true; }} />}
      {storeHealth.status === "attention" && <ConnectionAlert key="store"
        hidden={service !== "online" || (settings && settingsSection === "stores")}
        title="店铺连接需要检查" message={storeHealth.message}
        actionLabel="店铺管理" onAction={() => {
          openStoreSettings(); return true;
        }} />}
    </div>
  );
}

function AuthenticatedWorkspace(props: Omit<ComponentProps<typeof CollectionWorkspace>, "feedbackSound" | "setFeedbackSound">) {
  useCloudTitlePreference(props.accountId);
  const [sound, setSound] = useState(false);
  const [feedback] = useState(() => createFeedback(renderOperationFeedback));
  useLayoutEffect(() => () => feedback.clear(), [feedback]);
  return <OperationFeedbackContext.Provider value={feedback}>
    <StoreSitePreferences key={props.accountId}>
      <CollectionWorkspace {...props} feedbackSound={sound} setFeedbackSound={setSound} />
    </StoreSitePreferences>
  </OperationFeedbackContext.Provider>;
}

export default function App() {
  const [session, setSession] = useState<AuthSession | null>(null);
  const [restoring, setRestoring] = useState(true);
  const [loginNotice, setLoginNotice] = useState("");
  const activity = useRef({ syncs: 0, installing: false });
  const [syncCount, setSyncCount] = useState(0);
  const updates = useDesktopUpdates(activity);

  function beginSync() {
    if (activity.current.installing) return;
    setSyncCount(++activity.current.syncs);
    return () => setSyncCount(--activity.current.syncs);
  }

  useEffect(() => {
    let active = true;
    const sessionLost = () => { if (active) { setLoginNotice("登录状态已失效，请重新登录"); setSession(null); } };
    window.addEventListener("una-seller:auth-lost", sessionLost);
    void restoreSession().then((saved) => {
      if (active) setSession(saved);
    }).finally(() => {
      if (active) setRestoring(false);
    });
    return () => {
      active = false;
      window.removeEventListener("una-seller:auth-lost", sessionLost);
    };
  }, []);

  if (restoring) {
    return <div className="login-page"><div className="loading-state" role="status"><span className="spinner" />正在恢复登录…</div></div>;
  }
  if (!session) return <Login notice={loginNotice} onSignedIn={next => { setLoginNotice(""); setSession(next); }} />;
  return <PublicationOwner.Provider value={session.user.id}><AuthenticatedWorkspace key={session.user.id} accountId={session.user.id} email={session.user.email}
    onPasswordChanged={() => setLoginNotice("密码修改成功。为保护账号，请用新密码重新登录。")}
    updates={updates} beginSync={beginSync} syncCount={syncCount} onLogout={() => {
    setSession(null);
    void signOut();
  }} /></PublicationOwner.Provider>;
}
