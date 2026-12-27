import assert from "node:assert/strict";
import test from "node:test";
import { catalogCacheLabel } from "../src/catalogCache.ts";

test("catalog badge is historical identity only for the exact usable marketplace row", () => {
 const row={id:"MLB123",user_logistic_type:"remote",una_catalog_evidence:"catalog",una_catalog_observed_at:"2026-12-27T03:30:00Z"};
 const yes = catalogCacheLabel("MLB","remote",row);
 assert.match(yes,/历史完整详情（2026-12-27 03:30:00 UTC）记录：这条刊登属于 Catalog（非实时）/);
 assert.match(catalogCacheLabel("MLB","remote",{...row,una_catalog_evidence:"not_catalog"}), /不是 Catalog 刊登（非实时）/);
 for(const [site,logistic,patch] of [["CBT","",{}],["MLM","remote",{}],["MLB","",{}],["MLB","fulfillment",{}],
  ["MLB","remote",{user_logistic_type:undefined}],
  ["MLB","remote",{partial:true}],["MLB","remote",{detail_unavailable_at:"t"}],
  ["MLB","remote",{una_catalog_evidence:undefined,tags:["catalog_listing_eligible"]}],
  ["MLB","remote",{una_catalog_evidence:"future"}],
  ["MLB","remote",{una_catalog_observed_at:undefined}],["MLB","remote",{una_catalog_observed_at:""}],
  ["MLB","remote",{una_catalog_observed_at:"malformed"}],
  ["MLB","remote",{una_catalog_observed_at:"2026-02-31T03:30:00Z"}]]) {
   assert.doesNotMatch(catalogCacheLabel(site,logistic,{...row,...patch}),/历史完整详情/);
 }
});