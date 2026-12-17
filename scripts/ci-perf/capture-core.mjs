/** Pure helpers for offline CI-PERF candidate evidence. */
export function validatePlan(p) {
  if(!p||!Array.isArray(p.packages)||!p.packages.length||new Set(p.packages).size!==p.packages.length||p.packages.some(x=>typeof x!=="string"||!x||x.startsWith("-")||/\s/.test(x)))throw Error("invalid-packages");
  if(!Array.isArray(p.flags))throw Error("invalid-flags");
  const names=new Set();
  for(const f of p.flags){
    if(typeof f!=="string"||!/^(?:-v|-race|-count=1|-p=[1-9]\d*|-timeout=[0-9]+(?:ms|s|m|h)|-tags=[A-Za-z0-9_,.-]+|-run=.+)$/.test(f))throw Error("unsupported-flag");
    const key=f.split("=")[0];if(names.has(key))throw Error("duplicate-flag");names.add(key);
    if(key==="-run"&&(f.includes("/")||/[\r\n]/.test(f)))throw Error("unsupported-subtest-selection");
  }
  return p;
}
export function parsePackageList(raw) {
  const packages=[],seen=new Set();
  for(const line of raw.trim().split(/\r?\n/)){
    const m=line.match(/^([^\s]+)\s+(\d+)\s+(\d+)$/);
    if(!m||seen.has(m[1]))throw Error("invalid-package-list");
    seen.add(m[1]);packages.push({package:m[1],noTests:Number(m[2])+Number(m[3])===0});
  }
  if(!packages.length)throw Error("empty-package-list");return packages;
}
export function parseTestList(raw,pkg) {
  const names=[],seen=new Set();let terminal=false;
  for(const line of raw.trim().split(/\r?\n/)){
    if(!line)continue;
    if(/^ok\s+/.test(line)){
      if(terminal||line.trim().split(/\s+/)[1]!==pkg||line.includes("(cached)"))throw Error("invalid-list-terminal");
      terminal=true;continue;
    }
    if(terminal)throw Error("data-after-list-terminal");
    if(/^(Test|Example|Fuzz|Benchmark)[A-Za-z0-9_]*$/.test(line)){
      if(seen.has(line))throw Error("duplicate-listed-test");seen.add(line);
      if(!line.startsWith("Benchmark"))names.push(line);
      continue;
    }
    throw Error("unexpected-list-output");
  }
  if(!terminal||!names.length)throw Error("empty-or-incomplete-test-list");return names.sort();
}
export function verifyJobs(contract,actual) {
  const errors=[],err=(code,id="")=>errors.push({code,id});
  const keys=["repository","runId","attempt","headSha","checkoutSha","workflowSha","scopeHash","inventoryHash"];
  const same=(a,b)=>a&&b&&keys.every(k=>typeof a[k]==="string"&&a[k]&&a[k]===b[k]);
  if(contract?.schema!==1||actual?.schema!==1||!same(contract?.identity,actual?.identity))err("job-identity-mismatch");
  if(actual?.scope?.result!=="success"||!same(contract?.identity,actual?.scope?.identity))err("scope-not-success");
  const specs=contract?.jobs,results=actual?.jobs;
  if(!Array.isArray(specs)||!specs.length||!Array.isArray(results))return {ok:false,errors:[...errors,{code:"invalid-job-list",id:""}]};
  const seen=new Map(),expected=new Set();
  for(const j of results){if(!j||typeof j.id!=="string"||!j.id||seen.has(j.id)){err("invalid-job");continue}seen.set(j.id,j)}
  for(const s of specs){
    if(!s||typeof s.id!=="string"||!s.id||expected.has(s.id)||!["required","scope-excluded"].includes(s.policy)){err("invalid-job-policy");continue}
    expected.add(s.id);const j=seen.get(s.id);
    if(!j){err("missing-job",s.id);continue}
    if(!same(contract.identity,j.identity))err("stale-job",s.id);
    if(s.policy==="required"){if(j.result!=="success")err("required-job-not-success",s.id)}
    else if(j.result!=="skipped"||typeof s.reason!=="string"||!s.reason.trim()||j.reason!==s.reason)err("invalid-scope-exclusion",s.id);
  }
  for(const id of seen.keys())if(!expected.has(id))err("unexpected-job",id);
  return {ok:!errors.length,errors};
}
