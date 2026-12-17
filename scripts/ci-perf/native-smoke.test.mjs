import {test} from 'node:test';
import assert from 'node:assert/strict';
import {mkdtempSync,mkdirSync,writeFileSync,readFileSync,rmSync} from 'node:fs';
import {tmpdir} from 'node:os';
import {join} from 'node:path';
import {fileURLToPath} from 'node:url';
import {spawnSync} from 'node:child_process';
import {verifyEvidence} from './evidence.mjs';

const cli=fileURLToPath(new URL('./capture.mjs',import.meta.url));
test('native Go inventory/capture, no-test package, actual failure, hash tamper and dirty checkout',{timeout:240000},()=>{
 const root=mkdtempSync(join(tmpdir(),'ci-perf-smoke-')),repo=join(root,'repo');
 const cmd=(bin,args,cwd=repo)=>spawnSync(bin,args,{cwd,encoding:'utf8',timeout:120000,maxBuffer:4*1024*1024,env:{...process.env,GOFLAGS:'',GOWORK:'off',GIT_CONFIG_NOSYSTEM:'1'}});
 const ok=(bin,args,cwd)=>{const r=cmd(bin,args,cwd);assert.equal(r.status,0,r.stderr);return r.stdout.trim()};
 const json=p=>JSON.parse(readFileSync(p,'utf8'));
 const planPath=join(root,'plan.json');
 try{
  mkdirSync(repo);mkdirSync(join(repo,'p'));mkdirSync(join(repo,'empty'));
  writeFileSync(join(repo,'go.mod'),'module example.local/lab\n\ngo 1.23\n');
  writeFileSync(join(repo,'empty','empty.go'),'package empty\n');
  writeFileSync(join(repo,'p','p_test.go'),'package p\nimport "testing"\nfunc TestA(t *testing.T){t.Run("sub",func(t *testing.T){t.Parallel()})}\nfunc TestFail(t *testing.T){t.Fatal("synthetic failure")}\nfunc TestSkip(t *testing.T){t.Skip("synthetic skip")}\n');
  ok('git',['init','-q']);ok('git',['add','.']);ok('git',['-c','user.name=CI','-c','user.email=ci@example.invalid','commit','-qm','fixture']);
  const checkout=ok('git',['rev-parse','HEAD']);
  const identity={repository:'owner/repo',runId:'1',attempt:'1',headSha:checkout,checkoutSha:checkout,workflowSha:'a'.repeat(40),scopeHash:'b'.repeat(64),inventoryHash:'c'.repeat(64)};
  const plan={id:'normal',identity,mode:'normal',fixture:'local',packages:['./...'],flags:['-count=1','-run=^TestA$']};
  const setPlan=p=>writeFileSync(planPath,JSON.stringify(p));
  const run=(mode,p,out)=>{setPlan(p);return cmd(process.execPath,[cli,mode,repo,planPath,out])};
  const inv=join(root,'inventory.json'),out=join(root,'pass');
  assert.equal(run('inventory',plan,inv).status,0);
  assert.equal(run('capture',plan,out).status,0);
  const inventory=json(inv),report=json(join(out,'invocation.json'));
  assert.deepEqual(inventory.packages.map(p=>[p.package,p.tests]),[['example.local/lab/empty',[]],['example.local/lab/p',['TestA']]]);
  const contract={schema:1,identity,invocations:[inventory]},evidence={schema:1,identity,invocations:[report]};
  assert.equal(verifyEvidence(contract,evidence).ok,true,JSON.stringify(verifyEvidence(contract,evidence)));
  const hash=join(out,'invocation.sha256'),file=join(out,'invocation.json');
  assert.equal(cmd(process.execPath,[cli,'verify-hash',file,hash,join(root,'hash-pass.json')]).status,0);
  writeFileSync(file,readFileSync(file,'utf8')+' ');
  assert.notEqual(cmd(process.execPath,[cli,'verify-hash',file,hash,join(root,'hash-fail.json')]).status,0);
  const fail=join(root,'fail');
  assert.notEqual(run('capture',{...plan,flags:['-count=1','-run=^TestFail$']},fail).status,0);
  assert.notEqual(json(join(fail,'invocation.json')).exitCode,0);
  const skip=join(root,'skip');
  assert.equal(run('capture',{...plan,flags:['-count=1','-run=^TestSkip$']},skip).status,0);
  assert.equal(json(join(skip,'invocation.json')).report.packages.find(p=>p.package.endsWith('/p')).cases[0].status,'skip');
  writeFileSync(join(repo,'p','extra.go'),'package p\n');
  assert.notEqual(run('inventory',plan,join(root,'dirty.json')).status,0);
 }finally{rmSync(root,{recursive:true,force:true})}
});
