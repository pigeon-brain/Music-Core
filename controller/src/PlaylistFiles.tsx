import {useEffect,useRef,useState} from 'react';
import type {createCoreApi} from './api/client';
import type {Library,Playlist,Track} from './types';
import {display} from './types';
import ListPagination from './ListPagination';
import {NativeEndpoint,nativeRequest} from './playback/NativeEndpoint';
import {initialChoices,importRequest,readPlaylistFile,type FileDocument,type FilePreview,type FileAsset,type ImportRequest,type ExportResult,type PathMapping} from './playlistFilesModel';

type Props={api:ReturnType<typeof createCoreApi>; libraries:Library[]; userId:string; playlist:Playlist|null; saved:(playlist:Playlist)=>void; close:()=>void};
const states:Record<string,string>={matched:'연결됨',unavailable:'원본 사용 불가',ambiguous:'후보 여러 개',missing:'곡 없음',unmapped_root:'경로 연결 필요',unsupported:'지원하지 않는 주소',outside_root:'음악 폴더 밖 경로',invalid:'잘못된 경로'};

export default function PlaylistFiles({api,libraries,userId,playlist,saved,close}:Props) {
  const [file,setFile]=useState<{name:string;content_base64:string}|null>(null);
  const [encoding,setEncoding]=useState('auto'),[library,setLibrary]=useState(libraries[0]?.id||'');
  const [folder,setFolder]=useState(''),[mappings,setMappings]=useState<PathMapping[]>([]);
  const [preview,setPreview]=useState<FilePreview|null>(null),[choices,setChoices]=useState<(string|null)[]>([]);
  const [extras,setExtras]=useState<Record<string,FileAsset>>({}),[name,setName]=useState(''),[skip,setSkip]=useState(false);
  const [offset,setOffset]=useState(0),[resolveRow,setResolveRow]=useState<number|null>(null),[query,setQuery]=useState('');
  const [results,setResults]=useState<Track[]>([]),[searching,setSearching]=useState(false);
  const [busy,setBusy]=useState(false),[error,setError]=useState(''),[notice,setNotice]=useState('');
  const [exported,setExported]=useState<ExportResult|null>(null),[relative,setRelative]=useState(true);
  const [roots,setRoots]=useState<Record<string,string>>({});
  const pending=useRef<ImportRequest|null>(null), life=useRef(new AbortController()), operation=useRef(0);
  const input=useRef<HTMLInputElement>(null), region=useRef<HTMLElement>(null);
  const locked=busy || !!pending.current;
  const document:FileDocument={content_base64:file?.content_base64||'',encoding,relative_library_id:library||null,playlist_folder:folder,mappings};
  const omitted=choices.filter(v=>v===null).length;
  useEffect(()=>{const controller=new AbortController();life.current=controller;return()=>{controller.abort();operation.current++;};},[]);
  useEffect(()=>{
    setResults([]);setSearching(false);
    if(resolveRow===null || !query.trim())return;
    const abort=new AbortController();setSearching(true);
    const timer=setTimeout(()=>{void api<{items:Track[]}>('/catalog/query','POST',{query,limit:25,offset:0,include_unavailable:true},{signal:abort.signal})
      .then(r=>{if(!abort.signal.aborted)setResults(r.items);})
      .catch(e=>{if(!abort.signal.aborted)setError(e.message);})
      .finally(()=>{if(!abort.signal.aborted)setSearching(false);});},250);
    return()=>{clearTimeout(timer);abort.abort();};
  },[api,resolveRow,query]);
  function invalidate(){operation.current++;setPreview(null);setExported(null);setChoices([]);setExtras({});setSkip(false);setResolveRow(null);setError('');setNotice('');pending.current=null;}
  async function work(fn:()=>Promise<void>) {
    setBusy(true);setError('');setNotice('');
    try{await fn();}catch(e){if(!life.current.signal.aborted)setError(e instanceof Error?e.message:'파일 처리 실패');}
    finally{if(!life.current.signal.aborted)setBusy(false);}
  }
  async function nativeFiles(){
    try{const capabilities=await nativeRequest<{documents?:boolean}>('capabilities',undefined,life.current.signal);
      if(capabilities.documents)return;}catch(e){if(life.current.signal.aborted)throw e;}
    throw new Error('파일 선택·저장을 지원하는 APK로 업데이트하세요.');
  }
  function chooseFile(){
    if(!NativeEndpoint.present()){input.current?.click();return;}
    void work(async()=>{await nativeFiles();const value=await nativeRequest<{cancelled?:boolean;name:string;content_base64:string}>('document-open',undefined,life.current.signal,600000);
      if(!life.current.signal.aborted&&!value.cancelled){invalidate();setFile(value);setName(value.name.replace(/\.m3u8?$/i,''));}});
  }
  async function loadPreview(){
    const generation=++operation.current;
    await work(async()=>{const result=await api<FilePreview>('/playlist-files/preview','POST',document,{signal:life.current.signal});
      if(life.current.signal.aborted||generation!==operation.current)return;
      setPreview(result);setChoices(initialChoices(result));setExtras({});setSkip(false);setOffset(0);setResolveRow(null);
      if(result.name)setName(result.name);});
  }
  async function save(){
    if(!preview)return;
    await work(async()=>{
      const payload=pending.current || importRequest(document,preview,choices,name,userId,skip);
      pending.current=payload;
      try {
        const result=await api<Playlist>('/playlist-files/import','POST',payload,{signal:life.current.signal});
        pending.current=null;if(!life.current.signal.aborted)saved(result);
      } catch(e) {
        const code=(e as {status?:number}).status;
        if(code && code>=400 && code<500){pending.current=null;if(code===409)setPreview(null);}
        throw e;
      }
    });
  }
  function choose(index:number,value:string|null){setChoices(old=>old.map((v,i)=>i===index?value:v));setSkip(false);}
  const movePage=(next:number)=>{setOffset(next);setResolveRow(null);region.current?.scrollIntoView({block:'start',behavior:'instant'});};
  return <section className="panel playlist-file-panel" ref={region}>
    <div className="row between"><h2>{playlist?'M3U8 내보내기':'M3U 가져오기'}</h2><button disabled={busy} onClick={close}>닫기</button></div>
    {error&&<p className="notice error" role="alert">{error}</p>}{notice&&<p className="notice success" role="status">{notice}</p>}
    {playlist?<>
      <p><strong>{playlist.name}</strong>{playlist.kind==='SMART'?' · 현재 조건 결과를 일반 곡 목록으로 저장합니다.':' · 순서와 중복 곡을 유지합니다.'}</p>
      <fieldset disabled={busy}><legend>파일 경로</legend>
        <label><input type="checkbox" checked={relative} onChange={e=>{setRelative(e.target.checked);setExported(null);}}/> 음악 폴더 기준 상대 경로</label>
        {relative?<p className="small">한 라이브러리의 목록에 사용합니다. 내려받은 M3U8을 해당 음악 폴더의 최상위에 놓으세요.</p>
        :<><p className="small">다른 플레이어에서 음악 폴더가 보이는 경로를 입력하세요. 목록에 없는 라이브러리는 비워도 됩니다.</p>{libraries.map(l=><label key={l.id}>{l.name}<input aria-label={`${l.name} 내보내기 경로`} placeholder="D:\Music 또는 \\NAS\music" value={roots[l.id]||''} onChange={e=>{setRoots({...roots,[l.id]:e.target.value});setExported(null);}}/></label>)}</>}
      </fieldset>
      <button disabled={busy} onClick={()=>void work(async()=>{const result=await api<ExportResult>(`/playlists/${playlist.id}/export-m3u`,'POST',{expected_version:playlist.version,roots:relative?[]:libraries.filter(l=>roots[l.id]?.trim()).map(l=>({library_id:l.id,root:roots[l.id].trim()}))},{signal:life.current.signal});if(!life.current.signal.aborted)setExported(result);})}>내보내기 준비</button>
      {exported&&<div className="file-export-result"><p>{exported.total.toLocaleString()}항목 · UTF-8 · {exported.filename}{exported.unavailable>0&&` · 원본 사용 불가 ${exported.unavailable}항목도 포함`}</p>
        <button className="primary" disabled={busy} onClick={()=>void work(async()=>{
          if(NativeEndpoint.present()){await nativeFiles();const result=await nativeRequest<{cancelled?:boolean}>('document-save',{filename:exported.filename,text:exported.text},life.current.signal,600000);if(!life.current.signal.aborted)setNotice(result.cancelled?'저장을 취소했습니다.':'M3U8 파일을 저장했습니다.');}
          else {const url=URL.createObjectURL(new Blob([exported.text],{type:'audio/x-mpegurl;charset=utf-8'}));const link=globalThis.document.createElement('a');link.href=url;link.download=exported.filename;link.click();setTimeout(()=>URL.revokeObjectURL(url),30000);setNotice('브라우저 다운로드 목록을 확인하세요.');}
        })}>M3U8 파일 저장</button></div>}
    </>:<>
      <p className="small">음악 파일 경로를 Core 곡과 연결해 새 일반 목록으로 만듭니다. 최대 2MiB·5,000항목. 외부 URL과 HLS 목록은 지원하지 않습니다.</p>
      <fieldset disabled={locked}><legend>파일과 경로 연결</legend>
        <input ref={input} type="file" accept=".m3u,.m3u8" hidden onChange={e=>{const selected=e.target.files?.[0];e.target.value='';if(selected)void work(async()=>{const value=await readPlaylistFile(selected);if(!life.current.signal.aborted){invalidate();setFile(value);setName(value.name.replace(/\.m3u8?$/i,''));}});}}/>
        <div className="row"><button onClick={chooseFile}>M3U 파일 선택</button><span className="file-path">{file?.name||'선택한 파일 없음'}</span></div>
        <label>문자 인코딩<select value={encoding} onChange={e=>{invalidate();setEncoding(e.target.value);}}><option value="auto">자동 — UTF-8 / UTF-16 BOM</option><option value="utf-8">UTF-8</option><option value="cp949">한국어 Windows (CP949)</option><option value="shift_jis">일본어 Windows (Shift JIS)</option><option value="cp1252">서유럽 Windows (CP1252)</option></select></label>
        <label>상대 경로의 Core 라이브러리<select value={library} onChange={e=>{invalidate();setLibrary(e.target.value);}}><option value="">상대 경로 사용 안 함</option>{libraries.map(l=><option key={l.id} value={l.id}>{l.name}</option>)}</select></label>
        <label>음악 폴더 안의 원래 목록 위치<input value={folder} placeholder="최상위는 비움 · 예: Playlists" maxLength={2000} onChange={e=>{invalidate();setFolder(e.target.value);}}/></label>
        <p className="small">절대 경로가 들어 있으면 원래 음악 폴더를 Core 라이브러리에 연결하세요. 예: D:\Music → 음악. 경로를 추측해 곡을 선택하지 않습니다.</p>
        {mappings.map((m,i)=><div className="file-mapping" key={i}><input aria-label={`원본 음악 폴더 ${i+1}`} value={m.root} maxLength={2000} placeholder="D:\Music 또는 \\NAS\music" onChange={e=>{invalidate();setMappings(mappings.map((v,j)=>i===j?{...v,root:e.target.value}:v));}}/><select aria-label={`연결할 라이브러리 ${i+1}`} value={m.library_id} onChange={e=>{invalidate();setMappings(mappings.map((v,j)=>i===j?{...v,library_id:e.target.value}:v));}}>{libraries.map(l=><option key={l.id} value={l.id}>{l.name}</option>)}</select><button aria-label={`경로 연결 ${i+1} 삭제`} onClick={()=>{invalidate();setMappings(mappings.filter((_,j)=>i!==j));}}>삭제</button></div>)}
        <div className="row"><button disabled={!libraries.length||mappings.length>=32} onClick={()=>{invalidate();setMappings([...mappings,{library_id:libraries[0].id,root:''}]);}}>절대 경로 연결 추가</button><button className="primary" disabled={!file} onClick={()=>void loadPreview()}>경로 연결 미리보기</button></div>
      </fieldset>
      {preview&&<>
        <p role="status">{preview.total.toLocaleString()}항목 · 자동 연결 {preview.matched.toLocaleString()} · 원본 사용 불가 {preview.unavailable} · 미선택 {omitted} · {preview.encoding}</p>
        <fieldset disabled={locked}><legend>가져올 곡 확인</legend>
          <label>새 목록 이름<input value={name} maxLength={200} onChange={e=>setName(e.target.value)}/></label>
          <ListPagination offset={offset} total={preview.total} change={movePage}/>
          <ol className="file-preview" start={offset+1}>{preview.items.slice(offset,offset+100).map((row,j)=>{const index=offset+j,value=choices[index],asset=value?(extras[value]||preview.assets[value]):null;
            return <li key={index}><div><strong>{states[row.status]||row.status}</strong> · 파일 {row.line}행{row.match==='case_insensitive'&&' · 대소문자 무시 연결'}<p className="file-path">{row.source}</p>{row.label&&<p className="small">{row.label}</p>}</div>
              <select aria-label={`${index+1}번째 항목 연결`} value={value||''} onChange={e=>choose(index,e.target.value||null)}><option value="">제외 / 곡 미선택</option>{[...new Set([...row.candidates,...(value?[value]:[])])].map(id=>{const a=extras[id]||preview.assets[id];return <option key={id} value={id}>{a.title||a.path}{!a.available?' · 원본 사용 불가':''} · {a.path}</option>;})}</select>
              {asset&&<p className="small file-path">선택: {asset.title||asset.path} · {asset.path}</p>}
              {row.candidate_count>20&&<p className="small">후보 {row.candidate_count}개 중 20개 표시. 곡 검색으로 직접 고를 수 있습니다.</p>}
              <button onClick={()=>{setResolveRow(index);setQuery('');setResults([]);}}>곡 검색으로 연결</button>
              {resolveRow===index&&<div className="file-resolve"><label>{index+1}번째 항목에 연결할 Core 곡 검색<input value={query} onChange={e=>setQuery(e.target.value)} placeholder="제목·아티스트·경로 검색"/></label><button onClick={()=>setResolveRow(null)}>검색 닫기</button><p className="small" role="status">{searching?'검색 중':query.trim()?`${results.length}개 표시 · 최대 25개`:'검색어를 입력하세요.'}</p>{results.map(t=><button className="file-search-result" key={t.id} onClick={()=>{setExtras(old=>({...old,[t.id]:{id:t.id,library_id:t.library_id,path:t.path,available:t.available,title:display(t.metadata.title)}}));choose(index,t.id);setResolveRow(null);}}>{display(t.metadata.title)} · {display(t.metadata.artist)}{!t.available?' · 원본 사용 불가':''}<span className="file-path">{t.path}</span></button>)}</div>}
            </li>;})}</ol>
          <ListPagination offset={offset} total={preview.total} change={movePage}/>
          {omitted>0&&<label><input type="checkbox" checked={skip} onChange={e=>setSkip(e.target.checked)}/> 선택하지 않은 {omitted}개 항목을 제외하고 가져오기</label>}
        </fieldset>
        {pending.current&&<p className="small">저장 응답을 확인하지 못했습니다. 같은 요청을 다시 보내 결과를 확인하세요. 새 목록을 중복 생성하지 않습니다.</p>}
        <button className="primary" disabled={busy||!name.trim()||omitted===choices.length||(omitted>0&&!skip)} onClick={()=>void save()}>{pending.current?'같은 저장 요청 다시 보내기':'새 재생목록으로 가져오기'}</button>
      </>}
    </>}
  </section>;
}
