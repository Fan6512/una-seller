import assert from "node:assert/strict";
import test from "node:test";
import {spawn} from "node:child_process";
import {once} from "node:events";
import {mkdir,mkdtemp,readFile,rm,writeFile} from "node:fs/promises";
import {tmpdir} from "node:os";
import {join} from "node:path";
import {setTimeout as sleep} from "node:timers/promises";
import {createServer} from "vite";
import {requireChrome} from "./chromeExecutable.mjs";

test("real Chrome: local pure background removal via product editor, PNG download and stale-session fences",{timeout:90000},async t=>{
  const executable=requireChrome();if(!executable){t.skip("Chrome not installed");return;}
  const temp=await mkdtemp(join(tmpdir(),"una-background-studio-")),profile=join(temp,"profile"),downloads=join(temp,"downloads");
  let finish;const result=new Promise(resolve=>{finish=resolve;});
  let server,child,exited,timer;
  try{
    await mkdir(join(profile,"Default"),{recursive:true});await mkdir(downloads);
    await writeFile(join(profile,"Default","Preferences"),JSON.stringify({download:{default_directory:downloads,prompt_for_download:false}}));
    server=await createServer({configFile:false,logLevel:"error",server:{host:"127.0.0.1",port:0,hmr:false},
      optimizeDeps:{include:["react","react-dom","react-dom/client","react/jsx-runtime"]},plugins:[{name:"background-fixture-result",configureServer(s){s.middlewares.use((req,res,next)=>{
        if(req.url!=="/fixture-result"||req.method!=="POST")return next();
        let data="";req.on("data",c=>{if(data.length<6000)data+=c;});
        req.on("end",()=>{res.end("ok");try{finish(JSON.parse(data));}catch{finish({error:"invalid fixture result"});}});
      });}}]});
    await server.listen();
    const url="http://127.0.0.1:"+server.httpServer.address().port+"/tests/fixtures/localBackgroundEditor.html";
    child=spawn(executable,["--headless","--no-sandbox","--disable-gpu","--disable-background-networking","--disable-extensions","--no-first-run","--no-default-browser-check","--user-data-dir="+profile,url],{stdio:"ignore",windowsHide:true});
    exited=once(child,"exit").catch(()=>[]);
    const report=await Promise.race([result,new Promise(resolve=>{timer=setTimeout(()=>resolve({error:"fixture timed out"}),60000);}),exited.then(()=>({error:"Chrome exited before reporting"}))]);
    assert.ok(!report.error,report.error);assert.match(report.name,/^una-background-\d+\.png$/);
    let content;for(let i=0;i<100;i++){
      try{content=await readFile(join(downloads,report.name));if(content.length===report.bytes)break;}catch{}
      await sleep(60);
    }
    assert.equal(content?.length,report.bytes,"explicit download did not reach filesystem");
    assert.equal(content.toString("ascii",1,4),"PNG");assert.equal(content.readUInt32BE(16),7);assert.equal(content.readUInt32BE(20),7);
  }finally{
    clearTimeout(timer);
    if(child&&child.exitCode===null&&child.signalCode===null){child.kill();await exited;}
    await server?.close();await rm(temp,{recursive:true,force:true,maxRetries:8,retryDelay:200});
  }
});
