import {test} from 'node:test';
import assert from 'node:assert/strict';
import {readFileSync} from 'node:fs';
import {specialistCases} from './specialist-contract.mjs';
import {TOOLCHAIN} from './toolchain.mjs';
const read=p=>readFileSync(new URL('../../'+p,import.meta.url),'utf8');
const workflow=read('scripts/ci-perf/archive/ci-perf-02a-experiment.yml');
const original=read('.github/workflows/wh-perf-01a.yml');
test('experiment requires all observation and specialist jobs with independent PG and bounded concurrency',()=>{
 const modes=['normal','race','overhead','d33','media','s3','restart','wh'];
 assert.ok(workflow.includes('mode: ['+modes.join(', ')+']'));
 assert.ok(workflow.includes("CI_PERF_REQUIRED_JOBS: '"+JSON.stringify(modes.map(m=>'real-'+m))+"'"));
 assert.ok(workflow.includes('max-parallel: 1'));
 assert.ok(workflow.includes('image: '+TOOLCHAIN.pgImageRef));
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

test('fixture and redacted exact-attempt archive workflow wiring',()=>{
 assert.ok(workflow.includes('node scripts/ci-perf/fixture-cli.mjs record'));
 assert.ok(workflow.includes('node scripts/ci-perf/fixture-cli.mjs verify'));
 assert.ok(workflow.includes('node scripts/ci-perf/archive-specialist.mjs'));
 assert.ok(workflow.includes('actions/upload-artifact@v4'));
 assert.ok(workflow.includes('actions/download-artifact@v4'));
 assert.ok(workflow.includes('ci-perf-${{ github.run_id }}-${{ github.run_attempt }}-${{ matrix.mode }}'));
 assert.ok(workflow.includes('ci-perf-${{ github.run_id }}-${{ github.run_attempt }}-*'));
 assert.ok(workflow.includes('path: ${{ runner.temp }}/ci-perf-public/${{ matrix.mode }}.json'));
 assert.ok(workflow.includes('path: ${{ runner.temp }}/ci-perf-closure.json'));
 assert.ok(!workflow.includes('path: ${{ runner.temp }}/**'));
 assert.equal((workflow.match(/retention-days: 7/g)||[]).length,2);
 assert.ok(workflow.includes('if-no-files-found: error'));
});

test('isolated workflows pin exact Go, Node and PostgreSQL, no floating versions',()=>{
 const smoke=read('scripts/ci-perf/archive/ci-perf-02a-smoke.yml');
 for(const w of [workflow,smoke]){
  assert.equal((w.match(/node-version: /g)||[]).length,2);
  assert.equal((w.match(new RegExp("node-version: '"+TOOLCHAIN.node.replaceAll('.','\\.')+"'","g"))||[]).length,2);
  assert.ok(w.includes("go-version: '"+TOOLCHAIN.go+"'"));
  assert.ok(w.includes("GOTOOLCHAIN: 'local'"));
  assert.ok(!w.includes('go-version-file:'));
 }
 assert.ok(workflow.includes('image: '+TOOLCHAIN.pgImageRef));
});
