import {queueHint} from './types';
import type { Action, Api, ClaimResult, PlaybackState, ReportResult } from './types';
import {browserContext, qualityContextKey, streamProfileKey, type StreamContext, type StreamDecision} from './streamQuality';
import {PreparedTransition,type PreparedNext} from './preparedTransition';
import {continuityFor} from './coreContinuity';

type Lease = { token: string; generation: number; deadline: number; sequence: number; session: string };
type Failure = 'autoplay' | 'media_unsupported' | 'network' | 'file_unavailable' | 'decode' | 'unknown';
export type PlaybackTicket={url:string;entry_id:string;playback_id:string;stream?:StreamDecision;quality_version?:number};

/** Only browser-specific audio belongs here; queue and session decisions belong to Core. */
export class BrowserEndpoint {
  private state: PlaybackState | null = null;
  private lease: Lease | null = null;
  private disposed = false;
  private generation = 0;
  private targetRevision = -1;
  private appliedRevision = -1;
  private appliedSeek = -1;
  private loadedKey = '';
  private streamOffset = 0;
  private converted = false;
  private qualityKey = '';
  private targetQuality = '';
  private policyContext: StreamContext | undefined;
  private profileKey = 'original';
  private localCommand: string | null = null;
  private reporting = false;
  private lastReport = 0;
  private reportAgain = false;
  private expectedPause = false;
  private failure: Failure | null = null;
  private recoveryTimer: ReturnType<typeof setTimeout> | null = null;
  private recoveryAttempts = 0;
  private playingSince: number | null = null;
  private retryReload = false;
  private recoveryPosition: number | null = null;
  private preparing: {generation:number;position:number} | null = null;
  private next:PreparedTransition|null=null;
  private nextAbort:AbortController|null=null;
  private nextAttempt='';
  private nextRetryAt=0;
  private transitioning=false;
  private preparedTicket:PreparedNext|null=null;
  private returnTicket:PlaybackTicket|null=null;
  private networkLost=false;
  private detaching=false;
  private timer: ReturnType<typeof setInterval>;
  private watchdog: ReturnType<typeof setInterval>;
  private listeners: Array<[string, EventListener]> = [];

  constructor(private audio: HTMLAudioElement, private api: Api, readonly clientId: string,
    private ingest: (state: PlaybackState) => void, private refresh: () => Promise<void>,
    private onError: (message: string) => void, private onPause: () => void,private sleepBlocked:()=>boolean=()=>false) {
    this.listen('ended', () => void this.report());
    this.listen('playing', () => {
      this.failure = null;
      if(this.playingSince===null)this.playingSince=performance.now();
      this.cancelRecovery();
      void this.report();
    });
    this.listen('waiting', () => { this.playingSince=null; void this.report(); });
    this.listen('pause', () => {
      const expected = this.expectedPause;
      this.expectedPause = false;
      this.playingSince=null;
      if (!expected && !this.localCommand && !audio.ended && this.owns() && this.appliedRevision === this.state?.transport_revision && this.state?.desired_state === 'playing') this.onPause();
      void this.report();
    });
    this.listen('error', () => {
      const code = audio.error?.code;
      this.failure = code === 2 ? 'network' : code === 3 ? 'decode' : code === 4 ? 'media_unsupported' : 'unknown';
      this.playingSince=null;
      this.scheduleRecovery();
      void this.report();
    });
    this.timer = setInterval(() => {
      const active=!this.audio.paused&&!this.audio.ended;
      if(active&&!this.failure&&this.audio.readyState>=3&&this.playingSince!==null&&performance.now()-this.playingSince>=30000)this.recoveryAttempts=0;
      if(performance.now()-this.lastReport>=(active?5000:7000))void this.report();
      void this.prepareNext();
    },1000);
    this.watchdog = setInterval(() => {
      if (this.lease && performance.now() >= this.lease.deadline) {
        const state=this.state,position=this.streamOffset+(Number.isFinite(this.audio.currentTime)?this.audio.currentTime:0);
        const canContinue=this.networkLost&&state&&this.loadedKey&&this.appliedSeek===state.seek_revision&&!this.localCommand&&!this.next?.request;
        const playing=state?.desired_state==='playing'&&!this.audio.paused&&!this.sleepBlocked()||state?.desired_state==='playing'&&this.failure==='network'&&!this.sleepBlocked();
        this.stop();
        if(canContinue&&continuityFor(this.api)) {void this.continueSaved(state,position,playing);return;}
        this.onError('출력 연결이 만료되어 이 브라우저의 재생을 멈췄습니다. 연결을 확인하고 여기서 다시 재생하세요.');
      }
    }, 500);
  }

