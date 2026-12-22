import {recordFixture,readFixture} from './fixture.mjs';
import {writeFileSync} from 'node:fs';
import {join,resolve} from 'node:path';
import {diagnosticCode} from './diagnostic.mjs';
try{
 const env=process.env,cwd=resolve('backend'),f=recordFixture(cwd,env.CI_PERF_MODE,env);
 if(process.argv[2]==='record')writeFileSync(join(env.RUNNER_TEMP,'ci-perf-fixture.json'),JSON.stringify(f)+'\n',{flag:'wx',mode:0o600});
 else if(process.argv[2]==='verify'){if(readFixture(cwd,env.CI_PERF_MODE,env).hash!==f.hash)throw Error('fixture-drift')}
 else throw Error('usage');
 console.log('CI-PERF fixture verified: '+f.hash);
}catch(err){console.error('CI-PERF fixture verification failed: '+diagnosticCode(err));process.exitCode=1;}
