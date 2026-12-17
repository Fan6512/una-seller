import {observe} from './trusted-run.mjs';
import {execFileSync} from 'node:child_process';
try{
 const e=process.env;
 const expected={repository:e.GITHUB_REPOSITORY,runId:e.GITHUB_RUN_ID,attempt:e.GITHUB_RUN_ATTEMPT,headSha:e.GITHUB_SHA,checkoutSha:execFileSync('git',['rev-parse','HEAD'],{encoding:'utf8'}).trim(),workflowSha:e.GITHUB_WORKFLOW_SHA,workflowPath:e.CI_PERF_WORKFLOW,requiredJobs:JSON.parse(e.CI_PERF_REQUIRED_JOBS)};
 if(e.GITHUB_EVENT_NAME!=='push'||e.GITHUB_REF!=='refs/heads/docs/ci-perf-02a-contract')throw Error('unexpected-event');
 const result=await observe(expected,e.GH_TOKEN);
 console.log(JSON.stringify(result));
}catch{console.error('CI-PERF observer rejected GitHub runtime evidence');process.exitCode=1;}
