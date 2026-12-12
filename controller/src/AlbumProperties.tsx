import {useCallback,useEffect,useRef,useState} from 'react';
import {X,FolderOpen,ImagePlus,RotateCcw} from 'lucide-react';
import Artwork from './Artwork';
import {clearArtworkCache} from './artworkCache';
import InlinePreferences,{type InlinePreference} from './InlinePreferences';
import {connectionRequest,playerConnection,isDirectConnection} from './connectionBridge';
import {useBackAction} from './useBackAction';
import {display,duration} from './types';
import type {Api} from './playback/types';
import './albumProperties.css';
import AlbumEditionReview from './AlbumEditionReview';

type Properties={asset_id:string;release_id:string;metadata:Record<string,unknown>;file_tags:Record<string,unknown>;user_tags:Record<string,string[]>;user_tags_version:number;
 path:string;relative_path:string;size_bytes:number|null;added_at?:string;modified_at?:string;library_name:string;artwork_state:{hidden:boolean;version:number};custom_artwork:boolean;
 artwork_candidates:{filename:string;size_bytes:number}[];tracks:{id:string;title:unknown;path:string}[];total_tracks:number;album_size_bytes?:number;album_duration?:number};
const size=(v?:number|null)=>v==null?'—':`${(v/1024**2).toLocaleString(undefined,{maximumFractionDigits:2})} MiB`;
const date=(v:unknown)=>v&&Number.isFinite(Date.parse(String(v)))?new Date(String(v)).toLocaleString():'—';
const tagNames=[['title','곡 제목'],['artist','아티스트'],['album_artist','앨범 아티스트'],['album','앨범'],['year','연도'],['track_number','트랙 번호'],['disc_number','디스크 번호'],['genre','장르'],['composer','작곡가'],['label','출판사'],['bpm','BPM'],['musicbrainz_recording_id','MusicBrainz Recording ID'],['musicbrainz_release_id','MusicBrainz Release ID']];
export default function AlbumProperties({api,assetId,label,close,initial='properties',changed,albumId}:{api:Api;assetId:string;label:string;close:()=>void;initial?:'properties'|'tags'|'artwork';changed?:()=>void;albumId?:string}){
 const direct=isDirectConnection(),localFiles=playerConnection?.kind==='files';
 const panel=useRef<HTMLDialogElement>(null),[tab,setTab]=useState<'properties'|'tags'|'artwork'|'editions'>(initial==='artwork'&&direct?'properties':initial),[selected,setSelected]=useState(assetId),[value,setValue]=useState<Properties|null>(null),[tracks,setTracks]=useState<Properties['tracks']>([]),[preference,setPreference]=useState<InlinePreference|null>(null);
 const [busy,setBusy]=useState(false),[error,setError]=useState(''),[notice,setNotice]=useState(''),[tagText,setTagText]=useState(''),[file,setFile]=useState<File|null>(null),[candidate,setCandidate]=useState('');
 const [canReview,setCanReview]=useState(false),[reviewBusy,setReviewBusy]=useState(false);
 const locked=busy||reviewBusy;
 const requestClose=()=>{if(!locked)close();};
 useBackAction(true,requestClose,true);
 useEffect(()=>{setCanReview(false);if(direct)return;const abort=new AbortController();
  void api<{admin:boolean;capabilities?:{album_edition_review?:boolean}}>('/status','GET',undefined,{signal:abort.signal}).then(status=>{if(!abort.signal.aborted)setCanReview(status.admin&&status.capabilities?.album_edition_review===true);}).catch(()=>{});return()=>abort.abort();
 },[api,direct]);
 useEffect(()=>{const dialog=panel.current!,previous=document.activeElement;dialog.showModal();return()=>{dialog.close();if(previous instanceof HTMLElement&&previous.isConnected)previous.focus({preventScroll:true});};},[]);
 useEffect(()=>{const abort=new AbortController();setValue(null);setError('');setCandidate('');setFile(null);
  void api<Properties>(`/assets/${encodeURIComponent(selected)}/properties?album=true${albumId?'&release_id='+encodeURIComponent(albumId):''}`,'GET',undefined,{signal:abort.signal}).then(v=>{if(abort.signal.aborted)return;setValue(v);if(v.tracks.length)setTracks(v.tracks);setTagText(Object.entries(v.user_tags).map(([k,vs])=>`${k}: ${vs.join(', ')}`).join('\n'));
   void api<InlinePreference>(`/browse/albums/${encodeURIComponent(v.release_id)}/preferences`,'GET',undefined,{signal:abort.signal}).then(setPreference).catch(e=>{if(!abort.signal.aborted)setError(e.message);});
  }).catch(e=>{if(!abort.signal.aborted)setError(e.message);});return()=>abort.abort();
 },[api,selected,albumId]);
 async function action(work:()=>Promise<void>){if(busy)return;setBusy(true);setError('');setNotice('');try{await work();}catch(e){setError(e instanceof Error?e.message:'저장 실패');}finally{setBusy(false);}}
 const artworkChanged=useCallback(()=>{clearArtworkCache();window.dispatchEvent(new Event('music-core-artwork-changed'));changed?.();},[changed]);
 async function cover(reset=false){if(!value)return;
  let body:Record<string,unknown>={expected_version:value.artwork_state.version};
  if(reset)body.reset=true;else if(file){if(file.size>32*1024**2)throw Error('사진은 32MiB까지 지원합니다.');body.content_base64=await new Promise<string>((resolve,reject)=>{const reader=new FileReader();reader.onload=()=>resolve(String(reader.result).split(',')[1]);reader.onerror=()=>reject(Error('사진을 읽을 수 없습니다.'));reader.readAsDataURL(file);});}
  else if(candidate)body.filename=candidate;else throw Error('사진을 먼저 선택하세요.');
  const next=await api<{hidden:boolean;version:number;custom_artwork:boolean}>(`/assets/${encodeURIComponent(value.asset_id)}/artwork-override`,'PUT',body);
  setValue(v=>v?{...v,artwork_state:{hidden:next.hidden,version:next.version},custom_artwork:next.custom_artwork}:v);setFile(null);setCandidate('');artworkChanged();setNotice(reset?'기본 커버로 복원했습니다.':'이 앨범의 모든 곡에 커버를 적용했습니다.');
 }
 async function saveTags(){if(!value)return;const values:Record<string,string[]>={};for(const line of tagText.split('\n').filter(l=>l.trim())){const i=line.indexOf(':');if(i<1)throw Error('사용자 태그는 이름: 값1, 값2 형식으로 입력하세요.');const key=line.slice(0,i).trim();if(Object.hasOwn(values,key))throw Error('같은 태그 이름은 한 줄에 모아주세요.');Object.defineProperty(values,key,{value:line.slice(i+1).split(',').map(v=>v.trim()).filter(Boolean),enumerable:true});}
  const next=await api<{version:number}>(`/assets/${encodeURIComponent(value.asset_id)}/user-tags`,'PUT',{values,expected_version:value.user_tags_version});setValue({...value,user_tags:values,user_tags_version:next.version});changed?.();setNotice('선택한 곡의 사용자 태그를 저장했습니다.');
 }
 async function reveal(mapping=false){const location=await api(`/assets/${encodeURIComponent(value?.asset_id||selected)}/file-location`);const result=await connectionRequest<{mapping_required?:boolean;cancelled?:boolean}>(mapping?'file-mapping':'file-reveal',location);
  if(result.mapping_required)setNotice('이 PC에서 서버의 음악 폴더를 찾지 못했습니다. 파일 위치 연결을 설정하세요.');else if(!result.cancelled)setNotice(mapping?'파일 위치를 연결했습니다.':'원본 파일 위치를 열었습니다.');
 }
 const m=value?.metadata||{},details=[['저장소',value?.library_name],['형식',display(m.codec)],['파일 크기',size(value?.size_bytes)],['재생 시간',duration(m.duration)],['채널',display(m.channels)],['샘플레이트',m.sample_rate?`${Number(m.sample_rate).toLocaleString()} Hz`:'—'],['비트 깊이',m.bit_depth?`${m.bit_depth} bit`:'—'],['비트레이트',m.bitrate?`${Number(m.bitrate).toLocaleString()} bps`:'—'],['인코딩 도구',display(value?.file_tags?.ENCODER||value?.file_tags?.encoder||value?.file_tags?.TSSE)],['추가일',date(value?.added_at)],['수정일',date(value?.modified_at)],['최근 재생',date(m.total_last_played)],['재생 횟수',display(m.total_play_count)],['트랙 수',display(value?.total_tracks)],['앨범 전체 크기',size(value?.album_size_bytes)],['앨범 재생 시간',duration(value?.album_duration)]];
 return <dialog ref={panel} className="album-properties" aria-labelledby="album-properties-title" onCancel={e=>{e.preventDefault();requestClose();}} onClick={e=>e.stopPropagation()} onContextMenu={e=>e.stopPropagation()}>
  <header><div><small>앨범 속성</small><h2 id="album-properties-title">{label}</h2></div><button className="icon-button" aria-label="속성 닫기" disabled={locked} onClick={requestClose}><X size={22}/></button></header>
  <nav aria-label="속성 탭">{([['properties','속성'],['tags','태그'],['artwork','아트워크'],['editions','앨범 연결']] as const).filter(([id])=>(id!=='artwork'||!direct)&&(id!=='editions'||canReview)).map(([id,name])=><button key={id} aria-pressed={tab===id} disabled={locked} onClick={()=>setTab(id)}>{name}</button>)}</nav>
  {error&&<p className="error" role="alert">{error}</p>}{notice&&<p role="status">{notice}</p>}
  {!value?<p role="status">불러오는 중…</p>:<>
   <div className="album-property-summary"><Artwork assetId={selected} label={label}/><div><strong>{display(m.album)}</strong><p>{display(m.album_artist)||display(m.artist)}</p>{preference&&!reviewBusy&&<InlinePreferences api={api} path={`/browse/albums/${encodeURIComponent(value.release_id)}/preferences`} value={preference} label={label} changed={v=>{setPreference(v);changed?.();}}/>}</div></div>
   <label className="property-track">파일<select disabled={locked} value={value.asset_id} onChange={e=>setSelected(e.target.value)}>{(tracks.length?tracks:[{id:value.asset_id,title:m.title,path:value.relative_path}]).map(t=><option key={t.id} value={t.id}>{display(t.title)} · {t.path.split(/[\\/]/).pop()}</option>)}</select></label>
   {tab==='editions'&&canReview&&<AlbumEditionReview key={selected} api={api} assetId={selected} busyChanged={setReviewBusy} changed={()=>{changed?.();artworkChanged();window.dispatchEvent(new Event('music-core-album-preferences-changed'));close();}}/>}
   {tab==='properties'&&<><dl className="album-property-fields">{details.map(([key,text])=><div key={key}><dt>{key}</dt><dd>{text||'—'}</dd></div>)}</dl><label className="property-path">원본 위치<input readOnly value={value.path}/></label>{window.MusicCoreHost&&(!direct||localFiles)&&<div className="property-buttons"><button disabled={busy} onClick={()=>void action(()=>reveal())}><FolderOpen size={16}/>파일 위치 보기</button>{!localFiles&&<button disabled={busy} onClick={()=>void action(()=>reveal(true))}>파일 위치 연결</button>}</div>}</>}
   {tab==='tags'&&<><dl className="album-property-fields">{tagNames.map(([field,name])=><div key={field}><dt>{name}</dt><dd>{display(m[field])||'—'}</dd></div>)}</dl><details><summary>원본 파일 태그</summary><dl className="album-property-fields raw-tags">{Object.entries(value.file_tags).map(([k,v])=><div key={k}><dt>{k}</dt><dd>{display(v)}</dd></div>)}</dl></details><label className="property-tags">사용자 태그<textarea aria-label="사용자 태그" value={tagText} onChange={e=>setTagText(e.target.value)} placeholder="분류: 라이브, 보컬"/></label><small>선택한 곡에 저장됩니다. 원본 파일 태그와 별도로 관리합니다.</small><div className="property-buttons"><button className="primary" disabled={busy} onClick={()=>void action(saveTags)}>사용자 태그 저장</button></div></>}
   {tab==='artwork'&&!direct&&<div className="property-artwork"><p>{value.custom_artwork?'수동 지정 커버':value.artwork_state.hidden?'커버 표시 꺼짐':'기본 커버'}</p><label>사진 파일 선택<input type="file" accept="image/jpeg,image/png,image/webp" disabled={busy} onChange={e=>{setFile(e.target.files?.[0]||null);setCandidate('');}}/></label>{value.artwork_candidates.length>0&&<label>같은 앨범 폴더의 사진<select aria-label="앨범 폴더 사진" value={candidate} disabled={busy} onChange={e=>{setCandidate(e.target.value);setFile(null);}}><option value="">사진 선택</option>{value.artwork_candidates.map(p=><option key={p.filename} value={p.filename}>{p.filename} · {size(p.size_bytes)}</option>)}</select></label>}<small>JPEG·PNG·WebP, 최대 32MiB. 현재 사용자에게 적용되며 음악 원본은 변경하지 않습니다.</small><div className="property-buttons"><button className="primary" disabled={busy||(!file&&!candidate)} onClick={()=>void action(()=>cover())}><ImagePlus size={16}/>커버 저장</button><button disabled={busy||!value.custom_artwork} onClick={()=>void action(()=>cover(true))}><RotateCcw size={16}/>기본 커버 복원</button></div></div>}
  </>}
 </dialog>;
}
