import {spawn,spawnSync} from 'node:child_process';
import {mkdirSync,writeFileSync} from 'node:fs';
import {setTimeout as sleep} from 'node:timers/promises';
import assert from 'node:assert/strict';

const fs=await import('node:fs');
const installed=fs.readFileSync(process.argv[2]);
const original=fs.readFileSync(process.argv[3] || 'candidate/una-seller.exe');
const offset=10066808;
assert.equal(original.toString('ascii',offset,offset+3),'UNK');
original.write('NSS',offset);
assert(installed.equals(original),'unexpected standalone difference');
console.log('PASS exact UNK to NSS delta');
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
  let count=0;
  const page=await until('WebView2 target',async()=>{
    const list=await fetch('http://127.0.0.1:9322/json').then(r=>r.json()).catch(e=>{if(count%20===18)console.log(e.message,e.cause?.code);return []});
    if(++count%20===0){
      console.log('Version',await fetch('http://127.0.0.1:9322/json/version').then(r=>r.json()).then(v=>v.Browser).catch(e=>e.message));
      console.log('Targets',list.map(t=>[t.type,t.url.split('?')[0].slice(0,90)]));
      console.log(spawnSync('powershell',['-NoProfile','-Command',`Get-CimInstance Win32_Process -Filter "Name=\'msedgewebview2.exe\'" | % { [regex]::Matches($_.CommandLine,"--(remote-debugging-port|proxy-server|webview-exe-name|type)=[^ ]+").Value }; netstat -ano | Select-String 9322`],{encoding:'utf8'}).stdout);
    }
    return list.find(t=>/^https?:\/\/tauri\.localhost\//.test(t.url));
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
  // Disposable fixture profile only. No real auth provider or API is attached.
  const fixture={access_token:'fixture',refresh_token:'fixture',expires_at:Math.floor(Date.now()/1000)+600,
    user:{id:'00000000-0000-4000-8000-000000000001',email:'qa@example.invalid'}};
  await evaluate('localStorage.setItem("una-seller.auth.v1",'+JSON.stringify(JSON.stringify(fixture))+')');
  await send('Page.reload');
  for(const [name,label] of Object.entries({orders:'订单管理',published:'已刊登商品',history:'刊登记录',workspace:'工作台'})){
    const selector='button[aria-label="'+label+'"]';
    await until(name,()=>evaluate('!!document.querySelector('+JSON.stringify(selector)+')'));
    await click(selector);
    await until(label,()=>evaluate('document.querySelector('+JSON.stringify(selector)+')?.getAttribute("aria-current")==="page"'));
    await sleep(400);
    await shot(name);
    console.log('PASS offline navigation',name);
  }
  const tab=await evaluate(`Array.from(document.querySelectorAll('button[role=tab]')).findIndex(e=>e.textContent==='产品箱')`);
  assert(tab>=0);
  await evaluate('document.querySelectorAll("button[role=tab]")['+tab+'].click()');
  await until('products',()=>evaluate(`[...document.querySelectorAll('button[aria-selected=true]')].some(b=>b.textContent==='产品箱')`));
  await sleep(500);
  await shot('products');
  console.log('PASS offline products tab');
}finally{
  ws?.close();
  if(app.pid)spawnSync('taskkill',['/pid',String(app.pid),'/t','/f']);
}
