import {createServer} from 'node:http';
import {readFileSync,writeFileSync,mkdirSync} from 'node:fs';
import {spawn} from 'node:child_process';
import assert from 'node:assert/strict';
import {once} from 'node:events';

mkdirSync('evidence',{recursive:true});
const exe='pair/Una-Seller_1.0.0-beta.6_x64-setup.exe';
const payload=readFileSync(exe);
const signature=readFileSync(exe+'.sig','utf8').trim();
const product={id:'10000000-0000-4000-8000-000000000001',product_number:'96001234',title:'QA Orange',archived:false,revision:1,
  source_platform:'manual',source_site:'MLM',source_product_id:null,source_url:'',source_title:'QA Orange',price:null,currency:null,main_image_url:null,
  description:'QA',category:null,notes:'',images:[],variants:[],listing_fields:{},bullet_points:[],created_at:new Date().toISOString(),updated_at:new Date().toISOString()};
const events=[];
function record(action){events.push(action);console.log('FIXTURE',action);writeFileSync('evidence/events.json',JSON.stringify(events));}
const api=createServer(async(req,res)=>{
  const u=new URL(req.url,'http://127.0.0.1:8787');
  const path=u.pathname;
  res.setHeader('Access-Control-Allow-Origin','*');
  res.setHeader('Access-Control-Allow-Headers','*');
  res.setHeader('Access-Control-Allow-Methods','GET, POST, OPTIONS');
  res.setHeader('Access-Control-Allow-Private-Network','true');
  res.setHeader('Content-Type','application/json');
  function reply(data,status=200){res.writeHead(status);res.end(JSON.stringify(data))}
  if(req.method==='OPTIONS')return reply({});
  let raw='';for await(const buf of req)raw+=buf;
  if(path==='/auth/v1/token' && req.method==='POST'){
    const login=JSON.parse(raw);
    assert.equal(login.email,'qa@example.invalid');assert.equal(login.password,'offline-fixture');
    record('login');
    return reply({access_token:'fixture-only',refresh_token:'fixture-only',expires_in:3600,user:{id:'20000000-0000-4000-8000-000000000001',email:login.email}});
  }
  if(req.headers.authorization!=='Bearer fixture-only')return reply({},403);
  if(path==='/api/v1/products/lifecycle'&&req.method==='POST'){
    const action=product.archived?'restore':'archive';
    assert.deepEqual(JSON.parse(raw),{action,products:[{id:product.id,expected_revision:product.revision}]});
    record(action);product.archived=!product.archived;product.revision++;return reply({changed:1});
  }
  if(req.method!=='GET')return reply({},405);
  if(path==='/api/v1/products'){
    const items=(u.searchParams.get('view')==='trash')===product.archived?[product]:[];
    if(items.length)record('list-'+product.revision);
    return reply({items,total:items.length});
  }
  if(path==='/api/v1/products/'+product.id){record('detail-'+product.revision);return reply(product)}
  if(path==='/api/v1/stores'||path==='/api/v1/collections')return reply({items:[],total:0});
  reply({},404);
});
const updates=createServer((req,res)=>{
  if(req.url==='/latest.json'){
    record('manifest');res.setHeader('Content-Type','application/json');
    return res.end(JSON.stringify({version:'1.0.0-beta.6',notes:'Isolated QA',platforms:{'windows-x86_64':{url:'http://127.0.0.1:14218/fixture.exe',signature}}}));
  }
  if(req.url==='/fixture.exe'){record('installer');res.setHeader('Content-Length',payload.length);return res.end(payload)}
  res.writeHead(404);res.end();
});
api.listen(8787,'127.0.0.1');updates.listen(14218,'127.0.0.1');
const ps=spawn('pwsh',['-NoProfile','-File','scripts/ci/qa-ui.ps1'],{stdio:'inherit'});
const [code]=await once(ps,'exit');
api.close();updates.close();
assert.equal(code,0);
assert.equal(events.filter(x=>x==='login').length,1);
for(const key of ['manifest','installer','list-1','detail-1','archive','list-2','restore','list-3','detail-3'])assert(events.includes(key),key);
console.log('PASS signed update, retained session and product lifecycle with loopback fixtures');
