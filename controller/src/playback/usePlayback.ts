import {QueueUndo} from './queueUndo';
import {presentationChanged} from './presentation';
import {playerVisible,observePlayerVisibility} from './visibility';
import {useVolume} from './useVolume';
import {usePlaybackTools} from './usePlaybackTools';
import {previousAction,readPlaybackPreferences} from './preferences';
import {useScreenAwake} from './useScreenAwake';
import { useCallback, useEffect, useRef, useState } from 'react';
import { eventId } from '../listening';
import { BrowserEndpoint } from './BrowserEndpoint';
import { NativeEndpoint } from './NativeEndpoint';
import {browserProfileId,refreshDesktopContext} from './streamQuality';
import {sessionEvents} from './sessionEvents';
import {continuityFor} from './coreContinuity';
import {isDirectConnection} from '../connectionBridge';
import { mergeState, queueHint } from './types';
import {rememberSession,rememberedSession,resumeServerSession} from './sessionMemory';
import { assertQueueGuard, type QueueGuard } from './queueMove';
import type { Action, ActionValues, Api, ClaimResult, CommandResult, PlaybackState, QueueSource, SessionSummary } from './types';

export function usePlayback(api: Api, enabled: boolean, onError: (message: string) => void, token = '', networkAvailable = true, sessionScope = '') {
  // Reconnecting changes access to Core, not the lifetime of the local audio
  // adapter. Keep a playing saved queue mounted while the online shell returns.
  const networkAvailableRef = useRef(networkAvailable);
  networkAvailableRef.current = networkAvailable;
  const [state, setState] = useState<PlaybackState | null>(null);
  const [sessions, setSessions] = useState<SessionSummary[]>([]);
  const [busy, setBusy] = useState(false);
  const [connected, setConnected] = useState(false);
  const stateRef = useRef<PlaybackState | null>(null);
  const coreSession=useRef<string|null>(null);
  const memoryScope=useRef('');
  if(sessionScope)memoryScope.current=sessionScope;
  const [restoredSession,setRestoredSession]=useState<string|null>(null);
  const receivedAt = useRef(performance.now());
  const endpoint = useRef<BrowserEndpoint | NativeEndpoint | null>(null);
  const audio = useRef<HTMLAudioElement>(null);
  const volume = useVolume(audio, enabled, onError);
  const clientId = useRef(eventId());
  const pending = useRef(false);
  const undo=useRef(new QueueUndo());
  const generation = useRef(0);
  const tools=usePlaybackTools(audio,enabled,()=>!!endpoint.current?.owns(),()=>issue('pause'),onError);
  useScreenAwake(enabled&&state?.output.id===clientId.current&&!!state?.output.connected&&state.desired_state==='playing'&&state.observed_state==='playing');
  const ingest = useCallback((incoming: PlaybackState) => {
    setConnected(true);
    if (stateRef.current?.id !== incoming.id) {
      try { sessionStorage.setItem('music-core.playback-session', incoming.id); } catch { /* Storage can be disabled. */ }
    }
    const next = mergeState(stateRef.current, incoming);
    if(!next.device_offline&&!isDirectConnection()){
      coreSession.current=next.id;
      try{rememberSession(localStorage,memoryScope.current,next.id);}catch{/* Storage may be disabled. */}
    }
    const previous=stateRef.current;
    if(previous?.output.id===clientId.current && next.output.id!==clientId.current)tools.cancel();
    if(previous?.id!==next.id||!pending.current&&!undo.current.canUndo(next))undo.current.clear();
    stateRef.current = next;
    tools.track(next.current?.track.metadata??null);
    if(!previous||next.playback_id!==previous.playback_id||next.position!==previous.position||next.reported_sequence!==previous.reported_sequence||next.observed_state!==previous.observed_state||next.seek_revision!==previous.seek_revision)receivedAt.current=performance.now();
    // An unchanged poll must not rerender the entire music browser. Keep the
    // freshest lease/report snapshot for commands and the audio adapter.
    if(presentationChanged(previous,next))setState(next);
    endpoint.current?.update(next);
  }, []);

  const refresh = useCallback(async () => {
    const current = stateRef.current, epoch = generation.current;
    if (!current) return;
    const value = await api<PlaybackState>(`/playback/sessions/${current.id}?${current.queue !== null ? `known_version=${current.version}&${queueHint(current)}` : ""}`);
    if (epoch === generation.current && (stateRef.current?.id === value.id||NativeEndpoint.present()&&(current.device_offline||value.device_offline))) ingest(value);
  }, [api, ingest]);

  async function retry<T>(request: () => Promise<T>): Promise<T> {
    try { return await request(); }
    catch (error) {
      const status = (error as { status?: number }).status;
      if (status && status < 500) throw error;
      return await request(); // Same command ID and expected version; Core's receipt makes retry safe.
    }
  }

  async function issue(action: Action, values: ActionValues = {}) {
    const current = stateRef.current, epoch = generation.current;
    if (!current) throw new Error('재생 세션을 불러오는 중입니다.');
    const body = { action, command_id: eventId(), expected_version: current.version, ...values };
    const local=endpoint.current instanceof BrowserEndpoint ? endpoint.current : null;
    if(['play','next','previous','select','replace','clear','stop'].includes(action))tools.resume();
    local?.beginCommand(body.command_id,action);
    let reconciled=true;
    try {
      const result = await retry(() => api<CommandResult>(`/playback/sessions/${current.id}/commands?${queueHint(current)}`, 'POST', body));
      if (generation.current === epoch && stateRef.current?.id === current.id) ingest(result.session);
      return result.session;
    } catch (error) {
      reconciled=false;
      await refresh().then(()=>{reconciled=true;}).catch(() => {});
      throw error;
    } finally {local?.finishCommand(body.command_id,reconciled);}
  }

  async function exclusive<T>(work: () => Promise<T>) {
    if (pending.current) throw new Error('앞선 재생 명령을 처리 중입니다.');
    pending.current = true;
    setBusy(true);
    try { return await work(); }
    finally { pending.current = false; setBusy(false); }
  }

  async function claimOutput(takeover: boolean) {
    const current = stateRef.current, adapter = endpoint.current, epoch = generation.current;
    if (!current || !adapter) throw new Error('재생 출력을 준비하는 중입니다.');
    const started = performance.now();
    const body = { command_id: eventId(), expected_version: current.version, client_id: clientId.current,
      label: adapter instanceof NativeEndpoint ? 'Android 네이티브' : window.MusicCoreDesktop ? (window.MusicCoreDesktop.platform==='win32'?'Windows 앱':'Linux 앱') : /Android/i.test(navigator.userAgent) ? 'Android 브라우저' : /iPhone|iPad/i.test(navigator.userAgent) ? 'iOS 브라우저' : 'PC 브라우저', takeover };
    try {
      const result = await retry(() => api<ClaimResult>(`/playback/sessions/${current.id}/output/claim?${queueHint(current)}`, 'POST', body));
      if (generation.current !== epoch || stateRef.current?.id !== current.id) return;
      ingest(result.session);
      await adapter.acceptClaim({...result, session: stateRef.current!}, started);
    } catch (error) {
      await refresh().catch(() => {});
      throw error;
    }
  }

  useEffect(() => {
    if (!enabled || (!NativeEndpoint.present() && !audio.current)) return;
    const epoch = ++generation.current;
    continuityFor(api)?.open();
    let stopped = false;
    let timer: ReturnType<typeof setTimeout>;
    let listUpdated = 0;
    let notified=false,refreshing=false,notificationPending=false,polling=false;
    const eventsAbort=new AbortController();
    let adapter: BrowserEndpoint | NativeEndpoint | null = null;
    const poll = async () => {
      if(stopped||polling||NativeEndpoint.present()&&!playerVisible())return;
      polling=true;
      try {
        if(!NativeEndpoint.present())void refreshDesktopContext();
        if(stopped)return;
        const continuity=continuityFor(api);
        if(!networkAvailableRef.current&&!continuity?.active)return;
        if(networkAvailableRef.current&&continuity?.active&&adapter instanceof BrowserEndpoint) {
          const local=adapter;
          const result=await continuity.reconnect(()=>local.position(),()=>tools.blocked());
          if(stopped)return;
          if(result){ingest(result.claim.session);local.acceptClaim(result.claim,result.started,result.ticket);}
        }
        if (!stateRef.current) {
          let selected: string | null = null;
          try { selected = !isDirectConnection()?rememberedSession(localStorage,memoryScope.current):null; } catch { /* Storage can be disabled. */ }
          // A scoped persistent choice replaces the old unscoped sessionStorage
          // value. The server rechecks ownership before returning this session.
          if (adapter instanceof NativeEndpoint && adapter.sessionId) selected = adapter.sessionId;
          let initial: PlaybackState;
          try {
            initial = selected ? await api<PlaybackState>(`/playback/sessions/${encodeURIComponent(selected)}`) : await api<PlaybackState>('/playback/current', 'PUT');
          } catch (error) {
            if (![403, 404].includes((error as { status?: number }).status || 0)) throw error;
            initial = await api<PlaybackState>('/playback/current', 'PUT');
          }
          if (stopped || epoch !== generation.current) return;
          ingest(initial);
          if(selected===initial.id&&!initial.device_offline&&initial.current&&initial.queue_count&&!initial.output.connected)setRestoredSession(initial.id);
        } else if(!notified)await refresh();
        if (!stopped && (performance.now() - listUpdated > 60000 || listUpdated === 0)) {
          const list = await api<SessionSummary[]>('/playback/sessions');
          if (!stopped) { setSessions(list); listUpdated = performance.now(); }
        }
      } catch (error) {
        if (!stopped) {
          if(stateRef.current?.device_offline&&[401,403,404].includes((error as {status?:number}).status||0))adapter?.stop();
          setConnected(false);
          onError(error instanceof Error ? error.message : '재생 세션 연결을 확인하세요.');
        }
      } finally {
        polling=false;
        if (!stopped&&(!NativeEndpoint.present()||playerVisible())) timer = setTimeout(poll, notified?15000:3000);
      }
    };
    const stopVisibility=observePlayerVisibility(()=>{
      if(!NativeEndpoint.present())return;
      clearTimeout(timer);if(adapter&&playerVisible())void poll();
    });
    if(!NativeEndpoint.present()&&!isDirectConnection())void (async()=>{
      while(!stopped){
        try{if(networkAvailableRef.current)await sessionEvents(token,eventsAbort.signal,event=>{
          const current=stateRef.current;
          if(!current||event.session_id&&event.session_id!==current.id)return;
          // This output's report already returned the same snapshot.
          if(event.output_id===clientId.current&&event.transport_revision===current.transport_revision&&event.version===current.version)return;
          notificationPending=true;
          if(refreshing)return;
          void (async()=>{refreshing=true;try{while(notificationPending&&!stopped){notificationPending=false;await refresh();}}catch{}finally{refreshing=false;}})();
        },()=>{notified=true;});}
        catch{notified=false;}
        if(!stopped){notified=false;await new Promise<void>(resolve=>{const done=()=>{clearTimeout(timeout);eventsAbort.signal.removeEventListener('abort',done);resolve();};const timeout=setTimeout(done,3000);eventsAbort.signal.addEventListener('abort',done,{once:true});});}
      }
    })();
    void (async () => {
      try {
        if (NativeEndpoint.present()) {
          adapter = await NativeEndpoint.connect(token);
          clientId.current = adapter.clientId;
        } else {
          adapter = new BrowserEndpoint(audio.current!, api, clientId.current, incoming => {
            if (!stopped && (stateRef.current?.id === incoming.id||continuityFor(api)?.active&&incoming.id.startsWith('offline:'))) ingest(incoming);
          }, refresh, message => { setConnected(false); onError(message); }, () => {
            void exclusive(() => issue('pause')).catch(error => onError(error.message));
          },()=>tools.blocked());
        }
        if (stopped) { adapter.dispose(); return; }
        endpoint.current = adapter;
        void poll();
      } catch (error) { if (!stopped) onError(error instanceof Error ? error.message : '출력 어댑터 연결 실패'); }
    })();
    return () => {
      stopped = true;
      ++generation.current;
      clearTimeout(timer);
      eventsAbort.abort();
      stopVisibility();
      tools.cancel();
      adapter?.dispose();
      continuityFor(api)?.close();
      endpoint.current = null;
      stateRef.current = null;
      undo.current.clear();
      setState(null);
      setRestoredSession(null);
      setConnected(false);
    };
  }, [enabled, api, ingest, refresh, onError, token]);

  const act = (action: Action, values: ActionValues = {}) => exclusive(async () => {
    const current=stateRef.current;
    if(action==='previous'&&current){
      const position=(endpoint.current instanceof BrowserEndpoint?endpoint.current.position():null)??current.position;
      const preferences=readPlaybackPreferences();
      if(previousAction(preferences.restartPrevious,!!current.current_entry_id,position,preferences.restartPreviousSeconds)==='seek'){action='seek';values={position:0};}
    }
    const position=(endpoint.current instanceof BrowserEndpoint?endpoint.current.position():null)??current?.position??0;
    const next = await issue(action, values);
    if(current&&stateRef.current){if(next.version===stateRef.current.version)undo.current.remember(current,stateRef.current,action,values,position);else undo.current.clear();}
    if (next.desired_state === 'playing' && !next.output.connected && ['play', 'select', 'replace'].includes(action)) await claimOutput(false);
    return next;
  });

  useEffect(()=>{if(!NativeEndpoint.present()||state?.output.id!==clientId.current||!state.output.connected)return;
    const timer=setTimeout(()=>void tools.refresh().catch(()=>{}),500);return()=>clearTimeout(timer);
  },[state?.output.id,state?.output.connected]);

  return {
    restoredSession,
    resumeCore:()=>exclusive(async()=>{
      const epoch=generation.current;
      if(await resumeServerSession({getState:()=>stateRef.current,valid:()=>epoch===generation.current,refresh,
        owns:()=>!!endpoint.current?.owns(),prepare:()=>tools.resume(),claim:()=>claimOutput(false),play:()=>issue('play'),clientId:clientId.current}))setRestoredSession(null);
    }),
    returnToCore: () => exclusive(async()=>{
      tools.cancel();
      if(NativeEndpoint.present())await import('./NativeEndpoint').then(({nativeRequest})=>nativeRequest('continuity-exit'));
      else {continuityFor(api)?.cancelDetach();endpoint.current?.stop();}
      const current=coreSession.current;
      const value=await api<PlaybackState>(current?`/playback/sessions/${current}`:'/playback/current',current?'GET':'PUT');
      ingest(value);
    }),
    savedPlan: (id:string) => exclusive(async()=>{
      const adapter=endpoint.current;
      if(!(adapter instanceof BrowserEndpoint)||!continuityFor(api))throw Error('저장 음악 재생 어댑터가 없습니다.');
      if(adapter.owns())await issue('release_output').catch(()=>{});
      const result=await api<ClaimResult>('/player/offline','POST',{action:'play',id,client_id:clientId.current});
      tools.resume();ingest(result.session);adapter.acceptClaim(result,performance.now());
    }),
    resumeSaved: () => exclusive(async()=>{
      const adapter=endpoint.current,current=stateRef.current,epoch=generation.current;
      if(!(adapter instanceof BrowserEndpoint)||!continuityFor(api))throw Error('저장 음악 재생 어댑터가 없습니다.');
      const release=adapter.owns()&&!current?.device_offline&&current?{id:current.id,version:current.version}:undefined;
      const result=await api<ClaimResult>('/player/offline','POST',{action:'resume',client_id:clientId.current,...(release?{release}:{})});
      if(epoch!==generation.current)return;
      tools.resume();ingest(result.session);adapter.acceptClaim(result,performance.now());
    }),
    automaticRecommendation: (enabled: boolean) => exclusive(async () => {
      let current=stateRef.current;
      if(!current)throw new Error('재생 세션을 불러오는 중입니다.');
      if(!enabled){
        const result=await api<CommandResult>(`/playback/sessions/${current.id}/autodj`,'PUT',{
          command_id:eventId(),expected_version:current.version,enabled:false});
        if(stateRef.current?.id===result.session.id)ingest(result.session);
        return;
      }
      const seed=current.current?.asset_id,session=current.id;
      if(!seed)throw new Error('먼저 곡을 선택하세요.');
      const recipe={sources:[{name:'곡 기반 추천',kind:'sonic',weight:100,seed_asset_id:seed,fallback:'metadata'}],count:30,
        artist_gap:0,album_gap:0,exclude_recent:30};
      const preview=await api<{selected:number;warnings:string[]}>('/discovery/preview','POST',{recipe});
      if(!preview.selected)throw new Error(preview.warnings.join(' ')||'현재 곡의 추천 후보가 없습니다.');
      if(stateRef.current?.id!==session||stateRef.current.current?.asset_id!==seed)throw new Error('재생 곡이 바뀌었습니다. 현재 곡으로 다시 켜세요.');
      const recipes=await api<{id:string;name:string;version:number}[]>('/mix/recipes');
      const saved=recipes.find(value=>value.id===session);
      if(saved&&!saved.name.startsWith('자동 추천 · '))throw new Error('기존 믹스를 보존하기 위해 자동 추천을 시작하지 않았습니다.');
      await api('/mix/recipes/'+session,'PUT',{name:'자동 추천 · '+current.name,recipe,expected_version:saved?.version??0});
      if(stateRef.current?.id!==session)throw new Error('재생 세션이 바뀌었습니다. 다시 켜세요.');
      if(stateRef.current.repeat_mode!=='off')await issue('repeat',{repeat_mode:'off'});
      if(stateRef.current?.shuffled)await issue('shuffle',{shuffled:false});
      current=stateRef.current;
      if(!current||current.id!==session)throw new Error('재생 세션을 확인하세요.');
      const result=await api<CommandResult>(`/playback/sessions/${session}/autodj`,'PUT',{
        command_id:eventId(),expected_version:current.version,enabled:true,recipe_id:session,
        target:20,low_water:5,sonic_seed_mode:'current'});
      if(stateRef.current?.id===result.session.id)ingest(result.session);
    }),
    volume, tools, get state(){return stateRef.current;}, sessions, busy: busy || !connected, connected, audio, clientId: clientId.current, refresh,
    positionSnapshot:()=>({state:stateRef.current,receivedAt:receivedAt.current}),
    qualityProfileId: NativeEndpoint.present() ? clientId.current : browserProfileId(),
    act, canUndo:undo.current.canUndo(state),
    undo:()=>exclusive(async()=>{await undo.current.undo(()=>{const s=stateRef.current;return s&&endpoint.current instanceof BrowserEndpoint?{...s,position:endpoint.current.position()??s.position}:s;},issue);setState(s=>s?{...s}:s);}),
    move: (values: {entry_id: string; before_entry_id: string | null}, guard: QueueGuard) => exclusive(async () => {
      assertQueueGuard(stateRef.current, guard);
      const before=stateRef.current!;const next=await issue('move', values);
      if(next.version===stateRef.current?.version)undo.current.remember(before,stateRef.current!,'move',values);else undo.current.clear();return next;
    }),
    replace: (source: QueueSource, start_index = 0) => act('replace', { source, start_index }),
    random: (source: QueueSource) => act('replace', {source, random_start: true}),
    claimHere: () => exclusive(async () => {
      tools.resume();
      await claimOutput(!!stateRef.current?.output.connected);
      if (stateRef.current?.current && stateRef.current.desired_state !== 'playing') await issue('play');
    }),
    allowAudio: () => endpoint.current?.allowAudio() ?? Promise.resolve(),
    switchSession: (id: string) => exclusive(async () => {
      if (stateRef.current?.id === id) return;
      if (endpoint.current?.owns()) await issue('release_output');
      endpoint.current?.stop();
      const value = await api<PlaybackState>(`/playback/sessions/${id}`);
      ingest(value);
    }),
    createSession: (name: string) => exclusive(async () => {
      const body = { id: eventId(), name };
      const value = await retry(() => api<PlaybackState>('/playback/sessions', 'POST', body));
      if (endpoint.current?.owns()) await issue('release_output');
      endpoint.current?.stop();
      ingest(value);
      setSessions(await api<SessionSummary[]>('/playback/sessions'));
    }),
    stopLocal: () => endpoint.current?.stop(),
    localPosition: () => endpoint.current instanceof BrowserEndpoint ? endpoint.current.position() : null,
  };
}

export type PlaybackClient = ReturnType<typeof usePlayback>;
