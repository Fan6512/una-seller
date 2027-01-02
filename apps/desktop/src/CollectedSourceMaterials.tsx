import { useState } from "react";
import { Button } from "./ui";
import type { CollectedSourceMaterials as Materials } from "./ownProducts";

export default function CollectedSourceMaterials({materials}:{materials?:Materials}) {
  const [copyStatus,setCopyStatus]=useState("");
  if (!materials || (materials.provenance!=="promotion_snapshot"&&materials.provenance!=="current_source")) return null;
  const description=typeof materials.description==="string"&&materials.description.trim()?materials.description:null;
  const points=Array.isArray(materials.bullet_points)?materials.bullet_points.filter(point=>typeof point==="string"&&point.trim()):[];
  if(!description&&!points.length)return null;
  const current=materials.provenance==="current_source";
  async function copy(text:string,label:string){
    try{
      await navigator.clipboard.writeText(text);
      setCopyStatus("已复制"+label);
    }catch{
      setCopyStatus("复制未完成，请手动选择文本");
    }
  }
  return <details className="collected-source-materials">
    <summary>{current?"当前采集来源资料":"原始采集资料"}<small>只读</small></summary>
    {current&&<p className="collected-source-note">历史商品未保存转入时快照；以下为当前采集来源原文。</p>}
    {description&&<section className="collected-source-section">
      <div className="collected-source-heading"><h3>{current?"来源描述":"原始描述"}</h3>
        <Button variant="ghost" size="compact" aria-label="复制采集来源描述" onClick={()=>void copy(description,"采集来源描述")}>复制</Button>
      </div>
      <p className="collected-source-text">{description}</p>
    </section>}
    {!!points.length&&<section className="collected-source-section">
      <div className="collected-source-heading"><h3>{current?"来源采集要点":"原始采集要点"}</h3>
        <Button variant="ghost" size="compact" aria-label="复制采集来源要点" onClick={()=>void copy(points.join("\n"),"采集来源要点")}>复制</Button>
      </div>
      <ol className="collected-source-text">{points.map((point,index)=><li key={index}>{point}</li>)}</ol>
    </section>}
    <p className="collected-source-copy-status" role="status" hidden={!copyStatus}>{copyStatus}</p>
  </details>;
}
