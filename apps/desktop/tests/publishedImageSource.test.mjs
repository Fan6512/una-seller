import assert from "node:assert/strict";
import test from "node:test";
import { readFileSync } from "node:fs";
import { hasPublishedImageRecord, publishedCardImageFallbackUrl, publishedCardImageUrl, securePictureUrl } from "../src/publishedImageSource.ts";

test("published card prefers the official picture URL over the low-resolution thumbnail", () => {
  assert.equal(publishedCardImageUrl({
    secure_thumbnail: "https://img.example/thumbnail.jpg",
    pictures: [{ id: "1", secure_url: "https://img.example/picture.jpg" }],
  }), "https://img.example/picture.jpg");
});

test("published card falls back to secure_thumbnail when no HTTPS picture URL exists", () => {
  assert.equal(publishedCardImageUrl({
    secure_thumbnail: "https://img.example/thumbnail.jpg",
    pictures: [{ id: "1", secure_url: "http://img.example/picture.jpg" }],
  }), "https://img.example/thumbnail.jpg");
});

test("published card omits invalid or insecure image sources", () => {
  assert.equal(publishedCardImageUrl({
    secure_thumbnail: "http://img.example/thumbnail.jpg",
    pictures: [{ url: "http://img.example/picture.jpg" }],
  }), undefined);
});

test("published card keeps a distinct HTTPS thumbnail as runtime fallback", () => {
  const item = {
    secure_thumbnail: "https://img.example/thumbnail.jpg",
    pictures: [{ id: "1", secure_url: "https://img.example/picture.jpg" }],
  };
  assert.equal(publishedCardImageFallbackUrl(item), "https://img.example/thumbnail.jpg");
  assert.equal(publishedCardImageFallbackUrl(item, item.secure_thumbnail), undefined);
});

test("published card does not retry an insecure or duplicate fallback", () => {
  assert.equal(publishedCardImageFallbackUrl({
    secure_thumbnail: "http://img.example/thumbnail.jpg",
    pictures: [{ secure_url: "https://img.example/picture.jpg" }],
  }), undefined);
});

test("a later gallery image never replaces an invalid first cover image", () => {
  assert.equal(publishedCardImageUrl({
    secure_thumbnail: "https://img.example/thumbnail.jpg",
    pictures: [
      { id: "cover", secure_url: "http://img.example/cover.jpg" },
      { id: "gallery", secure_url: "https://img.example/gallery.jpg" },
    ],
  }), "https://img.example/thumbnail.jpg");
});

test("picture URL selection prefers an HTTPS source even when secure_url is invalid", () => {
  assert.equal(securePictureUrl({
    secure_url: "http://img.example/picture.jpg",
    url: "https://img.example/picture-secure.jpg",
  }), "https://img.example/picture-secure.jpg");
});


test("published image evidence survives display URL filtering", () => {
  assert.equal(hasPublishedImageRecord({}), false);
  assert.equal(hasPublishedImageRecord({ pictures: [], secure_thumbnail: "" }), false);
  for (const item of [
    { pictures: [{ url: "http://img.example/cover.jpg" }] },
    { pictures: [{}] },
    { secure_thumbnail: "http://img.example/thumb.jpg" },
  ]) {
    assert.equal(publishedCardImageUrl(item), undefined);
    assert.equal(hasPublishedImageRecord(item), true);
  }
});

const app = readFileSync(new URL("../src/App.tsx", import.meta.url), "utf8");
const ownProducts = readFileSync(new URL("../src/OwnProductsPage.tsx", import.meta.url), "utf8");
const publishedView = readFileSync(new URL("../src/PublishedListingView.tsx", import.meta.url), "utf8");

