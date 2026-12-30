import { createContext } from "react";

export const PublicationOwner=createContext("");
export type QueueReceipt={id:string;sites:string[];message:string};
type MinimalReceipt=Pick<QueueReceipt,"id"|"sites">;
const lifetimes=new WeakMap<AbortSignal,Map<string,QueueReceipt>>();
const invalid:QueueReceipt={id:"",sites:[],message:"无法读取本机原批次标记；请先在刊登记录核实，不会重新提交。"};
const uuid=/^[0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12}$/i;
const validSite=(s:unknown)=>typeof s==="string"&&/^[A-Z0-9]{1,16}$/.test(s);

export function publicationReceipts(owner:string,life:AbortSignal){
  let cache=lifetimes.get(life);
  if(!cache){cache=new Map();lifetimes.set(life,cache);}
  const local=cache;
  const scope=(key:string)=>JSON.stringify(["una.publication.receipt.v1",owner,key]);
  function get(key:string):QueueReceipt|undefined{
    if(!owner)return local.get(scope(key)); // Isolated component previews have no authenticated workspace.
    try{
      const raw=localStorage.getItem(scope(key));
      if(raw===null)return undefined;
      const r=JSON.parse(raw) as MinimalReceipt;
      if(typeof r?.id!=="string"||!uuid.test(r.id))return invalid;
      r.id=r.id.toLowerCase();
      if(!Array.isArray(r.sites)||!r.sites.length||r.sites.length>5||!r.sites.every(validSite)||new Set(r.sites).size!==r.sites.length)
        return {...invalid,id:r.id};
      const old=local.get(scope(key));
      return old?.id===r.id?old:{...r,message:"批次 "+r.id+" 待核实，请勿重发"};
    }catch{return invalid;}
  }
  function pendingStores(product:string):string[]{
    const stores=new Set<string>();
    function inspect(raw:string){
      try{
        const [prefix,account,key]=JSON.parse(raw);
        if(prefix!=="una.publication.receipt.v1"||account!==owner)return;
        const [productId,store]=JSON.parse(key);
        if(productId===product&&typeof store==="string"&&store&&get(key))stores.add(store);
      }catch{/* unrelated storage key */}
    }
    try{
      if(owner){for(let i=0;i<localStorage.length;i++){const key=localStorage.key(i);if(key)inspect(key);}}
      else for(const key of local.keys())inspect(key);
    }catch{/* still preserve the selected store's fail-closed receipt */}
    return [...stores];
  }
  function drop(key:string,id:string){
    if(!id||get(key)?.id!==id)return;
    if(owner)localStorage.removeItem(scope(key));
    local.delete(scope(key));
  }
  async function reserve(keys:string[],id:string,sites:string[]){
    const acquire=()=>{
      life.throwIfAborted();
      const free=keys.filter(k=>!get(k)),written:string[]=[];
      try{
        for(const k of free){
          if(owner)localStorage.setItem(scope(k),JSON.stringify({id,sites}));
          local.set(scope(k),{id,sites,message:"批次 "+id+" 待核实，请勿重发"});
          written.push(k);
        }
        if(free.some(k=>get(k)?.id!==id))throw Error("无法确认本机批次标记");
        return free;
      }catch(e){for(const k of written)drop(k,id);throw e;}
    };
    if(!owner)return acquire();
    if(!navigator.locks)throw Error("当前客户端不支持 Web Locks，需升级到支持该功能的 WebView2（Chromium 69+）或对应 WebKit 版本，不能提交");
    return navigator.locks.request("una.publication.reserve.v1:"+owner,acquire);
  }
  function note(key:string,row:QueueReceipt){if(get(key)?.id===row.id)local.set(scope(key),row);}
  return {get,drop,reserve,note,pendingStores};
}
