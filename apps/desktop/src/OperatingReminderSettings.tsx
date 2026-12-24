import { useEffect, useState } from "react";
import { authLifetime, getAccessToken, rejectSession } from "./auth";
import { apiBase } from "./collections";
import { listStores, type StoreConnection } from "./stores";
import { Button } from "./ui";

type Rule = { enabled: boolean; hours: number };
type Settings = {
  enabled: boolean; stores: string[]; daily_minute: number; urgent: boolean;
  question: Rule; message: Rule; claim: Rule; claim_deadline_hours: number;
  procurement: Rule; dispatch: Rule;
};
type View = Settings & { available: boolean; key_configured: boolean; needs_rebind: boolean; last_state: string };
const rules = ["question", "message", "claim", "procurement", "dispatch"] as const;
const labels = { question: "售前咨询超过时长", message: "售后本地消息待核对", claim: "索赔待处理超过时长", procurement: "未采购（待核实，暂不推送）", dispatch: "临近发货截止" };

async function request<T>(method: "GET" | "PUT" | "POST", suffix = "", body?: object, signal?: AbortSignal): Promise<T> {
  const life = authLifetime();
  life.throwIfAborted();
  const send = (token: string) => { life.throwIfAborted(); signal?.throwIfAborted(); return fetch(apiBase + "/api/v1/account/operating-reminders" + suffix, {
    method, signal: signal ? AbortSignal.any([life,signal]) : life, cache: "no-store",
    headers: { Authorization: "Bearer " + token, ...(body ? { "Content-Type": "application/json" } : {}) },
    ...(body ? { body: JSON.stringify(body) } : {}),
  }); };
  let res = await send(await getAccessToken());
  life.throwIfAborted();
  if (res.status === 401) {
    const renewed = await getAccessToken(true);
    life.throwIfAborted();
    if (method !== "GET") throw Error("登录已更新，请重新读取设置确认结果，勿重复推送。");
    res = await send(renewed);
    if (res.status === 401) { rejectSession(); throw Error("请重新登录"); }
  }
  life.throwIfAborted();
  if (!res.ok) {
    throw Error(res.status === 429 ? "今日提醒额度已用完" : res.status === 422 ? "店铺、时间或 SendKey 无效" : "经营提醒暂不可用，操作结果待核实");
  }
  return res.json() as Promise<T>;
}
function editable(v: View): Settings {
  return { enabled: v.enabled, stores: v.stores, daily_minute: v.daily_minute, urgent: v.urgent,
    question: v.question, message: v.message, claim: v.claim, claim_deadline_hours: v.claim_deadline_hours, procurement: v.procurement, dispatch: v.dispatch };
}
export default function OperatingReminderSettings() {
  const [view,setView]=useState<View>();
  const [form,setForm]=useState<Settings>();
  const [shops,setShops]=useState<StoreConnection[]>([]);
  const [key,setKey]=useState("");
  const [busy,setBusy]=useState(false);
  const [notice,setNotice]=useState("");
  useEffect(()=>{
    const controller=new AbortController();
    Promise.all([request<View>("GET","",undefined,controller.signal),listStores()]).then(([v,stores])=>{
      if(controller.signal.aborted)return;
      setView(v);setForm(editable(v));setShops(stores.filter(s=>s.status==="connected"&&s.marketplaces_status==="verified"));
    }).catch(()=>{if(!controller.signal.aborted)setNotice("经营提醒设置尚不可用");});
    return ()=>controller.abort();
  },[]);
  function update(patch:Partial<Settings>){setForm(old=>old?{...old,...patch}:old)}
  async function save(remove=false){
    if(!form||busy)return;
    setBusy(true);setNotice("");
    try{
      const v=await request<View>("PUT","",{...form,...(remove?{send_key:""}:key?{send_key:key}:{})});
      setView(v);setForm(editable(v));setKey("");setNotice("已保存云端设置，未发送消息。");
    }catch(e){setNotice(e instanceof Error?e.message:"保存结果待核实");}
    finally{setBusy(false);}
  }
  async function test(){
    if(busy||!window.confirm("确认发送一条微信测试提醒？将占用今日一次推送额度。"))return;
    setBusy(true);setNotice("");
    try{
      const result=await request<{state:string}>("POST","/test");
      setNotice(result.state==="accepted"?"服务商已受理，送达请在微信确认。":result.state==="not_dispatched"?"设置变化，未发送。":result.state==="rejected"?"服务商明确拒绝，请核对配置。":"发送结果待核实，请勿重复测试。");
      setView(await request<View>("GET"));
    }catch(e){setNotice(e instanceof Error?e.message:"推送结果待核实，勿重复发送");}
    finally{setBusy(false);}
  }
  return <article className="account-card">
    <h2>经营提醒</h2>
    <p className="account-help">仅依据云端已同步本地证据，信息可能滞后，不主动读取平台或标记已读。总开关与所选渠道都需开启才能定时发送。新绑定微信请确认渠道已开启。每渠道每天最多五次（含测试及失败，软件限额），普通事项每日汇总，紧急事项单独推送。未采购类暂缺可靠库存发货证据，暂不发送。</p>
    <p className="account-connection" role="status">{!view?"正在读取或暂不可用": view.available?"服务可用":"服务端尚未启用推送"} · {view?.needs_rebind?"SendKey 需重新绑定":view?.key_configured?"SendKey 已加密绑定":"尚未绑定"}</p>
    {notice&&<p className="account-message" role="status">{notice}</p>}
    {form&&view&&<form className="account-form" onSubmit={e=>{e.preventDefault();void save();}}>
      <label>经营提醒<select disabled={busy} value={String(form.enabled)} onChange={e=>update({enabled:e.target.value==="true"})}><option value="false">关闭</option><option value="true">开启</option></select></label>
      <label>每日汇总（北京时间）<input type="time" disabled={busy} required value={String(Math.floor(form.daily_minute/60)).padStart(2,"0")+":"+String(form.daily_minute%60).padStart(2,"0")} onChange={e=>{const [h,m]=e.target.value.split(":").map(Number);update({daily_minute:h*60+m});}}/></label>
      <label>选择店铺（可多选）<select multiple value={form.stores} disabled={busy} onChange={e=>update({stores:Array.from(e.target.selectedOptions,x=>x.value)})}>
        {shops.map(s=><option key={s.id} value={s.id}>{s.display_name||s.nickname||s.id}{s.operations_enabled===false?"（已暂停推送）":""}</option>)}
      </select></label>
      <label>紧急提醒<select disabled={busy} value={String(form.urgent)} onChange={e=>update({urgent:e.target.value==="true"})}><option value="false">关闭</option><option value="true">开启</option></select></label>
      {rules.map(kind=><div key={kind}>
        <label>{labels[kind]}<select disabled={busy} value={String(form[kind].enabled)} onChange={e=>update({[kind]:{...form[kind],enabled:e.target.value==="true"}})}><option value="false">关闭</option><option value="true">开启</option></select></label>
        <label>小时<input type="number" min={1} max={168} value={form[kind].hours} disabled={busy} required onChange={e=>update({[kind]:{...form[kind],hours:Number(e.target.value)}})}/></label>
      </div>)}
      <label>索赔官方截止提前小时<input type="number" min={1} max={168} required disabled={busy} value={form.claim_deadline_hours} onChange={e=>update({claim_deadline_hours:Number(e.target.value)})}/></label>
      <label>Server酱 Turbo SendKey<input type="password" value={key} autoComplete="new-password" disabled={busy} placeholder="留空保留现有密钥" onChange={e=>setKey(e.target.value)}/></label>
      <div className="account-actions">
        <Button type="submit" disabled={busy}>保存经营提醒</Button>
        <Button type="button" variant="outline" disabled={busy||!view.available||!view.key_configured||view.needs_rebind} onClick={()=>void test()}>测试推送</Button>
        <Button type="button" variant="outline" disabled={busy||!view.key_configured} onClick={()=>{if(window.confirm("确定移除已绑定 SendKey？"))void save(true)}}>移除 SendKey</Button>
      </div>
      {view.last_state&&<p className="account-help">最近结果：{view.last_state==="accepted"?"服务商已受理（不代表送达）":view.last_state==="rejected"?"已拒绝":view.last_state==="not_dispatched"?"未发送":"待核实（不自动重发）"}</p>}
    </form>}
    {(["wechat","feishu","wecom"] as const).map(channel=><ReminderChannel key={channel} channel={channel}/>)}
  </article>;
}

