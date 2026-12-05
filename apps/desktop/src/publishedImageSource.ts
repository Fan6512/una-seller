type PictureSource = { secure_url?: string; url?: string };
type ListingImageSource = { secure_thumbnail?: string; pictures?: PictureSource[] };

export function securePictureUrl(picture: PictureSource | undefined): string | undefined {
  if (picture?.secure_url?.startsWith("https://")) return picture.secure_url;
  if (picture?.url?.startsWith("https://")) return picture.url;
  return undefined;
}

export function publishedCardImageUrl(item: ListingImageSource): string | undefined {
  // The platform's first picture is the cover. Never promote a later gallery
  // image to cover position when the actual first picture has no HTTPS URL.
  return securePictureUrl(item.pictures?.[0]) ??
    (item.secure_thumbnail?.startsWith("https://") ? item.secure_thumbnail : undefined);
}

export function publishedCardImageFallbackUrl(
  item: ListingImageSource,
  primary = publishedCardImageUrl(item),
): string | undefined {
  const fallback = item.secure_thumbnail;
  return fallback?.startsWith("https://") && fallback !== primary ? fallback : undefined;
}
