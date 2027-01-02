const test = require("node:test");
const assert = require("node:assert/strict");
require("../amazon-core.js");
const core = globalThis.UnaAmazonCore;
test("reject unrelated hosts and normalize Amazon ASIN", () => {
  assert.equal(core.canonicalAmazonURL("https://www.amazon.com/name/dp/B0ABC12345?ref=xyz"), "https://www.amazon.com/dp/B0ABC12345");
  assert.equal(core.canonicalAmazonURL("https://amazon.com/gp/product/B0ABC12345"), "https://www.amazon.com/dp/B0ABC12345");
  assert.equal(core.canonicalAmazonURL("https://amazon.co.uk/dp/B0ABC12345"), null);
});
test("parse exact prices, not price ranges", () => {
  assert.equal(core.parsePrice("$18.59"), "18.59");
  assert.equal(core.parsePrice("$18"), "18.00");
  assert.equal(core.parsePrice("$1,234.56"), "1234.56");
  for (const raw of ["$1,23", "$18.590", "$18.", "$.59", "$1,234.5", "$18–20", "USD $18.59", "$18.59abc"]) {
    assert.equal(core.parsePrice(raw), null, raw);
  }
  assert.equal(core.parsePrice("$9.50 - $15.00"), null);
});
function fakeImage(attrs = {}) {
  return { getAttribute: k => attrs[k] || null };
}
function fakePage() {
  const hero = fakeImage({
    "data-old-hires":"https://m.media-amazon.com/images/I/61ABC._AC_SL1500_.jpg",
    "data-a-dynamic-image":JSON.stringify({
      "https://m.media-amazon.com/images/I/61ABC._AC_SY300_.jpg":[300,300],
      "https://m.media-amazon.com/images/I/61ABC._AC_SL900_.jpg":[900,900]
    })
  });
  const imageThumb = fakeImage({ src:"https://m.media-amazon.com/images/I/71SECOND._AC_US40_.jpg" });
  const videoThumb = fakeImage({ src:"https://m.media-amazon.com/images/I/VIDEO._AC_US40_.jpg" });
  const photos = [
    { className:"imageThumbnail", querySelector: selector => selector==="img" ? imageThumb : null },
    { className:"videoThumbnail", querySelector: selector => selector==="img" ? videoThumb : null }
  ];
  return {
    querySelector: s => s==="#landingImage" ? hero : null,
    querySelectorAll: s => s==="#altImages li, #imageBlockThumbs li" ? photos : []
  };
}
test("dedupe Amazon image sizes, upgrade thumbnails, exclude video thumbnails", () => {
  const images=core.collectImages(fakePage());
  assert.equal(images.length,2);
  assert.deepEqual(images.map(x=>x.type),["main","additional"]);
  assert.equal(images[0].url,"https://m.media-amazon.com/images/I/61ABC._AC_SL1500_.jpg");
  assert.equal(images[1].url,"https://m.media-amazon.com/images/I/71SECOND.jpg");
  assert.ok(!images.some(x=>x.url.includes("VIDEO")));
});
test("only permitted Amazon image domains",()=>{
  assert.equal(core.imageInfo("https://m.media-amazon.com/images/I/video-poster.jpg"), null);
  assert.equal(core.imageInfo("https://m.media-amazon.com/images/I/ABC._SS40_PKdp-play-icon-overlay__.jpg"), null);
  assert.equal(core.imageInfo("https://evil.example/images/I/61ABC._AC_SL1500_.jpg"),null);
  assert.equal(core.imageInfo("https://m.media-amazon.com/images/I/61ABC._AC_SL200_.jpg").key, "61ABC");
});
test("blocked and missing product information never pretend complete",()=>{
  const blocked={title:"Robot Check",querySelector:()=>null};
  assert.throws(()=>core.parseProduct(blocked,"https://www.amazon.com/dp/B0ABC12345"),/验证码/);
  const noInfo={title:"Example",querySelector:s=>s==="#productTitle"?{textContent:"A product"}:s===".a-price .a-offscreen"?{textContent:"$12.99"}:null,querySelectorAll:()=>[]};
  const result=core.parseProduct(noInfo,"https://www.amazon.com/dp/B0ABC12345");
  assert.equal(result.collection_status,"partial");
  assert.deepEqual(result.missing_fields,["price","images","bullet_points","description"]);
});
test("search controls mount inside the matched card, never as siblings of its heading",()=>{
  const fs=require("node:fs");
  const content=fs.readFileSync(require("node:path").join(__dirname,"../content.js"),"utf8");
  assert.match(content,/mount\.appendChild\(createControl\(url\)\)/);
  assert.doesNotMatch(content,/insertAdjacentElement\(["']afterend/);
});

const fs = require("node:fs");
const path = require("node:path");
const source = fs.readFileSync(path.join(__dirname, "image-block-atf.fixture.txt"), "utf8");
const url = "https://www.amazon.com/dp/B0ABC12345?th=1&psc=1";
const heroURL = "https://m.media-amazon.com/images/I/MainA._AC_SY395_.jpg";
const page = (heroAttributes, script = source) => ({
  querySelector: selector => selector === "#landingImage" ? fakeImage(heroAttributes) :
    selector === "#productTitle" ? {textContent: "Synthetic product"} : null,
  querySelectorAll: selector => selector === "#imageBlock_feature_div script" ? [{textContent: script}] : []
});

test("reads only the active ImageBlockATF gallery when the DOM has no thumbnails", () => {
  const product = core.parseProduct(page({src: heroURL}), url);
  assert.equal(product.source_url, "https://www.amazon.com/dp/B0ABC12345");
  assert.deepEqual(product.images, [
    {url: "https://m.media-amazon.com/images/I/MainA._AC_SY695_.jpg", type: "main"},
    {url: "https://m.media-amazon.com/images/I/PhotoB._AC_SL1500_.jpg", type: "additional"}
  ]);
  assert.ok(!product.missing_fields.includes("additional_images"));

  const wrongMedia = core.parseProduct(page({src: heroURL}, source.replace('"physicalIdForMedia":"PhotoB"', '"physicalIdForMedia":"WrongColor"')), url);
  assert.equal(wrongMedia.images[1].url, "https://m.media-amazon.com/images/I/PhotoB._AC_SY200_.jpg");

  const partial = core.parseProduct(page({src: heroURL}, ""), url);
  assert.equal(partial.images.length, 1);
  assert.ok(partial.missing_fields.includes("additional_images"));
});

test("uses the same hero element's hires or dynamic image for a placeholder src", () => {
  const src = "data:image/gif;base64,R0lGODlh";
  for (const attrs of [
    {"data-old-hires": heroURL},
    {"data-image-hires": heroURL},
    {"data-a-dynamic-image": JSON.stringify({
      [heroURL]: [395,395],
      [heroURL.replace("395", "695")]: [695,695]
    })}
  ]) {
    const product = core.parseProduct(page({src, ...attrs}), url);
    assert.deepEqual(product.images.map(image => image.type), ["main", "additional"]);
    assert.ok(!product.missing_fields.includes("additional_images"));
  }
});

test("rejects the gallery when the lazy hero identity is different or ambiguous", () => {
  const src = "data:image/gif;base64,R0lGODlh";
  const otherHero = heroURL.replace("MainA", "mainA");
  const product = core.parseProduct(page({src, "data-old-hires": otherHero}), url);
  assert.deepEqual(product.images, [{url: otherHero, type: "main"}]);
  assert.ok(product.missing_fields.includes("additional_images"));
  assert.equal(product.collection_status, "partial");

  const ambiguous = core.parseProduct(page({src, "data-a-dynamic-image": JSON.stringify({
    [heroURL]: [395,395], [otherHero]: [395,395]
  })}), url);
  assert.equal(ambiguous.images, undefined);
  assert.ok(ambiguous.missing_fields.includes("images"));
});

test("omits images when a thumbnail is present but the hero identity is ambiguous", () => {
  const doc = page({
    src: "data:image/gif;base64,R0lGODlh",
    "data-a-dynamic-image": JSON.stringify({
      [heroURL]: [395,395],
      [heroURL.replace("MainA", "OtherHero")]: [395,395]
    })
  });
  const query = doc.querySelectorAll;
  const thumb = fakeImage({src: "https://m.media-amazon.com/images/I/Thumbnail._AC_US40_.jpg"});
  doc.querySelectorAll = selector => selector === "#altImages li, #imageBlockThumbs li"
    ? [{className: "imageThumbnail", querySelector: name => name === "img" ? thumb : null}]
    : query(selector);

  const product = core.parseProduct(doc, url);
  assert.equal(Object.hasOwn(product, "images"), false);
  assert.ok(product.missing_fields.includes("images"));
  assert.equal(product.collection_status, "partial");
});

test("a seven-photo ATF fixture preserves one main and six ordered additional photos", () => {
  const gallery = fs.readFileSync(path.join(__dirname, "image-block-atf-seven.fixture.txt"), "utf8");
  const images = core.collectImages(page({src: heroURL}, gallery));
  assert.equal(images.length, 7);
  assert.deepEqual(images.map(image => image.type), ["main", ...Array(6).fill("additional")]);
  assert.deepEqual(images.map(image => core.imageInfo(image.url)?.key),
    ["MainA", "Photo1", "Photo2", "Photo3", "Photo4", "Photo5", "Photo6"]);
  assert.equal(new Set(images.map(image => core.imageInfo(image.url)?.key)).size, 7);
});

test("storage isolation failure blocks session operations and network requests", async () => {
  const vm = require("node:vm");
  const worker = fs.readFileSync(path.join(__dirname, "../background.js"), "utf8");
  const popup = {url: "chrome-extension://fixture/popup.html"};
  const amazon = {tab: {}, url};
  for (const setAccessLevel of [undefined, async () => { throw Error("unavailable"); }]) {
    let listener;
    const calls = [];
    const chrome = {
      storage: {local: {
        setAccessLevel,
        get: () => calls.push("get"),
        set: () => calls.push("set"),
        remove: () => calls.push("remove")
      }},
      runtime: {onMessage: {addListener: fn => { listener = fn; }}}
    };
    vm.runInNewContext(worker, {chrome, fetch: () => calls.push("fetch")});
    for (const [type, sender] of [["SESSION_STATUS", popup], ["SIGN_IN", popup], ["SIGN_OUT", popup],
      ["FETCH_AMAZON_HTML", amazon], ["SAVE_COLLECTION", amazon]]) {
      const response = await new Promise(resolve => listener({type, url}, sender, resolve));
      assert.equal(response.ok, false);
      assert.match(response.error, /无法保护扩展会话存储/);
    }
    assert.deepEqual(calls, []);
  }
});

// Synthetic Amazon option structure: explicit ASIN/direct detail URL on the
// option, accessible option label, row-local price and image. No network.
function variantNode(attrs={}, textContent="", queries={}) {
  return {
    getAttribute: name => attrs[name] ?? null,
    id: attrs.id,
    textContent,
    querySelectorAll: selector => queries[selector] || []
  };
}
function option({asin, detail, defaultAsin, label, prices=[], img, childLinks=[], otherLabel, visibleText=""}={}) {
  const imgs=img?[variantNode({alt:label,src:img, "data-old-hires":"https://evil.invalid/images/I/INVALID.jpg"})]:[];
  return variantNode({"data-asin":asin, "data-dp-url":detail, "data-defaultasin":defaultAsin}, visibleText, {
    "[data-asin], [data-dp-url], a[href]":childLinks.map(href=>variantNode({href})),
    ".swatch-title-text, .twisterTextDiv .a-truncate-full, .a-button-text .a-truncate-full":[...(label?[variantNode({},label)]:[]), ...(otherLabel?[variantNode({},otherLabel)]:[])],
    "img[alt]":imgs,
    ".a-price:not(.a-text-price) .a-offscreen":prices.map(text=>variantNode({},text))
  });
}
function variantPage(rows, extraAxis=false) {
  const group=variantNode({id:"variation_color_name"},"",{"li":rows});
  const groups=[group];
  if(extraAxis)groups.push(variantNode({id:"variation_size_name"},"",{"li":[]}));
  return {
    title:"Synthetic product",
    querySelector: selector=>selector==="#productTitle"?variantNode({},"Synthetic product"):
      selector==="#corePrice_feature_div .a-price .a-offscreen"?variantNode({},"$99.99"):
      selector==='#twister, [id^="variation_"]'?group:null,
    querySelectorAll: selector=>selector==='[id^="variation_"]'?groups:[]
  };
}
test("single-dimension source option evidence retains each child, row price and associated image, never the parent price or id",()=>{
  const product=core.parseProduct(variantPage([
    option({asin:"B0EXAMPLE1",label:"1PC",prices:["$11.99"],img:"https://m.media-amazon.com/images/I/PhotoOne._AC_SL300_.jpg"}),
    option({detail:"/dp/B0EXAMPLE2",label:"2PCS",prices:["$20.99"]}),
    option({asin:"B0EXAMPLE3",detail:"/dp/B0EXAMPLE3",label:"3PCS",prices:["$29.99","$29.99"]}),
    option({asin:"B0EXAMPLE4",label:"4PCS"}),
    option({defaultAsin:"B0PARENT01",label:"5PCS",prices:["$88.00"]})
  ]),"https://www.amazon.com/dp/B0PARENT01");
  assert.equal(product.collection_status,"partial");
  assert.ok(product.missing_fields.includes("variants_not_exhaustive"));
  assert.equal(product.price,"99.99");
  assert.deepEqual(product.variants,[
    {attributes:{Color:"1PC"},source_child_id:"B0EXAMPLE1",source_child_id_provenance:"amazon_option_asin",price:"11.99",currency:"USD",image_urls:["https://m.media-amazon.com/images/I/PhotoOne._AC_SL300_.jpg"]},
    {attributes:{Color:"2PCS"},source_child_id:"B0EXAMPLE2",source_child_id_provenance:"amazon_option_url",price:"20.99",currency:"USD"},
    {attributes:{Color:"3PCS"},source_child_id:"B0EXAMPLE3",source_child_id_provenance:"amazon_option_asin",price:"29.99",currency:"USD"},
    {attributes:{Color:"4PCS"},source_child_id:"B0EXAMPLE4",source_child_id_provenance:"amazon_option_asin"}
  ]);
  assert.ok(!JSON.stringify(product.variants).includes("B0PARENT01"));
});
test("ambiguous identifiers, labels and multiaxis choices never synthesize variants; missing and range prices stay unknown",()=>{
  const rows=[
    option({asin:"B0EXAMPLE1",label:"One",prices:["$10.00"]}),
    option({asin:"B0EXAMPLE1",label:"Two",prices:["$20.00"]}),
    option({asin:"B0EXAMPLE2",label:"Three",childLinks:["/dp/B0EXAMPLE3"]}),
    option({asin:"B0EXAMPLE3",label:"Four"}),
    option({asin:"B0EXAMPLE4",label:"Five",otherLabel:"Conflicting"}),
    option({asin:"B0EXAMPLE5",label:"Six",prices:["$9.50 - $15.00"]}),
    option({asin:"B0EXAMPLE6",label:"Seven",prices:["$10.00","$12.00"]}),
    option({asin:"B0EXAMPLE7",label:"Eight"}),
    option({detail:"https://evil.invalid/dp/B0EXAMPLE8",label:"Nine"}),
    option({asin:"B0EXAMPLE9",label:"Eight"}),
    option({asin:"B0EXAMPL10",label:"Ten",prices:["$9.50"],visibleText:"$9.50 – $15.00"}),
    option({asin:"B0EXAMPL11",label:"Eleven",prices:["$9.50"],visibleText:"$9.50–15.00"}),
    option({asin:"B0EXAMPL12",label:"Twelve",prices:["$9.50"],visibleText:"As low as $9.50"}),
  ];
  const parsed=core.parseProduct(variantPage(rows),"https://www.amazon.com/dp/B0PARENT01");
  assert.deepEqual(parsed.variants,[
    {attributes:{Color:"Six"},source_child_id:"B0EXAMPLE5",source_child_id_provenance:"amazon_option_asin"},
    {attributes:{Color:"Seven"},source_child_id:"B0EXAMPLE6",source_child_id_provenance:"amazon_option_asin"},
    {attributes:{Color:"Ten"},source_child_id:"B0EXAMPL10",source_child_id_provenance:"amazon_option_asin"},
    {attributes:{Color:"Eleven"},source_child_id:"B0EXAMPL11",source_child_id_provenance:"amazon_option_asin"},
    {attributes:{Color:"Twelve"},source_child_id:"B0EXAMPL12",source_child_id_provenance:"amazon_option_asin"}
  ]);
  const multi=core.parseProduct(variantPage(rows,true),"https://www.amazon.com/dp/B0PARENT01");
  assert.equal(multi.variants,undefined);
  assert.ok(multi.missing_fields.includes("variants_not_exhaustive"));
  assert.equal(multi.collection_status,"partial");
});
