/** Offline CI evidence parser and candidate contract verifier. Not wired to required checks. */
export function parseGoJSON(raw) {
  const packages=new Map(), issues=[];
  const issue=(line,code,context)=>issues.push({line,code,...(context?{context}:{})});
  // Only source identifiers, never raw event output or arbitrary subtest suffixes.
  const context=(p,t,a)=>({package:/^[A-Za-z0-9_.\/-]+$/.test(p)?p:"redacted",topLevel:typeof t==="string"&&/^(Test|Example|Fuzz)[A-Za-z0-9_]*$/.test(t.split("/")[0])?t.split("/")[0]:"redacted",action:["run","pass","fail","skip","pause","cont"].includes(a)?a:"other"});
  const get=(p)=>{if(!packages.has(p))packages.set(p,{package:p,started:false,status:null,elapsed:null,cached:false,noTestFiles:false,noTestsToRun:false,cases:new Map()});return packages.get(p)};
  const validElapsed=x=>typeof x==="number"&&Number.isFinite(x)&&x>=0;
  let line=0;
  for(const row of raw.split(/\r?\n/)){
    line++; if(!row.trim())continue;
    let e;try{e=JSON.parse(row)}catch{issue(line,"malformed-json");continue}
    if(!e||typeof e!=="object"||Array.isArray(e)){issue(line,"invalid-event");continue}
    if(e.Action==="build-output")continue;
    if(e.Action==="build-fail"){issue(line,"build-failure");continue}
    if(typeof e.Package!=="string"||!e.Package||typeof e.Action!=="string"){issue(line,"invalid-event");continue}
    const p=get(e.Package),a=e.Action,t=e.Test;
    if(a==="output"){
      if(typeof e.Output!=="string"){issue(line,"invalid-output");continue}
      if(!t&&/^ok\s+\S+\s+\(cached\)\s*$/m.test(e.Output))p.cached=true;
      if(!t&&/^\?\s+\S+\s+\[no test files\]\s*$/m.test(e.Output))p.noTestFiles=true;
      if(!t&&/\[no tests to run\]/.test(e.Output))p.noTestsToRun=true;
      continue;
    }
    if(t!==undefined&&(typeof t!=="string"||!t)){issue(line,"invalid-test");continue}
    if(!t){
      if(a==="start"){if(p.started||p.status)issue(line,"duplicate-package-start");p.started=true;continue}
      if(!["pass","fail","skip"].includes(a)){issue(line,"unknown-package-action");continue}
      if(!p.started||p.status)issue(line,"invalid-package-terminal");
      if(!validElapsed(e.Elapsed))issue(line,"invalid-elapsed");
      p.status=a;p.elapsed=e.Elapsed;
      if(a==="fail")issue(line,"package-failure");
      continue;
    }
    if(!p.started||p.status){issue(line,"test-outside-package");continue}
    if(a==="run"){
      if(p.cases.has(t)){issue(line,"duplicate-test-run");continue}
      // A Go subtest name can itself contain slash characters. A real ancestor
      // must exist, but intermediate slash segments need not be separate tests.
      const parent=[...p.cases.keys()].filter(k=>t.startsWith(k+"/")&&!p.cases.get(k).status).sort((a,b)=>b.length-a.length)[0];
      if(t.includes("/")&&!parent){issue(line,"orphan-subtest",context(e.Package,t,a));continue}
      // The closest completed path can be a slash-containing sibling, not a
      // parent. Preserve the active ancestor from the event stream.
      p.cases.set(t,{test:t,parent:parent||null,state:"running",status:null,elapsed:null});continue;
    }
    const c=p.cases.get(t);
    if(!c||c.status){issue(line,"test-without-active-run",context(e.Package,t,a));continue}
    if(a==="pause"||a==="cont"){
      const expected=a==="pause"?"running":"paused";
      if(c.state!==expected)issue(line,"invalid-test-transition");
      c.state=a==="pause"?"paused":"running";continue;
    }
    if(!["pass","fail","skip"].includes(a)){issue(line,"unknown-test-action");continue}
    if(c.state!=="running")issue(line,"terminal-while-paused");
    if(!validElapsed(e.Elapsed))issue(line,"invalid-elapsed");
    c.status=a;c.elapsed=e.Elapsed;c.state="terminal";
    if(a==="fail")issue(line,"test-failure");
  }
  if(!packages.size)issue(0,"no-packages");
  for(const p of packages.values()){
    if(!p.started||!p.status)issue(0,"missing-package-terminal");
    for(const c of p.cases.values())if(!c.status)issue(0,"missing-test-terminal");
  }
  return {schema:1,issues,packages:[...packages.values()].map(p=>({...p,cases:[...p.cases.values()]}))};
}

