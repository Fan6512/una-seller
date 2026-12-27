import assert from "node:assert/strict";
import test from "node:test";
import { catalogCacheLabel } from "../src/catalogCache.ts";

test("catalog badge is cached identity only for the exact usable marketplace row", () => {
 const row={id:"MLB123",una_catalog_evidence:"catalog"};
 assert.match(catalogCacheLabel("MLB","remote",row), /上次完整同步确认：这条刊登属于 Catalog/);
 assert.match(catalogCacheLabel("MLB","remote",{...row,una_catalog_evidence:"not_catalog"}), /不是 Catalog/);
 for(const [site,logistic,patch] of [["CBT","",{}],["MLM","remote",{}],["MLB","",{}],
  ["MLB","remote",{partial:true}],["MLB","remote",{detail_unavailable_at:"t"}],
  ["MLB","remote",{una_catalog_evidence:undefined,tags:["catalog_listing_eligible"]}],
  ["MLB","remote",{una_catalog_evidence:"future"}]]) {
   assert.doesNotMatch(catalogCacheLabel(site,logistic,{...row,...patch}),/完整同步确认/);
 }
});