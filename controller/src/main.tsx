import CountInput from './CountInput';
import PlaylistArtwork from './PlaylistArtwork';
import TitleExclusions from './TitleExclusions';
import TrackAnalysis from './TrackAnalysis';
import TrackRetention from './TrackRetention';
import SmartStoragePreview,{validSelectionStorage,type SelectionStorage} from './SmartStoragePreview';
import {smartPreviewQuery,smartStarters,validSmartLimit} from './smartPreview';
import {connectionRequest,restoreConnectionToken,playerConnection,packagedHost} from './connectionBridge';
import {directPermissionDenied,directProvider,type DirectConnectionState} from './api/musicProvider';
import {createDirectApi} from './api/directApi';
import {startOfflineAutoRefresh} from './playback/offlineAutoRefresh';
import {startLibraryScanMonitor} from './libraryScanMonitor';
import {startDirectConnectionMonitor} from './directConnectionMonitor';
import {useDisplayPreferences} from './displayPreferences';
import AlbumViewButtons from './AlbumViewButtons';
import {runBackAction,runOverlayBackAction} from './useBackAction';
import React, { useEffect, useLayoutEffect, useCallback, useMemo, useRef, useState } from "react";
import { createRoot } from "react-dom/client";
import {
  LibraryBig,
  Folder,
  ListMusic,
  SlidersHorizontal,
  Search,
  Plus,
  Undo2,
  ArrowUp,
  ArrowDown,
  X,
  Check,
  LogOut,
  Disc3,
  Server,
  RefreshCw,
  ChevronRight,
  Music2,
  Tags,
  Play,
  SkipForward,
  Pause,
  Menu,
  ArrowLeft,
  Headphones,
  Heart,
  Home,
  Shuffle,
  Users,
  Settings,
} from "lucide-react";
import Artwork, { ArtworkAuth, ArtworkUser, ArtworkVisibility, ArtworkNetwork } from './Artwork';
import {clearArtworkCache} from './artworkCache';
import AlbumCover from './AlbumCover';
import AlbumPreferences from './AlbumPreferences';
import AlbumBrowser from './AlbumBrowser';
import {deferredView} from './DeferredView';
import type {FolderLocation} from './FolderBrowser';
const FolderBrowser = React.lazy(()=>import('./FolderBrowser'));
import HomeMixes from './HomeMixes';
import PlayerUpdates from './PlayerUpdates';
import {albumTaste,tasteRule} from './homeMix';
import ArtistBrowser, {type ArtistRef} from './ArtistBrowser';
const ArtistCredits=deferredView(()=>import('./ArtistCredits'));
const ArtistSplit=deferredView(()=>import('./ArtistSplit'));
const ArtistInfo=deferredView(()=>import('./ArtistInfo'));
const ArtistResolve=deferredView(()=>import('./ArtistResolve'));
import SaveOffline from './SaveOffline';
const OfflineView=deferredView(()=>import('./OfflineView'));
import OfflineStartupView from './OfflineStartupView';
const PlayerOfflineView=deferredView(()=>import('./PlayerOfflineView'));
import type {RadioSeed} from './DiscoveryView';
const DiscoveryView=deferredView(()=>import('./DiscoveryView'));
const RandomMixView=deferredView(()=>import('./RandomMixView'));
import {ruleError} from './ruleValidation';
import { TrackPreferences, TrackLyrics } from './TrackExtras';
import InlinePreferences from './InlinePreferences';
import type { Album } from './AlbumBrowser';
const RuleEditor=deferredView(()=>import('./RuleEditor'));
import {CoreProvider} from './api/coreProvider';
const FilterPresets=deferredView(()=>import('./FilterPresets'));
import { artistRoleNames, condition, defaultRule, display, duration } from "./types";
import type { ArtistRole, Rule, Track, Playlist, Library, ScanJob, ScanSettings } from "./types";
import "./style.css";
import {installScrollbars} from './scrollbars';
import { createCoreApi } from "./api/client";
import { usePlayback } from "./playback/usePlayback";
const SettingsPage=deferredView(()=>import('./SettingsPage'));
const LibraryStorage=deferredView(()=>import('./LibraryStorage'));
import NowPlaying from './playback/NowPlaying';
import { PlaybackFooter, PlaybackQueue } from "./playback/PlaybackView";
import AlbumContinuation from "./playback/AlbumContinuation";
import TaskbarPreview from './playback/TaskbarPreview';
import QueuePanel from './playback/QueuePanel';
import { NativeEndpoint, nativeTransport } from './playback/NativeEndpoint';
import ListPagination, { usePageSize } from './ListPagination';
const PlaylistFiles=deferredView(()=>import('./PlaylistFiles'));
import { pageOffset, selectPage } from './listPage';

import { ScreenHistory, browserHistory, pageScroll, lockPageScroll } from './navigation';
declare global { interface Window { MusicCoreBack?: () => boolean } }
const UnifiedSearch=deferredView(()=>import('./UnifiedSearch'));
type Page = 'search' | 'folders' | 'favorites' | 'rated' | 'frequent' | 'library' | 'smart' | 'settings' | 'player-settings' | 'playlist' | 'queue' | 'albums' | 'random-albums' | 'album' | 'playlists' | 'home' | 'artists' | 'artist' | 'artist-albums' | 'offline' | 'discovery' | 'playlist-files';
type BrowseState = {query: string; sort: string; offset: number;seed?:string;filters?:Record<string,string>};
const emptyBrowse = (): BrowseState => ({query: '', sort: 'added', offset: 0});
type Screen = {folderLocation: FolderLocation; page: Page; album: Album | null; artist: ArtistRef | null; artistRole: ArtistRole | null; playlist: Playlist | null; radioSeed: RadioSeed | null;
  menuOpen: boolean; playerOpen: boolean; detail: Track | null; query: string; sort: string; offset: number; collectionOffset: number;
  rule: Rule; appliedRule: Rule | null; name: string; limit: number; browse: BrowseState; scroll: {x: number; y: number}};

