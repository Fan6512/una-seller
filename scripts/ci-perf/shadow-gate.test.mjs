import {test} from 'node:test';
import assert from 'node:assert/strict';
import {spawnSync} from 'node:child_process';
import {fileURLToPath} from 'node:url';

const gate = fileURLToPath(new URL('./shadow-gate.sh', import.meta.url));
const jobs = ['CORE','WH_CLAIMS','MELI_RACE','WB_PACING','WB_PG','MEDIA_S3','PG_GUARDS','RESTART','DESKTOP_TESTS','DESKTOP_BUILD'];
const full = {SCOPE_RESULT:'success',BACKEND:'true',DESKTOP:'true',WB_D33:'true',WB_D34B:'true',PERSISTENCE:'true',...Object.fromEntries(jobs.map(j=>[j,'success']))};
function run(values,expected) {
  const result = spawnSync('bash',[gate],{env:{...process.env,...values},encoding:'utf8'});
  assert.ifError(result.error);
  assert.equal(result.status,expected,result.stdout+result.stderr);
}
test('all required shadow jobs succeed',()=>run(full,0));
test('each required job fails closed on failure, cancellation, skip or missing result',()=>{
  for(const job of jobs) for(const state of ['failure','cancelled','skipped','']) run({...full,[job]:state},1);
});
test('scope failure, cancellation or invalid boolean fails closed',()=>{
  for(const status of ['failure','cancelled','skipped','']) run({...full,SCOPE_RESULT:status},1);
  for(const key of ['BACKEND','DESKTOP','WB_D33','WB_D34B','PERSISTENCE']) run({...full,[key]:'unknown'},1);
});
test('backend without conditional specialist scope accepts only expected skips',()=>{
  const scoped={...full,WB_D33:'false',WB_D34B:'false',PERSISTENCE:'false',WB_PACING:'skipped',WB_PG:'skipped',RESTART:'skipped'};
  run(scoped,0);
  run({...scoped,WB_PACING:'success'},1);
  run({...scoped,RESTART:'failure'},1);
});
test('D3.3-only scope still requires WB PG job',()=>{
  const scoped={...full,WB_D34B:'false',WB_PACING:'skipped'};
  run(scoped,0);
  run({...scoped,WB_PG:'skipped'},1);
});
test('all modules excluded requires all jobs to be skipped',()=>{
  const scoped={...full,BACKEND:'false',DESKTOP:'false',WB_D33:'false',WB_D34B:'false',PERSISTENCE:'false',...Object.fromEntries(jobs.map(j=>[j,'skipped']))};
  run(scoped,0);
  run({...scoped,PERSISTENCE:'true'},1);
  run({...scoped,CORE:'success'},1);
});
