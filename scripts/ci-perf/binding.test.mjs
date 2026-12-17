import {test} from 'node:test';
import assert from 'node:assert/strict';
import {digest,canonical,scopeDigest,inventoryDigest,verifyBoundBundle} from './binding.mjs';
import {parseGoJSON} from './evidence.mjs';
import {verifyRunJobs,observe} from './trusted-run.mjs';
const base={repository:'Fan6512/una-seller',runId:'100',attempt:'1',headSha:'a'.repeat(40),checkoutSha:'a'.repeat(40),workflowSha:'a'.repeat(40)};
const inv={id:'normal',mode:'normal',fixture:'pg17',flags:['-count=1'],packageArgs:['./p'],packages:[{package:'p',tests:['TestA']}]};
const identity={...base,scopeHash:scopeDigest([inv]),inventoryHash:inventoryDigest([inv])};
const raw=Buffer.from([{Action:'start',Package:'p'},{Action:'run',Package:'p',Test:'TestA'},{Action:'pass',Package:'p',Test:'TestA',Elapsed:1},{Action:'pass',Package:'p',Elapsed:1}].map(JSON.stringify).join('\n'));
const stderr=Buffer.alloc(0);
const r={schema:1,id:inv.id,mode:inv.mode,fixture:inv.fixture,flags:inv.flags,packageArgs:inv.packageArgs,identity,rawSha256:digest(raw),stderrSha256:digest(stderr),report:parseGoJSON(raw.toString()),exitCode:0,signal:null,spawnError:false,resourceFailure:null,postCheckoutClean:true,elapsedMs:1000};
const wrap=(report=r,bytes=raw)=>{const manifest=Buffer.from(JSON.stringify(report));return {manifest,manifestHash:digest(manifest),raw:bytes,stderr}};
const verify=(i={...inv,identity},c=wrap())=>verifyBoundBundle(identity,[i],[c]).ok;
test('canonical hash order and valid bound evidence',()=>{assert.equal(canonical({b:2,a:1}),canonical({a:1,b:2}));assert.equal(verify(),true)});
test('changed inventory, flags, raw or manifest rejected',()=>{
 assert.equal(verify({...inv,identity,packages:[{package:'p',tests:['TestB']}]}),false);
 assert.equal(verify({...inv,identity,flags:['-race']}),false);
 assert.equal(verify(undefined,{...wrap(),raw:Buffer.concat([raw,Buffer.from(' ')] )}),false);
 assert.equal(verify(undefined,{...wrap(),manifestHash:'b'.repeat(64)}),false);
});
test('rehashed fabricated report and mismatched argv rejected',()=>{
 assert.equal(verify(undefined,wrap({...r,report:{...r.report,packages:[]}})),false);
 assert.equal(verify(undefined,wrap({...r,flags:['-race']})),false);
 assert.equal(verify(undefined,wrap({...r,postCheckoutClean:false})),false);
 assert.equal(verify(undefined,wrap({...r,resourceFailure:'output-limit'})),false);
});
const path='.github/workflows/ci-perf-02a-smoke.yml';
const expected={...base,workflowPath:path,requiredJobs:['offline-smoke']};
const run={id:100,run_attempt:1,head_sha:base.headSha,head_branch:'docs/ci-perf-02a-contract',event:'push',repository:{full_name:base.repository},head_repository:{full_name:base.repository},path};
const job={id:101,name:'offline-smoke',run_id:100,run_attempt:1,head_sha:base.headSha,status:'completed',conclusion:'success'};
test('GitHub API result identity and job conclusion',()=>assert.equal(verifyRunJobs(expected,run,[job]).jobs[0].id,'101'));
test('reject stale run, wrong workflow, fork, wrong attempt, failed and duplicate job',()=>{
 for(const v of [{...run,head_sha:'b'.repeat(40)},{...run,path:'other'},{...run,head_repository:{full_name:'other/repo'}},{...run,run_attempt:2}])assert.throws(()=>verifyRunJobs(expected,v,[job]));
 for(const j of [[{...job,run_attempt:2}],[{...job,conclusion:'failure'}],[{...job,head_sha:'b'.repeat(40)}],[job,job],[]])assert.throws(()=>verifyRunJobs(expected,run,j));
});
test('GitHub observer fetches exact attempt and does not accept missing jobs',async()=>{
 const urls=[];
 const fetcher=async url=>{urls.push(url);return {ok:true,json:async()=>url.includes('/jobs?')?{total_count:1,jobs:[job]}:run}};
 assert.equal((await observe(expected,'fixture-token',fetcher)).jobs.length,1);
 assert.equal(urls.length,2);assert.ok(urls.every(u=>u.includes('/runs/100/attempts/1')));
 await assert.rejects(()=>observe(expected,'fixture-token',async url=>({ok:true,json:async()=>url.includes('/jobs?')?{total_count:1,jobs:[]}:run})));
});
