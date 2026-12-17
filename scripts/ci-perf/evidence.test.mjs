import { parseGoJSON, verifyEvidence } from './evidence.mjs';
import { test } from 'node:test';
import assert from 'node:assert/strict';

function runFixtures(parse,verify) {
  const results=[];
  const test=(name,fn)=>{try{if(!fn())throw Error("assertion");results.push({name,pass:true})}catch(e){results.push({name,pass:false,error:String(e)})}};
  const pkg="example/pkg",identity={repository:"owner/repo",runId:"123",attempt:"1",headSha:"a".repeat(40),checkoutSha:"b".repeat(40),workflowSha:"c".repeat(40),scopeHash:"d".repeat(64),inventoryHash:"e".repeat(64)};
  const ev=(Action,Test,Elapsed)=>({Action,Package:pkg,...(Test?{Test}:{}),...(Elapsed!==undefined?{Elapsed}:{})});
  const raw=(xs)=>xs.map(x=>JSON.stringify(x)).join("\n")+"\n";
  const good=[ev("start"),ev("run","TestA"),ev("run","TestA/sub"),ev("pass","TestA/sub",0),ev("pass","TestA",1),ev("pass",null,2)];
  const mk=(events=good)=>({schema:1,identity,invocations:[{id:"normal",identity,mode:"normal",fixture:"pg17",exitCode:0,report:parse(raw(events))}]});
  const contract={schema:1,identity,invocations:[{id:"normal",mode:"normal",fixture:"pg17",packages:[{package:pkg,tests:["TestA"]}]}]};
  const copy=x=>JSON.parse(JSON.stringify(x));
  const reject=(name,mut)=>test(name,()=>{let e=mk(),c=copy(contract);mut(e,c);return !verify(c,e).ok});
  test("pass and nested test",()=>verify(contract,mk()).ok);
  test("parallel pause resume",()=>parse(raw([ev("start"),ev("run","TestA"),ev("pause","TestA"),ev("cont","TestA"),ev("pass","TestA",0),ev("pass",null,1)])).issues.length===0);
  test("drop output secrets",()=>!JSON.stringify(parse(raw([...good.slice(0,2),{...ev("output","TestA"),Output:"secret-example"},...good.slice(2)]))).includes("secret-example"));
  test("malformed json",()=>parse(raw(good)+"{").issues.some(x=>x.code==="malformed-json"));
  test("missing terminal",()=>parse(raw(good.slice(0,-1))).issues.length>0);
  test("missing test terminal",()=>parse(raw([ev("start"),ev("run","TestA"),ev("pass",null,1)])).issues.length>0);
  test("duplicate test",()=>parse(raw([ev("start"),ev("run","TestA"),ev("run","TestA"),ev("pass","TestA",1),ev("pass",null,1)])).issues.length>0);
  test("build failure",()=>parse(raw([{Action:"build-fail",ImportPath:pkg}])).issues.length>0);
  test("unknown action",()=>parse(raw([ev("start"),ev("magic"),ev("pass",null,0)])).issues.length>0);
  test("package failure",()=>parse(raw([ev("start"),ev("fail",null,1)])).issues.length>0);
  test("invalid elapsed",()=>parse(raw([ev("start"),ev("pass",null,-1)])).issues.length>0);
  reject("old HEAD",e=>e.identity={...identity,headSha:"f".repeat(40)});
  reject("old attempt",e=>e.invocations[0].identity={...identity,attempt:"2"});
  reject("wrong checkout",e=>e.invocations[0].identity={...identity,checkoutSha:"f".repeat(40)});
  reject("wrong mode",e=>e.invocations[0].mode="race");
  reject("wrong fixture",e=>e.invocations[0].fixture="restart-after");
  reject("nonzero command exit",e=>e.invocations[0].exitCode=1);
  reject("missing invocation",e=>e.invocations=[]);
  reject("duplicate invocation",e=>e.invocations.push(e.invocations[0]));
  reject("missing report",e=>delete e.invocations[0].report);
  reject("missing test",(e,c)=>c.invocations[0].packages[0].tests.push("TestB"));
  reject("unexpected test",(e,c)=>c.invocations[0].packages[0].tests=["TestB"]);
  reject("missing package",(e,c)=>c.invocations[0].packages.push({package:"other",tests:["TestX"]}));
  reject("cached package",e=>e.invocations[0].report=parse(raw([ev("start"),...good.slice(1,-1),{...ev("output"),Output:"ok  example/pkg  (cached)\n"},good.at(-1)])));
  reject("unexpected skip",e=>e.invocations[0].report=parse(raw([ev("start"),ev("run","TestA"),ev("skip","TestA",0),ev("pass",null,0)])));
  test("explicit no-test package",()=>{let c=copy(contract),e=mk([ev("start"),ev("skip",null,0)]);c.invocations[0].packages[0]={package:pkg,tests:[],noTests:true};return verify(c,e).ok});
  test("approved skip requires current alternate pass",()=>{let c=copy(contract),e=mk([ev("start"),ev("run","TestA"),ev("skip","TestA",0),ev("pass",null,0)]);c.invocations[0].packages[0].skip=[{test:"TestA",alternative:"special",reason:"environment-specific"}];c.invocations.push({id:"special",mode:"special",fixture:"disposable",packages:[{package:pkg,tests:["TestA"]}]});e.invocations.push({...mk().invocations[0],id:"special",mode:"special",fixture:"disposable"});return verify(c,e).ok&&!verify(c,{...e,invocations:e.invocations.slice(0,1)}).ok});
  reject("empty contract inventory",(e,c)=>c.invocations[0].packages[0].tests=[]);
  reject("unexpected invocation",e=>e.invocations.push({...e.invocations[0],id:"unknown"}));
  reject("missing elapsed",e=>delete e.invocations[0].report.packages[0].cases[0].elapsed);
  return results;
}

for (const result of runFixtures(parseGoJSON, verifyEvidence)) test(result.name, () => assert.equal(result.pass, true, result.error));
