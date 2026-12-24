import { useLayoutEffect } from "react";
import { authLifetime,getAccessToken,rejectSession } from "./auth";
import { apiBase } from "./collections";
import { bindTitlePreference,TitlePreferenceUnauthorized,type TitlePreference } from "./titleModePreference";

export async function requestTitlePreference(method:"GET"|"PUT",lifetime:AbortSignal,signal:AbortSignal,body?:TitlePreference):Promise<TitlePreference> {
  const active=AbortSignal.any([lifetime,signal,AbortSignal.timeout(8000)]);
  const send=(token:string)=>{
    active.throwIfAborted();
    return fetch(apiBase+"/api/v1/account/title-preferences",{
      method,signal:active,cache:"no-store",headers:{Authorization:"Bearer "+token,
        ...(body?{"Content-Type":"application/json"}:{})},...(body?{body:JSON.stringify(body)}:{}),
    });
  };
  active.throwIfAborted();
  let result=await send(await getAccessToken());
  active.throwIfAborted();
  if(result.status===401){
    if(method!=="GET"){
      try {await getAccessToken(true);} catch { /* Original PUT was rejected. */ }
      active.throwIfAborted();
      throw new TitlePreferenceUnauthorized();
    }
    const renewed=await getAccessToken(true);
    active.throwIfAborted();
    result=await send(renewed);
    active.throwIfAborted();
    if(result.status===401){rejectSession();throw Error("请重新登录");}
  }
  if(!result.ok)throw Error("云端标题偏好未确认");
  const value=await result.json();
  active.throwIfAborted();
  return value;
}
export function useCloudTitlePreference(accountId:string) {
  useLayoutEffect(()=>{
    const life=authLifetime();
    return bindTitlePreference({
      read:signal=>requestTitlePreference("GET",life,signal),
      write:(input,signal)=>requestTitlePreference("PUT",life,signal,input),
    });
  },[accountId]);
}
