import { useState } from "react";
import { reloadTitlePreference,saveTitlePreference,useTitlePreference,type SiteTitleMode } from "./titleModePreference";
import { Button } from "./ui";
import "./accountSettings.css";
import "./titleModeSettings.css";

export default function TitleModeSettingsPage() {
  const snapshot=useTitlePreference();
  const [draft,setDraft]=useState<{epoch:number;mode:SiteTitleMode}|null>(null);
  // Keep the user's choice through saving and an unresolved receipt; only a
  // confirmed new snapshot or account replacement resets this local draft.
  const mode=draft?.epoch===snapshot.confirmedEpoch?draft.mode:snapshot.mode;
  const setMode=(mode:SiteTitleMode)=>setDraft({epoch:snapshot.confirmedEpoch,mode});
  const ready=snapshot.phase==="ready";
  return <section className="account-settings" aria-label="刊登与标题偏好">
    <div className="page-heading">
      <div><h1>刊登与标题偏好</h1><p>选择商品编辑器及准备刊登界面的默认标题方式，不改变店铺的官方刊登模型。</p></div>
    </div>
    <article className="account-card">
      <h2>站点标题处理方式</h2>
      <fieldset className="title-mode-options" disabled={!ready}>
        <legend>选择编辑样式</legend>
        <label className={"title-mode-option"+(mode === "platform_auto" ? " is-selected" : "")}>
          <input type="radio" name="site-title-mode" value="platform_auto"
            checked={mode === "platform_auto"} onChange={() => setMode("platform_auto")} />
          <span>UP 平台自动生成站点标题（仅英文标题与详情）</span>
        </label>
        <p className="title-mode-option-note">商品编辑器仅显示英文 Family Name / 主标题和英文商品详情，隐藏西语、葡语文案及语言标签。</p>
        <label className={"title-mode-option"+(mode === "localized" ? " is-selected" : "")}>
          <input type="radio" name="site-title-mode" value="localized"
            checked={mode === "localized"} onChange={() => setMode("localized")} />
          <span>自定义站点标题（英语 EN / 墨西哥西语 MX / 巴西葡语 BR）</span>
        </label>
        <p className="title-mode-option-note">商品编辑器显示三语标题与详情切换、字符统计与复制功能，保留每个站点的 SEO 文案。</p>
      </fieldset>
      <div>
        <Button type="button" disabled={!ready||(snapshot.revision>0&&mode===snapshot.mode)}
          onClick={()=>void saveTitlePreference(mode)}>{snapshot.phase==="saving"?"保存中…":"保存云端设置"}</Button>
        <Button type="button" disabled={snapshot.phase==="saving"||snapshot.phase==="loading"} onClick={()=>void reloadTitlePreference()}>重新读取</Button>
      </div>
      <p className="account-help" role="status">
        {snapshot.phase==="loading"?"正在读取云端偏好…":snapshot.notice||
          (ready?(snapshot.revision===0?"当前账号尚未保存偏好，默认使用三语模式。":"已读取当前账号云端偏好。"):"正在确认保存结果…")}
      </p>
      <p className="account-help">换电脑登录同一账号后读取已保存的云端偏好。旧版仅保存在本机且无账号归属的选择不会自动迁入，请按需重新选择并保存。切换不覆盖已保存文案，也不是刊登权限或自动刊登开关。</p>
    </article>
  </section>;
}