type Status = {
  storage?:{state:string;unavailable_libraries:number;available:number;missing:number;basis:'last_scan'};
  user_id: string;
  admin: boolean;
  file_count: number;
  library_count: number;
  navidrome_configured: boolean;
  capabilities?: {discovery_analysis_retry?:boolean;autodj_addition_history?:boolean;discovery_track_analysis?:boolean;catalog_selection_storage?:boolean;artist_role_filter?: boolean;artist_album_role_filter?: boolean;offline_artist_selection?: boolean;offline_genre_selection?: boolean;offline_favorites_selection?: boolean;library_root_recovery?: boolean;library_verify_contents?: boolean;library_folder_scan?: boolean};
  auth_mode: "local" | "tailscale" | "token";
};
export function App() {
  const [folderLocation,setFolderLocation] = useState<FolderLocation>({library_id:null,path:''});
  useEffect(installScrollbars, []);
  const displayPreferences = useDisplayPreferences();
  const [token, setToken] = useState(
    sessionStorage.getItem("core-token") || "",
  );
  const [login, setLogin] = useState("");
  const [status, setStatus] = useState<Status | null>(null);
  const [checkingAccess, setCheckingAccess] = useState(true);
  const desktopCore = !!window.MusicCoreHost && playerConnection?.kind === 'core';
  // Keep the local adapter enabled across settings navigation and Core recovery.
  const [offlinePlayerEntered, setOfflinePlayerEntered] = useState(false);
  const [error, setError] = useState("");
  const [message, setMessage] = useState("");
  useEffect(() => {
    if (!message) return;
    const timer = window.setTimeout(() => setMessage(""), 6000);
    return () => window.clearTimeout(timer);
  }, [message]);
  const [busy, setBusy] = useState(0);
  const [catalogLoading, setCatalogLoading] = useState(false);
  const [page, setPage] = useState<Page>('home');
  const [browse, setBrowse] = useState<BrowseState>(emptyBrowse);
  const [album, setAlbum] = useState<Album | null>(null);
  const [artist, setArtist] = useState<ArtistRef | null>(null);
  const [artistRole, setArtistRole] = useState<ArtistRole | null>(null);
  const [radioSeed,setRadioSeed]=useState<RadioSeed|null>(null);
  const [playerOpen, setPlayerOpen] = useState(false);
  const [playerPresent, setPlayerPresent] = useState(false);
  const [queueOpen, setQueueOpen] = useState(false);
  const playerRef = useRef<HTMLElement>(null);
  useLayoutEffect(() => {
    if (playerOpen) { setPlayerPresent(true); return; }
    const timer = setTimeout(() => setPlayerPresent(false), window.matchMedia('(prefers-reduced-motion: reduce)').matches ? 0 : 220);
    return () => clearTimeout(timer);
  }, [playerOpen]);
  const [menuOpen, setMenuOpen] = useState(false);
  const [mobile, setMobile] = useState(() => window.matchMedia('(max-width: 760px)').matches);
  const sidebarRef = useRef<HTMLElement>(null), detailRef = useRef<HTMLElement>(null);
  const [libraries, setLibraries] = useState<Library[]>([]);
  const [scanJobs, setScanJobs] = useState<ScanJob[]>([]);
  const [scanSettings,setScanSettings]=useState<ScanSettings|null>(null);
  const kickScanPoll = useRef<() => void>(()=>{});
  const [playlists, setPlaylists] = useState<Playlist[]>([]);
  const [items, setItems] = useState<Track[]>([]);
  const [total, setTotal] = useState(0);
  const [smartMatches,setSmartMatches]=useState(0);
  const [smartStorage,setSmartStorage]=useState<{key:string;value:SelectionStorage|null}|null>(null);
  const [query, setQuery] = useState("");
  const [offset, setOffset] = useState(0);
  const [collectionOffset, setCollectionOffset] = useState(0);
  const collectionRef = useRef<HTMLElement>(null);
  const selectionRef = useRef<HTMLInputElement>(null);
  const [sort, setSort] = useState("title");
  const [rule, setRule] = useState<Rule>(defaultRule);
  const [appliedRule, setAppliedRule] = useState<Rule | null>(null);
  const smartRulePending=page==='smart'&&JSON.stringify(rule)!==JSON.stringify(appliedRule);
  useEffect(()=>{
    if(page!=='smart'||ruleError(rule)||!smartRulePending)return;
    const timer=setTimeout(()=>{setItems([]);setAppliedRule(structuredClone(rule));setOffset(0);},350);
    return()=>clearTimeout(timer);
  },[page,rule,smartRulePending]);
  const [selected, setSelected] = useState<Set<string>>(new Set());
  const [playlist, setPlaylist] = useState<Playlist | null>(null);
  const [playlistUndo,setPlaylistUndo]=useState<{before:Playlist;after:Playlist}|null>(null);
  const [name, setName] = useState("");
  const [limit, setLimit] = useState(100);
  const [detail, setDetail] = useState<Track | null>(null);
  const [tagText, setTagText] = useState("");
  const [provenance, setProvenance] = useState<unknown>(null);
  const [sourcePlaylists, setSourcePlaylists] = useState<
    { id: string; name: string; song_count: number }[]
  >([]);
  const [reload, setReload] = useState(0);
  const provider = useMemo(() => directProvider(), []);
  const remoteDirect=!!provider&&provider.kind!=='files';
  const [directConnection,setDirectConnection]=useState<DirectConnectionState>();
  const [directConnectionError,setDirectConnectionError]=useState('');
  const [directChecksEnabled,setDirectChecksEnabled]=useState(true);
  const directMonitor=useRef<ReturnType<typeof startDirectConnectionMonitor>|null>(null);
  const api = useMemo(() => provider ? createDirectApi(provider) : new CoreProvider(playerConnection?.id||location.origin,{ token: () => token, transport: NativeEndpoint.present() ? nativeTransport : undefined }).api, [token,provider]);
  const playback = usePlayback(api, !!status || offlinePlayerEntered, setError, token, !!status||!!provider,
    status&&!provider?JSON.stringify([playerConnection?.id||location.origin,status.user_id]):'');
  const canAutoRefresh=packagedHost()&&(provider?remoteDirect&&directConnection==='live':!!window.MusicCoreHost&&!!status);
  useEffect(()=>{if(canAutoRefresh)return startOfflineAutoRefresh(api);},[api,canAutoRefresh]);
  const [pageSize, setPageSize] = usePageSize();
  const currentPageSize = useRef(pageSize); currentPageSize.current = pageSize;
  const fullCollection = page === 'playlist' || page === 'album';
  const visibleOffset = fullCollection ? pageOffset(collectionOffset, items.length, pageSize) : offset;
  const albumHasDiscs = useMemo(()=>page==='album'&&items.some(item=>Number(item.metadata.disc_number)>1),[page,items]);
  const visibleItems = useMemo(() => fullCollection ? items.slice(visibleOffset, visibleOffset + pageSize) : items,
    [items, fullCollection, visibleOffset, pageSize]);
  useEffect(() => {
    if (selectionRef.current) selectionRef.current.indeterminate = visibleItems.some(t => selected.has(t.id)) && !visibleItems.every(t => selected.has(t.id));
  }, [visibleItems, selected]);
  useEffect(() => { setCollectionOffset(v => pageOffset(v, items.length, pageSize)); }, [items.length, pageSize]);
  function changeListPage(next: number) {
    if (fullCollection) setCollectionOffset(next); else setOffset(next);
    window.scrollTo({top: 0, behavior: 'instant'});
  }
  useEffect(() => {
    const media = window.matchMedia('(max-width: 760px)');
    const change = () => { setMobile(media.matches); if (!media.matches && currentScreen.current.menuOpen) navigation.current?.back(); };
    media.addEventListener('change', change);
    return () => media.removeEventListener('change', change);
  }, []);
  useEffect(() => {
    const region = playerPresent ? playerRef.current : detail ? detailRef.current : mobile && menuOpen ? sidebarRef.current : null;
    if (!region) return;
    const previous = document.activeElement as HTMLElement | null;
    const focusable = () => Array.from(region.querySelectorAll<HTMLElement>('button:not(:disabled),input:not(:disabled),select:not(:disabled),textarea,summary,[tabindex="0"]')).filter(el => el.getClientRects().length > 0);
    focusable()[0]?.focus();
    const keys = (e: KeyboardEvent) => {
      if (e.key === 'Escape' && !e.defaultPrevented) { e.preventDefault(); back(); }
      if (e.key === 'Tab') {
        const nodes = focusable(), first = nodes[0], last = nodes[nodes.length - 1];
        if (e.shiftKey && document.activeElement === first) { e.preventDefault(); last?.focus(); }
        else if (!e.shiftKey && document.activeElement === last) { e.preventDefault(); first?.focus(); }
      }
    };
    document.addEventListener('keydown', keys);
    return () => { document.removeEventListener('keydown', keys); previous?.focus({preventScroll: true}); };
  }, [!!detail, menuOpen, mobile, playerPresent]);
  const [canBack, setCanBack] = useState(false);
  const navigation = useRef<ScreenHistory<Screen> | null>(null);
  const snapshot: Screen = {folderLocation,page, album, artist, artistRole, playlist, radioSeed, menuOpen, playerOpen, detail, query, sort, offset,
    collectionOffset, rule, appliedRule, name, limit, browse, scroll: pageScroll()};
  const currentScreen = useRef(snapshot); currentScreen.current = snapshot;
  const pendingScroll = useRef<{x: number; y: number} | null>(null);
  const restoreScroll = useCallback(() => {
    const target = pendingScroll.current;
    if (!target) return;
    window.scrollTo({left: target.x, top: target.y, behavior: 'instant'});
    if (document.documentElement.scrollHeight - window.innerHeight >= target.y) pendingScroll.current = null;
  }, []);
  useLayoutEffect(() => {
    const nav = new ScreenHistory<Screen>(browserHistory,
      () => ({...currentScreen.current, scroll: pageScroll()}),
      value => {
        const before = currentScreen.current;
        setFolderLocation(value.folderLocation||{library_id:null,path:''}); setPage(value.page); setAlbum(value.album); setArtist(value.artist); setPlaylist(value.playlist); setRadioSeed(value.radioSeed);
        setArtistRole(value.artistRole??null);
        setMenuOpen(value.menuOpen); setPlayerOpen(value.playerOpen); setDetail(value.detail); setBrowse(value.browse);
        setQuery(value.query); setSort(value.sort); setOffset(Math.floor(value.offset / currentPageSize.current) * currentPageSize.current); setCollectionOffset(value.collectionOffset);
        setRule(value.rule); setAppliedRule(value.appliedRule); setName(value.name); setLimit(value.limit);
        if (before.page !== value.page || before.album?.id !== value.album?.id || before.playlist?.id !== value.playlist?.id || before.artist?.id !== value.artist?.id || before.artist?.name !== value.artist?.name || before.artistRole !== (value.artistRole??null)) {
          setItems([]); setTotal(0); setSelected(new Set()); setError('');
          setCatalogLoading(['library', 'smart', 'playlist', 'album', 'artist'].includes(value.page));
        }
        pendingScroll.current = value.scroll;
      }, setCanBack);
    navigation.current = nav;
    const back = () => {
      if(runOverlayBackAction())return true;
      if (window.MusicCorePlayerBack?.()) return true;
      const popup = document.querySelector<HTMLDetailsElement>('.output-picker[open]');
      if (popup) { popup.open = false; return true; }
      if (!currentScreen.current.playerOpen && !currentScreen.current.menuOpen && !currentScreen.current.detail && runBackAction()) return true;
      return nav.back();
    };
    window.MusicCoreBack = back;
    return () => { nav.dispose(); navigation.current = null; if (window.MusicCoreBack === back) delete window.MusicCoreBack; };
  }, []);
  useLayoutEffect(() => {
    if (detail || mobile && menuOpen || playerPresent) return lockPageScroll();
  }, [!!detail || mobile && menuOpen || playerPresent]);
  useLayoutEffect(() => { if (!detail && !menuOpen && !playerPresent) restoreScroll(); }, [page, album, artist, playlist, items, menuOpen, detail, playerPresent, restoreScroll]);
  function back() { return window.MusicCoreBack?.() || false; }
  function openPlayer() {
    if (!playerOpen) navigation.current?.open({...currentScreen.current, scroll: pageScroll(), menuOpen: false, detail: null, playerOpen: true}, true, menuOpen);
  }
  function openMenu() {
    if (!menuOpen) navigation.current?.open({...currentScreen.current, scroll: pageScroll(), menuOpen: true}, true);
  }
  async function run(fn: () => Promise<void>) {
    setBusy((b) => b + 1);
    setError("");
    setMessage("");
    try {
      await fn();
    } catch (e) {
      setError(e instanceof Error ? e.message : "연결을 확인하세요.");
    } finally {
      setBusy((b) => b - 1);
    }
  }
  async function refresh(signal?: AbortSignal) {
    if(remoteDirect){
      if(directMonitor.current)await directMonitor.current.check(true);
      else setDirectChecksEnabled(true);
      return;
    }
    const [s, l, p] = await Promise.all([
      api<Status>("/status", "GET", undefined, {signal}),
      api<Library[]>("/libraries", "GET", undefined, {signal}),
      api<Playlist[]>("/playlists", "GET", undefined, {signal}),
    ]);
    if (signal?.aborted) return;
    setStatus(s);
    setLibraries(l);
    setPlaylists(p);
  }
  useEffect(()=>{const changed=()=>setReload(v=>v+1);window.addEventListener('music-core-records-imported',changed);return()=>window.removeEventListener('music-core-records-imported',changed);},[]);
  useEffect(()=>{
    if(!remoteDirect||!directChecksEnabled)return;
    let previous:DirectConnectionState|undefined,permissionDenied=false;
    const monitor=startDirectConnectionMonitor(async(signal,manual)=>{
      if(signal.aborted||(!manual&&permissionDenied))return;
      let next:Status & {direct_connection:DirectConnectionState};
      try{next=await api<typeof next>('/status','GET',undefined,{signal});}
      catch(failure){
        if(signal.aborted)return;
        permissionDenied=directPermissionDenied(failure);
        setDirectConnectionError(failure instanceof Error?failure.message:'연결을 확인하세요.');
        if(previous)setOfflinePlayerEntered(true);
        previous=undefined;
        setDirectConnection(undefined);
        setStatus(null);
        return;
      }
      if(signal.aborted)return;
      permissionDenied=false;
      setDirectConnectionError('');
      const connection=next.direct_connection;
      const recovered=previous!=='live'&&connection==='live';
      const readCatalog=manual||!previous||recovered;
      previous=connection;
      setDirectConnection(connection);
      // Keep the current view and selection stable when only reachability changes.
      setStatus(current=>current?.user_id===next.user_id&&current.file_count===next.file_count?current:next);
      if(recovered)setReload(v=>v+1);
      if(!readCatalog)return;
      const [libraries,playlists]=await Promise.allSettled([
        api<Library[]>('/libraries','GET',undefined,{signal}),
        api<Playlist[]>('/playlists','GET',undefined,{signal}),
      ]);
      if(signal.aborted)return;
      if(libraries.status==='fulfilled')setLibraries(libraries.value);
      if(playlists.status==='fulfilled')setPlaylists(playlists.value);
      else if(directPermissionDenied(playlists.reason))setPlaylists([]);
    });
    directMonitor.current=monitor;
    setCheckingAccess(true);
    void monitor.check(true).finally(()=>{if(directMonitor.current===monitor)setCheckingAccess(false);});
    return ()=>{directMonitor.current=null;monitor.stop();};
  },[api,remoteDirect,directChecksEnabled]);
  useEffect(() => {
    if(remoteDirect)return;
    setCheckingAccess(true);
    setError("");
    const abort = new AbortController();
    void refresh(abort.signal)
      .catch((e: Error & { status?: number }) => {
        if (abort.signal.aborted) return;
        if (e.status === 401 && token && !provider) {
          sessionStorage.removeItem("core-token");
          setToken("");
        } else if (e.status !== 401 || provider) {
          setError(e.message || "연결을 확인하세요.");
        }
      })
      .finally(() => { if (!abort.signal.aborted) setCheckingAccess(false); });
    return () => abort.abort();
  }, [token,remoteDirect]);
  useEffect(() => {
    if (!status?.admin) return;
    const monitor = startLibraryScanMonitor(api,
      (jobs, settings) => {
        setScanJobs(jobs);
        if (settings) setScanSettings(settings);
      },
      async signal => {
        await refresh(signal);
        if (!signal.aborted) setReload(v => v + 1);
      },
      error => setError(error instanceof Error ? error.message : "스캔 상태를 확인할 수 없습니다."),
    );
    kickScanPoll.current = monitor.kick;
    return () => {
      monitor.stop();
      kickScanPoll.current = () => {};
    };
  }, [api, status?.user_id, status?.admin]);
  const smartStorageKey=JSON.stringify([status?.user_id,appliedRule,sort,limit]);
  const artistRoleEnabled = status?.capabilities?.artist_role_filter === true;
  const albumRoleEnabled = artistRoleEnabled && status?.capabilities?.artist_album_role_filter === true;
  const catalogRole = page === 'artist' && artistRoleEnabled && artist?.id ? artistRole || undefined : undefined;
  const albumRole = page === 'artist-albums' && albumRoleEnabled && artist?.id ? artistRole || undefined : undefined;
  const artistScope = page === 'artist' ? {artist_id:artist?.id,artist_name:artist?.id?undefined:artist?.name,artist_role:catalogRole} : {};
  useEffect(() => {
    if (!status || ['search', 'folders', 'settings', 'player-settings', 'queue', 'albums', 'random-albums', 'playlists', 'home', 'artists', 'artist-albums', 'offline', 'discovery', 'playlist-files'].includes(page)) return;
    if(page==='smart'&&!validSmartLimit(limit)){setItems([]);setTotal(0);setCatalogLoading(false);return;}
    setCatalogLoading(true);
    const abort = new AbortController();
    setError("");
    setSelected(new Set());
    const timer = setTimeout(
      () =>
        void (async () => {
          const result =
            page === "playlist" && playlist
              ? await api<{ items: Track[]; total: number;selection_storage?:SelectionStorage }>(
                  `/playlists/${playlist.id}/items`, "GET", undefined, {signal: abort.signal},
                )
              : await api<{ items: Track[]; total: number;selection_storage?:SelectionStorage }>(
                  "/catalog/query",
                  "POST",
                  {
                    query,
                    sort_by: page === 'frequent' ? 'total_play_count' : sort,
                    descending: page === 'frequent' || sort === 'total_play_count',
                    offset,
                    limit: page === 'album' ? 5000 : pageSize,
                    release_id: page === 'album' ? album?.id : undefined,
                    ...artistScope,
                    rule: page === "favorites" ? tasteRule("favorite") : page === "rated" ? tasteRule("rated") : page === "smart" || page === 'album' ? appliedRule : page === "frequent" ? {kind:"condition",field:"total_play_count",op:"gt",value:0} : null,
                    include_unavailable: page !== "smart" && page !== "artist",
                    ...(page==='smart'?smartPreviewQuery(appliedRule,sort,limit,offset,pageSize):{}),
                    ...(page==='smart'&&status.capabilities?.catalog_selection_storage?{selection_limit:limit}:{}),
                  }, {signal: abort.signal},
                );
          if (abort.signal.aborted) return;
          setItems(page === 'album' ? result.items.sort((a, b) =>
            (Number(a.metadata.disc_number) || 1) - (Number(b.metadata.disc_number) || 1) ||
            (Number(a.metadata.track_number) || 0) - (Number(b.metadata.track_number) || 0) ||
            display(a.metadata.title).localeCompare(display(b.metadata.title))) : result.items);
          setTotal(page==='smart'?Math.min(result.total,limit):result.total);
          if(page==='smart'){setSmartMatches(result.total);setSmartStorage({key:smartStorageKey,value:validSelectionStorage(result.selection_storage)?result.selection_storage:null});}
          setSelected(new Set());
        })().catch(e => { if (!abort.signal.aborted) { setError(e instanceof Error ? e.message : "연결을 확인하세요."); setItems([]); setTotal(0);setSmartStorage(null); } })
          .finally(() => { if (!abort.signal.aborted) setCatalogLoading(false); }),
      180,
    );
    return () => {
      clearTimeout(timer);
      abort.abort();
    };
  }, [api, status, page, playlist?.id, album?.id, artist?.id, artist?.name, catalogRole, query, sort, offset, appliedRule, reload, pageSize, limit]);
  function navigate(next: Page, p: Playlist | null = null, extra: Partial<Screen> = {}, preserveOverlay = false) {
    const value: Screen = {...currentScreen.current, page: next, playlist: p, menuOpen: false, playerOpen: false, detail: null,
      query: '', offset: 0, collectionOffset: 0, artistRole: null, browse: emptyBrowse(), appliedRule: next==='album'?null:currentScreen.current.appliedRule, scroll: {x: 0, y: 0}, ...extra};
    if (next === 'smart') Object.assign(value, {rule: p?.rule || defaultRule(), appliedRule: p?.rule || null,
      name: p?.name || '', limit: p?.limit || 100, sort: p?.sort_by || 'title', ...extra});
    if (page === next && playlist?.id === p?.id && !Object.keys(extra).length && !playerOpen && !detail) {
      if (menuOpen) back();
      return;
    }
    navigation.current?.open(value, false, false, preserveOverlay);
  }
  useEffect(()=>{
    const shortcut=(event:KeyboardEvent)=>{
      if(!status||event.repeat||event.isComposing||event.altKey||!(event.ctrlKey||event.metaKey)||event.key.toLowerCase()!=='k'||playerOpen||detail||document.querySelector('[aria-modal="true"]'))return;
      event.preventDefault();
      if(page==='search')document.getElementById('music-search')?.focus();
      else navigate('search');
    };
    window.addEventListener('keydown',shortcut);
    return()=>window.removeEventListener('keydown',shortcut);
  });
  function openArtist(value: ArtistRef, role?: ArtistRole, preserveOverlay = false) {
    if (role && value.id && artistRoleEnabled) {
      navigate('artist', null, {artist: value, artistRole: role}, preserveOverlay);
      return;
    }
    navigate('artist-albums', null, {artist: value, browse: {...emptyBrowse(), sort: 'title'}}, preserveOverlay);
  }
  function selectArtistRole(role:ArtistRole|null) {
    if(!artist?.id || !artistRoleEnabled)return;
    const view = page==='artist-albums' && albumRoleEnabled ? 'artist-albums' : 'artist';
    if(page===view && artistRole===role)return;
    if(view==='artist-albums')navigate(view, null, {artist,artistRole:role,browse:{...browse,offset:0}});
    else navigate(view, null, {artist,artistRole:role,query:page==='artist'?query:''});
  }
  function switchArtistView(view:'artist'|'artist-albums') {
    if(!artist || page===view)return;
    navigate(view, null, {artist,artistRole:view==='artist-albums'&&!albumRoleEnabled?null:artistRole,
      browse:{...emptyBrowse(),sort:'title'}});
  }
  function showDetail(t: Track) {
    navigation.current?.open({...currentScreen.current, scroll: pageScroll(), detail: t}, true);
    setTagText(
      Object.entries(t.user_tags)
        .map(([k, v]) => `${k}: ${v.join(", ")}`)
        .join("\n"),
    );
    setProvenance(null);
  }
  useEffect(() => {
    if (!detail) return;
    const abort = new AbortController();
    void api(`/assets/${detail.id}/provenance`, 'GET', undefined, {signal: abort.signal})
      .then(value => { if (!abort.signal.aborted) setProvenance(value); })
      .catch(e => { if (!abort.signal.aborted) setError(e.message); });
    return () => abort.abort();
  }, [api, detail?.id]);
  async function saveTags() {
    if (!detail) return;
    await run(async () => {
      const values: Record<string, string[]> = {};
      for (const line of tagText.split("\n").filter((l) => l.trim())) {
        const index = line.indexOf(":");
        if (index < 1)
          throw new Error("태그는 이름: 값1, 값2 형식으로 입력하세요.");
        const key = line.slice(0, index).trim();
        if (values[key])
          throw new Error("같은 태그 이름은 한 줄에 모아주세요.");
        values[key] = line
          .slice(index + 1)
          .split(",")
          .map((s) => s.trim())
          .filter(Boolean);
      }
      const result = await api<{ version: number }>(
        `/assets/${detail.id}/user-tags`,
        "PUT",
        { values, expected_version: detail.user_tags_version },
      );
      setDetail({
        ...detail,
        user_tags: values,
        user_tags_version: result.version,
      });
      setReload((v) => v + 1);
      setMessage("사용자 태그를 저장했습니다.");
    });
  }
  async function saveSmart() {
    await run(async () => {
      if (!name.trim()) throw new Error("재생 목록 이름을 입력하세요.");
      if(!validSmartLimit(limit))throw Error("최대 곡 수는 1~5,000 사이의 정수로 입력하세요.");
      const p = await api<Playlist>(
        playlist ? `/playlists/${playlist.id}` : "/playlists",
        playlist ? "PUT" : "POST",
        {
          name,
          kind: "SMART",
          rule,
          sort_by: sort,
          limit,
          ...(playlist ? { expected_version: playlist.version } : {}),
        },
      );
      await refresh();
      setPlaylistUndo(null);
      navigate("playlist", p);
      setMessage("스마트 재생 목록을 저장했습니다.");
    });
  }
  async function createStatic() {
    await run(async () => {
      if (!name.trim()) throw new Error("재생 목록 이름을 입력하세요.");
      const p = await api<Playlist>("/playlists", "POST", {
        name,
        kind: "STATIC",
        entries: [...selected],
      });
      await refresh();
      setName("");
      navigate("playlist", p);
    });
  }
  async function saveStatic(p:Playlist,entries:string[],remember=true) {
    const next=await api<Playlist>(`/playlists/${p.id}`, 'PUT', {name:p.name,kind:'STATIC',entries,sort_by:p.sort_by,limit:p.limit,expected_version:p.version});
    if(remember)setPlaylistUndo({before:p,after:next});
    setPlaylist(old=>old?.id===next.id?next:old);
    setPlaylists(old=>old.map(v=>v.id===next.id?next:v));setReload(v=>v+1);return next;
  }
  async function editStatic(entries:string[]) {if(playlist)await run(async()=>{await saveStatic(playlist,entries);});}
  async function undoPlaylist() {
    if(!playlistUndo)return;
    await run(async()=>{
      const {before,after}=playlistUndo,current=await api<Playlist>(`/playlists/${after.id}`);
      if(current.version!==after.version||JSON.stringify(current.entries)!==JSON.stringify(after.entries)||current.name!==after.name)
        throw Error('다른 곳에서 재생목록이 변경됐습니다. 새로 불러오세요.');
      await saveStatic(current,before.entries,false);setPlaylistUndo(null);setMessage('마지막 재생목록 편집을 되돌렸습니다.');
    });
  }
  async function startTrack(t: Track, newQueue?: Track[], index?: number) {
    await run(async () => {
      if (query.trim() && !fullCollection) {
        await playback.replace({asset_ids:[t.id]});
        return;
      }
      if (['library','frequent','smart','artist','favorites','rated'].includes(page)) {
        await playback.act('replace', {source:{catalog_query:{query,
          sort_by:page==='frequent'?'total_play_count':sort,
          descending:page==='frequent'||sort==='total_play_count',
          ...artistScope,
          rule:page==='favorites'?tasteRule('favorite'):page==='rated'?tasteRule('rated'):page==='smart'?appliedRule:page==='frequent'?{kind:'condition',field:'total_play_count',op:'gt',value:0}:null}},start_asset_id:t.id});
        return;
      }
      const source = page === "playlist" && playlist
        ? { playlist_id: playlist.id, expected_playlist_version: playlist.version }
        : { asset_ids: (newQueue || [t]).map(track => track.id) };
      await playback.replace(source, index || 0);
    });
  }
  function logout() {
    if(remoteDirect){
      directMonitor.current?.stop();
      setDirectChecksEnabled(false);
      setCheckingAccess(false);
      setDirectConnection(undefined);
      setDirectConnectionError('');
    }
    navigation.current?.reset({...currentScreen.current, page: 'home', playlist: null, album: null, artist: null, artistRole: null,
      detail: null, menuOpen: false, playerOpen: false, radioSeed: null, browse: emptyBrowse(), query: '', rule: defaultRule(), appliedRule: null, name: '', scroll: {x: 0, y: 0}});
    setPlaylistUndo(null);
    playback.stopLocal();
    clearArtworkCache();
    setToken("");
    setStatus(null);
    setOfflinePlayerEntered(false);
    sessionStorage.removeItem("core-token");
  }
  const randomSource = page === 'playlist' && playlist ? {playlist_id: playlist.id, expected_playlist_version: playlist.version}
    : page === 'album' && album ? {catalog: {kind: 'album' as const, album_id: album.id}}
    : catalogRole || albumRole ? {catalog_query:{query:catalogRole?query:undefined,artist_id:artist?.id,artist_role:catalogRole||albumRole}}
    : (page === 'artist' || page === 'artist-albums') && artist ? {catalog: artist.id ? {kind: 'artist' as const, artist_id: artist.id} : {kind: 'artist' as const, artist: artist.name}}
    : null;
  const randomLabel = catalogRole || albumRole ? '선택 역할 랜덤 재생' : page === 'album' ? '앨범 랜덤 재생' : (page === 'artist' || page === 'artist-albums') ? '아티스트 랜덤 재생' : page === 'playlist' ? '재생목록 랜덤 재생' : '전체 곡 랜덤 재생';
  const offlineRole=catalogRole||albumRole;
  const artistOffline=!provider&&status?.capabilities?.offline_artist_selection&&artist?.id&&(page==='artist'||page==='artist-albums');
  const directArtistOffline=provider?.kind==='subsonic'&&artist?.id&&(page==='artist'||page==='artist-albums');
  const genreOffline=provider?provider.kind==='subsonic':status?.capabilities?.offline_genre_selection;
  const favoritesOffline=provider?provider.kind==='subsonic':status?.capabilities?.offline_favorites_selection;
  const offlineGenre=page==='albums'&&genreOffline?browse.filters?.genre:undefined;
  const genrePlanName=offlineGenre?`장르 · ${offlineGenre}`:'';
  const title =
    page === 'search' ? '검색' : page === 'folders' ? '폴더' : page === 'favorites' ? '좋아요' : page === 'rated' ? '높은 별점 곡' : page === 'frequent' ? '즐겨 듣는 곡' : page === 'playlist-files' ? '재생목록 파일' : page === 'discovery' ? '믹스·라디오' : page === 'offline' ? '저장된 음악' : page === 'artists' ? '아티스트' : (page === 'artist' || page === 'artist-albums') ? artist?.name || '아티스트' : page === 'home' ? '홈' : page === 'random-albums' ? '랜덤 믹스' : page === 'albums' ? '앨범' : page === 'album' ? album?.title || '앨범' : page === 'playlists' ? '재생목록' : page === "library"
      ? "모든 곡"
      : page === "smart"
        ? "스마트 재생 목록"
        : page === 'player-settings' ? '설정' : page === "settings"
          ? "설정"
          : page === "queue" ? "지금 재생" : playlist?.name || "재생 목록";
  const description =
    page === 'album' ? `${display(album?.artists)} · ${album?.count || 0}곡${album?.year ? ` · ${album.year}` : ''}`
      : page === 'playlists' ? `${playlists.length}개 목록`
      : page === 'library' ? null
      : page === 'smart' ? '저장한 조건에 맞는 곡으로 목록을 자동 갱신합니다.'
      : page === 'playlist' ? `${total}곡${playlist?.kind === 'SMART' ? ' · 스마트 재생목록' : ''}`
      : null;
  const breadcrumbs: {label:string;page?:Page}[] = page==='home' ? [{label:'홈'}] : [
    {label:'홈',page:'home'},
    ...(page==='album'?[{label:'앨범',page:'albums' as Page}]:page==='artist'||page==='artist-albums'?[{label:'아티스트',page:'artists' as Page}]:page==='playlist'||page==='smart'?[{label:'재생목록',page:'playlists' as Page}]:[]),
    {label:title},
  ];
  function watchScan(job:ScanJob) {
    kickScanPoll.current();
    setScanJobs(jobs=>[job,...jobs.filter(existing=>existing.id!==job.id)]);
  }
  const canScanFolder=status?.admin&&status.capabilities?.library_folder_scan&&
    libraries.some(l=>l.id===folderLocation.library_id&&l.kind!=='navidrome'&&l.status!=='unavailable');
  const folderScanJob=scanJobs.find(job=>job.library_id===folderLocation.library_id);
  const libraryContent = status ? <>
    <LibraryStorage retrySubmitted={watchScan} api={api} libraries={libraries.filter(l=>!status.admin||l.kind!=='navidrome')} admin={status.admin} busy={!!busy} scanJobs={scanJobs} scanSettings={scanSettings} navidromeConfigured={status.navidrome_configured}
      canVerifyContents={status.capabilities?.library_verify_contents}
      scan={(id,verifyContents)=>void run(async()=>{
        const result=await api<ScanJob>(`/libraries/${id}/${verifyContents?'verify-scan':'scans'}`,'POST');
        watchScan(result);
        setMessage(`${verifyContents?'원본 검증':'백그라운드'} 스캔을 시작했습니다. 화면을 닫아도 계속 진행합니다.`);
      })}
      recoverRoot={status.capabilities?.library_root_recovery ? (id,verificationID)=>void run(async()=>{
        const job=await api<ScanJob>(`/libraries/${id}/root-recovery`,'POST',verificationID?{verification_id:verificationID}:{});
        watchScan(job);
      }) : undefined}
      add={value=>void run(async()=>{await api('/libraries','POST',value);await refresh();setMessage('음악 폴더를 등록했습니다. 스캔을 실행하면 음악이 나타납니다.');})}
      pickLocalFolder={playerConnection?.kind==='local'&&window.MusicCoreHost ? ()=>void run(async()=>{
        const result=await connectionRequest<{cancelled:true}|{cancelled:false;job:ScanJob}>('local-add');
        if(result.cancelled)return;
        watchScan(result.job);
        await refresh();setMessage('음악 폴더를 등록하고 스캔을 시작했습니다.');
      }) : undefined}
      link={(id,verify)=>void run(async()=>{
        const result=await api<{mapped:number;states_updated:number;ambiguous:number;unmatched:number;state_conflicts:number}>('/providers/navidrome/sync','POST',{library_id:id,verify_duplicate_paths:verify});
        await refresh();setMessage(`새로 연결 ${result.mapped}곡 · 정보 확인 ${result.states_updated}곡 · 일치하는 파일 없음 ${result.unmatched}곡 · 연결 보류 ${result.ambiguous}곡 (사용자 정보 충돌 ${result.state_conflicts}곡)`);
      })}/>
    {status.admin&&status.navidrome_configured&&<details className="storage-disclosure legacy-provider"><summary><Server size={20}/><strong>서버에 등록된 Navidrome 연결</strong><ChevronRight size={17} className="disclosure-chevron"/></summary><div className="storage-disclosure-body">
              {status.admin && status.navidrome_configured && (
                <button
                  disabled={!!busy}
                  onClick={() =>
                    void run(async () => {
                      setMessage(
                        `Navidrome 연결 확인: ${JSON.stringify(await api("/providers/navidrome/probe", "POST"))}`,
                      );
                      setSourcePlaylists(
                        await api("/providers/navidrome/playlists"),
                      );
                    })
                  }
                >
                  연결 확인
                </button>
              )}
              {sourcePlaylists.map((p) => (
                <div className="source-playlist" key={p.id}>
                  <span>
                    {p.name} · {p.song_count}곡
                  </span>
                  <button
                    disabled={!!busy}
                    onClick={() =>
                      void run(async () => {
                        const copy = await api<Playlist>(
                          `/providers/navidrome/playlists/${encodeURIComponent(p.id)}/copy`,
                          "POST",
                        );
                        await refresh();
                        navigate("playlist", copy);
                        setMessage("Core에 편집 가능한 사본을 만들었습니다.");
                      })
                    }
                  >
                    Core에 사본 만들기
                  </button>
                </div>
              ))}

    </div></details>}
  </> : undefined;
  function enterOfflinePage(next: 'offline' | 'settings' | 'player-settings') {
    if (desktopCore||provider) setOfflinePlayerEntered(true);
    navigate(next);
  }
  const offlineStartup = !status && offlinePlayerEntered;
  const cachedDirect=remoteDirect&&directConnection==='cached';
  if (!status && !offlinePlayerEntered && page==='offline' && NativeEndpoint.present()) return <main className="offline-standalone"><OfflineView back={()=>{navigate('home');setCheckingAccess(true);void refresh().catch(e=>setError(e.message)).finally(()=>setCheckingAccess(false));}}/></main>;
  if(!status && !offlinePlayerEntered && (page==='player-settings'||page==='settings'))return <main className="offline-standalone"><button onClick={()=>back()}><ArrowLeft size={18}/>이전 화면으로</button><h1>설정</h1><SettingsPage playback={playback} api={api} profileId={playback.qualityProfileId} userId="offline" online={false} pageSize={pageSize} resize={setPageSize} openOffline={()=>navigate('offline')} libraryContent={libraryContent}/></main>;
  if (!status && !offlinePlayerEntered && checkingAccess)
    return (
      <main className="login">
        <div className="login-card">
          <div className="brand">
            <Disc3 /> MUSIC CORE
          </div>
          <p role="status">서버에 연결 중…</p>
          {(NativeEndpoint.present()||desktopCore||provider)&&<button onClick={()=>enterOfflinePage('offline')}>저장된 음악</button>}
          <button onClick={()=>enterOfflinePage(provider?'settings':'player-settings')}>설정·저장소</button>
        </div>
      </main>
    );
  if(!status&&!offlinePlayerEntered&&provider)return (
    <main className="login">
      <div className="login-card">
        <div className="brand"><Disc3/> MUSIC CORE</div>
        <h1>음악 소스 연결</h1>
        <p>{playerConnection?.name}에 연결하지 못했습니다.</p>
        {(directConnectionError||error)&&<p role="alert" className="error">{directConnectionError||error}</p>}
        <div className="row">
          <button disabled={!!busy} onClick={()=>void run(refresh)}>다시 연결</button>
          <button onClick={()=>enterOfflinePage('offline')}>저장된 음악</button>
        </div>
        <button onClick={()=>enterOfflinePage('settings')}>설정·저장소</button>
      </div>
    </main>
  );
  if (!status && !offlinePlayerEntered)
    return (
      <main className="login">
        <div className="login-card">
          <div className="brand">
            <Disc3 /> MUSIC CORE
          </div>
          <h1>Music Core 접속</h1>
          {(NativeEndpoint.present()||desktopCore)&&<div className="row"><button onClick={()=>enterOfflinePage('offline')}>저장된 음악</button><button disabled={!!busy} onClick={()=>void run(refresh)}>다시 연결</button></div>}
          <button onClick={()=>enterOfflinePage('player-settings')}>설정·저장소</button>
          <p>
            서버가 이 기기의 자동 인증을 허용하면 바로 연결됩니다.
            <br />
            다른 접속 경로에서는 Core 토큰을 입력하세요.
          </p>
          <form
            onSubmit={(e) => {
              e.preventDefault();
              setToken(login.trim());
              sessionStorage.setItem("core-token", login.trim());
            }}
          >
            <label>
              Core 접속 토큰
              <input
                type="password"
                autoComplete="off"
                value={login}
                onChange={(e) => setLogin(e.target.value)}
                required
              />
            </label>
            <button className="primary" disabled={!!busy}>
              접속 <ChevronRight size={18} />
            </button>
          </form>
          {error && (
            <p role="alert" className="error">
              {error}
            </p>
          )}
          <small>개인 음악 라이브러리 · 개발 미리보기</small>
        </div>
      </main>
    );
  return (
    <ArtworkAuth.Provider value={token}><ArtworkUser.Provider value={status?.user_id || playerConnection?.id || 'offline'}><ArtworkNetwork.Provider value={!cachedDirect&&(!offlineStartup||!provider)}>
    <PlayerUpdates/>
    <TaskbarPreview client={playback} run={work=>void run(async()=>{await work();})}/>
    <div className={`shell ${offlineStartup ? 'offline-startup-shell' : ''} ${menuOpen ? 'menu-open' : ''} ${displayPreferences.collapsed ? 'sidebar-collapsed' : ''}`}>
      {menuOpen && <button className="nav-backdrop" aria-label="메뉴 닫기" onClick={() => back()} />}
      {status && <aside className="sidebar" aria-label="음악 탐색" ref={sidebarRef} inert={playerPresent || !!detail || mobile && !menuOpen} role={mobile && menuOpen ? 'dialog' : undefined} aria-modal={mobile && menuOpen ? true : undefined}>
        <div className="sidebar-top">
          <button className="sidebar-toggle icon-button" aria-label={displayPreferences.collapsed ? '탐색 메뉴 펼치기' : '탐색 메뉴 접기'} title={displayPreferences.collapsed ? '탐색 메뉴 펼치기' : '탐색 메뉴 접기'} aria-expanded={!displayPreferences.collapsed} onClick={() => displayPreferences.collapse(!displayPreferences.collapsed)}><Menu size={22}/></button>
          <div className="brand"><Disc3 size={23}/> <span>MUSIC CORE</span></div>
        </div>
        {mobile && <button className="mobile-nav-close" onClick={() => back()}><X size={17} />메뉴 닫기</button>}
        <div className="sidebar-scroll"><div className="sidebar-label">라이브러리</div>
        <nav>
          <button className={page === 'home' ? 'active' : ''} title="홈" onClick={() => navigate('home')}><Home size={19} />홈</button>
          <button className={page==='search'?'active':''} title="검색" onClick={()=>navigate('search')}><Search size={19}/>검색</button>
          <button className={page === 'albums' || page === 'album' ? 'active' : ''} title="앨범" onClick={() => navigate('albums')}><Disc3 size={19} />앨범</button>
          <button className={page === 'artists' || page === 'artist' || page === 'artist-albums' ? 'active' : ''} title="아티스트" onClick={() => navigate('artists')}><Users size={19} />아티스트</button>
          <button
            className={page === "library" ? "active" : ""}
            title="모든 곡" onClick={() => navigate("library")}
          >
            <LibraryBig size={19} /> 모든 곡
          </button>
          <button className={page==='random-albums'?'active':''} title="랜덤 믹스" onClick={()=>navigate('random-albums',null,{browse:{...emptyBrowse(),sort:'random',seed:crypto.randomUUID()}})}><Shuffle size={19}/>랜덤 믹스</button>
          <button className={page==='favorites'?'active':''} title="좋아요" onClick={()=>navigate('favorites')}><Heart size={19}/>좋아요</button>
          <button className={page === 'frequent' ? 'active' : ''} title="즐겨 듣는 곡" onClick={() => navigate('frequent')}><Headphones size={19}/>즐겨 듣는 곡</button>
          {!provider&&<button className={page === 'discovery' ? 'active' : ''} title="믹스·라디오" onClick={() => {navigate('discovery', null, {radioSeed: null});}}><SlidersHorizontal size={19}/>믹스·라디오</button>}
          <button className={page === 'playlists' || page === 'playlist' ? 'active' : ''} title="나의 재생목록" onClick={() => navigate('playlists')}><ListMusic size={19} /><span>나의 재생목록</span><span className="nav-count">{playlists.length}</span></button>
          <button className={page==='folders'?'active':''} title="폴더" onClick={()=>navigate('folders',null,{folderLocation:{library_id:null,path:''}})}><Folder size={19}/>폴더</button>
        </nav>
        </div><div className="sidebar-bottom"><button className={page==='player-settings'||page==='settings'?'active':''} title="설정" onClick={()=>navigate('player-settings')}><Settings size={19}/>설정</button>
          <div className={`connection${cachedDirect?' connection-cached':''}`}>
            <i />{" "}
            {status.auth_mode === "local"
              ? "자동 연결"
              : status.auth_mode === "tailscale"
                ? "자동 연결"
                : (provider?`${playerConnection?.name||"음악 서버"} ${cachedDirect?'연결 끊김':'연결됨'}`:"Core 연결됨")}{" "}
            {status.auth_mode === "token" && (
              <button
                className="icon-button"
                aria-label="로그아웃"
                onClick={logout}
              >
                <LogOut size={16} />
              </button>
            )}
          </div>
        </div>
      </aside>}
      <ArtworkVisibility.Provider value={!playerPresent && !detail && !(mobile && menuOpen)}>
      {status ? <main className={`main page-${page}`} inert={playerPresent || !!detail || mobile && menuOpen}>
        {!playerPresent&&<>
        <header className="topbar">
          <div className="row"><button className="icon-button mobile-menu" aria-label="탐색 메뉴 열기" aria-expanded={menuOpen} onClick={openMenu}><Menu size={22} /></button>
          {canBack && <button className="icon-button" aria-label="이전 화면으로" onClick={() => back()}><ArrowLeft size={19} /></button>}
          <nav className="breadcrumb" aria-label="현재 위치"><ol>{breadcrumbs.map((item,index)=><li key={index}>{index>0&&<ChevronRight size={14} aria-hidden="true"/>}{item.page?<button onClick={()=>navigate(item.page!)}>{item.label}</button>:<span aria-current="page">{item.label}</span>}</li>)}</ol></nav></div>
          <span className="library-total"><Disc3 size={15} />{status.file_count.toLocaleString()}곡</span>
        </header>
        {cachedDirect&&<div className="direct-connection-notice">
          <p role="status">서버에 연결되지 않아 저장된 라이브러리 정보를 표시합니다.</p>
          <button disabled={!!busy} onClick={()=>void run(refresh)}><RefreshCw size={16}/>다시 연결</button>
          {page!=='offline'&&<button onClick={()=>navigate('offline')}>저장된 음악</button>}
        </div>}
        <section className={`page-heading ${page === 'album' || page === 'playlist' ? 'with-art' : ''} ${page === 'artist' || page === 'artist-albums' ? 'artist-heading' : ''}`}>
          {page === 'album' && <AlbumCover key={album?.id} api={api} assetId={album?.cover_id} label={album?.title} />}
          {page === 'playlist' && <Artwork assetId={items[0]?.id} label={playlist?.name} className="heading-art" />}
          <div>
            <h1 title={page === 'artist' || page === 'artist-albums' ? title : undefined}>{title}</h1>
            {randomSource && page !== 'album' && <button disabled={!!busy || playback.busy} onClick={() => void run(async () => {
              const next = await playback.random(randomSource);
              setMessage(`${randomLabel} · ${next.queue_count.toLocaleString()}곡`);
            })}><Shuffle size={17}/>{randomLabel}</button>}
            {artistOffline&&artist?.id&&<SaveOffline api={api} name={offlineRole?`${artist.name} · ${artistRoleNames[offlineRole]}`:artist.name}
              source={{artist_id:artist.id,artist_role:offlineRole}} label={offlineRole?'선택 역할 오프라인 보관':'참여 곡 오프라인 보관'} done={()=>navigate('offline')}/>}
            {directArtistOffline&&artist?.id&&<>
              <SaveOffline key={artist.id} api={api} name={artist.name} source={{artist_id:artist.id}}
                label="아티스트 오프라인 보관" done={()=>navigate('offline')}/>
              <p>서버가 이 아티스트에 연결한 앨범에서 참여 곡을 보관합니다.</p>
            </>}
            {description && <p>{description}</p>}
            {page === 'album' && <div className="row artist-links">{(album?.artist_refs || album?.artists.map((name): ArtistRef => ({name})) || []).map(value => <button key={value.id || value.name} onClick={() => openArtist(value)}>{value.name}</button>)}</div>}
            {page === 'album' && album && <AlbumPreferences key={album.id} api={api} albumId={album.id} label={album.title}/>}
          </div>
          <div className={`heading-actions ${['albums','random-albums','home','artist-albums','artists'].includes(page) ? 'album-heading-actions' : ''}`}>
          {['albums','random-albums','home','artist-albums'].includes(page) && <AlbumViewButtons value={displayPreferences.view} onChange={displayPreferences.setView}/>}
          {page === 'artists' && <AlbumViewButtons label="아티스트 보기 방식" value={displayPreferences.artistView} onChange={value => displayPreferences.setArtistView(value === 'list' ? 'list' : 'grid')} includeStack={false}/>}
          <button
            className="icon-button outlined"
            title="새로고침"
            aria-label="새로고침"
            disabled={!!busy}
            onClick={() =>
              void run(async () => {
                clearArtworkCache();
                window.dispatchEvent(new Event('music-core-artwork-changed'));
                await refresh();
                await playback.refresh();
                setReload((v) => v + 1);
              })
            }
          >
            <RefreshCw className={busy ? "spin" : ""} size={18} />
          </button>
          </div>
        </section>
        {(page === 'artist' || page === 'artist-albums') && <div className="artist-view-switch" role="group" aria-label="아티스트 보기"><button aria-pressed={page === 'artist-albums'} onClick={() => switchArtistView('artist-albums')}><Disc3 size={17}/>앨범</button><button aria-pressed={page === 'artist'} onClick={() => switchArtistView('artist')}><Music2 size={17}/>참여 곡</button>{status.admin&&!provider&&artist?.id&&<><ArtistResolve key={'resolve:'+artist.id} api={api} artist={artist} done={()=>{setReload(v=>v+1);navigate('artists');setMessage('확인된 참여자 정보를 적용했습니다.');}}/><ArtistSplit key={artist.id} api={api} artist={artist} done={artists=>{setReload(v=>v+1);if(artists[0])openArtist(artists[0]);setMessage('아티스트를 분리했습니다.');}}/></>}</div>}
        {error && (
          <div className="notice error" role="alert">
            {error}
            <button
              aria-label="오류 닫기"
              className="icon-button"
              onClick={() => setError("")}
            >
              <X size={16} />
            </button>
          </div>
        )}
        {message && (
          <div className="notice success" role="status">
            <Check size={16} aria-hidden="true" />
            <span>{message}</span>
            <button aria-label="알림 닫기" className="icon-button" onClick={() => setMessage("")}>
              <X size={16} aria-hidden="true" />
            </button>
          </div>
        )}
        {page==='home'&&!!status.storage?.unavailable_libraries&&<section className="settings-card" role="status"><h2>음악 저장소 연결 확인 필요</h2><p>마지막 스캔에서 저장소 {status.storage.unavailable_libraries}개에 접근하지 못했습니다. 기존 음악 목록과 청취 기록은 유지됩니다.</p><button onClick={()=>{sessionStorage.setItem('music-core.settings-tab','storage');navigate('player-settings');}}>저장소 상태 확인</button></section>}
        {page==='home'&&playback.restoredSession===playback.state?.id&&playback.state?.current&&!playback.state.output.connected&&<section className="settings-card core-resume" aria-label="마지막 재생 이어 듣기"><h2>마지막 재생 이어 듣기</h2><p>{display(playback.state.current.track.metadata.title)} · {duration(playback.state.position)} · {playback.state.name}</p><button className="primary" disabled={playback.busy} onClick={()=>void run(playback.resumeCore)}><Play size={18}/>이어서 재생</button></section>}
        {status.admin && status.library_count === 0 && page === 'home' && <section className="settings-card"><h2>음악 저장소 추가</h2><p>등록된 저장소가 없습니다. 음악 폴더 또는 Navidrome 서버를 연결하세요.</p><button className="primary" onClick={()=>{sessionStorage.setItem('music-core.settings-tab','storage');navigate('player-settings');}}>저장소 설정</button></section>}
        {(page === 'artist' || page === 'artist-albums') && artist && <ArtistInfo key={artist.id||artist.name} api={api} artist={artist} admin={status.admin&&!provider} open={openArtist} reload={reload} activeRole={page==='artist'||albumRoleEnabled?artistRole:undefined} selectRole={artistRoleEnabled&&artist.id?selectArtistRole:undefined} filterAlbums={page==='artist-albums'&&albumRoleEnabled}/>}
        {page === 'playlist-files' ? <PlaylistFiles key={`${status.user_id}:${playlist?.id||'import'}:${playlist?.version||0}`} api={api} userId={status.user_id} libraries={libraries} playlist={playlist} close={()=>back()} saved={p=>{navigate('playlist',p);setMessage('재생목록을 가져왔습니다.');void run(refresh);}}/>
        : page === 'search' ? <UnifiedSearch api={api} reload={reload} query={browse.query} changed={query=>setBrowse({...browse,query,offset:0})} ready={restoreScroll} busy={!!busy||playback.busy} openAlbum={album=>navigate('album',null,{album})} openArtist={openArtist} more={kind=>kind==='tracks'?navigate('library',null,{query:browse.query}):navigate(kind==='albums'?'albums':'artists',null,{browse:{...emptyBrowse(),query:browse.query}})} play={track=>void run(async()=>{await playback.replace({asset_ids:[track.id]});})} next={track=>void run(async()=>{await playback.act('insert_next',{source:{asset_ids:[track.id]}});setMessage('다음 재생에 추가했습니다.');})}/>
        : page === 'discovery' ? <DiscoveryView analysisRetryAvailable={!provider&&!!status.capabilities?.discovery_analysis_retry} historyAvailable={!provider&&!!status.capabilities?.autodj_addition_history} admin={status.admin&&!provider} api={api} userId={status?.user_id||''} playlists={playlists} playback={playback} seed={radioSeed} savedPlaylist={refresh}/>
        : page === 'random-albums' ? <RandomMixView api={api} playback={playback} direct={!!provider} browse={browse} changed={setBrowse} reload={reload} ready={restoreScroll} smart={()=>navigate('smart')} open={(album,rule)=>navigate('album',null,{album,appliedRule:rule||null})}/>
        : page === 'folders' ? <React.Suspense fallback={<p role="status">폴더 화면을 불러오는 중…</p>}><FolderBrowser api={api} reload={reload} ready={restoreScroll} playback={playback} openTrack={showDetail} location={folderLocation} onNavigate={location=>navigate('folders',null,{folderLocation:location})} onSettings={()=>navigate('settings')}
          scanJob={folderScanJob} scanBusy={!!busy} onScanFolder={canScanFolder?(id,path)=>void run(async()=>{
            const job=await api<ScanJob>(`/libraries/${id}/folder-scan`,'POST',{path});
            watchScan(job);
          }):undefined}/></React.Suspense>
        : page === 'offline' ? provider||window.MusicCoreHost?<PlayerOfflineView api={api} playback={playback}/>:<OfflineView/> : page === 'artists' ? <ArtistBrowser admin={status.admin&&!provider} api={api} browse={browse} changed={setBrowse} ready={restoreScroll} open={openArtist} />
        : page === 'albums' || page === 'home' || page === 'artist-albums' ? <AlbumBrowser key={`${page}:${artist?.id || artist?.name}:${albumRole||''}`} playback={playback} browse={browse} changed={setBrowse} ready={restoreScroll} api={api} reload={reload} artist={page === 'artist-albums' ? artist || undefined : undefined} artistRole={albumRole} smart={() => navigate('smart')} open={a => { navigate('album', null, {album: a}); }}
          beforeResults={offlineGenre&&<div className="browse-toolbar"><SaveOffline key={offlineGenre} api={api} source={{genre:offlineGenre}}
            name={genrePlanName.length>200?genrePlanName.slice(0,199).replace(/[\uD800-\uDBFF]$/,'')+'…':genrePlanName}
            label="이 장르 전체 곡 오프라인 보관" done={()=>navigate('offline')}/></div>}
          homeContent={page==='home'?<HomeMixes api={api} playback={playback} direct={!!provider} reload={reload} openTrack={t=>void run(async()=>{await playback.replace({asset_ids:[t.id]});})} openAlbum={album=>navigate('album',null,{album})} editMix={()=>navigate('discovery')} similar={track=>navigate('discovery',null,{radioSeed:{id:track.id,title:display(track.metadata.title)}})} browseTaste={taste=>{if(taste==='new-unheard'||taste==='rediscover')navigate('smart',null,{rule:tasteRule(taste),appliedRule:tasteRule(taste),name:taste==='new-unheard'?'최근 추가한 미청취 곡':'오래 듣지 않은 좋아요',limit:100,sort:taste==='new-unheard'?'added_at':'total_play_count'});else if(taste.endsWith('albums'))navigate('albums',null,{browse:{...emptyBrowse(),sort:'rating:desc',filters:albumTaste(taste)}});else navigate(taste==='favorite'?'favorites':'rated',null,{sort:'total_play_count'});}}/>:undefined} home={page === 'home' ? { tracks: status.file_count, playlists: playlists.length, albums: () => navigate('albums'), songs: () => navigate('library'), lists: () => navigate('playlists') } : undefined} />
        : page === 'playlists' ? <section>
          <div className="browse-toolbar"><button className="primary" onClick={() => navigate('smart')}><Plus size={17} />스마트 목록 만들기</button>
            <button onClick={() => navigate('library')}>곡을 골라 목록 만들기</button><button onClick={()=>navigate('playlist-files')}>M3U 가져오기</button></div>
          <ListPagination size={pageSize} resize={n => {setPageSize(n); setOffset(0); window.scrollTo(0,0);}} offset={offset} total={playlists.length} change={changeListPage} label="재생목록 위 페이지"/><div className="album-grid playlist-grid">{playlists.slice(offset, offset + pageSize).map(p => <button className="album-card" key={p.id} onClick={() => navigate('playlist', p)}>
            <PlaylistArtwork api={api} playlist={p} reload={reload}/>
            <strong>{p.name}</strong><span>{p.kind === 'SMART' ? '스마트 재생목록' : `${p.entries.length}곡 · 재생목록`}</span>
          </button>)}</div><ListPagination size={pageSize} resize={n => {setPageSize(n); setOffset(0); window.scrollTo(0,0);}} offset={offset} total={playlists.length} change={changeListPage} label="재생목록 아래 페이지"/>
          {!playlists.length && <div className="empty"><ListMusic size={38} /><h3>재생목록 없음</h3><p>곡을 선택하거나 스마트 목록 조건을 설정해 새 목록을 만듭니다.</p></div>}
        </section> : (page==='player-settings'||page==='settings') ? <SettingsPage playback={playback} key={page} initialTab={page==='settings'?'storage':undefined} api={api} profileId={playback.qualityProfileId} userId={status.user_id} output={playback.state?.output} online={true} admin={status.admin} pageSize={pageSize} resize={setPageSize} openOffline={()=>navigate('offline')} libraryContent={libraryContent}/> : page === "queue" ? (
          <PlaybackQueue client={playback} run={work => void run(async () => { await work(); })} />
        ) : (
          <>
            {page === 'album' && <div className="row playlist-tools">
              <SaveOffline api={api} name={album?.title || '앨범'} source={{asset_ids:items.filter(t=>t.available).map(t=>t.id)}} done={()=>navigate('offline')}/>
              <button className="primary" disabled={!!busy || catalogLoading || playback.busy || !items.length} onClick={() => void run(async () => { await playback.replace({catalog: {kind: 'album', album_id: album!.id}}); })}><Play size={16} fill="currentColor"/>앨범 재생</button>
              <button disabled={!!busy || catalogLoading || playback.busy || !items.length} onClick={() => void run(async () => {await playback.random({catalog: {kind: 'album', album_id: album!.id}});})}><Shuffle size={16}/>랜덤 재생</button>
              <button disabled={!!busy || catalogLoading || playback.busy || !items.length} onClick={() => void run(async () => {await playback.act('insert_next', {source: {catalog: {kind: 'album', album_id: album!.id}}});setMessage('현재 곡 다음에 앨범을 추가했습니다.');})}><SkipForward size={16}/>다음 곡에 추가</button>
              <button disabled={!!busy || catalogLoading || playback.busy || !items.length} onClick={() => void run(async () => { await playback.act('append', {source: {catalog: {kind: 'album', album_id: album!.id}}}); setMessage('앨범을 큐에 추가했습니다.'); })}><Plus size={16}/>큐에 추가</button>
            </div>}
            {page==='album'&&!provider&&!playback.state?.device_offline&&album&&<AlbumContinuation client={playback} albumId={album.id} disabled={!!busy||catalogLoading||!items.length} run={work=>void run(work)}/>}
            {page === "smart" && (
              <section className="panel smart-panel">
                <div className="row">
                  <label className="grow">
                    재생 목록 이름
                    <input
                      placeholder="예: 밤에 듣는 음악"
                      value={name}
                      onChange={(e) => setName(e.target.value)}
                    />
                  </label>
                  <label>
                    최대 곡 수
                    <CountInput
                      min={1}
                      max={5000}
                      value={limit}
                      onChange={(value) => {setLimit(value);setOffset(0);}}
                    />
                  </label>
                </div>
                {!playlist&&<details className="smart-starters"><summary>예시 조건으로 시작</summary><div className="smart-starter-list">{smartStarters.map(starter=><button key={starter.name} onClick={event=>{setName(starter.name);setRule(structuredClone(starter.rule));setSort('title');setOffset(0);const panel=event.currentTarget.closest('details');if(panel)panel.open=false;}}><strong>{starter.name}</strong><span className="small muted">{starter.description}</span></button>)}</div></details>}
                <TitleExclusions rule={rule} onChange={next=>setRule(next??defaultRule())}/>
                <RuleEditor rule={rule} onChange={setRule} />
                <p className="small" role="status">{!validSmartLimit(limit)?'최대 곡 수는 1~5,000 사이의 정수로 입력하세요.':ruleError(rule)|| (smartRulePending?'조건 변경을 미리보기에 반영하는 중…':'현재 조건의 결과입니다. 조건을 바꾸면 자동으로 갱신합니다.')}</p>
                {!smartRulePending&&!catalogLoading&&validSmartLimit(limit)&&!ruleError(rule)&&<p className="small muted">조건 일치 {smartMatches.toLocaleString()}곡 · 현재 정렬에서 최대 {Math.min(smartMatches,limit).toLocaleString()}곡을 저장합니다.</p>}
                {!smartRulePending&&validSmartLimit(limit)&&!ruleError(rule)&&<SmartStoragePreview loading={catalogLoading} value={smartStorage?.key===smartStorageKey?smartStorage.value:null}/>}
                <FilterPresets api={api} userId={status?.user_id||''} rule={rule} onChange={setRule}/>
                <div className="row between">
                  <p className="small muted">
                    값이 없는 곡은 조건에 맞지 않는 것으로 처리합니다. ‘값이
                    없음’으로 따로 찾을 수 있습니다.
                  </p>
                  <div className="row">
                    <button
                      disabled={!!busy||!!ruleError(rule)||!validSmartLimit(limit)}
                      onClick={() => {
                        setItems([]);setAppliedRule(structuredClone(rule));
                        setOffset(0);
                      }}
                    >
                      결과 미리보기
                    </button>
                    <button
                      className="primary"
                      disabled={!!busy||!!ruleError(rule)||!validSmartLimit(limit)}
                      onClick={() => void saveSmart()}
                    >
                      목록 저장
                    </button>
                  </div>
                </div>
              </section>
            )}
            {page === "playlist" && playlist && (
              <div className="row playlist-tools">
                <button disabled={!!busy||!playlistUndo||playlistUndo.after.id!==playlist.id} onClick={()=>void undoPlaylist()}><Undo2 size={16}/>한 단계 되돌리기</button>
                <button onClick={()=>navigate('playlist-files',playlist)}>M3U8 내보내기</button>
                <SaveOffline api={api} name={playlist.name} source={{playlist_id:playlist.id}} done={()=>navigate('offline')}/>
                <button className="primary" disabled={playback.busy || !!busy || catalogLoading || !items.length} onClick={() => void run(async () => {
                  await playback.replace({ playlist_id: playlist.id, expected_playlist_version: playlist.version });
                })}><Play size={16} fill="currentColor" />목록 전체 재생</button>
                <button disabled={playback.busy} onClick={() => void run(async () => {
                  await playback.act('append', { source: { playlist_id: playlist.id, expected_playlist_version: playlist.version } });
                  setMessage('목록을 재생 큐 끝에 추가했습니다.');
                })}>목록을 큐에 추가</button>
                <button disabled={playback.busy} onClick={() => void run(async () => {
                  await playback.act('insert_next', { source: { playlist_id: playlist.id, expected_playlist_version: playlist.version } });
                  setMessage('목록을 현재 곡 다음에 추가했습니다.');
                })}>목록 다음에 재생</button>
                {playlist.kind === "SMART" && (
                  <button onClick={() => navigate("smart", playlist)}>
                    <SlidersHorizontal size={16} /> 조건 수정
                  </button>
                )}
                <button
                  onClick={() =>
                    void run(async () => {
                      const newName = window.prompt(
                        "재생 목록 이름",
                        playlist.name,
                      );
                      if (!newName?.trim()) return;
                      const p = await api<Playlist>(
                        `/playlists/${playlist.id}`,
                        "PUT",
                        {
                          name: newName,
                          kind: playlist.kind,
                          rule: playlist.rule,
                          entries: playlist.entries,
                          sort_by: playlist.sort_by,
                          limit: playlist.limit,
                          expected_version: playlist.version,
                        },
                      );
                      setPlaylist(p);
                      await refresh();
                    })
                  }
                >
                  이름 변경
                </button>
                <button
                  className="danger"
                  onClick={() => {
                    if (
                      window.confirm(
                        `‘${playlist.name}’ 재생 목록을 삭제할까요? 음악 파일은 보존됩니다.`,
                      )
                    )
                      void run(async () => {
                        await api(
                          `/playlists/${playlist.id}?expected_version=${playlist.version}`,
                          "DELETE",
                        );
                        await refresh();
                        navigate("library");
                      });
                  }}
                >
                  목록 삭제
                </button>
              </div>
            )}
            <section className="collection" ref={collectionRef}>
              <div className="collection-tools"><div className="collection-toolbar" inert={selected.size>0} aria-hidden={selected.size>0}>
                {page !== 'playlist' && page !== 'album' && page !== 'smart' && <div className="search">
                  <Search size={18} />
                  <input
                    aria-label="음악 검색"
                    placeholder="곡, 아티스트, 앨범 검색"
                    value={query}
                    onChange={(e) => {
                      setQuery(e.target.value);
                      setOffset(0);
                    }}
                  />
                </div>}
                <span className="count">{total.toLocaleString()}곡</span>
                {page==='favorites'&&favoritesOffline&&<SaveOffline api={api} name="좋아요" label="좋아요 자동 보관"
                  source={{favorites:true}} done={()=>navigate('offline')}/>}
                {!!query.trim() && !fullCollection && <button disabled={playback.busy || !!busy || catalogLoading || !items.some(t=>t.available)} onClick={() => void run(async () => {
                  await playback.replace({catalog_query:{query,sort_by:page==='frequent'?'total_play_count':sort,
                    descending:page==='frequent'||sort==='total_play_count',
                    ...artistScope,
                    rule:page==='favorites'?tasteRule('favorite'):page==='rated'?tasteRule('rated'):page==='smart'?appliedRule:page==='frequent'?{kind:'condition',field:'total_play_count',op:'gt',value:0}:null}});
                })}><Play size={16}/>모두 재생</button>}
                {page === 'library' && <button className="focus-button" onClick={() => navigate('smart')}><SlidersHorizontal size={16} />조건으로 찾기</button>}
                {page !== "playlist" && page !== 'album' && page !== 'frequent' && (
                  <select
                    aria-label="정렬"
                    value={sort}
                    onChange={(e) => {
                      setSort(e.target.value);
                      setOffset(0);
                    }}
                  >
                    <option value="title">곡 이름 순</option>
                    <option value="artist">아티스트 순</option>
                    <option value="album">앨범 순</option>
                    <option value="year">발매 연도 순</option>
                    <option value="added_at">등록한 순</option>
                    <option value="play_count">Core 재생 횟수 순</option><option value="total_play_count">전체 재생 횟수 많은 순</option>
                  </select>
                )}
              </div>
              {selected.size > 0 && (
                <div className="selection-bar" role="toolbar" aria-label="선택한 곡 작업">
                  <SaveOffline api={api} name={`선택한 음악 ${selected.size}곡`} source={{asset_ids:[...selected]}} done={()=>navigate('offline')}/>
                  <strong>{selected.size}곡 선택</strong>
                  <button
                    className="icon-button"
                    aria-label="선택 해제"
                    onClick={() => setSelected(new Set())}
                  >
                    <X size={16} />
                  </button>
                  <button disabled={playback.busy} onClick={() => void run(async () => {
                    await playback.replace({ asset_ids: [...selected] });
                  })}>선택 곡 재생</button>
                  <button disabled={playback.busy} onClick={() => void run(async () => {
                    await playback.act('append', { source: { asset_ids: [...selected] } });
                    setMessage('선택 곡을 재생 큐 끝에 추가했습니다.');
                  })}>큐에 추가</button>
                  <button disabled={playback.busy} onClick={() => void run(async () => {
                    await playback.act('insert_next', { source: { asset_ids: [...selected] } });
                    setMessage('선택 곡을 현재 곡 다음에 추가했습니다.');
                  })}>다음에 재생</button>
                  <input
                    aria-label="새 일반 목록 이름"
                    placeholder="새 재생 목록 이름"
                    value={name}
                    onChange={(e) => setName(e.target.value)}
                  />
                  <button disabled={!!busy} onClick={() => void createStatic()}>
                    <Plus size={16} /> 목록 만들기
                  </button>
                  <select
                    aria-label="기존 목록에 추가"
                    defaultValue=""
                    onChange={(e) => {
                      const p = playlists.find((p) => p.id === e.target.value);
                      e.target.value = "";
                      if (p)
                        void run(async () => {
                          await saveStatic(p,[...p.entries,...selected]);
                          await refresh();
                          setSelected(new Set());
                          setReload((v) => v + 1);
                          setMessage("재생 목록에 추가했습니다.");
                        });
                    }}
                  >
                    <option value="">기존 목록에 추가…</option>
                    {playlists
                      .filter((p) => p.kind === "STATIC")
                      .map((p) => (
                        <option value={p.id} key={p.id}>
                          {p.name}
                        </option>
                      ))}
                  </select>

                </div>
              )}
              </div>
              <ListPagination size={pageSize} resize={n => {setPageSize(n); changeListPage(0);}} offset={visibleOffset} total={fullCollection ? items.length : total} change={changeListPage} disabled={!!busy || catalogLoading} />
              <div className="table-scroll" hidden={smartRulePending} inert={catalogLoading} aria-busy={catalogLoading}>
                <table>
                  <thead>
                    <tr>
                      <th>
                        <input
                          ref={selectionRef}
                          type="checkbox"
                          aria-label="표시된 곡 모두 선택"
                          checked={
                            visibleItems.length > 0 &&
                            visibleItems.every((t) => selected.has(t.id))
                          }
                          onChange={(e) =>
                            setSelected(prev => selectPage(prev, visibleItems.map(t => t.id), e.target.checked))
                          }
                        />
                      </th>
                      <th>곡 / 아티스트</th>
                      <th className="album-column">앨범</th>
                      <th className="format-column">형식</th>
                      <th className="track-duration-column">길이</th>
                      <th className="track-rating-column">별점</th>
                      <th />
                    </tr>
                  </thead>
                  <tbody>
                    {visibleItems.map((t, row) => { const i = fullCollection ? visibleOffset + row : row;
                      const disc=Number(t.metadata.disc_number)||1;
                      const newDisc=albumHasDiscs&&(row===0||disc!==(Number(visibleItems[row-1].metadata.disc_number)||1));
                      return (<React.Fragment key={`${t.id}-${i}`}>
                      {newDisc&&<tr className="album-disc-heading"><th colSpan={mobile?5:7} scope="rowgroup">디스크 {disc}</th></tr>}
                      <tr
                        key={`${t.id}-${i}`}
                        className={!t.available ? "unavailable" : ""}
                      >
                        <td>
                          <input
                            type="checkbox"
                            aria-label={`${display(t.metadata.title)} 선택`}
                            checked={selected.has(t.id)}
                            onChange={(e) =>
                              setSelected((prev) => {
                                const n = new Set(prev);
                                if (e.target.checked) n.add(t.id);
                                else n.delete(t.id);
                                return n;
                              })
                            }
                          />
                        </td>
                        <td>
                          <div className="track-cell">
                            <button
                              className="cover"
                              aria-label={`${display(t.metadata.title)} 재생`}
                              disabled={!t.available || playback.busy || !!busy || catalogLoading}
                              onClick={() =>
                                void startTrack(
                                  t,
                                  items.filter((v) => v.available),
                                  page === "playlist" ? i : items.slice(0, i).filter((v) => v.available).length,
                                )
                              }
                            >
                              <Artwork assetId={t.id} />
                              <Play size={18} className="play-hover" />
                            </button>
                            <button
                              className="track-name"
                              disabled={!!query.trim() && !fullCollection && (!t.available || playback.busy || !!busy || catalogLoading)}
                              onClick={() => query.trim() && !fullCollection ? void startTrack(t) : void showDetail(t)}
                            >
                              <strong>{display(t.metadata.title)}</strong>
                              <span>
                                {display(t.metadata.artist)}
                                {!t.available ? " · 파일 연결 안 됨" : ""}{page === 'frequent' ? ` · ${Number(t.metadata.total_play_count || 0).toLocaleString()}회` : ""}
                              </span>
                            </button>
                          </div>
                        </td>
                        <td className="album-column muted">
                          {display(t.metadata.album)}
                        </td>
                        <td className="format-column">
                          <span className="format">
                            {display(t.metadata.codec)}
                          </span>
                        </td>
                        <td className="muted tabular track-duration-column">
                          {duration(t.metadata.duration)}
                        </td>
                        <td className="track-rating-column">
                          <InlinePreferences api={api} path={`/assets/${encodeURIComponent(t.id)}/preferences`} label={display(t.metadata.title)}
                            value={{favorite:!!t.metadata.favorite,rating:Number(t.metadata.rating)||0,
                              version:typeof t.metadata.preference_version==='number'?t.metadata.preference_version:undefined}}
                            changed={value=>{
                              const update=(track:Track):Track=>track.id===t.id?{...track,metadata:{...track.metadata,favorite:value.favorite,rating:value.rating,preference_version:value.version}}:track;
                              setItems(old=>old.map(update));
                              setDetail(old=>old?update(old):old);
                            }}/>
                        </td>
                        <td>
                          {page === "playlist" &&
                          playlist?.kind === "STATIC" ? (
                            <div className="row compact">
                              <button
                                className="icon-button"
                                aria-label="위로 이동"
                                disabled={i === 0 || !!busy}
                                onClick={() => {
                                  const n = [...playlist.entries];
                                  [n[i - 1], n[i]] = [n[i], n[i - 1]];
                                  void editStatic(n);
                                }}
                              >
                                <ArrowUp size={15} />
                              </button>
                              <button
                                className="icon-button"
                                aria-label="아래로 이동"
                                disabled={i === items.length - 1 || !!busy}
                                onClick={() => {
                                  const n = [...playlist.entries];
                                  [n[i], n[i + 1]] = [n[i + 1], n[i]];
                                  void editStatic(n);
                                }}
                              >
                                <ArrowDown size={15} />
                              </button>
                              <button
                                className="icon-button"
                                aria-label="목록에서 제거"
                                disabled={!!busy}
                                onClick={() =>
                                  void editStatic(
                                    playlist.entries.filter((_, j) => i !== j),
                                  )
                                }
                              >
                                <X size={15} />
                              </button>
                            </div>
                          ) : (
                            <button
                              className="icon-button"
                              aria-label="곡 정보와 태그"
                              onClick={() => void showDetail(t)}
                            >
                              <Tags size={16} />
                            </button>
                          )}
                        </td>
                      </tr>
                    </React.Fragment>); })}
                  </tbody>
                </table>
              </div>
              {!items.length && (
                <div className="empty">
                  <Disc3 size={40} />
                  <h3>
                    {busy || catalogLoading
                      ? "음악을 불러오고 있습니다"
                      : "곡이 없습니다"}
                  </h3>
                  <p>
                    {page === "smart"
                      ? "조건을 바꾸고 결과를 미리 확인해보세요."
                      : "라이브러리를 스캔하거나 검색 조건을 바꿔보세요."}
                  </p>
                </div>
              )}
              <ListPagination size={pageSize} resize={n => {setPageSize(n); changeListPage(0);}} offset={visibleOffset} total={fullCollection ? items.length : total} change={changeListPage} disabled={!!busy || catalogLoading} label="곡 목록 아래 페이지" />
            </section>
          </>
        )}
        </>}
      </main> : <main className="offline-startup-main" inert={playerPresent || !!detail || mobile && menuOpen}>
        {!playerPresent && <OfflineStartupView settings={page==='player-settings'||page==='settings'} busy={!!busy||checkingAccess} error={directConnectionError||error} message={message}
          direct={!!provider} openOffline={()=>navigate('offline')} openSettings={()=>navigate(provider?'settings':'player-settings')} reconnect={()=>void run(refresh)}>
          {page==='player-settings'||page==='settings'
            ? <SettingsPage playback={playback} api={api} profileId={playback.qualityProfileId} userId={playerConnection?.id || 'offline'} output={playback.state?.output} online={false} pageSize={pageSize} resize={setPageSize} openOffline={()=>navigate('offline')} initialTab={page==='settings'?'storage':undefined}/>
            : <PlayerOfflineView api={api} playback={playback}/>}
        </OfflineStartupView>}
      </main>}</ArtworkVisibility.Provider>
      {/* The same audio node survives offline/online content changes. */}
      <audio ref={playback.audio} hidden preload="metadata" crossOrigin="anonymous" />
      <div inert={playerPresent || !!detail || mobile && menuOpen}>{!playerPresent&&(page!=='offline'||!!provider||desktopCore)&&<PlaybackFooter api={api} preferencesChanged={()=>setReload(v=>v+1)} client={playback} run={work => void run(async () => { await work(); })} openPlayer={openPlayer} openQueue={() => setQueueOpen(value => !value)} queueOpen={queueOpen} onOutputOpen={()=>setQueueOpen(false)} openSettings={()=>navigate('player-settings')} />}</div>
      {queueOpen && !playerPresent && !detail && !(mobile && menuOpen) && <QueuePanel client={playback} close={() => setQueueOpen(false)} run={work => void run(async () => {await work();})}/>}
      {playerPresent && <NowPlaying queueOpen={queueOpen} openQueue={()=>setQueueOpen(v=>!v)} closeQueue={()=>setQueueOpen(false)} openAlbum={album=>navigate('album',null,{album},true)} openArtist={(artist,role)=>openArtist(artist,role,true)} artistRoleEnabled={artistRoleEnabled} openSettings={()=>navigate('player-settings',null,{},true)} client={playback} api={api} changed={() => setReload(v => v + 1)} close={() => back()} open={playerOpen} panelRef={playerRef} error={error} run={work => void run(async () => {await work();})}/>}
      {detail && (
        <div className="drawer-backdrop" onClick={() => back()}>
          <aside
            className="drawer"
            ref={detailRef}
            role="dialog"
            aria-modal="true"
            aria-label="곡 정보"
            onClick={(e) => e.stopPropagation()}
          >
            <div className="row between">
              <span className="eyebrow">곡 정보</span>
              <button
                className="icon-button"
                aria-label="곡 정보 닫기"
                onClick={() => back()}
              >
                <X />
              </button>
            </div>
            <Artwork assetId={detail.id} label={display(detail.metadata.album)} className="detail-art" />
            <h2>{display(detail.metadata.title)}</h2>
            <button disabled={!detail.available} onClick={()=>{navigate('discovery', null, {radioSeed: {id:detail.id,title:display(detail.metadata.title)}});}}>이 곡으로 라디오</button>
            <ArtistCredits key={`credits:${detail.id}`} api={api} assetId={detail.id} admin={!provider&&!!status?.admin} metadata={provider?detail.metadata:undefined} open={(artist,role)=>openArtist(artist,role,true)} artistRoleEnabled={artistRoleEnabled} changed={() => setReload(v => v + 1)}/>
            {!provider&&status?.capabilities?.discovery_track_analysis&&<TrackAnalysis key={`analysis:${detail.id}`} api={api} assetId={detail.id}/>}
            {(provider||desktopCore||window.MusicCoreNativeBridge)&&<TrackRetention key={`retention:${detail.id}`} api={api} assetId={detail.id} native={!!window.MusicCoreNativeBridge&&!provider&&!desktopCore}/>}
            <TrackPreferences key={`preferences:${detail.id}`} api={api} assetId={detail.id} changed={() => setReload(v => v + 1)} />
            <dl>
              <dt>앨범</dt>
              <dd>{display(detail.metadata.album)}</dd>
              <dt>원본</dt>
              <dd>
                {display(detail.metadata.codec)} ·{" "}
                {display(detail.metadata.sample_rate)} Hz ·{" "}
                {display(detail.metadata.bit_depth)} bit
              </dd>
              <dt>경로</dt>
              <dd className="small">{detail.path}</dd>
            </dl>
            <hr />
            <TrackLyrics key={`lyrics:${detail.id}`} api={api} assetId={detail.id} />
            <hr />
            <h3>나의 태그</h3>
            <p className="small muted">
              파일 태그와 별도로 저장합니다.
              <br />한 줄에 이름: 값1, 값2 형태로 입력하세요.
            </p>
            <textarea
              aria-label="사용자 태그"
              rows={6}
              placeholder={"mood: 편안함, 따뜻함\nactivity: 독서"}
              value={tagText}
              onChange={(e) => setTagText(e.target.value)}
            />
            <button
              className="primary"
              disabled={!!busy}
              onClick={() => void saveTags()}
            >
              태그 저장
            </button>
            <details>
              <summary>메타데이터 출처</summary>
              <pre>{JSON.stringify(provenance, null, 2)}</pre>
            </details>
          </aside>
        </div>
      )}
    </div>
    </ArtworkNetwork.Provider></ArtworkUser.Provider></ArtworkAuth.Provider>
  );
}
const root = document.getElementById("root");
if (root) void restoreConnectionToken().finally(() => createRoot(root).render(
  <React.StrictMode>
    <App />
  </React.StrictMode>,
));
