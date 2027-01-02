import { useState } from "react";
import { Button } from "./ui";
import { defaultProductShortcuts, readProductShortcuts, saveProductShortcuts, shortcutActions, shortcutKeys,
  validProductShortcuts, type ProductShortcutAction } from "./productEditorShortcuts";

const labels:Record<ProductShortcutAction,string> = {basic:"基础与类目属性",images:"图片管理",variants:"SKU 变体",save:"保存产品",translate:"翻译详情"};
export default function ProductShortcutSettings({owner}:{owner:string}){
  const [saved,setSaved]=useState(()=>readProductShortcuts(owner));
  const [draft,setDraft]=useState(saved);
  const [message,setMessage]=useState("");
  const [failed,setFailed]=useState(false);
  const valid=validProductShortcuts(draft);
  const changed=shortcutActions.some(action=>draft[action]!==saved[action]);
  return <section className="detail-section" aria-label="产品箱快捷键">
    <h2>产品箱快捷键</h2>
    <p className="listing-fields-note">仅在产品箱商品详情中生效，保存在本机当前账号。输入框继续使用 Tab / Shift+Tab 切换；快捷键不可重复。</p>
    <div className="listing-field-grid">{shortcutActions.map(action=><label className="listing-field" key={action}>{labels[action]}
      <select value={draft[action]} onChange={event=>{setDraft(current=>({...current,[action]:event.target.value}));setMessage("");setFailed(false);}}>
        {shortcutKeys.map(key=><option key={key} value={key}>{key}</option>)}
      </select>
    </label>)}</div>
    {!valid&&<p role="alert">快捷键重复，请为各操作分配不同按键。</p>}
    {message&&<p role={failed?"alert":"status"}>{message}</p>}
    <div className="detail-actions">
      <Button variant="secondary" onClick={()=>{setDraft({...defaultProductShortcuts});setMessage("");setFailed(false);}}>恢复默认</Button>
      <Button disabled={!owner||!changed||!valid} onClick={()=>{
        try{saveProductShortcuts(owner,draft);setSaved({...draft});setFailed(false);setMessage("快捷键已保存到本机。");}
        catch{setFailed(true);setMessage("未能保存快捷键，请核对本机存储权限。");}
      }}>保存快捷键</Button>
    </div>
  </section>;
}