test("workbench uses the shared ProductImage rather than a duplicate local component", () => {
  assert.ok(app.includes('import { ProductImage } from "./ProductImage";'));
  assert.ok(!app.includes("function ProductImage("));
  assert.match(app, /className="gallery-main" eager reveal retryable/);
  assert.match(ownProducts, /eager retryable onRetry=\{refresh\}/);
  assert.match(publishedView, /sourcePresent=\{true\}[^>]*retryable/);
  assert.ok(publishedView.includes("sourcePresent={hasPublishedImageRecord(item)}"));
  assert.equal(publishedView.split("sourcePresent={hasPublishedImageRecord(row.fromItem)}").length - 1, 2);
  assert.ok(publishedView.includes("hasPublishedImageRecord(row.fromItem) ? <div className=\"published-photo-item\">"));
});

import { imageCandidates, nextImageAttempt } from "../src/productImageSource.ts";

test("shared product image retains exact signed HTTPS URLs, order and distinct fallback", () => {
  const original = "https://img.example/original%20file.jpg?X-Amz-Signature=abc%2Fdef&z=2";
  const fallback = "https://img.example/small.jpg";
  assert.deepEqual(imageCandidates(original, fallback), [original, fallback]);
  assert.deepEqual(imageCandidates(original, original), [original]);
  assert.deepEqual(imageCandidates(undefined, fallback), [fallback]);
});

test("shared product image omits unsafe or malformed sources", () => {
  for (const value of ["http://img.example/a", "javascript:alert(1)", "data:image/png;base64,a", "https://", "https://user:pass@img.example/a", "https://img.example/a b", "https://img.example/a\\b"]) {
    assert.deepEqual(imageCandidates(value), [], value);
  }
});

test("shared product image stops after the final failure and ignores stale errors", () => {
  let index = nextImageAttempt(0, 0, 2);
  assert.equal(index, 1);
  assert.equal(nextImageAttempt(index, 0, 2), 1);
  index = nextImageAttempt(index, 1, 2);
  assert.equal(index, 2);
  assert.equal(nextImageAttempt(index, 1, 2), 2);
  assert.equal(nextImageAttempt(index, 2, 2), 2);
  assert.equal(nextImageAttempt(0, 0, 0), 0);
});

import { execFile } from "node:child_process";
import { promisify } from "node:util";
import { mkdtemp, rm } from "node:fs/promises";
import { tmpdir } from "node:os";
import { join } from "node:path";
import { createServer } from "vite";

