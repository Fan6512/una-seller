import { useId } from "react";
import { Button } from "./ui";
import { useOperationFeedback } from "./operationFeedbackContext";

export default function SourceProductMaterials({description,points}:{
  description:string|null;points:readonly string[];
}) {
  const scope=useId();
  const feedback=useOperationFeedback();
  const hasDescription=!!description?.trim();
  const hasPoints=points.some(text=>text.trim());
  if(!hasDescription&&!hasPoints)return null;
  const copy=async(text:string,label:string)=>{
    const finish=feedback.notify({scope,key:"source-material-copy"});
    try {
      await navigator.clipboard.writeText(text);
      finish("success","已复制"+label);
    } catch {
      finish("warning","复制未完成，请手动选择文本");
    }
  };
  return <details className="source-product-materials">
    <summary>来源商品资料</summary>
    {hasDescription&&<section className="source-material-section">
      <div className="source-material-heading"><h3>商品描述</h3>
        <Button variant="ghost" size="compact" aria-label="复制来源商品描述" onClick={()=>void copy(description!,"来源商品描述")}>复制</Button>
      </div>
      <p className="source-material-text">{description}</p>
    </section>}
    {hasPoints&&<section className="source-material-section">
      <div className="source-material-heading"><h3>商品卖点</h3>
        <Button variant="ghost" size="compact" aria-label="复制来源商品卖点" onClick={()=>void copy(points.join("\n"),"来源商品卖点")}>复制</Button>
      </div>
      <ol className="source-material-points">{points.map((text,index)=><li key={index}>{text}</li>)}</ol>
    </section>}
  </details>;
}
