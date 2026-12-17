/** Isolated real-repository measurements. Does not authorize merge or publish raw data. */
import {spawnSync,execFileSync} from 'node:child_process';
import {mkdtempSync,readFileSync,writeFileSync,rmSync} from 'node:fs';
import {join,resolve} from 'node:path';
import {performance} from 'node:perf_hooks';
import {scopeDigest,inventoryDigest,verifyBoundBundle,checkIdentity} from './binding.mjs';
import {fileURLToPath} from 'node:url';
import {specialistFor,observeCompatibility} from './specialist-contract.mjs';
import {readFixture} from './fixture.mjs';
import {runBounded} from './bounded-process.mjs';
import {archiveObservation,archiveOverhead,writeArchive} from './archive.mjs';
import {diagnosticCode} from './diagnostic.mjs';
const cli=fileURLToPath(new URL('./capture.mjs',import.meta.url));
const env=process.env;
const cwd=resolve('backend'),root=mkdtempSync(join(env.RUNNER_TEMP,'ci-perf-experiment-'));
const json=p=>JSON.parse(readFileSync(p,'utf8'));
const emit=x=>console.log(JSON.stringify(x));
const base={repository:env.GITHUB_REPOSITORY,runId:env.GITHUB_RUN_ID,attempt:env.GITHUB_RUN_ATTEMPT,headSha:env.GITHUB_SHA,checkoutSha:execFileSync('git',['rev-parse','HEAD'],{encoding:'utf8'}).trim(),workflowSha:env.GITHUB_WORKFLOW_SHA};
function runCapture(mode,plan,out){
 const file=join(root,'plan.json');writeFileSync(file,JSON.stringify(plan),{mode:0o600});
 const begin=performance.now();
 const r=spawnSync(process.execPath,[cli,mode,cwd,file,out],{stdio:'ignore',timeout:32*60*1000});
 return {code:r.status===0&&!r.error&&!r.signal?0:1,wallMs:performance.now()-begin};
}
function inventory(plan,name){
 const file=join(root,name+'.json');
 const initial={...base,scopeHash:'0'.repeat(64),inventoryHash:'0'.repeat(64)};
 if(runCapture('inventory',{...plan,identity:initial},file).code)throw Error('inventory-failed');
 const inv=json(file);
 const identity=checkIdentity({...base,scopeHash:scopeDigest([inv]),inventoryHash:inventoryDigest([inv])});
 return {plan:{...plan,identity},inventory:{...inv,identity},identity};
}
function capture(spec,name){
 const begin=performance.now(),out=join(root,name),elapsed=runCapture('capture',spec.plan,out);
 const bundle={manifest:readFileSync(join(out,'invocation.json')),manifestHash:readFileSync(join(out,'invocation.sha256'),'utf8').trim(),raw:readFileSync(join(out,'raw.private.jsonl')),stderr:readFileSync(join(out,'stderr.private.log'))};
 const report=JSON.parse(bundle.manifest.toString('utf8'));
 const verified=verifyBoundBundle(spec.identity,[spec.inventory],[bundle]);
 return {elapsed:{...elapsed,verifiedWallMs:performance.now()-begin},report,verified,manifestHash:bundle.manifestHash};
}
const stats=(report,inventory)=>{
 const counts={packages:report.packages.length,topLevel:0,subtests:0,pass:0,skip:0,fail:0,parserIssues:report.issues.length,skippedTopLevel:[],skipClasses:{'known-specialist-pending':0,'unclassified':0},parserIssueCodes:{},topLevelInventoryMissing:[]};
 for(const p of report.packages)for(const c of p.cases){
  if(c.test.includes('/'))statsNoop(counts,'subtests');else statsNoop(counts,'topLevel');
  if(['pass','skip','fail'].includes(c.status))statsNoop(counts,c.status);
  if(c.status==='skip'){
   const cls=specialistFor(p.package,c.test)?'known-specialist-pending':'unclassified';
   counts.skipClasses[cls]++;
   if(!c.test.includes('/')&&/^(Test|Example|Fuzz)[A-Za-z0-9_]+$/.test(c.test))counts.skippedTopLevel.push({package:p.package,test:c.test,classification:cls});
  }
 }
 for(const issue of report.issues)counts.parserIssueCodes[issue.code]=(counts.parserIssueCodes[issue.code]||0)+1;
 for(const p of inventory.packages){
  const actual=new Set(report.packages.find(x=>x.package===p.package)?.cases.map(x=>x.test)||[]);
  for(const name of p.tests)if(!actual.has(name))counts.topLevelInventoryMissing.push({package:p.package,test:name});
 }
 return counts;
};
function statsNoop(c,k){c[k]++}
function assertClean(){
 const git=args=>execFileSync('git',args,{cwd,encoding:'utf8'}).trim();
 if(git(['rev-parse','HEAD'])!==base.checkoutSha||git(['status','--porcelain','--untracked-files=all'])||git(['ls-files','--others','--ignored','--exclude-standard']))throw Error('baseline-checkout-drift');
}
async function direct(plan,name){
 const begin=performance.now();
 assertClean();
 const r=await runBounded('go',['test',...plan.flags,...plan.packages],{cwd,stdout:join(root,name+'.stdout'),stderr:join(root,name+'.stderr')});
 if(r.error||r.signal||r.resourceFailure||r.status!==0)throw Error('baseline-command-failed');
 assertClean();
 const output=readFileSync(join(root,name+'.stdout'),'utf8');
 if(/\(cached\)|\[no tests to run\]|--- (FAIL|SKIP):/.test(output))throw Error('baseline-invalid');
 return {wallMs:performance.now()-begin,topLevelPass:[...output.matchAll(/^--- PASS: (\S+) \(/gm)].map(m=>m[1]).sort()};
}
const median=a=>{const b=[...a].sort((x,y)=>x-y);return b[Math.floor(b.length/2)]};
try{
 if(env.GITHUB_EVENT_NAME!=='push'||env.GITHUB_REF!=='refs/heads/docs/ci-perf-02a-contract'||base.repository!=='Fan6512/una-seller'||base.headSha!==base.checkoutSha||base.headSha!==base.workflowSha)throw Error('wrong-experiment-identity');
 if(env.TEST_DATABASE_URL!=='postgresql://postgres:postgres@127.0.0.1:5432/una_seller_test?sslmode=disable')throw Error('not-disposable-db');
 const mode=process.argv[2],fixture=readFixture(cwd,mode),fixtureId='isolated-pg17:'+fixture.hash;
 if(mode==='normal'||mode==='race'){
  const plan={id:mode,mode,fixture:fixtureId,flags:['-p=1','-count=1',...(mode==='race'?['-race']:[])],packages:[mode==='race'?'./internal/meli':'./...']};
  const spec=inventory(plan,'inventory'),r=capture(spec,'capture');
  emit({kind:'repository-compatibility',mode,identity:spec.identity,elapsed:r.elapsed,goVersion:r.report.goVersion,nodeVersion:r.report.nodeVersion,counts:stats(r.report.report,spec.inventory),process:{exitCode:r.report.exitCode,signal:r.report.signal,spawnError:r.report.spawnError,postCheckoutClean:r.report.postCheckoutClean},parserDiagnostics:r.report.report.issues,gate:{...r.verified,errors:r.verified.errors.map(err=>err.detail?.test?.includes('/')?{...err,detail:{...err.detail,test:err.detail.test.split('/')[0]+'/[redacted]'}}:err)},observation:observeCompatibility(r.report.report,r.verified,r.elapsed.code)});
  // This job is an observation lane. The downstream GitHub observer requires
  // every source-specific specialist lane as well. Do NOT claim strict PASS here.
  if(observeCompatibility(r.report.report,r.verified,r.elapsed.code).status==='FAIL')process.exitCode=1;
  else writeArchive(env.RUNNER_TEMP,archiveObservation(mode,fixture,spec,r));
 }else if(mode==='overhead'){
  // Paired warm-cache experiment. Both arms execute tests; verbose baseline
  // allows explicit case coverage comparison. Inventory and warmup excluded.
  const plan={id:'overhead',mode:'overhead',fixture:fixtureId,flags:['-p=1','-count=1','-v','-run=^(TestObservationLabelsNeverExpandAdmission|TestACKTraceOnlyReportsConfirmedReceipt|TestNotificationPostgresCommittedReceiptObservability)$'],packages:['./internal/notifications']};
  const spec=inventory(plan,'inventory');
  const warm=await direct(plan,'warmup');const warmCapture=capture(spec,'warmup-json');
  if(warmCapture.elapsed.code||!warmCapture.verified.ok)throw Error('warmup-failed');
  const expected=spec.inventory.packages.flatMap(p=>p.tests).sort();
  if(expected.length!==3||JSON.stringify(expected)!==JSON.stringify(warm.topLevelPass))throw Error('overhead-inventory-mismatch');
  const pairs=[],captures=[];
  for(let i=0;i<3;i++){
   let a,b;
   const baseline=async()=>{a=await direct(plan,'baseline-'+i);if(JSON.stringify(a.topLevelPass)!==JSON.stringify(expected))throw Error('baseline-coverage-mismatch')};
   const measured=()=>{const r=capture(spec,'instrumented-'+i);if(r.elapsed.code||!r.verified.ok)throw Error('instrumented-coverage-mismatch');b=r.elapsed.verifiedWallMs;captures.push(r)};
   if(i%2){measured();await baseline()}else{await baseline();measured()}
   pairs.push({order:i%2?'BA':'AB',baselineMs:a.wallMs,instrumentedMs:b,deltaMs:b-a.wallMs,deltaPercent:100*(b-a.wallMs)/a.wallMs,baselinePass:a.topLevelPass});
  }
  writeArchive(env.RUNNER_TEMP,archiveOverhead(fixture,spec,pairs,captures));
  emit({kind:'overhead',identity:spec.identity,scope:'3 named notification tests including PG17 receipt',cache:'warm; test-result-cache-disabled',baseline:'verbose direct Go test plus checkout/coverage extraction',instrumented:'capture plus bound raw replay verification',pairs,medianDeltaMs:median(pairs.map(p=>p.deltaMs)),medianDeltaPercent:median(pairs.map(p=>p.deltaPercent)),note:'three pairs, not a tail or full-suite estimate'});
 }else throw Error('unknown-experiment-mode');
}catch(err){console.error('CI-PERF experiment failed; no acceptance claim: '+diagnosticCode(err));process.exitCode=1}
finally{rmSync(root,{recursive:true,force:true})}
