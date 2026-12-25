export function trustedOrderImage(src?: string) {
  if (!src) return false;
  try {
    const uri = new URL(src);
    return uri.protocol === "https:" && !uri.username && !uri.password && !uri.port &&
      (uri.hostname === "mlstatic.com" || uri.hostname.endsWith(".mlstatic.com"));
  } catch { return false; }
}

// Only the verified maximum-size picture URL is accepted by callers. No URL
// transformation, thumbnail fallback, credentials, remote code or new CSP.
export async function copyOrderText(value:string):Promise<boolean>{
  try{
    if(!navigator.clipboard?.writeText)return false;
    await navigator.clipboard.writeText(value);
    return true;
  }catch{return false;}
}
export function verifiedOriginalDimensions(size?:string){
  if(!size||!/^([1-9][0-9]{0,4})x([1-9][0-9]{0,4})$/.test(size))return undefined;
  const [width,height]=size.split("x").map(Number);
  return width*height<=16_000_000?{width,height}:undefined;
}
export async function copyVerifiedOrderImage(src: string | undefined, size: string|undefined) {
  const expected=verifiedOriginalDimensions(size);
  if(!expected)throw Error("原图预期尺寸未核实或超出安全范围");
  if(!trustedOrderImage(src))throw Error("未取得已核实主图原图");
  if(!navigator.clipboard?.write||typeof ClipboardItem==="undefined")throw Error("当前环境不支持复制图片");
  const png=new Promise<Blob>((resolve,reject)=>{
    const image=new Image();
    image.crossOrigin="anonymous";image.referrerPolicy="no-referrer";
    const timeout=setTimeout(()=>{image.src="";reject(Error("读取主图超时"));},8000);
    image.onerror=()=>{clearTimeout(timeout);reject(Error("读取原图失败"));};
    image.onload=()=>{
      clearTimeout(timeout);
      const width=image.naturalWidth,height=image.naturalHeight;
      if(width!==expected.width||height!==expected.height){reject(Error("实际原图尺寸与平台证据不一致"));return;}
      try{
        const canvas=document.createElement("canvas");canvas.width=width;canvas.height=height;
        const context=canvas.getContext("2d");if(!context)throw Error("无法读取图片");
        context.drawImage(image,0,0);
        canvas.toBlob(blob=>blob?resolve(blob):reject(Error("图片读取失败")),"image/png");
      }catch(error){reject(error);}
    };
    image.src=src!;
  });
  // Request clipboard under the original user gesture; the promise keeps
  // native pixel dimensions without scaling and fails if CORS disallows it.
  void png.catch(()=>{});
  await Promise.all([png,navigator.clipboard.write([new ClipboardItem({"image/png":png})])]);
}
