import {test} from 'node:test';
import assert from 'node:assert/strict';
import {readFileSync} from 'node:fs';
import {specialistCases} from './specialist-contract.mjs';
const read=p=>readFileSync(new URL('../../'+p,import.meta.url),'utf8');
const workflow=read('.github/workflows/ci-perf-02a-experiment.yml');
const original=read('.github/workflows/wh-perf-01a.yml');
test('experiment requires all observation and specialist jobs with independent PG and bounded concurrency',()=>{
 const modes=['normal','race','overhead','d33','media','s3','restart','wh'];
 assert.ok(workflow.includes('mode: ['+modes.join(', ')+']'));
 assert.ok(workflow.includes("CI_PERF_REQUIRED_JOBS: '"+JSON.stringify(modes.map(m=>'real-'+m))+"'"));
 assert.ok(workflow.includes('max-parallel: 1'));
 assert.ok(workflow.includes('image: postgres:17'));
 assert.ok(workflow.includes("paths: ['scripts/ci-perf/experiment-request.json']"));
 assert.ok(workflow.includes('needs: real-experiment'));
 for(const m of Object.keys(specialistCases)){
  assert.ok(workflow.includes("if: matrix.mode == '"+m+"'"));
  for(const [,name] of specialistCases[m])assert.ok(workflow.includes(name),'missing '+m+' '+name);
 }
});
test('WH source acceptance shell blocks remain verbatim',()=>{
 const source=original.slice(original.indexOf('      - name: Record isolated runner and source'));
 const blocks=source.trimEnd().split(/(?=^      - name: )/m).filter(Boolean);
 assert.equal(blocks.length,4);
 for(const block of blocks){
  const run=block.slice(block.indexOf('        run: |')).trimEnd();
  assert.ok(workflow.includes(run),'WH source acceptance body drift');
 }
});
