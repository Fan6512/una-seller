import {createServer} from 'node:http';
import {existsSync,readFileSync,writeFileSync,mkdirSync} from 'node:fs';
import {spawn} from 'node:child_process';
import assert from 'node:assert/strict';
import {once} from 'node:events';

mkdirSync('evidence',{recursive:true});
const exe='pair/Una-Seller_1.0.0-beta.6_x64-setup.exe';
const payload=readFileSync(exe);
const signature=readFileSync(exe+'.sig','utf8').trim();
const sid='31000000-0000-4000-8000-000000000001',oid='200009990001',now=new Date().toISOString();
const scope={store_id:sid,site_id:'MLM',logistic_type:'remote'};
const shop={id:sid,nickname:'QA Store',seller_id:'100001',status:'connected',updated_at:now,operations_enabled:true,read_only_protection:false,publication_enabled:false,marketplaces_status:'verified',marketplaces:[{site_id:'MLM',user_id:100002,logistic_type:'remote'}]};
const listing={id:'MLM9990001',title:'QA Mango',site_id:'MLM',status:'active',available_quantity:9,price:60,currency_id:'MXN',pictures:[],variations:[],attributes:[],last_updated:now};
const order={...scope,order_id:oid,status:'paid',currency_id:'MXN',total_amount:'60',date_created:now,last_updated:now,order_items:[{item_id:listing.id,title:listing.title,quantity:1,unit_price:'60',currency_id:'MXN'}]};
let purchase=null,original;
const task={id:'41000000-0000-4000-8000-000000000001',state:'queued',product_id:null,publication_blocked:true,image_count:0,pending_images:0,ready_images:0,failed_images:0,unresolved_images:0,review_count:0,updated_at:now};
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
  const base='/api/v1/stores',shopPath=base+'/'+sid,q=Object.fromEntries(u.searchParams);
  if(path===shopPath+'/orders/'+oid+'/purchase'){
    assert.deepEqual(q,{site:'MLM',logistic_type:'remote'});
    if(req.method==='POST'){
      assert(!purchase);
      const body=JSON.parse(raw);
      assert.deepEqual(body,{purchase_order_id:'',cost_cny:'16.50',warehouse_address:'',purchase_tracking_number:'QA778899',updated_at:null});
      purchase={...body,order_id:oid,source:'manual',updated_at:now};
      Object.assign(order,{purchase_cost_cny:body.cost_cny,purchase_tracking_number:body.purchase_tracking_number});
      record('purchase-saved');
    }else{assert.equal(req.method,'GET');record(purchase?'purchase-readback':'purchase-empty')}
    return reply({purchase,warehouse_addresses:[],tracking_purchase_enabled:true});
  }
  if(path===base+'/copy-tasks' && req.method==='POST'){
    const body=JSON.parse(raw);
    assert.match(body.request_id,/^[0-9a-f-]{36}$/i);
    assert.deepEqual(body,{...scope,item_id:listing.id,request_id:body.request_id});
    if(!original){original=body;record('copy-unknown');return reply({},503)}
    assert(existsSync('evidence/explicit-confirmation.flag'),'attempted retry before explicit confirmation');
    assert.deepEqual(body,original);
    assert(events.includes('receipt-404')&&!events.includes('confirmed-reuse'));
    record('confirmed-reuse');return reply(task);
  }
  // These incidental client requests remain denied. No upstream service is attached.
  if(req.method==='POST' && [shopPath+'/connection-check',base+'/order-title-translations',shopPath+'/orders/'+oid+'%2Fimage-refresh'].includes(path)){
    record('denied:'+path);return reply({},405);
  }
  if(req.method!=='GET'){console.log('FIXTURE blocked',req.method,path);record('unexpected-write');return reply({},405)}
  if(path===base)return reply({items:[shop]});
  if(path.endsWith('/orders/search')||path===shopPath+'/orders'){
    record('orders');return reply({items:[order],has_more:false,query:q.q,store_filter:path.split('/')[4],site_filter:q.site,purchase_filter:q.purchase});
  }
  if(path===shopPath+'/orders/'+oid)return reply(order);
  if(path===shopPath+'/published-listings'){record('listings');return reply({items:[listing],total:1,synced_at:now})}
  if(path===base+'/copy-worker-readiness'){assert.equal(q.store_id,sid);record('worker-read');return reply({state:'unready'})}
  if(path===base+'/copy-request-receipt'){
    assert.deepEqual(q,original);
    const code=events.includes('receipt-503')?404:503;record('receipt-'+code);return reply({},code);
  }
  if(path===base+'/copy-tasks/'+task.id)return reply(task);
  return reply({},404);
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
const ps=spawn('pwsh',['-NoProfile','-File','scripts/ci/qa-recovery.ps1'],{stdio:'inherit'});
const [code]=await once(ps,'exit');
api.close();updates.close();
assert.equal(code,0);
assert.equal(events.filter(x=>x==='login').length,1);
for(const key of ['purchase-saved','purchase-readback','copy-unknown','worker-read','receipt-503','receipt-404','confirmed-reuse'])assert(events.includes(key),key);
assert(!events.includes('unexpected-write'));
console.log('PASS isolated purchase and copy recovery');
