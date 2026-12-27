import { storeRequest } from "./stores";
import { copyTaskPayload, type CopyTaskSelection, type CopyTaskStatus } from "./copyTaskModel";

export function getCopyReceipt(selection:CopyTaskSelection, signal:AbortSignal) {
  const query=new URLSearchParams(copyTaskPayload(selection));
  return storeRequest<CopyTaskStatus>("/api/v1/stores/copy-request-receipt?"+query,"GET",signal,false,undefined,
    (_,status)=>status===404?"本次未查到可见回执，可能尚未提交或无权查看；原请求编号已保留。":
      "暂时无法核实回执，不能据此判断是否已提交。原请求编号已保留。");
}

export async function getCopyWorkerReadiness(store:string,signal:AbortSignal) {
  const {state}=await storeRequest<{state:string}>("/api/v1/stores/copy-worker-readiness?"+new URLSearchParams({store_id:store}),
    "GET",signal,false,undefined,(_,status)=>status===404?"当前店铺不在可核实范围内。":"暂时无法核实复制服务状态。");
  return state==="ready"?"刚刚核实：复制 Worker 的会话和心跳正常；实际提交仍需验证店铺授权。":
    state==="dispatch_pending"?"复制服务有未结清的读取请求，本次没有重发；可继续核实原回执。":
    state==="cooldown"?"复制服务正在冷却，不会在此处重发请求。":
    state==="unready"?"刚刚核实：复制服务当前不能接收新请求。可继续查询已有回执。":"当前没有可验证的复制服务就绪证据。";
}
