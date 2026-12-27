import test from "node:test";
import assert from "node:assert/strict";
import { spawn } from "node:child_process";
import { mkdtemp,rm } from "node:fs/promises";
import { tmpdir } from "node:os";
import { join } from "node:path";
import { once } from "node:events";
import { createServer } from "vite";
import { requireChrome } from "./chromeExecutable.mjs";

test("Excel round trip, scope, passive file validation and actual read-only UI", {timeout:85000},async t=>{
  const executable=requireChrome();if(!executable){t.skip("Chrome not installed");return;}
  const profile=await mkdtemp(join(tmpdir(),"una-product-workbook-"));
  const gate=Promise.withResolvers();
  const server=await createServer({logLevel:"error",server:{host:"127.0.0.1",port:0,hmr:false},plugins:[{
    name:"product-excel-fixture",enforce:"pre",
    resolveId(id){if(id==="./auth")return "\0workbook-auth";},
    load(id){if(id==="\0workbook-auth")return 'const signal=new AbortController().signal;export const authLifetime=()=>signal;export const getAccessToken=async()=>"fixture";export const rejectSession=()=>{throw Error("unexpected")};';},
    configureServer(s){s.middlewares.use(async(req,res,next)=>{
      if(req.url==="/workbook-result"&&req.method==="POST"){let result="";for await(const piece of req)result+=piece;res.end("ok");gate.resolve(result);return;}
      if(req.url!=="/workbook-fixture")return next();
      res.setHeader("content-type","text/html;charset=utf-8");res.end(await s.transformIndexHtml(req.url,'<!doctype html><html><head></head><body><main></main><script type="module" src="/tests/fixtures/productWorkbookFixture.jsx"></script></body></html>'));
    });}
  }]});
  let chrome,closed,timer;
  try{
    await server.listen();
    chrome=spawn(executable,["--headless","--disable-background-networking","--disable-extensions","--no-first-run",...(process.platform==="linux"?["--no-sandbox"]:[]),"--user-data-dir="+profile,"http://127.0.0.1:"+server.httpServer.address().port+"/workbook-fixture"],{stdio:"ignore",windowsHide:true});
    closed=once(chrome,"close");const timeout=new Promise((_,reject)=>{timer=setTimeout(()=>reject(Error("fixture did not complete")),65000);});
    const result=JSON.parse(await Promise.race([gate.promise,closed.then(()=>{throw Error("Chrome exited early");}),timeout]));
    assert.equal(result.error,undefined,result.error);assert.ok(result.checks>=60,"missing workbook assertions: "+result.checks);t.diagnostic(result.checks+" assertions");assert.deepEqual(result.writes,[]);
  }finally{clearTimeout(timer);if(chrome){chrome.kill();await closed;}await server.close();await rm(profile,{recursive:true,force:true,maxRetries:6,retryDelay:200});}
});
