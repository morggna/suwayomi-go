import {useContext,useEffect,useLayoutEffect,useRef,useState,type FormEvent} from 'react';
import {Link,useNavigate,useParams} from 'react-router-dom';
import {ArrowLeft,BookOpen,Check,Download,Plus,RefreshCw,Settings2,Trash2} from 'lucide-react';
import {AppData,Empty,ErrorBox,Grid,Loading,useAction} from './main';
import {Cover} from './images';
import {useListView} from './viewCache';
import {browseSource,categoriesQuery,chapterFields,date,downloadChapter,gql,mangaFields,progress,relative,session,setSession,web,type Category,type Chapter,type Connection,type Manga,type Source} from './api';
export {Reader} from './reader';

export function Feed({history=false}:{history?:boolean}) {
  const {initial,useSnapshot}=useListView<{rows:Chapter[];cursor?:string;more:boolean}>(history?'history':'updates');
  const [rows,setRows]=useState(initial?.rows??[]),[cursor,setCursor]=useState(initial?.cursor),[more,setMore]=useState(initial?.more??true),[busy,setBusy]=useState(false),[error,setError]=useState('');
  useSnapshot({rows,cursor,more});
  const act=useAction();
  async function load(after?:string) {
    setBusy(true);setError('');
    try {
      const filter=history?'lastReadAt:{isNull:false,notEqualToAll:["0"]}':'inLibrary:{equalTo:true}';
      const list=(await gql<{chapters:Connection<Chapter>}>(`query($cursor:Cursor){chapters(first:50,after:$cursor,filter:{${filter}},order:[{by:${history?'LAST_READ_AT':'FETCHED_AT'},byType:DESC},{by:ID,byType:DESC}]){pageInfo{endCursor hasNextPage} nodes{${chapterFields} manga{${mangaFields}}}}}`,after?{cursor:after}:{})).chapters;
      setRows(old=>after?[...old,...list.nodes.filter(c=>!old.some(v=>v.id===c.id))]:list.nodes);setCursor(list.pageInfo.endCursor);setMore(list.pageInfo.hasNextPage);
    } catch(e){setError((e as Error).message);}finally{setBusy(false);}
  }
  useEffect(()=>{if(!initial?.rows.length)void load();},[history]);
  const groups = new Map<string,Chapter[]>();
  const today=new Date().toDateString();const yesterday=new Date();yesterday.setDate(yesterday.getDate()-1);
  for(const ch of rows){const day=date(ch.lastReadAt)?.toDateString();const group=!history?'最近更新':day===today?'今天':day===yesterday.toDateString()?'昨天':'更早';groups.set(group,[...(groups.get(group)||[]),ch]);}
  return <><ErrorBox error={error}/>{!rows.length&&busy?<Loading/>:!rows.length&&!error?<Empty>{history?'还没有阅读记录':'暂无更新'}</Empty>:null}{[...groups].map(([group,items])=><section key={group} className="feed"><h2>{group}</h2>{items.map(c=><div className={'row '+(!history&&c.isRead?'read':'')} key={c.id}><Link className="row-link" to={`/manga/${c.manga.id}/chapter/${c.id}`}><Cover path={c.manga.thumbnailUrl}/><span><strong>{c.manga.title}</strong><small>{c.name} · {history?`第 ${c.lastPageRead+1} 页`:relative(c.fetchedAt)}</small></span></Link>{history?<Link className="button" to={`/manga/${c.manga.id}/chapter/${c.id}`}>继续阅读</Link>:<button title="下载" disabled={c.isDownloaded} onClick={()=>void act(()=>downloadChapter(c.id),'已加入下载队列')}>{c.isDownloaded?<Check size={18}/>:<Download size={18}/>}</button>}</div>)}</section>)}{more&&<button className="load-more" disabled={busy} onClick={()=>void load(cursor)}>{busy?'加载中…':'加载更多'}</button>}</>;
}

