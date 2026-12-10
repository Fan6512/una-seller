import { useId } from "react";
import { Button } from "./ui";
import { useOperationFeedback } from "./operationFeedbackContext";

// Original source title/description stay available for reference, but the
// editable title and imported bullet points already live in the work draft.
export default function SourceProductMaterials({title,description}:{
  title:string;description:string|null;
}) {
  const scope=useId();
  const feedback=useOperationFeedback();
  const hasTitle=!!title.trim();
  const hasDescription=!!description?.trim();
  if(!hasTitle&&!hasDescription)return null;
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
  </details>;
}
