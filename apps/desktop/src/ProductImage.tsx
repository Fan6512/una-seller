import { useState, type ReactNode } from "react";
import { imageCandidates, nextImageAttempt } from "./productImageSource";

type Props = {
  src?: string | null;
  fallbackSrc?: string | null;
  alt: string;
  eager?: boolean;
  placeholder?: ReactNode;
};

// The keyed attempt scope resets synchronously when the ordered source set
// changes. No retry loops, URL mutations, shared state or persistent cache.
export function ProductImage({ src, fallbackSrc, ...props }: Props) {
  const candidates = imageCandidates(src, fallbackSrc);
  return <ImageAttempt key={JSON.stringify(candidates)} candidates={candidates} {...props} />;
}

function ImageAttempt({ candidates, alt, eager = false, placeholder }: Omit<Props, "src" | "fallbackSrc"> & { candidates: string[] }) {
  const [attempt, setAttempt] = useState(0);
  const source = candidates[attempt];
  if (!source) return <>{placeholder ?? <span className="product-image-placeholder" role={alt ? "img" : undefined} aria-label={alt ? alt + "：暂无图片" : undefined}>暂无图片</span>}</>;
  return <img key={attempt} src={source} alt={alt}
    loading={eager ? "eager" : "lazy"} decoding="async" referrerPolicy="no-referrer"
    onError={() => setAttempt(current => nextImageAttempt(current, attempt, candidates.length))} />;
}
