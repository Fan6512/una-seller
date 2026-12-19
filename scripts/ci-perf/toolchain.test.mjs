import {test} from 'node:test';
import assert from 'node:assert/strict';
import {TOOLCHAIN,assertPinnedVersions,assertPinnedPG,verifyFixtureParity} from './toolchain.mjs';
import {diagnosticCode} from './diagnostic.mjs';
const f=(i)=>({pgContainerHash:String(i),pgImage:'image-id',pgVersion:TOOLCHAIN.pgVersion,runtime:{go:{GOOS:'linux',GOVERSION:'go'+TOOLCHAIN.go},node:'v'+TOOLCHAIN.node,runnerOS:'Linux',runnerArch:'X64'}});
const fresh=()=>Array.from({length:8},(_,i)=>f(i));
test('fixed toolchain accepts uniform independent fixtures',()=>assert.doesNotThrow(()=>verifyFixtureParity(fresh())));
test('historical mixed Go version is rejected before cross-job closure',()=>{
 const a=fresh();a[0].runtime.go.GOVERSION='go1.26.11';
 assert.throws(()=>verifyFixtureParity(a),{message:'fixture-go-drift'});
});
test('Node-only drift, reused PG container, PG image and architecture drift rejected',()=>{
 for(const [code,change] of [
  ['fixture-node-drift',a=>a[0].runtime.node='v22.23.5'],
  ['fixture-container-reused',a=>a[0].pgContainerHash=a[1].pgContainerHash],
  ['fixture-pg-drift',a=>a[0].pgImage='other-image'],
  ['fixture-runner-drift',a=>a[0].runtime.runnerArch='ARM64']
 ]){const a=fresh();change(a);assert.throws(()=>verifyFixtureParity(a),{message:code})}
});
test('uniform but unapproved versions do not satisfy pinned contract',()=>{
 const a=fresh();for(const x of a)x.runtime.go.GOVERSION='go1.26.11';
 assert.throws(()=>verifyFixtureParity(a),{message:'fixture-unpinned-go'});
 assert.throws(()=>assertPinnedVersions('go'+TOOLCHAIN.go,'v22.23.5'),{message:'fixture-unpinned-node'});
 assert.throws(()=>assertPinnedPG('PostgreSQL 17.11'),{message:'fixture-unpinned-pg'});
});
test('diagnostics expose only static allowed reason codes, never arbitrary messages',()=>{
 for(const code of ['fixture-go-drift','fixture-node-drift','fixture-pg-image-not-pinned','missing-archive-directory','archive-checksum'])assert.equal(diagnosticCode(Error(code)),code);
 assert.equal(diagnosticCode(Error('arbitrary sensitive message')),'internal-error');
 assert.equal(diagnosticCode({message:'fixture-go-drift'}),'internal-error');
});
