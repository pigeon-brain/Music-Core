import {useEffect, useId, useLayoutEffect, useRef, useState} from 'react';
import {CornerUpRight, ExternalLink, ListEnd, Play, RotateCcw, X} from 'lucide-react';
import type {Album} from './AlbumBrowser';
import type {Api} from './playback/types';
import type {PlaybackClient} from './playback/usePlayback';
import {display, duration, type Track} from './types';
import {queueTracks} from './albumQueueActions';
import ListPagination from './ListPagination';
import {useBackAction} from './useBackAction';
import './albumTrackPreview.css';
import Artwork from './Artwork';
import HoldQueueButton from './HoldQueueButton';

type Collection = {id:string; name:string; revision:string; total:number; unavailable_count:number; items:Track[]; offset:number};
type QueueMode = 'play' | 'next' | 'last';
type Props = {api:Api; album:Album; playback:PlaybackClient; anchor:HTMLElement|null; close:()=>void; open?:(album:Album)=>void};
const pageSize = 100;

export default function AlbumTrackPreview({api, album, playback, anchor, close, open}:Props) {
  const titleId = useId(), ref = useRef<HTMLDivElement>(null), closeRef = useRef(close);
  closeRef.current = close;
  const [page, setPage] = useState({id:album.id, offset:0});
  const offset = page.id === album.id ? page.offset : 0;
  const [collection, setCollection] = useState<Collection|null>(null);
  const [selected, setSelected] = useState<Set<string>>(()=>new Set());
  const [loading, setLoading] = useState(true), [error, setError] = useState(''), [reload, setReload] = useState(0);
  const [busy, setBusy] = useState(false), [actionError, setActionError] = useState(''), [notice, setNotice] = useState('');
  const inFlight = useRef(false), mounted = useRef(false);
  useBackAction(true, close, true);

  useLayoutEffect(()=>{
    const previous = document.activeElement as HTMLElement|null;
    const fit = ()=>{
      const popup = ref.current;
      if (!popup) return;
      const box = anchor?.getBoundingClientRect();
      const width = popup.offsetWidth, height = popup.offsetHeight;
      const left = box ? box.left : (innerWidth - width) / 2;
      const below = box ? box.bottom + 8 : (innerHeight - height) / 2;
      const top = box && below + height > innerHeight - 8 && box.top - height - 8 >= 8 ? box.top - height - 8 : below;
      popup.style.left = `${Math.max(8, Math.min(left, innerWidth - width - 8))}px`;
      popup.style.top = `${Math.max(8, Math.min(top, innerHeight - height - 8))}px`;
    };
    fit();
    ref.current?.querySelector<HTMLButtonElement>('button')?.focus({preventScroll:true});
    const outside = (event:PointerEvent)=>{
      const target = event.target as Node;
      if (!ref.current?.contains(target) && !anchor?.contains(target)) closeRef.current();
    };
    const escape = (event:KeyboardEvent)=>{
      if (event.key === 'Escape') {event.preventDefault(); event.stopPropagation(); closeRef.current();}
    };
    const resize = new ResizeObserver(fit);
    if (ref.current) resize.observe(ref.current);
    document.addEventListener('pointerdown', outside, true);
    document.addEventListener('keydown', escape, true);
    window.addEventListener('resize', fit);
    window.addEventListener('scroll', fit, true);
    return ()=>{
      resize.disconnect();
      document.removeEventListener('pointerdown', outside, true);
      document.removeEventListener('keydown', escape, true);
      window.removeEventListener('resize', fit);
      window.removeEventListener('scroll', fit, true);
      const restore = anchor?.isConnected ? anchor : previous;
      if (restore?.isConnected) restore.focus({preventScroll:true});
    };
  }, [anchor]);
  useEffect(()=>{mounted.current = true; return ()=>{mounted.current = false;};}, []);
  useEffect(()=>{
    const abort = new AbortController();
    setLoading(true); setError(''); setSelected(new Set()); setNotice(''); setActionError('');
    void api<Collection>(`/browse/collections/album/${encodeURIComponent(album.id)}?offset=${offset}&limit=${pageSize}`,
      'GET', undefined, {signal:abort.signal})
      .then(value=>{
        if (abort.signal.aborted) return;
        if (offset && offset >= value.total) {setPage({id:album.id, offset:0}); return;}
        setCollection(value);
      })
      .catch(value=>{if (!abort.signal.aborted) setError(value instanceof Error ? value.message : '앨범 곡을 불러오지 못했습니다.');})
      .finally(()=>{if (!abort.signal.aborted) setLoading(false);});
    return ()=>abort.abort();
  }, [api, album.id, offset, reload]);

  const ready = !loading && !error && collection?.id === album.id && collection.offset === offset;
  const tracks = ready ? collection.items : [];
  const available = tracks.filter(track=>track.available);
  // Preserve the album order even when the user selected the rows in another order.
  const chosen = available.filter(track=>selected.has(track.id)).map(track=>track.id);
  const disabled = busy || playback.busy;
  function toggle(id:string) {
    setSelected(previous=>{const next = new Set(previous); if (next.has(id)) next.delete(id); else next.add(id); return next;});
    setNotice('');
  }
  async function act(ids:string[], mode:QueueMode, shuffle=false) {
    if (!ready || !ids.length || disabled || inFlight.current) return;
    inFlight.current = true; setBusy(true); setActionError(''); setNotice('');
    try {
      await queueTracks(playback, ids, mode, shuffle);
      if (mounted.current) setNotice(mode === 'play' ? `${ids.length}곡 재생` : `${ids.length}곡을 ${mode === 'next' ? '다음 순서' : '재생 대기열 끝'}에 추가했습니다.`);
    } catch(value) {
      if (mounted.current) setActionError(value instanceof Error ? value.message : '재생 요청에 실패했습니다.');
    } finally {inFlight.current = false; if (mounted.current) setBusy(false);}
  }
  function changePage(next:number) {setSelected(new Set()); setPage({id:album.id, offset:next});}

  return <div ref={ref} className="album-track-preview" role="dialog" aria-labelledby={titleId}
    onClick={event=>event.stopPropagation()} onContextMenu={event=>{event.preventDefault(); event.stopPropagation();}}>
    <header className="album-preview-heading">
      <Artwork assetId={album.cover_id} label=""/>
      <div><h2 id={titleId} title={album.title}>{album.title}</h2><p title={album.artists.join(' · ')}>{album.artists.join(' · ')}<span> · {album.count}곡</span></p></div>
      <button type="button" className="album-preview-icon" aria-label="앨범 곡 목록 닫기" title="닫기" onClick={close}><X size={18}/></button>
    </header>
    <div className="album-preview-content" aria-busy={loading || busy}>
      {loading ? <p className="album-preview-status" role="status">곡 목록 불러오는 중…</p> : error ?
        <div className="album-preview-status"><p role="alert">{error}</p><button type="button" onClick={()=>setReload(value=>value+1)}><RotateCcw size={15}/>다시 시도</button></div> : ready && <>
        {!!collection.unavailable_count && <p className="album-preview-status">파일이 연결되지 않은 {collection.unavailable_count}곡 제외</p>}
        {tracks.length ? <>
          <label className="album-preview-select-all"><input type="checkbox" disabled={disabled || !available.length}
            checked={!!available.length && chosen.length === available.length}
            ref={input=>{if (input) input.indeterminate = chosen.length > 0 && chosen.length < available.length;}}
            onChange={event=>setSelected(new Set(event.target.checked ? available.map(track=>track.id) : []))}/>{collection.total > pageSize ? '현재 페이지 전체 선택' : '전체 선택'}</label>
          <ol className="album-preview-tracks" start={offset+1}>{tracks.map((track,index)=>{
            const name = display(track.metadata.title);
            return <li key={track.id} className={selected.has(track.id) ? 'is-selected' : ''}>
              <label className="album-preview-track-select">
                <input type="checkbox" checked={selected.has(track.id)} disabled={disabled || !track.available} onChange={()=>toggle(track.id)} aria-label={`${name} 선택`}/>
                <span className="album-preview-number">{Number(track.metadata.disc_number) > 1 ? `${display(track.metadata.disc_number)}·` : ''}{display(track.metadata.track_number || offset+index+1)}</span>
                <span className="album-preview-track-name" title={name}>{name}{!track.available && <small>파일 연결 안 됨</small>}</span>
                <span className="album-preview-duration">{duration(track.metadata.duration)}</span>
              </label>
              <div className="album-preview-row-actions" aria-label={`${name} 재생 동작`}>
                <HoldQueueButton className="album-preview-icon" disabled={disabled || !track.available} aria-label={`${name} Next`} title="Next" action={shuffle=>void act([track.id], 'next', shuffle)}><CornerUpRight size={15}/></HoldQueueButton>
                <button type="button" className="album-preview-icon" disabled={disabled || !track.available} aria-label={`${name} Play`} title="Play" onClick={()=>void act([track.id], 'play')}><Play size={15}/></button>
                <HoldQueueButton className="album-preview-icon" disabled={disabled || !track.available} aria-label={`${name} Last`} title="Last" action={shuffle=>void act([track.id], 'last', shuffle)}><ListEnd size={15}/></HoldQueueButton>
              </div>
            </li>;
          })}</ol>
        </> : <p className="album-preview-status">재생할 수 있는 곡이 없습니다.</p>}
      </>}
    </div>
    {actionError && <p className="album-preview-status album-preview-error" role="alert">{actionError} 원하는 동작을 다시 누르세요.</p>}
    {notice && <p className="album-preview-status" role="status">{notice}</p>}
    {ready && collection.total > pageSize && <ListPagination offset={offset} total={collection.total} size={pageSize} change={changePage} disabled={disabled} label="앨범 곡 페이지"/>}
    <footer>
      {open && <button type="button" className="album-preview-open" title="앨범 열기" aria-label="앨범 열기" onClick={()=>{close(); open(album);}}><ExternalLink size={16}/></button>}
      <div className="album-preview-toolbar" aria-label="선택한 곡 재생">
        <span>{chosen.length ? `${chosen.length}곡 선택` : '곡을 선택하세요'}</span>
        <HoldQueueButton disabled={disabled || !chosen.length} title="선택한 곡 Next" aria-label="선택한 곡 Next" action={shuffle=>void act(chosen, 'next', shuffle)}><CornerUpRight size={16}/>Next</HoldQueueButton>
        <button type="button" className="album-preview-play" disabled={disabled || !chosen.length} title="선택한 곡 Play" onClick={()=>void act(chosen, 'play')}><Play size={16}/>Play</button>
        <HoldQueueButton disabled={disabled || !chosen.length} title="선택한 곡 Last" aria-label="선택한 곡 Last" action={shuffle=>void act(chosen, 'last', shuffle)}><ListEnd size={16}/>Last</HoldQueueButton>
      </div>
    </footer>
  </div>;
}
