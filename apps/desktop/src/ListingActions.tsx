import { useRef, useState } from "react";
import type { Listing } from "./PublishedListingView";
import { securePictureUrl } from "./publishedImageSource";
import { storeRequest } from "./stores";

const actions = {
  pause:"暂停销售", resume:"恢复销售", delete:"删除刊登", stock:"修改库存", net:"修改净回款",
  package:"包装重量和尺寸", pictures:"主图和副图", title:"更新家族标题", description:"更新描述", verify:"核实结果",
};
type Kind = keyof typeof actions;
type Props = {
  store:string; site:string; logistic:string; rows:Listing[]; disabled?:boolean;
  refresh:(completed:string[])=>void;
  draft?:{title:string; description:string};
};
type StockNode = {store_id:string; network_node_id:string; quantity:number};
type Result = {state:string; message?:string; locations?:StockNode[]};
const measurements = {weight_g:"重量（g）",length_cm:"长（cm）",width_cm:"宽（cm）",height_cm:"高（cm）"};

export default function ListingActions({store,site,logistic,rows,disabled,refresh,draft}:Props) {
  const dialog=useRef<HTMLDialogElement>(null);
  const [kind,setKind]=useState<Kind>("pause");
  const [targets,setTargets]=useState<Listing[]>([]);
  const [busy,setBusy]=useState(false);
  const [errors,setErrors]=useState<string[]>([]);
  const [unresolved,setUnresolved]=useState<string[]>([]);
  const pending=unresolved.length>0;
  const [pictures,setPictures]=useState<string[]>([]);
  const [picture,setPicture]=useState("");
  const [nodes,setNodes]=useState<StockNode[]>([]);
  const [nodeIndex,setNodeIndex]=useState("");
  const selectedNode=nodeIndex===""?undefined:nodes[Number(nodeIndex)];
  const item=targets[0];
  const shared=kind==="package"||kind==="pictures"||kind==="stock";
  const impact=shared?"shared":kind==="delete"?"delete":kind==="title"?"family:"+item?.family_id:"item";
  const buttons:Kind[]=draft?["title","description","verify"]:["pause","resume","delete","stock","net","package","pictures","verify"];

  async function open(action:Kind){
    dialog.current?.querySelector("form")?.reset();
    setErrors([]);setUnresolved([]);setKind(action);setTargets(rows);
    setPictures(rows[0]?.pictures?.flatMap(p=>p.id?[p.id]:[])??[]);
    setPicture("");setNodes([]);setNodeIndex("");
    dialog.current?.showModal();
    if(action==="stock"&&logistic!=="cross_docking"){
      setBusy(true);
      try{
        const result=await storeRequest<Result>("/api/v1/stores/"+encodeURIComponent(store)+"/published-listings/"+encodeURIComponent(rows[0].id)+"/action",
          "POST",AbortSignal.timeout(35000),true,JSON.stringify({request_id:crypto.randomUUID(),site,logistic_type:logistic,kind:"stock_nodes"}));
        if(result.state==="verified"&&result.locations?.length)setNodes(result.locations);
        else setErrors([result.message||"没有可更新的卖家库存节点"]);
      }catch{setErrors(["无法核实该变体的库存仓库 / 节点，本次不更新库存。请核对店铺授权后再读取；不会改用其他仓库。"]);}
      finally{setBusy(false);}
    }
  }
  const fileInput=useRef<HTMLInputElement>(null);
  async function upload(){
    const file=fileInput.current?.files?.[0];
    if(!file||!item||busy)return;
    if(file.size>5*1024*1024){setErrors(["已刊登编辑入口单图上限为 5 MiB，请选择较小的图片"]);return;}
    setBusy(true);
    setErrors([]);
    try {
      const image=await new Promise<string>((resolve,reject)=>{
        const reader=new FileReader();
        reader.onerror=reject;
        reader.onload=()=>resolve(String(reader.result).split(",")[1]);
        reader.readAsDataURL(file);
      });
      const result=await storeRequest<Result>("/api/v1/stores/"+encodeURIComponent(store)+"/published-listings/"+encodeURIComponent(item.id)+"/picture",
        "POST",AbortSignal.timeout(35000),true,JSON.stringify({request_id:crypto.randomUUID(),site,logistic_type:logistic,kind:"upload",confirm:"upload",image}));
      const id=result.message;
      if(result.state==="verified"&&id){
        if(!pictures.includes(id))setPictures([...pictures,id]);
        if(fileInput.current)fileInput.current.value="";
      }else setErrors([id||"未获取图片 ID，请核实上传结果"]);
    }catch{setErrors(["上传结果未知，请核实平台图片。尚未修改刊登。"]);}
    finally{setBusy(false);}
  }
  async function submit(data:FormData,verify=false){
    if(busy||!targets.length)return;
    setBusy(true);
    const done:string[]=[],messages:string[]=[];
    const waiting:string[]=[];
    const operation=verify?"verify":kind;
    for(const target of targets){
      if(verify&&!unresolved.includes(target.id)){
        messages.push(...errors.filter(message=>message.startsWith(target.id+" · ")));
        continue;
      }
      const payload={request_id:crypto.randomUUID(),site,logistic_type:logistic,kind:operation,confirm:impact,
        value:operation==="title"?draft?.title:operation==="description"?draft?.description:data.get("value")??undefined,
        package:operation==="package"?Object.fromEntries([...data.entries()].filter(([,v])=>v!=="")):undefined,
        warehouse:operation==="stock"?selectedNode?.store_id:undefined,node:operation==="stock"?selectedNode?.network_node_id:undefined,
        pictures:operation==="pictures"?pictures:undefined,
        original:operation==="pictures"?target.pictures?.map(p=>p.id):undefined};
      try {
        const result=await storeRequest<Result>("/api/v1/stores/"+encodeURIComponent(store)+"/published-listings/"+encodeURIComponent(target.id)+"/action",
          "POST",AbortSignal.timeout(35000),true,JSON.stringify(payload));
        if(result.state==="verified")done.push(target.id);
        if(result.message||result.state!=="verified")messages.push(target.id+" · "+(result.message||"结果未确认"));
        if(result.state==="pending")waiting.push(target.id);
      } catch {
        messages.push(target.id+" · 未能读取提交结果，请先核实，勿重复提交");
        waiting.push(target.id);
      }
    }
    setBusy(false);setUnresolved(waiting);setErrors(messages);
    setTargets(targets.filter(t=>!done.includes(t.id)));
    if(!messages.length)dialog.current?.close();
    if(done.length)refresh(done);
  }

  return <>
    {buttons.map(k=><button key={k} type="button" className="published-light-button"
      disabled={disabled||busy||!rows.length||(rows.length!==1&&!(["pause","resume","delete","verify"] as Kind[]).includes(k))||
        (k==="title"&&(!rows[0]?.family_id||!draft?.title.trim()||draft.title===rows[0]?.title||draft.title===rows[0]?.family_name))||
        (k==="stock"&&logistic==="fulfillment")||
        (k==="net"&&rows[0]?.tags?.includes("dynamic_standard_price"))}
      onClick={()=>open(k)}>{actions[k]}</button>)}
    <dialog ref={dialog} className="listing-action" aria-label={actions[kind]} onKeyDown={e=>e.stopPropagation()}
      onCancel={e=>{if(busy)e.preventDefault();}}>
      <form key={kind+":"+item?.id} onSubmit={e=>{e.preventDefault();void submit(new FormData(e.currentTarget),pending);}}>
        <strong>{actions[kind]} · {site} / {logistic}</strong>
        <div className="listing-action-ids">{targets.map(t=>t.id).join("、")}</div>
        {item&&<fieldset disabled={busy||pending}>
          {kind==="delete"?<p>仅删除本站点已暂停或关闭的刊登。不可撤销，保留产品库及历史订单。</p>:
           kind==="title"?<p>请确认标题不含单个变体的颜色、尺码。此站点家族 {item.family_id} 的所有变体可能同时更名，包含其他分页的商品。</p>:
           shared?<p>影响同一变体{kind==="stock"?(logistic==="cross_docking"?"共用此库存的站点，清零可能暂停销售，补货可能恢复销售":"共用所选库存节点的站点，其他库存节点保持原值"):"的所有站点"}，不修改其他变体。{kind==="package"&&"核实成功后同步修正关联产品库的对应变体。"}</p>:
           kind==="verify"?<p>只查询上次操作结果，不重复发送修改。</p>:<p>仅影响上述站点刊登。</p>}
          {(kind==="title"||kind==="description")&&<div className="listing-action-ids">{draft?.[kind]}</div>}
          {kind==="net"&&<label>净回款（USD）<input name="value" type="number" min="0.01" step="0.01" required/></label>}
          {kind==="stock"&&<>
            {logistic!=="cross_docking"&&<label>仓库 / 节点
              <select required value={nodeIndex} onChange={e=>setNodeIndex(e.target.value)}>
                <option value="">{busy&&!nodes.length?"正在读取节点…":"选择库存节点"}</option>
                {nodes.map((node,i)=><option key={node.store_id+"/"+node.network_node_id} value={i}>{node.store_id} / {node.network_node_id}（库存 {node.quantity}）</option>)}
              </select>
            </label>}
            <label>可用库存<input name="value" type="number" min="0" max="99999999" step="1" required
              key={nodeIndex} defaultValue={selectedNode?.quantity} disabled={logistic!=="cross_docking"&&!selectedNode}/></label>
          </>}
          {kind==="package"&&Object.entries(measurements).map(([key,label])=><label key={key}>{label}
            <input name={key} type="number" placeholder="留空保持原值" min={key==="weight_g"?1:0.01} step={key==="weight_g"?1:0.01}/>
          </label>)}
          {kind==="pictures"&&<>
            <p>首张为主图。可填写平台图片 ID 或上传本机图片。上传后点击保存才会修改刊登。</p>
            <label>JPEG / PNG（此编辑入口 ≤ 5 MiB）<input type="file" ref={fileInput} accept="image/jpeg,image/png"/>
              <button type="button" onClick={()=>void upload()}>上传到美客多</button></label>
            {pictures.map((id,i)=><div className="listing-picture" key={id}>
              {securePictureUrl(item.pictures?.find(p=>p.id===id))&&<img alt="" src={securePictureUrl(item.pictures?.find(p=>p.id===id))}/>}
              <span>{id}</span>
              <button type="button" disabled={!i} onClick={()=>setPictures([id,...pictures.filter(v=>v!==id)])}>设为主图</button>
              <button type="button" onClick={()=>setPictures(pictures.filter(v=>v!==id))}>移除</button>
            </div>)}
            <label>图片 ID<input value={picture} onChange={e=>setPicture(e.target.value)}/>
              <button type="button" disabled={!picture.trim()||pictures.includes(picture.trim())} onClick={()=>{setPictures([...pictures,picture.trim()]);setPicture("");}}>添加</button></label>
          </>}
        </fieldset>}
        {errors.length>0&&<div role="alert" className="published-form-warning">{errors.map(msg=><div key={msg}>{msg}</div>)}</div>}
        <div className="published-draft-actions">
          <button type="button" className="published-light-button" disabled={busy} onClick={()=>dialog.current?.close()}>关闭</button>
          {item&&<button className="published-save-button" disabled={busy||(!pending&&kind==="stock"&&logistic!=="cross_docking"&&!selectedNode)||(!pending&&kind==="pictures"&&(!pictures.length||!!picture.trim()))}>
            {busy?"处理中…":pending||kind==="verify"?"核实结果":kind==="delete"?"确认删除":kind==="pause"||kind==="resume"?"确认"+actions[kind]:"保存并更新平台"}
          </button>}
        </div>
      </form>
    </dialog>
  </>;
}
