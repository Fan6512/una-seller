import { useCallback, useEffect, useRef, useState, useSyncExternalStore, type ReactNode } from "react";
import { authLifetime } from "./auth";
import { productThumbnailCache, publicThumbnailSource } from "./productImageCache";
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
  // Never adopt a new session around old component props. The authenticated
  // workspace is remounted for the new account; old mounted views stay revoked.
  const [life] = useState(authLifetime);
  const subscribe = useCallback((notify:()=>void)=>{
    life.addEventListener("abort",notify,{once:true});
    return ()=>life.removeEventListener("abort",notify);
  },[life]);
  const revoked=useSyncExternalStore(subscribe,()=>life.aborted,()=>life.aborted);
  const candidates = imageCandidates(src, fallbackSrc);
  const sourceProvided = sourcePresent ?? Boolean(src || fallbackSrc);
  if(revoked)return <span className={"image-fallback "+(props.className??"")} role="img" aria-label="图片会话已结束"/>;
  return <ImageAttempt key={JSON.stringify([candidates, sourceProvided])}
    candidates={candidates} sourceProvided={sourceProvided} life={life} {...props} />;
}

function ImageAttempt({ candidates, sourceProvided, alt, className = "", eager = false,
  reveal = false, retryable = false, onRetry, placeholder, life }: Omit<Props, "src" | "fallbackSrc" | "sourcePresent"> & {
    life: AbortSignal;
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
        : <span>重试已用完，请刷新页面</span>)}
    </span>;
  }
  return <ImageSource key={manualRetries+":"+attempt} life={life} source={source} className={className} alt={alt}
    eager={eager} cacheEligible={!eager&&!reveal&&manualRetries===0&&publicThumbnailSource(source)}
    ready={reveal&&loadedSource===source} onLoad={reveal?()=>setLoadedSource(source):undefined}
    onFailure={()=>{if(!life.aborted)setAttempt(current=>nextImageAttempt(current,attempt,candidates.length));}}/>;
}

function ImageSource({life,source,className,alt,eager,cacheEligible,ready,onLoad,onFailure}:{
  life:AbortSignal;source:string;className:string;alt:string;eager:boolean;cacheEligible:boolean;
  ready:boolean;onLoad?:()=>void;onFailure:()=>void;
}) {
  const img=useRef<HTMLImageElement>(null);
  const [candidate,setCandidate]=useState<string|null>(null);
  useEffect(()=>{
    if(!cacheEligible||life.aborted)return;
    const node=img.current;if(!node)return;
    let live=true, started=false, observer:IntersectionObserver|undefined;
    const start=()=>{
      if(!live||life.aborted||started)return;
      started=true;observer?.disconnect();
      void productThumbnailCache.get(source,life).then(next=>{
        if(live&&!life.aborted)setCandidate(next??source);
      });
    };
    try{
      observer=new IntersectionObserver(entries=>{
        if(entries.some(entry=>entry.target===node&&entry.isIntersecting))start();
      },{rootMargin:"120px"});
      observer.observe(node);
    }catch{observer?.disconnect();setCandidate(source);}
    return ()=>{live=false;observer?.disconnect();};
  },[cacheEligible,life,source]);
  const display=cacheEligible?candidate:source;
  const pending=!display;
  return <img key={display===source?"direct":display?"cached":"pending"} ref={img} className={className+(pending?" product-image-pending":"")} src={display??undefined} alt={alt}
    loading={eager?"eager":"lazy"} decoding="async" referrerPolicy="no-referrer"
    aria-busy={pending||undefined} data-motion-image={ready?"ready":undefined}
    onLoad={onLoad} onError={()=>{
      if(life.aborted||!display)return;
      // A rejected derived image is not evidence that the original URL failed.
      if(cacheEligible&&display!==source){productThumbnailCache.discard(source,life,display);setCandidate(source);}
      else onFailure();
    }}/>;
}
