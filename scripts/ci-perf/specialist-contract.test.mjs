import {test} from 'node:test';
import assert from 'node:assert/strict';
import {specialistCases,specialistFor,observeCompatibility} from './specialist-contract.mjs';
const prefix='github.com/Fan6512/una-seller/backend/';
const pkg=prefix+'internal/meli',name='TestWB06CopyPostgresRestart';
const report={issues:[],packages:[{package:pkg,cases:[{test:name,status:'skip'}]}]};
const error={code:'test-not-pass',detail:{package:pkg,test:name,status:'skip'}};
const failed={ok:false,errors:[error]};
test('exact 32 normal and 13 meli specialist cases, no wildcard',()=>{
 const all=Object.values(specialistCases).flat();
 assert.equal(all.length,32);assert.equal(all.filter(([p])=>p==='internal/meli').length,13);
 assert.equal(new Set(all.map(x=>x.join(':'))).size,32);
 for(const [mode,cases] of Object.entries(specialistCases))for(const [p,t] of cases)assert.equal(specialistFor(prefix+p,t),mode);
 assert.equal(specialistFor(pkg,name+'/sub'),null);assert.equal(specialistFor(pkg,name+'Extra'),null);
});
test('strict false stays pending, not PASS',()=>{assert.equal(observeCompatibility(report,failed,0).status,'SPECIALIST_PENDING');assert.equal(failed.ok,false)});
test('unknown skips, extra errors, duplicate errors, raw parse or process failure remain red',()=>{
 assert.equal(observeCompatibility({issues:[],packages:[{package:pkg,cases:[{test:'TestUnknown',status:'skip'}]}]},failed,0).status,'FAIL');
 assert.equal(observeCompatibility(report,{ok:false,errors:[{...error,code:'cached-or-unknown-package'}]},0).status,'FAIL');
 assert.equal(observeCompatibility(report,{ok:false,errors:[error,error]},0).status,'FAIL');
 assert.equal(observeCompatibility({...report,issues:[{code:'orphan-subtest'}]},failed,0).status,'FAIL');
 assert.equal(observeCompatibility(report,failed,1).status,'FAIL');
 assert.equal(observeCompatibility(report,{ok:true,errors:[]},0).status,'FAIL');
});
test('clean full pass only with zero skips and errors',()=>assert.equal(observeCompatibility({issues:[],packages:[{package:pkg,cases:[{test:name,status:'pass'}]}]},{ok:true,errors:[]},0).status,'PASS'));
