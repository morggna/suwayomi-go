import {createRoot} from 'react-dom/client';
import {BrowserRouter, Link, NavLink, Navigate, Route, Routes, useLocation} from 'react-router-dom';
import {BookOpen, Compass, Download, History, LibraryBig, Menu, RefreshCw, Settings2, Sparkles, Timer} from 'lucide-react';
import {createContext, useContext, useEffect, useState, type FormEvent, type ReactNode} from 'react';
import {gql, login, mangaFields, session, setSession, type Category, type Manga, type Source, sourcesQuery} from './api';
import {Cover} from './images';
import {Browse, Detail, Feed, Reader, Downloads, Settings} from './pages';
import {useListView} from './viewCache';
import './style.css';

type Shelf = {mangas:{nodes:Manga[]}; categories:{nodes:Category[]}};
const libraryQuery=`{categories(order:[{by:ORDER,byType:ASC}]){nodes{id name isDefaultCategory mangas{totalCount nodes{id}}}} mangas(condition:{inLibrary:true}){nodes{${mangaFields} unreadCount downloadedCount lastReadChapter{id lastReadAt}}}}`;
export const AppData=createContext<{shelf?:Shelf;sources:Source[];reload:()=>Promise<void>;toast:(message:string)=>void}>({sources:[],reload:async()=>{},toast:()=>{}});
export function Grid({mangas, size='medium', showLibraryBadge=true}:{mangas:Manga[];size?:string;showLibraryBadge?:boolean}){return <div className={'posters '+size}>{mangas.map(m=><Link key={m.id} to={'/manga/'+m.id} className="poster"><Cover path={m.thumbnailUrl} name={m.title}/><span className="poster-badges">{!!m.unreadCount&&<b>{m.unreadCount}</b>}{!!m.downloadedCount&&<b className="download-badge" title={`已下载 ${m.downloadedCount} 话`}><Download size={13}/></b>}{showLibraryBadge&&m.inLibrary&&<b className="shelf-badge">已在书架</b>}</span><strong>{m.title}</strong></Link>)}</div>}
export function Loading(){return <div className="posters">{Array.from({length:12},(_,i)=><div className="poster skeleton" key={i}/>)}</div>}
export function Empty({children}:{children:ReactNode}){return <div className="empty"><BookOpen size={32}/><p>{children}</p></div>}
export function ErrorBox({error}:{error:string}){return error?<div className="error" role="alert">{error}</div>:null}
export function useAction(){const {toast}=useContext(AppData);return async(fn:()=>Promise<unknown>,success?:string)=>{try{await fn();if(success)toast(success);}catch(e){toast(e instanceof Error?e.message:'操作失败');}};}
const nav=[['/library','书架',LibraryBig],['/updates','更新',Timer],['/history','历史',History],['/browse','浏览',Compass],['/downloads','下载',Download],['/settings','设置',Settings2]] as const;

