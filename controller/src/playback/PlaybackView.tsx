import {isDirectConnection} from '../connectionBridge';
import {continuityFor} from './coreContinuity';
import { useEffect, useMemo,useRef, useState } from 'react';
import {createQueueSearch} from './queueSearch';
import { Undo2, ListMusic, Pause, Play, SkipBack, SkipForward, X, MonitorSpeaker, Settings, ChevronRight, Repeat, Repeat1, Shuffle, Volume2, VolumeX, RotateCcw } from 'lucide-react';
import { display, duration } from '../types';
import { playbackStatus } from './types';
import type { PlaybackClient } from './usePlayback';
import Artwork from '../Artwork';
import QueueList from './QueueList';
import AutomaticRecommendation from './AutomaticRecommendation';
import ListPagination, {usePageSize} from '../ListPagination';
import { pageOffset } from '../listPage';
import { SignalPath } from './StreamSettings';
import type {Api} from './types';
import LyricsButton from './LyricsButton';
import {TrackPreferences} from '../TrackExtras';
import PlaybackToolsButton from './PlaybackToolsButton';
import {usePlaybackPosition} from './usePlaybackPosition';
import './outputSummary.css';
import './playbackControls.css';

type Props = { client: PlaybackClient; run: (work: () => Promise<unknown>) => void };

export function OutputControls({ client, run }: Props) {
  const state = client.state;
  if (!state) return <p>출력을 불러오는 중입니다…</p>;
  return <div className="output-controls">
    {state.device_offline&&<p role="status">저장 음악을 이 기기에서 듣고 있습니다. <button onClick={()=>run(client.returnToCore)} disabled={client.busy} title="Core 상태가 확인되면 저장 음악을 종료합니다.">Core 상태 보기</button></p>}
    <div className="output-heading"><MonitorSpeaker size={24} /><div><strong>{state.output.label || '출력 기기 없음'}</strong>
      <span role="status">{client.connected ? playbackStatus(state) : isDirectConnection()?'음악 소스 연결 끊김 · 재생 상태 확인 불가':'Core 연결 끊김 · 재생 상태 확인 불가'}</span></div></div>
    <div className="output-actions">
      <button className="primary" disabled={client.busy || !state.queue_count||state.device_offline} onClick={() => run(client.claimHere)}>
        {state.output.connected && state.output.id !== client.clientId ? '이 기기로 출력 전환' : '여기서 재생'}</button>
      {state.output.id === client.clientId && state.observed_state === 'blocked' && <button onClick={() => run(client.allowAudio)}>브라우저 재생 허용</button>}
      <button disabled={client.busy || !state.output.connected} onClick={() => run(() => client.act('release_output'))}>연결 해제</button>
    </div>
    <SignalPath quality={state.output.quality} label={state.output.label} connected={client.connected&&state.output.connected} compact={window.MusicCoreDesktop?.platform==='win32'}/>
  </div>;
}

