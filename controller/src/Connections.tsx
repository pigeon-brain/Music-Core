import {useEffect, useRef, useState, type ReactNode} from 'react';
import {FolderPlus, Plus, Server, Trash2, Check, RefreshCw, Pencil} from 'lucide-react';
import {connectionRequest, packagedHost, playerConnection, type Connection, type ConnectionsState} from './connectionBridge';
import type {Api} from './playback/types';
import './connections.css';
import {SourceChooser,SourceIcon,sourceChoices,isCloudKind,isSourceKind,type SourceKind,type SourceOptions} from './sourceCatalog';
import ConnectionAdvanced,{emptyAdvanced,type AdvancedConnection} from './ConnectionAdvanced';
type AccessScope={username:string|null;folders:{id:string;name:string}[];total:number};
function ConnectionAccess({api,configuredUser,edit}:{api:Api;configuredUser?:string;edit:()=>void}) {
  const request=useRef<AbortController|null>(null);
  const [scope,setScope]=useState<AccessScope|null>(null),[loading,setLoading]=useState(false),[failure,setFailure]=useState(0);
  useEffect(()=>()=>request.current?.abort(),[api]);
  async function check(){
    const controller=new AbortController();request.current?.abort();request.current=controller;
    setLoading(true);setScope(null);setFailure(0);
    try{
      const result=await api<AccessScope>('/connection-scope','GET',undefined,{signal:controller.signal});
      if(!controller.signal.aborted)setScope(result);
    }catch(error){
      if(!controller.signal.aborted)setFailure((error as {status?:number}|null)?.status||500);
    }finally{if(!controller.signal.aborted)setLoading(false);}
  }
  return <div className="connection-access">
    <button type="button" disabled={loading} onClick={()=>void check()}>{loading?'접근 범위 확인 중…':scope||failure?'접근 범위 다시 확인':'접근 범위 확인'}</button>
    {scope&&<div aria-live="polite">
      <p>계정 · {scope.username||configuredUser||'API 키'} · 접근 가능한 음악 폴더 {scope.total}개</p>
      {!!scope.folders.length&&<ul>{scope.folders.map(folder=><li key={folder.id}>{folder.name}</li>)}</ul>}
      {scope.total>scope.folders.length&&<p>처음 {scope.folders.length}개를 표시합니다. 폴더 화면에서 전체를 볼 수 있습니다.</p>}
    </div>}
    {!!failure&&<p role="alert">{failure===401?'로그인 정보가 만료됐거나 서버에서 거부했습니다.':failure===403?'서버가 이 계정의 폴더 조회를 거부했습니다.':failure===501?'이 서버는 음악 폴더의 접근 범위를 제공하지 않습니다.':'서버의 현재 접근 범위를 확인하지 못했습니다.'}</p>}
    {(failure===401||failure===403)&&<button type="button" onClick={edit}>이 연결 수정</button>}
  </div>;
}
export default function Connections({initial = false, libraryContent,scopeApi}: {initial?: boolean; libraryContent?: ReactNode;scopeApi?:Api}) {
  const [state,setState] = useState<ConnectionsState | null>(null);
  const [name,setName] = useState(''), [url,setUrl] = useState(''), [token,setToken] = useState('');
  const [remember,setRemember] = useState(true), [adding,setAdding] = useState(false);
  const [kind,setKind] = useState<SourceKind>('core'), [username,setUsername] = useState('');
  const [auth,setAuth] = useState<'password'|'apiKey'|'token'>('password');
  const [chosen,setChosen]=useState(false),[source,setSource]=useState<SourceOptions>({}),[shareInfo,setShareInfo]=useState(false);
  const [editId,setEditId]=useState<string>();const [advanced,setAdvanced]=useState<AdvancedConnection>(emptyAdvanced);
  const [busy,setBusy] = useState(false), [error,setError] = useState('');
  const credentialInput=useRef<HTMLInputElement>(null);
  const refresh = async () => {if (packagedHost()) setState(await connectionRequest<ConnectionsState>('list'));};
  useEffect(() => {
    if(!packagedHost())return;
    let live=true;
    const read=async(first=false)=>{try{const next=await connectionRequest<ConnectionsState>('list');if(live){setState(next);if(first)setAdding(initial&&next.items.length===0);}}catch(e){if(live)setError(e instanceof Error?e.message:'연결 정보를 읽지 못했습니다.');}};
    void read(true);
    const timer=initial?window.setInterval(()=>void read(),1000):undefined;
    return()=>{live=false;window.clearInterval(timer);};
  }, [initial]);
  useEffect(()=>{if(adding&&editId)credentialInput.current?.focus();},[adding,editId]);
  const run = async (work: () => Promise<unknown>) => {setBusy(true);setError('');try {await work();} catch(e){setError(e instanceof Error ? e.message : '연결 작업에 실패했습니다.');} finally{setBusy(false);}};
  const cancelRetry = async () => {
    if(!state?.startup?.retryScheduled)return;
    await connectionRequest('cancel-retry');
    await refresh();
  };
  const edit=(item:Connection)=>void run(async()=>{
    await cancelRetry();
    const saved=await connectionRequest<{id:string;name:string;url:string;kind:SourceKind;username:string;auth:'password'|'apiKey'|'token';remember:boolean;advanced:AdvancedConnection;source?:SourceOptions}>('configuration',{id:item.id});
    setChosen(true);setSource(saved.source||{});setEditId(saved.id);setName(saved.name);setUrl(saved.url);setKind(saved.kind);setUsername(saved.username);setAuth(saved.auth);setRemember(saved.remember);setToken('');setAdvanced({...emptyAdvanced(),...saved.advanced,basic:{...emptyAdvanced().basic,...saved.advanced.basic}});setAdding(true);
  });
  return <section className={`connections-page ${initial ? 'initial-connections' : ''}`}>
    {initial && <header><h1>{!state?'연결 정보 불러오는 중…':state.startup?.phase==='connecting'?'저장된 서버에 연결 중':state.activeId?'저장된 서버에 다시 연결':state.items.length?'저장된 음악 서버':'음악 저장소 연결'}</h1><p>{state?.activeId?'저장된 연결 정보를 사용합니다. 서버 주소를 다시 등록할 필요는 없습니다.':state?.items.length?'사용할 서버를 선택하세요.':'사용할 음악 저장소를 추가하세요.'}</p></header>}
    {initial&&state?.startup&&<div className="connection-startup" role={state.startup.phase==='failed'?'alert':'status'}>
      <p>{state.startup.phase==='connecting'?'저장된 서버에 연결 중…':state.startup.message}</p>
      {state.startup.retryScheduled&&<>
        <p className="settings-note">잠시 후 자동으로 다시 연결합니다. 연결 정보를 다시 입력할 필요는 없습니다.</p>
        <button disabled={busy} onClick={()=>void run(cancelRetry)}>자동 재연결 중지</button>
      </>}
    </div>}
    {error && <p className="notice error" role="alert">{error}</p>}
    {packagedHost() ? <>
      {!initial&&<h2>음악 서버</h2>}
      <div className="connection-list">{state?.items.map(item=><div className="core-storage-card" key={item.id}><div className="connection-card">
        <SourceIcon kind={item.kind} size={25}/>
        <div><strong>{item.name}</strong><span>{item.kind === 'local' ? '이 앱의 Core · 음악 폴더 또는 원격 저장소 연결' : item.url}</span>{item.kind==='subsonic'&&<span>계정 · {item.auth==='apiKey'?'API 키':item.username||'사용자 이름 확인 필요'}</span>}</div>
        {item.id===state.activeId && !initial ? <span className="connection-current"><Check size={15}/>사용 중</span> : <button disabled={busy||state.startup?.phase==='connecting'} onClick={()=>void run(async()=>{await connectionRequest('select',{id:item.id});await refresh();})}>{state.startup?.phase==='connecting'&&state.startup.id===item.id?'연결 중…':item.id===state.activeId?'다시 연결':'연결'}</button>}
        {isSourceKind(item.kind)&&<button className="icon-button" disabled={busy||state.startup?.phase==='connecting'} aria-label={`${item.name} 연결 수정`} onClick={()=>edit(item)}><Pencil size={17}/></button>}
        <button className="icon-button" disabled={busy || item.id===state.activeId} aria-label={`${item.name} 연결 삭제`} title="목록에서 연결 삭제" onClick={()=>void run(async()=>{await connectionRequest('remove',{id:item.id});await refresh();})}><Trash2 size={17}/></button>
      </div>{item.id===state.activeId&&libraryContent&&<div className="core-storage-library">{libraryContent}</div>}
      {scopeApi&&item.kind==='subsonic'&&item.id===state.activeId&&item.id===playerConnection?.id&&<ConnectionAccess api={scopeApi} configuredUser={item.auth==='apiKey'?undefined:item.username} edit={()=>edit(item)}/>}</div>)}</div>
      <fieldset className="connection-actions" disabled={busy||state?.startup?.phase==='connecting'}>
        <button disabled={busy} onClick={()=>void run(async()=>{await cancelRetry();setEditId(undefined);setName('');setUrl('');setToken('');setAdvanced(emptyAdvanced());setChosen(false);setShareInfo(false);setSource({});setAdding(!adding);})}><Plus size={18}/>소스 추가</button>
        {state?.localSupported && <button disabled={busy} onClick={()=>void run(async()=>{await connectionRequest('local-start');})}><Server size={18}/>이 컴퓨터에서 시작</button>}
        {state?.fileSupported && <button disabled={busy} onClick={()=>void run(async()=>{await connectionRequest('files-add');await refresh();})}><FolderPlus size={18}/>음악 폴더 직접 열기</button>}
        <button className="icon-button" disabled={busy} aria-label="연결 목록 새로고침" onClick={()=>void run(refresh)}><RefreshCw size={17}/></button>
      </fieldset>
      {state?.localSupported && <p className="settings-note">이 컴퓨터에서 시작하면 음악 폴더 없이 Core가 열립니다. 설정 → 저장소에서 원격 서버를 등록하거나 나중에 로컬 음악 폴더를 추가하세요. FFmpeg가 없으면 원본 재생으로 시작합니다.</p>}
      {adding&&!chosen&&<SourceChooser busy={busy} localSupported={state?.localSupported} fileSupported={state?.fileSupported} choose={choice=>{
        if(choice==='local'||choice==='files'){void run(async()=>{await connectionRequest(choice==='local'?'local-start':'files-add');await refresh();});return;}
        if(choice==='smb'){setShareInfo(true);return;}
        const entry=sourceChoices.find(c=>c.id===choice)!;
        setKind(choice);setName(entry.name);setUrl(entry.url||'');setAuth(entry.auth||'password');setToken('');setUsername('');setAdvanced(emptyAdvanced());setSource({});setShareInfo(false);setChosen(true);
      }}/>}
      {adding&&!chosen&&shareInfo&&<div className="source-share-info" role="status"><strong>SMB 공유 폴더</strong><p>Windows 네트워크 경로 또는 Linux에 마운트한 공유 폴더를 선택합니다.</p>{state?.fileSupported?<button disabled={busy} onClick={()=>void run(async()=>{await connectionRequest('files-add');await refresh();})}><FolderPlus size={18}/>공유 폴더 선택</button>:<p>Android의 직접 SMB 연결은 아직 지원하지 않습니다. NAS의 WebDAV를 선택해 연결할 수 있습니다.</p>}</div>}
      {adding&&chosen && <form className="connection-form" onSubmit={e=>{e.preventDefault();void run(async()=>{const saved=await connectionRequest<{id:string}>('save',{id:editId,advanced,name:name.trim(),url:url.trim(),token:kind==='core'?token.trim():token,remember,kind,username,auth,source});setToken('');await connectionRequest('select',saved);});}}>
        <div className="source-form-heading"><SourceIcon kind={kind}/><h2>{sourceChoices.find(c=>c.id===kind)?.name} {editId?'연결 수정':'연결'}</h2><button type="button" disabled={busy} onClick={()=>{setChosen(false);setEditId(undefined);setToken('');setSource({});}}>소스 변경</button></div>
        <label>이름<input value={name} onChange={e=>setName(e.target.value)} maxLength={100} placeholder="예: 집 음악 서버" required/></label>
        <label>서버 주소<input type="url" value={url} onChange={e=>setUrl(e.target.value)} placeholder="https://music.example.com" readOnly={isCloudKind(kind)&&kind!=='pcloud'} required autoCapitalize="off" spellCheck={false}/></label>
        {kind!=='core'&&!isCloudKind(kind)&&<label>인증 방식<select value={auth} onChange={e=>{setAuth(e.target.value as 'password'|'apiKey'|'token');setToken('');setAdvanced(emptyAdvanced());}}>
          {(kind==='subsonic'||['emby','jellyfin','audiobookshelf','kodi','webdav'].includes(kind))&&<option value="password">사용자 이름 · 비밀번호</option>}
          {kind==='subsonic'?<option value="apiKey">API 키</option>:!['kodi','webdav'].includes(kind)&&<option value="token">접속 토큰</option>}
        </select></label>}
        {kind!=='core'&&auth==='password'&&<label>사용자 이름<input value={username} onChange={e=>setUsername(e.target.value)} required={kind!=='kodi'} autoComplete="username"/></label>}
        <label>{kind==='core'?'접속 토큰':auth==='password'?'비밀번호':auth==='apiKey'?'API 키':'액세스 토큰'}{kind==='core'&&<small>자동 인증을 사용하는 서버는 비워 두세요.</small>}
          <input ref={credentialInput} type="password" value={token} onChange={e=>setToken(e.target.value)} autoComplete="off" required={kind!=='core'&&kind!=='kodi'&&!editId} placeholder={editId?'비워 두면 저장된 로그인 정보 유지':undefined}/>
        </label>
        {isCloudKind(kind)&&<p className="settings-note">현재는 서비스에서 발급한 액세스 토큰으로 연결합니다. 계정 로그인 버튼은 Music Core용 OAuth 앱 등록이 필요합니다. 토큰이 만료되면 연결 수정에서 새 토큰을 입력하세요.</p>}
        {kind!=='core'&&kind!=='subsonic'&&<details className="source-options"><summary>라이브러리·폴더 선택</summary>
          <label>라이브러리 또는 폴더 ID<input value={source.libraryId||''} onChange={e=>setSource({...source,libraryId:e.target.value})} placeholder="비워 두면 기본 음악 라이브러리" autoComplete="off"/></label>
          {['webdav','dropbox','onedrive','gdrive','box','pcloud'].includes(kind)&&<label>시작 폴더 경로 또는 ID<input value={source.rootPath||''} onChange={e=>setSource({...source,rootPath:e.target.value})} placeholder={kind==='webdav'||kind==='dropbox'?'/Music':'root'} autoComplete="off"/></label>}
          {['jellyfin','emby'].includes(kind)&&auth==='token'&&<label>사용자 ID<input value={source.userId||''} onChange={e=>setSource({...source,userId:e.target.value})} autoComplete="off"/></label>}
          {kind==='pcloud'&&<label>지역<select value={source.region||'us'} onChange={e=>{const region=e.target.value;setSource({...source,region});setUrl(region==='eu'?'https://eapi.pcloud.com':'https://api.pcloud.com');}}><option value="us">미국</option><option value="eu">유럽</option></select></label>}
        </details>}
        {(kind==='subsonic'||!!window.MusicCoreHost)&&<ConnectionAdvanced value={advanced} onChange={setAdvanced} subsonic={kind==='subsonic'} passwordAuth={auth==='password'} busy={busy} work={run}/>}
        <label className="connection-remember"><input type="checkbox" checked={remember} onChange={e=>setRemember(e.target.checked)}/>로그인 정보 기억</label>
        <p className="settings-note">서버 주소와 로그인 정보는 이 기기에 저장합니다. 직접 연결은 Core 서버 설치가 필요하지 않습니다.</p>
        {editId&&kind!=='core'&&<p className="settings-note">서버, 계정 또는 라이브러리가 바뀌면 새 연결로 저장합니다. 이전 연결의 저장곡과 큐는 이전 연결에 남습니다.</p>}
        <button className="primary" disabled={busy}>{busy ? '연결 확인 중…' : '확인하고 연결'}</button>
      </form>}
    </> : <div className="core-storage-card"><div className="connection-card"><Server size={23}/><div><strong>현재 Music Core 서버</strong><span>{location.origin}</span></div><span className="connection-current"><Check size={15}/>사용 중</span></div>{libraryContent&&<div className="core-storage-library">{libraryContent}</div>}</div>}
  </section>;
}
