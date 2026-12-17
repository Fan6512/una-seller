import {observe} from './trusted-run.mjs';
import {execFileSync} from 'node:child_process';
import {readArchives,verifyArchives} from './archive.mjs';
import {writeFileSync} from 'node:fs';
import {join} from 'node:path';
import {diagnosticCode} from './diagnostic.mjs';
try{
 const e=process.env;
 const expected={repository:e.GITHUB_REPOSITORY,runId:e.GITHUB_RUN_ID,attempt:e.GITHUB_RUN_ATTEMPT,headSha:e.GITHUB_SHA,checkoutSha:execFileSync('git',['rev-parse','HEAD'],{encoding:'utf8'}).trim(),workflowSha:e.GITHUB_WORKFLOW_SHA,workflowPath:e.CI_PERF_WORKFLOW,requiredJobs:JSON.parse(e.CI_PERF_REQUIRED_JOBS)};
 if(e.GITHUB_EVENT_NAME!=='push'||e.GITHUB_REF!=='refs/heads/docs/ci-perf-02a-contract')throw Error('unexpected-event');
 const result=await observe(expected,e.GH_TOKEN);
 console.log(JSON.stringify(result));
 if(expected.workflowPath==='.github/workflows/ci-perf-02a-experiment.yml'){
  if(!e.CI_PERF_ARCHIVE_DIR)throw Error('missing-archive-directory');
  const closed=verifyArchives(expected,readArchives(e.CI_PERF_ARCHIVE_DIR,expected),result.jobs);
  writeFileSync(join(e.RUNNER_TEMP,'ci-perf-closure.json'),JSON.stringify(closed,null,2)+'\n',{flag:'wx',mode:0o600});
  console.log(JSON.stringify({status:closed.status,resolved:closed.resolved.length,archiveHashes:closed.archiveHashes}));
 }
}catch(err){console.error('CI-PERF observer rejected GitHub runtime evidence: '+diagnosticCode(err));process.exitCode=1;}
