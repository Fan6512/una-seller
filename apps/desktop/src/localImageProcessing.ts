// The crop and background editors share one physical decode, segment or encode per WebView.
// Result invalidation belongs to the UI; it never releases the native operation's slot.
let operation: symbol|null = null;
const listeners = new Set<() => void>();
export const imageProcessing = () => operation!==null;
export function subscribeImageProcessing(listener: () => void) {
  listeners.add(listener); return () => { listeners.delete(listener); };
}
function notifyImageProcessing() { listeners.forEach(listener=>listener()); }
export async function runImageProcessing<T>(work:()=>Promise<T>):Promise<T> {
  if(operation!==null) throw Error("上一次图片处理尚未结束，请稍后重试。");
  const token=Symbol();operation=token;
  try { notifyImageProcessing();return await work(); }
  finally { if(operation===token){operation=null;notifyImageProcessing();} }
}
