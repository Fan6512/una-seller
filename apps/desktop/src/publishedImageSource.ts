type PictureSource = { secure_url?: string; url?: string };
type ListingImageSource = { secure_thumbnail?: string; pictures?: PictureSource[] };

export function publishedCardImageUrl(item: ListingImageSource): string | undefined {
  const picture = (item.pictures ?? []).find(candidate =>
    candidate.secure_url?.startsWith("https://") || candidate.url?.startsWith("https://"));
  if (picture?.secure_url?.startsWith("https://")) return picture.secure_url;
  if (picture?.url?.startsWith("https://")) return picture.url;
  return item.secure_thumbnail?.startsWith("https://") ? item.secure_thumbnail : undefined;
}

export function publishedCardImageFallbackUrl(
  item: ListingImageSource,
  primary = publishedCardImageUrl(item),
): string | undefined {
  const fallback = item.secure_thumbnail;
  return fallback?.startsWith("https://") && fallback !== primary ? fallback : undefined;
}