export function verifyEvidence(contract,evidence) {
  const errors=[],err=(code,id="",detail)=>errors.push({code,id,...(detail?{detail}:{})});
  const fields=["repository","runId","attempt","headSha","checkoutSha","workflowSha","scopeHash","inventoryHash"];
  const validIdentity=x=>x&&typeof x==="object"&&fields.every(k=>typeof x[k]==="string"&&x[k].length>0)&&["headSha","checkoutSha","workflowSha"].every(k=>/^[0-9a-f]{40}$/.test(x[k]))&&["scopeHash","inventoryHash"].every(k=>/^[0-9a-f]{64}$/.test(x[k]))&&/^[1-9]\d*$/.test(x.runId)&&/^[1-9]\d*$/.test(x.attempt);
  const same=(a,b)=>validIdentity(a)&&validIdentity(b)&&fields.every(k=>a[k]===b[k]);
  const list=x=>Array.isArray(x)?x:[];
  if(contract?.schema!==1||evidence?.schema!==1||!validIdentity(contract?.identity)||!same(contract?.identity,evidence?.identity))err("identity-mismatch");
  if(!Array.isArray(contract?.invocations)||!contract.invocations.length||!Array.isArray(evidence?.invocations))err("invalid-invocation-list");
  const actual=new Map(), expected=new Map(), observed=new Map(), deferred=[];
  for(const x of list(evidence?.invocations)){
    if(!x||typeof x.id!=="string"||!x.id||actual.has(x.id)){err("duplicate-or-invalid-invocation");continue}actual.set(x.id,x);
  }
  for(const spec of list(contract?.invocations)){
    if(!spec||typeof spec.id!=="string"||!spec.id||expected.has(spec.id)){err("duplicate-or-invalid-contract");continue}
    expected.set(spec.id,spec);
    const x=actual.get(spec.id);
    if(!x){err("missing-invocation",spec.id);continue}
    if(!same(contract.identity,x.identity)||typeof spec.mode!=="string"||!spec.mode||x.mode!==spec.mode||typeof spec.fixture!=="string"||!spec.fixture||x.fixture!==spec.fixture)err("invocation-identity-mismatch",spec.id);
    if(x.exitCode!==0||x.signal||x.spawnError)err("command-failed",spec.id);
    // If the trusted contract declares argv, exact order and mode are binding.
    if(spec.flags!==undefined||spec.packageArgs!==undefined){
      const sameArray=(a,b)=>Array.isArray(a)&&Array.isArray(b)&&a.length===b.length&&a.every((v,i)=>typeof v==="string"&&v===b[i]);
      if(!sameArray(spec.flags,x.flags)||!sameArray(spec.packageArgs,x.packageArgs))err("argv-mismatch",spec.id);
    }
    if(x.report?.schema!==1||!Array.isArray(x.report?.issues)||x.report.issues.length||!Array.isArray(x.report?.packages))err("invalid-parser-report",spec.id);
    if(!Array.isArray(spec.packages)||!spec.packages.length)err("empty-package-inventory",spec.id);
    const pm=new Map(),spm=new Set();
    for(const p of list(x.report?.packages)){
      if(!p||typeof p.package!=="string"||!p.package||pm.has(p.package)){err("duplicate-or-invalid-package",spec.id);continue}pm.set(p.package,p);
    }
    for(const s of list(spec.packages)){
      if(!s||typeof s.package!=="string"||!s.package||spm.has(s.package)||!Array.isArray(s.tests)||new Set(s.tests).size!==s.tests.length||s.tests.some(t=>typeof t!=="string"||!t||t.includes("/"))){err("invalid-package-inventory",spec.id);continue}
      spm.add(s.package);
      const p=pm.get(s.package),key=spec.id+":"+s.package;
      if(!p){err("missing-package",key);continue}
      if(p.cached!==false)err("cached-or-unknown-package",key);
      if(p.started!==true||typeof p.elapsed!=="number"||!Number.isFinite(p.elapsed)||p.elapsed<0||!Array.isArray(p.cases))err("invalid-package-evidence",key);
      if(s.noTests===true){
        if(s.tests.length||p.cases?.length||p.status!=="skip"||p.noTestFiles!==true)err("invalid-no-tests-package",key);
      }else if(p.status!=="pass"||!s.tests.length||p.noTestFiles||p.noTestsToRun)err("package-not-pass-or-empty-inventory",key);
      const cm=new Map(),names=new Set(s.tests);
      const skipMap=new Map();
      if(s.skip!==undefined&&!Array.isArray(s.skip))err("invalid-skip-policy",key);
      for(const sk of list(s.skip)){
        if(!sk||typeof sk.test!=="string"||!sk.test||skipMap.has(sk.test)||typeof sk.alternative!=="string"||!sk.alternative||sk.alternative===spec.id||typeof sk.reason!=="string"||!sk.reason.trim()){err("invalid-skip-policy",key);continue}
        skipMap.set(sk.test,sk);
      }
      for(const c of list(p.cases)){
        if(!c||typeof c.test!=="string"||!c.test||cm.has(c.test)){err("duplicate-or-invalid-test",key);continue}
        cm.set(c.test,c);
        if(!names.has(c.test.split("/")[0]))err("unexpected-test",key);
        if(c.state!=="terminal"||typeof c.elapsed!=="number"||!Number.isFinite(c.elapsed)||c.elapsed<0)err("invalid-test-evidence",key);
        if(c.status==="pass")continue;
        if(c.status==="skip"&&skipMap.has(c.test)){deferred.push({from:key,test:c.test,package:s.package,to:skipMap.get(c.test).alternative});continue}
        err("test-not-pass",key,{package:s.package,test:c.test,status:c.status});
      }
      for(const t of s.tests)if(!cm.has(t))err("missing-test",key);
      for(const [name,c] of cm){
        const slash=name.lastIndexOf("/");
        if(slash>=0){
          const parentName=c.parent;
          const parent=cm.get(parentName);
          if(typeof parentName!=="string"||!name.startsWith(parentName+"/")||!parent||parent.status!=="pass")err("missing-or-nonpassing-parent",key);
        }
      }
      observed.set(JSON.stringify([spec.id,s.package]),cm);
    }
    for(const p of pm.keys())if(!spm.has(p))err("unexpected-package",spec.id+":"+p);
  }
  for(const id of actual.keys())if(!expected.has(id))err("unexpected-invocation",id);
  for(const s of deferred){
    const alt=observed.get(JSON.stringify([s.to,s.package]))?.get(s.test);
    if(alt?.status!=="pass"||alt?.state!=="terminal")err("missing-alternative-pass",s.from);
  }
  return {schema:1,ok:errors.length===0,errors};
}
