import { useConfirmation } from "./uiInteractions";
import {useState} from "react";
import {Button} from "./ui";
import {authLifetime} from "./auth";
import {marketplaceSiteLabel} from "./marketplaceLabels";
import {productCharts,ProductRequestError,type ChartCatalog,type ChartDraft,type ChartSelection,type OwnProduct,type SizeChart} from "./ownProducts";

export type ChartState={catalog?:ChartCatalog;selection?:ChartSelection;draft?:ChartDraft;error?:string;notice?:string;unknown?:boolean};
export default function SizeCharts({product,store,storeName,sites,brand,state,change,locked,mutation}:{
  product:OwnProduct;store:string;storeName:string;sites:string[];brand?:string;state:ChartState;
  change:(next:ChartState)=>void;locked:boolean;mutation:(start:boolean)=>boolean;
}){
  const ask = useConfirmation();
  const [pending,setPending]=useState("");
  const [view,setView]=useState("");
  const {catalog,selection,draft}=state;
  const focused=catalog?.charts.find(c=>c.id===(view||selection?.id));
  const selected=catalog?.charts.find(c=>c.id===selection?.id);
  const fields=catalog?.fields??[];
  const multi=(field:ChartCatalog["fields"][number],main?:string)=>
    field.value_type==="list"&&field.tags?.includes("multivalued")&&field.id!==main&&field.id!=="SIZE";
  const valueText=(v:{id?:string;name:string})=>v.name||v.id;
  const title=(c:SizeChart)=>c.names?.CBT||Object.values(c.names??{})[0]||c.id;
  const variants=product.listing_fields.variants;
  const items=variants?.length?variants.map(v=>({key:v.variant_id??"",sku:v.seller_sku})):[{key:"single",sku:product.listing_fields.seller_sku}];
  const run=async(create?:ChartDraft)=>{
    if(locked||pending||create&&state.unknown)return;
    if(create&&!await ask("确认向 "+storeName+"（"+sites.map(marketplaceSiteLabel).join("、")+"）上传新尺码表「"+create.name+"」？", "上传尺码表"))return;
    if(!mutation(true))return;
    setPending(create?"上传中…":"同步中…");
    const life=authLifetime();
    try{
      const result=await productCharts(product.id,AbortSignal.any([life,AbortSignal.timeout(45000)]),
        {expected_revision:product.revision,store_id:store,sites,brand_override:brand,create});
      if(life.aborted)return;
      if(create&&!result.created)throw Error("未收到尺码表编号");
      const current=result.charts.find(c=>c.id===selection?.id);
      const valid=current&&Object.values(selection?.rows??{}).every(id=>current.rows?.some(r=>r.id===id));
      setView("");
      change({catalog:result,selection:valid?selection:undefined,draft:create?undefined:draft,
        notice:create?"已收到尺码表编号 "+result.created+"，请手动同步后选择。":selection&&!valid?"原选择已失效，请重新选择。":"已同步 "+result.charts.length+" 张尺码表"});
    }catch(e){
      if(life.aborted)return;
      const unknown=!!create&&(!(e instanceof ProductRequestError)||![400,403,404,409,422].includes(e.status));
      change({...state,error:unknown?"上传结果待核实，请先同步，勿重复上传。":e instanceof Error?e.message:"操作失败",notice:"",unknown:state.unknown||unknown});
    }finally{setPending("");mutation(false);}
  };
  const start=(source?:SizeChart)=>{
    const rows=source?.rows?.map(row=>{
      const result:ChartDraft["rows"][number]={};
      for(const field of fields){
        const values=row.attributes?.find(a=>a.id===field.id)?.values??[];
        if(multi(field,source?.main_attribute_id)){
          result[field.id]=values.map(v=>{
            if(v.id)return v.id;
            const options=field.values?.filter(option=>option.id&&option.name===v.name);
            return options?.length===1?(options[0].id??v.name):v.name;
          });
          continue;
        }
        const [v]=values;
        if(!v||values.length!==1)continue;
        result[field.id]=field.value_type==="list"?v.id??"":v.struct?
          v.struct.unit===field.default_unit_id?String(v.struct.number):"":v.name;
      }
      return result;
    });
    change({...state,error:state.unknown?state.error:"",notice:source?"仅复制当前规格可编辑的列，请核对单位和各行内容。":"",
      draft:{name:"",main:source?.main_attribute_id??"",measure:source?.measure_type??"",rows:rows?.length?rows:[{}]}});
  };
  const modes=["BODY_MEASURE","CLOTHING_MEASURE"].filter(m=>fields.some(f=>f.tags?.includes(m)));
  const columns=fields.filter(f=>!modes.some(m=>f.tags?.includes(m))||draft?.measure==="MIXED_MEASURE"||f.tags?.includes(draft?.measure??""));
  const update=(patch:Partial<ChartDraft>)=>{if(draft)change({...state,draft:{...draft,...patch},error:state.unknown?state.error:""});};
  return <fieldset className="up-charts" disabled={locked||!!pending}>
    <legend>尺码表 · 手动选择</legend>
    <div className="up-actions">
      <Button variant="secondary" onClick={()=>void run()}>同步店铺尺码表</Button>
      {catalog&&<Button variant="secondary" disabled={!!draft||!!catalog.creation_issue} onClick={()=>start()}>新建尺码表</Button>}
      {selection&&<Button variant="ghost" onClick={()=>change({...state,selection:undefined})}>取消选表</Button>}
    </div>
    {pending?<p role="status">{pending}</p>:state.error?<p role="alert">{state.error}</p>:state.notice&&<p role="status">{state.notice}</p>}
    {catalog&&<>
      {focused&&(!focused.rows?.length||!focused.main_attribute_id)&&<p role="alert">此表缺少主尺码或尺码行，暂不能选用。</p>}
      {catalog.creation_issue&&<p role="alert">{catalog.creation_issue}</p>}
      <p>{[catalog.domain,...(catalog.headers??[]).map(a=>a.id+" "+(a.values[0]?.name??""))].filter(Boolean).join(" · ")}</p>
      <label>查看尺码表<select aria-label="查看尺码表" value={focused?.id??""} onChange={e=>setView(e.target.value)}>
        <option value="" disabled>请选择要查看的尺码表</option>
        {catalog.charts.map(c=><option key={c.id} value={c.id}>{title(c)} · {c.type==="SPECIFIC"?"店铺":"品牌"} · {c.id}</option>)}
      </select></label>
      {focused&&<>
        <p>主尺码 {[focused.main_attribute_id,focused.measure_type,...(focused.attributes??[]).map(a=>a.values?.map(valueText).join(" / "))].filter(Boolean).join(" · ")}</p>
        <div className="up-chart-scroll"><table><thead><tr><th>尺码行</th><th>适用站点</th><th>属性与测量值</th></tr></thead>
          <tbody>{focused.rows?.map(row=><tr key={row.id}><td>{row.id}</td><td>{row.sites?.join("、")}</td>
            <td>{row.attributes?.map(a=>a.id+" "+a.values?.map(valueText).join(" / ")).join(" · ")}</td></tr>)}</tbody>
        </table></div>
        <div className="up-actions">
          <Button variant="secondary" disabled={!focused.main_attribute_id||!focused.rows?.length||focused===selected} onClick={()=>change({...state,selection:{id:focused.id,rows:{}},notice:""})}>使用此表</Button>
          <Button variant="secondary" disabled={!!draft||!!catalog.creation_issue||!focused.rows?.length} onClick={()=>start(focused)}>复制新建</Button>
        </div>
      </>}
      {selected&&selection&&<>
        <strong>已选 · {title(selected)}（{selected.id}）</strong>
        {items.map(({key,sku},i)=><label key={key||i}>{sku||"规格 "+(i+1)}
          <select aria-label={"尺码行 "+sku} value={selection.rows[key]??""} disabled={!key}
            onChange={e=>change({...state,selection:{id:selected.id,rows:{...selection.rows,[key]:e.target.value}}})}>
            <option value="">手动选择尺码行</option>
            {selected.rows.map(r=>{
              const size=r.attributes?.find(a=>a.id==="SIZE")?.values?.map(valueText).join(" / ");
              const equivalents=r.attributes?.find(a=>a.id==="FILTRABLE_SIZE")?.values?.map(valueText).join(" / ");
              return <option key={r.id} value={r.id} disabled={!!r.sites?.length&&sites.some(s=>!r.sites?.includes(s))}>
                {size}{equivalents?"（"+equivalents+"）":""} · {r.id}
              </option>;
            })}
          </select>
        </label>)}
      </>}
      {draft&&<>
        <h4>新建店铺尺码表</h4>
        <label>名称<input aria-label="尺码表名称" maxLength={60} value={draft.name} onChange={e=>update({name:e.target.value})}/></label>
        <div className="up-rule-pair">
          <label>测量方式<select aria-label="测量方式" value={draft.measure} onChange={e=>update({measure:e.target.value})}>
            <option value="">请选择</option>
            {(!modes.length||modes.includes("BODY_MEASURE"))&&<option value="BODY_MEASURE">身体尺寸</option>}
            {modes.includes("CLOTHING_MEASURE")&&<option value="CLOTHING_MEASURE">成衣尺寸</option>}
            {modes.length===2&&<option value="MIXED_MEASURE">混合尺寸</option>}
          </select></label>
          <label>主尺码<select aria-label="主尺码" value={draft.main} onChange={e=>update({main:e.target.value})}>
            <option value="">请选择</option>
            {columns.filter(f=>f.tags?.includes("main_attribute_candidate")).map(f=><option key={f.id} value={f.id}>{f.name||f.id}</option>)}
          </select></label>
        </div>
        <div className="up-chart-scroll"><table><thead><tr>{columns.map(f=><th key={f.id}>{f.name||f.id} {f.default_unit_id}{multi(f,draft.main)?"（可多选）":""}{f.tags?.includes("required")||f.id===draft.main||f.id==="SIZE"?" *":""}</th>)}<th>操作</th></tr></thead>
          <tbody>{draft.rows.map((row,i)=><tr key={i}>{columns.map(f=>{
            const label=f.id+" "+(i+1);
            const cell=row[f.id]??"";
            const setCell=(value:string|string[])=>update({rows:draft.rows.map((r,j)=>j===i?{...r,[f.id]:value}:r)});
            if(multi(f,draft.main)){
              const values=Array.isArray(cell)?cell:cell?[cell]:[];
              return <td key={f.id}><select multiple size={4} aria-label={label} value={values}
                onChange={e=>setCell(Array.from(e.currentTarget.selectedOptions,o=>o.value))}>
                {values.filter(id=>!f.values?.some(v=>v.id===id)).map(id=><option key={id} value={id}>{id}（已失效）</option>)}
                {f.values?.map(v=><option key={v.id} value={v.id}>{valueText(v)}</option>)}
              </select></td>;
            }
            const props={"aria-label":label,value:Array.isArray(cell)?cell.join(" / "):cell,onChange:(e:React.ChangeEvent<HTMLInputElement|HTMLSelectElement>)=>setCell(e.target.value)};
            return <td key={f.id}>{f.value_type==="list"?<select {...props}><option value="">请选择</option>
              {f.values?.map(v=><option key={v.id} value={v.id}>{v.name}</option>)}</select>:<input {...props}/>}</td>;
          })}<td><Button variant="ghost" disabled={draft.rows.length===1} onClick={()=>update({rows:draft.rows.filter((_,j)=>i!==j)})}>移除</Button></td></tr>)}</tbody>
        </table></div>
        <div className="up-actions">
          <Button variant="secondary" disabled={catalog.limit>0&&draft.rows.length>=catalog.limit} onClick={()=>update({rows:[...draft.rows,{}]})}>增加尺码行</Button>
          <Button variant="ghost" onClick={()=>change({...state,draft:undefined})}>取消新建</Button>
          <Button variant="secondary" disabled={!!catalog.creation_issue||state.unknown||!draft.name.trim()||!draft.main||!draft.measure||!sites.length}
            onClick={()=>void run({...draft,rows:draft.rows.map(row=>Object.fromEntries(columns.map(f=>[f.id,row[f.id]??""])))})}>上传到店铺</Button>
        </div>
        {!sites.length&&<p>请先勾选上传站点。</p>}
      </>}
    </>}
  </fieldset>;
}
