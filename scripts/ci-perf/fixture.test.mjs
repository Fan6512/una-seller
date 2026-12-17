import {test} from 'node:test';
import assert from 'node:assert/strict';
import {fixtureSwitches} from './fixture.mjs';
import {hashObject} from './binding.mjs';
const base={TEST_DATABASE_URL:'postgresql://postgres:postgres@127.0.0.1:5432/una_seller_test?sslmode=disable',GOWORK:'off',GOFLAGS:''};
test('fixture requires exact mode-specific switches',()=>{
 const normal=fixtureSwitches('normal',base);
 const d33=fixtureSwitches('d33',{...base,WB06D33_FULL_MATRIX:'1',WB06D33_REQUIRE_PG:'1'});
 assert.notEqual(hashObject(normal),hashObject(d33));
 assert.throws(()=>fixtureSwitches('d33',base));
 assert.throws(()=>fixtureSwitches('normal',{...base,WH_PERF_01A:'1'}));
 assert.throws(()=>fixtureSwitches('normal',{...base,TEST_RESTART_PHASE:'before'}));
 assert.throws(()=>fixtureSwitches('normal',{...base,TEST_DATABASE_URL:'not-loopback'}));
 assert.throws(()=>fixtureSwitches('normal',{...base,GOFLAGS:'-tags=other'}));
});
test('fixture projection excludes arbitrary environment and secrets',()=>{
 const secret={...base,GH_TOKEN:'secret',TEST_MEDIA_S3_SECRET_KEY:'secret',OTHER:'secret'};
 assert.deepEqual(fixtureSwitches('normal',secret),fixtureSwitches('normal',base));
 assert.ok(!JSON.stringify(fixtureSwitches('normal',secret)).includes('secret'));
});
