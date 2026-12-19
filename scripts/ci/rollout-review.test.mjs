import {test} from 'node:test';
import assert from 'node:assert/strict';
import {inventory,verify,REPO} from './rollout-review.mjs';
const head='a'.repeat(40),base='b'.repeat(40),checkout='c'.repeat(40),workflowBlob='d'.repeat(40),headTree='e'.repeat(40);
const all={backend:true,desktop:true,extension:true,persistence:true,wb06d33:true,wb06d34b:true};
function fixture(scope={...all}){
 const e={repository:REPO,runId:123,attempt:2,workflowId:12,head,base,checkout,workflowBlob,headTree,event:'pull_request',pr:99,scope};
 const r={id:123,run_attempt:2,workflow_id:12,path:'.github/workflows/ci.yml',event:'pull_request',head_sha:head,repository:{full_name:REPO},head_repository:{full_name:REPO},status:'completed',conclusion:'success',pull_requests:[{number:99,head:{sha:head},base:{sha:base,ref:'main'}}]};
 const o={workflowBlob,latestAttempt:2,checkoutTree:headTree,checkoutParents:[base,head],jobLogs:{}};
 const j=[...inventory(scope)].map(([name,required],i)=>{
   o.jobLogs[100+i]='2026-12-18T19:44:12.123Z ci_checkout='+checkout+' run=123 attempt=2\n';
   const step={'Go Backend':'Verify applicable backend lane results','Desktop Frontend':'Verify applicable desktop lane results'}[name]||'Verify actual checkout identity';
   return {id:100+i,name,run_id:123,run_attempt:2,head_sha:head,status:'completed',conclusion:required?'success':'skipped',steps:[{name:step,status:'completed',conclusion:'success'}]};
 });
 return [e,r,j,o];
}
test('full scope exact run and attempt',()=>assert.equal(verify(...fixture()).jobCount,15));
test('legitimate scope exclusions',()=>assert.equal(verify(...fixture({backend:false,desktop:false,extension:false,persistence:false,wb06d33:false,wb06d34b:false})).ok,true));
for(const [name,change] of [
 ['failure',f=>f[2][0].conclusion='failure'],
 ['cancel',f=>f[2][0].conclusion='cancelled'],
 ['timeout',f=>f[2][0].conclusion='timed_out'],
 ['missing',f=>f[2].pop()],
 ['duplicate',f=>f[2][0]=f[2][1]],
 ['unexpected',f=>f[2][0].name='fake'],
 ['stale job attempt',f=>f[2][0].run_attempt=1],
 ['stale run attempt',f=>f[3].latestAttempt=3],
 ['wrong head',f=>f[1].head_sha=base],
 ['wrong base',f=>f[1].pull_requests[0].base.sha=head],
 ['wrong workflow',f=>f[1].workflow_id=13],
 ['altered workflow bytes',f=>f[3].workflowBlob=head],
 ['unexpected skip',f=>f[2][0].conclusion='skipped'],
 ['missing evidence',f=>delete f[3].jobLogs['100']],
 ['wrong checkout',f=>f[3].jobLogs['100']='ci_checkout='+base+' run=123 attempt=2'],
 ['wrong repository',f=>f[1].repository.full_name='other/repo'],
 ['missing checkout step',f=>f[2][0].steps=[]],
 ['scope contradiction',f=>f[0].scope.backend=false],
 ['wrong checkout tree',f=>f[3].checkoutTree=base],
 ['wrong checkout parents',f=>f[3].checkoutParents=[head,base]],
 ['wrong log attempt',f=>f[3].jobLogs['100']='ci_checkout='+checkout+' run=123 attempt=1'],
 ['wrong log run',f=>f[3].jobLogs['100']='ci_checkout='+checkout+' run=124 attempt=2'],
 ['duplicate log record',f=>f[3].jobLogs['100']+=f[3].jobLogs['100']],
 ['echoed shell command only',f=>f[3].jobLogs['100']="printf 'ci_checkout="+checkout+" run=123 attempt=2'"],
 ['duplicate checkout step',f=>f[2][0].steps.push({...f[2][0].steps[0]})],
 ['incomplete checkout step',f=>f[2][0].steps[0].status='in_progress'],
 ['missing aggregate step',f=>f[2].find(j=>j.name==='Go Backend').steps=[]],
 ['failed aggregate step',f=>f[2].find(j=>j.name==='Desktop Frontend').steps[0].conclusion='failure'],
])test('reject '+name,()=>{const f=fixture();change(f);assert.throws(()=>verify(...f))});
test('push identity',()=>{const f=fixture();f[0].event='push';f[0].checkout=head;f[1].event='push';f[1].head_branch='main';for(const k in f[3].jobLogs)f[3].jobLogs[k]='ci_checkout='+head+' run=123 attempt=2';assert.equal(verify(...f).ok,true)});
