import {useEffect, useState} from 'react';
import type {Api} from './playback/types';
import type {Library, Playlist} from './types';
import './stateImport.css';

type SourceList = {id:string; name:string; song_count:number|null; owner:string; readonly:boolean};
type Row = {position:number; external_id:string; title:string; asset_id:string|null; status:'matched'|'unavailable'|'missing'};
type Preview = {source_id:string; external_id:string; name:string; revision:string; total:number; matched:number; missing:number; unavailable:number; rows:Row[]};
type Link = {playlist_id:string; source_id:string; external_id:string; username:string; configured:boolean; auto_enabled:boolean;
  status:string; checked_at:string|null; error:string|null; synced_version:number; skip_unmatched:boolean};
const linkStatus:Record<string,string>={current:'최신',conflict:'Core 목록 수정됨',missing:'연결 안 된 곡 있음',
  permission:'저장소 권한 없음',credential:'계정 확인 필요',source_offline:'원본 연결 꺼짐',source_error:'원본 조회 실패'};

export default function SourcePlaylists({api, admin}: {api:Api; admin:boolean}) {
  const [sources,setSources]=useState<Library[]>([]),[sourceId,setSourceId]=useState('');
  const [targets,setTargets]=useState<Playlist[]>([]),[targetId,setTargetId]=useState('');
  const [configured,setConfigured]=useState(admin),[username,setUsername]=useState(''),[password,setPassword]=useState('');
  const [lists,setLists]=useState<SourceList[]>([]),[externalId,setExternalId]=useState('');
  const [preview,setPreview]=useState<Preview|null>(null),[name,setName]=useState(''),[skip,setSkip]=useState(false);
  const [autoLink,setAutoLink]=useState(false),[links,setLinks]=useState<Link[]>([]);
  const [operationId,setOperationId]=useState(()=>crypto.randomUUID()),[newId,setNewId]=useState(()=>crypto.randomUUID());
  const [filter,setFilter]=useState<'all'|'missing'>('all'),[offset,setOffset]=useState(0);
  const [busy,setBusy]=useState(false),[error,setError]=useState(''),[result,setResult]=useState(''),[applied,setApplied]=useState(false);
  useEffect(()=>{const abort=new AbortController();void Promise.all([
    api<Library[]>('/libraries','GET',undefined,{signal:abort.signal}),
    api<Playlist[]>('/playlists','GET',undefined,{signal:abort.signal}),
  ]).then(([libraries,playlists])=>{if(abort.signal.aborted)return;const remote=libraries.filter(item=>item.kind==='navidrome');setSources(remote);setSourceId(remote[0]?.id||'');setTargets(playlists.filter(item=>item.kind==='STATIC'));})
    .catch(e=>{if(!abort.signal.aborted)setError(e instanceof Error?e.message:'저장소 목록을 읽지 못했습니다.');});return()=>abort.abort();},[api]);
  useEffect(()=>{void api<Link[]>('/source-playlists/links').then(setLinks).catch(()=>{});},[api]);
  const credentials={source_id:sourceId,configured,username,password};
  const clearPreview=()=>{setPreview(null);setResult('');setApplied(false);setSkip(false);setAutoLink(false);setFilter('all');setOffset(0);};
  const changeTarget=(value:string)=>{setTargetId(value);setName((value?targets.find(item=>item.id===value)?.name||'':preview?`${preview.name} · 가져온 사본`:'').slice(0,200));
    setOperationId(crypto.randomUUID());setNewId(crypto.randomUUID());setResult('');setApplied(false);};
  async function run(task:()=>Promise<void>){if(busy)return;setBusy(true);setError('');try{await task();}catch(e){setError(e instanceof Error?e.message:'재생목록을 가져오지 못했습니다.');}finally{setBusy(false);}}
  if(!sources.length)return error?<p className="error" role="alert">{error}</p>:null;
  const rows=preview?.rows.filter(row=>filter==='all'||row.status==='missing')||[];
  const target=targets.find(item=>item.id===targetId);
  return <section className="settings-card state-import"><h2>Navidrome 재생목록 가져오기</h2>
    <p>등록된 저장소의 재생목록을 읽어 Core에 사본을 만들거나 기존 일반 목록을 갱신합니다. 원본 재생목록은 수정하지 않습니다.</p>
    {links.length>0&&<div className="import-preview"><h3>자동 갱신 연결</h3><p>원본 목록을 주기적으로 확인합니다. Core 목록을 수정하면 자동 갱신을 멈추고 충돌로 표시합니다.</p>
      {links.map(link=><div className="import-link" key={link.playlist_id}><div><strong>{targets.find(item=>item.id===link.playlist_id)?.name||link.playlist_id}</strong>
        <small>{linkStatus[link.status]||link.status} · {link.auto_enabled?'자동 갱신 켬':'자동 갱신 일시정지'} · {link.username}</small></div>
        <div className="import-link-actions"><button disabled={busy} onClick={()=>void run(async()=>{
          const updated=await api<Link>(`/source-playlists/links/${link.playlist_id}/refresh`,'POST');
          setLinks(items=>items.map(item=>item.playlist_id===updated.playlist_id?updated:item));
          try{const current=await api<Playlist[]>('/playlists');setTargets(current.filter(item=>item.kind==='STATIC'));}catch{/* 갱신 결과는 위 상태에 반영됐다. */}
        })}>지금 갱신</button><button disabled={busy} onClick={()=>void run(async()=>{
          const updated=await api<Link>(`/source-playlists/links/${link.playlist_id}`,'PUT',{auto_enabled:!link.auto_enabled});
          setLinks(items=>items.map(item=>item.playlist_id===updated.playlist_id?updated:item));
        })}>{link.auto_enabled?'일시정지':'자동 갱신 켜기'}</button><button disabled={busy} onClick={()=>void run(async()=>{
          await api(`/source-playlists/links/${link.playlist_id}`,'DELETE');
          setLinks(items=>items.filter(item=>item.playlist_id!==link.playlist_id));
        })}>연결 해제</button></div></div>)}</div>}
    <fieldset disabled={busy}><div className="import-fields">
      <label>원격 음악 저장소<select value={sourceId} onChange={e=>{setSourceId(e.target.value);setLists([]);setExternalId('');clearPreview();}}>{sources.map(source=><option key={source.id} value={source.id}>{source.name}</option>)}</select></label>
      {admin&&<label className="import-check"><input type="checkbox" checked={configured} onChange={e=>{setConfigured(e.target.checked);setLists([]);clearPreview();}}/>저장소에 등록한 계정 사용</label>}
      {!configured&&<><label>Navidrome 사용자 이름<input autoComplete="off" value={username} onChange={e=>{setUsername(e.target.value);setLists([]);clearPreview();}}/></label>
        <label>Navidrome 비밀번호<input type="password" autoComplete="off" value={password} onChange={e=>{setPassword(e.target.value);setLists([]);clearPreview();}}/></label></>}
    </div><button disabled={!sourceId||(!configured&&(!username.trim()||!password))} onClick={()=>void run(async()=>{
      const list=await api<SourceList[]>('/source-playlists/list','POST',credentials);setLists(list);setExternalId(list[0]?.id||'');clearPreview();
    })}>원본 목록 불러오기</button></fieldset>
    {lists.length>0&&<fieldset disabled={busy}><div className="import-fields"><label>원본 재생목록<select value={externalId} onChange={e=>{setExternalId(e.target.value);clearPreview();}}>
      {lists.map(list=><option key={list.id} value={list.id}>{list.name} · {list.song_count??'?'}곡{list.owner?` · ${list.owner}`:''}</option>)}
    </select></label></div><button disabled={!externalId} onClick={()=>void run(async()=>{
      const value=await api<Preview>('/source-playlists/preview','POST',{...credentials,external_id:externalId});
      const current=await api<Playlist[]>('/playlists');setTargets(current.filter(item=>item.kind==='STATIC'));
      setPreview(value);setName((targetId?current.find(item=>item.id===targetId)?.name||value.name:`${value.name} · 가져온 사본`).slice(0,200));
      setOperationId(crypto.randomUUID());setNewId(crypto.randomUUID());setSkip(false);setAutoLink(false);setFilter('all');setOffset(0);setApplied(false);setResult('');
    })}>곡 연결 미리보기</button></fieldset>}
    {error&&<p className="error" role="alert">{error}</p>}{result&&<p className="import-success" role="status">{result}</p>}
    {preview&&<div className="import-preview"><h3>{preview.name}</h3><p>원본 {preview.total}곡 · Core 연결 {preview.matched}곡 · 연결 안 됨 {preview.missing}곡 · 현재 재생 불가 {preview.unavailable}곡</p>
      <p>원본 순서와 중복곡을 유지합니다. 저장소에서 사라진 곡도 Core에 ID가 있으면 목록에 남겨 복구 후 다시 사용할 수 있습니다.</p>
      <div className="import-pagination"><label>표시<select value={filter} onChange={e=>{setFilter(e.target.value as 'all'|'missing');setOffset(0);}}><option value="all">모든 곡</option><option value="missing">연결 안 된 곡</option></select></label>
        <span>{rows.length?offset+1:0}–{Math.min(offset+100,rows.length)} / {rows.length}</span><button disabled={offset===0} onClick={()=>setOffset(Math.max(0,offset-100))}>이전</button>
        <button disabled={offset+100>=rows.length} onClick={()=>setOffset(offset+100)}>다음</button></div>
      <div className="import-table-scroll"><table><thead><tr><th>순서·곡</th><th>원본 곡 ID</th><th>Core 연결</th></tr></thead><tbody>{rows.slice(offset,offset+100).map(row=><tr key={row.position}>
        <td>{row.position}. {row.title||'제목 없음'}</td><td>{row.external_id}</td><td>{row.status==='matched'?'연결됨':row.status==='unavailable'?'현재 재생 불가':'곡 없음'}</td>
      </tr>)}</tbody></table></div>
      <div className="import-fields"><label>Core 재생목록<select value={targetId} onChange={e=>changeTarget(e.target.value)}><option value="">새 일반 목록 만들기</option>
        {targets.map(item=><option key={item.id} value={item.id}>기존 목록 갱신 · {item.name}</option>)}</select>
        <small>기존 목록을 선택하면 현재 곡 순서를 원본 목록의 미리보기 결과로 바꿉니다. 그 사이 Core 목록을 편집했다면 적용이 거절됩니다.</small></label>
      <label>Core 목록 이름<input maxLength={200} value={name} onChange={e=>{setName(e.target.value);setOperationId(crypto.randomUUID());}}/></label></div>
      {preview.missing>0&&<label className="import-check"><input type="checkbox" checked={skip} onChange={e=>{setSkip(e.target.checked);setOperationId(crypto.randomUUID());}}/>연결 안 된 {preview.missing}곡을 제외합니다.</label>}
      <label className="import-check"><input type="checkbox" checked={autoLink} onChange={e=>setAutoLink(e.target.checked)}/>원본 목록과 연결해 자동 갱신</label>
      {autoLink&&<p>원본에서 Core로 주기적으로 가져옵니다. 개인 Navidrome 계정의 비밀번호는 Core에 암호화해 보관합니다. 원본 목록은 수정하지 않습니다. 연결되지 않은 새 곡도 위의 제외 설정을 따릅니다.</p>}
      <button className="primary" disabled={busy||applied||!name.trim()||(!configured&&(!username.trim()||!password))||(preview.missing>0&&!skip)} onClick={()=>void run(async()=>{
        const saved=await api<Playlist>('/source-playlists/copy','POST',{...credentials,external_id:preview.external_id,
          preview_revision:preview.revision,skip_unmatched:skip,playlist_id:target?.id||newId,
          operation_id:operationId,expected_version:target?.version||0,name:name.trim()});
        setResult(`Core 재생목록 ‘${saved.name}’에 ${saved.entries.length}곡을 저장했습니다.`);
        if(autoLink){const linked=await api<Link>(`/source-playlists/links/${saved.id}`,'POST',{
          ...credentials,external_id:preview.external_id,preview_revision:preview.revision,
          expected_version:saved.version,skip_unmatched:skip});
          setLinks(items=>[...items.filter(item=>item.playlist_id!==linked.playlist_id),linked]);
          setResult(`Core 재생목록 ‘${saved.name}’에 ${saved.entries.length}곡을 저장하고 자동 갱신을 연결했습니다.`);
        }
        setApplied(true);setPassword('');
        try{setTargets(await api<Playlist[]>('/playlists').then(items=>items.filter(item=>item.kind==='STATIC')));}catch{/* 저장 성공은 이미 확인했다. */}
      })}>{applied?'적용 완료':target?'기존 Core 목록 갱신':'새 Core 목록 만들기'}</button>
    </div>}
  </section>;
}