export function Browse(){const {sourceId}=useParams();return sourceId?<SourceBrowse key={sourceId} id={sourceId}/>:<SourceIndex/>;}
function SourceTile({source}:{source:Source}) {
  function remember(){let old:string[]=[];try{old=JSON.parse(localStorage.getItem('recentSources')||'[]');}catch{}localStorage.setItem('recentSources',JSON.stringify([source.id,...old.filter(x=>x!==source.id)].slice(0,6)));}
  return <Link className="source-card" to={'/browse/'+source.id} onClick={remember}><Cover path={source.iconUrl}/><span><strong>{source.displayName}</strong><small>{source.lang.toUpperCase()}</small></span></Link>;
}
function SourceIndex(){
  type Results=Record<string,{mangas?:Manga[];error?:string}>;
  const {sources}=useContext(AppData);
  const {initial,useSnapshot}=useListView<{query:string;results:Results}>('browse');
  const [query,setQuery]=useState(initial?.query??''),[results,setResults]=useState<Results>(initial?.results??{});
  const restoredResults=useRef(initial?.results);
  useSnapshot({query,results},sources.length>0);
  const active=sources.filter(s=>s.id!=='0');
  let recent:string[]=[];try{recent=JSON.parse(localStorage.getItem('recentSources')||'[]');}catch{}
  useEffect(()=>{
    let current=true;const value=query.trim();if(!value)return;
    const missing=active.filter(s=>!restoredResults.current?.[s.id]);
    const timer=setTimeout(()=>{for(const s of missing){void browseSource(s.id,1,'SEARCH',value).then(data=>{if(current)setResults(old=>({...old,[s.id]:data}));},()=>{if(current)setResults(old=>({...old,[s.id]:{error:'该图源暂不可用'}}));});}},300);
    return()=>{current=false;clearTimeout(timer);};
  },[query,sources]);
  return <>
    <div className="toolbar"><input className="search" placeholder={`搜索全部 ${active.length||10} 个图源`} value={query} onChange={e=>{
      restoredResults.current=undefined;
      setResults({});
      setQuery(e.target.value);
    }} aria-label="全局图源搜索"/></div>
    {query.trim()?active.map(s=><section key={s.id} className="source-results"><h2><Link to={'/browse/'+s.id}>{s.displayName}</Link></h2>{!results[s.id]?<p className="muted">搜索中…</p>:results[s.id].mangas?.length?<Grid mangas={results[s.id].mangas!} size="small"/>:<p className="muted">{results[s.id].error||'没有结果'}</p>}</section>):<>{recent.some(id=>sources.some(s=>s.id===id))&&<section><h2>最近使用</h2><div className="sources">{recent.map(id=>sources.find(s=>s.id===id)).filter((s):s is Source=>!!s).map(s=><SourceTile key={s.id} source={s}/>)}</div></section>}<h2>全部图源</h2>{sources.length?<div className="sources">{sources.map(s=><SourceTile key={s.id} source={s}/>)}</div>:<Loading/>}</>}
  </>;
}
function SourceBrowse({id}:{id:string}) {
  const {sources,shelf}=useContext(AppData);const src=sources.find(s=>s.id===id);
  const {initial,useSnapshot}=useListView<{type:string;query:string;search:string;rows:Manga[];page:number;more:boolean}>(`source:${id}`);
  const restored=useRef(!!initial?.rows.length);
  const [type,setType]=useState(initial?.type??'POPULAR'),[query,setQuery]=useState(initial?.query??''),[search,setSearch]=useState(initial?.search??''),[rows,setRows]=useState(initial?.rows??[]),[page,setPage]=useState(initial?.page??1),[more,setMore]=useState(initial?.more??false),[busy,setBusy]=useState(!restored.current),[error,setError]=useState('');
  const shelfIds=shelf&&new Set(shelf.mangas.nodes.map(m=>m.id));
  const visibleRows=shelfIds?rows.map(m=>({...m,inLibrary:shelfIds.has(m.id)})):rows;
  const loadedPage=useRef(initial?.page??1);
  useSnapshot({type,query,search,rows,page:loadedPage.current,more});
  const sentinel=useRef<HTMLDivElement>(null);
  useEffect(()=>{
    if(restored.current){restored.current=false;return;}
    let current=true;
    setBusy(true);setError('');
    if(page===1){loadedPage.current=1;setRows([]);}
    void browseSource(id,page,search?'SEARCH':type,search).then(v=>{
      if(!current)return;
      loadedPage.current=page;
      setRows(old=>page===1?v.mangas:[...old,...v.mangas.filter(m=>!old.some(x=>x.id===m.id))]);
      setMore(v.hasNextPage);
    },e=>{if(current){setError(e.message);setMore(false);}}).finally(()=>{if(current)setBusy(false);});
    return()=>{current=false;};
  },[id,type,page,search]);
  useEffect(()=>{if(busy||!more||!sentinel.current)return;const io=new IntersectionObserver(v=>{if(v.some(x=>x.isIntersecting)){io.disconnect();setPage(n=>n+1);}},{rootMargin:'240px'});io.observe(sentinel.current);return()=>io.disconnect();},[busy,more,page]);
  function submit(e:FormEvent){e.preventDefault();setPage(1);setSearch(query.trim());}
  return <><div className="toolbar"><Link className="button" to="/browse"><ArrowLeft size={17}/> 全部图源</Link><h2>{src?.displayName||'图源'}</h2><form onSubmit={submit} className="search-form"><input placeholder="搜索当前图源" value={query} onChange={e=>setQuery(e.target.value)}/><button>搜索</button></form></div><div className="tabs">{[['POPULAR','热门'],...(src?.supportsLatest?[['LATEST','最新']]:[])].map(([v,label])=><button key={v} className={v===type&&!search?'selected':''} onClick={()=>{setPage(1);setType(v);setSearch('');setQuery('');}}>{label}</button>)}</div><ErrorBox error={error}/>{rows.length?<Grid mangas={visibleRows}/>:busy?<Loading/>:!error?<Empty>没有结果</Empty>:null}{busy&&rows.length>0&&<p className="muted">加载中…</p>}<div ref={sentinel}/></>;
}