export function PlaybackQueue({ client, run }: Props) {
  const [pageSize, setPageSize] = usePageSize();
  const [name, setName] = useState('');
  const [query,setQuery]=useState('');
  const state = client.state, entries = state?.queue || [];
  const search=useMemo(()=>createQueueSearch(entries),[entries]);
  const matches=useMemo(()=>query.trim()?search(query):undefined,[search,query]);
  const total=matches?.length??entries.length;
  const [page, setPage] = useState<{session: string; offset: number} | null>(null);
  const listRef = useRef<HTMLDivElement>(null);
  const currentIndex = matches?matches.findIndex(row=>row.entry.id===state?.current_entry_id):entries.findIndex(entry => entry.id === state?.current_entry_id);
  const offset = pageOffset(page?.session === state?.id ? page?.offset || 0 : Math.max(0, currentIndex), total, pageSize);
  // Latch the initial current-song page; transport polling must not pull the user away.
  useEffect(() => { if (state) setPage(previous => previous?.session === state.id && previous.offset === offset
    ? previous : {session: state.id, offset}); }, [state?.id, offset]);
  const changePage = (next: number) => {
    if (state) setPage({session: state.id, offset: next});
    const panel = listRef.current?.closest('.now-playing-scroll');
    if (panel && listRef.current) panel.scrollTo({top: panel.scrollTop + listRef.current.getBoundingClientRect().top - panel.getBoundingClientRect().top - 12, behavior: 'instant'});
    else window.scrollTo({top: 0, behavior: 'instant'});
  };
  if (!state) return <p role="status">재생 세션을 불러오는 중입니다…</p>;
  return <section className="playback-queue">
    {!isDirectConnection()&&<details className="session-settings"><summary>재생 세션 · {state.name}</summary>
      <div className="row playlist-tools"><label>재생 세션<select aria-label="재생 세션" value={state.id} disabled={client.busy} onChange={e => run(() => client.switchSession(e.target.value))}>
        {client.sessions.map(session => <option key={session.id} value={session.id}>{session.name}</option>)}
      </select></label><input aria-label="새 세션 이름" placeholder="새 세션 이름" value={name} onChange={e => setName(e.target.value)} />
      <button disabled={client.busy || !name.trim()} onClick={() => run(async () => { await client.createSession(name.trim()); setName(''); })}>세션 만들기</button></div>
    </details>}
    <div className="section-caption queue-caption" ref={listRef}><h2>재생 큐 <span>{entries.length.toLocaleString()}곡</span></h2>
      {currentIndex >= 0 && <button onClick={() => changePage(pageOffset(currentIndex, entries.length, pageSize))}>현재 곡 위치</button>}
      <button disabled={client.busy||!client.canUndo} onClick={()=>run(client.undo)}><Undo2 size={16}/>되돌리기</button>
      <button disabled={client.busy || !entries.length} onClick={() => run(() => client.act('clear'))}>큐 비우기</button></div>
    {state.auto_dj?.enabled&&<p role="status">AutoDJ · {state.auto_dj.recipe_name} · {state.auto_dj.message}</p>}
    {!entries.length && <div className="empty"><ListMusic size={38} /><h3>큐가 비어 있습니다</h3><p>곡·앨범·재생목록의 ‘큐에 추가’ 버튼으로 추가합니다.</p></div>}
    {!!entries.length&&<div className="queue-search"><input type="search" aria-label="재생 큐 검색" placeholder="제목·아티스트·앨범으로 큐 검색" value={query} onChange={e=>{setQuery(e.target.value);if(state)setPage({session:state.id,offset:0});}}/>{query&&<button onClick={()=>{setQuery('');if(state)setPage({session:state.id,offset:0});}}>검색 지우기</button>}{matches&&<p role="status">검색 결과 {total.toLocaleString()}곡 · 전체 큐 {entries.length.toLocaleString()}곡</p>}</div>}
    <ListPagination size={pageSize} resize={n => {setPageSize(n); changePage(0);}} offset={offset} total={total} change={changePage} disabled={client.busy} label="재생 큐 페이지" />
    <AutomaticRecommendation client={client} run={run}/>
    <QueueList client={client} offset={offset} size={pageSize} changePage={changePage} matches={matches}/>
    <ListPagination size={pageSize} resize={n => {setPageSize(n); changePage(0);}} offset={offset} total={total} change={changePage} disabled={client.busy} label="재생 큐 아래 페이지" />
  </section>;
}

export function OutputPicker({client,run,openSettings,onOpen,closeWhen=false}:Props&{openSettings?:()=>void;onOpen?:()=>void;closeWhen?:boolean}) {
  const state=client.state;
  const metadata=state?.current?.track.metadata;
  const format=[typeof metadata?.codec==='string'?metadata.codec.toUpperCase():'',
    Number(metadata?.sample_rate)>0?`${Number(metadata?.sample_rate)/1000} kHz`:'',
    Number(metadata?.bit_depth)>0?`${metadata?.bit_depth} bit`:''].filter(Boolean).join(' · ');
  const status = state ? client.connected ? playbackStatus(state) : isDirectConnection() ? '음악 소스 연결 끊김 · 재생 상태 확인 불가' : 'Core 연결 끊김 · 재생 상태 확인 불가' : '연결 중';
  const attention = !!state && (!client.connected || state.device_offline || state.observed_state === 'blocked' || state.observed_state === 'error' || state.observed_state === 'loading');
  const statusText = `${state?.device_offline ? '저장 음악 · ' : ''}${status}`;
  const picker = useRef<HTMLDetailsElement>(null);
  useEffect(() => {
    const dismiss = (e: PointerEvent) => { if (picker.current && !picker.current.contains(e.target as Node)) picker.current.open = false; };
    const escape = (e: KeyboardEvent) => { if (e.key === 'Escape' && picker.current?.open) { picker.current.open = false; picker.current.querySelector('summary')?.focus(); } };
    document.addEventListener('pointerdown', dismiss); document.addEventListener('keydown', escape);
    return () => { document.removeEventListener('pointerdown', dismiss); document.removeEventListener('keydown', escape); };
  }, []);
  useEffect(()=>{if(closeWhen&&picker.current)picker.current.open=false;},[closeWhen]);
  return (<details className="output-picker" ref={picker} onToggle={e=>{if(e.currentTarget.open)onOpen?.();}}><summary aria-label="출력 기기 선택" title={[state?.output.label || '출력 기기', statusText, format].filter(Boolean).join(' · ')}>
      {(format || attention) && <span className={`output-track-format ${attention ? 'output-attention' : ''}`} role={attention ? 'status' : undefined}>{attention ? statusText : format}</span>}
      <MonitorSpeaker size={22}/><span className="output-device-status"><strong>{state?.output.label || '출력 기기'}</strong><small>{statusText}</small></span></summary>
      <div className="output-popover"><div className="row between"><h2>출력 기기</h2><button className="icon-button" aria-label="출력 창 닫기" onClick={() => { if (picker.current) { picker.current.open = false; picker.current.querySelector('summary')?.focus(); } }}><X size={18} /></button></div><OutputControls client={client} run={run} />{openSettings&&<button className="settings-link" onClick={()=>{if(picker.current)picker.current.open=false;openSettings();}}><Settings size={18}/><span>전송 품질·기기 설정</span><ChevronRight size={18}/></button>}</div>
    </details>);
}

