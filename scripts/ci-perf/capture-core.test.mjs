import {test} from 'node:test';
import assert from 'node:assert/strict';
import {validatePlan,parsePackageList,parseTestList,verifyJobs} from './capture-core.mjs';
test('plan rejects unsupported or repeated flags and package injection',()=>{
 assert.throws(()=>validatePlan({packages:['-exec=x'],flags:[]}));
 assert.throws(()=>validatePlan({packages:['./p'],flags:['-count=2']}));
 assert.throws(()=>validatePlan({packages:['./p'],flags:['-run=TestA/sub']}));
 assert.throws(()=>validatePlan({packages:['./p'],flags:['-p=1','-p=2']}));
 assert.doesNotThrow(()=>validatePlan({packages:['./...'],flags:['-race','-count=1','-p=1']}));
});
test('inventory requires real terminal and rejects empty, cached or ambiguous output',()=>{
 assert.deepEqual(parsePackageList('empty 0 0\np 1 0\n'),[{package:'empty',noTests:true},{package:'p',noTests:false}]);
 assert.deepEqual(parseTestList('TestA\nTestSkip\nok  p  0.003s\n','p'),['TestA','TestSkip']);
 for(const raw of ['ok p 0.1s','TestA\nok p (cached)','TestA\nTestA\nok p 0.1s','secret\nTestA\nok p 0.1s'])assert.throws(()=>parseTestList(raw,'p'));
});
const identity=Object.fromEntries(['repository','runId','attempt','headSha','checkoutSha','workflowSha','scopeHash','inventoryHash'].map(k=>[k,k]));
const contract={schema:1,identity,jobs:[{id:'normal',policy:'required'},{id:'desktop',policy:'scope-excluded',reason:'unchanged'}]};
const actual={schema:1,identity,scope:{result:'success',identity},jobs:[{id:'normal',identity,result:'success'},{id:'desktop',identity,result:'skipped',reason:'unchanged'}]};
test('job success and explicit exclusion',()=>assert.equal(verifyJobs(contract,actual).ok,true));
for(const result of ['failure','cancelled','skipped','neutral','timed_out'])test('required '+result,()=>assert.equal(verifyJobs(contract,{...actual,jobs:[{...actual.jobs[0],result},actual.jobs[1]]}).ok,false));
test('scope failure, missing job, wrong reason, stale job',()=>{
 assert.equal(verifyJobs(contract,{...actual,scope:{...actual.scope,result:'failure'}}).ok,false);
 assert.equal(verifyJobs(contract,{...actual,jobs:actual.jobs.slice(0,1)}).ok,false);
 assert.equal(verifyJobs(contract,{...actual,jobs:[actual.jobs[0],{...actual.jobs[1],reason:'other'}]}).ok,false);
 assert.equal(verifyJobs(contract,{...actual,jobs:[{...actual.jobs[0],identity:{...identity,attempt:'old'}},actual.jobs[1]]}).ok,false);
});
