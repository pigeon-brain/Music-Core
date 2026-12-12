import {useCallback, useEffect, useLayoutEffect, useMemo, useRef, useState, type RefObject} from 'react';
import {ChevronDown, ListMusic, AlignLeft, Minimize2, Maximize2, Disc3, Check, RefreshCw, Columns2, Square, PanelsTopLeft} from 'lucide-react';
import AlbumArtwork from '../AlbumActions';
import Artwork from '../Artwork';
import {continuityFor} from './coreContinuity';
import {TrackPreferences, useTrackLyrics} from '../TrackExtras';
import type {Album} from '../AlbumBrowser';
import type {ArtistRef} from '../ArtistBrowser';
import {artistBadge, artistRefKey, distinctArtists, trackArtistCredits} from '../trackArtistCredits';
import {display, type ArtistRole} from '../types';
import {playbackStatus, type Api} from './types';
import type {PlaybackClient} from './usePlayback';
import {PlaybackActions, PlaybackTransport, QueueToggle} from './PlaybackView';
import QueuePanel from './QueuePanel';
import NowPlayingDetails from './NowPlayingDetails';
import AlbumTracks from './AlbumTracks';
import PlayerMenu from './PlayerMenu';
import CoverLightbox from './CoverLightbox';
import {miniLayouts, savedPlayerPreferences, type PlayerLayout} from './playerWindow';
import './nowPlaying.css';
import PlaybackLyrics from './PlaybackLyrics';
import './playerScenes.css';

type Scene = 'basic' | 'cover' | 'flow';
const scenes = [{id:'basic',label:'기본형',icon:Columns2},{id:'cover',label:'커버 집중형',icon:Square},{id:'flow',label:'가사·정보형',icon:PanelsTopLeft}] as const;
function savedScene(): Scene {try {const value=localStorage.getItem('music-core-player-scene');return value==='cover'||value==='flow'?value:'basic';} catch {return 'basic';}}
function coverTint(image:HTMLImageElement):string|null {
  try {
    const canvas=document.createElement('canvas');canvas.width=canvas.height=16;
    const context=canvas.getContext('2d');if(!context)return null;
    context.drawImage(image,0,0,16,16);const pixels=context.getImageData(0,0,16,16).data;
    const color=[0,0,0];let count=0;
    for(let i=0;i<pixels.length;i+=4){if(pixels[i+3]<128)continue;count++;for(let c=0;c<3;c++)color[c]+=pixels[i+c];}
    return count?color.map(value=>Math.round(value/count)).join(' '):null;
  } catch {return null;}
}

