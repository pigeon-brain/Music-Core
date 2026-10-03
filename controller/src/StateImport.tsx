import {NativeEndpoint,nativeRequest} from './playback/NativeEndpoint';
import {connectionRequest} from './connectionBridge';
import {useEffect, useRef, useState} from 'react';
import {Music2, Server, Check, CircleCheck} from 'lucide-react';
import type {Api} from './playback/types';
import type {Library} from './types';
import './stateImport.css';

type ImportRow = {row:number; path:string; title:string; status:string; asset_path?:string; values:{favorite?:boolean;rating?:number;imported_play_count?:number;imported_last_played?:string};errors:string[]};
type Preview = {id:string;revision:string;source:string;fields:string[];status:string;summary:Record<string,number>;rows:ImportRow[];offset:number;row_total:number};
type ImportReceipt = {service:string;library_id:string;imported_at:string;applied:number;skipped:number;estimated_time?:boolean};
const statuses:Record<string,string>={matched:'연결됨',unmatched:'곡 없음',unmapped_root:'원본 폴더 확인',invalid:'값 오류',unavailable:'파일 사용 불가',ambiguous:'경로 중복',duplicate:'원본 항목 중복'};
const fieldNames:Record<string,string>={favorite:'좋아요',rating:'별점',count:'재생 횟수',last:'최근 재생 시각'};
export default function StateImport({api}:{api:Api}) {
  const life=useRef(new AbortController());
  const [nativeFile,setNativeFile]=useState<{name:string;content_base64:string}|null>(null);
  const [source,setSource]=useState('musicbee'),[libraries,setLibraries]=useState<Library[]>([]),[library,setLibrary]=useState(''),[root,setRoot]=useState('');
  const [admin,setAdmin]=useState(false),[configured,setConfigured]=useState(false),[useConfigured,setUseConfigured]=useState(false);
  const [url,setUrl]=useState(''),[username,setUsername]=useState(''),[password,setPassword]=useState(''),[sourceName,setSourceName]=useState('MusicBee');
  const [file,setFile]=useState<File|null>(null),[encoding,setEncoding]=useState('auto'),[delimiter,setDelimiter]=useState('auto'),[scale,setScale]=useState(5),[dateFormat,setDateFormat]=useState('dmy'),[offset,setOffset]=useState(-new Date().getTimezoneOffset());
  const [preview,setPreview]=useState<Preview|null>(null),[busy,setBusy]=useState(false),[error,setError]=useState(''),[result,setResult]=useState(''),[skip,setSkip]=useState(false),[show,setShow]=useState('all');
  const [musicbeeDirect,setMusicbeeDirect]=useState(false),[helperNeeded,setHelperNeeded]=useState(false);
  const [receipts,setReceipts]=useState<ImportReceipt[]>([]);
  async function refreshReceipts(){const value=await api<{items:ImportReceipt[]}>('/imports/status','GET',undefined,{signal:life.current.signal});if(!life.current.signal.aborted)setReceipts(value.items);}
  useEffect(()=>{void refreshReceipts().catch(()=>{});},[api]);
  function completion(service:string){const receipt=receipts.find(row=>row.service===service&&row.library_id===library);return receipt?<small className="import-completed"><CircleCheck size={15}/><span>{receipt.estimated_time?'이전 불러오기':'마지막 불러오기'}: <time dateTime={receipt.imported_at}>{new Date(receipt.imported_at).toLocaleString()}</time> · {receipt.applied.toLocaleString()}곡{receipt.skipped?` · ${receipt.skipped.toLocaleString()}곡 제외`:''}</span></small>:<small className="import-not-imported">아직 불러오지 않음</small>;}
  const registered=libraries.find(item=>item.id===library)?.kind==='navidrome';
  const selectableLibraries=source==='musicbee'?libraries.filter(item=>item.kind!=='navidrome'):libraries;
  const navidromeAvailable=admin||configured||libraries.some(item=>item.kind==='navidrome');
  useEffect(()=>{const abort=new AbortController();life.current=abort;void Promise.all([api<Library[]>('/libraries','GET',undefined,{signal:abort.signal}),api<{admin:boolean;navidrome_configured:boolean;navidrome_url:string}>('/import-options','GET',undefined,{signal:abort.signal})]).then(([list,status])=>{if(abort.signal.aborted)return;setLibraries(list);const folder=list.find(item=>item.kind!=='navidrome');const remote=list.find(item=>item.kind==='navidrome');setLibrary((folder||remote)?.id||'');setSource(folder?'musicbee':remote?'navidrome':'musicbee');setAdmin(status.admin);setConfigured(status.navidrome_configured);setUseConfigured(status.admin&&(folder?status.navidrome_configured:!!remote));if(!status.admin)setUrl(status.navidrome_url);}).catch(e=>{if(!abort.signal.aborted)setError(e.message);});return()=>abort.abort();},[api]);
  useEffect(()=>{let active=true;if(window.MusicCoreHost)void connectionRequest<{supported:boolean}>('musicbee-status').then(value=>{if(active)setMusicbeeDirect(value.supported);}).catch(()=>{});return()=>{active=false;};},[]);
  function chooseSource(next:string){setSource(next);setPreview(null);setResult('');if(next==='musicbee'&&registered)setLibrary(libraries.find(item=>item.kind!=='navidrome')?.id||'');if(next==='navidrome'&&!admin&&!configured&&!registered)setLibrary(libraries.find(item=>item.kind==='navidrome')?.id||'');}
  async function run(work:()=>Promise<void>){if(busy)return;setBusy(true);setError('');try{await work();}catch(e){setError(e instanceof Error?e.message:'가져오기에 실패했습니다.');}finally{setBusy(false);}}
  async function merge(value:Preview,exclude=false){
    const applied=await api<{applied:number;skipped:number}>(`/imports/${value.id}/apply`,'POST',{revision:value.revision,skip_unmatched:exclude},{signal:life.current.signal});
    setResult(`${applied.applied.toLocaleString()}곡의 기록을 병합했습니다.${applied.skipped?` ${applied.skipped}곡 제외.`:''} 원본 서비스에 연결을 유지하지 않습니다.`);
    setPreview({...value,status:'applied'});
    window.dispatchEvent(new Event('music-core-records-imported'));
    await refreshReceipts();
  }
  async function receive(value:Preview,automatic=false){setPreview(value);setSkip(false);setShow('all');if(automatic&&value.summary.matched&&value.summary.skipped===0)await merge(value);}
  async function readService(next:string){chooseSource(next);setError('');setHelperNeeded(false);
    const target=next==='musicbee'?libraries.find(item=>item.id===library&&item.kind!=='navidrome')||libraries.find(item=>item.kind!=='navidrome'):libraries.find(item=>item.id===library)||libraries[0];
    if(!target){setError('먼저 음악 저장소를 추가하고 스캔하세요.');return;}setLibrary(target.id);setRoot('');setResult('');
    if(next==='musicbee'&&musicbeeDirect)await run(async()=>{
      let document:{name:string;content_base64:string;auto_match:boolean};
      try{document=await connectionRequest('musicbee-read');}catch(e){setHelperNeeded(true);throw e;}
      await receive(await api<Preview>('/imports/musicbee/preview','POST',{library_id:target.id,source_root:'',auto_match:true,content_base64:document.content_base64,source_name:'MusicBee'},{signal:life.current.signal}),true);
    });
    else if(next==='navidrome'&&admin&&(configured||target.kind==='navidrome'))await run(async()=>{
      setUseConfigured(true);await receive(await api<Preview>('/imports/navidrome/preview','POST',{library_id:target.id,configured:true},{signal:life.current.signal}),true);
    });
  }
  async function installHelper(){await run(async()=>{const value=await connectionRequest<{restartRequired:boolean}>('musicbee-install');setResult(value.restartRequired?'도우미가 설치됐습니다. MusicBee를 실행한 뒤 불러오기를 누르세요.':'도우미가 설치됐고 MusicBee를 다시 실행했습니다. 라이브러리가 열린 뒤 불러오기를 누르세요.');setHelperNeeded(false);});}
  async function chooseNative(){await run(async()=>{const caps=await nativeRequest<{state_import_documents?:boolean}>('capabilities',undefined,life.current.signal);if(!caps.state_import_documents)throw new Error('XML·CSV 가져오기를 지원하는 APK로 업데이트하세요.');const value=await nativeRequest<{cancelled?:boolean;name:string;content_base64:string}>('document-import',undefined,life.current.signal,600000);if(!value.cancelled){setNativeFile(value);setFile(null);setPreview(null);setResult('');}});}
  async function makePreview(){setPreview(null);setResult('');setSkip(false);setShow('all');
    const common={library_id:library,source_root:registered?'':root.trim()};
    if(source==='musicbee'){
      if(!file&&!nativeFile)throw new Error('MusicBee 내보내기 파일을 선택하세요.');
      if(file&&file.size>16*1024*1024)throw new Error('파일은 16MiB까지 지원합니다.');
      const content=nativeFile?.content_base64||await new Promise<string>((resolve,reject)=>{const reader=new FileReader();reader.onload=()=>resolve(String(reader.result).split(',')[1]);reader.onerror=()=>reject(new Error('파일을 읽을 수 없습니다.'));reader.readAsDataURL(file!);});
      await receive(await api<Preview>('/imports/musicbee/preview','POST',{...common,auto_match:!root.trim(),content_base64:content,source_name:sourceName,encoding,delimiter,rating_scale:scale,date_format:dateFormat,utc_offset_minutes:offset},{signal:life.current.signal}),true);
    }else{
      const value=await api<Preview>('/imports/navidrome/preview','POST',{...common,configured:useConfigured,url:registered?'':url,username,password},{signal:life.current.signal});setPassword('');await receive(value,true);
    }
  }
  async function page(next:number,filter=show){if(!preview)return;const value=await api<Preview>(`/imports/${preview.id}?offset=${next}&show=${filter}`);setPreview(value);setShow(filter);}
  return <section className="settings-card state-import"><h2>기존 기록 불러오기</h2>
    <p>좋아요·별점·들은 횟수를 한 번 읽어 현재 기록과 병합합니다. Core에서 직접 정한 좋아요·별점은 유지하고, 기록이 없는 곡은 그대로 둡니다. 이후 원본 서비스와 자동 동기화하지 않습니다.</p>
    <div className="import-services" role="group" aria-label="기록 원본 선택"><button type="button" aria-pressed={source==='musicbee'} disabled={busy||!libraries.length} onClick={()=>chooseSource('musicbee')}><Music2 size={24}/><span><strong>MusicBee</strong><small>{musicbeeDirect?'이 컴퓨터의 MusicBee':'XML·CSV 파일'}</small>{completion('musicbee')}</span>{source==='musicbee'&&<Check size={19}/>}</button><button type="button" aria-pressed={source==='navidrome'} disabled={busy||!libraries.length||!navidromeAvailable} onClick={()=>chooseSource('navidrome')}><Server size={24}/><span><strong>Navidrome</strong><small>{admin&&configured?'등록된 계정':'계정 기록'}</small>{completion('navidrome')}</span>{source==='navidrome'&&<Check size={19}/>}</button></div>
    {(source==='musicbee'&&musicbeeDirect||source==='navidrome'&&admin&&useConfigured)&&<button className="primary import-start" disabled={busy||!libraries.length} onClick={()=>void readService(source)}>{busy?'불러오는 중…':'불러오기'}</button>}
    {busy&&<p role="status">기록을 읽고 병합하는 중…</p>}
    {helperNeeded&&<div className="settings-notice"><p>MusicBee 직접 읽기에는 읽기 전용 도우미가 한 번 필요합니다. 설치하면 MusicBee를 정상 종료 후 다시 실행합니다.</p><button disabled={busy} onClick={()=>void installHelper()}>MusicBee 도우미 설치</button></div>}
    <form onSubmit={e=>{e.preventDefault();void run(makePreview);}}><fieldset disabled={busy} onChange={()=>{setPreview(null);setResult('');}}>
      <details className="import-help" open={!musicbeeDirect&&source==='musicbee'||source==='navidrome'&&!useConfigured}><summary>다른 저장소·파일에서 불러오기</summary>
      <div className="import-fields">
      <label>Core 저장소<select value={library} onChange={e=>{const id=e.target.value;setLibrary(id);setUseConfigured(admin&&(libraries.find(item=>item.id===id)?.kind==='navidrome'||configured));setPreview(null);}} required><option value="">선택</option>{selectableLibraries.map(item=><option key={item.id} value={item.id}>{item.name}</option>)}</select></label>
      {!registered&&<label className="import-wide">원본의 음악 최상위 폴더<input value={root} onChange={e=>{setRoot(e.target.value);setPreview(null);}} placeholder="예: D:\Music 또는 /music"/><small>원본 경로 D:\Music\Artist\song.flac과 Core 경로 Artist/song.flac을 연결하려면 D:\Music을 입력합니다. 원본이 상대 경로이면 비워 두세요.</small></label>}{registered&&<p className="settings-note import-wide">이 저장소는 등록된 Navidrome 서버의 곡 ID로 연결합니다. 원본 폴더 경로는 필요하지 않습니다.</p>}</div>
      {source==='musicbee'?<>
        <div className="import-file">{NativeEndpoint.present()?<><button type="button" onClick={()=>void chooseNative()}>XML·CSV 파일 선택</button><span>{nativeFile?.name||'선택한 파일 없음'}</span></>:<label>내보낸 XML·CSV 파일<input type="file" accept=".xml,.csv,.tsv,.txt" onChange={e=>{setFile(e.target.files?.[0]||null);setNativeFile(null);setPreview(null);}} required/></label>}</div>
        <details className="import-help"><summary>MusicBee에서 내보내기</summary><ol><li>환경 설정 → 라이브러리에서 iTunes 호환 XML 내보내기를 설정한 뒤 MusicBee를 종료해 파일을 갱신합니다. 버전에 따라 메뉴 이름은 다를 수 있습니다.</li><li>XML의 별점(100점 척도)·재생 횟수·최근 재생 시각을 읽습니다. XML에 좋아요가 없으면 좋아요는 변경하지 않습니다.</li><li>좋아요까지 가져오려면 Additional Tagging &amp; Reporting Tools의 Library Reports에서 File Path, Title, Love, Rating, Play Count, Last Played 열을 CSV로 내보내세요. 아래에서 실제 별점 척도와 날짜 형식을 선택합니다.</li></ol><p>.mbl 데이터베이스는 지원하지 않습니다. XML·CSV 안의 경로는 곡 대조에만 사용합니다.</p></details>
        <details className="import-help"><summary>파일 해석 설정</summary><div className="import-fields">
          <label>기록 이름<input value={sourceName} onChange={e=>setSourceName(e.target.value)} required maxLength={100}/><small>같은 MusicBee 라이브러리를 다시 가져올 때 같은 이름을 쓰세요.</small></label>
          <label>문자 인코딩<select value={encoding} onChange={e=>setEncoding(e.target.value)}><option value="auto">자동 (UTF-8·UTF-16 BOM)</option><option value="cp949">한국어 CP949</option><option value="shift_jis">일본어 Shift JIS</option><option value="utf-16">UTF-16</option></select></label>
          <label>CSV 구분자<select value={delimiter} onChange={e=>setDelimiter(e.target.value)}><option value="auto">자동</option><option value="comma">쉼표</option><option value="tab">탭</option><option value="semicolon">세미콜론</option></select></label>
          <label>CSV 별점 척도<select value={scale} onChange={e=>setScale(Number(e.target.value))}><option value={5}>0~5점</option><option value={100}>0~100점</option></select></label>
          <label>CSV 날짜 형식<select value={dateFormat} onChange={e=>setDateFormat(e.target.value)}><option value="dmy">일/월/년 시:분</option><option value="mdy">월/일/년 시:분</option><option value="ymd">년-월-일 시:분</option></select><small>ISO 8601은 자동 인식합니다.</small></label>
          <label>시간대 (UTC와 차이, 분)<input type="number" min={-720} max={840} value={offset} onChange={e=>setOffset(Number(e.target.value))}/><small>한국 +540. 시간대가 없는 CSV 날짜에 적용합니다.</small></label>
        </div></details>
      </>:<><div className="import-fields">{(configured||registered)&&admin&&<label className="import-wide import-check"><input type="checkbox" checked={useConfigured} onChange={e=>{setUseConfigured(e.target.checked);setPreview(null);}}/>{registered?'저장소에 등록한 계정 사용':'서버 관리에 등록한 Navidrome 계정 사용'}</label>}
        {!useConfigured&&<>{!registered&&<label className="import-wide">Navidrome 주소<input type="url" readOnly={!admin} value={url} onChange={e=>setUrl(e.target.value)} placeholder="https://music.example.org" required/><small>HTTPS를 권장합니다. HTTP는 신뢰하는 내부망에서 사용하세요.</small></label>}<label>Navidrome 사용자 이름<input autoComplete="off" value={username} onChange={e=>setUsername(e.target.value)} required/></label><label>Navidrome 비밀번호<input type="password" autoComplete="off" value={password} onChange={e=>setPassword(e.target.value)} required/></label></>}
        </div><p className="settings-note">로그인한 Navidrome 사용자의 기록을 현재 Core 사용자에게 가져옵니다. 입력한 비밀번호는 저장하지 않습니다.</p></>}
      <button className="primary" type="submit" disabled={!library}>{busy?'확인 중…':'불러오기'}</button></details>
    </fieldset></form>
    {error&&<p className="error" role="alert">{error}</p>}{result&&<p className="import-success" role="status">{result}</p>}
    {preview&&<div className="import-preview"><h3>{preview.source} 병합 결과{preview.status!=='applied'?' 확인':''}</h3><p>불러온 항목: {preview.fields.map(f=>fieldNames[f]).join(' · ')}</p>{!preview.fields.includes('favorite')&&<p className="settings-notice">이 파일에는 좋아요 항목이 없습니다. 기존 좋아요를 유지합니다.</p>}
      <div className="import-counts">{[['전체',preview.summary.total],['연결됨',preview.summary.matched],['제외',preview.summary.skipped],['좋아요',preview.summary.favorites],['별점 있음',preview.summary.rated],['들은 곡',preview.summary.played_tracks]].map(([label,value])=><div key={label}><strong>{Number(value).toLocaleString()}</strong><span>{label}</span></div>)}</div>
      {preview.status!=='applied'&&<div className="import-pending" role="status"><strong>아직 기록에 반영되지 않았습니다.</strong><p>연결이 확인된 {preview.summary.matched.toLocaleString()}곡만 병합합니다.</p>
        {preview.summary.skipped>0&&<label className="import-check"><input type="checkbox" checked={skip} disabled={busy} onChange={e=>setSkip(e.target.checked)}/>연결되지 않은 {preview.summary.skipped.toLocaleString()}곡을 제외합니다.</label>}
        <button className="primary" disabled={busy||!preview.summary.matched||(preview.summary.skipped>0&&!skip)} onClick={()=>void run(()=>merge(preview,skip))}>{preview.summary.matched.toLocaleString()}곡 기록 병합</button></div>}
      <p>MusicBee와 Navidrome의 좋아요는 합집합으로 가져옵니다. 서비스별 재생 횟수를 합산하고 Core에서 들은 횟수도 더합니다. 별점은 원본 중 가장 큰 값을 사용하며 Core에서 직접 바꾼 좋아요·별점이 우선합니다.</p>
      <p className="settings-note">같은 서비스를 다시 불러오면 저장된 횟수를 갱신하며 다시 더하지 않습니다. 같은 서비스의 중복 내보내기는 큰 값을 사용합니다. 원본의 빈 기록으로 기존 기록을 지우지 않습니다.</p>
      <div className="import-pagination"><label>표시<select value={show} disabled={busy} onChange={e=>void run(()=>page(0,e.target.value))}><option value="all">모든 결과</option><option value="skipped">제외된 곡</option></select></label><span>{preview.row_total?preview.offset+1:0}–{Math.min(preview.offset+50,preview.row_total)} / {preview.row_total}</span><button disabled={busy||preview.offset===0} onClick={()=>void run(()=>page(Math.max(0,preview.offset-50)))}>이전</button><button disabled={busy||preview.offset+50>=preview.row_total} onClick={()=>void run(()=>page(preview.offset+50))}>다음</button></div>
      <div className="import-table-scroll"><table><thead><tr><th>곡·경로</th><th>결과</th><th>좋아요</th><th>별점</th><th>재생</th><th>최근 재생</th></tr></thead><tbody>{preview.rows.map(row=><tr key={row.row}><td><strong>{row.title||row.path}</strong><small>{row.path}</small>{row.errors.length>0&&<small className="error">{row.errors.join(' · ')}</small>}</td><td>{statuses[row.status]||row.status}</td><td>{row.values.favorite===undefined?'—':row.values.favorite?'♥':'—'}</td><td>{row.values.rating??'—'}</td><td>{row.values.imported_play_count??'—'}</td><td>{row.values.imported_last_played?new Date(row.values.imported_last_played).toLocaleString():'—'}</td></tr>)}</tbody></table></div>
      {preview.status==='applied'&&<p className="import-success"><CircleCheck size={16}/> 병합 완료</p>}
    </div>}
  </section>;
}
