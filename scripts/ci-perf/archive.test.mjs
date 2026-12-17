import {test} from 'node:test';
import assert from 'node:assert/strict';
import {mkdtempSync,mkdirSync,writeFileSync,rmSync} from 'node:fs';
import {tmpdir} from 'node:os';
import {join} from 'node:path';
import {hashObject,scopeDigest,inventoryDigest} from './binding.mjs';
import {fixtureSwitches} from './fixture.mjs';
import {TOOLCHAIN} from './toolchain.mjs';
import {specialistCases,specialistFor} from './specialist-contract.mjs';
import {modes,archiveObservation,archiveOverhead,archiveSpecialist,specialistPlan,parseSpecialistLog,verifyArchives,readArchives} from './archive.mjs';
const prefix='github.com/Fan6512/una-seller/backend/';
const id={repository:'Fan6512/una-seller',runId:'10',attempt:'1',headSha:'a'.repeat(40),checkoutSha:'a'.repeat(40),workflowSha:'a'.repeat(40)};
const env={TEST_DATABASE_URL:'postgresql://postgres:postgres@127.0.0.1:5432/una_seller_test?sslmode=disable',GOWORK:'off',GOFLAGS:''};
const overhead=['TestObservationLabelsNeverExpandAdmission','TestACKTraceOnlyReportsConfirmedReceipt','TestNotificationPostgresCommittedReceiptObservability'];
const jobs=modes.map((mode,i)=>({name:'real-'+mode,id:String(i+1),conclusion:'success'}));
const copy=x=>JSON.parse(JSON.stringify(x));
const seal=body=>({schema:1,body,sha256:hashObject(body)});
function fixture(mode){
 const switchEnv={...env,...(mode==='d33'?{WB06D33_FULL_MATRIX:'1',WB06D33_REQUIRE_PG:'1'}:mode==='media'?{TEST_MEDIA_WORKER_COMMITTED:'1'}:mode==='wh'?{WH_PERF_01A:'1'}:{})};
 const facts={runtime:{mode,switches:fixtureSwitches(mode,switchEnv),go:{GOOS:'linux',GOARCH:'amd64',CGO_ENABLED:'1',GOFLAGS:'',GOWORK:'off',GOVERSION:'go'+TOOLCHAIN.go},node:'v'+TOOLCHAIN.node,runnerOS:'Linux',runnerArch:'X64'},pgImage:'sha256:'+'b'.repeat(64),pgVersion:TOOLCHAIN.pgVersion,pgContainerHash:String(modes.indexOf(mode)+1).repeat(64),db:'disposable-loopback-pg17',s3:mode==='s3'?'pinned-source-disposable-loopback':null};
 return {schema:1,facts,hash:hashObject(facts)};
}
function observation(mode){
 const f=fixture(mode),rows=mode==='overhead'?overhead.map(t=>['internal/notifications',t]):Object.values(specialistCases).flat().filter(([p])=>mode!=='race'||p==='internal/meli');
 const by=new Map();
 for(const [p,t] of rows){const k=prefix+p;if(!by.has(k))by.set(k,[]);by.get(k).push(t)}
 const inv={id:mode,mode,fixture:'isolated-pg17:'+f.hash,flags:['-p=1','-count=1',...(mode==='race'?['-race']:mode==='overhead'?['-v','-run=^('+overhead.join('|')+')$']:[])],packageArgs:[mode==='race'?'./internal/meli':mode==='overhead'?'./internal/notifications':'./...'],packages:[...by].map(([p,tests])=>({package:p,noTests:false,tests}))};
 const identity={...id,scopeHash:scopeDigest([inv]),inventoryHash:inventoryDigest([inv])};
 const packages=inv.packages.map(p=>({package:p.package,status:'pass',elapsed:1,cached:false,noTestFiles:false,noTestsToRun:false,cases:p.tests.map(t=>({test:t,status:mode==='overhead'?'pass':'skip',elapsed:0.01}))}));
 if(mode==='overhead')packages[0].cases.push({test:overhead[0]+'/sensitive-suffix-never-archive',status:'pass',elapsed:0.01});
 const errors=packages.flatMap(p=>p.cases.filter(c=>c.status==='skip').map(c=>({code:'test-not-pass',detail:{package:p.package,test:c.test,status:'skip'}})));
 const r={report:{rawSha256:'c'.repeat(64),stderrSha256:'d'.repeat(64),elapsedMs:1000,exitCode:0,signal:null,spawnError:false,resourceFailure:null,postCheckoutClean:true,report:{issues:[],packages}},manifestHash:'e'.repeat(64),verified:{ok:errors.length===0,errors},elapsed:{code:0}};
 const spec={identity,inventory:inv};
 if(mode!=='overhead')return archiveObservation(mode,f,spec,r);
 const pairs=[0,1,2].map(i=>({order:i===1?'BA':'AB',baselineMs:100,instrumentedMs:110,deltaMs:10,deltaPercent:10,baselinePass:overhead}));
 return archiveOverhead(f,spec,pairs,[r,r,r]);
}
function log(spec){return spec.cases.map(c=>'--- PASS: '+c.test+' (0.01s)').join('\n')+'\n'+[...new Set(spec.cases.map(c=>c.package))].map(p=>'ok  '+p+' 0.01s').join('\n')+'\n'}
function bundle(){
 const root=mkdtempSync(join(tmpdir(),'ci-perf-archive-test-'));
 try{return modes.map(m=>{if(['normal','race','overhead'].includes(m))return observation(m);for(const s of specialistPlan(m))writeFileSync(join(root,s.file),log(s));return archiveSpecialist(m,id,fixture(m),root)})}
 finally{rmSync(root,{recursive:true,force:true})}
}
test('eight-lane closure resolves exact 32 normal and 13 race cases with specialist phases',()=>{
 const a=bundle(),r=verifyArchives(id,a,jobs);
 assert.equal(r.status,'ISOLATED_EVIDENCE_PASS');assert.equal(r.resolved.length,45);
 assert.equal(r.resolved.filter(x=>x.mode==='normal').length,32);
 assert.equal(r.resolved.filter(x=>x.mode==='race').length,13);
 assert.equal(r.resolved.find(x=>x.test==='TestWB06CopyPostgresRestart').phases.length,3);
 assert.ok(!JSON.stringify(a).includes('sensitive-suffix-never-archive'));
 assert.ok(!JSON.stringify(a).includes('postgresql://'));
});
test('archive stale attempt, missing or duplicate lane, bad checksum, and missing GitHub job fail',()=>{
 const a=bundle();
 assert.throws(()=>verifyArchives({...id,attempt:'2'},a,jobs));
 assert.throws(()=>verifyArchives(id,a.slice(1),jobs));
 assert.throws(()=>verifyArchives(id,[a[0],...a.slice(0,7)],jobs));
 assert.throws(()=>verifyArchives(id,[{...a[0],sha256:'f'.repeat(64)},...a.slice(1)],jobs));
 assert.throws(()=>verifyArchives(id,a,jobs.slice(1)));
});
test('rehashed missing phase, bad specialist package, wrong fixture or missing inventory fail',()=>{
 const a=bundle();
 const edit=(mode,fn)=>a.map(x=>{if(x.body.mode!==mode)return x;const body=copy(x.body);fn(body);return seal(body)});
 assert.throws(()=>verifyArchives(id,edit('restart',b=>b.logs.pop()),jobs));
 assert.throws(()=>verifyArchives(id,edit('d33',b=>b.logs[0].cases[0].package=prefix+'internal/wrong'),jobs));
 assert.throws(()=>verifyArchives(id,edit('media',b=>{b.fixture.facts.pgContainerHash=a[0].body.fixture.facts.pgContainerHash;b.fixture.hash=hashObject(b.fixture.facts)}),jobs));
 assert.throws(()=>verifyArchives(id,edit('normal',b=>b.inventory.packages[0].tests.pop()),jobs));
 assert.throws(()=>verifyArchives(id,edit('normal',b=>b.capture.packages[0].cases[0].status='fail'),jobs));
 assert.throws(()=>verifyArchives(id,edit('overhead',b=>b.pairs[0].baselinePass.pop()),jobs));
});
test('specialist parser requires exact names, package terminal and zero skip/failure',()=>{
 const s=specialistPlan('s3')[0],raw=log(s);
 assert.equal(parseSpecialistLog(raw,s).length,2);
 assert.throws(()=>parseSpecialistLog(raw+'--- SKIP: TestExtra (0.00s)\n',s));
 assert.throws(()=>parseSpecialistLog(raw+'--- PASS: TestExtra (0.00s)\n',s));
 assert.throws(()=>parseSpecialistLog(raw.replace('0.01s\n','(cached)\n'),s));
 assert.throws(()=>parseSpecialistLog(raw.replace(s.cases[0].package,prefix+'internal/wrong'),s));
});
test('artifact reader requires exact attempt directory and one bounded JSON file per lane',()=>{
 const root=mkdtempSync(join(tmpdir(),'ci-perf-archive-read-'));
 try{const a=bundle();for(const x of a){const m=x.body.mode,dir=join(root,'ci-perf-10-1-'+m);mkdirSync(dir);writeFileSync(join(dir,m+'.json'),JSON.stringify(x))}
 assert.equal(readArchives(root,id).length,8);
 writeFileSync(join(root,'ci-perf-10-1-normal','raw.log'),'not allowed');
 assert.throws(()=>readArchives(root,id));
 }finally{rmSync(root,{recursive:true,force:true})}
});
