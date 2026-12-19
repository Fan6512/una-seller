// Reviewer-side pure verifier, NOT a protected GitHub check.
// Use a separately reviewed immutable copy; never execute candidate code with privileged credentials.
export const REPO='Fan6512/una-seller';
const sha=x=>typeof x==='string'&&/^[a-f0-9]{40}$/.test(x);
const id=x=>Number.isSafeInteger(x)&&x>0;
const assert=(v,m)=>{if(!v)throw Error(m)};
const back=['CI lane · Core','CI lane · WH and CS-05','CI lane · Meli Race','CI lane · Media Race and S3','CI lane · PG17 migration finance and guards'];
export function inventory(scope){
 for(const k of ['backend','desktop','extension','persistence','wb06d33','wb06d34b'])assert(typeof scope?.[k]==='boolean','invalid-scope');
 assert(scope.backend||!(scope.persistence||scope.wb06d33||scope.wb06d34b),'inconsistent-scope');
 const result=new Map([['Documentation consistency',true],['Changed Files',true],['Go Backend',true],['Desktop Frontend',true],['Browser Extension MV3',scope.extension]]);
 for(const n of back)result.set(n,scope.backend);
 result.set('CI lane · WB06 default pacing',scope.backend&&scope.wb06d34b);
 result.set('CI lane · WB06 PG17 and D3.3',scope.backend&&(scope.wb06d33||scope.wb06d34b));
 result.set('CI lane · PG17 restart',scope.backend&&scope.persistence);
 result.set('CI lane · Desktop unit tests',scope.desktop);
 result.set('CI lane · Desktop browser and build',scope.desktop);
 return result;
}
// Parse an actual output record, not the echoed shell command. Require exactly
// one record, bound to the reviewed run, attempt and checkout.
function checkoutRecord(log,expected){
 assert(typeof log==='string','missing-checkout-log');
 const records=log.split(/\r?\n/).map(line=>line.replace(/^\uFEFF?\d{4}-\d{2}-\d{2}T[\d:.]+Z /,'')).filter(line=>line.startsWith('ci_checkout='));
 assert(records.length===1,'missing-or-duplicate-checkout-log');
 const m=/^ci_checkout=([a-f0-9]{40}) run=([1-9]\d*) attempt=([1-9]\d*)$/.exec(records[0]);
 assert(m&&m[1]===expected.checkout&&m[2]===String(expected.runId)&&m[3]===String(expected.attempt),'wrong-checkout-log-identity');
}
export function verify(expected,run,jobs,observation){
 assert(expected.repository===REPO&&id(expected.runId)&&id(expected.attempt)&&id(expected.workflowId)&&sha(expected.head)&&sha(expected.checkout)&&sha(expected.base)&&sha(expected.workflowBlob)&&sha(expected.headTree),'invalid-review-contract');
 assert(['push','pull_request'].includes(expected.event),'invalid-event');
 assert(expected.event!=='push'||expected.checkout===expected.head,'push-checkout-mismatch');
 assert(observation?.workflowBlob===expected.workflowBlob,'workflow-bytes-mismatch');
 assert(observation?.latestAttempt===expected.attempt,'stale-attempt');
 assert(observation.checkoutTree===expected.headTree,'checkout-tree-mismatch');
 assert(run.id===expected.runId&&run.run_attempt===expected.attempt&&run.workflow_id===expected.workflowId&&run.path==='.github/workflows/ci.yml'&&run.event===expected.event&&run.head_sha===expected.head&&run.repository?.full_name===REPO&&run.head_repository?.full_name===REPO&&run.status==='completed'&&run.conclusion==='success','run-identity-or-result');
 assert(expected.event!=='push'||run.head_branch==='main','not-main-push');
 if(expected.event==='pull_request'){
   assert(Array.isArray(observation.checkoutParents)&&observation.checkoutParents.length===2&&observation.checkoutParents[0]===expected.base&&observation.checkoutParents[1]===expected.head,'checkout-parent-mismatch');
   assert(id(expected.pr)&&Array.isArray(run.pull_requests)&&run.pull_requests.some(p=>p.number===expected.pr&&p.head?.sha===expected.head&&p.base?.sha===expected.base&&p.base?.ref==='main'),'pr-base-head-mismatch');
 }
 const wanted=inventory(expected.scope);
 assert(Array.isArray(jobs)&&jobs.length===wanted.size,'wrong-job-count');
 const seen=new Set(),ids=new Set();
 for(const j of jobs){
   assert(id(j.id)&&!ids.has(j.id)&&j.run_id===expected.runId&&j.run_attempt===expected.attempt&&j.head_sha===expected.head&&j.status==='completed','job-identity');
   ids.add(j.id);
   assert(wanted.has(j.name)&&!seen.has(j.name),'unexpected-or-duplicate-job');
   seen.add(j.name);
   const required=wanted.get(j.name);
   assert(j.conclusion===(required?'success':'skipped'),'job-result');
   if(required){
     const aggregate={'Go Backend':'Verify applicable backend lane results','Desktop Frontend':'Verify applicable desktop lane results'}[j.name];
     const stepName=aggregate||'Verify actual checkout identity';
     const steps=Array.isArray(j.steps)?j.steps.filter(s=>s.name===stepName):[];
     assert(steps.length===1&&steps[0].status==='completed'&&steps[0].conclusion==='success','missing-or-invalid-required-step');
     if(!aggregate)checkoutRecord(observation.jobLogs?.[String(j.id)],expected);
   }
 }
 return {ok:true,jobCount:seen.size,runId:expected.runId,attempt:expected.attempt};
}
// Inputs must come from an independent reviewer, not candidate JSON.
// Obtain current attempt and jobs from GitHub API, actual logs and exact workflow blob at
// checkout SHA and Git tree/parents; pass raw job logs, not candidate-supplied SHA summaries.
// Derive scope independently from reviewed base/head trees. Verify original
// test commands and specialist logs separately. This function cannot attest input provenance.
