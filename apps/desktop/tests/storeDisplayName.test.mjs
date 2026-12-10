import assert from "node:assert/strict";
import test from "node:test";
import { storeDisplayName } from "../src/storeDisplayName.ts";

test("custom store display name takes precedence over official nickname", () => {
  assert.equal(storeDisplayName({ display_name: "巴西主店", nickname: "Long CBT Seller Nickname", seller_id: "123" }), "巴西主店");
});

test("custom names are trimmed before display", () => {
  assert.equal(storeDisplayName({ display_name: "  巴西主店  ", nickname: "Official Seller", seller_id: "123" }), "巴西主店");
});

test("official nickname remains the fallback and is not overwritten", () => {
  assert.equal(storeDisplayName({ display_name: "", nickname: "Official Seller", seller_id: "123" }), "Official Seller");
});

test("seller id is the final stable fallback", () => {
  assert.equal(storeDisplayName({ display_name: "", nickname: "", seller_id: "123" }), "123");
});
