import {useCallback, useEffect, useRef, useState, type ReactNode} from 'react';
import {createPortal} from 'react-dom';
import {ArrowUp, ChevronDown, ChevronRight, Folder, FolderOpen, Home, Info, ListTree, MoreHorizontal, Play, Plus, RefreshCw, SkipForward, X} from 'lucide-react';
import Artwork from './Artwork';
import InlinePreferences from './InlinePreferences';
import ListPagination from './ListPagination';
import PlayerMenu from './playback/PlayerMenu';
import type {Api} from './playback/types';
import type {PlaybackClient} from './playback/usePlayback';
import {display, duration, type ScanJob, type Track} from './types';
import {isActiveScan, scanStatusLabel} from './libraryStatus';
import {FolderTreeCache, folderKey, folderPageSize, folderRequest, folderRoot, type FolderCrumb, type FolderEntry, type FolderLocation, type FolderResult} from './folderBrowserModel';
import './folderBrowser.css';
export type {FolderLocation} from './folderBrowserModel';

type TreeStatus = {loading: boolean; error: string};
function updateTreeStatus(previous: Record<string, TreeStatus>, key: string, value: TreeStatus) {
  const next = {...previous}; delete next[key]; next[key] = value;
  while (Object.keys(next).length > 128) delete next[Object.keys(next)[0]];
  return next;
}
type Props = {api: Api; reload: number; ready: () => void; playback: Pick<PlaybackClient, 'busy' | 'replace' | 'act'>;
  openTrack: (track: Track) => void; location?: FolderLocation; onNavigate?: (location: FolderLocation) => void; onSettings?: () => void;
  onScanFolder?: (library: string, path: string) => void; scanJob?: ScanJob; scanBusy?: boolean};

