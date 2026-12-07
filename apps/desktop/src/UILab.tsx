import { useRef, useState } from "react";
import { createRoot } from "react-dom/client";
import Icon, { iconNames } from "./Icon";
import { Badge, Button, Checkbox, Field, Input, NumberInput, Select, Switch } from "./ui";
import { MotionValue } from "./motion";
import { Dialog, IconButton, SegmentedControl, Tabs, Tooltip } from "./uiInteractions";
import DesktopSidebar, { desktopSections, isNarrowDesktopWidth, type DesktopSection } from "./DesktopSidebar";
import DesktopToolbar, { DesktopToolbarScope, revealToolbarFocus } from "./DesktopToolbar";
import "./desktopShell.css";
import "./styles.css";
import "./uiLab.css";
import "./motion.css";

export function UILab() {
  const [width, setWidth] = useState(960);
  const [title, setTitle] = useState("虚构商品 · 工具收纳袋");
  const [cost, setCost] = useState("16.80");
  const [site, setSite] = useState("MX");
  const [sku, setSku] = useState("");
  const [selected, setSelected] = useState([true, false, false]);
  const selectedCount = selected.filter(Boolean).length;
  const allSelected = selectedCount === selected.length;
  const mixed = selectedCount > 0 && !allSelected;
  const [enabled, setEnabled] = useState(true);
  const [count, setCount] = useState(12);
  const [notice, setNotice] = useState("");
  return <main className="una-lab app-shell">
    <header><h1>UNA UI Lab</h1><p>开发专用 · 全部为虚构示例，不读取账号、商品或平台 API。</p></header>
    <section>
      <h2>语义 Token</h2>
      <div className="una-lab-row">
        {["canvas", "surface", "text", "muted", "primary", "accent", "selection", "hover"].map(name =>
          <div key={name} className="una-lab-swatch"><span style={{background: "var(--ui-" + name + ")"}} />{name}</div>)}
      </div>
      <div className="una-lab-row">
        <Badge>中性</Badge><Badge tone="success">成功</Badge><Badge tone="progress">处理中</Badge>
        <Badge tone="warning">待办</Badge><Badge tone="danger">异常</Badge><Badge tone="ai">AI</Badge>
      </div>
    </section>
    <section>
      <h2>控件与容器</h2>
      <label>预览宽度 {width}px <input type="range" min="280" max="960" step="10" value={width}
        onChange={e => setWidth(Number(e.target.value))}/></label>
      <div className="una-lab-preview" style={{width}}>
        <div className="una-lab-row">
          <Button onClick={() => setNotice("仅更新本地示例状态")}>保存示例</Button>
          <Button variant="secondary" onClick={() => setNotice("次要操作示例")}>次要操作</Button><Button variant="outline" onClick={() => setNotice("描边操作示例")}>描边</Button>
          <Button variant="ghost" onClick={() => setNotice("轻量操作示例")}>轻量</Button><Button variant="destructive" onClick={() => setNotice("危险操作样式示例，未删除数据")}>删除示例</Button>
          <Button disabled>保存示例</Button><Button loading>保存示例</Button>
          <Button variant="outline" loading>描边示例</Button>
        </div>
        <div className="una-lab-row">
          <Button size="compact" onClick={() => setNotice("紧凑尺寸示例")}><Icon name="refresh" size={14}/>紧凑</Button>
          <Button size="standard" variant="outline" onClick={() => setNotice("标准尺寸示例")}>标准</Button>
          <Button size="important" onClick={() => setNotice("重要尺寸示例")}>重要</Button>
        </div>
        <p role="status">{notice || "使用 Tab、Shift+Tab 检查键盘焦点。"}</p>
        <form onSubmit={e => {e.preventDefault(); setNotice("仅在 UI Lab 内确认示例");}}>
          <div className="una-lab-grid">
            <Field label="商品标题" required hint="虚构商品，可直接编辑">
              {binding => <Input {...binding} value={title} onChange={e => setTitle(e.target.value)}/>}
            </Field>
            <Field label="采购成本" unit="CNY" hint="透传浏览器提供的数值字符串，不自动计算价格">
              {binding => <NumberInput {...binding} value={cost} min={0} onChange={e => setCost(e.target.value)}/>}
            </Field>
            <Field label="站点">
              {binding => <Select {...binding} value={site} onChange={e => setSite(e.target.value)}>
                <option value="MX">墨西哥</option><option value="BR">巴西</option>
              </Select>}
            </Field>
            <Field label="商品编码" error={sku.trim() ? undefined : "请输入有效编码"} required>
              {binding => <Input {...binding} placeholder="示例错误状态" value={sku} onChange={e => setSku(e.target.value)}/>}
            </Field>
            <Field label="只读数据">{binding => <Input {...binding} value="DEMO-001" readOnly/>}</Field>
            <Field label="禁用数据">{binding => <Input {...binding} value="不可编辑" disabled readOnly/>}</Field>
          </div>
          <div className="una-lab-row">
            <Checkbox label={"全选商品（" + selectedCount + "/" + selected.length + "）"}
              checked={allSelected} indeterminate={mixed}
              onChange={e => { const checked = e.currentTarget.checked; setSelected(old => old.map(() => checked)); }}/>
            {["工具收纳袋", "家用收纳盒", "便携工具包"].map((name, index) =>
              <Checkbox key={name} label={name} checked={selected[index]}
                onChange={e => { const checked = e.currentTarget.checked; setSelected(old => old.map((value, i) => i === index ? checked : value)); }}/>)}
            <Checkbox label="不可选" disabled checked readOnly/>
            <Switch label="示例开关" checked={enabled} onChange={e => setEnabled(e.target.checked)}/>
            <Switch label="禁用开关" disabled checked readOnly/>
          </div>
          <Button type="submit">确认示例</Button>
        </form>
      </div>
    </section>
    <InteractionExamples />
    <ShellExamples />
    <section><h2>线性图标</h2><div className="una-lab-icon-list">
      {iconNames.map(name => <div className="una-lab-icon" key={name}><Icon name={name} size={24}/><small>{name}</small></div>)}
    </div></section>
    <section><h2>动效与真实数值</h2><div className="una-lab-row">
      <MotionValue value={count}/><Button variant="outline" onClick={() => setCount(v => v + 1)}>更新示例数值</Button>
      <span>系统减少动效设置仍有效。</span>
    </div></section>
  </main>;
}