export type DetailData={manga:Manga;chapters:{nodes:Chapter[]}};
export const detailQuery=`query($id:Int!){manga(id:$id){${mangaFields} initialized sourceId author artist status genre description source{displayName} categories{nodes{id name}} firstUnreadChapter{id} lastReadChapter{id lastPageRead}} chapters(condition:{mangaId:$id},order:[{by:SOURCE_ORDER,byType:DESC}]){nodes{${chapterFields}}}}`;
export function Detail(){
  const {id}=useParams();
  useLayoutEffect(()=>{
    window.scrollTo({top:0,behavior:'instant'});
  },[id]);
  return <MangaDetail key={id} mangaId={Number(id)}/>;
}

function MangaDetail({mangaId}:{mangaId:number}) {
  const navigate=useNavigate();
  const [data,setData]=useState<DetailData>(),[error,setError]=useState(''),[ascending,setAscending]=useState(false),[filter,setFilter]=useState('all'),[expanded,setExpanded]=useState(false);
  const [modalMode,setModalMode]=useState<'add'|'edit'>(),[chosen,setChosen]=useState(new Set<number>()),[saving,setSaving]=useState(false);
  const [syncing,setSyncing]=useState(false),[chapterError,setChapterError]=useState('');
  const lifetime=useRef<AbortController>(null), refreshInProgress=useRef(false);
  const {shelf,reload,toast}=useContext(AppData),act=useAction();

  async function load(signal=lifetime.current?.signal) {
    const detail=await gql<DetailData>(detailQuery,{id:mangaId},signal);
    if(!signal?.aborted)setData(detail);
    return detail;
  }

  async function refreshChapters(fetchManga:boolean,signal:AbortSignal,manual=false) {
    if(signal.aborted||refreshInProgress.current)return;
    refreshInProgress.current=true;
    setSyncing(true);
    setChapterError('');
    try {
      await gql('mutation($input:FetchMangaAndChaptersInput!){fetchMangaAndChapters(input:$input){__typename}}',{
        input:{id:mangaId,fetchManga,fetchChapters:true},
      },signal);
      if(signal.aborted)return;
      await load(signal);
      if(manual&&!signal.aborted)toast('章节已刷新');
    } catch(e) {
      if(!signal.aborted)setChapterError(e instanceof Error?e.message:'无法获取章节列表');
    } finally {
      if(!signal.aborted){
        refreshInProgress.current=false;
        setSyncing(false);
      }
    }
  }

  useEffect(()=>{
    const controller=new AbortController();
    lifetime.current=controller;
    const {signal}=controller;
    void load(signal).then(detail=>{
      if(!signal.aborted&&detail.manga&&(!detail.manga.initialized||detail.chapters.nodes.length===0)){
        void refreshChapters(!detail.manga.initialized,signal);
      }
    },e=>{
      if(!signal.aborted)setError(e instanceof Error?e.message:'无法加载漫画');
    });
    return ()=>controller.abort();
  },[mangaId]);
  if(error)return <ErrorBox error={error}/>;
  if(!data)return <Loading/>;
  if(!data.manga)return <Empty>找不到漫画</Empty>;
  const m=data.manga, chapters=data.chapters.nodes;
  const ordered=(ascending?[...chapters].reverse():chapters).filter(c=>filter==='all'||(filter==='unread'?!c.isRead:c.isDownloaded));
  const resume=m.lastReadChapter||m.firstUnreadChapter||chapters.at(-1);
  const customCategories=shelf?.categories.nodes.filter(c=>!c.isDefaultCategory)??[];
  const previous=new Set(customCategories.filter(c=>m.categories?.nodes.some(member=>member.id===c.id)).map(c=>c.id));
  const modalTitle=modalMode==='add'?'加入书架 · 选择分类':'分类管理';

  function updateLibrary(inLibrary:boolean) {
    return gql('mutation($input:UpdateMangaInput!){updateManga(input:$input){manga{id}}}',{
      input:{id:mangaId,patch:{inLibrary}},
    });
  }

  function toggleLibrary() {
    if(!m.inLibrary&&customCategories.length>0){
      setChosen(new Set());
      setModalMode('add');
      return;
    }
    void act(async()=>{
      await updateLibrary(!m.inLibrary);
      await Promise.all([load(),reload()]);
    },m.inLibrary?'已移出书架':'已加入书架');
  }

  async function saveCategories() {
    if(!modalMode||saving)return;
    const adding=modalMode==='add';
    const addToCategories=[...chosen].filter(id=>adding||!previous.has(id));
    const removeFromCategories=adding?[]:[...previous].filter(id=>!chosen.has(id));
    setSaving(true);
    try {
      await act(async()=>{
        if(adding)await updateLibrary(true);
        if(addToCategories.length||removeFromCategories.length){
          await gql('mutation($input:UpdateMangaCategoriesInput!){updateMangaCategories(input:$input){manga{id}}}',{
            input:{id:mangaId,patch:{addToCategories,removeFromCategories}},
          });
        }
        setModalMode(undefined);
        await Promise.all([load(),reload()]);
      },adding?'已加入书架':'分类已保存');
    } finally {
      setSaving(false);
    }
  }

  function closeModal() {
    if(!saving)setModalMode(undefined);
  }
  return <>
    {window.history.state?.idx>0
      ? <button className="back" onClick={()=>navigate(-1)}>← 返回</button>
      : <Link className="back" to="/library">← 返回书架</Link>}
    <section className="hero"><Cover path={m.thumbnailUrl} className="backdrop"/><Cover path={m.thumbnailUrl} name={m.title} className="hero-cover"/><div className="hero-text"><div className="tags">{m.source&&<span>{m.source.displayName}</span>}{m.status&&<span>{({COMPLETED:'已完结',ONGOING:'连载中',UNKNOWN:'状态未知'} as Record<string,string>)[m.status]||m.status}</span>}</div><h2>{m.title}</h2><p className="muted">{[m.author&&`作者 ${m.author}`,m.artist&&`画师 ${m.artist}`].filter(Boolean).join(' · ')}</p><div className="tags">{m.genre?.map((v,i)=><span key={i}>{v}</span>)}</div>{m.description&&<><p className={'synopsis '+(expanded?'expanded':'')}>{m.description}</p><button className="text-button" onClick={()=>setExpanded(!expanded)}>{expanded?'收起简介':'展开简介'}</button></>}</div></section>
    <div className="toolbar actions">
      {resume&&<Link className="button primary" to={`/manga/${m.id}/chapter/${resume.id}`}><BookOpen size={17}/> {m.lastReadChapter?'继续阅读':'开始阅读'}</Link>}
      <button onClick={toggleLibrary}>{m.inLibrary?<Check size={16}/>:<Plus size={16}/>} {m.inLibrary?'已在书架':'加入书架'}</button>
      {m.inLibrary&&<button onClick={()=>{setChosen(previous);setModalMode('edit');}}><Settings2 size={17}/> 分类管理</button>}
      <button disabled={syncing} onClick={()=>{if(lifetime.current)void refreshChapters(true,lifetime.current.signal,true);}}><RefreshCw size={16}/> {syncing?'刷新中…':'刷新章节'}</button>
    </div>
    <div className="toolbar chapter-bar"><h2>章节 <small>{chapters.length}</small></h2><div className="tabs">{[['all','全部'],['unread','未读'],['downloaded','已下载']].map(([key,label])=><button key={key} className={filter===key?'selected':''} onClick={()=>setFilter(key)}>{label}</button>)}</div><button onClick={()=>setAscending(v=>!v)}>{ascending?'正序':'倒序'}</button></div>
    <div className="chapter-list" aria-busy={syncing}>
      {syncing&&<p className="muted" role="status">正在获取章节列表…</p>}
      <ErrorBox error={chapterError}/>
      {!syncing&&!chapterError&&ordered.length===0&&<Empty>{chapters.length?'当前筛选下无章节':'暂无章节'}</Empty>}
      {ordered.map(c=><div className={'row '+(c.isRead?'read':'')} key={c.id}><Link className="row-link" to={`/manga/${m.id}/chapter/${c.id}`}><span><strong>{c.name}</strong><small>{[c.scanlator,date(c.uploadDate)?.toLocaleDateString('zh-CN')].filter(Boolean).join(' · ')}</small></span></Link><button onClick={()=>void act(async()=>{await progress(c.id,{isRead:!c.isRead});await Promise.all([load(),reload()]);})}>{c.isRead?'标为未读':'标为已读'}</button><button aria-label="下载章节" disabled={c.isDownloaded} onClick={()=>void act(()=>downloadChapter(c.id),'已加入下载队列')}>{c.isDownloaded?<Check size={17}/>:<Download size={17}/>}</button></div>)}
    </div>
    {modalMode&&<div className="modal-backdrop" onClick={closeModal}>
      <section className="modal panel" role="dialog" aria-modal="true" aria-label={modalTitle} onClick={e=>e.stopPropagation()}>
        <h2>{modalTitle}</h2>
        <label className="check"><input type="checkbox" checked={chosen.size===0} disabled={saving} onChange={()=>setChosen(new Set())}/>Default</label>
        {customCategories.map(c=><label className="check" key={c.id}>
          <input type="checkbox" checked={chosen.has(c.id)} disabled={saving} onChange={e=>{
            const next=new Set(chosen);
            if(e.target.checked)next.add(c.id);
            else next.delete(c.id);
            setChosen(next);
          }}/>{c.name}
        </label>)}
        <div className="toolbar">
          <button disabled={saving} onClick={closeModal}>取消</button>
          <button className="primary" disabled={saving} onClick={()=>void saveCategories()}>{modalMode==='add'?'加入书架':'保存'}</button>
        </div>
      </section>
    </div>}
  </>;
}

