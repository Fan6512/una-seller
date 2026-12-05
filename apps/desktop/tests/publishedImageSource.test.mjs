import assert from "node:assert/strict";
import test from "node:test";
import { publishedCardImageUrl } from "../src/publishedImageSource.ts";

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

test("published card keeps a distinct HTTPS thumbnail as runtime fallback", async () => {
  const { publishedCardImageFallbackUrl } = await import("../src/publishedImageSource.ts");
  const item = {
    secure_thumbnail: "https://img.example/thumbnail.jpg",
    pictures: [{ id: "1", secure_url: "https://img.example/picture.jpg" }],
  };
  assert.equal(publishedCardImageFallbackUrl(item), "https://img.example/thumbnail.jpg");
  assert.equal(publishedCardImageFallbackUrl(item, item.secure_thumbnail), undefined);
});

test("published card does not retry an insecure or duplicate fallback", async () => {
  const { publishedCardImageFallbackUrl } = await import("../src/publishedImageSource.ts");
  assert.equal(publishedCardImageFallbackUrl({
    secure_thumbnail: "http://img.example/thumbnail.jpg",
    pictures: [{ secure_url: "https://img.example/picture.jpg" }],
  }), undefined);
});
