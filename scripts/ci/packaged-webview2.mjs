import {spawn,spawnSync} from 'node:child_process';
import {mkdirSync,writeFileSync} from 'node:fs';
import {setTimeout as sleep} from 'node:timers/promises';
import assert from 'node:assert/strict';

mkdirSync('evidence',{recursive:true});
const app=spawn(process.argv[2],[],{stdio:'ignore',env:{...process.env,
  WEBVIEW2_USER_DATA_FOLDER:process.env.RUNNER_TEMP+'\\qa-profile',
  WEBVIEW2_ADDITIONAL_BROWSER_ARGUMENTS:'--remote-debugging-port=9322 --disable-background-networking --proxy-server=http://127.0.0.1:1 --disable-quic'
}});
async function until(label, probe){
  for(let i=0;i<100;i++){
    if(app.exitCode!==null) throw Error('Client exited '+app.exitCode);
    const v=await probe();
    if(v)return v;
    await sleep(200);
  }
  throw Error('Timeout '+label);
}
let ws,seq=0;
const pending=new Map();
function send(method,params={}){
  return new Promise((resolve,reject)=>{
    const id=++seq;
    pending.set(id,{resolve,reject});
    ws.send(JSON.stringify({id,method,params}));
  });
}
async function evaluate(expression){
  const r=await send('Runtime.evaluate',{expression,returnByValue:true});
  assert(!r.exceptionDetails,'Page evaluation failed');
  return r.result.value;
}
async function shot(name){
  const {data}=await send('Page.captureScreenshot');
  writeFileSync('evidence/'+name+'.png',Buffer.from(data,'base64'));
}
async function click(selector){
  const point=await evaluate('(()=>{const e=document.querySelector('+JSON.stringify(selector)+'); const r=e.getBoundingClientRect();return {x:r.x+r.width/2,y:r.y+r.height/2}})()');
  for(const type of ['mousePressed','mouseReleased'])
    await send('Input.dispatchMouseEvent',{type,...point,button:'left',clickCount:1});
}
try{
  const page=await until('WebView2 target',async()=>{
    const list=await fetch('http://127.0.0.1:9322/json/list').then(r=>r.json()).catch(()=>[]);
    return list.find(t=>t.type==='page'&&/^https?:\/\/tauri\.localhost\//.test(t.url));
  });
  ws=new WebSocket(page.webSocketDebuggerUrl);
  ws.onmessage=({data})=>{
    const m=JSON.parse(data);
    const p=pending.get(m.id);
    if(!p)return;
    pending.delete(m.id);
    if(m.error)p.reject(Error(m.error.message));else p.resolve(m.result);
  };
  await new Promise((ok,fail)=>{ws.onopen=ok;ws.onerror=fail});
  console.log('WebView2', (await send('Browser.getVersion')).product);
  await until('login',()=>evaluate('document.querySelector(".login-submit")?.disabled'));
  await shot('login');
  await click('#login-email');
  await send('Input.insertText',{text:'qa@example.invalid'});
  for(const type of ['keyDown','keyUp'])await send('Input.dispatchKeyEvent',{type,key:'Tab',code:'Tab',windowsVirtualKeyCode:9});
  await until('keyboard focus',()=>evaluate('document.activeElement.id==="login-password"'));
  await send('Input.insertText',{text:'offline-fixture'});
  await until('submit enabled',()=>evaluate('document.querySelector(".login-submit").disabled===false'));
  for(const mode of ['text','password']){
    await click('.password-field button');
    await until(mode,()=>evaluate('document.querySelector("#login-password").type==="'+mode+'"'));
  }
  console.log('PASS form, keyboard focus, password visibility');
  await send('Network.enable');
  await send('Network.setBlockedURLs',{urls:['https://*.supabase.co/*','https://mkd.186512.xyz/*']});
  await click('.login-submit');
  await until('offline recovery',()=>evaluate('document.querySelector(".login-error")?.textContent.includes("无法连接") && !document.querySelector(".login-submit").disabled'));
  await shot('offline');
  console.log('PASS blocked network error and retry enabled');
}finally{
  ws?.close();
  if(app.pid)spawnSync('taskkill',['/pid',String(app.pid),'/t','/f']);
}