type Queue={state:string;queue:{state:string;error?:string;chapter:{id:number;name:string;manga:Manga}}[]};
export function Downloads(){
  const [data,setData]=useState<Queue>(),[error,setError]=useState('');const act=useAction();
  const load=async()=>{try{setData((await gql<{downloadStatus:Queue}>(`{downloadStatus{state queue{state error chapter{id name manga{${mangaFields}}}}}}`)).downloadStatus);setError('');}catch(e){setError((e as Error).message);}};
  useEffect(()=>{void load();},[]);
  useEffect(()=>{if(data?.state!=='STARTED')return;const timer=setInterval(()=>void load(),2500);return()=>clearInterval(timer);},[data?.state]);
  const running=data?.state==='STARTED';
  return <><div className="toolbar"><span className="pill">{running?'运行中':'已暂停'}</span><button className="primary" onClick={()=>void act(async()=>{await gql(`mutation{${running?'stopDownloader':'startDownloader'}(input:{}){downloadStatus{state}}}`);await load();})}>{running?'暂停下载':'开始下载'}</button><button onClick={()=>void load()}><RefreshCw size={16}/> 刷新</button></div><ErrorBox error={error}/>{data?.queue.length?<div className="feed">{data.queue.map(x=><div className="row" key={x.chapter.id}><Link className="row-link" to={`/manga/${x.chapter.manga.id}`}><Cover path={x.chapter.manga.thumbnailUrl}/><span><strong>{x.chapter.manga.title}</strong><small>{x.chapter.name}{x.error?` · ${x.error}`:''}</small></span></Link><span className="pill">{({QUEUED:'排队中',DOWNLOADING:'下载中',ERROR:'失败'} as Record<string,string>)[x.state]||x.state}</span></div>)}</div>:<Empty>下载队列为空</Empty>}</>;
}

