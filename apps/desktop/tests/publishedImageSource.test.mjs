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
