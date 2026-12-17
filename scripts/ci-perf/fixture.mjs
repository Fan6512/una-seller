/** Only allowlisted, nonsecret fixture facts enter evidence. */
import {execFileSync} from 'node:child_process';
import {readFileSync,writeFileSync} from 'node:fs';
import {join} from 'node:path';
import {hashObject,canonical} from './binding.mjs';
import {TOOLCHAIN,assertPinnedVersions,assertPinnedPG} from './toolchain.mjs';
const modes=['normal','race','overhead','d33','media','s3','restart','wh'];
const switches={WB06D33_FULL_MATRIX:'d33',WB06D33_REQUIRE_PG:'d33',TEST_MEDIA_WORKER_COMMITTED:'media',WH_PERF_01A:'wh'};
export function fixtureSwitches(mode,env){
 if(!modes.includes(mode))throw Error('invalid-fixture-mode');
 if(env.TEST_DATABASE_URL!=='postgresql://postgres:postgres@127.0.0.1:5432/una_seller_test?sslmode=disable'||env.GOWORK!=='off'||(env.GOFLAGS||'')!=='')throw Error('invalid-base-fixture');
 const values={};
 for(const [k,enabled] of Object.entries(switches)){const expected=mode===enabled?'1':'';if((env[k]||'')!==expected)throw Error('fixture-switch-mismatch');values[k]=expected}
 for(const k of ['TEST_RESTART_PHASE','TEST_MEDIA_S3_DISPOSABLE','WB06D35_REAL_PACING','WB06_EXPECT_ISOLATED_BUILD'])if(env[k])throw Error('unexpected-fixture-switch');
 return values;
}
const cmd=(cwd,bin,args)=>execFileSync(bin,args,{cwd,encoding:'utf8',timeout:20000,maxBuffer:1024*1024}).trim();
export function fixtureRuntime(cwd,mode,env=process.env){
 const values=fixtureSwitches(mode,env);
 const go=JSON.parse(cmd(cwd,'go',['env','-json','GOOS','GOARCH','CGO_ENABLED','GOFLAGS','GOWORK','GOVERSION']));
 if(go.GOOS!=='linux'||!['amd64','arm64'].includes(go.GOARCH)||!['0','1'].includes(go.CGO_ENABLED)||go.GOFLAGS!==''||go.GOWORK!=='off'||!/^go1\.\d+(?:\.\d+)?$/.test(go.GOVERSION))throw Error('unexpected-go-environment');
 if(env.GOTOOLCHAIN!=='local'||cmd(cwd,'go',['env','GOTOOLCHAIN'])!=='local')throw Error('fixture-unpinned-toolchain-policy');
 assertPinnedVersions(go.GOVERSION,process.version);
 return {mode,switches:values,go,node:process.version,runnerOS:env.RUNNER_OS,runnerArch:env.RUNNER_ARCH};
}
export function readFixture(cwd,mode,env=process.env){
 const f=JSON.parse(readFileSync(join(env.RUNNER_TEMP,'ci-perf-fixture.json'),'utf8'));
 if(f.schema!==1||f.hash!==hashObject(f.facts)||canonical(f.facts.runtime)!==canonical(fixtureRuntime(cwd,mode,env)))throw Error('fixture-runtime-drift');
 if(!/^sha256:[0-9a-f]{64}$/.test(f.facts.pgImage)||!/^PostgreSQL 17(?:\.\d+)?(?: |$)/.test(f.facts.pgVersion)||!/^[a-f0-9]{64}$/.test(f.facts.pgContainerHash))throw Error('invalid-pg-fixture');
 assertPinnedPG(f.facts.pgVersion);
 return f;
}
export function recordFixture(cwd,mode,env=process.env){
 const runtime=fixtureRuntime(cwd,mode,env),container=env.CI_PERF_PG_CONTAINER;
 if(!/^[0-9a-f]{64}$/.test(container||''))throw Error('invalid-pg-container');
 const pgImage=cmd(cwd,'docker',['inspect','--format','{{.Image}}',container]);
 // Registry digest and local image config ID are not interchangeable.
 const pinnedRef=TOOLCHAIN.pgImageRef.replace(':17@','@');
 const expectedImage=cmd(cwd,'docker',['image','inspect','--format','{{.Id}}',pinnedRef]);
 if(pgImage!==expectedImage)throw Error('fixture-pg-image-not-pinned');
 // Keep only version, never server configuration, endpoints or credentials.
 const version=cmd(cwd,'docker',['exec',container,'postgres','--version']);
 const match=version.match(/^postgres \(PostgreSQL\) (17(?:\.\d+)?)(?:\s|$)/);
 if(!match||!/^sha256:[0-9a-f]{64}$/.test(pgImage))throw Error('invalid-pg-version-or-image');
 assertPinnedPG('PostgreSQL '+match[1]);
 const facts={runtime,pgImage,pgVersion:'PostgreSQL '+match[1],pgContainerHash:hashObject(container),db:'disposable-loopback-pg17',s3:mode==='s3'?'pinned-source-disposable-loopback':null};
 return {schema:1,facts,hash:hashObject(facts)};
}
export function checkPlanFixture(cwd,p,env=process.env){
 // Native synthetic tests have a separate local contract; real workflow
 // always uses the digest-qualified fixture ID.
 if(p.fixture==='local'&&p.identity?.repository!=='Fan6512/una-seller'&&!env.CI_PERF_MODE)return null;
 const f=readFixture(cwd,p.mode,env);
 if(p.fixture!=='isolated-pg17:'+f.hash)throw Error('fixture-hash-mismatch');
 return f.hash;
}
