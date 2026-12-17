import {test} from 'node:test';
import assert from 'node:assert/strict';
import {mkdtempSync,rmSync,statSync,readFileSync} from 'node:fs';
import {tmpdir} from 'node:os';
import {join} from 'node:path';
import {runBounded} from './bounded-process.mjs';
async function fixture(code,options={},verify){
 const root=mkdtempSync(join(tmpdir(),'ci-perf-bound-')),stdout=join(root,'o'),stderr=join(root,'e');
 try{const r=await runBounded(process.execPath,['-e',code],{cwd:root,stdout,stderr,limit:1024,timeout:4000,...options});verify(r,stdout,stderr)}
 finally{rmSync(root,{recursive:true,force:true})}
}
test('bounded process preserves exit status and both private streams',async()=>fixture("process.stdout.write('abc');process.stderr.write('def');process.exitCode=7",{},(r,o,e)=>{assert.equal(r.status,7);assert.equal(r.resourceFailure,null);assert.equal(readFileSync(o,'utf8'),'abc');assert.equal(readFileSync(e,'utf8'),'def')}));
test('live combined output cap kills a flooding child',async()=>fixture("setInterval(()=>{process.stdout.write('x'.repeat(800));process.stderr.write('y'.repeat(800))},5)",{},(r,o,e)=>{assert.equal(r.resourceFailure,'output-limit');assert.ok(statSync(o).size+statSync(e).size<=1024);assert.notEqual(r.status,0)}));
test('deadline kills process group including inherited-pipe descendant',async()=>fixture("require('node:child_process').spawn(process.execPath,['-e','setInterval(()=>{},1000)'],{stdio:'inherit'});setInterval(()=>{},1000)",{timeout:350},r=>{assert.equal(r.resourceFailure,'timeout');assert.notEqual(r.status,0)}));
test('spawn failure is red',async()=>{const root=mkdtempSync(join(tmpdir(),'ci-perf-bound-'));try{const r=await runBounded(join(root,'missing'),[],{cwd:root,stdout:join(root,'o'),stderr:join(root,'e')});assert.equal(r.error,true);assert.notEqual(r.status,0)}finally{rmSync(root,{recursive:true,force:true})}});
