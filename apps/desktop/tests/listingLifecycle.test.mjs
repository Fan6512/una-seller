import assert from "node:assert/strict";
import test from "node:test";
import {listingLifecycle} from "../src/listingLifecycle.ts";
test("platform lifecycle does not infer state from stock or operation failures",()=>{
 assert.deepEqual(listingLifecycle("active",[],"MLB"),{label:"在售",raw:"active",sub:"无",active:true});
 assert.equal(listingLifecycle("active",["warning","new_reason"],"MLB").sub,"warning / new_reason");
 assert.equal(listingLifecycle("active",[],"CBT").label,"已启用");
 assert.equal(listingLifecycle("under_review",["waiting_for_patch"],"MLB").label,"审核中");
 assert.equal(listingLifecycle("platform_future_state",null,"MLB").label,"未知状态（platform_future_state）");
 assert.equal(listingLifecycle(undefined,undefined,"MLB").label,"状态未返回");
 assert.equal(listingLifecycle("",["warning",{}],"MLB").sub,"未返回或无法识别");
});