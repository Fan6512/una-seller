/** Frozen versions from the actual F5 integration run. Isolated experiment only. */
export const TOOLCHAIN=Object.freeze({
 go:'1.26.12',
 node:'22.24.0',
 pgVersion:'PostgreSQL 17.12',
 pgImageRef:'postgres:17@sha256:2c8b5bd9fc09bfde001dd6a6f7cd19294a20be098d555b64c945a1de8a233a49'
});
export function assertPinnedVersions(goVersion,nodeVersion){
 if(goVersion!=='go'+TOOLCHAIN.go)throw Error('fixture-unpinned-go');
 if(nodeVersion!=='v'+TOOLCHAIN.node)throw Error('fixture-unpinned-node');
}
export function assertPinnedPG(version){
 if(version!==TOOLCHAIN.pgVersion)throw Error('fixture-unpinned-pg');
}
export function verifyFixtureParity(facts){
 if(new Set(facts.map(x=>x.pgContainerHash)).size!==facts.length)throw Error('fixture-container-reused');
 if(new Set(facts.map(x=>x.pgImage+':'+x.pgVersion)).size!==1)throw Error('fixture-pg-drift');
 // Go fields are strings validated by the archive schema. Sort object keys.
 if(new Set(facts.map(x=>JSON.stringify(Object.entries(x.runtime.go).sort(([a],[b])=>a.localeCompare(b))))).size!==1)throw Error('fixture-go-drift');
 if(new Set(facts.map(x=>x.runtime.node)).size!==1)throw Error('fixture-node-drift');
 if(new Set(facts.map(x=>x.runtime.runnerOS+':'+x.runtime.runnerArch)).size!==1)throw Error('fixture-runner-drift');
 for(const x of facts){assertPinnedVersions(x.runtime.go.GOVERSION,x.runtime.node);assertPinnedPG(x.pgVersion)}
}
