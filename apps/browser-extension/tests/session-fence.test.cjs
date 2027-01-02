const test = require("node:test");
const assert = require("node:assert/strict");
const vm = require("node:vm");
const fs = require("node:fs");
const path = require("node:path");
const { randomUUID } = require("node:crypto");
const source = fs.readFileSync(path.join(__dirname,"../background.js"),"utf8");
const url = "https://www.amazon.com/dp/B000000001";
const content = {tab:{id:1},frameId:0,documentId:"doc",url};
const popup = {url:"chrome-extension://test/popup.html"};
const collection = {source_platform:"amazon",source_site:"US",source_url:url,title:"Synthetic"};
function setup() {
  let listener, session = {access_token:"A",refresh_token:"rA",expires_at:Date.now()/1000+3600,email:"a@example.invalid"};
  let api = async () => Response.json({result:"created",collection:{id:"synthetic"}});
  let refresh = async () => Response.json({access_token:"A2",refresh_token:"rA2",expires_in:3600,user:{id:"a"}});
  const calls=[];
  const chrome = {storage:{local:{setAccessLevel:async()=>{},get:async()=>({unaSession:structuredClone(session)}),
    set:async value=>{session=structuredClone(value.unaSession);},remove:async()=>{session=null;}}},
    runtime:{getURL:name=>"chrome-extension://test/"+name,onMessage:{addListener:fn=>{listener=fn;}}}};
  vm.runInNewContext(source,{chrome,URL,crypto:{randomUUID},Date,Promise,Map,JSON,Error,Number,AbortController,setTimeout,clearTimeout,
    fetch:async (target,options)=>{calls.push({target,options});
      if(target.includes("grant_type=password")) return Response.json({access_token:"B",refresh_token:"rB",expires_in:3600,user:{id:"b"}});
      if(target.includes("grant_type=refresh_token")) return refresh();
      if(target.includes("/api/v1/collections"))return api();
      throw Error("unexpected request");
    }});
  const send=(msg,sender=content)=>new Promise(resolve=>listener(msg,sender,resolve));
  const begin=async()=>{const result=await send({type:"BEGIN_COLLECTION",url});assert.equal(result.ok,true);return result.nonce;};
  const save=(nonce,sender=content)=>send({type:"SAVE_COLLECTION",collection,nonce},sender);
  const login=()=>send({type:"SIGN_IN",email:"b@example.invalid",password:"synthetic"},popup);
  return {send,begin,save,login,calls,setApi:x=>{api=x},setRefresh:x=>{refresh=x},getSession:()=>session};
}
const writes=x=>x.calls.filter(c=>c.target.includes("/api/v1/collections"));
test("capture nonce is action-bound, consumed once, and cannot migrate from A to B",async()=>{
  const f=setup(), nonce=await f.begin();
  assert.equal((await f.save(nonce,{...content,tab:{id:2}})).ok,false);
  await f.login();
  assert.equal((await f.save(nonce)).ok,false);
  assert.equal(writes(f).length,0);
  const next=await f.begin();
  assert.equal((await f.save(next)).ok,true);
  assert.equal((await f.save(next)).ok,false);
  assert.equal(writes(f)[0].options.headers.Authorization,"Bearer B");
  assert.equal(writes(f)[0].options.body,JSON.stringify(collection));
});
test("401 same-generation refresh succeeds, no nonce in HTTP body",async()=>{
  const f=setup(), nonce=await f.begin();
  let n=0;f.setApi(async()=>++n===1?new Response("",{status:401}):Response.json({result:"created",collection:{id:"synthetic"}}));
  assert.equal((await f.save(nonce)).ok,true);
  assert.deepEqual(writes(f).map(x=>x.options.headers.Authorization),["Bearer A","Bearer A2"]);
  for(const w of writes(f))assert.equal(w.options.body,JSON.stringify(collection));
});
test("account switch while 401 refresh pending does not restore A or save B",async()=>{
  const f=setup(), nonce=await f.begin();
  let release, entered;const started=new Promise(resolve=>entered=resolve);
  f.setApi(async()=>new Response("",{status:401}));
  f.setRefresh(()=>{entered();return new Promise(resolve=>release=resolve);});
  const pending=f.save(nonce);await started;await f.login();
  release(Response.json({access_token:"A2",refresh_token:"rA2",expires_in:3600,user:{id:"a"}}));
  assert.equal((await pending).ok,false);
  assert.equal(f.getSession().access_token,"B");
  assert.deepEqual(writes(f).map(x=>x.options.headers.Authorization),["Bearer A"]);
});
test("signout/relogin invalidates; uncertain write does not retry",async()=>{
  const f=setup(), nonce=await f.begin();
  await f.send({type:"SIGN_OUT"},popup);await f.login();
  assert.equal((await f.save(nonce)).ok,false);
  const active=await f.begin();f.setApi(async()=>{throw Error("transport uncertain");});
  assert.equal((await f.save(active)).ok,false);
  assert.equal((await f.save(active)).ok,false);
  assert.equal(writes(f).length,1);
});

test("401 returned after account switch does not refresh or resend using B",async()=>{
  const f=setup(), nonce=await f.begin();
  let release, entered;const started=new Promise(resolve=>entered=resolve);
  f.setApi(()=>{entered();return new Promise(resolve=>release=resolve);});
  const pending=f.save(nonce);await started;await f.login();release(new Response("",{status:401}));
  assert.equal((await pending).ok,false);
  assert.equal(f.calls.filter(x=>x.target.includes("grant_type=refresh_token")).length,0);
  assert.deepEqual(writes(f).map(x=>x.options.headers.Authorization),["Bearer A"]);
});
