/** Bounded private subprocess output. Dedicated Linux process group, no shell. */
import {spawn} from 'node:child_process';
import {openSync,closeSync,writeSync} from 'node:fs';
export function runBounded(cmd,args,{cwd,stdout,stderr,limit=128*1024*1024,timeout=30*60*1000}){
 if(process.platform!=='linux'||!Number.isSafeInteger(limit)||limit<1||!Number.isSafeInteger(timeout)||timeout<1)throw Error('invalid-bounded-run');
 const fds=[openSync(stdout,'wx',0o600)];
 try{fds.push(openSync(stderr,'wx',0o600))}catch(e){closeSync(fds[0]);throw e}
 return new Promise(resolve=>{
  let child,reason=null,spawnError=false,bytes=0,timer,done=false;
  const kill=()=>{if(child?.pid)try{process.kill(-child.pid,'SIGKILL')}catch{}};
  const stop=why=>{if(!reason)reason=why;kill()};
  const finish=(status,signal)=>{
   if(done)return;done=true;clearTimeout(timer);
   // A subprocess that leaves descendants behind must not contaminate later lanes.
   kill();
   for(const fd of fds)closeSync(fd);
   resolve({status:Number.isInteger(status)?status:1,signal:signal||null,error:spawnError,resourceFailure:reason,bytes});
  };
  try{child=spawn(cmd,args,{cwd,detached:true,stdio:['ignore','pipe','pipe'],windowsHide:true})}
  catch{spawnError=true;finish(1,null);return}
  timer=setTimeout(()=>stop('timeout'),timeout);
  for(const [i,stream] of [child.stdout,child.stderr].entries()){
   stream.on('data',chunk=>{
    if(reason)return;
    if(chunk.length>limit-bytes){stop('output-limit');return}
    try{let offset=0;while(offset<chunk.length){const n=writeSync(fds[i],chunk,offset,chunk.length-offset);if(n<=0)throw Error('short-write');offset+=n}bytes+=chunk.length}
    catch{stop('output-io')}
   });
   stream.on('error',()=>stop('output-stream'));
  }
  child.on('error',()=>{spawnError=true;stop('spawn-error')});
  child.on('close',finish);
 });
}