// Standalone dev-server entry, never imported by main.tsx or configured as a build input.
if (import.meta.env.DEV) createRoot(document.getElementById("root")!).render(<UILab/>);

function InteractionExamples() {
  const [tab, setTab] = useState("basic");
  const [skuAllowed, setSkuAllowed] = useState(true);
  const [allUnavailable, setAllUnavailable] = useState(false);
  const [view, setView] = useState("list");
  const [draft, setDraft] = useState("未保存的示例标题");
  const [open, setOpen] = useState(false);
  const [blocked, setBlocked] = useState(false);
  const [closeError, setCloseError] = useState("");
  const [notice, setNotice] = useState("");
  const cancelRef = useRef<HTMLButtonElement>(null);
  const triggerRef = useRef<HTMLButtonElement>(null);
  return <section>
    <h2>交互组件与键盘</h2>
    <div className="una-lab-row">
      <IconButton icon="refresh" label="刷新示例" tooltip="仅刷新本地示例" onClick={() => setNotice("示例已刷新")} />
      <IconButton icon="image" label="查看图片" variant="outline" onClick={() => setNotice("查看图片示例")} />
      <IconButton icon="close" label="删除示例" variant="destructive" onClick={() => setNotice("仅危险操作样式示例")} />
      <IconButton icon="refresh" label="加载示例" loading />
      <IconButton icon="settings" label="不可用设置" disabled tooltip="当前示例不可用" />
    </div>
    <p>悬停或键盘聚焦显示短提示，Esc 关闭；方向键移动 Tab 焦点，Enter/Space 激活。</p>
    <div className="una-lab-row">
      <Checkbox label="允许访问 SKU" checked={skuAllowed} onChange={e => setSkuAllowed(e.currentTarget.checked)}/>
      <Checkbox label="所有分区不可用" checked={allUnavailable} onChange={e => setAllUnavailable(e.currentTarget.checked)}/>
      <Button variant="outline" onClick={() => setTab("missing")}>模拟过期分区</Button>
      <span id="lab-existing-description">虚构说明</span>
      <Tooltip<HTMLSpanElement> text="通用锚点提示" describedBy="lab-existing-description">{binding => <span {...binding} tabIndex={0}>聚焦查看提示</span>}</Tooltip>
    </div>
    <Tabs label="商品编辑示例" value={tab} onChange={setTab} items={[
      { id: "basic", label: "基础信息", disabled: allUnavailable, panelTabStop: false, panel: <Field label="草稿标题">{binding => <Input {...binding} value={draft} onChange={e => setDraft(e.target.value)}/>}</Field> },
      { id: "images", label: "商品图片", disabled: allUnavailable, panel: <p>虚构图片面板；切回基础信息保留草稿。</p> },
      { id: "sku", label: "SKU", disabled: allUnavailable || !skuAllowed, panel: <p>虚构 SKU 面板。</p> },
      { id: "disabled", label: "不可用", disabled: true, panel: null },
    ]} />
    <SegmentedControl label="预览模式" value={view} onChange={setView} items={[
      { id: "list", label: "列表" }, { id: "grid", label: "图片墙" }, { id: "unavailable", label: "不可用", disabled: true },
    ]} />
    <p>当前视图：{view === "list" ? "列表" : "图片墙"}</p>
    <div className="una-lab-row">
      <Button ref={triggerRef} onClick={() => { setCloseError(""); setOpen(true); }}>打开确认弹窗</Button>
      <Checkbox label="阻止关闭示例" checked={blocked} onChange={e => setBlocked(e.currentTarget.checked)}/>
    </div>
    <Dialog open={open} title="确认删除示例？" description="仅虚构数据，默认焦点落在安全的取消按钮。"
      closeDisabled={blocked} initialFocusRef={cancelRef} returnFocusRef={triggerRef}
      onRequestClose={() => setOpen(false)} onUnavailable={() => { setOpen(false); setNotice("原生模态不可用，未打开"); }}
      onCloseFailure={() => { setOpen(true); setCloseError("原生模态关闭失败，请重试关闭。"); }}>
      <p>使用 Tab / Shift+Tab 检查原生焦点约束，关闭后返回触发按钮。</p>
      <IconButton icon="image" label="弹窗内提示" tooltip="第一次 Esc 关闭提示，再次 Esc 请求关闭弹窗" />
      {closeError && <p role="alert">{closeError}</p>}
      <Checkbox label="阻止关闭示例" checked={blocked} onChange={e => setBlocked(e.currentTarget.checked)}/>
      <div className="una-lab-row">
        <Button ref={cancelRef} variant="outline" disabled={blocked} onClick={() => setOpen(false)}>取消</Button>
        <Button variant="destructive" disabled={blocked} onClick={() => { setNotice("已确认虚构操作"); setOpen(false); }}>确认删除</Button>
      </div>
    </Dialog>
    <p role="status">{notice}</p>
  </section>;
}