  private listen(name: string, handler: EventListener) {
    this.audio.addEventListener(name, handler);
    this.listeners.push([name, handler]);
  }

  owns() {
    const state = this.state, lease = this.lease;
    return !!(!this.disposed && lease && state && lease.session === state.id && state.output.id === this.clientId &&
      state.output.generation === lease.generation && state.output.connected && performance.now() < lease.deadline);
  }

  position() {
    if(!this.owns() || !this.loadedKey || this.appliedSeek !== this.state?.seek_revision)return null;
    return this.streamOffset + (Number.isFinite(this.audio.currentTime) ? this.audio.currentTime : 0);
  }

  acceptClaim(result: ClaimResult, requestStarted: number,ticket?:PlaybackTicket) {
    this.stop();
    if (!result.lease_token || result.lease_seconds <= 0) throw new Error('출력 연결이 만료됐습니다. 다시 연결하세요.');
    this.lease = { token: result.lease_token, generation: result.session.output.generation,
      deadline: requestStarted + result.lease_seconds * 1000, sequence: 0, session: result.session.id };
    this.returnTicket=ticket??null;
    this.update(result.session);
  }

  update(state: PlaybackState) {
    const previous=this.state;
    if(previous&&(previous.id!==state.id||previous.playback_id!==state.playback_id||previous.transport_revision!==state.transport_revision))this.resetRecovery();
    this.state = state;
    if(this.next&&!this.next.valid(state)) {
      if(this.next.request&&this.next.adopted(state)&&this.owns()&&!this.localCommand&&!this.sleepBlocked())this.preparedTicket=this.next.next;
      this.discardNext();
    }
    if (!this.owns()) {
      if (this.lease) this.stop();
      return;
    }
    if(this.localCommand)return;
    const quality=`${state.output.quality?.version ?? 0}:${qualityContextKey(browserContext(),this.policyContext)}`;
    if(this.targetQuality&&quality!==this.targetQuality)this.discardNext();
    if (state.transport_revision === this.targetRevision && quality === this.targetQuality) return;
    this.targetQuality = quality;
    this.targetRevision = state.transport_revision;
    const generation = ++this.generation;
    void this.apply(state, generation);
  }

  private valid(generation: number) { return generation === this.generation && this.owns(); }

  private async continueSaved(state:PlaybackState,position:number,playing:boolean) {
    const continuity=continuityFor(this.api),generation=this.generation;
    this.detaching=true;
    try {
      const result=await continuity?.detach(state,position,playing);
      if(this.disposed||generation!==this.generation){continuity?.cancelDetach();return;}
      if(!result){this.onError('연결이 끊겼고 이 곡의 확인된 저장 파일이 없습니다. 연결 후 다시 재생하세요.');return;}
      result.session.desired_state=this.sleepBlocked()?'paused':result.session.desired_state;
      this.ingest(result.session);this.acceptClaim(result,performance.now());
    } catch {if(!this.disposed&&generation===this.generation)this.onError('저장 파일을 확인하지 못했습니다. 저장 공간과 보관 상태를 확인하세요.');}
    finally {this.detaching=false;}
  }

  private discardNext() {
    this.nextAbort?.abort();this.nextAbort=null;this.next=null;
  }

  private async prepareNext() {
    const state=this.state,lease=this.lease;
    if(!state||!lease||!this.owns()||!state.prepared_transitions||this.converted||this.failure||this.preparing||
      this.localCommand||this.sleepBlocked()||state.desired_state!=='playing'||this.audio.paused||this.audio.ended||
      this.appliedSeek!==state.seek_revision||this.next||this.nextAbort||this.transitioning)return;
    const duration=Number(state.current?.track.metadata.duration)||this.audio.duration;
    if(!Number.isFinite(duration)||duration<=0||duration-this.audio.currentTime>60)return;
    const key=`${lease.generation}:${state.version}:${state.transport_revision}:${state.playback_id}:${this.targetQuality}`;
    if(this.nextAttempt===key&&performance.now()<this.nextRetryAt)return;
    this.nextAttempt=key;this.nextRetryAt=performance.now()+10000;
    const abort=new AbortController();this.nextAbort=abort;
    const started=performance.now(),generation=this.generation;
    try {
      const value=await this.api<{next:PreparedNext|null}>(`/playback/sessions/${state.id}/output/prepare-next`,'POST',
        {generation:lease.generation,lease_token:lease.token,expected_version:state.version},{signal:abort.signal});
      if(abort.signal.aborted||!this.valid(generation)||this.localCommand||this.sleepBlocked()||!value.next||!this.state)return;
      const candidate=new PreparedTransition(value.next,lease.generation,started);
      if(candidate.valid(this.state)&&value.next.url.startsWith('/api/media/')&&!value.next.url.includes('://'))this.next=candidate;
    } catch(error) {
      if(this.lease===lease&&[401,403].includes((error as {status?:number}).status||0))this.stop();
      // Optional preparation must never interrupt the current decoder on network/file failure.
    } finally {if(this.nextAbort===abort)this.nextAbort=null;}
  }

