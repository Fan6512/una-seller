/** Redacted allowlist-only evidence. Integrity, not authenticity against the branch author. */
import {readFileSync,writeFileSync,mkdirSync,lstatSync,readdirSync} from 'node:fs';
import {join} from 'node:path';
import {canonical,digest,hashObject,scopeDigest,inventoryDigest,checkIdentity} from './binding.mjs';
import {specialistCases,specialistFor,observeCompatibility} from './specialist-contract.mjs';
import {fixtureSwitches} from './fixture.mjs';
export const modes=['normal','race','overhead','d33','media','s3','restart','wh'];
const prefix='github.com/Fan6512/una-seller/backend/';
const fields=['repository','runId','attempt','headSha','checkoutSha','workflowSha'];
const sha=x=>typeof x==='string'&&/^[a-f0-9]{64}$/.test(x);
const testName=x=>typeof x==='string'&&/^(Test|Example|Fuzz)[A-Za-z0-9_]*$/.test(x);
const pkgName=x=>typeof x==='string'&&(x===prefix.slice(0,-1)||x.startsWith(prefix))&&/^[A-Za-z0-9_.\/-]+$/.test(x);
const finite=x=>typeof x==='number'&&Number.isFinite(x)&&x>=0;
const integer=x=>Number.isSafeInteger(x)&&x>=0;
const demand=(ok,code)=>{if(!ok)throw Error(code)};
const exactKeys=(x,keys)=>x&&typeof x==='object'&&!Array.isArray(x)&&canonical(Object.keys(x).sort())===canonical([...keys].sort());
const same=(a,b)=>canonical(a)===canonical(b);
const baseIdentity=x=>Object.fromEntries(fields.map(k=>[k,x[k]]));
function validateBase(x){
 demand(exactKeys(x,fields)&&x.repository==='Fan6512/una-seller'&&/^[1-9]\d*$/.test(x.runId)&&/^[1-9]\d*$/.test(x.attempt)&&/^[a-f0-9]{40}$/.test(x.headSha)&&x.headSha===x.checkoutSha&&x.headSha===x.workflowSha,'invalid-archive-identity');
}
function validateFixture(f,mode){
 demand(exactKeys(f,['schema','facts','hash'])&&f.schema===1&&sha(f.hash)&&hashObject(f.facts)===f.hash,'fixture-digest');
 const x=f.facts,r=x.runtime;
 demand(exactKeys(x,['runtime','pgImage','pgVersion','pgContainerHash','db','s3'])&&x.db==='disposable-loopback-pg17'&&x.s3===(mode==='s3'?'pinned-source-disposable-loopback':null)&&/^sha256:[0-9a-f]{64}$/.test(x.pgImage)&&/^PostgreSQL 17(?:\.\d+)?$/.test(x.pgVersion)&&sha(x.pgContainerHash),'fixture-pg');
 demand(exactKeys(r,['mode','switches','go','node','runnerOS','runnerArch'])&&r.mode===mode&&r.runnerOS==='Linux'&&['X64','ARM64'].includes(r.runnerArch)&&/^v\d+\.\d+\.\d+$/.test(r.node),'fixture-runtime');
 const g=r.go;
 demand(exactKeys(g,['GOOS','GOARCH','CGO_ENABLED','GOFLAGS','GOWORK','GOVERSION'])&&g.GOOS==='linux'&&g.GOARCH===(r.runnerArch==='X64'?'amd64':'arm64')&&['0','1'].includes(g.CGO_ENABLED)&&g.GOFLAGS===''&&g.GOWORK==='off'&&/^go1\.\d+(?:\.\d+)?$/.test(g.GOVERSION),'fixture-go');
 const expected=fixtureSwitches(mode,{TEST_DATABASE_URL:'postgresql://postgres:postgres@127.0.0.1:5432/una_seller_test?sslmode=disable',GOWORK:'off',GOFLAGS:'',...r.switches});
 demand(same(expected,r.switches),'fixture-switches');
}
const overheadNames=['TestObservationLabelsNeverExpandAdmission','TestACKTraceOnlyReportsConfirmedReceipt','TestNotificationPostgresCommittedReceiptObservability'];
function plan(mode,fixture){
 return {id:mode,mode,fixture:'isolated-pg17:'+fixture.hash,flags:['-p=1','-count=1',...(mode==='race'?['-race']:mode==='overhead'?['-v','-run=^('+overheadNames.join('|')+')$']:[])],packageArgs:[mode==='race'?'./internal/meli':mode==='overhead'?'./internal/notifications':'./...']};
}
function projectInventory(inv){
 return {id:inv.id,mode:inv.mode,fixture:inv.fixture,flags:inv.flags,packageArgs:inv.packageArgs,packages:inv.packages.map(p=>({package:p.package,noTests:p.noTests,tests:p.tests}))};
}
function validateInventory(inv,identity,mode,fixture){
 checkIdentity(identity);
 demand(exactKeys(identity,[...fields,'scopeHash','inventoryHash']),'inventory-identity');
 validateBase(baseIdentity(identity));
 demand(exactKeys(inv,['id','mode','fixture','flags','packageArgs','packages'])&&same(Object.fromEntries(Object.entries(inv).filter(([k])=>k!=='packages')),plan(mode,fixture)),'archive-plan');
 demand(Array.isArray(inv.packages)&&inv.packages.length>0&&new Set(inv.packages.map(p=>p.package)).size===inv.packages.length,'archive-packages');
 for(const p of inv.packages)demand(exactKeys(p,['package','noTests','tests'])&&pkgName(p.package)&&typeof p.noTests==='boolean'&&Array.isArray(p.tests)&&new Set(p.tests).size===p.tests.length&&p.tests.every(testName)&&p.noTests===(p.tests.length===0),'archive-inventory');
 if(mode==='race')demand(inv.packages.length===1&&inv.packages[0].package===prefix+'internal/meli','race-scope');
 if(mode==='overhead')demand(inv.packages.length===1&&inv.packages[0].package===prefix+'internal/notifications'&&same([...inv.packages[0].tests].sort(),[...overheadNames].sort()),'overhead-scope');
 demand(identity.scopeHash===scopeDigest([inv])&&identity.inventoryHash===inventoryDigest([inv]),'archive-inventory-hash');
}
function projectCapture(r){
 return {rawSha256:r.report.rawSha256,stderrSha256:r.report.stderrSha256,manifestHash:r.manifestHash,elapsedMs:r.report.elapsedMs,process:{exitCode:r.report.exitCode,signal:r.report.signal,spawnError:r.report.spawnError,resourceFailure:r.report.resourceFailure,postCheckoutClean:r.report.postCheckoutClean},packages:r.report.report.packages.map(p=>{
  const subtests={pass:0,skip:0,fail:0};
  for(const c of p.cases)if(c.test.includes('/')){demand(Object.hasOwn(subtests,c.status),'unknown-subtest-status');subtests[c.status]++}
  return {package:p.package,status:p.status,elapsed:p.elapsed,cached:p.cached,noTestFiles:p.noTestFiles,noTestsToRun:p.noTestsToRun,cases:p.cases.filter(c=>!c.test.includes('/')).map(c=>({test:c.test,status:c.status,elapsed:c.elapsed})),subtests};
 })};
}
function validateCapture(c,inv,mode){
 demand(exactKeys(c,['rawSha256','stderrSha256','manifestHash','elapsedMs','process','packages'])&&[c.rawSha256,c.stderrSha256,c.manifestHash].every(sha)&&finite(c.elapsedMs)&&same(c.process,{exitCode:0,signal:null,spawnError:false,resourceFailure:null,postCheckoutClean:true}),'archive-process');
 demand(Array.isArray(c.packages)&&c.packages.length===inv.packages.length&&new Set(c.packages.map(p=>p.package)).size===c.packages.length,'archive-package-count');
 const pending=[];
 for(const expected of inv.packages){
  const p=c.packages.find(x=>x.package===expected.package);
  demand(exactKeys(p,['package','status','elapsed','cached','noTestFiles','noTestsToRun','cases','subtests'])&&finite(p.elapsed)&&p.cached===false&&p.noTestsToRun===false&&p.noTestFiles===expected.noTests&&p.status===(expected.noTests?'skip':'pass'),'archive-package-status');
  demand(Array.isArray(p.cases)&&same(p.cases.map(x=>x.test).sort(),[...expected.tests].sort()),'archive-test-inventory');
  demand(exactKeys(p.subtests,['pass','skip','fail'])&&integer(p.subtests.pass)&&p.subtests.skip===0&&p.subtests.fail===0&&(!expected.noTests||p.subtests.pass===0),'archive-subtest-status');
  for(const x of p.cases){
   demand(exactKeys(x,['test','status','elapsed'])&&testName(x.test)&&finite(x.elapsed)&&['pass','skip'].includes(x.status),'archive-test-status');
   if(x.status==='skip'){const specialist=specialistFor(p.package,x.test);demand(mode!=='overhead'&&specialist,'unknown-specialist-skip');pending.push({package:p.package,test:x.test,specialist})}
  }
 }
 return pending;
}
function seal(body){return {schema:1,body,sha256:hashObject(body)}}
export function archiveObservation(mode,fixture,spec,r){
 demand(['normal','race'].includes(mode)&&observeCompatibility(r.report.report,r.verified,r.elapsed.code).status!=='FAIL','invalid-observation');
 const body={mode,identity:spec.identity,fixture,inventory:projectInventory(spec.inventory),capture:projectCapture(r)};
 validateBody(body);return seal(body);
}
export function archiveOverhead(fixture,spec,pairs,captures){
 const body={mode:'overhead',identity:spec.identity,fixture,inventory:projectInventory(spec.inventory),pairs,captures:captures.map(projectCapture)};
 validateBody(body);return seal(body);
}
const sourceCases=mode=>specialistCases[mode].map(([p,test])=>({package:prefix+p,test}));
const byName=(rows,name)=>{const row=rows.find(x=>x.test===name);demand(row,'unknown-specialist-name');return row};
export function specialistPlan(mode){
 const rows=sourceCases(mode);
 if(['d33','media','s3'].includes(mode))return [{file:mode==='s3'?'ci-perf-s3.log':'ci-perf-specialist.log',phase:'single',cases:rows}];
 if(mode==='restart')return [
  {file:'ci-perf-restart-before.log',phase:'before',cases:rows},
  ...['TestNotificationPostgresRestart','TestWB06CopyPostgresRestart','TestCopyImageWorkerPostgresRestart'].map(test=>({file:'ci-perf-restart-down-'+test+'.log',phase:'down',cases:[byName(rows,test)]})),
  {file:'ci-perf-restart-after.log',phase:'after',cases:rows}
 ];
 if(mode==='wh'){
  const all=[...rows,{package:prefix+'internal/notifications',test:'TestPerformanceWaitGateContract'},{package:prefix+'internal/notifications',test:'TestPerformanceWaitGateBoundaries'}];
  return [1,2,3].flatMap(round=>all.map(row=>({file:row.test==='TestNotificationPostgresPerformanceBaseline'?'wh-perf-01a-'+round+'.log':'wh-perf-01a-'+row.test+'-'+round+'.log',phase:'round'+round,cases:[row]})));
 }
 throw Error('unknown-specialist-mode');
}
export function parseSpecialistLog(raw,spec){
 demand(typeof raw==='string'&&!/^\s*--- (?:SKIP|FAIL):|^FAIL(?:\s|$)/m.test(raw),'specialist-fail-or-skip');
 const passes=[...raw.matchAll(/^--- PASS: ((?:Test|Example|Fuzz)[A-Za-z0-9_]*) \(([0-9]+(?:\.[0-9]+)?)s\)\s*$/gm)].map(m=>({test:m[1],elapsed:Number(m[2])}));
 demand(same(passes.map(x=>x.test).sort(),spec.cases.map(x=>x.test).sort()),'specialist-test-inventory');
 const terminals=[...raw.matchAll(/^ok\s+(\S+)\s+([^\r\n]+)$/gm)].map(m=>({package:m[1],tail:m[2]}));
 demand(same(terminals.map(x=>x.package).sort(),[...new Set(spec.cases.map(x=>x.package))].sort())&&terminals.every(x=>!x.tail.includes('(cached)')&&!x.tail.includes('[no tests to run]')),'specialist-package-terminal');
 return spec.cases.map(x=>({...x,phase:spec.phase,status:'pass',elapsed:passes.find(p=>p.test===x.test).elapsed}));
}
function readLimited(path,max){
 const s=lstatSync(path);demand(s.isFile()&&!s.isSymbolicLink()&&s.size<=max,'invalid-archive-input');return readFileSync(path);
}
export function archiveSpecialist(mode,identity,fixture,temp){
 const logs=specialistPlan(mode).map(spec=>{const raw=readLimited(join(temp,spec.file),128*1024*1024);return {file:spec.file,sha256:digest(raw),cases:parseSpecialistLog(raw.toString('utf8'),spec)}});
 const body={mode,identity:baseIdentity(identity),fixture,logs};validateBody(body);return seal(body);
}
function validateBody(b){
 const mode=b.mode;demand(modes.includes(mode),'unknown-archive-mode');validateFixture(b.fixture,mode);
 if(['normal','race','overhead'].includes(mode)){
  demand(exactKeys(b,mode==='overhead'?['mode','identity','fixture','inventory','pairs','captures']:['mode','identity','fixture','inventory','capture']),'archive-shape');
  validateInventory(b.inventory,b.identity,mode,b.fixture);
  if(mode!=='overhead')return validateCapture(b.capture,b.inventory,mode);
  demand(Array.isArray(b.pairs)&&b.pairs.length===3&&Array.isArray(b.captures)&&b.captures.length===3,'overhead-samples');
  for(let i=0;i<3;i++){
   const p=b.pairs[i];
   demand(exactKeys(p,['order','baselineMs','instrumentedMs','deltaMs','deltaPercent','baselinePass'])&&p.order===(i===1?'BA':'AB')&&finite(p.baselineMs)&&p.baselineMs>0&&finite(p.instrumentedMs)&&Number.isFinite(p.deltaMs)&&Number.isFinite(p.deltaPercent)&&Math.abs(p.deltaMs-(p.instrumentedMs-p.baselineMs))<1e-6&&Math.abs(p.deltaPercent-100*p.deltaMs/p.baselineMs)<1e-6&&same([...p.baselinePass].sort(),[...overheadNames].sort()),'overhead-pair');
   demand(validateCapture(b.captures[i],b.inventory,mode).length===0,'overhead-skips');
  }
  return [];
 }
 demand(exactKeys(b,['mode','identity','fixture','logs']),'specialist-shape');validateBase(b.identity);
 const expected=specialistPlan(mode);
 demand(Array.isArray(b.logs)&&b.logs.length===expected.length&&new Set(b.logs.map(x=>x.file)).size===expected.length,'specialist-log-count');
 const observed=[];
 for(const s of expected){
  const l=b.logs.find(x=>x.file===s.file);
  demand(exactKeys(l,['file','sha256','cases'])&&sha(l.sha256)&&Array.isArray(l.cases)&&l.cases.length===s.cases.length,'specialist-log');
  for(const c of l.cases)demand(exactKeys(c,['package','test','phase','status','elapsed'])&&c.phase===s.phase&&c.status==='pass'&&finite(c.elapsed),'specialist-case');
  demand(same(l.cases.map(({package:p,test})=>p+':'+test).sort(),s.cases.map(({package:p,test})=>p+':'+test).sort()),'specialist-case-inventory');
  observed.push(...l.cases);
 }
 return observed;
}
export function verifyArchives(identity,archives,jobs){
 const expected=baseIdentity(identity);validateBase(expected);
 demand(Array.isArray(jobs)&&jobs.length===modes.length&&new Set(jobs.map(x=>x.name)).size===modes.length&&modes.every(m=>jobs.some(j=>j.name==='real-'+m&&j.conclusion==='success'&&/^[1-9]\d*$/.test(j.id))),'archive-job-conclusions');
 demand(Array.isArray(archives)&&archives.length===modes.length&&new Set(archives.map(x=>x.body?.mode)).size===modes.length,'archive-lane-count');
 const checked=new Map(),bodies=new Map();
 for(const a of archives){
  demand(exactKeys(a,['schema','body','sha256'])&&a.schema===1&&sha(a.sha256)&&a.sha256===hashObject(a.body),'archive-checksum');
  const b=a.body;demand(same(baseIdentity(b.identity),expected),'stale-archive');checked.set(b.mode,validateBody(b));bodies.set(b.mode,b);
 }
 demand(modes.every(m=>checked.has(m)),'missing-lane');
 const fixtures=[...bodies.values()].map(x=>x.fixture.facts);
 demand(new Set(fixtures.map(x=>x.pgContainerHash)).size===modes.length&&new Set(fixtures.map(x=>x.pgImage+':'+x.pgVersion)).size===1&&new Set(fixtures.map(x=>canonical(x.runtime.go))).size===1,'fixture-isolation-or-drift');
 const resolved=[];
 for(const mode of ['normal','race'])for(const p of checked.get(mode)){
  const expectedRows=specialistPlan(p.specialist).flatMap(x=>x.cases.filter(c=>c.package===p.package&&c.test===p.test).map(c=>x.phase)).sort();
  const actual=checked.get(p.specialist).filter(c=>c.package===p.package&&c.test===p.test).map(c=>c.phase).sort();
  demand(expectedRows.length>0&&same(actual,expectedRows),'missing-specialist-phase');
  resolved.push({mode,...p,phases:actual});
 }
 return {schema:1,identity:expected,status:'ISOLATED_EVIDENCE_PASS',resolved,archiveHashes:archives.map(a=>({mode:a.body.mode,sha256:a.sha256})),jobs};
}
export function writeArchive(temp,archive){
 validateBody(archive.body);
 const dir=join(temp,'ci-perf-public');mkdirSync(dir,{recursive:true,mode:0o700});
 writeFileSync(join(dir,archive.body.mode+'.json'),JSON.stringify(archive,null,2)+'\n',{flag:'wx',mode:0o600});
}
export function readArchives(dir,identity){
 const names=modes.map(m=>'ci-perf-'+identity.runId+'-'+identity.attempt+'-'+m);
 demand(same(readdirSync(dir).sort(),[...names].sort()),'artifact-directory-mismatch');
 return modes.map((m,i)=>{
  const sub=join(dir,names[i]);demand(lstatSync(sub).isDirectory()&&!lstatSync(sub).isSymbolicLink()&&same(readdirSync(sub),[m+'.json']),'artifact-file-mismatch');
  return JSON.parse(readLimited(join(sub,m+'.json'),8*1024*1024).toString('utf8'));
 });
}
