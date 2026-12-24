import {test} from 'node:test';
import assert from 'node:assert/strict';
import {readFileSync} from 'node:fs';
import {createHash} from 'node:crypto';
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
// The retired experiment contains the original four acceptance bodies; live
// WH gained U4.4/U4.5 in #289/#301. Keep each original body byte-for-byte
// (apart from checkout newline/trailing whitespace), and bind both later gates.
const oldNames=[
 'Record isolated runner and source',
 'Run three isolated baseline rounds with evidence',
 'Run A2 and A3 isolated baseline rounds',
 'Run R1-R8 commercial and bounded-wait closure rounds',
];
const newNames=[
 'Run U4.4 open_r100_d50 A/B isolated experiment',
 'Upload U4.4 A/B raw log',
 'Run U4.5 open_r500 targeted A/B diagnosis',
 'Upload U4.5 open_r500 raw log',
];
const steps=text=>text.replaceAll('\r\n','\n').split(/(?=^      - )/m).map(block=>block.trimEnd());
function namedStep(blocks,name){
 const matching=blocks.filter(block=>block.split('\n',1)[0]==='      - name: '+name);
 assert.equal(matching.length,1,'missing or duplicate step: '+name);
 return matching[0];
}
function shellBody(block){
 const mark='        run: |\n';
 const index=block.indexOf(mark);
 assert.ok(index>=0&&block.slice(index+mark.length).trim(),'missing or empty shell body');
 return block.slice(index);
}
test('WH original acceptance shell blocks remain verbatim and all eight live steps remain ordered',()=>{
 const live=steps(original), archived=steps(workflow);
 const expected=[...oldNames,...newNames];
 const originalStart=live.indexOf(namedStep(live,oldNames[0]));
 assert.deepEqual(live.slice(originalStart).map(block=>block.split('\n',1)[0]),expected.map(name=>'      - name: '+name));
 for(const name of oldNames){
  const current=namedStep(live,name), historical=namedStep(archived,name);
  assert.equal(shellBody(current),shellBody(historical),'WH source acceptance body drift: '+name);
  assert.equal(current.slice(0,current.indexOf('        run: |')).trimEnd(),'      - name: '+name,'unexpected condition on required live step');
 }
});

test('WH U4.4/U4.5 complete A/B shell gates and raw log failure preservation remain intact',()=>{
 const live=steps(original);
 const runs=[
  {name:newNames[0],condition:'',hash:'e020d98d3c6e9fd0bf0d719e532be7dc9f9a53c7d8cd1ac3a94534ed0b1e2c89'},
  {name:newNames[2],condition:'\n        if: ${{ !cancelled() }}',hash:'cb9cc2cfac54b4e1f04989362c3b45546aef3038faa279d894a7ce6a864fb593'},
 ];
 for(const {name,condition,hash} of runs){
  const block=namedStep(live,name);
  assert.equal(block.slice(0,block.indexOf('        run: |')).trimEnd(),'      - name: '+name+condition);
  // Whole shell body includes exact flags, rounds, cold/warm cases,
  // no-SKIP/FAIL checks, request counts and U4.4 attempt conservation.
  assert.equal(createHash('sha256').update(shellBody(block)).digest('hex'),hash,'A/B evidence gate drift: '+name);
 }
 for(const [name,stem] of [[newNames[1],'wh-perf-u44-ab'],[newNames[3],'wh-perf-u45-r500']]){
  const block=namedStep(live,name).replace(/(?<=uses: actions\/upload-artifact@)[0-9a-f]{40}(?: # [^\n]+)?/,'<pinned-sha>');
  assert.deepEqual(block.split('\n'),[
   '      - name: '+name,
   '        if: always()',
   '        uses: actions/upload-artifact@<pinned-sha>',
   '        with:',
   '          name: '+stem+'-${{ github.sha }}',
   '          path: ${{ runner.temp }}/'+stem+'.log',
   '          if-no-files-found: ignore',
   '          retention-days: 30',
  ]);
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