function Login(){
  const [busy,setBusy]=useState(false),[error,setError]=useState('');
  async function submit(e:FormEvent<HTMLFormElement>){e.preventDefault();const data=new FormData(e.currentTarget);setBusy(true);setError('');try{await login(String(data.get('username')),String(data.get('password')));}catch(e){setError((e as Error).message);}finally{setBusy(false);}}
  return <main className="login"><form onSubmit={submit}><div className="mark"><img className="brand-mark" src="/favicon.svg" alt="Suwayomi Go"/></div><h1>Suwayomi Go</h1><p className="muted">登录你的漫画书架</p><ErrorBox error={error}/><label>用户名<input name="username" autoComplete="username" required/></label><label>密码<input name="password" type="password" autoComplete="current-password" required/></label><button className="primary" disabled={busy}>{busy?'正在登录…':'登录'}</button></form></main>;
}
function Library(){
  const {shelf,reload}=useContext(AppData),act=useAction();
  const {initial,useSnapshot}=useListView<{query:string;category?:number;sort:string}>('library');
  const [query,setQuery]=useState(initial?.query??''),[category,setCategory]=useState(initial?.category),[sort,setSort]=useState(initial?.sort??'title'),[size,setSize]=useState(localStorage.getItem('grid')||'medium');
  useSnapshot({query,category,sort},!!shelf);
  const categoryData=shelf?.categories.nodes.find(c=>c.id===category) ?? shelf?.categories.nodes[0];
  const titles=(shelf?.mangas.nodes||[]).filter(m=>categoryData?.mangas?.nodes.some(x=>x.id===m.id)&&m.title.toLocaleLowerCase().includes(query.trim().toLocaleLowerCase())).sort((a,b)=>sort==='unread'?(b.unreadCount||0)-(a.unreadCount||0):sort==='recent'?Number(b.lastReadChapter?.lastReadAt||0)-Number(a.lastReadChapter?.lastReadAt||0):a.title.localeCompare(b.title,'zh-CN'));
  return <><div className="toolbar"><input className="search" placeholder="搜索书架" value={query} onChange={e=>setQuery(e.target.value)} aria-label="搜索书架"/><select aria-label="排序" value={sort} onChange={e=>setSort(e.target.value)}><option value="title">标题</option><option value="unread">未读数</option><option value="recent">最近阅读</option></select><select aria-label="网格大小" value={size} onChange={e=>{setSize(e.target.value);localStorage.setItem('grid',e.target.value);}}><option value="large">大</option><option value="medium">中</option><option value="small">小</option></select><button onClick={()=>void act(reload,'书架已刷新')}><RefreshCw size={16}/> <span>刷新当前书架</span></button></div><div className="tabs" role="tablist">{(shelf?.categories.nodes||[]).map(c=><button key={c.id} role="tab" aria-selected={categoryData?.id===c.id} className={categoryData?.id===c.id?'selected':''} onClick={()=>setCategory(c.id)}>{c.name}{c.mangas&&<small>{c.mangas.totalCount}</small>}</button>)}</div>{!shelf?<Loading/>:titles.length?<Grid mangas={titles} size={size} showLibraryBadge={false}/>:<Empty>没有符合条件的漫画</Empty>}</>;
}
function App(){
  const [account,setAccount]=useState(session?.username),[shelf,setShelf]=useState<Shelf>(),[sources,setSources]=useState<Source[]>([]),[notice,setNotice]=useState(''),[collapsed,setCollapsed]=useState(false);
  const route=useLocation();
  const notify=(message:string)=>setNotice(message);
  useEffect(()=>{const fn=()=>setAccount(session?.username);window.addEventListener('sessionchange',fn);return()=>window.removeEventListener('sessionchange',fn);},[]);
  useEffect(()=>{if(!notice)return;const id=setTimeout(()=>setNotice(''),3600);return()=>clearTimeout(id);},[notice]);
  async function reload(){const owner=session?.username;const result=await gql<Shelf>(libraryQuery);if(session?.username===owner)setShelf(result);}
  useEffect(()=>{
    setShelf(undefined);setSources([]);
    if(!account)return;
    let current=true;
    void Promise.allSettled([gql<Shelf>(libraryQuery),gql<{sources:{nodes:Source[]}}>(sourcesQuery)]).then(([s,src])=>{
      if(!current)return;
      if(s.status==='fulfilled')setShelf(s.value);else notify(s.reason.message);
      if(src.status==='fulfilled')setSources(src.value.sources.nodes);else notify(src.reason.message);
    });
    return()=>{current=false;};
  },[account]);
  if(!account) return route.pathname==='/login'?<Login/>:<Navigate replace to="/login"/>;
  if(route.pathname==='/login'||route.pathname==='/') return <Navigate replace to="/library"/>;
  const reading=route.pathname.includes('/chapter/');
  const title=nav.find(([path])=>route.pathname.startsWith(path))?.[1]||'漫画详情';
  return <AppData.Provider value={{shelf,sources,reload,toast:notify}}><div className={`shell ${collapsed?'collapsed':''} ${reading?'reading':''}`}>
    {!reading&&<aside><Link to="/library" className="brand"><span className="mark"><img className="brand-mark" src="/favicon.svg" alt="Suwayomi Go"/></span><strong>Suwayomi <small>Go</small></strong></Link><nav>{nav.map(([path,label,Icon])=><NavLink key={path} to={path} title={label}><Icon size={21}/><span>{label}</span></NavLink>)}</nav><div className="rail-foot"><Sparkles size={15}/> <span>Suwayomi Go</span></div></aside>}
    <div className="workspace">{!reading&&<header className="top"><button className="icon rail-toggle" aria-label="折叠菜单" onClick={()=>setCollapsed(x=>!x)}><Menu size={21}/></button><h1>{title}</h1><span className="top-spacer"/><Link to="/settings" className="avatar" title="账户设置"><BookOpen size={16}/></Link></header>}
    <main className={reading?'reader-root':'content'}><Routes><Route path="/library" element={<Library key={route.key}/>}/><Route path="/updates" element={<Feed key={route.key}/>}/><Route path="/history" element={<Feed key={route.key} history/>}/><Route path="/browse" element={<Browse key={route.key}/>}/><Route path="/browse/:sourceId" element={<Browse key={route.key}/>}/><Route path="/manga/:id" element={<Detail/>}/><Route path="/manga/:id/chapter/:chapterId" element={<Reader/>}/><Route path="/downloads" element={<Downloads/>}/><Route path="/settings" element={<Settings/>}/><Route path="/admin" element={<Navigate to="/settings" replace/>}/><Route path="*" element={<Navigate to="/library" replace/>}/></Routes></main></div>
    {notice&&<div className="toast" role="status">{notice}<button aria-label="关闭通知" onClick={()=>setNotice('')}>×</button></div>}
  </div></AppData.Provider>;
}
createRoot(document.getElementById('root')!).render(<BrowserRouter><App/></BrowserRouter>);
