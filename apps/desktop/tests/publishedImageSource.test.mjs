import assert from "node:assert/strict";
import test from "node:test";
import { publishedCardImageFallbackUrl, publishedCardImageUrl, securePictureUrl } from "../src/publishedImageSource.ts";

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
