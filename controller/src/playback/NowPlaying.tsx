import {useCallback, useEffect, useRef, useState, type RefObject} from 'react';
import {ChevronDown, ListMusic, AlignLeft, Minimize2, Maximize2, MoreHorizontal, Disc3, Check, RefreshCw} from 'lucide-react';
import AlbumArtwork from '../AlbumActions';
import {TrackPreferences, LyricsContent, useTrackLyrics} from '../TrackExtras';
import type {Album} from '../AlbumBrowser';
import type {ArtistRef} from '../ArtistBrowser';
import LyricsButton from './LyricsButton';
import {display} from '../types';
import {type Api} from './types';
import type {PlaybackClient} from './usePlayback';
import {OutputPicker, PlaybackQueue, PlaybackTransport, VolumeControl} from './PlaybackView';
import AlbumTracks from './AlbumTracks';
import PlayerMenu from './PlayerMenu';
import CoverLightbox from './CoverLightbox';
import {miniLayouts, savedPlayerPreferences, type PlayerLayout} from './playerWindow';
import './nowPlaying.css';
import PlaybackLyrics from './PlaybackLyrics';
import PlaybackToolsButton from './PlaybackToolsButton';

export default function NowPlaying({client, api, changed, close, open, panelRef, error, run, openSettings, openAlbum, openArtist}: {
  openAlbum: (album: Album) => void; openArtist: (artist: ArtistRef) => void;
  openSettings: () => void; client: PlaybackClient; api: Api; changed: () => void; close: () => void; open: boolean;
  panelRef: RefObject<HTMLElement | null>; error: string; run: (work: () => Promise<unknown>) => void;
}) {
  const scroll = useRef<HTMLDivElement>(null), lyrics = useRef<HTMLDivElement>(null), queue = useRef<HTMLDivElement>(null), album = useRef<HTMLDivElement>(null);
  const [layout, setLayout] = useState<PlayerLayout>('full'), [preferences, setPreferences] = useState(savedPlayerPreferences);
  const [menu, setMenu] = useState<{x: number; y: number} | null>(null), [windowError, setWindowError] = useState(''), [changing, setChanging] = useState(false);
  const transition = useRef(false), mounted = useRef(true);
  const [toolsRequest,setToolsRequest]=useState(0);
  const [coverOpen,setCoverOpen]=useState(false);
  const mini = layout !== 'full', desktop = !!window.MusicCorePlayerWindow;
  const state = client.state, track = state?.current?.track;
  const lyricData = useTrackLyrics(api, track?.id);
  const [refresh, setRefresh] = useState(0), [release, setRelease] = useState<{asset: string; id: string; total: number} | null>(null);
  const artists = track ? (Array.isArray(track.metadata.artist) ? track.metadata.artist : [track.metadata.artist]).filter((name): name is string => typeof name === 'string' && !!name).map((name, i) => ({name, id: Array.isArray(track.metadata.artist_ids) ? track.metadata.artist_ids[i] as string : undefined})) : [];
  const visitAlbum = () => {
    if (!track || release?.asset !== track.id) return;
    openAlbum({id: release.id, title: display(track.metadata.album), count: release.total, cover_id: track.id,
      artists: artists.map(a => a.name), artist_refs: artists, genres: [], duration: 0, year: Number(track.metadata.year) || null});
  };
  const dismissMenu = useCallback(() => setMenu(null), []);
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
      setLayout(next);
      setPreferences(v => ({...v, ...(next !== 'full' ? {mini: next} : {}), pinned}));
    } catch {if (mounted.current) setWindowError('창 크기를 바꾸지 못했습니다. 다시 시도하세요.');}
    finally {transition.current = false; if (mounted.current) setChanging(false);}
  }
  useEffect(() => {
    const back = () => {
      if(coverOpen){setCoverOpen(false);return true;}
      if (menu) {setMenu(null); return true;}
      if (mini) {void switchLayout('full'); return true;}
      return false;
    };
    window.MusicCorePlayerBack = back;
    return () => {if (window.MusicCorePlayerBack === back) delete window.MusicCorePlayerBack;};
  });
  const jump = async (target: RefObject<HTMLDivElement | null>) => {
    if (mini) await switchLayout('full');
    if(target===lyrics){const section=target.current?.querySelector<HTMLDetailsElement>('details.lyrics-panel');if(section)section.open=true;}
    requestAnimationFrame(() => {if (scroll.current && target.current) scroll.current.scrollTo({top: scroll.current.scrollTop + target.current.getBoundingClientRect().top - scroll.current.getBoundingClientRect().top - 20,
      behavior: 'instant'});});
  };
  const cover = <button className="player-cover-button" aria-label="앨범 커버 확대" disabled={!track} onClick={()=>setCoverOpen(true)}><AlbumArtwork api={api} size={960} assetId={track?.id} label={track ? display(track.metadata.album) : '앨범 커버'}/></button>;
  const info = <div className="playing-song-info"><div className="playing-song-heading"><p className="expanded-album">{track ? <button className="player-metadata-link" disabled={release?.asset !== track.id} onClick={visitAlbum}>{display(track.metadata.album)}</button> : '재생 큐'}</p>
    {!mini && <button className="icon-button" aria-label="앨범 곡 새로고침" disabled={!track} onClick={() => setRefresh(v => v + 1)}><RefreshCw size={17}/></button>}</div>
    <h2 title={track ? display(track.metadata.title) : ''}>{track ? display(track.metadata.title) : '선택된 곡 없음'}</h2>
    <p className="expanded-artist">{track ? artists.map((artist, i) => <span key={artist.id || `${artist.name}:${i}`}>{i > 0 && <span aria-hidden="true"> · </span>}<button className="player-metadata-link" onClick={() => openArtist(artist)}>{artist.name}</button></span>) : '라이브러리에서 곡을 선택하세요.'}</p></div>;
  const preference = track && <TrackPreferences key={track.id} api={api} assetId={track.id} changed={changed} showRating={preferences.rating}/>;
  return <section className={`now-playing-sheet layout-${layout} ${open ? 'is-open' : 'is-closing'}`} role="dialog" aria-modal="true" aria-labelledby="now-playing-title" ref={panelRef}
    onContextMenu={e => {if ((e.target as HTMLElement).closest('input,textarea,select')) return; e.preventDefault(); setMenu({x: e.clientX, y: e.clientY});}}>
    <header className="now-playing-header">
      <button className="icon-button" aria-label={mini ? '전체 재생 화면으로' : '재생 화면 닫기'} disabled={changing} onClick={() => mini ? void switchLayout('full') : close()}>{mini ? <Maximize2 size={20}/> : <ChevronDown size={26}/>}</button>
      <h1 id="now-playing-title">{mini ? '미니 재생기' : '지금 재생'}</h1>
      <div className="now-playing-shortcuts">
        {!mini && <><button className="icon-button" aria-label="가사로 이동" onClick={() => void jump(lyrics)}><AlignLeft size={20}/></button>
        <button className="icon-button" aria-label="재생 큐로 이동" onClick={() => void jump(queue)}><ListMusic size={20}/></button>
        <button className="icon-button" aria-label="미니 재생기로" disabled={changing} onClick={() => void switchLayout(preferences.mini)}><Minimize2 size={20}/></button></>}
        <button className="icon-button" aria-label="재생 중 추가 작업" aria-haspopup="dialog" onClick={()=>setToolsRequest(v=>v+1)}><MoreHorizontal size={22}/></button>
      </div>
    </header>
    {(error || windowError) && <p className="error player-error" role="alert">{windowError || error}</p>}
    <div className="now-playing-scroll" ref={scroll} hidden={mini}>
      <div className="now-playing-content">
        <section className="album-stage">
          <div className="album-stage-cover">{cover}<div className="expanded-lyrics" ref={lyrics}>{track ? <PlaybackLyrics key={track.id} data={lyricData} client={client} run={run}/> : <section className="lyrics-panel"><h3>가사</h3><p className="muted">선택된 곡 없음</p></section>}</div></div>
          <div className="album-stage-info">{info}{!mini && preference}<div ref={album}><AlbumTracks api={api} client={client} run={run} refresh={refresh} resolved={setRelease}/></div></div>
        </section>
        <div className="expanded-below">
          <div className="expanded-queue" ref={queue}><PlaybackQueue client={client} run={run}/></div>
        </div>
        <div className="expanded-format">{track && [display(track.metadata.codec), track.metadata.sample_rate ? `${Number(track.metadata.sample_rate)/1000} kHz` : '', track.metadata.bit_depth ? `${track.metadata.bit_depth} bit` : ''].filter(Boolean).join(' · ')}</div>

        <a className="player-licenses" href="/assets/third-party-notices.txt" target="_blank" rel="noreferrer">오픈소스 라이선스</a>
      </div>
    </div>
    {mini && <div className="mini-body">{layout !== 'compact' && <div className="mini-cover">{cover}</div>}<div className="mini-details">{info}{preference}</div></div>}
    <div className="playing-controls"><PlaybackTransport client={client} run={run}/><div className="playing-volume"><VolumeControl client={client}/><LyricsButton api={api} client={client} run={run} data={lyricData}/><PlaybackToolsButton client={client} api={api} openAction={toolsRequest} layoutAction={()=>setMenu({x:innerWidth-268,y:70})}/>{mini && <button className="icon-button" aria-label="앨범 곡 보기" onClick={() => void jump(album)}><Disc3 size={20}/></button>}</div>{!mini&&<OutputPicker client={client} run={run} openSettings={openSettings}/>}</div>
    {menu && <PlayerMenu point={menu} close={dismissMenu}>
      <p>레이아웃</p>
      {([['full', '앨범과 곡 목록'], ...Object.entries(miniLayouts)] as [PlayerLayout, string][]).map(([key, label]) => <button key={key} role="menuitemradio" aria-checked={layout === key} disabled={changing} onClick={() => void switchLayout(key)}><Check size={16} style={{visibility: layout === key ? 'visible' : 'hidden'}}/>{label}</button>)}
      <hr/><button role="menuitemcheckbox" aria-checked={preferences.rating} onClick={() => {setPreferences(v => ({...v, rating: !v.rating})); setMenu(null);}}><Check size={16} style={{visibility: preferences.rating ? 'visible' : 'hidden'}}/>별점 표시</button>
      {desktop && <button role="menuitemcheckbox" aria-checked={mini && preferences.pinned} disabled={!mini || changing} onClick={() => void switchLayout(layout, !preferences.pinned)}><Check size={16} style={{visibility: mini && preferences.pinned ? 'visible' : 'hidden'}}/>항상 위에 <small>미니 재생기</small></button>}
      <hr/><button role="menuitem" onClick={() => {setMenu(null); void jump(album);}}><Disc3 size={16}/>앨범 곡 보기</button>
      <button role="menuitem" onClick={() => {setMenu(null); void jump(lyrics);}}><AlignLeft size={16}/>가사 보기</button>
      <button role="menuitem" onClick={() => {setMenu(null); void jump(queue);}}><ListMusic size={16}/>재생 큐 보기</button>
    </PlayerMenu>}
    {coverOpen&&track&&<CoverLightbox api={api} assetId={track.id} label={display(track.metadata.album)} close={()=>setCoverOpen(false)}/>}
  </section>;
}
