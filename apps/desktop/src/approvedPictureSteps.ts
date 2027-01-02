// Each successful partial response proves one new receipt for this frozen grant.
export async function sendApprovedPictureSteps(remaining:number|undefined,signal:AbortSignal,
  send:()=>Promise<{ready:boolean;more?:boolean}>,progress:(count:number)=>void):Promise<boolean>{
  // Older APIs finish in one request. A grant whose receipts are already complete
  // still needs one request to finalize the approval without another upload.
  const limit=remaining===undefined?1:Math.max(1,remaining);
  if(!Number.isSafeInteger(limit))return false;
  for(let i=0;i<limit;i++){
    signal.throwIfAborted();
    const step=await send();
    signal.throwIfAborted();
    if(step.ready===true&&step.more!==true)return true;
    if(step.ready!==false||step.more!==true)return false;
    progress(i+1);
  }
  return false;
}
