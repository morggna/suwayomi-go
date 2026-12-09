import {useEffect,useState} from 'react';
import {BookImage} from 'lucide-react';
import {authorized,session} from './api';

type ImageEntry={url:string;status:string;size:number;references:number;key:string};
const cache=new Map<string,ImageEntry>();
const pending=new Map<string,Promise<ImageEntry>>();
let total=0;
async function fetchImage(path:string,signal?:AbortSignal):Promise<Response> {
  for (let attempt=0; attempt<2; attempt++) {
    signal?.throwIfAborted();
    let response:Response|undefined;
    try { response=await authorized(path,{signal}); } catch {
      signal?.throwIfAborted();
      if (attempt) throw Error('网络异常');
    }
    if (response) {
      if (response.ok) return response;
      if (attempt || ![502,503,504].includes(response.status)) throw Error(`HTTP ${response.status}`);
      await response.body?.cancel().catch(()=>{});
    }
    await new Promise(resolve=>setTimeout(resolve,800));
  }
  throw Error('网络异常');
}
function dispose(item:ImageEntry) {
  URL.revokeObjectURL(item.url);cache.delete(item.key);total-=item.size;
}
function prune() {
  for (const item of cache.values()) {
    if (cache.size<=120 && total<=88*1024*1024) break;
    if (!item.references) dispose(item);
  }
}
window.addEventListener('sessionchange',()=>{
  if (!session) for (const item of cache.values()) { if (!item.references) dispose(item); }
});
async function acquire(key:string,path:string,signal?:AbortSignal) {
  let item=cache.get(key);
  if (!item) {
    const download=async()=>{
      const r=await fetchImage(path,signal);
      if (!r.headers.get('Content-Type')?.startsWith('image/')) throw Error('无效图片');
      const blob=await r.blob();
      signal?.throwIfAborted();
      if(blob.size>30*1024*1024) throw Error('图片超过大小限制');
      const existing=cache.get(key);
      if(existing)return existing;
      const value={key,url:URL.createObjectURL(blob),status:r.headers.get('X-Suwayomi-Upscaled')||'',size:blob.size,references:0};
      if(value.status!=='skipped'){cache.set(key,value);total+=value.size;}
      return value;
    };
    let job=signal?download():pending.get(key);
    if (!job) {
      job=download().finally(()=>pending.delete(key));
      pending.set(key,job);
    }
    item=await job;
  }
  item.references++;
  if(item.status!=='skipped'){cache.delete(key);cache.set(key,item);prune();}
  return item;
}
function release(item:ImageEntry) {
  item.references--;
  if(item.status==='skipped'){
    if(!item.references)URL.revokeObjectURL(item.url);
  } else if(!session&&!item.references)dispose(item);
  else prune();
}

export function useImage(path:string|undefined,abortable=false) {
  const [state,setState]=useState<{path?:string;image?:ImageEntry;failed?:string}>({});
  const [retry, setRetry]=useState(0);
  useEffect(()=>{
    if(!path) return;
    const controller=abortable?new AbortController():undefined;
    let active=true, obtained:ImageEntry|undefined;
    acquire(`${session?.username || ''}:${path}`,path,controller?.signal).then(item=>{
      if (!active) {release(item);return;}
      obtained=item;setState({path,image:item});
    },error=>{if(active)setState({path,failed:error instanceof Error?error.message:'网络异常'});});
    return ()=>{active=false;controller?.abort();if(obtained)release(obtained);};
  },[path,retry,abortable]);
  return {...(state.path===path?state:{}),retry:()=>{setState({});setRetry(n=>n+1);}};
}

export function Cover({path, name='',className=''}:{path?:string;name?:string;className?:string}) {
  const {image,failed}=useImage(path);
  return image?<img className={`cover ${className}`} alt={name} src={image.url} decoding="async"/>:<span className={`cover placeholder ${failed||!path?'':'skeleton'} ${className}`} aria-hidden="true"><BookImage size={24}/></span>;
}