export function PlaybackFooter({ client, run, openPlayer, openQueue, queueOpen, openSettings, onOutputOpen, api,preferencesChanged }: Props & { api: Api; preferencesChanged?:()=>void; openPlayer: () => void; openQueue: () => void; queueOpen: boolean; openSettings?: () => void; onOutputOpen:()=>void }) {
  const state = client.state;
  const track = state?.current?.track;
  return <footer className="player core-player playback-controls">
    <div className="player-track-cell"><button className="player-track" onClick={openPlayer} aria-label="재생 화면 열기" aria-haspopup="dialog">
      <Artwork assetId={track?.id} /><span><strong>{track ? display(track.metadata.title) : '선택된 곡 없음'}</strong>
        <small>{track ? display(track.metadata.artist) : '재생 큐 보기'}</small></span>
    </button>
    {track&&<TrackPreferences key={track.id} api={api} assetId={track.id} showRating={false} disabledReason={state?.device_offline&&continuityFor(api)?'좋아요·별점은 Core 연결 후 변경할 수 있습니다.':undefined} changed={preferencesChanged}/>}
    </div>
    <PlaybackTransport client={client} run={run}/>
    <PlaybackActions api={api} client={client} run={run} openSettings={openSettings} onOutputOpen={onOutputOpen} queueOpen={queueOpen}/>
    <QueueToggle open={queueOpen} toggle={openQueue}/>
  </footer>;
}

/** The footer, full player and mini player keep the same utility order. */
export function PlaybackActions({client, run, api, lyricData, openSettings, onOutputOpen, queueOpen = false, layoutAction, mini = false}: Props & {
  api: Api; lyricData?: React.ComponentProps<typeof LyricsButton>['data']; openSettings?: () => void;
  onOutputOpen?: () => void; queueOpen?: boolean; layoutAction?: () => void; mini?: boolean;
}) {
  return <div className="playback-actions" role="group" aria-label="음량 및 재생 도구">
    <VolumeControl client={client}/>
    <div className="playback-action-buttons">
      <LyricsButton api={api} client={client} run={run} data={lyricData}/>
      {!mini && <OutputPicker client={client} run={run} openSettings={openSettings} onOpen={onOutputOpen} closeWhen={queueOpen}/>}
      <PlaybackToolsButton client={client} api={api} layoutAction={layoutAction}/>
    </div>
  </div>;
}

export function QueueToggle({open, toggle}: {open: boolean; toggle: () => void}) {
  return <button className="icon-button playback-queue-toggle" aria-label="재생목록" title="재생목록" aria-expanded={open} aria-controls="playback-queue-panel" onClick={toggle}><ListMusic size={20}/></button>;
}