  private async transition() {
    const prepared=this.next,state=this.state,lease=this.lease;
    if(!prepared||!state||!lease||!this.owns()||this.localCommand||this.sleepBlocked()||
      (!prepared.request&&!prepared.valid(state)))return false;
    if(this.transitioning)return true;
    this.transitioning=true;
    const body=prepared.body(lease.token,()=>++lease.sequence,this.streamOffset+this.audio.currentTime);
    const started=performance.now();
    this.lastReport=started;
    try {
      const result=await this.api<ReportResult>(`/playback/sessions/${state.id}/output/transition?${queueHint(state)}`,'POST',body);
      if(this.disposed||this.lease!==lease)return true;
      lease.deadline=started+result.lease_seconds*1000;
      if(!this.localCommand&&!this.sleepBlocked()&&prepared.adopted(result.session))this.preparedTicket=prepared.next;
      this.discardNext();this.ingest(result.session);
    } catch(error) {
      if(this.disposed||this.lease!==lease)return true;
      const status=(error as {status?:number}).status;
      if(status===401||status===403||status===404)this.stop();
      else if(status&&status<500&&status!==408&&status!==429){this.discardNext();await this.refresh().catch(()=>{});}
      // Keep the exact pending request after an ambiguous transport failure.
    } finally {this.transitioning=false;}
    return true;
  }

  private cancelRecovery() {
    if(this.recoveryTimer!==null)clearTimeout(this.recoveryTimer);
    this.recoveryTimer=null;
  }

  private resetRecovery() {
    this.cancelRecovery();
    this.recoveryAttempts=0;
    this.playingSince=null;
    this.retryReload=false;
    this.recoveryPosition=null;
  }

  private scheduleRecovery() {
    if(this.recoveryTimer!==null||this.failure!=='network'||this.state?.desired_state!=='playing'||
      !this.owns()||this.localCommand||this.sleepBlocked()||this.recoveryAttempts>=3)return;
    if(this.loadedKey&&this.appliedSeek===this.state.seek_revision)this.recoveryPosition=this.streamOffset+(Number.isFinite(this.audio.currentTime)?this.audio.currentTime:0);
    else if(this.recoveryPosition===null)this.recoveryPosition=this.state.desired_position;
    const generation=this.generation;
    const delay=[1000,2000,4000][this.recoveryAttempts++];
    this.recoveryTimer=setTimeout(()=>{
      this.recoveryTimer=null;
      if(!this.valid(generation)||this.failure!=='network'||this.localCommand||this.sleepBlocked()||this.state?.desired_state!=='playing')return;
      this.retryReload=true;
      this.targetRevision=-1;
      this.update(this.state);
    },delay);
  }

  beginCommand(id:string, action:Action) {
    if(this.detaching){++this.generation;continuityFor(this.api)?.cancelDetach();}
    if(!this.owns() || !['pause','stop','next','previous','select','replace','clear','release_output'].includes(action))return;
    this.localCommand=id;
    this.discardNext();this.preparedTicket=null;
    this.resetRecovery();
    ++this.generation; // An older ticket/metadata callback cannot undo this click.
    this.targetRevision=-1;
    this.pauseAudio();
  }

  finishCommand(id:string, reconcile=true) {
    if(this.localCommand!==id)return;
    this.localCommand=null;
    this.targetRevision=-1;
    if(reconcile && this.state)this.update(this.state);
  }

  private pauseAudio() {
    if (!this.audio.paused) this.expectedPause = true;
    this.audio.pause();
  }

