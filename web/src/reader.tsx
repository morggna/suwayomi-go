import {memo,useCallback,useEffect,useRef,useState,type CSSProperties} from 'react';
import {Link,useParams} from 'react-router-dom';
import {ArrowLeft,ChevronLeft,ChevronRight,Maximize,Sparkles} from 'lucide-react';
import {gql,progress,type Chapter} from './api';
import {peekImage,prefetchImage,useImage} from './images';
import {detailQuery,readingModes,type DetailData} from './pages';
import {ErrorBox,useAction} from './main';

const fitModes = [['auto','适应设备'], ['width','适应宽度'], ['height','适应高度'], ['original','原始尺寸']];

function initialFit() {
  const saved = localStorage.getItem('readerFit');
  return fitModes.some(([value]) => value === saved) ? saved! : 'auto';
}

export function Reader(){const {id,chapterId}=useParams();return <ChapterReader key={chapterId} mangaId={Number(id)} chapterId={Number(chapterId)}/>;}
const Page=memo(function Page({path,index,active,preview,enhance,upscale,retried,loaded}:{path:string;index:number;active:boolean;preview:boolean;enhance:boolean;upscale:boolean;retried:Set<string>;loaded:(i:number,status:string)=>void}){
  const [size,setSize]=useState<{width:number;height:number}>();
  const cachedEnhanced=upscale?peekImage(path):undefined;
  const enhanced=useImage(active&&upscale&&(enhance||cachedEnhanced?.status==='1')?path:undefined,true);
  // The image cache only publishes a successful upscale after it has decoded.
  const readyEnhanced=enhanced.image?.status==='1'?enhanced.image:undefined;
  const original=useImage(active&&(preview||!!size)&&!readyEnhanced&&cachedEnhanced?.status!=='1'?`${path}/raw`:undefined);
  const displayed=readyEnhanced??original.image;
  const failed=enhanced.failed||(!displayed&&original.failed);
  const {retry, image: enhancedImage}=enhanced;
  useEffect(()=>{
    if(!active||!upscale||!enhance||enhancedImage?.status!=='skipped'||retried.has(path))return;
    let current=true;
    let request:ReturnType<typeof prefetchImage>|undefined;
    const timer=setTimeout(()=>{
      retried.add(path);
      request=prefetchImage(path,true);
      void request.done.then(()=>{
        // Adopt only a decoded 2× hit, preserving the raw image on any fallback.
        if(current&&peekImage(path)?.status==='1')retry();
      });
    },4000);
    return ()=>{current=false;clearTimeout(timer);request?.();};
  },[active,upscale,enhance,enhancedImage,path,retried,retry]);
  useEffect(()=>{
    if(original.image&&(enhanced.failed||enhanced.image?.status==='skipped'))loaded(index,'skipped');
  },[enhanced.failed,enhanced.image,original.image,index,loaded]);
  const dimensions=size?{'--page-ratio':size.width/size.height,'--page-width':`${size.width}px`} as CSSProperties:undefined;
  return <div className="reader-page" data-page={index}>
    <div className={`page-frame${size?' measured':''}`} style={dimensions}>
      {displayed&&<img src={displayed.url} alt={`第 ${index+1} 页`} decoding="async" onLoad={event=>{
        const {naturalWidth,naturalHeight}=event.currentTarget;
        if(naturalWidth&&naturalHeight)setSize(previous=>previous??{width:naturalWidth,height:naturalHeight});
        loaded(index,enhanced.failed||enhanced.image?.status==='skipped'?'skipped':displayed.status);
      }}/>}
      {!displayed&&!failed&&<div className="page-skeleton skeleton"/>}
    </div>
    {failed&&<button className="page-retry" onClick={e=>{e.stopPropagation();if(enhanced.failed)enhanced.retry();else original.retry();}}>重试第 {index+1} 页 · {failed}</button>}
  </div>;
});
function ChapterReader({mangaId,chapterId}:{mangaId:number;chapterId:number}){
  const act=useAction();
  const [mode,setMode]=useState(localStorage.getItem('readingMode')||'webtoon'),[fit,setFit]=useState(initialFit),[upscale,setUpscale]=useState(localStorage.getItem('readerUpscale')!=='0'),[hud,setHUD]=useState(true);
  const [pages,setPages]=useState<string[]>([]),[chapter,setChapter]=useState<Chapter>(),[detail,setDetail]=useState<DetailData>(),[error,setError]=useState(''),[index,setIndex]=useState(0),[loaded,setLoaded]=useState<Record<number,string>>({});
  const root=useRef<HTMLDivElement>(null),jump=useRef(0),restore=useRef(false),seen=useRef(false);
  const displayedPage=useRef<number|undefined>(undefined);
  const onPageDisplay=useRef<((page:number)=>void)|undefined>(undefined);
  const anchorRef=useRef(index);
  const wakePrefetch=useRef<((previous:number)=>void)|undefined>(undefined);
  const retried=useRef(new Set<string>());
  useEffect(()=>{
    let current=true;
    void gql<{fetchChapterPages:{chapter:Chapter;pages:string[]}}>('mutation($input:FetchChapterPagesInput!){fetchChapterPages(input:$input){chapter{id name lastPageRead isRead} pages}}',{input:{chapterId}}).then(({fetchChapterPages:r})=>{
      if(!current)return;
      const first=Math.max(0,Math.min(r.chapter.lastPageRead||0,r.pages.length-1));jump.current=first;restore.current=true;
      setIndex(first);setChapter(r.chapter);setPages(r.pages);
    },e=>{if(current)setError(e.message);});
    void gql<DetailData>(detailQuery,{id:mangaId}).then(d=>{if(current)setDetail(d);},()=>{});
    return()=>{current=false;};
  },[chapterId,mangaId]);
  useEffect(()=>{
    if(mode!=='webtoon'||!pages.length||!root.current)return;
    if(restore.current){root.current.querySelector(`[data-page="${jump.current}"]`)?.scrollIntoView({block:'start'});restore.current=false;}
    const visible=new Set<Element>();
    let frame=0;
    function trackVisible() {
      if(frame)return;
      frame=requestAnimationFrame(()=>{
        frame=0;
        let current:Element|undefined, height=0;
        for(const page of visible){
          const rect=page.getBoundingClientRect();
          const overlap=Math.min(rect.bottom,window.innerHeight)-Math.max(0,rect.top);
          if(overlap>height){current=page;height=overlap;}
        }
        if(current)setIndex(Number((current as HTMLElement).dataset.page));
      });
    }
    const observer=new IntersectionObserver(entries=>{
      for(const entry of entries){if(entry.isIntersecting)visible.add(entry.target);else visible.delete(entry.target);}
      trackVisible();
    },{root:null});
    for(const child of root.current.querySelectorAll('[data-page]'))observer.observe(child);
    window.addEventListener('scroll',trackVisible,{passive:true});
    return()=>{observer.disconnect();window.removeEventListener('scroll',trackVisible);cancelAnimationFrame(frame);};
  },[mode,pages]);
  useEffect(()=>{
    const previous=anchorRef.current;
    anchorRef.current=index;
    wakePrefetch.current?.(previous);
  },[index]);
  useEffect(()=>{
    if(!pages.length)return;
    const attempted=new Set<string>();
    const running=new Map<string,{page:number;raw:boolean;abort:()=>void}>();
    let started=false;
    let cancelled=false;

    function warm(page:number,raw:boolean) {
      const path=raw?`${pages[page]}/raw`:pages[page];
      if(attempted.has(path)||running.has(path)||peekImage(path))return false;
      attempted.add(path);
      const request=prefetchImage(path,true);
      running.set(path,{page,raw,abort:request});
      void request.done.then(()=>{running.delete(path);fill();});
      return true;
    }
    function fill() {
      if(cancelled||!started)return;
      const anchor=anchorRef.current;
      let rawSlots=2-[...running.values()].filter(request=>request.raw).length;
      const end=upscale?Math.min(anchor+4,pages.length):pages.length;
      for(let page=anchor+1;page<end&&rawSlots>0;page++){
        if((!upscale||peekImage(pages[page])?.status!=='1')&&warm(page,true))rawSlots--;
      }
      if(!upscale){
        for(let page=anchor-1;page>=0&&rawSlots>0;page--)if(warm(page,true))rawSlots--;
        return;
      }
      if(running.size)return;
      for(let page=anchor+1;page<pages.length;page++)if(warm(page,false))return;
      for(let page=anchor-1;page>=0;page--)if(warm(page,false))return;
    }
    function start() {
      if(started||cancelled)return;
      started=true;
      clearTimeout(timer);
      fill();
    }
    const timer=setTimeout(start,300);
    onPageDisplay.current=page=>{if(page===anchorRef.current)start();};
    wakePrefetch.current=previous=>{
      const anchor=anchorRef.current;
      if(Math.abs(anchor-previous)>3){
        for(const [path,request] of running){
          if(request.page>=anchor-1&&request.page<=anchor+3)continue;
          attempted.delete(path);
          request.abort();
        }
      }
      if(displayedPage.current===anchor)start();
      fill();
    };
    if(displayedPage.current===anchorRef.current)start();
    return ()=>{
      cancelled=true;
      clearTimeout(timer);
      onPageDisplay.current=undefined;
      wakePrefetch.current=undefined;
      for(const request of running.values())request.abort();
    };
  },[chapterId,pages,upscale]);
  const currentStatus=loaded[index];
  useEffect(()=>{
    if(!pages.length||currentStatus===undefined)return;
    const timer=setTimeout(()=>{seen.current=seen.current||index===pages.length-1;void progress(chapterId,{lastPageRead:index,...(seen.current?{isRead:true}:{})}).catch(()=>{});},450);
    return()=>clearTimeout(timer);
  },[chapterId,index,pages.length,currentStatus]);
  function go(i:number){const next=Math.max(0,Math.min(i,pages.length-1));setIndex(next);if(mode==='webtoon')root.current?.querySelector(`[data-page="${next}"]`)?.scrollIntoView({block:'start'});}
  function switchMode(value:string){jump.current=index;restore.current=true;localStorage.setItem('readingMode',value);setMode(value);}
  function toggleUpscale(){displayedPage.current=undefined;setLoaded({});localStorage.setItem('readerUpscale',upscale?'0':'1');setUpscale(x=>!x);}
  function fullscreen(){void act(async()=>{if(document.fullscreenElement)await document.exitFullscreen();else await document.documentElement.requestFullscreen();});}
  useEffect(()=>{
    const handle=(e:KeyboardEvent)=>{
      if(e.defaultPrevented||e.ctrlKey||e.metaKey||e.altKey||e.shiftKey)return;
      if(e.target instanceof HTMLElement&&(e.target.isContentEditable||e.target.closest('input,textarea,select,button')))return;
      if(e.key!=='ArrowLeft'&&e.key!=='ArrowRight'&&(e.key!==' '||mode==='webtoon'))return;
      e.preventDefault();const delta=e.key===' '?1:(e.key==='ArrowRight'?1:-1)*(mode==='rtl'?-1:1);go(index+delta);
    };
    window.addEventListener('keydown',handle);return()=>window.removeEventListener('keydown',handle);
  },[mode,index,pages.length]);
  const list=detail?.chapters.nodes||[],ordinal=list.findIndex(c=>c.id===chapterId),prev=ordinal>=0?list[ordinal+1]:undefined,next=ordinal>0?list[ordinal-1]:undefined;
  const track=useCallback((i:number,status:string)=>{
    displayedPage.current=i;
    onPageDisplay.current?.(i);
    setLoaded(old=>old[i]===status?old:{...old,[i]:status});
  },[]);
  return <div className="reader"><ErrorBox error={error}/>{error&&<Link className="button" to={`/manga/${mangaId}`}>返回漫画详情</Link>}{!error&&!pages.length&&<div className="reader-loading">正在准备章节…</div>}
    <div ref={root} className={`reader-scroll ${mode==='webtoon'?'scroll':'paged'} fit-${fit}`} onClick={e=>{
      if(e.target instanceof HTMLButtonElement)return;
      const fraction=e.clientX/window.innerWidth;if(fraction>1/3&&fraction<2/3)setHUD(x=>!x);else if(mode!=='webtoon')go(index+(fraction>2/3?1:-1)*(mode==='rtl'?-1:1));
    }}>{mode==='webtoon'?pages.map((p,i)=><Page key={p} path={p} index={i} upscale={upscale}
      active={i>=index-8&&i<=index+4} preview={i>=index-1&&i<=index+3}
      enhance={i===index} retried={retried.current} loaded={track}/>):pages[index]&&<Page key={pages[index]} path={pages[index]} index={index} active preview enhance upscale={upscale} retried={retried.current} loaded={track}/>}</div>
    {hud&&<><header className="reader-top"><Link className="button" to={`/manga/${mangaId}`} aria-label="返回详情"><ArrowLeft size={20}/></Link><div className="reader-title"><strong>{detail?.manga.title}</strong><small>{chapter?.name}</small></div><button className={upscale?'reader-on':''} onClick={toggleUpscale}><Sparkles size={16}/> {upscale?'超分 2×':'原图'}</button>{currentStatus&&<span className="pill">{currentStatus==='1'?'超分 2×':currentStatus==='0'?'原图':'跳过'}</span>}<select aria-label="阅读模式" value={mode} onChange={e=>switchMode(e.target.value)}>{readingModes.map(([v,n])=><option key={v} value={v}>{n}</option>)}</select><select aria-label="阅读尺寸" value={fit} onChange={e=>{setFit(e.target.value);localStorage.setItem('readerFit',e.target.value);}}>{fitModes.map(([value,label])=><option key={value} value={value}>{label}</option>)}</select><button aria-label="全屏" onClick={fullscreen}><Maximize size={17}/></button></header>
      <footer className="reader-bottom">
        {prev?<Link rel="prev" className="button" to={`/manga/${mangaId}/chapter/${prev.id}`}><ChevronLeft size={17}/> 上一话</Link>:<button disabled>上一话</button>}
        <label><span>{pages.length?index+1:0} / {pages.length}</span><input aria-label="阅读进度" type="range" min={0} max={Math.max(0,pages.length-1)} value={index} onChange={e=>go(e.target.valueAsNumber)}/></label>
        {next?<Link rel="next" className="button" to={`/manga/${mangaId}/chapter/${next.id}`}>下一话 <ChevronRight size={17}/></Link>:<button disabled>下一话</button>}
      </footer></>}
  </div>;
}
