import { useCallback, useEffect, useMemo, useRef, useState } from 'react';
import { Heart } from 'lucide-react';
import RatingStars from './RatingStars';
import type { Api } from './playback/types';
import {decodeLyrics, lyricParagraphs, lyricWindow, lyricSeekTime, type Lyrics} from './lyricsWindow';
import {useLyricOffset} from './playback/lyricOffset';

type Preference = { version: number; favorite: boolean; rating: number; overrides: { favorite?: boolean; rating?: number } };
export type TrackLyricsState = {value: Lyrics | null; error: string; retry?: () => void};

export function TrackPreferences({ api, assetId, changed, showRating = true, disabledReason }: { api: Api; assetId: string; changed?: () => void; showRating?: boolean; disabledReason?: string }) {
  const [value, setValue] = useState<Preference | null>(null), [busy, setBusy] = useState(false), [error, setError] = useState('');
  useEffect(() => {
    if (disabledReason) return;
    setError('');
    const abort = new AbortController();
    void api<Preference>(`/assets/${assetId}/preferences`, 'GET', undefined, {signal: abort.signal}).then(v => { if (!abort.signal.aborted) setValue(v); }).catch(e => { if (!abort.signal.aborted) setError(e.message); });
    return () => abort.abort();
  }, [api, assetId, disabledReason]);
  async function save(patch: { favorite?: boolean | null; rating?: number | null }) {
    if (!value || busy || disabledReason) return;
    setBusy(true); setError('');
    try {
      setValue(await api<Preference>(`/assets/${assetId}/preferences`, 'PATCH', { expected_version: value.version, ...patch }));
      changed?.();
    } catch (e) {
      setError(e instanceof Error ? e.message : '저장 실패');
      try { setValue(await api<Preference>(`/assets/${assetId}/preferences`)); } catch { /* Retain the save error. */ }
    } finally { setBusy(false); }
  }
  return <div className="track-preferences">
    <div className="row" title={disabledReason}><button aria-label="좋아요" title={disabledReason} aria-pressed={value?.favorite ?? false} className={`icon-button ${value?.favorite ? 'selected-control' : ''}`}
      disabled={!value || busy || !!disabledReason} onClick={() => void save({ favorite: !value?.favorite })}><Heart size={20} fill={value?.favorite ? 'currentColor' : 'none'} /></button>
      {showRating && <RatingStars value={value?.rating || 0} size={22} spacing={4} showScore disabled={!value||busy||!!disabledReason}
        change={score=>void save({rating:value?.rating===score?0:score})}/>}
    </div>
    {disabledReason&&showRating&&<p className="small muted">{disabledReason}</p>}
    {!disabledReason&&error && <p className="error small" role="alert">{error}</p>}
  </div>;
}

export function useTrackLyrics(api: Api, assetId?: string): TrackLyricsState {
  const [result, setResult] = useState<{asset: string; value: Lyrics | null; error: string} | null>(null);
  const [attempt, setAttempt] = useState(0);
  const retry = useCallback(() => setAttempt(value => value + 1), []);
  useEffect(() => {
    const abort = new AbortController();
    setResult(null);
    if (!assetId) return;
    void api<unknown>(`/assets/${assetId}/lyrics`, 'GET', undefined, {signal: abort.signal})
      .then(payload => {
        if (abort.signal.aborted) return;
        const value = decodeLyrics(payload);
        setResult({asset: assetId, value, error: value ? '' : '가사 응답 형식을 읽을 수 없습니다.'});
      })
      .catch(error => {
        if (abort.signal.aborted) return;
        setResult({asset: assetId, value: null, error: error instanceof Error && error.message ? error.message : '가사를 불러오지 못했습니다.'});
      });
    return () => abort.abort();
  }, [api, assetId, attempt]);
  const current = result?.asset === assetId ? result : null;
  return {value: current?.value ?? null, error: current?.error ?? '', retry: assetId ? retry : undefined};
}

export function TrackLyrics({ api, assetId, position, seek, preview = false }: { api: Api; assetId: string; position?: number; seek?: (seconds: number) => void; preview?: boolean }) {
  const data = useTrackLyrics(api, assetId);
  return <LyricsContent {...data} position={position} seek={seek} preview={preview}/>;
}

