import test from "node:test";
import assert from "node:assert/strict";
import { spawn } from "node:child_process";
import { mkdtemp,rm } from "node:fs/promises";
import { tmpdir } from "node:os";
import { join } from "node:path";
import { once } from "node:events";
import { createServer } from "vite";
import { requireChrome } from "./chromeExecutable.mjs";

test("publication history shows only exact verified cached SKU facts, never dispatches writes",{timeout:60000},async t=>{
  const executable=requireChrome();if(!executable){t.skip("Chrome not installed");return;}
  const profile=await mkdtemp(join(tmpdir(),"una-publication-history-"));
  const gate=Promise.withResolvers();
  const server=await createServer({logLevel:"error",server:{host:"127.0.0.1",port:0,hmr:false,strictPort:false},plugins:[{
    name:"publication-history-fixture",enforce:"pre",
    resolveId(id){if(id==="./auth")return "\0history-metrics-auth";},
    load(id){if(id==="\0history-metrics-auth")return 'const signal=new AbortController().signal;export const authLifetime=()=>signal;export const getAccessToken=async()=>"fixture";export const rejectSession=()=>{throw Error("unexpected")};';},
    configureServer(s){s.middlewares.use(async(req,res,next)=>{
      if(req.url==="/history-result"&&req.method==="POST"){let b="";for await(const piece of req)b+=piece;res.end("ok");gate.resolve(b);return;}
      if(req.url!=="/history-fixture")return next();
      // Do not load any third-party images in the browser test.
      res.setHeader("content-security-policy","img-src 'self' data:; connect-src 'self'");
      res.setHeader("content-type","text/html;charset=utf-8");res.end(await s.transformIndexHtml(req.url,'<!doctype html><html><head></head><body><main></main><script type="module" src="/tests/fixtures/publicationHistoryMetricsFixture.jsx"></script></body></html>'));
    });}
  }]});
  let chrome,closed,timer;
  try{
    await server.listen();
    chrome=spawn(executable,["--headless","--disable-background-networking","--disable-extensions","--no-first-run",...(process.platform==="linux"?["--no-sandbox"]:[]),"--user-data-dir="+profile,"http://127.0.0.1:"+server.httpServer.address().port+"/history-fixture"],{stdio:"ignore",windowsHide:true});
    closed=once(chrome,"close");const timeout=new Promise((_,reject)=>{timer=setTimeout(()=>reject(Error("fixture did not complete")),42000);});
    const result=JSON.parse(await Promise.race([gate.promise,closed.then(()=>{throw Error("Chrome exited early");}),timeout]));
    assert.equal(result.error,undefined,result.error);assert.ok(result.checks>=13);assert.deepEqual(result.methods,["GET"]);t.diagnostic(result.checks+" assertions");
  }finally{clearTimeout(timer);if(chrome){chrome.kill();await closed;}await server.close();await rm(profile,{recursive:true,force:true,maxRetries:6,retryDelay:200});}
});
