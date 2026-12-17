#!/usr/bin/env node
import { spawnSync } from 'node:child_process';
import { createHash } from 'node:crypto';
import { mkdirSync, readFileSync, writeFileSync, statSync, realpathSync } from 'node:fs';
import { resolve, join, dirname, basename, relative, isAbsolute, sep } from 'node:path';
import { performance } from 'node:perf_hooks';
import { validatePlan, parsePackageList, parseTestList, verifyJobs } from './capture-core.mjs';
import { parseGoJSON } from './evidence.mjs';
import { runBounded } from './bounded-process.mjs';
import { checkPlanFixture } from './fixture.mjs';

const MAX = 128 * 1024 * 1024;
const sha = data => createHash('sha256').update(data).digest('hex');
const json = p => JSON.parse(readFileSync(p,'utf8'));
const encode = x => JSON.stringify(x,null,2)+'\n';
const write = (p,data) => writeFileSync(p,data,{flag:'wx',mode:0o600});
const proc = (cwd,cmd,args) => {
  const r=spawnSync(cmd,args,{cwd,encoding:'utf8',maxBuffer:MAX,timeout:600000,windowsHide:true});
  if(r.error||r.status!==0||r.signal)throw Error('subprocess-failed');
  return r.stdout;
};
function checkCheckout(cwd,identity) {
  if(!identity||!/^[0-9a-f]{40}$/.test(identity.checkoutSha))throw Error('invalid-checkout');
  if(proc(cwd,'git',['rev-parse','HEAD']).trim()!==identity.checkoutSha)throw Error('checkout-mismatch');
  // Require a clean, dedicated checkout. Keep every evidence file outside it.
  if(proc(cwd,'git',['status','--porcelain','--untracked-files=all']).trim())throw Error('dirty-checkout');
  if(proc(cwd,'git',['ls-files','--others','--ignored','--exclude-standard']).trim())throw Error('ignored-files-in-checkout');
  if(process.env.GOFLAGS?.trim())throw Error('unexpected-goflags');
  if(!['','off'].includes(process.env.GOWORK||''))throw Error('unexpected-gowork');
  if(!['','off'].includes(proc(cwd,'go',['env','GOWORK']).trim()))throw Error('effective-gowork');
  if(proc(cwd,'go',['env','GOFLAGS']).trim())throw Error('effective-goflags');
}
function outsideCheckout(cwd,out) {
  const root=realpathSync(proc(cwd,'git',['rev-parse','--show-toplevel']).trim());
  // Parent must exist; canonicalize it before opening a new file or directory.
  const target=join(realpathSync(dirname(out)),basename(out));
  const rel=relative(root,target);
  if(rel===''||(!isAbsolute(rel)&&rel!=='..'&&!rel.startsWith('..'+sep)))throw Error('output-inside-checkout');
  return target;
}
function inventory(cwd,p) {
  validatePlan(p);checkCheckout(cwd,p.identity);checkPlanFixture(cwd,p);
  const tag=p.flags.filter(x=>x==='-race'||x.startsWith('-tags='));
  const rows=parsePackageList(proc(cwd,'go',['list',...tag,'-f','{{.ImportPath}} {{len .TestGoFiles}} {{len .XTestGoFiles}}',...p.packages]));
  const selection=p.flags.find(x=>x.startsWith('-run='))?.slice(5)||'.';
  for(const row of rows){
    if(row.noTests){row.tests=[];continue}
    const flags=p.flags.filter(x=>x==='-race'||x.startsWith('-tags='));
    row.tests=parseTestList(proc(cwd,'go',['test',...flags,'-count=1','-list',selection,row.package]),row.package);
  }
  checkCheckout(cwd,p.identity);checkPlanFixture(cwd,p);
  return {schema:1,id:p.id,mode:p.mode,fixture:p.fixture,identity:p.identity,flags:p.flags,packageArgs:p.packages,packages:rows};
}
async function capture(cwd,p,out) {
  validatePlan(p);checkCheckout(cwd,p.identity);checkPlanFixture(cwd,p);
  if(typeof p.id!=='string'||!p.id||typeof p.mode!=='string'||!p.mode||typeof p.fixture!=='string'||!p.fixture)throw Error('invalid-invocation');
  out=outsideCheckout(cwd,out);
  mkdirSync(out,{mode:0o700});
  const raw=join(out,'raw.private.jsonl'),stderr=join(out,'stderr.private.log');
  const start=new Date().toISOString(),begin=performance.now();
  const r=await runBounded('go',['test','-json',...p.flags,...p.packages],{cwd,stdout:raw,stderr,limit:MAX});
  const exitCode=Number.isInteger(r.status)?r.status:1;
  let postCheckoutClean=false;
  try{checkCheckout(cwd,p.identity);checkPlanFixture(cwd,p);postCheckoutClean=true}catch{}
  const meta={schema:1,id:p.id,mode:p.mode,fixture:p.fixture,identity:p.identity,exitCode,postCheckoutClean,signal:r.signal||null,spawnError:!!r.error,resourceFailure:r.resourceFailure,start,end:new Date().toISOString(),elapsedMs:performance.now()-begin,flags:p.flags,packageArgs:p.packages,goVersion:proc(cwd,'go',['version']).trim(),nodeVersion:process.version};
  // Raw output remains private. No raw stderr/stdout is printed or copied into public reports.
  if(r.resourceFailure||statSync(raw).size+statSync(stderr).size>MAX){write(join(out,'failure.json'),encode({...meta,reason:r.resourceFailure||'capture-size-limit'}));return exitCode||1;}
  const buf=readFileSync(raw),report=parseGoJSON(buf.toString('utf8'));
  const result=encode({...meta,rawSha256:sha(buf),stderrSha256:sha(readFileSync(stderr)),report});
  write(join(out,'invocation.json'),result);
  write(join(out,'invocation.sha256'),sha(result)+'\n');
  return exitCode||(r.error||r.signal||!postCheckoutClean||report.issues.length?1:0);
}
const [mode,a,b,c,...extra]=process.argv.slice(2);
try{
  if(extra.length||!a||!b||!c)throw Error('usage');
  if(mode==='inventory'){const cwd=resolve(a),out=outsideCheckout(cwd,resolve(c));write(out,encode(inventory(cwd,json(b))));}
  else if(mode==='capture'){process.exitCode=await capture(resolve(a),json(b),resolve(c));}
  else if(mode==='jobs'){const result=verifyJobs(json(a),json(b));write(resolve(c),encode(result));process.exitCode=result.ok?0:1;}
  else if(mode==='verify-hash'){
    const actual=sha(readFileSync(a)),expected=readFileSync(b,'utf8').trim();
    const ok=/^[0-9a-f]{64}$/.test(expected)&&actual===expected;
    write(resolve(c),encode({ok}));process.exitCode=ok?0:1;
  }else throw Error('usage');
}catch{console.error('ci-perf capture: invalid input, subprocess or I/O failure');process.exitCode=1;}
