import {useCallback,useEffect,useState} from 'react';
import {BookImage} from 'lucide-react';
import {authorized,session} from './api';

type ImageEntry={url:string;status:string;size:number;references:number;key:string};
const cache=new Map<string,ImageEntry>();
type ImageJob={result:Promise<ImageEntry>;controller:AbortController;users:number;keepAlive:boolean};
const pending=new Map<string,ImageJob>();
const maxImages=256;
const maxBytes=200*1024*1024;
let total=0;

function imageKey(path:string) {return `${session?.username || ''}:${path}`;}

export function peekImage(path:string|undefined):ImageEntry|undefined {
  return path?cache.get(imageKey(path)):undefined;
}

export function decodeUrl(url:string):Promise<void> {
  const image=new Image();
  image.src=url;
  return image.decode();
}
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
    if (cache.size<=maxImages && total<=maxBytes) break;
    if (!item.references) dispose(item);
  }
}
window.addEventListener('sessionchange',()=>{
  if (session)return;
  for(const job of pending.values())job.controller.abort();
  pending.clear();
  for(const item of cache.values())if(!item.references)dispose(item);
});
async function acquire(key:string,path:string,signal?:AbortSignal) {
  let item=cache.get(key);
  if (!item) {
    let job=pending.get(key);
    if (!job || job.controller.signal.aborted) {
      const controller=new AbortController();
      const result=(async()=>{
        const response=await fetchImage(path,controller.signal);
        if (!response.headers.get('Content-Type')?.startsWith('image/')) throw Error('无效图片');
        const blob=await response.blob();
        controller.signal.throwIfAborted();
        if(blob.size>30*1024*1024) throw Error('图片超过大小限制');
        const url=URL.createObjectURL(blob);
        const status=response.headers.get('X-Suwayomi-Upscaled')||'';
        try {
          if(status==='1')await decodeUrl(url);
          controller.signal.throwIfAborted();
        } catch(error) {
          URL.revokeObjectURL(url);
          throw error;
        }
        const image={key,url,status,size:blob.size,references:0};
        if(status!=='skipped'){cache.set(key,image);total+=image.size;}
        return image;
      })().finally(()=>{
        if(pending.get(key)?.controller===controller)pending.delete(key);
      });
      job={result,controller,users:0,keepAlive:false};
      pending.set(key,job);
    }
    const shared=job;
    shared.users++;
    if(!signal)shared.keepAlive=true;
    function cancel() {
      shared.users--;
      // A page can subscribe to its in-flight prefetch in the same effect flush.
      queueMicrotask(()=>{
        if(shared.users===0&&!shared.keepAlive)shared.controller.abort();
      });
    }
    signal?.addEventListener('abort',cancel,{once:true});
    try {item=await shared.result;}
    finally {
      signal?.removeEventListener('abort',cancel);
      if(!signal?.aborted)shared.users--;
    }
  }
  item.references++;
  if(item.status!=='skipped'){cache.delete(key);cache.set(key,item);prune();}
  return item;
}

export function prefetchImage(path:string,abortable=false) {
  const controller=abortable?new AbortController():undefined;
  const done=acquire(imageKey(path),path,controller?.signal).then(release,()=>{});
  return Object.assign(()=>controller?.abort(),{done});
}
function release(item:ImageEntry) {
  item.references--;
  if(item.status==='skipped'){
    if(!item.references)URL.revokeObjectURL(item.url);
  } else if(!session&&!item.references)dispose(item);
  else prune();
}

export function useImage(path:string|undefined,abortable=false) {
  const key=path?imageKey(path):undefined;
  const [state,setState]=useState<{key?:string;image?:ImageEntry;failed?:string}>(()=>({key,image:peekImage(path)}));
  const [retry, setRetry]=useState(0);
  const retryImage=useCallback(()=>{setState({});setRetry(n=>n+1);},[]);
  useEffect(()=>{
    if(!path||!key){setState({});return;}
    const controller=abortable?new AbortController():undefined;
    let active=true, obtained:ImageEntry|undefined;
    acquire(key,path,controller?.signal).then(item=>{
      if (!active) {release(item);return;}
      obtained=item;setState({key,image:item});
    },error=>{if(active)setState({key,failed:error instanceof Error?error.message:'网络异常'});});
    return ()=>{active=false;controller?.abort();if(obtained)release(obtained);};
  },[key,path,retry,abortable]);
  return {...(key&&state.key===key?state:{image:peekImage(path)}),retry:retryImage};
}

export function Cover({path, name='',className=''}:{path?:string;name?:string;className?:string}) {
  const {image,failed}=useImage(path);
  return image?<img className={`cover ${className}`} alt={name} src={image.url} decoding="async"/>:<span className={`cover placeholder ${failed||!path?'':'skeleton'} ${className}`} aria-hidden="true"><BookImage size={24}/></span>;
}
