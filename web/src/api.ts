type Session = { accessToken: string; refreshToken: string; username: string };
const sessionKey = 'suwayomi.session';
const migrationKey = `${sessionKey}.migrated`;

function parseSession(raw: string | null): Session | null {
  try {
    const value = JSON.parse(raw ?? 'null');
    if (typeof value?.accessToken === 'string' && typeof value.refreshToken === 'string' &&
        typeof value.username === 'string') return value;
  } catch { /* malformed storage */ }
  return null;
}

function restoreSession(): Session | null {
  try {
    const stored = localStorage.getItem(sessionKey);
    const legacy = stored === null && localStorage.getItem(migrationKey) === null
      ? parseSession(sessionStorage.getItem(sessionKey)) : null;
    if (legacy) {
      localStorage.setItem(sessionKey, JSON.stringify(legacy));
      localStorage.setItem(migrationKey, '1');
    }
    sessionStorage.removeItem(sessionKey);
    return legacy ?? parseSession(stored);
  } catch { return null; }
}

export let session = restoreSession();

function publishSession(value: Session | null) {
  session = value;
  window.dispatchEvent(new Event('sessionchange'));
}

export function setSession(value: Session | null) {
  try {
    // Keep old tabs' legacy entries from reviving a logged-out session.
    localStorage.setItem(migrationKey, '1');
    if (value) localStorage.setItem(sessionKey, JSON.stringify(value));
    else localStorage.removeItem(sessionKey);
  } catch { /* the live tab can still use the session */ }
  publishSession(value);
}

window.addEventListener('storage', event => {
  if (event.storageArea === localStorage && (event.key === sessionKey || event.key === null)) {
    publishSession(parseSession(localStorage.getItem(sessionKey)));
  }
});

function stillCurrent(old: Session) {
  if (session !== old) return false;
  try {
    if (localStorage.getItem(migrationKey) === null) return true;
    const stored = parseSession(localStorage.getItem(sessionKey));
    if (stored?.accessToken === old.accessToken && stored.refreshToken === old.refreshToken &&
        stored.username === old.username) return true;
    publishSession(stored);
    return false;
  } catch { return true; }
}

function sameLogin(old: Session) {
  return session?.username === old.username && session.refreshToken === old.refreshToken;
}
function post(query: string, variables: object = {}): RequestInit {
  return { method: 'POST', redirect: 'error', headers: {'Content-Type':'application/json'}, body: JSON.stringify({query,variables}) };
}
let refreshing: Promise<boolean> | undefined;
function renew(old: Session) {
  if (!stillCurrent(old)) return Promise.resolve(sameLogin(old));
  return refreshing ??= (async () => {
    try {
      const response = await fetch('/api/graphql', post('mutation($input:RefreshTokenInput!){refreshToken(input:$input){accessToken}}', {input:{refreshToken:old.refreshToken}}));
      if (!stillCurrent(old)) return sameLogin(old);
      if (response.status === 401) {setSession(null);return false;}
      if (!response.ok) return false;
      const {data,errors} = await response.json();
      if (!stillCurrent(old)) return sameLogin(old);
      if (data?.refreshToken?.accessToken) {setSession({...old, accessToken:data.refreshToken.accessToken}); return true;}
      if (errors?.some((e: {extensions?: {code: string}}) => e.extensions?.code === 'UNAUTHENTICATED')) setSession(null);
    } catch { return false; }
    return false;
  })().finally(() => {refreshing=undefined;});
}
function send(url: string, init: RequestInit, token?: string) {
  const headers = new Headers(init.headers);
  if (token) headers.set('Authorization', `Bearer ${token}`);
  return fetch(url,{...init,headers,redirect:'error'});
}
export async function authorized(url: string, init: RequestInit = {}) {
  if (!url.startsWith('/api/') || url.startsWith('//')) throw Error('无效的服务地址');
  const old = session;
  let response = await send(url,init,old?.accessToken);
  if (response.status===401 && old && await renew(old) && sameLogin(old)) response=await send(url,init,session?.accessToken);
  return response;
}
export async function gql<T>(query: string, vars: object = {}, signal?: AbortSignal): Promise<T> {
  const old=session;
  const init={...post(query,vars),signal};
  let response=await authorized('/api/graphql',init);
  let body=await response.json();
  if (old && body.errors?.some((e: {message:string;extensions?:{code:string}})=>e.extensions?.code==='UNAUTHENTICATED'||e.message==='Unauthorized') && await renew(old) && sameLogin(old)) {
    response=await send('/api/graphql',init,session?.accessToken);
    body=await response.json();
  }
  if (!response.ok || body.errors?.length || !body.data) throw Error(body.errors?.[0]?.message || '服务器未能完成请求');
  return body.data;
}
export async function login(username: string,password: string) {
  const response=await fetch('/api/graphql',post('mutation($input:LoginInput!){login(input:$input){accessToken refreshToken}}',{input:{username,password}}));
  const {data}=await response.json();
  if (!data?.login?.accessToken || !data.login.refreshToken) throw Error('登录失败，请检查用户名和密码。');
  setSession({...data.login,username});
}
export async function web<T>(path:string,body?:object):Promise<T> {
  const response=await authorized('/api/v1/web/'+path,body===undefined?{}:{method:'POST',headers:{'Content-Type':'application/json'},body:JSON.stringify(body)});
  if (!response.ok) throw Error('服务器未能保存或读取设置');
  return response.status===204?undefined as T:response.json();
}

