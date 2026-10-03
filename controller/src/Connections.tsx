import {useEffect, useState, type ReactNode} from 'react';
import {FolderPlus, Plus, Server, Trash2, Check, RefreshCw, Pencil} from 'lucide-react';
import {connectionRequest, packagedHost, type ConnectionsState} from './connectionBridge';
import './connections.css';
import ConnectionAdvanced,{emptyAdvanced,type AdvancedConnection} from './ConnectionAdvanced';
export default function Connections({initial = false, libraryContent}: {initial?: boolean; libraryContent?: ReactNode}) {
  const [state,setState] = useState<ConnectionsState | null>(null);
  const [name,setName] = useState(''), [url,setUrl] = useState(''), [token,setToken] = useState('');
  const [remember,setRemember] = useState(true), [adding,setAdding] = useState(false);
  const [kind,setKind] = useState<'core'|'subsonic'>('core'), [username,setUsername] = useState('');
  const [auth,setAuth] = useState<'password'|'apiKey'>('password');
  const [editId,setEditId]=useState<string>();const [advanced,setAdvanced]=useState<AdvancedConnection>(emptyAdvanced);
  const [busy,setBusy] = useState(false), [error,setError] = useState('');
  const refresh = async () => {if (packagedHost()) setState(await connectionRequest<ConnectionsState>('list'));};
  useEffect(() => {
    if(!packagedHost())return;
    let live=true;
    const read=async(first=false)=>{try{const next=await connectionRequest<ConnectionsState>('list');if(live){setState(next);if(first)setAdding(initial&&next.items.length===0);}}catch(e){if(live)setError(e instanceof Error?e.message:'연결 정보를 읽지 못했습니다.');}};
    void read(true);
    const timer=initial?window.setInterval(()=>void read(),1000):undefined;
    return()=>{live=false;window.clearInterval(timer);};
  }, [initial]);
  const run = async (work: () => Promise<unknown>) => {setBusy(true);setError('');try {await work();} catch(e){setError(e instanceof Error ? e.message : '연결 작업에 실패했습니다.');} finally{setBusy(false);}};
  return <section className={`connections-page ${initial ? 'initial-connections' : ''}`}>
    {initial && <header><h1>{!state?'연결 정보 불러오는 중…':state.startup?.phase==='connecting'?'저장된 서버에 연결 중':state.activeId?'저장된 서버에 다시 연결':state.items.length?'저장된 음악 서버':'음악 저장소 연결'}</h1><p>{state?.activeId?'저장된 연결 정보를 사용합니다. 서버 주소를 다시 등록할 필요는 없습니다.':state?.items.length?'사용할 서버를 선택하세요.':'사용할 음악 저장소를 추가하세요.'}</p></header>}
    {initial&&state?.startup&&<div className="connection-startup" role={state.startup.phase==='failed'?'alert':'status'}>
      <p>{state.startup.phase==='connecting'?'저장된 서버에 연결 중…':state.startup.message}</p>
      {state.startup.retryScheduled&&<p className="settings-note">잠시 후 자동으로 다시 연결합니다. 연결 정보를 다시 입력할 필요는 없습니다.</p>}
    </div>}
    {error && <p className="notice error" role="alert">{error}</p>}
    {packagedHost() ? <>
      {!initial&&<h2>음악 서버</h2>}
      <div className="connection-list">{state?.items.map(item=><div className="core-storage-card" key={item.id}><div className="connection-card">
        {['local','files'].includes(item.kind) ? <FolderPlus size={23}/> : <Server size={23}/>}
        <div><strong>{item.name}</strong><span>{item.kind === 'local' ? '이 앱의 Core · 음악 폴더 또는 Navidrome 저장소 연결' : item.url}</span></div>
        {item.id===state.activeId && !initial ? <span className="connection-current"><Check size={15}/>사용 중</span> : <button disabled={busy||state.startup?.phase==='connecting'} onClick={()=>void run(async()=>{await connectionRequest('select',{id:item.id});await refresh();})}>{state.startup?.phase==='connecting'&&state.startup.id===item.id?'연결 중…':item.id===state.activeId?'다시 연결':'연결'}</button>}
        {['core','subsonic'].includes(item.kind)&&<button className="icon-button" disabled={busy} aria-label={`${item.name} 연결 수정`} onClick={()=>void run(async()=>{const saved=await connectionRequest<{id:string;name:string;url:string;kind:'core'|'subsonic';username:string;auth:'password'|'apiKey';remember:boolean;advanced:AdvancedConnection}>('configuration',{id:item.id});setEditId(saved.id);setName(saved.name);setUrl(saved.url);setKind(saved.kind);setUsername(saved.username);setAuth(saved.auth);setRemember(saved.remember);setToken('');setAdvanced({...emptyAdvanced(),...saved.advanced,basic:{...emptyAdvanced().basic,...saved.advanced.basic}});setAdding(true);})}><Pencil size={17}/></button>}
        <button className="icon-button" disabled={busy || item.id===state.activeId} aria-label={`${item.name} 연결 삭제`} title="목록에서 연결 삭제" onClick={()=>void run(async()=>{await connectionRequest('remove',{id:item.id});await refresh();})}><Trash2 size={17}/></button>
      </div>{item.id===state.activeId&&libraryContent&&<div className="core-storage-library">{libraryContent}</div>}</div>)}</div>
      <fieldset className="connection-actions" disabled={busy||state?.startup?.phase==='connecting'}>
        <button disabled={busy} onClick={()=>void run(async()=>{if(state?.startup?.retryScheduled){await connectionRequest('cancel-retry');await refresh();}setEditId(undefined);setName('');setUrl('');setToken('');setAdvanced(emptyAdvanced());setAdding(!adding);})}><Plus size={18}/>서버 추가</button>
        {state?.localSupported && <button disabled={busy} onClick={()=>void run(async()=>{await connectionRequest('local-start');})}><Server size={18}/>이 컴퓨터에서 시작</button>}
        {state?.fileSupported && <button disabled={busy} onClick={()=>void run(async()=>{await connectionRequest('files-add');await refresh();})}><FolderPlus size={18}/>음악 폴더 직접 열기</button>}
        <button className="icon-button" disabled={busy} aria-label="연결 목록 새로고침" onClick={()=>void run(refresh)}><RefreshCw size={17}/></button>
      </fieldset>
      {state?.localSupported && <p className="settings-note">이 컴퓨터에서 시작하면 음악 폴더 없이 Core가 열립니다. 설정 → 저장소에서 Navidrome을 등록하거나 나중에 로컬 음악 폴더를 추가하세요. FFmpeg가 없으면 원본 재생으로 시작합니다.</p>}
      {adding && <form className="connection-form" onSubmit={e=>{e.preventDefault();void run(async()=>{const saved=await connectionRequest<{id:string}>('save',{id:editId,advanced,name:name.trim(),url:url.trim(),token:kind==='core'?token.trim():token,remember,kind,username,auth});setToken('');await connectionRequest('select',saved);});}}>
        <h2>{editId?'음악 서버 연결 수정':'음악 서버 추가'}</h2>
        <label>서버 종류<select value={kind} onChange={e=>{setKind(e.target.value as 'core'|'subsonic');setToken('');setAdvanced(emptyAdvanced());}}><option value="core">Music Core</option><option value="subsonic">Navidrome · OpenSubsonic 직접 연결</option></select></label>
        <label>이름<input value={name} onChange={e=>setName(e.target.value)} maxLength={100} placeholder="예: 집 음악 서버" required/></label>
        <label>서버 주소<input type="url" value={url} onChange={e=>setUrl(e.target.value)} placeholder="https://music.example.com" required autoCapitalize="off" spellCheck={false}/></label>
        {kind==='subsonic'&&<><label>인증 방식<select value={auth} onChange={e=>{setAuth(e.target.value as 'password'|'apiKey');setAdvanced({...advanced,legacy:false,basic:{...advanced.basic,sameCredentials:false}});}}><option value="password">사용자 이름 · 비밀번호</option><option value="apiKey">API 키</option></select></label>{auth==='password'&&<label>사용자 이름<input value={username} onChange={e=>setUsername(e.target.value)} required autoComplete="username"/></label>}</>}
        <label>{kind==='core'?'접속 토큰':auth==='password'?'비밀번호':'API 키'}{kind==='core'&&<small>자동 인증을 사용하는 서버는 비워 두세요.</small>}<input type="password" value={token} onChange={e=>setToken(e.target.value)} autoComplete="off" required={kind==='subsonic'&&!editId} placeholder={editId?'비워 두면 저장된 로그인 정보 유지':undefined}/></label>
        {(kind==='subsonic'||!!window.MusicCoreHost)&&<ConnectionAdvanced value={advanced} onChange={setAdvanced} subsonic={kind==='subsonic'} passwordAuth={auth==='password'} busy={busy} work={run}/>}
        <label className="connection-remember"><input type="checkbox" checked={remember} onChange={e=>setRemember(e.target.checked)}/>로그인 정보 기억</label>
        <p className="settings-note">서버 주소와 로그인 정보는 이 기기에 저장합니다. 직접 연결은 Core 서버 설치가 필요하지 않습니다.</p>
        <button className="primary" disabled={busy}>{busy ? '연결 확인 중…' : '확인하고 연결'}</button>
      </form>}
    </> : <div className="core-storage-card"><div className="connection-card"><Server size={23}/><div><strong>현재 Music Core 서버</strong><span>{location.origin}</span></div><span className="connection-current"><Check size={15}/>사용 중</span></div>{libraryContent&&<div className="core-storage-library">{libraryContent}</div>}</div>}
  </section>;
}
