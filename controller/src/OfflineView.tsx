import TrackRetention from './TrackRetention';
import {useBackAction} from './useBackAction';
import ListPagination, {usePageSize} from './ListPagination';
import {pageOffset} from './listPage';
import {useEffect, useMemo, useState} from 'react';
import {Play, Pause, SkipBack, SkipForward, RefreshCw, Trash2} from 'lucide-react';
import {nativeRequest} from './playback/NativeEndpoint';
import {display, duration, type Track} from './types';
import Artwork from './Artwork';
import {LyricsContent} from './TrackExtras';
import {decodeLyrics, type Lyrics} from './lyricsWindow';
import OfflinePlaylistEditor from './OfflinePlaylistEditor';
import StreamCacheSettings,{type StreamCache} from './StreamCacheSettings';
import {isDirectConnection} from './connectionBridge';
import {useScreenAwake} from './playback/useScreenAwake';
import {formatMiB as bytes,formatStorageSize} from './offlineStorageSize';

type SavedTrack = Track & {sha256:string;offline_media_id?:string;preferences:{favorite:boolean;rating:number;version:number};pending_preferences?:{favorite?:boolean;rating?:number}};
type Plan = {retry_available?:boolean;kind?:'STATIC'|'SMART';editable?:boolean;draft_status?:string;id:string;name:string;status:string;error:string|null;count:number;downloaded:number;missing_files?:number;playable_count?:number;playback_count?:number;updating_snapshot?:boolean;bytes:number;automatic:boolean;unavailable:number;next_retry_at?:number;
  remove_blocked?:boolean;storage?:{stored_bytes:number;shared_bytes:number;reclaimable_bytes:number;clears_resume:boolean}};
type Output = {active:boolean;index?:number;track?:SavedTrack;count?:number;playing?:boolean;position?:number;repeat_mode?:string;shuffled?:boolean;error?:string};
type Snapshot = {capabilities?:{offline_plan_retry?:boolean;offline_track_retention?:boolean};stream_cache?:StreamCache;plans:Plan[];used_bytes:number;max_bytes:number;trim_audio_bytes?:number;extras_bytes?:number;extras_limit_bytes?:number;wifi_only:boolean;waiting_for_unmetered?:boolean;downloads_paused?:boolean;system_resume_enabled?:boolean;cached_tracks:number;outbox:{id:string;asset_id:string;kind:string;status:string;error?:string}[];playback?:Output;resume?:{track:SavedTrack;count:number;index:number;position:number;available:boolean}|null};
const statuses:Record<string,string>={pending:'대기',updating:'다운로드 중',ready:'저장 완료',error:'확인 필요',retry_wait:'재시도 대기',blocked:'확인 필요',auth_required:'인증 확인 필요'};
const call=<T,>(action:string,body:Record<string,unknown>={})=>nativeRequest<T>('offline',{action,...body});
const emptyLyrics: Lyrics = {source:null,synced:false,text:'',lines:[]};

function SavedExtras({track,position,seek}:{track:SavedTrack;position?:number;seek?:(seconds:number)=>void}) {
  type Extras={artwork:{status:string;url?:string;error?:string};lyrics:{status:string;value?:unknown;error?:string}};
  const [data,setData]=useState<Extras|null>(null),[error,setError]=useState('');
  useEffect(()=>{
    let active=true;let timer:ReturnType<typeof setTimeout>;setData(null);setError('');
    const poll=async()=>{try {const result=await call<Extras>('extras',{asset_id:track.id,revision:track.sha256});if(active){setData(result);setError('');}}
      catch(e){if(active)setError(e instanceof Error?e.message:'저장 자료 읽기 실패');}
      finally {if(active)timer=setTimeout(poll,5000);}};
    void poll();return()=>{active=false;clearTimeout(timer);};
  },[track.id,track.sha256]);
  const labels:Record<string,string>={pending:'아직 저장되지 않았습니다. 연결 후 갱신하세요.',error:'저장하지 못했습니다. 연결·저장 공간을 확인하고 갱신하세요.',evicted:'저장 공간 정리로 삭제됐습니다. 연결 후 갱신하세요.',empty:'등록된 자료 없음'};
  const stored = data?.lyrics;
  const lyrics = useMemo(() => decodeLyrics(stored?.value), [stored?.value]);
  let lyricsError = error;
  if (!lyricsError && stored && !lyrics && stored.status !== 'empty') {
    lyricsError = stored.value != null || stored.status === 'ready'
      ? '저장된 가사 형식을 읽을 수 없습니다.' : labels[stored.status];
  }
  return <div className="saved-extras">
    <Artwork localUrl={data?.artwork.url} label={`${display(track.metadata.album)} 커버`} className="saved-cover"/>
    {data&&data.artwork.status!=='ready'&&<p className="small muted">커버: {labels[data.artwork.status]}</p>}
    {(data?.artwork.error||data?.lyrics.error)&&<p className="small muted">커버·가사 갱신 실패 · 기존 저장 자료를 표시합니다. 연결 후 갱신하세요.</p>}
    <LyricsContent value={lyrics??(stored?.status==='empty'?emptyLyrics:null)} error={lyricsError} position={position} seek={seek}/>
  </div>;
}