export default function FolderBrowser({api, reload, ready, playback, openTrack, location: controlled, onNavigate, onSettings, onScanFolder, scanJob, scanBusy}: Props) {
  const [internal, setInternal] = useState<FolderLocation>(folderRoot);
  const location = controlled || internal, key = folderKey(location);
  const [pages, setPages] = useState({key, songs: 0, folders: 0});
  const offset = pages.key === key ? pages.songs : 0, folderOffset = pages.key === key ? pages.folders : 0;
  const [result, setResult] = useState<{key: string; value: FolderResult} | null>(null);
  const current = result?.key === key ? result.value : null;
  const [loading, setLoading] = useState(true), [error, setError] = useState(''), [retry, setRetry] = useState(0);
  const [treeOpen, setTreeOpen] = useState(false), [expanded, setExpanded] = useState(new Set<string>());
  const cache = useRef(new FolderTreeCache(24)), [, setTreeRevision] = useState(0);
  const [treeStatus, setTreeStatus] = useState<Record<string, TreeStatus>>({});
  const requests = useRef(new Map<string, {abort: AbortController; key: string}>());
  const treeEpoch = useRef(0), mainEpoch = useRef(0), readyRef = useRef(ready);
  const refreshNonce = useRef(''), forceNonce = useRef(0);
  refreshNonce.current = `${reload}:${retry}`;
  readyRef.current = ready;
  const trailCache = useRef(new Map<string, FolderCrumb[]>());
  const [trail, setTrail] = useState<FolderCrumb[]>([{location: folderRoot, name: '음악 폴더'}]);
  const [actionError, setActionError] = useState(''), [actionNotice, setActionNotice] = useState(''), [actionBusy, setActionBusy] = useState(false);
  const [menu, setMenu] = useState<{track: Track; x: number; y: number} | null>(null);
  const closeMenu = useCallback(() => setMenu(null), []);
  const treeToggle = useRef<HTMLButtonElement>(null), treePanel = useRef<HTMLElement>(null);

  useEffect(() => {
    treeEpoch.current++;
    for (const request of requests.current.values()) request.abort.abort();
    requests.current.clear(); cache.current.clear(); setTreeStatus({}); setExpanded(new Set()); setTreeRevision(value => value + 1);
    return () => {treeEpoch.current++; for (const request of requests.current.values()) request.abort.abort(); requests.current.clear();};
  }, [api, reload, retry]);

  const loadTree = useCallback(async (target: FolderLocation, folderOffset = 0, force = false) => {
    const targetKey = folderKey(target), requestKey = `${targetKey}:${folderOffset}`;
    if (!force && cache.current.has(target, folderOffset)) {cache.current.touch(target); return;}
    if (requests.current.has(requestKey)) return;
    const epoch = treeEpoch.current, abort = new AbortController();
    requests.current.set(requestKey, {abort, key: targetKey});
    setTreeStatus(old => updateTreeStatus(old, targetKey, {loading: true, error: ''}));
    try {
      const refresh = force ? `${refreshNonce.current}:tree-${++forceNonce.current}` : refreshNonce.current;
      const value = await api<FolderResult>(folderRequest(target, 0, folderOffset, true, refresh), 'GET', undefined, {signal: abort.signal});
      if (abort.signal.aborted || epoch !== treeEpoch.current) return;
      cache.current.put(value); setTreeRevision(value => value + 1);
      setTreeStatus(old => updateTreeStatus(old, targetKey, {loading: false, error: ''}));
    } catch (cause) {
      if (!abort.signal.aborted && epoch === treeEpoch.current) setTreeStatus(old => updateTreeStatus(old, targetKey, {loading: false,
        error: cause instanceof Error ? cause.message : '폴더를 불러오지 못했습니다.'}));
    } finally {
      if (requests.current.get(requestKey)?.abort === abort) requests.current.delete(requestKey);
      if (abort.signal.aborted && epoch === treeEpoch.current && ![...requests.current.values()].some(request => request.key === targetKey))
        setTreeStatus(old => updateTreeStatus(old, targetKey, {loading: false, error: ''}));
    }
  }, [api]);

  useEffect(() => {if (key !== folderKey(folderRoot)) void loadTree(folderRoot);}, [api, reload, retry, key, loadTree]);
  useEffect(() => {
    const epoch = ++mainEpoch.current, abort = new AbortController();
    setLoading(true); setError(''); setMenu(null); setActionError(''); setActionNotice('');
    void api<FolderResult>(folderRequest(location, offset, folderOffset, false, refreshNonce.current), 'GET', undefined, {signal: abort.signal})
      .then(value => {
        if (abort.signal.aborted || epoch !== mainEpoch.current) return;
        const bounded = {...value, items: value.items.slice(0, folderPageSize), folders: value.folders.slice(0, folderPageSize)};
        setResult({key, value: bounded}); cache.current.put(bounded); setTreeRevision(revision => revision + 1);
        setTrail(old => {
          const known = trailCache.current.get(key);
          if (known) return known.map((crumb, index) => index === known.length - 1 ? {...crumb, name: value.name || crumb.name} : crumb);
          if (old.length && folderKey(old[old.length - 1].location) === key)
            return old.map((crumb, index) => index === old.length - 1 ? {...crumb, name: value.name || crumb.name} : crumb);
          return key === folderKey(folderRoot) ? [{location: folderRoot, name: '음악 폴더'}]
            : [{location: folderRoot, name: '음악 폴더'}, {location, name: value.name || '폴더'}];
        });
      }).catch(cause => {if (!abort.signal.aborted && epoch === mainEpoch.current) setError(cause instanceof Error ? cause.message : '폴더를 불러오지 못했습니다.');})
      .finally(() => {if (!abort.signal.aborted && epoch === mainEpoch.current) {setLoading(false); readyRef.current();}});
    return () => abort.abort();
  }, [api, key, offset, folderOffset, reload, retry]);

  useEffect(() => {
    if (!treeOpen || !matchMedia('(max-width:760px)').matches) return;
    treePanel.current?.querySelector<HTMLButtonElement>('button')?.focus();
    const escape = (event: KeyboardEvent) => {if (event.key === 'Escape') {event.preventDefault(); setTreeOpen(false); treeToggle.current?.focus();}};
    document.addEventListener('keydown', escape);
    return () => document.removeEventListener('keydown', escape);
  }, [treeOpen]);

  function navigate(target: FolderLocation, nextTrail?: FolderCrumb[]) {
    if (nextTrail) {
      const bounded = nextTrail.length > 32 ? [nextTrail[0], ...nextTrail.slice(-31)] : nextTrail;
      trailCache.current.delete(folderKey(target)); trailCache.current.set(folderKey(target), bounded);
      while (trailCache.current.size > 32) trailCache.current.delete(trailCache.current.keys().next().value!);
      setTrail(bounded);
    }
    setPages({key: folderKey(target), songs: 0, folders: 0}); setInternal(target); onNavigate?.(target); setTreeOpen(false);
  }
  function toggle(entry: FolderEntry) {
    const entryKey = folderKey(entry), wasExpanded = expanded.has(entryKey);
    setExpanded(old => {
      const next = new Set(old);
      if (wasExpanded) next.delete(entryKey);
      else {next.add(entryKey); while (next.size > 128) next.delete(next.values().next().value!);}
      return next;
    });
    if (!wasExpanded) void loadTree(entry);
    else for (const request of requests.current.values()) if (request.key === entryKey) request.abort.abort();
  }
  async function action(work: () => Promise<unknown>, notice = '') {
    if (actionBusy || playback.busy) return;
    setActionBusy(true); setActionError(''); setActionNotice('');
    try {await work(); setActionNotice(notice);} catch (cause) {setActionError(cause instanceof Error ? cause.message : '재생 작업을 처리하지 못했습니다.');}
    finally {setActionBusy(false);}
  }
  const available = current?.items.filter(track => track.available) || [];
  function play(track: Track) {void action(() => playback.replace({asset_ids: available.map(item => item.id)}, Math.max(0, available.findIndex(item => item.id === track.id))));}
  const roots = cache.current.snapshot(folderRoot);
  function renderNode(entry: FolderEntry, ancestors: FolderCrumb[], depth = 0): ReactNode {
    const nodeKey = folderKey(entry);
    if (depth > 31 || ancestors.some(crumb => folderKey(crumb.location) === nodeKey)) return null;
    const childTrail = [...ancestors, {location: {library_id: entry.library_id, path: entry.path}, name: entry.name}];
    const isExpanded = expanded.has(nodeKey), children = isExpanded ? cache.current.snapshot(entry) : null;
    const status = treeStatus[nodeKey];
    return <li key={nodeKey}>
      <div className={`folder-tree-row${key === nodeKey ? ' is-current' : ''}`}>
        {entry.has_children ? <button className="folder-tree-expand" type="button" aria-label={`${entry.name} ${isExpanded ? '접기' : '펼치기'}`}
          aria-expanded={isExpanded} onClick={() => toggle(entry)}>{isExpanded ? <ChevronDown size={15}/> : <ChevronRight size={15}/>}</button> : <span className="folder-tree-leaf"/>}
        <button className="folder-tree-name" type="button" aria-current={key === nodeKey ? 'page' : undefined} title={entry.name}
          onClick={() => navigate(entry, childTrail)}>{isExpanded ? <FolderOpen size={16}/> : <Folder size={16}/>}<span>{entry.name}</span></button>
      </div>
      {isExpanded && <ul className="folder-tree-children">
        {children?.folders.map(child => renderNode(child, childTrail, depth + 1))}
        {status?.loading && <li className="folder-tree-state" role="status">불러오는 중…</li>}
        {status?.error ? <li className="folder-tree-state" role="alert"><span>{status.error}</span><button onClick={() => void loadTree(entry, children?.next || 0, true)}>다시 시도</button></li>
          : !status?.loading && (!children ? <li><button className="folder-tree-more" onClick={() => void loadTree(entry)}>폴더 목록 불러오기</button></li>
            : children.next < children.total ? <li><button className="folder-tree-more" onClick={() => void loadTree(entry, children.next)}>폴더 더 보기 ({children.next.toLocaleString()} / {children.total.toLocaleString()})</button></li>
              : !children.folders.length ? <li className="folder-tree-state">하위 폴더 없음</li> : null)}
      </ul>}
    </li>;
  }

  return <section className="folder-browser">
    <div className="folder-browser-toolbar">
      <button ref={treeToggle} className="folder-tree-toggle" aria-expanded={treeOpen} aria-controls="music-folder-tree" onClick={() => setTreeOpen(value => !value)}><ListTree size={17}/>폴더 트리</button>
      <nav className="folder-breadcrumb" aria-label="폴더 경로">{trail.map((crumb, index) => <span key={`${folderKey(crumb.location)}:${index}`}>
        {index > 0 && <ChevronRight size={13} aria-hidden="true"/>}<button title={crumb.name} aria-current={index === trail.length - 1 ? 'page' : undefined}
          onClick={() => navigate(crumb.location, trail.slice(0, index + 1))}>{index === 0 && <Home size={15}/>}<span>{crumb.name}</span></button></span>)}</nav>
      {current?.library_id && current.parent_path !== null && <button className="icon-button folder-up" aria-label="상위 폴더" onClick={() => {
        const parent = {library_id: current.library_id, path: current.parent_path!};
        const known = trail.findIndex(crumb => folderKey(crumb.location) === folderKey(parent));
        navigate(parent, known >= 0 ? trail.slice(0, known + 1) : undefined);
      }}><ArrowUp size={18}/></button>}
      <button className="icon-button" aria-label="현재 폴더 새로 불러오기" disabled={loading} onClick={() => setRetry(value => value + 1)}><RefreshCw size={17}/></button>
    </div>
    <div className="folder-browser-layout">
      {treeOpen && <button className="folder-tree-backdrop" aria-label="폴더 트리 닫기" onClick={() => {setTreeOpen(false); treeToggle.current?.focus();}}/>}
      <aside ref={treePanel} id="music-folder-tree" className={`folder-tree-panel${treeOpen ? ' is-open' : ''}`} aria-label="음악 폴더 트리">
        <div className="folder-tree-heading"><strong>음악 폴더</strong><button className="icon-button" aria-label="폴더 트리 닫기" onClick={() => {setTreeOpen(false); treeToggle.current?.focus();}}><X size={17}/></button></div>
        <button className={`folder-tree-root${key === folderKey(folderRoot) ? ' is-current' : ''}`} aria-current={key === folderKey(folderRoot) ? 'page' : undefined}
          onClick={() => navigate(folderRoot, [{location: folderRoot, name: '음악 폴더'}])}><Home size={16}/>전체 음악 폴더</button>
        <ul className="folder-tree-list">{roots?.folders.map(root => renderNode(root, [{location: folderRoot, name: '음악 폴더'}]))}</ul>
        {treeStatus[folderKey(folderRoot)]?.loading && <p className="folder-tree-state" role="status">폴더를 불러오는 중…</p>}
        {treeStatus[folderKey(folderRoot)]?.error && <div className="folder-tree-state" role="alert"><p>{treeStatus[folderKey(folderRoot)].error}</p><button onClick={() => void loadTree(folderRoot, 0, true)}>다시 시도</button></div>}
        {roots && roots.next < roots.total && <button className="folder-tree-more" disabled={treeStatus[folderKey(folderRoot)]?.loading} onClick={() => void loadTree(folderRoot, roots.next)}>음악 폴더 더 보기</button>}
        {!roots && !treeStatus[folderKey(folderRoot)]?.loading && key !== folderKey(folderRoot) && <button className="folder-tree-more" onClick={() => void loadTree(folderRoot)}>음악 폴더 불러오기</button>}
      </aside>
      <div className="folder-browser-content" aria-busy={loading}>
        {loading && <p className="folder-status" role="status">폴더를 불러오는 중…</p>}
        {error && <div className="notice error" role="alert"><span>{error}</span><button onClick={() => setRetry(value => value + 1)}>다시 시도</button></div>}
        {actionError && <p className="notice error" role="alert">{actionError}</p>}{actionNotice && <p className="folder-status" role="status">{actionNotice}</p>}
        {current && !error && <>
          {onScanFolder && current.library_id && current.path && <div className="folder-section-heading">
            <button type="button" disabled={loading || scanBusy || isActiveScan(scanJob)} onClick={() => onScanFolder(current.library_id!, current.path)}>이 폴더 스캔</button>
            {scanJob?.progress.folder_path === current.path && <span role="status">{scanStatusLabel(scanJob.status)}{(scanJob.progress.message || scanJob.error) && ` · ${scanJob.progress.message || scanJob.error}`}</span>}
          </div>}
          {!!current.folder_total && <section className="folder-direct-section" aria-label="현재 폴더의 하위 폴더">
            <div className="folder-section-heading"><h2>{current.library_id ? '폴더' : '음악 폴더'}</h2><span>{current.folder_total.toLocaleString()}개</span></div>
            <ul className="folder-direct-list">{current.folders.map(folder => <li key={folderKey(folder)}><button disabled={loading} onClick={() => navigate(folder,
              [...trail, {location: {library_id: folder.library_id, path: folder.path}, name: folder.name}])}><Folder size={24}/><strong>{folder.name}</strong><ChevronRight size={16}/></button></li>)}</ul>
            {current.folder_total > folderPageSize && <div className="folder-page-controls" aria-label="하위 폴더 페이지">
              <button disabled={loading || folderOffset === 0} onClick={() => setPages({key, songs: offset, folders: Math.max(0, folderOffset - folderPageSize)})}>이전 폴더</button>
              <span>{folderOffset + 1}–{Math.min(folderOffset + folderPageSize, current.folder_total)} / {current.folder_total.toLocaleString()}</span>
              <button disabled={loading || folderOffset + folderPageSize >= current.folder_total} onClick={() => setPages({key, songs: offset, folders: folderOffset + folderPageSize})}>다음 폴더 더 보기</button>
            </div>}
          </section>}
          {!!current.total && <section className="folder-songs-section" aria-label="현재 폴더의 곡">
            <div className="folder-section-heading"><h2>곡</h2><span>{current.total.toLocaleString()}곡</span>
              <button disabled={loading || actionBusy || playback.busy || !available.length} onClick={() => void action(() => playback.replace({asset_ids: available.map(track => track.id)}))}><Play size={15}/>표시된 곡 재생</button></div>
            {current.total > folderPageSize && <ListPagination offset={offset} total={current.total} size={folderPageSize} change={songs => setPages({key, songs, folders: folderOffset})} disabled={loading} label="폴더 곡 페이지"/>}
            <div className="folder-track-table"><table><thead><tr><th>곡 / 아티스트</th><th>앨범</th><th>형식</th><th>길이</th><th aria-label="평가 · 메뉴"/></tr></thead><tbody>
              {current.items.map(track => <tr key={track.id} className={!track.available ? 'is-unavailable' : ''} onContextMenu={event => {event.preventDefault(); setMenu({track, x: event.clientX, y: event.clientY});}}>
                <td><div className="folder-track-cell"><button className="cover" aria-label={`${display(track.metadata.title)} 재생`} disabled={loading || !track.available || actionBusy || playback.busy} onClick={() => play(track)}>
                  <Artwork assetId={track.id}/><Play size={18} className="play-hover"/></button><button className="track-name" onClick={() => openTrack(track)}>
                  <strong>{display(track.metadata.title)}</strong><span>{display(track.metadata.artist)}{!track.available && ' · 파일 연결 안 됨'}</span><small className="folder-track-mobile-album">{display(track.metadata.album)}</small></button></div></td>
                <td className="folder-track-album" title={display(track.metadata.album)}>{display(track.metadata.album)}</td><td className="folder-track-format"><span className="format">{display(track.metadata.codec)}</span></td>
                <td className="folder-track-duration tabular">{duration(track.metadata.duration)}</td><td><div className="folder-track-actions"><InlinePreferences api={api} path={`/assets/${encodeURIComponent(track.id)}/preferences`} label={display(track.metadata.title)} value={{favorite: !!track.metadata.favorite, rating: Number(track.metadata.rating) || 0,
                  version: typeof track.metadata.preference_version === 'number' ? track.metadata.preference_version : undefined}} changed={value => setResult(old => old?.key === key ? {...old, value: {...old.value, items: old.value.items.map(item => item.id === track.id ? {...item, metadata: {...item.metadata, favorite: value.favorite, rating: value.rating, preference_version: value.version}} : item)}} : old)}/>
                  <button className="icon-button" aria-label={`${display(track.metadata.title)} 곡 메뉴`} onClick={event => {const box = event.currentTarget.getBoundingClientRect(); setMenu({track, x: box.right, y: box.bottom});}}><MoreHorizontal size={18}/></button></div></td>
              </tr>)}
            </tbody></table></div>
            {current.total > folderPageSize && <ListPagination offset={offset} total={current.total} size={folderPageSize} change={songs => setPages({key, songs, folders: folderOffset})} disabled={loading} label="폴더 곡 아래 페이지"/>}
          </section>}
          {!current.folder_total && !current.total && !loading && <div className="folder-empty"><FolderOpen size={32}/><h3>{current.library_id ? '이 폴더에 음악이 없습니다' : '등록된 음악 폴더가 없습니다'}</h3>
            <p>{current.library_id ? '현재 폴더의 하위 폴더와 곡이 표시됩니다.' : '라이브러리 설정에서 음악 폴더를 등록하세요.'}</p>{!current.library_id && onSettings && <button onClick={onSettings}>라이브러리 설정</button>}</div>}
        </>}
      </div>
    </div>
    {menu && createPortal(<PlayerMenu point={menu} close={closeMenu} label="곡 메뉴"><p>{display(menu.track.metadata.title)}</p>
      <button role="menuitem" onClick={() => {openTrack(menu.track); closeMenu();}}><Info size={16}/>곡 정보</button>
      <button role="menuitem" disabled={!menu.track.available || actionBusy || playback.busy} onClick={() => {play(menu.track); closeMenu();}}><Play size={16}/>재생</button>
      <button role="menuitem" disabled={!menu.track.available || actionBusy || playback.busy} onClick={() => {const id = menu.track.id; closeMenu(); void action(() => playback.act('insert_next', {source: {asset_ids: [id]}}), '다음 곡에 추가했습니다.');}}><SkipForward size={16}/>다음 곡에 추가</button>
      <button role="menuitem" disabled={!menu.track.available || actionBusy || playback.busy} onClick={() => {const id = menu.track.id; closeMenu(); void action(() => playback.act('append', {source: {asset_ids: [id]}}), '큐에 추가했습니다.');}}><Plus size={16}/>큐에 추가</button>
    </PlayerMenu>, document.body)}
  </section>;
}
