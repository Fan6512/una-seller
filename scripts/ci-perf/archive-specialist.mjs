import {archiveSpecialist,writeArchive} from './archive.mjs';
import {readFixture} from './fixture.mjs';
import {resolve} from 'node:path';
import {execFileSync} from 'node:child_process';
import {diagnosticCode} from './diagnostic.mjs';
try{
 const e=process.env,mode=e.CI_PERF_MODE,cwd=resolve('backend');
 if(e.GITHUB_EVENT_NAME!=='push'||e.GITHUB_REF!=='refs/heads/docs/ci-perf-02a-contract')throw Error('unexpected-event');
 const identity={repository:e.GITHUB_REPOSITORY,runId:e.GITHUB_RUN_ID,attempt:e.GITHUB_RUN_ATTEMPT,headSha:e.GITHUB_SHA,checkoutSha:execFileSync('git',['rev-parse','HEAD'],{encoding:'utf8'}).trim(),workflowSha:e.GITHUB_WORKFLOW_SHA};
 if(execFileSync('git',['status','--porcelain','--untracked-files=all'],{encoding:'utf8'}).trim()||execFileSync('git',['ls-files','--others','--ignored','--exclude-standard'],{encoding:'utf8'}).trim())throw Error('dirty-checkout');
 writeArchive(e.RUNNER_TEMP,archiveSpecialist(mode,identity,readFixture(cwd,mode),e.RUNNER_TEMP));
 console.log('CI-PERF specialist archive generated');
}catch(err){console.error('CI-PERF specialist archive rejected: '+diagnosticCode(err));process.exitCode=1;}