export type Source = { id:string; displayName:string; lang:string; iconUrl:string; supportsLatest:boolean };
export type Manga = {id:number; title:string; thumbnailUrl:string; thumbnailUrlLastFetched?:string; inLibrary?:boolean; initialized?:boolean; sourceId?:string; unreadCount?:number; downloadedCount?:number; lastReadChapter?:Chapter; firstUnreadChapter?:Chapter; source?:Source; author?:string; artist?:string; status?:string; genre?:string[]; description?:string; categories?:{nodes:Category[]}};
export type Chapter = {id:number;name:string;isRead:boolean;isDownloaded:boolean;lastPageRead:number;lastReadAt:string;fetchedAt:string;uploadDate:string;scanlator?:string;manga:Manga};
export type Category = {id:number;name:string;isDefaultCategory?:boolean;mangas?:{totalCount:number;nodes:{id:number}[]}};
export type Connection<T>={nodes:T[];pageInfo:{endCursor:string;hasNextPage:boolean}};
export const mangaFields='id title thumbnailUrl thumbnailUrlLastFetched inLibrary';
export const chapterFields=`id name isRead isDownloaded lastPageRead lastReadAt fetchedAt uploadDate scanlator`;
export const sourcesQuery='{sources{nodes{id displayName lang iconUrl supportsLatest}}}';
export const categoriesQuery='{categories(order:[{by:ORDER,byType:ASC}]){nodes{id name isDefaultCategory}}}';
export async function browseSource(id:string,page:number,type:string,query='') {
  return (await gql<{fetchSourceManga:{mangas:Manga[];hasNextPage:boolean}}>(`mutation($input:FetchSourceMangaInput!){fetchSourceManga(input:$input){hasNextPage mangas{${mangaFields}}}}`,{input:{source:id,page,type,query}})).fetchSourceManga;
}
export async function downloadChapter(id:number) {
  await gql('mutation($input:EnqueueChapterDownloadsInput!){enqueueChapterDownloads(input:$input){downloadStatus{state}}}',{input:{ids:[id]}});
  await gql('mutation{startDownloader(input:{}){downloadStatus{state}}}');
}
export function progress(id:number,patch:{isRead?:boolean;lastPageRead?:number}) {
  return gql('mutation($input:UpdateChapterInput!){updateChapter(input:$input){chapter{id}}}',{input:{id,patch}});
}
export function date(value?:string) {const n=Number(value);return n>0?new Date(n<1e12?n*1000:n):null;}
export function relative(value?:string) {
  const d=date(value); if(!d) return '';
  const ms=Date.now()-d.getTime();
  if(ms<60000) return '刚刚';
  if(ms<3600000) return `${Math.floor(ms/60000)} 分钟前`;
  if(ms<86400000) return `${Math.floor(ms/3600000)} 小时前`;
  if(ms<604800000) return `${Math.floor(ms/86400000)} 天前`;
  return d.toLocaleDateString('zh-CN');
}
