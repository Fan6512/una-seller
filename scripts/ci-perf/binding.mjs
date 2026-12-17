/** Hashes bind bytes, not the trustworthiness of the author. No merge authority. */
import {createHash} from 'node:crypto';
import {parseGoJSON,verifyEvidence} from './evidence.mjs';
export const digest=value=>createHash('sha256').update(value).digest('hex');
export function canonical(value){
 if(value===null||typeof value==='string'||typeof value==='boolean')return JSON.stringify(value);
 if(typeof value==='number'&&Number.isFinite(value))return JSON.stringify(value);
 if(Array.isArray(value))return '['+value.map(canonical).join(',')+']';
 if(value&&typeof value==='object'&&Object.getPrototypeOf(value)===Object.prototype)return '{'+Object.keys(value).sort().map(k=>JSON.stringify(k)+':'+canonical(value[k])).join(',')+'}';
 throw Error('noncanonical-value');
}
export const hashObject=value=>digest(canonical(value));
const sha40=x=>typeof x==='string'&&/^[a-f0-9]{40}$/.test(x);
const sha64=x=>typeof x==='string'&&/^[a-f0-9]{64}$/.test(x);
const id=x=>typeof x==='string'&&/^[1-9]\d*$/.test(x);
export function checkIdentity(x){
 if(!x||typeof x.repository!=='string'||!/^[\w.-]+\/[\w.-]+$/.test(x.repository)||!id(x.runId)||!id(x.attempt)||!['headSha','checkoutSha','workflowSha'].every(k=>sha40(x[k]))||!['scopeHash','inventoryHash'].every(k=>sha64(x[k])))throw Error('invalid-identity');
 return x;
}
export function scopeDigest(plans){
 if(!Array.isArray(plans)||!plans.length)throw Error('empty-plans');
 return hashObject(plans.map(({id,mode,fixture,flags,packageArgs})=>({id,mode,fixture,flags,packageArgs})));
}
export function inventoryDigest(inv){
 if(!Array.isArray(inv)||!inv.length)throw Error('empty-inventory');
 return hashObject(inv.map(({id,mode,fixture,flags,packageArgs,packages})=>({id,mode,fixture,flags,packageArgs,packages})));
}
export function verifyBoundBundle(identity,inventories,captures){
 try{
  checkIdentity(identity);
  if(identity.scopeHash!==scopeDigest(inventories)||identity.inventoryHash!==inventoryDigest(inventories))return {ok:false,errors:[{code:'inventory-or-scope-hash-mismatch'}]};
  const ids=new Set(inventories.map(x=>x.id));
  if(ids.size!==inventories.length||!Array.isArray(captures)||captures.length!==inventories.length)throw Error('invalid-bundle');
  const reports=captures.map(x=>{
   if(!Buffer.isBuffer(x.raw)||!Buffer.isBuffer(x.stderr)||!Buffer.isBuffer(x.manifest)||!sha64(x.manifestHash)||digest(x.manifest)!==x.manifestHash)throw Error('manifest-hash-mismatch');
   const r=JSON.parse(x.manifest.toString('utf8'));
   if(!ids.has(r.id)||digest(x.raw)!==r.rawSha256||digest(x.stderr)!==r.stderrSha256)throw Error('raw-hash-mismatch');
   if(canonical(parseGoJSON(x.raw.toString('utf8')))!==canonical(r.report))throw Error('raw-replay-mismatch');
   if(r.schema!==1||r.exitCode!==0||r.signal!==null||r.spawnError!==false||r.resourceFailure!==null||r.postCheckoutClean!==true||typeof r.elapsedMs!=='number'||!Number.isFinite(r.elapsedMs)||r.elapsedMs<0)throw Error('invalid-process-evidence');
   return r;
  });
  // Bind each independently generated inventory to the actual command and current identity.
  for(const inv of inventories){
   if(canonical(inv.identity)!==canonical(identity))throw Error('inventory-identity-mismatch');
  }
  return verifyEvidence({schema:1,identity,invocations:inventories},{schema:1,identity,invocations:reports});
 }catch(e){return {ok:false,errors:[{code:'bound-bundle-invalid'}]}}
}
