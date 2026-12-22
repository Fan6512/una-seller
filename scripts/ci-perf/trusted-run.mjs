/** Read only GitHub API on an isolated push run. Never accept job conclusions from candidate JSON. */
import {checkIdentity} from './binding.mjs';
const branch='docs/ci-perf-02a-contract';
const expectedRepo='Fan6512/una-seller';
const workflows=new Set(['.github/workflows/ci-perf-02a-smoke.yml','.github/workflows/ci-perf-02a-experiment.yml']);
export function verifyRunJobs(expected,run,jobs){
 const {repository,runId,attempt,headSha,checkoutSha,workflowSha,workflowPath,requiredJobs}=expected;
 if(repository!==expectedRepo||!workflows.has(workflowPath)||!Array.isArray(requiredJobs)||!requiredJobs.length||new Set(requiredJobs).size!==requiredJobs.length)throw Error('invalid-observer-contract');
 if(headSha!==checkoutSha||headSha!==workflowSha||!/^[a-f0-9]{40}$/.test(headSha))throw Error('push-identity-mismatch');
 if(String(run.id)!==runId||String(run.run_attempt)!==attempt||run.head_sha!==headSha||run.head_branch!==branch||run.event!=='push'||run.repository?.full_name!==repository||run.head_repository?.full_name!==repository||run.path!==workflowPath)throw Error('github-run-identity-mismatch');
 const result=[];
 for(const name of requiredJobs){
  const matching=jobs.filter(j=>j.name===name);
  if(matching.length!==1)throw Error('missing-or-duplicate-github-job');
  const j=matching[0];
  if(String(j.run_id)!==runId||String(j.run_attempt)!==attempt||j.head_sha!==headSha||j.status!=='completed'||j.conclusion!=='success'||!Number.isSafeInteger(j.id))throw Error('github-job-not-success');
  result.push({name,id:String(j.id),conclusion:j.conclusion});
 }
 return {schema:1,repository,runId,attempt,headSha,workflowPath,jobs:result};
}
export async function observe(expected,token,fetcher=fetch){
 if(!token||expected.repository!==expectedRepo||!/^[1-9]\d*$/.test(expected.runId)||!/^[1-9]\d*$/.test(expected.attempt))throw Error('invalid-observer-input');
 const base='https://api.github.com/repos/'+expectedRepo+'/actions/runs/'+expected.runId;
 const get=async url=>{
  const r=await fetcher(url,{headers:{Authorization:'Bearer '+token,Accept:'application/vnd.github+json','X-GitHub-Api-Version':'2022-11-28'},redirect:'error',signal:AbortSignal.timeout(20000)});
  if(!r.ok)throw Error('github-api-failed');return r.json();
 };
 const run=await get(base+'/attempts/'+expected.attempt);
 const jobs=[];
 for(let page=1;page<=20;page++){
  const result=await get(base+'/attempts/'+expected.attempt+'/jobs?per_page=100&page='+page);
  if(!Array.isArray(result.jobs)||!Number.isSafeInteger(result.total_count))throw Error('invalid-github-jobs');
  jobs.push(...result.jobs);
  if(jobs.length===result.total_count)return verifyRunJobs(expected,run,jobs);
  if(!result.jobs.length||jobs.length>result.total_count)throw Error('incomplete-github-jobs');
 }
 throw Error('github-jobs-pagination-limit');
}
