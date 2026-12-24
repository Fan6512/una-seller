import { useSyncExternalStore } from "react";

// Account preference only. Never publishing authorization. No global device
// storage: an old unauthenticated localStorage key cannot establish ownership.
export type SiteTitleMode = "platform_auto" | "localized";
export type TitlePreference = {mode: SiteTitleMode; revision: number};
type Snapshot = TitlePreference & {phase: "loading"|"ready"|"saving"|"unconfirmed"|"unavailable"; notice: string; accountEpoch: number; confirmedEpoch: number};
export class TitlePreferenceUnauthorized extends Error {}
type PreferenceIO = {
  read(signal: AbortSignal): Promise<TitlePreference>;
  write(input: TitlePreference,signal: AbortSignal): Promise<TitlePreference>;
};
const initial: Snapshot = {mode:"localized",revision:0,phase:"loading",notice:"",accountEpoch:0,confirmedEpoch:0};
let snapshot = initial;
let epoch = 0;
function resetSnapshot(): Snapshot {return {...initial,accountEpoch:++epoch,confirmedEpoch:epoch};}
let binding: {io:PreferenceIO;controller:AbortController} | undefined;
const listeners = new Set<() => void>();
function update(next: Snapshot) {
  snapshot=next;
  for (const listener of listeners) listener();
}
function valid(value: TitlePreference) {
  return (value?.mode==="platform_auto"||value?.mode==="localized")&&
    Number.isSafeInteger(value.revision)&&value.revision>=0;
}
export function getTitlePreferenceSnapshot(){return snapshot;}
export function getSiteTitleMode(){return snapshot.mode;}
export function subscribeSiteTitleMode(listener:()=>void) {
  listeners.add(listener);
  return ()=>{listeners.delete(listener);};
}
export function useTitlePreference(){return useSyncExternalStore(subscribeSiteTitleMode,getTitlePreferenceSnapshot,()=>initial);}
export function useSiteTitleMode(){return useTitlePreference().mode;}

// Isolated editor previews may choose a mode in memory; not a cloud save.
export function setSiteTitleMode(mode:SiteTitleMode) {
  if(binding|| (mode!=="localized"&&mode!=="platform_auto"))return;
  update({...snapshot,mode});
}
export function bindTitlePreference(io:PreferenceIO) {
  binding?.controller.abort();
  const current={io,controller:new AbortController()};
  binding=current;
  update(resetSnapshot());
  void reloadTitlePreference();
  return ()=>{
    current.controller.abort();
    if(binding===current){binding=undefined;update(resetSnapshot());}
  };
}
export async function reloadTitlePreference() {
  const current=binding;
  if(!current||snapshot.phase==="saving")return;
  // A refresh while loading is permitted only to retry after a prior read.
  update({...snapshot,phase:"loading",notice:""});
  const previous=snapshot;
  try {
    const result=await current.io.read(current.controller.signal);
    if(binding!==current||current.controller.signal.aborted||snapshot!==previous)return;
    if(!valid(result))throw Error("invalid title preference");
    update({...result,phase:"ready",notice:"",accountEpoch:previous.accountEpoch,confirmedEpoch:++epoch});
  } catch {
    if(binding!==current||current.controller.signal.aborted||snapshot!==previous)return;
    update({...snapshot,phase:"unavailable",notice:"云端标题偏好暂不可读取，请重新读取。未确认的本机值不会写入账号。"});
  }
}
export async function saveTitlePreference(mode:SiteTitleMode) {
  const current=binding, before=snapshot;
  if(!current||before.phase!=="ready"||(mode!=="localized"&&mode!=="platform_auto"))return;
  update({...before,phase:"saving",notice:""});
  try {
    const result=await current.io.write({mode,revision:before.revision},current.controller.signal);
    if(binding!==current||current.controller.signal.aborted)return;
    if(!valid(result)||result.mode!==mode||result.revision!==before.revision+1)throw Error("unconfirmed");
    update({...result,phase:"ready",notice:"已保存云端标题偏好。",accountEpoch:before.accountEpoch,confirmedEpoch:++epoch});
  } catch(error) {
    if(binding!==current||current.controller.signal.aborted)return;
    update({...before,phase:"unconfirmed",notice:error instanceof TitlePreferenceUnauthorized
      ?"保存请求未通过登录验证，请重新读取云端偏好后再保存。"
      :"保存未确认或云端版本已变化，请重新读取后核对，勿重复提交。"});
  }
}