export function LyricsContent({value,error='',retry,position,seek,preview=false,responsive=false,assetKey,duration}:Omit<TrackLyricsState,'error'>&{error?:string;position?:number;seek?:(seconds:number)=>void;preview?:boolean;responsive?:boolean;assetKey?:string;duration?:number}) {
  const [expanded, setExpanded] = useState<boolean|null>(null), [wide,setWide]=useState(()=>matchMedia('(min-width:1000px)').matches);
  const [follow,setFollow]=useState(true),[settings,setSettings]=useState(false);
  const [offset,setOffset]=useLyricOffset(assetKey);
  const list=useRef<HTMLOListElement>(null);
  useEffect(()=>{const query=matchMedia('(min-width:1000px)');const changed=()=>setWide(query.matches);query.addEventListener('change',changed);return()=>query.removeEventListener('change',changed);},[]);
  const full=!preview||(expanded??(responsive&&wide));
  const paragraphs = useMemo(() => value ? lyricParagraphs(value) : [], [value]);
  const window = lyricWindow(paragraphs, (position??-1)-offset);
  const rows = full ? paragraphs : window.items;
  const start = full ? 0 : window.start;
  useEffect(()=>{
    if(!full||!follow||!list.current)return;
    const current=list.current.querySelector<HTMLElement>('[aria-current=true]');if(!current)return;
    const box=list.current.getBoundingClientRect(),line=current.getBoundingClientRect();
    list.current.scrollTo({top:list.current.scrollTop+line.top-box.top-(list.current.clientHeight-line.height)/2,behavior:'instant'});
  },[window.active,full,follow]);
  return <details className={`lyrics-panel lyrics-preview ${responsive?'lyrics-responsive':''}`} open><summary><h3>가사</h3></summary>
    {error ? <>
      <p className="error" role="alert">{error}</p>
      {retry && <button className="lyrics-expand" onClick={event => {
        event.currentTarget.closest('details')?.querySelector('summary')?.focus({preventScroll:true});
        retry();
      }}>가사 다시 불러오기</button>}
    </> : !value ? <p role="status">불러오는 중…</p> : !paragraphs.length ? <p className="muted">등록된 가사 없음</p> : <>
      {!preview && <p className="small muted">{value.source === 'embedded' ? '음원 내장 가사' : '같은 이름의 가사 파일'}{value.synced ? ' · 시간 동기화' : ''}</p>}
      {!value.synced && <p className="small muted">시간 정보가 없는 가사 · 줄을 눌러 재생 위치를 이동할 수 없습니다.</p>}
      <ol ref={list} className={`lyric-lines ${full ? 'lyrics-full' : ''} ${!value.synced ? 'unsynced' : ''}`} aria-label={full?'전체 가사':'가사 5문단'} onWheel={()=>setFollow(false)} onTouchMove={()=>setFollow(false)} onPointerDown={e=>{if(e.target===e.currentTarget)setFollow(false);}} onKeyDown={e=>{if(['PageUp','PageDown','Home','End','ArrowUp','ArrowDown'].includes(e.key))setFollow(false);}}>{rows.map((line, i) => <li key={start + i} aria-current={window.active === start + i ? 'true' : undefined}>
        {seek && line.time !== undefined ? <button title="이 가사부터 재생" onClick={() => {const target=lyricSeekTime(line.time!,offset,duration);if(target!==null){setFollow(true);seek(target);}}}>{line.text}</button> : <span>{line.text}</span>}
      </li>)}</ol>
      <div className="lyrics-actions">
        {preview && paragraphs.length > 5 && <button className="lyrics-expand" aria-expanded={full} onClick={() => {setExpanded(!full);setFollow(true);}}>{full ? '현재 가사만 보기' : '전체 가사 펼치기'}</button>}
        {value.synced && full && <button className={`lyrics-expand ${follow?'is-following':''}`} aria-pressed={follow} onClick={()=>setFollow(v=>!v)}>{follow?'자동 따라가기':'현재 가사로'}</button>}
        {value.synced && assetKey && <button className="lyrics-expand" aria-expanded={settings} onClick={()=>setSettings(v=>!v)}>싱크{offset?` ${offset>0?'+':''}${offset.toFixed(1)}초`:''}</button>}
      </div>
      {settings && <div className="lyric-offset"><span>가사 싱크</span><button aria-label="가사 0.1초 빠르게" onClick={()=>setOffset(offset-.1)}>−</button><output>{offset>0?'+':''}{offset.toFixed(1)}초</output><button aria-label="가사 0.1초 늦게" onClick={()=>setOffset(offset+.1)}>+</button><button onClick={()=>setOffset(0)}>초기화</button><small>+는 가사를 늦게 표시합니다. 이 곡에 저장됩니다.</small></div>}
    </>}
  </details>;
}