export default function NowPlaying({client, api, changed, close, open, panelRef, error, run, openSettings, openAlbum, openArtist, artistRoleEnabled, queueOpen, openQueue, closeQueue}: {
  queueOpen: boolean; openQueue: () => void; closeQueue: () => void;
  openAlbum: (album: Album) => void; openArtist: (artist: ArtistRef, role?:ArtistRole) => void; artistRoleEnabled:boolean;
  openSettings: () => void; client: PlaybackClient; api: Api; changed: () => void; close: () => void; open: boolean;
  panelRef: RefObject<HTMLElement | null>; error: string; run: (work: () => Promise<unknown>) => void;
}) {
  const scroll = useRef<HTMLDivElement>(null), lyrics = useRef<HTMLDivElement>(null), album = useRef<HTMLDivElement>(null);
  const [scene,setScene]=useState<Scene>(savedScene);
  const sampledCover=useRef('');
  const [layout, setLayout] = useState<PlayerLayout>('full'), [preferences, setPreferences] = useState(savedPlayerPreferences);
  const [menu, setMenu] = useState<{x: number; y: number} | null>(null), [windowError, setWindowError] = useState(''), [changing, setChanging] = useState(false);
  const transition = useRef(false), mounted = useRef(true);
  const pendingJump = useRef<RefObject<HTMLDivElement | null> | null>(null);
  const [coverOpen,setCoverOpen]=useState(false);
  const mini = layout !== 'full', desktop = !!window.MusicCorePlayerWindow;
  const state = client.state, track = state?.current?.track;
  const observed = state?.observed_state;
  const playbackError = client.connected && state && (observed === 'error' || observed === 'blocked') ? playbackStatus(state) : '';
  const playbackProgress = client.connected && state && observed === 'loading' ? playbackStatus(state) : '';
  const playerError = windowError || error || playbackError;
  const coreOffline = !!state?.device_offline && !!continuityFor(api);
  const lyricData = useTrackLyrics(api, !coreOffline && !mini ? track?.id : undefined);
  const [refresh, setRefresh] = useState(0), [release, setRelease] = useState<{asset: string; id: string; total: number} | null>(null);
  useEffect(() => {
    // Mini album links need identity/count, never a retained full album page.
    if (coreOffline || !mini || !track || release?.asset === track.id) return;
    const abort = new AbortController(), asset = track.id;
    void (async () => {
      const lookup = await api<{items: {release_id?: string}[]}>('/catalog/query', 'POST', {asset_ids: [asset], limit: 1}, {signal: abort.signal});
      const id = lookup.items[0]?.release_id;
      if (!id || abort.signal.aborted) return;
      const album = await api<{total: number}>(`/browse/collections/album/${id}?offset=0&limit=1`, 'GET', undefined, {signal: abort.signal});
      if (!abort.signal.aborted) setRelease({asset, id, total: album.total});
    })().catch(() => {/* The album shortcut remains unavailable until resolved. */});
    return () => abort.abort();
  }, [api, mini, track?.id, release?.asset, coreOffline]);
  const credits = useMemo(() => track ? trackArtistCredits(track.metadata) : [], [track?.metadata]);
  const artists = useMemo(() => distinctArtists(credits.filter(c=>c.role==='primary'||c.role==='featured')), [credits]);
  const visitAlbum = () => {
    if (coreOffline || !track || release?.asset !== track.id) return;
    const albumArtists = distinctArtists(credits.filter(c=>c.role==='album'));
    const refs = albumArtists.length ? albumArtists : artists;
    openAlbum({id: release.id, title: display(track.metadata.album), count: release.total, cover_id: track.id,
      artists: refs.map(a => a.name), artist_refs: refs, genres: [], duration: 0, year: Number(track.metadata.year) || null});
  };
  const dismissMenu = useCallback(() => setMenu(null), []);
  useEffect(()=>{try {localStorage.setItem('music-core-player-scene',scene);}catch {/* Optional storage. */}scroll.current?.scrollTo({top:0,behavior:'instant'});},[scene]);
  useEffect(()=>{sampledCover.current='';panelRef.current?.style.removeProperty('--scene-tint');},[track?.id]);
  useEffect(() => {try {localStorage.setItem('music-core-player-layout', JSON.stringify(preferences));} catch {/* Storage is optional. */}}, [preferences]);
  useEffect(() => {
    mounted.current = true;
    return () => {mounted.current = false; void window.MusicCorePlayerWindow?.set({mode: 'full', alwaysOnTop: false}).catch(() => {});};
  }, []);
  async function switchLayout(next: PlayerLayout, pinned = preferences.pinned) {
    if (transition.current) return;
    transition.current = true; setChanging(true); setMenu(null); setWindowError('');
    try {
      await window.MusicCorePlayerWindow?.set({mode: next, alwaysOnTop: next !== 'full' && pinned});
      if (!mounted.current) {await window.MusicCorePlayerWindow?.set({mode: 'full', alwaysOnTop: false}); return;}
      if(next!=='full')closeQueue();
      setLayout(next);
      setPreferences(v => ({...v, ...(next !== 'full' ? {mini: next} : {}), pinned}));
    } catch {pendingJump.current = null; if (mounted.current) setWindowError('창 크기를 바꾸지 못했습니다. 다시 시도하세요.');}
    finally {transition.current = false; if (mounted.current) setChanging(false);}
  }
  useEffect(() => {
    const back = () => {
      if(coverOpen){setCoverOpen(false);return true;}
      if (menu) {setMenu(null); return true;}
      if (queueOpen) {closeQueue(); return true;}
      if (mini) {void switchLayout('full'); return true;}
      return false;
    };
    window.MusicCorePlayerBack = back;
    return () => {if (window.MusicCorePlayerBack === back) delete window.MusicCorePlayerBack;};
  });
  const scrollToSection = (target: RefObject<HTMLDivElement | null>) => {
    if(target===lyrics){const section=target.current?.querySelector<HTMLDetailsElement>('details.lyrics-panel');if(section)section.open=true;}
    if (scroll.current && target.current) scroll.current.scrollTo({top: scroll.current.scrollTop + target.current.getBoundingClientRect().top - scroll.current.getBoundingClientRect().top - 20,
      behavior: 'instant'});
  };
  useLayoutEffect(() => {
    if (mini || !pendingJump.current) return;
    const target = pendingJump.current; pendingJump.current = null;
    scrollToSection(target);
  }, [mini]);
  const jump = async (target: RefObject<HTMLDivElement | null>) => {
    if (transition.current) return;
    if (mini) {pendingJump.current = target; await switchLayout('full');}
    else scrollToSection(target);
  };
  const cover = <button className="player-cover-button" aria-label="앨범 커버 확대" disabled={!track||coreOffline} title={coreOffline?'원본 커버는 Core 연결 후 볼 수 있습니다.':undefined} onClick={()=>setCoverOpen(true)}>{coreOffline?<span className="album-artwork-actions"><Artwork size={960} assetId={track?.id} label={track?display(track.metadata.album):'앨범 커버'}/></span>:<AlbumArtwork api={api} size={960} assetId={track?.id} label={track ? display(track.metadata.album) : '앨범 커버'}/>}</button>;
  const info = <div className="playing-song-info"><div className="playing-song-heading"><p className="expanded-album">{track ? <button className="player-metadata-link" title={display(track.metadata.album)} disabled={coreOffline||release?.asset !== track.id} onClick={visitAlbum}>{display(track.metadata.album)}</button> : '재생 큐'}</p>
    {!mini && <button className="icon-button" aria-label="앨범 곡 새로고침" disabled={!track||coreOffline} onClick={() => setRefresh(v => v + 1)}><RefreshCw size={17}/></button>}</div>
    <h2 title={track ? display(track.metadata.title) : ''}>{track ? display(track.metadata.title) : '선택된 곡 없음'}</h2>
    <p className="expanded-artist">{track ? artists.map((artist, i) => {
      const badge=artistBadge(artist,artists),label=badge?`${artist.name} · ${badge}`:artist.name;
      return <span key={artistRefKey(artist)}>{i > 0 && <span aria-hidden="true"> · </span>}<button className="player-metadata-link" aria-label={label} title={coreOffline?'아티스트 정보는 Core 연결 후 볼 수 있습니다.':label} disabled={coreOffline} onClick={() => openArtist(artist)}>
        {artist.name}{badge&&<small> · {artistBadge(artist,artists,true)}</small>}
      </button></span>;
    }) : '라이브러리에서 곡을 선택하세요.'}</p></div>;
  const preference = track && <TrackPreferences key={track.id} api={api} assetId={track.id} changed={changed} showRating={preferences.rating} disabledReason={coreOffline?'좋아요·별점은 Core 연결 후 변경할 수 있습니다.':undefined}/>;
  const albumSongs=<div ref={album}>{coreOffline?<><h3>앨범 곡</h3><p className="muted">앨범 곡 목록은 Core 연결 후 볼 수 있습니다.</p></>:<AlbumTracks api={api} client={client} run={run} refresh={refresh} resolved={setRelease}/>}</div>;
  const lyricSection=<div className="expanded-lyrics" ref={lyrics}>{coreOffline?<section className="lyrics-panel"><h3>가사</h3><p className="muted">가사는 Core 연결 후 볼 수 있습니다.</p></section>:track ? <PlaybackLyrics key={track.id} data={lyricData} client={client} run={run} focus={scene==='flow'}/> : <section className="lyrics-panel"><h3>가사</h3><p className="muted">선택된 곡 없음</p></section>}</div>;
  return <section className={`now-playing-sheet layout-${layout} scene-${scene} ${queueOpen&&!mini?'player-queue-open':''} ${open ? 'is-open' : 'is-closing'}`} role="dialog" aria-modal="true" aria-labelledby="now-playing-title" ref={panelRef}
    onLoadCapture={event=>{const image=event.target;if(!track||!(image instanceof HTMLImageElement)||!image.closest('.player-cover-button')||sampledCover.current===track.id)return;const tint=coverTint(image);if(tint)panelRef.current?.style.setProperty('--scene-tint',tint);sampledCover.current=track.id;}}
    onContextMenu={e => {if ((e.target as HTMLElement).closest('input,textarea,select')) return; e.preventDefault(); setMenu({x: e.clientX, y: e.clientY});}}>
    <header className="now-playing-header">
      <button className="icon-button" aria-label={mini ? '전체 재생 화면으로' : '재생 화면 닫기'} disabled={changing} onClick={() => mini ? void switchLayout('full') : close()}>{mini ? <Maximize2 size={20}/> : <ChevronDown size={26}/>}</button>
      <h1 id="now-playing-title">{mini ? '미니 재생기' : '지금 재생'}</h1>
      <div className="now-playing-shortcuts">
        {!mini && <button className="icon-button" aria-label="미니 재생기로" disabled={changing} onClick={() => void switchLayout(preferences.mini)}><Minimize2 size={20}/></button>}
        <button type="button" className="now-playing-layout-button" aria-haspopup="menu" aria-expanded={!!menu}
          onClick={event=>{const box=event.currentTarget.getBoundingClientRect();setMenu({x:box.right-248,y:box.bottom+8});}}>
          <PanelsTopLeft size={17} aria-hidden="true"/><span>레이아웃</span>
        </button>
      </div>
    </header>
    {playerError ? <p className="error player-error" role="alert">{playerError}</p> :
      playbackProgress && <p className="muted player-error" role="status">{playbackProgress}</p>}
    {!mini && <div className="now-playing-workspace">
    <div className="now-playing-scroll" ref={scroll}>
      <div className="now-playing-content">
        {track ? <section className="player-scene-stage"><div className="player-scene-cover">{cover}</div><div className="player-scene-side"><div className="player-scene-info">{info}{preference}</div><section className="player-scene-card album-tracks-card">{albumSongs}</section></div><section className="player-scene-card lyrics-card">{lyricSection}</section></section> : <section className="player-empty-state"><Disc3 size={48} aria-hidden="true"/><h2>선택된 곡 없음</h2><p>라이브러리에서 곡을 선택하세요.</p><button onClick={close}>돌아가기</button></section>}
        {track&&<NowPlayingDetails key={track.id} api={api} track={track} credits={credits} online={!coreOffline} openArtist={openArtist} artistRoleEnabled={artistRoleEnabled} openAlbum={!coreOffline&&release?.asset===track.id?visitAlbum:undefined}/>}
      </div>
    </div>
    {!mini&&queueOpen&&<QueuePanel client={client} close={closeQueue} run={run}/>}
    </div>}
    {mini && <div className="mini-body">{layout !== 'compact' && <div className="mini-cover">{cover}</div>}<div className="mini-details">{info}{preference}</div></div>}
    <div className="playing-controls playback-controls"><PlaybackTransport client={client} run={run}/><PlaybackActions client={client} api={api} run={run} lyricData={mini ? undefined : lyricData} layoutAction={()=>setMenu({x:innerWidth-268,y:70})} mini={mini} openSettings={openSettings} onOutputOpen={closeQueue} queueOpen={queueOpen}/></div>
    {!mini&&<QueueToggle open={queueOpen} toggle={openQueue}/>}
    {menu && <PlayerMenu point={menu} close={dismissMenu}>
      <p>레이아웃</p>
      {!mini && <div role="group" aria-label="재생 화면 보기" className="player-scene-options">
        {scenes.map(({id,label,icon:Icon}) => <button key={id} type="button" role="menuitemradio" aria-checked={scene===id}
          onClick={() => {setScene(id);dismissMenu();}}><Icon size={17}/><span>{label}</span>{scene===id&&<Check size={16} aria-hidden="true"/>}</button>)}
      </div>}
      {!mini && <hr/>}
      {([['full', '앨범과 곡 목록'], ...Object.entries(miniLayouts)] as [PlayerLayout, string][]).map(([key, label]) => <button key={key} role="menuitemradio" aria-checked={layout === key} disabled={changing} onClick={() => void switchLayout(key)}><Check size={16} style={{visibility: layout === key ? 'visible' : 'hidden'}}/>{label}</button>)}
      <hr/><button role="menuitemcheckbox" aria-checked={preferences.rating} onClick={() => {setPreferences(v => ({...v, rating: !v.rating})); setMenu(null);}}><Check size={16} style={{visibility: preferences.rating ? 'visible' : 'hidden'}}/>별점 표시</button>
      {desktop && <button role="menuitemcheckbox" aria-checked={mini && preferences.pinned} disabled={!mini || changing} onClick={() => void switchLayout(layout, !preferences.pinned)}><Check size={16} style={{visibility: mini && preferences.pinned ? 'visible' : 'hidden'}}/>항상 위에 <small>미니 재생기</small></button>}
      <hr/><button role="menuitem" onClick={() => {setMenu(null); void jump(album);}}><Disc3 size={16}/>앨범 곡 보기</button>
      <button role="menuitem" onClick={() => {setMenu(null); void jump(lyrics);}}><AlignLeft size={16}/>가사 보기</button>
      <button role="menuitem" onClick={() => {setMenu(null); void switchLayout('full').then(()=>{if(!queueOpen)openQueue();});}}><ListMusic size={16}/>재생목록 보기</button>
    </PlayerMenu>}
    {coverOpen&&!coreOffline&&track&&<CoverLightbox api={api} assetId={track.id} label={display(track.metadata.album)} close={()=>setCoverOpen(false)}/>}
  </section>;
}