// The simulated width is local to this dev-only fixture. Reuse the real
// sidebar and shell CSS, but never persist preview choices or load business data.
export function ShellExamples() {
  const [width, setWidth] = useState(1082);
  const [preferredCollapsed, setPreferredCollapsed] = useState(false);
  const [section, setSection] = useState<DesktopSection>("collections");
  const [page, setPage] = useState<"business" | "account" | "settings">("business");
  const [draft, setDraft] = useState("虚构商品标题");
  const [longContent, setLongContent] = useState(false);
  const [fixtureStore, setFixtureStore] = useState("one");
  const [fixtureSite, setFixtureSite] = useState("MX");
  const [fixtureTask, setFixtureTask] = useState(false);
  const narrow = isNarrowDesktopWidth(width);
  const collapsed = narrow || preferredCollapsed;
  const label = page === "account" ? "个人中心" : page === "settings" ? "设置" :
    desktopSections.find(item => item.id === section)?.label;
  return <section>
    <h2>DS-05A/B 桌面外壳与工具栏</h2>
    <div className="una-lab-row">
      <label>模拟视口 {width}px <input type="range" min="780" max="1440" step="1" value={width}
        onChange={e => setWidth(Number(e.currentTarget.value))}/></label>
      <Button variant="outline" size="compact" onClick={() => setWidth(1000)}>1000px</Button>
      <Button variant="outline" size="compact" onClick={() => setWidth(1001)}>1001px</Button>
      <Checkbox label="长内容 / 吸顶" checked={longContent} onChange={e => setLongContent(e.currentTarget.checked)}/>
      <Checkbox label="模拟任务插槽" checked={fixtureTask} onChange={e => setFixtureTask(e.currentTarget.checked)}/>
    </div>
    <p role="status">{collapsed ? "56px" : "188px"} · {narrow ? "自动折叠" : "宽窗口"} · 手动偏好：{preferredCollapsed ? "折叠" : "展开"}</p>
    <div className="una-lab-shell-scroll">
      <div className="desktop-shell una-lab-shell-preview" style={{width}}
        data-sidebar-collapsed={collapsed} data-window-narrow={narrow}>
        <DesktopSidebar email="fixture@example.invalid" collapsed={collapsed} narrow={narrow}
          onToggle={() => { if (!narrow) setPreferredCollapsed(old => !old); }}
          section={page === "business" ? section : null} accountSelected={page === "account"}
          settingsSelected={page === "settings"} updateAvailable
          onNavigate={id => { setSection(id); setPage("business"); }}
          onAccount={() => setPage("account")} onSettings={() => setPage("settings")}/>
        <div className="desktop-content">
          <DesktopToolbar pageLabel={label ?? "UNA Seller"} onManageStores={() => setPage("settings")}
            task={fixtureTask ? <span className="una-lab-task-fixture" title="虚构长任务名称，仅布局测试">虚构长任务名称 · 仅布局测试</span> : undefined}>
            {page === "business" && section !== "collections" && section !== "afterSales" && <DesktopToolbarScope>
              <label><span>店铺</span><select aria-label="模拟店铺" value={fixtureStore} onChange={e => { setFixtureStore(e.target.value); setFixtureSite("MX"); }}>
                <option value="one">UP · 虚构跨境商品旗舰店长名称测试样例</option><option value="two">全托 · 模拟店铺</option>
              </select></label>
              <label><span>站点</span><select aria-label="模拟站点" value={fixtureSite} onChange={e => setFixtureSite(e.target.value)}>
                <option value="MX">墨西哥 MX</option><option value="BR">巴西 BR</option>
              </select></label>
            </DesktopToolbarScope>}
          <div className="main-content" onFocusCapture={revealToolbarFocus}>
            <h2>{label}</h2>
            <Field label="本地草稿">{binding => <Input {...binding} value={draft} onChange={e => setDraft(e.currentTarget.value)}/>}</Field>
            <p>真实外壳和工具栏组件；选择项仅为本地虚构数据。</p>
            {longContent && <div className="una-lab-shell-long">{Array.from({length: 20}, (_, i) =>
              <p key={i}><Button variant="ghost" size="compact">虚构商品 {i + 1}</Button></p>)}</div>}
          </div>
          </DesktopToolbar>
        </div>
      </div>
    </div>
    <p>模拟宽度可横向滚动查看，预览高度独立于窗口；完整窗口滚动及 DPI 仍需原生验收。</p>
  </section>;
}