  private metadata() {
    if (this.audio.readyState >= 1) return Promise.resolve();
    return new Promise<void>((resolve, reject) => {
      const done = (error?: Error) => {
        clearTimeout(timeout);
        this.audio.removeEventListener('loadedmetadata', loaded);
        this.audio.removeEventListener('error', failed);
        error ? reject(error) : resolve();
      };
      const loaded = () => done();
      const failed = () => done(new Error('media'));
      const timeout = setTimeout(() => done(new Error('network')), 10000);
      this.audio.addEventListener('loadedmetadata', loaded);
      this.audio.addEventListener('error', failed);
    });
  }

  private async apply(state: PlaybackState, generation: number) {
    const lease = this.lease;
    if (!lease) return;
    try {
      if (!state.current) {
        this.pauseAudio();
        this.audio.removeAttribute('src');
        this.audio.load();
        this.loadedKey = '';
        this.appliedRevision = state.transport_revision;
        void this.report();
        return;
      }
      const key = `${lease.generation}:${state.playback_id}`;
      this.failure = null;
      const context=browserContext();
      const contextKey=qualityContextKey(context,this.policyContext);
      let qualityChanged=this.qualityKey!==this.targetQuality;
      if (qualityChanged && !this.retryReload && this.loadedKey===key && !this.audio.error && this.appliedSeek===state.seek_revision) {
        // Keep decoding while Core checks whether this observation changes bytes.
        // A name, verification flag or telemetry update must not restart audio.
        let proposal:{playback_id:string;quality_version:number;stream:StreamDecision};
        try {
          proposal=await this.api(`/playback/sessions/${state.id}/output/quality`,'POST',
            {generation:lease.generation,lease_token:lease.token,context});
        } catch {
          if(this.valid(generation)) this.targetQuality=''; // Retry on the next poll, keep the current stream.
          return;
        }
        if(!this.valid(generation))return;
        if(proposal.playback_id!==state.playback_id){await this.refresh();return;}
        qualityChanged=streamProfileKey(proposal.stream)!==this.profileKey;
        if(!qualityChanged) {
          this.qualityKey=this.targetQuality=`${proposal.quality_version}:${contextKey}`;
          if(context.route_verified || !this.policyContext)this.policyContext=context;
        }
      }
      const reload=this.retryReload || this.loadedKey!==key || !!this.audio.error || qualityChanged || (this.converted && this.appliedSeek!==state.seek_revision);
      if (reload) {
        const position=this.retryReload&&this.recoveryPosition!==null ? this.recoveryPosition :
          this.loadedKey===key && this.appliedSeek===state.seek_revision ? this.streamOffset + (this.audio.currentTime || 0) : state.desired_position;
        this.preparing={generation,position};
        this.appliedRevision=state.transport_revision;
        this.pauseAudio();
        void this.report();
        const prepared=this.preparedTicket?.playback_id===state.playback_id&&this.preparedTicket.entry_id===state.current_entry_id?this.preparedTicket:null;
        this.preparedTicket=null;
        const returning=this.returnTicket?.playback_id===state.playback_id&&this.returnTicket.entry_id===state.current_entry_id?this.returnTicket:null;
        this.returnTicket=null;
        const ticket:PlaybackTicket = prepared ?? returning ?? await this.api(
          `/playback/sessions/${state.id}/output/ticket`, 'POST', { generation: lease.generation, lease_token: lease.token, context, start:position });
        if (!this.valid(generation)) return;
        if (ticket.entry_id !== state.current_entry_id || ticket.playback_id !== state.playback_id) {
          await this.refresh();
          return;
        }
        this.loadedKey = key;
        this.qualityKey=ticket.quality_version===undefined ? this.targetQuality : `${ticket.quality_version}:${contextKey}`;
        this.targetQuality=this.qualityKey;
        if(context.route_verified || !this.policyContext)this.policyContext=context;
        this.profileKey=streamProfileKey(ticket.stream);
        this.converted=!!ticket.stream?.profile;
        this.streamOffset=this.converted ? ticket.stream!.start : 0;
        this.appliedSeek = -1;
        this.audio.src = ticket.url;
        this.audio.load();
        await this.metadata();
        if (!this.valid(generation)) return;
        if(!this.converted) this.audio.currentTime=position;
        this.appliedSeek=state.seek_revision;
        this.retryReload=false;
      }
      await this.metadata();
      if (!this.valid(generation)) return;
      if (this.appliedSeek !== state.seek_revision) {
        const duration = this.audio.duration;
        this.audio.currentTime = Number.isFinite(duration) ? Math.min(duration, state.desired_position) : state.desired_position;
        this.appliedSeek = state.seek_revision;
      }
      this.appliedRevision = state.transport_revision;
      this.preparing=null;
      if (state.desired_state === 'playing' && !this.sleepBlocked()) await this.audio.play();
      else this.pauseAudio();
      if (this.valid(generation)) void this.report();
    } catch (error) {
      if (!this.valid(generation)) return;
      this.preparing=null;
      this.appliedRevision = state.transport_revision;
      const status=(error as { status?: number }).status;
      if(!status||status>=500||status===408||status===429)this.networkLost=true;
      this.failure = error instanceof DOMException && error.name === 'NotAllowedError' ? 'autoplay' :
        status&&status!==408&&status!==429&&status<500 ? 'file_unavailable' : this.failure || 'network';
      this.retryReload=false;
      this.playingSince=null;
      this.scheduleRecovery();
      void this.report();
    }
  }

