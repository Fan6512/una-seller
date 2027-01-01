import assert from "node:assert/strict";
import test from "node:test";
import {readFileSync} from "node:fs";
import {publicationTargetKey,publicationStoreUncertain,publicationRecordLabel} from "../src/publicationRecords.ts";
test("same store history does not release another site's uncertain request",()=>{
 const state={[publicationTargetKey("one","MLM")]:true,[publicationTargetKey("one","MLB")]:false};
 assert.equal(publicationStoreUncertain(state,"one"),true);
 assert.equal(publicationStoreUncertain(state,"two"),false);
 assert.match(publicationRecordLabel({state:"confirmed_not_created"}),/须取得新审批/);
 assert.match(publicationRecordLabel({state:"pending_verify"}),/不重发/);
 assert.match(publicationRecordLabel({state:"success"}),/不重复刊登/);
 // The GET readback stores records but never mutates the in-flight uncertainty.
 const page=readFileSync(new URL("../src/OwnProductsPage.tsx",import.meta.url),"utf8");
 const start=page.indexOf("void getPublicationTargets(product.id,controller.signal).then(");
 const end=page.indexOf("}).catch(",start);
 assert.ok(start>=0&&end>start,"missing publication target readback");
 const receive=page.slice(start,end);
 assert.match(receive,/setRecords\(history\?\?\[\]\)/);
 assert.doesNotMatch(receive,/setUncertainTargets/);
});