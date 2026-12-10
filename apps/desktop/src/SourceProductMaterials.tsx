import { useId } from "react";
import { Button } from "./ui";
import { useOperationFeedback } from "./operationFeedbackContext";

// An editable item keeps a heading for assistive technology without repeating
// the visible title field. Converted items show the source title once.
export function SourceProductHeading({title,converted}:{title:string;converted:boolean}) {
  return <h2 className={converted ? undefined : "una-visually-hidden"}>{title}</h2>;
}

// Keep the original source snapshot read-only and collapsed by default.
// The editable working draft is a separate copy and never writes back here.
export default function SourceProductMaterials({title,description,points,showTitle=true}:{
  title:string;description:string|null;points:readonly string[];showTitle?:boolean;
}) {
  const scope=useId();
  const feedback=useOperationFeedback();
  const hasTitle=showTitle&&!!title.trim();
  const hasDescription=!!description?.trim();
  const hasPoints=points.some(text=>text.trim());
  if(!hasTitle&&!hasDescription&&!hasPoints)return null;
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
    <summary>查看原始采集资料（只读）</summary>
    {hasTitle&&<section className="source-material-section">
      <div className="source-material-heading"><h3>原始标题</h3>
        <Button variant="ghost" size="compact" aria-label="复制原始来源标题" onClick={()=>void copy(title,"原始来源标题")}>复制</Button>
      </div>
      <p className="source-material-text">{title}</p>
    </section>}
    {hasDescription&&<section className="source-material-section">
      <div className="source-material-heading"><h3>原始描述</h3>
        <Button variant="ghost" size="compact" aria-label="复制原始来源描述" onClick={()=>void copy(description!,"原始来源描述")}>复制</Button>
      </div>
      <p className="source-material-text">{description}</p>
    </section>}
    {hasPoints&&<section className="source-material-section">
      <div className="source-material-heading"><h3>原始亚马逊要点</h3>
        <Button variant="ghost" size="compact" aria-label="复制原始来源要点" onClick={()=>void copy(points.join("\n"),"原始来源要点")}>复制</Button>
      </div>
      <ol className="source-material-points">{points.map((text,index)=><li key={index}>{text}</li>)}</ol>
    </section>}
  </details>;
}