const imageFixture = String.raw`
import React from "react";
import { createRoot } from "react-dom/client";
import { flushSync } from "react-dom";
import { ProductImage } from "/src/ProductImage.tsx";
import "/src/publishedListings.css";
const root = createRoot(document.querySelector("main"));
const primary = "https://image-fixture.invalid/primary.png";
const fallback = "https://image-fixture.invalid/fallback.png";
const check = (ok, message) => { if (!ok) throw Error(message); };
const render = (src, fallbackSrc, eager = false, sourcePresent = false) => flushSync(() => root.render(
  React.createElement("div", {className:"published-photo-item"},
    React.createElement(ProductImage, {src, fallbackSrc, eager, sourcePresent:sourcePresent ? true : undefined, retryable:true, onRetry:()=>{window.__retryCount=(window.__retryCount||0)+1;}, reveal:true, className:"fixture-image", alt:"测试图片"}))));
const img = () => document.querySelector("img");
const fail = node => flushSync(() => node.dispatchEvent(new Event("error")));
const click = node => flushSync(() => node.click());
const buttonRetry = () => [...document.querySelectorAll("button")].find(node => node.textContent.trim() === "重试");
try {
  render(primary, fallback);
  const first = img(), before = first.getBoundingClientRect();
  check(first.getAttribute("src") === primary && first.loading === "lazy" && first.decoding === "async" && first.referrerPolicy === "no-referrer", "primary contract");
  check(first.classList.contains("fixture-image"), "shared className was not forwarded");
  flushSync(() => first.dispatchEvent(new Event("load")));
  check(first.dataset.motionImage === "ready", "reveal animation hook was not preserved");
  fail(first);
  const second = img();
  check(second !== first && second.getAttribute("src") === fallback, "fallback not reached");
  fail(first);
  check(img() === second, "stale error advanced fallback");
  fail(second);
  const placeholder = document.querySelector(".product-image-failure");
  check(!img() && placeholder && placeholder.getAttribute("aria-label") === "测试图片：图片加载失败"
    && placeholder.textContent.includes("图片加载失败"), "failed source was confused with missing image");
  const after = placeholder.getBoundingClientRect();
  check(before.width === after.width && before.height === after.height, "failure changed image geometry");
  check(buttonRetry() !== null, "manual retry control missing");
  click(buttonRetry());
  check(img()?.getAttribute("src") === primary && window.__retryCount === 1, "manual retry did not restart the first candidate and notify its owner");
  fail(img());
  fail(img());
  check(buttonRetry() !== null, "second bounded retry was not offered");
  click(buttonRetry());
  check(img()?.getAttribute("src") === primary && window.__retryCount === 2, "second retry did not restart the source");
  fail(img());
  fail(img());
  check(!buttonRetry() && document.querySelector(".product-image-failure")?.textContent.includes("重试已用完"), "manual retries were not capped");
  render(primary, fallback);
  check(!img() && !buttonRetry(), "same source set reset exhausted retries without a source change");
  render(fallback, undefined, true);
  check(img()?.getAttribute("src") === fallback && img().loading === "eager", "new source set did not reset attempts or eager loading");
  render(undefined, undefined);
  check(!img() && document.querySelector(".image-fallback")?.getAttribute("aria-label") === "测试图片：暂无图片"
    && !document.querySelector(".product-image-failure"), "missing image was confused with a failed source");
  render(undefined, undefined, false, true);
  check(!img() && document.querySelector(".product-image-failure") && !buttonRetry(), "returned image record without a usable URL was misclassified as no image");
  render("http://image-fixture.invalid/insecure.png");
  check(!img() && document.querySelector(".product-image-failure") && !buttonRetry(), "unsafe source was requested or offered an impossible retry");
  document.body.dataset.result = "pass";
} catch (error) { document.body.dataset.result = "fail"; document.body.append(error.message); }
`;

test("shared ProductImage browser behavior: finite fallback, manual retry, missing-vs-failed state and stable geometry", {timeout:45_000}, async () => {
  const profile = await mkdtemp(join(tmpdir(), "una-product-image-"));
  const server = await createServer({
    cacheDir:join(profile,"vite-cache"), server:{host:"127.0.0.1",port:0,hmr:false}, optimizeDeps:{include:["react","react-dom","react-dom/client","react/jsx-runtime"]},
    plugins:[{name:"product-image-fixture",enforce:"pre",
      resolveId(id){if(id==="/product-image-fixture.js")return "\0product-image-fixture";},
      load(id){if(id==="\0product-image-fixture")return imageFixture;},
      configureServer(server){server.middlewares.use(async(req,res,next)=>{
        if(req.url!=="/product-image-fixture")return next();
        res.setHeader("Content-Type","text/html; charset=utf-8");
        res.end(await server.transformIndexHtml(req.url,'<!doctype html><html><head></head><body><main></main><script type="module" src="/product-image-fixture.js"></script></body></html>'));
      });}}]
  });
  try {
    await server.listen();
    const chrome=process.env.CHROME_BIN??(process.platform==="win32"?"C:/Program Files/Google/Chrome/Application/chrome.exe":"google-chrome");
    const {stdout}=await promisify(execFile)(chrome,["--headless","--no-sandbox","--disable-background-networking",
      "--host-resolver-rules=MAP image-fixture.invalid ~NOTFOUND",
      "--user-data-dir="+profile,"--dump-dom","--virtual-time-budget=10000",
      "http://127.0.0.1:"+server.httpServer.address().port+"/product-image-fixture"],{timeout:30_000});
    assert.ok(stdout.includes('data-result="pass"'),stdout.slice(-1800));
  } finally {await server.close();await rm(profile,{recursive:true,force:true,maxRetries:5,retryDelay:200});}
});