type Status={libraryCount:number;chapterCount:number;downloadedCount:number;memoryRSS:number;uptime:number;upscaleEnabled:boolean;upscaleMaxWidth:number;upscaleMaxPixels:number;upscaleWebPQuality:number};
type Pref={key:string;label:string;kind:string;secret:boolean;isSet:boolean;isCustom:boolean;value:string;default:string;options?:{value:string;label:string}[]};
type SourcePrefs={id:string;name:string;iconUrl:string;fields:Pref[]};
export const readingModes=[['webtoon','条漫连续'],['rtl','日漫右翻'],['ltr','左翻']];
function SourceSummary({source}:{source:SourcePrefs}) {
  const labels=source.fields.filter(field=>!field.secret&&field.value&&['username','mirror','api_origin','channel','quality','image_origin'].includes(field.key)).map(field=>{
    const option=field.options?.find(option=>option.value===field.value);
    if (field.key==='channel'||field.key==='quality') return option?.label || field.value;
    let value=option?.label || field.value;
    if (field.kind==='url'||field.kind==='select_or_custom') { try {value=new URL(field.value).host;} catch {} }
    return `${field.label} ${value}`;
  });
  const hasSecrets=source.fields.some(field=>field.secret&&field.isSet);
  return <summary><Cover path={source.iconUrl}/><span><strong>{source.name}</strong>{labels.length>0&&<small>{labels.join(' · ')}</small>}</span>{(hasSecrets||source.fields.some(field=>field.isCustom))&&<span className="pill">已配置</span>}</summary>;
}

