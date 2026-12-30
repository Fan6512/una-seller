import type { ProductPublicationRecord } from "./ownProducts";
export const publicationTargetKey=(store:string,site:string)=>store+":"+site;
// Local uncertainty is exact-target evidence, but gates all new creation on
// that store. Other targets or historic rejected records cannot clear it.
export function publicationStoreUncertain(states:Record<string,boolean>,store:string):boolean {
  return Object.entries(states).some(([key,value])=>value&&key.startsWith(store+":"));
}
export function publicationRecordLabel(record:ProductPublicationRecord):string {
  switch(record.state){
    case "success":return "刊登成功（不重复刊登）";
    case "confirmed_not_created":return "确认未创建（须取得新审批）";
    case "submitting":return "正在提交";
    case "not_submitted":return "未提交";
    case "site_failed":return "站点刊登失败";
    case "failed_locked":return "刊登失败（仅可核实，不重发）";
    case "queued":return "排队中";
    case "pending_verify":return "结果待核实（不重发）";
    default:return "结果未知（人工核实，不重发）";
  }
}