export default function OfflineView({back}:{back?:()=>void}) {
  const direct=isDirectConnection();
  const [editor,setEditor]=useState<{id:string|null;kind?:'STATIC'|'SMART'}|null>(null);
  const [data,setData]=useState<Snapshot|null>(null),[error,setError]=useState(''),[busy,setBusy]=useState(false);
  const [plan,setPlan]=useState<Plan|null>(null),[tracks,setTracks]=useState<SavedTrack[]>([]);
  const [pageSize,setPageSize]=usePageSize();
  const [requestedOffset,setRequestedOffset]=useState(0);
  const offset=pageOffset(requestedOffset,tracks.length,pageSize);
  const changePage=(value:number)=>{setRequestedOffset(value);window.scrollTo({top:0,behavior:'instant'});};
  useEffect(()=>setRequestedOffset(0),[plan?.id]);
  useBackAction(!!plan&&!editor,()=>{setPlan(null);setTracks([]);});
  const [limit,setLimit]=useState('2048'),[wifi,setWifi]=useState(true),[paused,setPaused]=useState(false),[systemResume,setSystemResume]=useState(true),[configured,setConfigured]=useState(false);
  useEffect(()=>{let stopped=false;let timer:ReturnType<typeof setTimeout>;
    const poll=async()=>{try{const snapshot=await call<Snapshot>('state');if(!stopped){setData(snapshot);if(!configured){setLimit(String(Math.round(snapshot.max_bytes/1024/1024)));setWifi(snapshot.wifi_only);setPaused(snapshot.downloads_paused??false);setSystemResume(snapshot.system_resume_enabled??true);setConfigured(true);}}}
      catch(e){if(!stopped)setError(e instanceof Error?e.message:'저장 상태를 읽지 못했습니다.');}
      finally{if(!stopped)timer=setTimeout(poll,2000);}};
    void poll();return()=>{stopped=true;clearTimeout(timer);};
  },[configured]);
  const refreshTracks=async(id:string)=>setTracks(await call<SavedTrack[]>('tracks',{plan_id:id}));
  async function run(work:()=>Promise<unknown>,reloadTracks=true) {setBusy(true);setError('');try{await work();setData(await call<Snapshot>('state'));if(plan&&reloadTracks)await refreshTracks(plan.id);}catch(e){setError(e instanceof Error?e.message:'처리 실패');}finally{setBusy(false);}}
  const playback=data?.playback;
  useScreenAwake(!!playback?.active&&!!playback.playing);
  const command=(action:string,values:Record<string,unknown>={})=>
    nativeRequest('offline-command',{action,...values});
  if(editor) return <OfflinePlaylistEditor planId={editor.id} newKind={editor.kind} close={()=>setEditor(null)}/>;
  return <section className="offline-view">
    {back&&<div className="row between"><h1>저장된 음악</h1><button onClick={back}>{direct?'음악 소스':'Core 연결'}</button></div>}
    <p className="muted">{direct?'이 기기에 원본 파일을 저장합니다. 선택한 음악 소스에 연결해 보관 목록을 갱신할 수 있습니다.':'이 기기에 원본 파일을 저장합니다. 보관 목록 자동 갱신은 Core에 연결됐을 때 실행됩니다.'}</p>
    {error&&<p className="error" role="alert">{error}</p>}
    {data&&<>
      {data.stream_cache&&<StreamCacheSettings key={data.stream_cache.scope} value={data.stream_cache} busy={busy}
        save={(max,prefetch)=>void run(()=>call('stream-cache-config',{max_bytes:max,prefetch}),false)}
        clear={()=>void run(()=>call('stream-cache-clear'),false)}/>}
      <div className="panel offline-settings"><strong>{bytes(data.used_bytes)} / {bytes(data.max_bytes)} · {data.cached_tracks}곡</strong>
        {data.extras_limit_bytes!==undefined&&<p className="small muted">커버·가사 {bytes(data.extras_bytes??0)} / {bytes(data.extras_limit_bytes)} · 전체 저장 한도에 포함</p>}
        <details className="offline-download-settings"><summary>저장 및 다운로드 설정</summary>
        <div className="row"><label>저장 한도 (MiB)<input type="number" min="50" max="102400" value={limit} onChange={e=>setLimit(e.target.value)}/></label>
          <label className="row"><input type="checkbox" checked={wifi} onChange={e=>setWifi(e.target.checked)}/>무제한 네트워크에서만 다운로드</label>
          <label className="row"><input type="checkbox" checked={paused} onChange={e=>setPaused(e.target.checked)}/>다운로드 일시정지</label>
          <label className="row"><input type="checkbox" checked={systemResume} onChange={e=>setSystemResume(e.target.checked)}/>시스템 재생 버튼으로 저장곡 이어 듣기</label>
          <button disabled={busy || !Number.isFinite(Number(limit)) || Number(limit)<50 || Number(limit)>102400} onClick={()=>void run(()=>call('config',{max_bytes:Math.round(Number(limit)*1024*1024),wifi_only:wifi,downloads_paused:paused,system_resume_enabled:systemResume}))}>설정 저장</button>
        </div>
        <div className="row"><button disabled={busy} onClick={()=>void run(()=>call('sync'))}><RefreshCw size={16}/>지금 갱신·동기화</button>
          <button disabled={busy} onClick={()=>void run(()=>call('trim'))}>보관하지 않는 캐시 정리</button></div>
        {data.trim_audio_bytes!==undefined&&<p className="small muted">정리 시 음원 약 {formatStorageSize(data.trim_audio_bytes)} 확보</p>}
        <small>Android가 데이터 사용량을 제한하지 않는 연결에서 다운로드합니다. 종량제 Wi-Fi는 제외됩니다. 일시정지는 파일 다운로드에 적용하며 좋아요·별점·재생 기록은 연결 시 동기화합니다. 절전 상태에서는 작업이 늦어질 수 있습니다.</small>
        <small>시스템 이어 듣기는 마지막으로 저장곡을 재생했을 때만 적용합니다. 재부팅·정보 조회만으로는 재생하지 않습니다. {direct?'스트리밍은 앱에서 재생하세요.':'Core 스트리밍은 앱에서 출력을 다시 연결하세요.'}</small>
        </details>
        {data.downloads_paused?<p role="status">다운로드 일시정지 중</p>:data.waiting_for_unmetered&&data.plans.some(p=>['pending','updating','retry_wait'].includes(p.status))&&<p role="status">비종량제 네트워크 연결을 기다리는 중입니다.</p>}
      </div>
      {!playback?.active&&data.resume&&<section className="panel" aria-label="저장곡 재생 복원">
        <h2>마지막 저장곡 재생</h2><p>{display(data.resume.track.metadata.title)} · {duration(data.resume.position)} · {data.resume.index+1}/{data.resume.count}곡</p>
        <div className="row"><button disabled={busy||!data.resume.available} onClick={()=>void run(()=>nativeRequest('offline-resume',{}))}><Play size={16}/>이어서 재생</button>
          <button disabled={busy} onClick={()=>void run(()=>call('forget-playback'))}>복원 기록 지우기</button></div>
        {!data.resume.available&&<p className="error">복원에 필요한 저장 파일이 없습니다. 보관 목록을 다시 다운로드하세요.</p>}
        <small>곡 순서·위치·반복·셔플을 복원합니다. 앱을 열기만 해서는 재생하지 않습니다. 복원용 원본은 기록을 지우거나 해당 목록의 보관을 해제할 때까지 유지됩니다.</small>
      </section>}
      <div className="row"><button disabled={busy} onClick={()=>setEditor({id:null})}>새 일반 재생목록</button><button disabled={busy} onClick={()=>setEditor({id:null,kind:"SMART"})}>새 스마트 재생목록</button></div>
      <div className="offline-plans">{data.plans.map(p=><article className="panel" key={p.id}>
        <div className="row between"><button className="track-name" onClick={()=>{setPlan(p);void run(()=>refreshTracks(p.id),false);}}><strong>{p.name}</strong><span>{p.status==='ready'&&p.missing_files?'저장 파일 누락':statuses[p.status]||p.status} · {p.downloaded}/{p.count}곡 · {p.storage?formatStorageSize(p.storage.stored_bytes):bytes(p.bytes)} · {p.automatic?'자동 갱신':'수동 보관'}</span></button>
          <div className="row"><button disabled={busy||!(p.playable_count??p.downloaded)} aria-label={`${p.name} 저장곡 재생`} onClick={()=>void run(()=>nativeRequest('offline-play',{plan_id:p.id,index:0}))}><Play size={18}/></button>
          <button disabled={busy||p.remove_blocked} aria-label={`${p.name} 보관 해제`} onClick={()=>{if(confirm(`‘${p.name}’의 기기 보관을 해제할까요?${p.storage?.clears_resume?' 이 목록의 이어 듣기 기록도 지워집니다.':''}`))void run(async()=>{await call('remove',{plan_id:p.id});if(plan?.id===p.id){setPlan(null);setTracks([]);}},false);}}><Trash2 size={16}/></button></div></div>
        {p.remove_blocked?<p className="small muted">목록 변경을 동기화하거나 충돌을 해결한 뒤 보관을 해제할 수 있습니다.</p>:p.storage&&<p className="small muted">해제 시 이 목록에서 약 {formatStorageSize(p.storage.reclaimable_bytes)} 확보{p.storage.shared_bytes>0&&` · 다른 목록에 ${formatStorageSize(p.storage.shared_bytes)} 유지`}{p.storage.stored_bytes>p.storage.shared_bytes+p.storage.reclaimable_bytes&&' · 재생 중인 원본 유지'}</p>}
        {data.capabilities?.offline_plan_retry&&p.retry_available&&<div className="offline-plan-retry">
          <button disabled={busy||data.downloads_paused} aria-label={`${p.name} 남은 곡 다시 받기`} onClick={()=>void run(()=>call('retry-plan',{plan_id:p.id}),plan?.id===p.id)}><RefreshCw size={16}/>이 목록 다시 받기</button>
          <p className="small muted">{data.downloads_paused?'다운로드 일시정지를 해제한 뒤 다시 받을 수 있습니다.':p.status==='auth_required'?'현재 계정의 인증을 확인한 뒤 이 목록만 다시 받습니다.':'완료된 원본을 유지하고 이 목록의 남은 파일을 다시 받습니다. 설정한 네트워크 조건을 따릅니다.'}</p>
        </div>}
        {p.editable&&<button disabled={busy} onClick={()=>setEditor({id:p.id})}>목록 편집</button>}{p.draft_status==='pending'&&<small>{p.kind==='SMART'?' 규칙 전송 대기 · 이전 저장 결과':' 목록 편집 전송 대기'}</small>}{p.draft_status==='conflict'&&<p className="error">목록 편집 충돌 · 편집 화면에서 내용을 비교하세요.</p>}
        {p.playable_count!==undefined&&<p className="small">현재 재생 가능 {p.playable_count}/{p.playback_count??p.count}곡{p.updating_snapshot?' · 새 다운로드가 완료되면 저장 목록을 교체합니다.':''}</p>}
        {p.status==='ready'&&!!p.missing_files&&<p className="small">파일이 없거나 크기가 다릅니다. {direct?'음악 소스':'Core'}에 연결한 뒤 ‘{data.capabilities?.offline_plan_retry&&p.retry_available?'이 목록 다시 받기':'지금 갱신·동기화'}’를 누르세요.</p>}
        {!!p.unavailable&&<p className="small">원본에 연결되지 않는 {p.unavailable}곡은 재생에서 제외됐습니다. 편집본에는 유지됩니다.</p>}{p.error&&<p className="error">{p.error}</p>}
        {p.status==='retry_wait'&&!!p.next_retry_at&&<p className="small">{new Date(p.next_retry_at).toLocaleTimeString()} 이후 재시도 · 절전 상태에서는 늦어질 수 있습니다.</p>}
      </article>)}</div>
      {!data.plans.length&&<p>앨범·재생목록 또는 선택한 곡에서 ‘오프라인 보관’을 누르세요.</p>}
      {plan&&<section><h2>{plan.name}</h2><p className="small muted">다운로드가 끝난 곡만 표시됩니다. 좋아요·별점 변경은 연결 후 동기화됩니다.</p>
        <button disabled={busy} onClick={()=>void run(()=>refreshTracks(plan.id))}>저장곡 새로고침</button>
<ListPagination size={pageSize} resize={n=>{setPageSize(n);changePage(0);}} offset={offset} total={tracks.length} change={changePage} disabled={busy} label="저장곡 위 페이지"/>
        <div className="offline-tracks">{tracks.slice(offset,offset+pageSize).map((t,row)=>{const i=offset+row;return <div className="offline-track" key={`${t.id}:${i}`}>
          <button aria-label={`${display(t.metadata.title)} 저장곡 재생`} onClick={()=>void run(()=>nativeRequest('offline-play',{plan_id:plan.id,index:i,...(t.offline_media_id?{media_id:t.offline_media_id}:{})}))}><Play size={16}/></button>
          <div className="grow"><strong>{display(t.metadata.title)}</strong><small>{display(t.metadata.artist)} · {duration(t.metadata.duration)} · {display(t.metadata.codec)}</small>{data.capabilities?.offline_track_retention&&<TrackRetention native assetId={t.id} planId={plan.id}/>}</div>
          <button disabled={busy||!!t.pending_preferences} aria-label={`${display(t.metadata.title)} 좋아요`} aria-pressed={t.pending_preferences?.favorite??t.preferences.favorite} onClick={()=>void run(()=>call('preferences',{asset_id:t.id,changes:{favorite:!t.preferences.favorite}}))}>{(t.pending_preferences?.favorite??t.preferences.favorite)?'♥':'♡'}</button>
          <select aria-label={`${display(t.metadata.title)} 별점`} disabled={busy||!!t.pending_preferences} value={t.pending_preferences?.rating??t.preferences.rating} onChange={e=>void run(()=>call('preferences',{asset_id:t.id,changes:{rating:Number(e.target.value)}}))}>{t.preferences.rating % 1 !== 0 && <option value={t.preferences.rating}>{t.preferences.rating}점 (가져옴)</option>}{[0,1,2,3,4,5].map(n=><option key={n} value={n}>{n?`${n}점`:'별점 없음'}</option>)}</select>
          {t.pending_preferences&&<small>동기화 대기</small>}
        </div>;})}</div>
        <ListPagination size={pageSize} resize={n=>{setPageSize(n);changePage(0);}} offset={offset} total={tracks.length} change={changePage} disabled={busy} label="저장곡 아래 페이지"/>
      </section>}
      {!!data.outbox.filter(o=>o.status!=='recording').length&&<section className="panel"><h2>동기화</h2><p>전송 대기 {data.outbox.filter(o=>o.status==='pending').length}건</p>
        {data.outbox.filter(o=>o.status==='conflict').map(o=><div key={o.id} className="offline-conflict"><p>{o.kind==='preferences'?'좋아요·별점':'재생 기록'} · {o.error}</p>
          {o.kind==='preferences'&&<><button disabled={busy} onClick={()=>void run(()=>call('resolve',{id:o.id,choice:'server'}))}>{direct?'서버 값 사용':'Core 값 사용'}</button> <button disabled={busy} onClick={()=>void run(()=>call('resolve',{id:o.id,choice:'local'}))}>내 변경 다시 적용</button> </>}
          <button disabled={busy} onClick={()=>void run(()=>call('resolve',{id:o.id,choice:'discard'}))}>이 변경 취소</button></div>)}
      </section>}
      {playback?.error&&<p className="error" role="alert">{playback.error}</p>}
      {playback?.active&&<section className="panel offline-player" aria-label="저장곡 재생 제어"><strong>{display(playback.track?.metadata.title)}</strong><small>기기 저장곡 · {duration(playback.position)} / {duration(playback.track?.metadata.duration)}</small>
        <div className="row"><button aria-label="이전 저장곡" onClick={()=>void run(()=>command('previous'))}><SkipBack/></button><button aria-label={playback.playing?'저장곡 일시정지':'저장곡 계속 재생'} onClick={()=>void run(()=>command(playback.playing?'pause':'play'))}>{playback.playing?<Pause/>:<Play/>}</button><button aria-label="다음 저장곡" onClick={()=>void run(()=>command('next'))}><SkipForward/></button>
          <button aria-pressed={playback.shuffled} onClick={()=>void run(()=>command('shuffle',{shuffled:!playback.shuffled}))}>셔플</button>
          <button onClick={()=>void run(()=>command('repeat',{repeat_mode:playback.repeat_mode==='off'?'all':playback.repeat_mode==='all'?'one':'off'}))}>반복 {playback.repeat_mode==='one'?'한 곡':playback.repeat_mode==='all'?'전체':'끔'}</button>
          <button onClick={()=>void run(()=>command('stop'))}>저장곡 종료</button></div>
        <input aria-label="저장곡 재생 위치" type="range" min="0" max={Number(playback.track?.metadata.duration)||1} step="1" value={playback.position||0} onChange={e=>void run(()=>command('seek',{position:Number(e.target.value)}))}/>
        {playback.track&&<SavedExtras track={playback.track} position={playback.position} seek={position=>void run(()=>command('seek',{position}))}/>}
      </section>}
    </>}
  </section>;
}
