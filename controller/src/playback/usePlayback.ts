import {QueueUndo} from './queueUndo';
import {enableAutomaticRecommendation} from './automaticRecommendationCommand';
import {presentationChanged} from './presentation';
import {playerVisible,observePlayerVisibility} from './visibility';
import {useVolume} from './useVolume';
import {usePlaybackTools} from './usePlaybackTools';
import {previousAction,readPlaybackPreferences} from './preferences';
import {PreviousPresses} from './previousPresses';
import {useScreenAwake} from './useScreenAwake';
import { useCallback, useEffect, useRef, useState } from 'react';
import { eventId } from '../listening';
import { BrowserEndpoint } from './BrowserEndpoint';
import { NativeEndpoint, nativeRequest } from './NativeEndpoint';
import {browserProfileId,refreshDesktopContext} from './streamQuality';
import {sessionEvents} from './sessionEvents';
import {continuityFor} from './coreContinuity';
import {isDirectConnection} from '../connectionBridge';
import { mergeState, queueHint } from './types';
import {rememberSession,rememberedSession,resumeServerSession} from './sessionMemory';
import { assertQueueGuard, type QueueGuard } from './queueMove';
import type { Action, ActionValues, Api, ClaimResult, CommandResult, PlaybackState, QueueSource, SessionSummary } from './types';

type OutputOffer = {selectionId: string|null; requestedVolume: number|null; volumeRevision: string|null};