export function PlaybackTransport({client, run}: Props) {
  const state = client.state;
  const failed = state?.observed_state === 'error';
  const playing = !failed && state?.desired_state === 'playing' && state.output.connected;
  const label = failed ? '다시 시도' : playing ? '일시 정지' : '재생';
  return <div className="player-center">{failed
    ? <div className="session-position playback-failure" role="status">{playbackStatus(state)}</div>
    : <PlaybackSeek client={client} run={run}/>}<div className="transport-buttons" role="group" aria-label="재생 조작">
      <button className={`icon-button transport-secondary ${state?.shuffled ? 'selected-control' : ''}`} aria-label="셔플" aria-pressed={state?.shuffled ?? false} disabled={!state || client.busy}
        onClick={() => run(() => client.act('shuffle', { shuffled: !state?.shuffled }))}><Shuffle size={17} /></button>
      <button className="icon-button" aria-label="이전 곡" disabled={!client.previousEnabled || !state?.queue_count} onClick={() => run(() => client.act('previous'))}><SkipBack size={18} /></button>
      <button className="transport-play" aria-label={label} title={label} disabled={client.busy || !state?.queue_count}
        onClick={() => run(() => client.act(playing ? 'pause' : 'play'))}>{failed ? <RotateCcw size={20} /> : playing ? <Pause size={20} fill="currentColor" /> : <Play size={20} fill="currentColor" />}</button>
      <button className="icon-button" aria-label="다음 곡" disabled={client.busy || !state?.queue_count} onClick={() => run(() => client.act('next'))}><SkipForward size={18} /></button>
      <button className={`icon-button transport-secondary ${state?.repeat_mode && state.repeat_mode !== 'off' ? 'selected-control' : ''}`} aria-label={`반복: ${state?.repeat_mode === 'one' ? '한 곡' : state?.repeat_mode === 'all' ? '전체' : '끔'}`}
        title="반복 끔 → 전체 → 한 곡" disabled={!state || client.busy} onClick={() => run(() => client.act('repeat', { repeat_mode: state?.repeat_mode === 'off' ? 'all' : state?.repeat_mode === 'all' ? 'one' : 'off' }))}>
        {state?.repeat_mode === 'one' ? <Repeat1 size={17} /> : <Repeat size={17} />}</button>
    </div></div>;
}

function PlaybackSeek({client, run}: Props) {
  const state = client.state;
  const observedPosition = usePlaybackPosition(client);
  const [seek, setSeek] = useState<number | null>(null);
  const pendingSeek = useRef<number | null>(null);
  useEffect(() => { pendingSeek.current = null; setSeek(null); }, [state?.playback_id]);
  const track = state?.current?.track;
  const length = Number(track?.metadata.duration) || 0;
  const position = Math.min(length, seek ?? observedPosition);
  function submitSeek() {
    if (pendingSeek.current !== null) { const value = pendingSeek.current; pendingSeek.current = null; setSeek(null); run(() => client.act('seek', { position: value })); }
  }
  return <div className="session-position"><span className="tabular">{duration(position)}</span>
      <input aria-label="재생 위치" type="range" min={0} max={length || 1} step={0.1} value={position}
        style={{'--progress': `${length ? position / length * 100 : 0}%`} as React.CSSProperties}
        disabled={client.busy || !track || !length} onChange={e => { pendingSeek.current = Number(e.target.value); setSeek(pendingSeek.current); }}
        onPointerUp={submitSeek} onKeyUp={submitSeek} onBlur={submitSeek} />
      <span className="tabular">{duration(length)}</span></div>;
}

export function VolumeControl({client}: {client: PlaybackClient}) {
  const volume = client.volume;
  const remote = !!client.state?.output.connected && client.state.output.id !== client.clientId;
  const disabled = !volume.ready || volume.fixed || remote;
  const label = remote ? '다른 기기에서 재생 중 · 해당 기기에서 음량 조절' : volume.fixed ? '출력 기기의 고정 음량' : '이 기기 음량';
  return <div className="volume-control" title={label}>
    <button className="icon-button" aria-label={volume.value ? '음소거' : '음소거 해제'} aria-pressed={!volume.value} disabled={disabled} onClick={volume.toggle}>
      {volume.value ? <Volume2 size={20}/> : <VolumeX size={20}/>}
    </button>
    <input type="range" aria-label="음량" aria-valuetext={`${Math.round(volume.value / (volume.max || 1) * 100)}%`} min={0} max={volume.max || 1} step={1} value={volume.value}
      style={{'--volume-progress': `${volume.value / (volume.max || 1) * 100}%`} as React.CSSProperties}
      disabled={disabled} onChange={e => volume.change(Number(e.target.value))}/>
    <span className="tabular">{Math.round(volume.value / (volume.max || 1) * 100)}%</span>
  </div>;
}
