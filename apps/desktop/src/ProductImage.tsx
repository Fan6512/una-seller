import { useState, type ReactNode } from "react";
import Icon from "./Icon";
import { imageCandidates, nextImageAttempt } from "./productImageSource";
import "./productImage.css";

const MAX_MANUAL_RETRIES = 2;

type Props = {
  src?: string | null;
  fallbackSrc?: string | null;
  alt: string;
  className?: string;
  eager?: boolean;
  reveal?: boolean;
  retryable?: boolean;
  sourcePresent?: boolean;
  onRetry?: () => void;
  placeholder?: ReactNode;
};

// The keyed attempt scope resets synchronously when the ordered source set
// changes. Retries are explicit and bounded; source URLs are never rewritten.
export function ProductImage({ src, fallbackSrc, sourcePresent, ...props }: Props) {
  const candidates = imageCandidates(src, fallbackSrc);
  const sourceProvided = sourcePresent ?? Boolean(src || fallbackSrc);
  return <ImageAttempt key={JSON.stringify([candidates, sourceProvided])}
    candidates={candidates} sourceProvided={sourceProvided} {...props} />;
}

function ImageAttempt({ candidates, sourceProvided, alt, className = "", eager = false,
  reveal = false, retryable = false, onRetry, placeholder }: Omit<Props, "src" | "fallbackSrc" | "sourcePresent"> & {
    candidates: string[];
    sourceProvided: boolean;
  }) {
  const [attempt, setAttempt] = useState(0);
  const [loadedSource, setLoadedSource] = useState<string | null>(null);
  const [manualRetries, setManualRetries] = useState(0);
  const source = candidates[attempt];
  if (!source) {
    if (!sourceProvided) return <>{placeholder ?? <span className={"image-fallback " + className}
      role="img" aria-label={alt ? alt + "：暂无图片" : "暂无图片"}><Icon name="image" size={24} /></span>}</>;
    return <span className={"image-fallback product-image-placeholder product-image-failure " + className}
      role="group" aria-label={alt ? alt + "：图片加载失败" : "图片加载失败"}>
      <Icon name="image" size={20} />
      <span>图片加载失败</span>
      {retryable && candidates.length > 0 && (manualRetries < MAX_MANUAL_RETRIES
        ? <button type="button" className="product-image-retry"
            onClick={() => { onRetry?.(); setManualRetries(count => count + 1); setLoadedSource(null); setAttempt(0); }}>重试</button>
        : <span>重试次数已用完，请重新加载商品</span>)}
    </span>;
  }
  return <img key={attempt} className={className} src={source} alt={alt}
    loading={eager ? "eager" : "lazy"} decoding="async" referrerPolicy="no-referrer"
    data-motion-image={reveal && loadedSource === source ? "ready" : undefined}
    onLoad={reveal ? () => setLoadedSource(source) : undefined}
    onError={() => setAttempt(current => nextImageAttempt(current, attempt, candidates.length))} />;
}