function outputIdentity(adapter: BrowserEndpoint | NativeEndpoint) {
  if (adapter instanceof NativeEndpoint) return {deviceName:'Android 앱', deviceKind:'android'};
  const platform = window.MusicCoreDesktop?.platform;
  if (platform === 'win32') return {deviceName:'Windows 앱', deviceKind:'windows'};
  if (platform === 'linux') return {deviceName:'Linux 앱', deviceKind:'linux'};
  if (/Android/i.test(navigator.userAgent)) return {deviceName:'Android 브라우저', deviceKind:'android'};
  if (/iPhone|iPad/i.test(navigator.userAgent)) return {deviceName:'iOS 브라우저', deviceKind:'ios'};
  return {deviceName:'PC 브라우저', deviceKind:'browser'};
}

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
  const clientId = useRef('');
  if(!clientId.current)clientId.current=window.MusicCoreDesktop?.platform==='win32'?browserProfileId():eventId();
  const pending = useRef(false);
  const previousPresses=useRef(new PreviousPresses<PlaybackState>());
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
    continuityFor(api)?.observePlayback(next);
    tools.track(next.current?.track.metadata??null,next.current?.origin?.kind==='album'&&!next.shuffled);
    if(!previous||next.playback_id!==previous.playback_id||next.position!==previous.position||next.reported_sequence!==previous.reported_sequence||next.observed_state!==previous.observed_state||next.seek_revision!==previous.seek_revision)receivedAt.current=performance.now();
    // An unchanged poll must not rerender the entire music browser. Keep the
    // freshest lease/report snapshot for commands and the audio adapter.
    if(presentationChanged(previous,next))setState(next);
    endpoint.current?.update(next);
  }, [api]);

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

  async function claimOutput(takeover: boolean, awaitingPlay=false, selectionId?: string) {
    const current = stateRef.current, adapter = endpoint.current, epoch = generation.current;
    if (!current || !adapter) throw new Error('재생 출력을 준비하는 중입니다.');
    const started = performance.now();
    const body = { command_id: eventId(), expected_version: current.version, client_id: clientId.current,
      label: outputIdentity(adapter).deviceName, takeover,
      ...(awaitingPlay ? {paused_only:true} : {}), ...(selectionId ? {selection_id:selectionId} : {}) };
    try {
      const result = await retry(() => api<ClaimResult>(`/playback/sessions/${current.id}/output/claim?${queueHint(current)}`, 'POST', body));
      if (generation.current !== epoch || stateRef.current?.id !== current.id) return;
      ingest(result.session);
      const claimed={...result, session: stateRef.current!};
      if(adapter instanceof BrowserEndpoint)await adapter.acceptClaim(claimed, started, undefined, awaitingPlay);
      else await adapter.acceptClaim(claimed, started, awaitingPlay);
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
    let presenceTimer: ReturnType<typeof setTimeout>;
    let presenceBusy=false, presenceAgain=false, registryUnavailableFor='';
    let volumeRevision: string|null = null;
    let listUpdated = 0;
    let startupOutput=false;
    let notified=false,refreshing=false,notificationPending=false,polling=false;
    const eventsAbort=new AbortController();
    let adapter: BrowserEndpoint | NativeEndpoint | null = null;
    const registerOutput = async () => {
      if (stopped) return;
      if (presenceBusy) {presenceAgain=true; return;}
      clearTimeout(presenceTimer);
      presenceBusy=true;
      let retryAfter=5000;
      try {
        const current=stateRef.current;
        if (!current || !adapter || current.device_offline || isDirectConnection() || !networkAvailableRef.current ||
          registryUnavailableFor===current.id || adapter instanceof NativeEndpoint&&(!playerVisible()||adapter.owns())) return;
        const device=outputIdentity(adapter);
        const element=adapter instanceof BrowserEndpoint && device.deviceKind!=='ios' ? audio.current : null;
        const path=`/playback/sessions/${encodeURIComponent(current.id)}/outputs/poll`;
        const offer=await api<OutputOffer>(path,'POST',{
          deviceId:clientId.current, ...device, ...(element?{volume:element.muted?0:element.volume}:{}),
          ...(element&&volumeRevision?{volumeRevision}:{})
        });
        if (stopped || stateRef.current?.id!==current.id) return;
        if (offer.selectionId && !pending.current) {
          await refresh();
          if (!stopped && stateRef.current?.id===current.id && !pending.current) {
            await exclusive(()=>claimOutput(false,true,offer.selectionId!));
          }
        }
        if (element && offer.volumeRevision && offer.volumeRevision!==volumeRevision && offer.requestedVolume!==null &&
          Number.isFinite(offer.requestedVolume) && offer.requestedVolume>=0 && offer.requestedVolume<=1) {
          element.volume=offer.requestedVolume;
          element.muted=false;
          try {localStorage.setItem('music-core.volume',String(element.volume));} catch { /* Optional preference. */ }
          volumeRevision=offer.volumeRevision;
          presenceAgain=true;
        }
        if (!notified && adapter.owns()) retryAfter=1000;
      } catch(error) {
        const status=(error as {status?:number}).status;
        if (status===404 || status===405 || status===501) registryUnavailableFor=stateRef.current?.id??'';
      } finally {
        presenceBusy=false;
        if (!stopped) {
          const delay=presenceAgain?0:retryAfter;
          presenceAgain=false;
          presenceTimer=setTimeout(registerOutput,delay);
        }
      }
    };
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
        if(networkAvailableRef.current&&!continuity?.active&&adapter instanceof BrowserEndpoint&&!pending.current)await adapter.reconnectOutput();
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
          startupOutput=window.MusicCoreDesktop?.platform==='win32'&&!isDirectConnection()&&!initial.device_offline
            &&initial.desired_state!=='playing'&&(!initial.output.connected||initial.output.id===clientId.current);
        } else if(!notified||startupOutput)await refresh();
        const fresh=stateRef.current;
        if(startupOutput && fresh && !stopped){
          if(fresh.desired_state==='playing'||fresh.output.connected&&fresh.output.id!==clientId.current)startupOutput=false;
          else if(!fresh.output.connected&&!pending.current){
            startupOutput=false;
            try{await exclusive(()=>claimOutput(false,true));}
            catch(error){if((error as {status?:number}).status!==409)onError('Windows 재생 출력을 연결하지 못했습니다.');}
          }
        }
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
        if (!stopped&&(!NativeEndpoint.present()||playerVisible())) timer = setTimeout(poll, notified&&!startupOutput?15000:3000);
      }
    };
    const nativeOutputChanged=()=>{void registerOutput();};
    if(NativeEndpoint.present()) window.addEventListener('music-core-output-changed',nativeOutputChanged);
    const refreshRoute=async()=>{
      await refreshDesktopContext(true);
      if(stopped||!(adapter instanceof BrowserEndpoint))return;
      const current=stateRef.current;
      if(current)adapter.update(current);
      clearTimeout(timer);
      void poll();
    };
    const connection=(navigator as Navigator & {connection?:EventTarget}).connection;
    const routeChanged=()=>void refreshRoute();
    if(!NativeEndpoint.present()){
      window.addEventListener('online',routeChanged);
      connection?.addEventListener?.('change',routeChanged);
      navigator.mediaDevices?.addEventListener('devicechange',routeChanged);
    }
    const stopVisibility=observePlayerVisibility(()=>{
      if(!adapter||!playerVisible())return;
      if(adapter instanceof BrowserEndpoint){void refreshRoute();return;}
      clearTimeout(timer);void poll();void registerOutput();
    });
    if(!NativeEndpoint.present()&&!isDirectConnection())void (async()=>{
      while(!stopped){
        try{if(networkAvailableRef.current)await sessionEvents(token,eventsAbort.signal,event=>{
          const current=stateRef.current;
          if(!current||event.session_id&&event.session_id!==current.id)return;
          if(event.outputs_changed)void registerOutput();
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
          },()=>tools.blocked(),tools.setTrackLevel);
        }
        if (stopped) { adapter.dispose(); return; }
        endpoint.current = adapter;
        void poll().finally(()=>{void registerOutput();});
      } catch (error) { if (!stopped) onError(error instanceof Error ? error.message : '출력 어댑터 연결 실패'); }
    })();
    return () => {
      stopped = true;
      window.removeEventListener('music-core-output-changed',nativeOutputChanged);
      window.removeEventListener('online',routeChanged);
      connection?.removeEventListener?.('change',routeChanged);
      navigator.mediaDevices?.removeEventListener('devicechange',routeChanged);
      clearTimeout(presenceTimer);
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

  const applyAction = async (action: Action, values: ActionValues, restartAllowed=false) => {
    const current=stateRef.current;
    if(restartAllowed&&action==='previous'&&current){
      const position=(endpoint.current instanceof BrowserEndpoint?endpoint.current.position():null)??current.position;
      const preferences=readPlaybackPreferences();
      if(previousAction(preferences.restartPrevious,!!current.current_entry_id,position,preferences.restartPreviousSeconds)==='seek'){action='seek';values={position:0};}
    }
    const position=(endpoint.current instanceof BrowserEndpoint?endpoint.current.position():null)??current?.position??0;
    const next = await issue(action, values);
    if(current&&stateRef.current){if(next.version===stateRef.current.version)undo.current.remember(current,stateRef.current,action,values,position);else undo.current.clear();}
    if (next.desired_state === 'playing' && !next.output.connected && ['play', 'select', 'replace'].includes(action)) await claimOutput(false);
    return next;
  };
  const act = (action: Action, values: ActionValues = {}) => {
    if(action!=='previous')return exclusive(()=>applyAction(action,values));
    const epoch=generation.current,session=stateRef.current?.id;
    return previousPresses.current.press(exclusive,first=>{
      if(epoch!==generation.current||session!==stateRef.current?.id)throw Error('재생 세션이 변경됐습니다.');
      return applyAction('previous',values,first);
    });
  };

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
      const epoch=generation.current,detachedId=stateRef.current?.id;
      const native=NativeEndpoint.present(),continuity=continuityFor(api),current=coreSession.current;
      const confirmed=native ? (await nativeRequest<{session?:PlaybackState}>('continuity-exit')).session : undefined;
      const value=confirmed??await (continuity
        ?continuity.readCoreSession(current)
        :api<PlaybackState>(current?`/playback/sessions/${encodeURIComponent(current)}`:'/playback/current',current?'GET':'PUT'));
      if(epoch!==generation.current||stateRef.current?.id!==detachedId)return;
      tools.cancel();
      if(!native){continuity?.cancelDetach();endpoint.current?.stop();}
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
      const current=stateRef.current;
      if(!current)throw new Error('재생 세션을 불러오는 중입니다.');
      if(!enabled){
        const result=await api<CommandResult>(`/playback/sessions/${current.id}/autodj`,'PUT',{
          command_id:eventId(),expected_version:current.version,enabled:false});
        if(stateRef.current?.id===result.session.id)ingest(result.session);
        return;
      }
      const result=await enableAutomaticRecommendation(api,()=>stateRef.current,current);
      if(stateRef.current?.id===result.session.id)ingest(result.session);
    }),
    volume, tools, get state(){return stateRef.current;}, sessions, busy: busy || !connected, connected, audio, clientId: clientId.current, refresh,
    positionSnapshot:()=>({state:stateRef.current,receivedAt:receivedAt.current}),
    qualityProfileId: NativeEndpoint.present() ? clientId.current : browserProfileId(),
    act, previousEnabled:connected&&(!busy||previousPresses.current.active), canUndo:undo.current.canUndo(state),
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