  /** Called directly from a user's click when the browser blocks remote autoplay. */
  async allowAudio() {
    if(this.localCommand)return;
    if (!this.owns() || this.state?.desired_state !== 'playing') throw new Error('먼저 이 브라우저를 출력으로 연결하고 재생을 요청하세요.');
    try {
      await this.audio.play();
      this.failure = null;
      await this.report();
    } catch {
      throw new Error('브라우저에서 재생을 시작하지 못했습니다. 파일 연결과 오디오 형식을 확인하세요.');
    }
  }

  private async report() {
    if(this.transitioning)return;
    if(this.audio.ended&&this.next&&!this.localCommand&&!this.sleepBlocked()&&await this.transition())return;
    if (this.reporting) { this.reportAgain = true; return; }
    const state = this.state, lease = this.lease;
    if (!state || !lease || !this.owns() || this.appliedRevision !== state.transport_revision) return;
    this.reporting = true;
    this.lastReport = performance.now();
    this.reportAgain = false;
    const started = performance.now();
    const preparing=this.preparing?.generation===this.generation ? this.preparing : null;
    const observed = this.failure ? this.failure === 'autoplay' ? 'blocked' : this.recoveryTimer!==null ? 'loading' : 'error' :
      state.desired_state === 'stopped' || !state.current ? 'stopped' :
      preparing ? 'loading' :
      this.audio.ended && state.desired_state === 'playing' && !this.sleepBlocked() ? 'ended' :
      this.retryReload ? 'loading' : this.audio.paused ? 'paused' : this.audio.readyState < 3 ? 'loading' : 'playing';
    try {
      const response = await this.api<ReportResult>(`/playback/sessions/${state.id}/output/report?known_version=${state.version}&${queueHint(state)}`, 'POST', {
        generation: lease.generation, lease_token: lease.token, sequence: ++lease.sequence,
        transport_revision: this.appliedRevision, entry_id: state.current_entry_id,
        state: observed, position: Math.min(Number(state.current?.track.metadata.duration) || Infinity,
          preparing?.position ?? this.streamOffset + (Number.isFinite(this.audio.currentTime) ? this.audio.currentTime : 0)), error: this.failure,
        context:browserContext(),
      });
      if (this.disposed || this.lease !== lease) return;
      lease.deadline = started + response.lease_seconds * 1000;
      this.ingest(response.session);
    } catch (error) {
      if (this.disposed || this.lease !== lease) return;
      if ((error as { status?: number }).status === 401 || (error as { status?: number }).status === 403) this.stop();
      else if ((error as { status?: number }).status === 409) {
        try { await this.refresh(); } catch { /* The lease watchdog stops audio if Core stays unreachable. */ }
      }
      else this.networkLost=true;
    } finally {
      this.reporting = false;
      if (this.reportAgain && !this.disposed) { this.reportAgain = false; void this.report(); }
    }
  }

  stop() {
    this.discardNext();this.preparedTicket=null;this.returnTicket=null;this.nextAttempt='';this.nextRetryAt=0;
    this.resetRecovery();
    this.preparing=null;
    this.localCommand=null;
    this.lease = null;
    this.networkLost=false;
    ++this.generation;
    this.targetRevision = this.appliedRevision = this.appliedSeek = -1;
    this.loadedKey = '';
    this.streamOffset=0;this.converted=false;this.qualityKey=this.targetQuality='';
    this.policyContext=undefined;this.profileKey='original';
    this.failure = null;
    this.pauseAudio();
    this.audio.removeAttribute('src');
    this.audio.load();
  }

  dispose() {
    this.disposed = true;
    clearInterval(this.timer);
    clearInterval(this.watchdog);
    for (const [name, handler] of this.listeners) this.audio.removeEventListener(name, handler);
    this.stop();
  }
}