type ChannelView={enabled:boolean;configured:boolean;needs_rebind:boolean;available:boolean;last_state:string};
function ReminderChannel({channel}:{channel:"wechat"|"feishu"|"wecom"}){
 const [v,setV]=useState<ChannelView>();const [enabled,setEnabled]=useState(false);const [webhook,setWebhook]=useState("");const [secret,setSecret]=useState("");const [busy,setBusy]=useState(false);const [notice,setNotice]=useState("");
 const path="/channels/"+channel;
 const name=channel==="wechat"?"微信渠道":channel==="feishu"?"飞书群机器人":"企业微信群机器人";
 useEffect(()=>{const c=new AbortController();request<ChannelView>("GET",path,undefined,c.signal).then(row=>{if(!c.signal.aborted){setV(row);setEnabled(row.enabled)}}).catch(()=>{});return()=>c.abort()},[path]);
 async function save(remove=false){if(busy)return;setBusy(true);setNotice("");try{const row=await request<ChannelView>("PUT",path,{enabled,...(remove?{webhook:""}:webhook?{webhook,...(channel==="feishu"?{secret}:{})}:{})});setV(row);setEnabled(row.enabled);setWebhook("");setSecret("");setNotice("已保存，未发送")}catch{setNotice("设置结果待核实")}finally{setBusy(false)}}
 async function test(){if(busy||!window.confirm("确认发送一条测试提醒？将计入该渠道今日额度。"))return;setBusy(true);try{const r=await request<{state:string}>("POST",path+"/test");setNotice(r.state==="accepted"?"服务商已受理，送达请在群内确认":r.state==="rejected"?"服务商拒绝，请核对机器人配置":r.state==="not_dispatched"?"配置发生变化，未发送":"结果未知，请勿重复测试");setV(await request<ChannelView>("GET",path))}catch{setNotice("测试结果待核实，请勿重复发送")}finally{setBusy(false)}}
 return <section aria-label={name}><h3>{name}</h3>{!v?<p className="account-help">渠道暂不可用</p>:<form className="account-form" onSubmit={e=>{e.preventDefault();void save()}}>
 <label>渠道启用<select value={String(enabled)} disabled={busy} onChange={e=>setEnabled(e.target.value==="true")}><option value="false">关闭</option><option value="true">开启</option></select></label>
 {channel!=="wechat"&&<label>官方 Webhook<input type="password" autoComplete="new-password" value={webhook} disabled={busy} placeholder="留空保留绑定" onChange={e=>setWebhook(e.target.value)}/></label>}
 {channel==="feishu"&&<label>签名密钥（选填，换Webhook时设置）<input type="password" autoComplete="new-password" value={secret} disabled={busy} onChange={e=>setSecret(e.target.value)}/></label>}
 <p className="account-help">{v.configured?"已加密绑定":"尚未绑定"} · {v.available?"服务可用":"服务端未启用"} · {v.needs_rebind?"需重新绑定":v.last_state==="unknown"?"上次结果待核实":""}</p>
 <div className="account-actions"><Button type="submit" disabled={busy}>保存{name}</Button>{channel!=="wechat"&&<><Button type="button" variant="outline" disabled={busy||!v.available||!v.configured||v.needs_rebind} onClick={()=>void test()}>测试{name}</Button><Button type="button" variant="outline" disabled={busy||!v.configured} onClick={()=>{if(window.confirm("确认解除机器人绑定？"))void save(true)}}>移除绑定</Button></>}</div>
 <p role="status">{notice}</p></form>}</section>;
}