function SourceField({field}:{field:Pref}) {
  const [value,setValue]=useState(field.value);
  const [custom,setCustom]=useState(field.kind==='select_or_custom'&&!field.options?.some(option=>option.value===field.value));
  const marker=field.secret?field.isSet?'已配置':'':field.isCustom?'自定义':field.default?'默认':'';
  return <label>{field.label}{marker&&<small>{marker}</small>}{field.options?.length ? <>
    <select aria-label={field.label} name={custom?undefined:field.key} value={custom?'__custom':value} onChange={event=>{
      if(event.target.value==='__custom'){setCustom(true);return;}
      setCustom(false);setValue(event.target.value);
    }}>{field.options.map(option=><option value={option.value} key={option.value}>{option.label}</option>)}{field.kind==='select_or_custom'&&<option value="__custom">自定义</option>}</select>
    {custom&&<input name={field.key} type="url" value={value} placeholder={field.default} onChange={event=>setValue(event.target.value)}/>}
  </>:<input name={field.key} type={field.secret?'password':field.kind==='url'?'url':'text'} defaultValue={field.secret?'':field.value} placeholder={field.secret?'留空保持现有凭证':field.default} autoComplete={field.secret?'new-password':'off'}/>}</label>;
}
export function Settings(){
  const [tab,setTab]=useState(0),[status,setStatus]=useState<Status>(),[prefs,setPrefs]=useState<SourcePrefs[]>([]),[categories,setCategories]=useState<Category[]>([]),[error,setError]=useState(''),[mode,setMode]=useState(localStorage.getItem('readingMode')||'webtoon');
  const {reload}=useContext(AppData),act=useAction();
  async function loadCategories(){setCategories((await gql<{categories:{nodes:Category[]}}>(categoriesQuery)).categories.nodes);}
  useEffect(()=>{void Promise.all([web<Status>('status').then(setStatus),web<SourcePrefs[]>('sources/prefs').then(setPrefs),loadCategories()]).catch(e=>setError(e.message));},[]);
  async function categoryOperation(kind:'Create'|'Update'|'Delete',id?:number,name?:string){await gql(`mutation($input:${kind}CategoryInput!){${kind.toLowerCase()}Category(input:$input){id}}`,{input:{id,name}});await Promise.all([loadCategories(),reload()]);}
  return <><div className="tabs">{['超分与阅读','图源设置','分类与账户'].map((x,i)=><button key={x} className={tab===i?'selected':''} onClick={()=>setTab(i)}>{x}</button>)}</div><ErrorBox error={error}/>{tab===0&&<div className="settings-grid"><section className="panel"><h2>超分与阅读</h2>{status&&<form onSubmit={e=>{e.preventDefault();void act(async()=>{await web('upscale',{upscaleEnabled:status.upscaleEnabled,upscaleMaxWidth:Number(status.upscaleMaxWidth),upscaleWebPQuality:Number(status.upscaleWebPQuality)});setStatus(await web<Status>('status'));},'设置已保存');}}><label className="switch-row"><span><strong>Arc A380 Real-CUGAN</strong><small>对符合条件的页面进行 2× 超分</small></span><input className="switch" type="checkbox" checked={status.upscaleEnabled} onChange={e=>setStatus({...status,upscaleEnabled:e.target.checked})}/></label><div className="field-grid"><label>最大宽度（像素）<input type="number" min="1" max="10000" value={status.upscaleMaxWidth} onChange={e=>setStatus({...status,upscaleMaxWidth:e.target.valueAsNumber})}/></label><label>WebP 质量<input type="number" min="1" max="100" value={status.upscaleWebPQuality} onChange={e=>setStatus({...status,upscaleWebPQuality:e.target.valueAsNumber})}/></label></div><label>默认阅读模式<select value={mode} onChange={e=>{setMode(e.target.value);localStorage.setItem('readingMode',e.target.value);}}>{readingModes.map(([v,n])=><option key={v} value={v}>{n}</option>)}</select></label><button className="primary">保存设置</button></form>}</section><section className="panel"><h2>服务状态</h2>{status&&<dl className="stats">{[['书架漫画',status.libraryCount],['章节总数',status.chapterCount],['已下载 CBZ',status.downloadedCount],['内存 RSS',(status.memoryRSS/1048576).toFixed(1)+' MiB'],['运行时间',Math.floor(status.uptime/60)+' 分钟'],['超分像素上限',status.upscaleMaxPixels.toLocaleString()]].map(([label,value])=><div key={label}><dt>{label}</dt><dd>{value}</dd></div>)}</dl>}</section></div>}{tab===1&&<div className="accordions">{prefs.map(source=><details key={source.id} className="panel"><SourceSummary source={source}/>{source.fields.length?<form onSubmit={e=>{e.preventDefault();const form=e.currentTarget,values=Object.fromEntries(new FormData(form));void act(async()=>{await web(`sources/${source.id}/prefs`,values);for(const input of form.querySelectorAll<HTMLInputElement>('input[type=password]'))input.value='';setPrefs(await web<SourcePrefs[]>('sources/prefs'));},'图源设置已保存');}}>{source.fields.map(f=><SourceField key={`${f.key}:${f.value}:${f.isSet}`} field={f}/>) }<button className="primary">保存图源设置</button></form>:<p className="muted">此图源没有可配置选项。</p>}</details>)}</div>}{tab===2&&<div className="settings-grid"><section className="panel"><h2>分类</h2>{categories.map(c=><form className="category-row" key={`${c.id}:${c.name}`} onSubmit={e=>{e.preventDefault();const value=String(new FormData(e.currentTarget).get('name'));void act(()=>categoryOperation('Update',c.id,value),'分类已更新');}}><input aria-label="分类名称" name="name" defaultValue={c.name} disabled={c.isDefaultCategory} required/>{!c.isDefaultCategory&&<><button>重命名</button><button type="button" title="删除分类" onClick={()=>void act(()=>categoryOperation('Delete',c.id),'分类已删除')}><Trash2 size={17}/></button></>}</form>)}<form className="category-row" onSubmit={e=>{e.preventDefault();const form=e.currentTarget,value=String(new FormData(form).get('name'));void act(async()=>{await categoryOperation('Create',undefined,value);form.reset();},'分类已添加');}}><input name="name" placeholder="新分类名称" required/><button><Plus size={17}/> 添加</button></form></section><section className="panel"><h2>账户</h2><p>{session?.username}</p><button onClick={()=>setSession(null)}>退出登录</button></section></div>}</>;
}
