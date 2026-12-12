import {connectionRequest} from '../connectionBridge';
import {PlayerStore,planRefreshSource,sameArtistOfflineSource,samePlanOrder,type ArtistOfflineSource} from '../api/playerStore';
import type {Track} from '../types';
import {LocalQueue} from './localQueue';
import type {Api,PlaybackState,ClaimResult,CommandResult,Action,ActionValues} from './types';
import {browserContext} from './streamQuality';
import type {PlaybackTicket} from './BrowserEndpoint';
import {readResume,resumeQueue,type ResumeCursor,type ResumeQueue} from './coreResume';
import {offlineAutoMode,offlineRefreshSchedule,OfflineRefreshSourceError,refreshNextOfflinePlan,type AutoRefreshJob} from './offlineAutoRefresh';
import type {PendingSave} from '../api/playerStore';
import {pendingSaveError,pendingSaveSignature,withPendingSave} from './offlinePendingSave';
import {retentionQuery,type MediaBinding} from '../api/offlineTrackRetention';
import {reclaimRetiredMedia} from './offlineRetention';
import {defaultRollingLimit,fitCoreRollingCache,rollingCacheAvailable,rollingLimitKey,rollingPlanId,rollingSelection,validRollingLimit} from '../api/rollingCache';

type Resource={id:string;sha256:string;bytes:number;content_url:string};
type Manifest={items:(Track&Resource)[];order:string[];unavailable:string[];pending_remote:string[];source?:{kind:string;favorites?:boolean}};
const adapters=new WeakMap<Api,CoreContinuity>();
export const continuityFor=(api:Api)=>adapters.get(api);

/** Core remains authoritative online; a detached device queue uses only completed saved originals. */
export class CoreContinuity {
  readonly api:Api;
  private readonly store:Promise<PlayerStore>;
  private resources=new Map<string,Resource>();
  private onlinePlayback:PlaybackState|null=null;
  private queue:LocalQueue|null=null;
  private baseline:PlaybackState|null=null;
  private leaseToken='';
  private reconnecting=false;
  private blockedReconnect=false;
  private closing=false;
  private epoch=0;
  private queueResources=new Map<string,Resource>();
  private receipts=new Map<string,{body:string;result:unknown}>();
  private user='';
  private listen:{playback:string;event:Record<string,unknown>;seconds:number;wall:number;position:number;playing:boolean}|null=null;
  private historyWrites=Promise.resolve();
  private historyError:string|null=null;
  private storageWrites:Promise<unknown>=Promise.resolve();
  private offlineWrites=0;
  private automaticWrite=false;
  private resumeWrites=Promise.resolve();
  private resumeError:string|null=null;
  private resumeNeedsFull=false;
  private lastResumeReport=-Infinity;
  private lastResumePosition=NaN;
  private lastResumeObserved='';
  constructor(private remote:Api,private connection:string,credential:string) {
    this.store=crypto.subtle.digest('SHA-256',new TextEncoder().encode(connection+'\n'+credential)).then(hash=>
      new PlayerStore('core:'+Array.from(new Uint8Array(hash),v=>v.toString(16).padStart(2,'0')).join('')));
    this.api=(async<T>(path:string,method='GET',body?:unknown,options?:{signal?:AbortSignal}):Promise<T>=>{
      if(options?.signal?.aborted)throw new DOMException('Aborted','AbortError');
      const url=new URL(path,'https://player.invalid');
      if(url.pathname==='/player/offline') {
        if(method==='GET')return await this.offline(method,body as Record<string,unknown>) as T;
        const command=body as Record<string,unknown>;
        if(command?.action==='track-retention'){
          const {asset,plan}=retentionQuery(command), store=await this.store;
          return await store.trackRetention(asset,plan,await this.retentionQueues(store),false,async(key,file)=>{
            const {url}=await connectionRequest<{url:string|null}>('core-media-ticket',
              {sha256:key,bytes:file.bytes,repairable:true,connection_id:this.connection},options?.signal);
            return !!url;
          }) as T;
        }
        if(command?.action==='auto-setting'){
          await (await this.store).setPlanAutoRefresh(String(command.id),offlineAutoMode(command.mode));
          window.dispatchEvent(new Event('music-core-offline-auto-configured'));
          return await this.offline('GET') as T;
        }
        const pending=this.storageWrites;
        // An automatic refresh keeps the published files. Play can read that
        // snapshot while later cleanup still waits for both operations.
        const playDuringRefresh=this.automaticWrite&&this.offlineWrites===1&&['play','resume'].includes(String(command?.action));
        this.offlineWrites++;
        const run=async()=>{
          const automatic=command?.action==='auto-refresh';
          if(automatic)this.automaticWrite=true;
          const apply=()=>this.offline(method,command,options?.signal);
          try{
            const store=await this.store;
            if(['play','resume','forget-resume'].includes(String(command?.action)))return await store.offlineLock('playback',apply);
            return await store.offlineLock('write',()=>['remove','trim'].includes(String(command?.action))
              ?store.offlineLock('playback',apply):apply());
          }
          finally{if(automatic)this.automaticWrite=false;this.offlineWrites--;}
        };
        const operation=playDuringRefresh?run():pending.then(run);
        this.storageWrites=playDuringRefresh?Promise.allSettled([pending,operation]):operation.catch(()=>{});
        return await operation as T;
      }
      if(this.queue&&url.pathname.startsWith('/playback/'))return await this.local(url.pathname,body as Record<string,unknown>) as T;
      const value=await remote<T>(path,method,body,options);
      if(url.pathname==='/status')await this.rememberUser(value);
      if(url.pathname.endsWith('/output/ticket')) {
        const ticket=value as {offline_current?:Resource&{asset_id:string};cache_current?:Resource&{asset_id:string};cache_next?:(Resource&{asset_id:string})[]};
        for(const item of [ticket.offline_current??ticket.cache_current,...ticket.cache_next??[]])if(item&&item.sha256)this.remember({...item,id:item.asset_id});
      }
      return value;
    }) as Api;
    adapters.set(this.api,this);
  }
  get active(){return !!this.queue;}
  private async rememberUser(value:unknown) {
    const user=(value as {user_id?:unknown})?.user_id;
    if(typeof user!=='string'||!user)return;
    this.user=user;
    await (await this.store).set('core-user',user);
  }
  open(){this.closing=false;++this.epoch;}
  observePlayback(state:PlaybackState){this.onlinePlayback=state.device_offline?null:state;}
  cancelDetach(){this.queue=null;this.baseline=null;this.queueResources.clear();this.receipts.clear();this.listen=null;}
  async readCoreSession(sessionId: string | null): Promise<PlaybackState> {
    const id = this.baseline?.id ?? sessionId;
    const value = id
      ? await this.remote<PlaybackState>(`/playback/sessions/${encodeURIComponent(id)}`)
      : await this.remote<PlaybackState>('/playback/current', 'PUT');
    if (!value?.id || value.device_offline || (id && value.id !== id)) throw Error('Core 재생 세션을 확인할 수 없습니다.');
    return value;
  }
  remember(resource:Resource) {
    this.resources.delete(resource.id);this.resources.set(resource.id,resource);
    while(this.resources.size>512)this.resources.delete(this.resources.keys().next().value!);
  }
  private async saved(id:string,expected?:Resource,repairable=false) {
    const store=await this.store,selected=expected??this.queueResources.get(id)??this.resources.get(id);
    if(!selected)return null;
    const resource=await store.get<Resource>('revision:'+id+':'+selected.sha256)??await store.get<Resource>('revision:'+selected.sha256);
    if(!resource||resource.id!==id||resource.sha256!==selected.sha256||resource.bytes!==selected.bytes)return null;
    const {url}=await connectionRequest<{url:string|null}>('core-media-ticket',{sha256:resource.sha256,bytes:resource.bytes,...(repairable?{repairable:true,connection_id:this.connection}:{})});
    return url?{url,resource}:null;
  }
  async detach(state:PlaybackState,position:number,playing:boolean):Promise<ClaimResult|null> {
    return (await this.store).offlineLock('playback',()=>this.detachSaved(state,position,playing));
  }
  private async detachSaved(state:PlaybackState,position:number,playing:boolean):Promise<ClaimResult|null> {
    if(this.queue||this.closing||!state.current||!state.queue||!Number.isFinite(position))return null;
    const epoch=this.epoch,resource=this.resources.get(state.current.asset_id);
    if(!resource||!await this.saved(state.current.asset_id,resource))return null;
    if(this.closing||epoch!==this.epoch)return null;
    const store=await this.store;
    const ids=[...new Set(state.queue.map(e=>e.asset_id))];
    const saved=await store.getMany<Resource>(ids.map(id=>'asset:'+id));
    if(this.closing||epoch!==this.epoch)return null;
    this.baseline=state;this.blockedReconnect=false;
    this.queueResources=new Map(saved.flatMap((r,index)=>r?[[ids[index],r] as const]:[]));
    for(const [id,r] of this.resources)this.queueResources.set(id,r);
    this.receipts.clear();
    this.queue=new LocalQueue('offline:'+crypto.randomUUID());
    // Keep occurrence IDs, duplicates, full order and repeat/shuffle selection intact.
    this.queue.restore({...state,id:this.queue.connection,prepared_transitions:false},state.queue.map(e=>e.id));
    this.queue.state={...this.queue.state,name:'저장 음악 · '+state.name,desired_position:position,position,
      device_offline:true,auto_dj:null,
      desired_state:playing?'playing':'paused',observed_state:'loading',output:{...state.output,connected:true},
      transport_revision:state.transport_revision+1,seek_revision:state.seek_revision+1};
    this.leaseToken=crypto.randomUUID();
    await this.checkpoint(true);
    if(this.closing||epoch!==this.epoch)return null;
    return this.claim();
  }
  private claim():ClaimResult {
    const state=this.queue!.state;
    return {session:state,receipt:{command_id:'device-local',action:'claim',applied_version:state.version},duplicate:false,
      lease_token:this.leaseToken,lease_seconds:30};
  }
  private async local(path:string,body:Record<string,unknown>) {
    const queue=this.queue!;
    if(path==='/playback/sessions')return [{id:queue.state.id,name:queue.state.name,version:queue.state.version}];
    if(path.endsWith('/commands')) {
      const previous=this.receipts.get(String(body.command_id));
      if(previous) {
        if(previous.body!==JSON.stringify(body))throw Object.assign(Error('같은 명령 ID의 내용이 다릅니다.'),{status:409});
        return {...previous.result as object,duplicate:true};
      }
      if(body.expected_version!==queue.state.version)throw Object.assign(Error('저장곡 큐가 변경됐습니다.'),{status:409});
      if(!['play','pause','stop','next','previous','select','seek','repeat','shuffle','release_output'].includes(String(body.action)))throw Error('저장곡 이어 듣기 중에는 재생·순서 선택을 사용하세요.');
      const state=queue.command(body.action as Action,body as ActionValues);
      const result={session:state,receipt:{command_id:body.command_id,action:body.action,applied_version:state.version},duplicate:false};
      this.receipts.set(String(body.command_id),{body:JSON.stringify(body),result});
      while(this.receipts.size>64)this.receipts.delete(this.receipts.keys().next().value!);
      await this.checkpoint(true);
      return result;
    }
    if(path.endsWith('/output/claim'))return this.claim();
    if(path.endsWith('/output/report')){
      const old=queue.state;
      if(body.playback_id&&body.playback_id!==old.playback_id||body.entry_id&&body.entry_id!==old.current_entry_id||
        body.transport_revision&&body.transport_revision!==old.transport_revision)return {session:old,accepted:false,lease_seconds:30};
      this.record(queue.state,Number(body.position)||0,body.state==='playing');
      const state=queue.report(body),full=state.playback_id!==old.playback_id||state.current_entry_id!==old.current_entry_id;
      const idleChange=body.state!=='playing'&&(state.position!==this.lastResumePosition||state.observed_state!==this.lastResumeObserved);
      if(full||this.resumeNeedsFull||idleChange||body.state==='playing'&&performance.now()-this.lastResumeReport>=5000)await this.checkpoint(full);
      return {session:state,accepted:true,lease_seconds:30};
    }
    if(path.endsWith('/output/ticket')) {
      const current=queue.state.current;
      const value=current&&await this.saved(current.asset_id);
      if(!value)throw Object.assign(Error('다음 곡이 저장되지 않았습니다. 연결 후 재생하거나 저장된 곡을 선택하세요.'),{status:404});
      return {url:value.url,entry_id:current!.id,playback_id:queue.state.playback_id};
    }
    if(path.endsWith('/output/quality'))return {playback_id:queue.state.playback_id,quality_version:queue.state.output.quality?.version??0,
      stream:{profile:null,start:0}};
    if(path===`/playback/sessions/${queue.state.id}`||path==='/playback/current')return queue.state;
    throw Error('저장곡 이어 듣기 중에는 서버 설정을 변경할 수 없습니다.');
  }
  async reconnect(position:()=>number|null,blocked:()=>boolean):Promise<{claim:ClaimResult;started:number;ticket:PlaybackTicket}|null> {
    const queue=this.queue,base=this.baseline;
    if(!queue||!base||this.reconnecting||this.blockedReconnect||this.closing)return null;
    this.reconnecting=true;let claimed:ClaimResult|null=null;
    let owned:PlaybackState|null=null,requestingTicket=false;
    const transport=queue.state.transport_revision,entry=queue.state.current_entry_id;
    const sameQueue=()=>!this.closing&&this.queue===queue;
    const stable=()=>sameQueue()&&queue.state.transport_revision===transport&&queue.state.current_entry_id===entry;
    try {
      const remote=await this.remote<PlaybackState>(`/playback/sessions/${base.id}`);
      await this.syncHistory();
      // Any remote transport/queue edit or another output makes automatic return unsafe.
      const restarted=remote.version===base.version+1&&remote.transport_revision===base.transport_revision+1&&
        remote.seek_revision===base.seek_revision+1&&remote.output.generation===base.output.generation+1&&
        remote.output.id===base.output.id&&remote.desired_state==='paused'&&remote.observed_state==='offline';
      if(remote.playback_id!==base.playback_id||remote.current_entry_id!==base.current_entry_id||remote.queue_version!==base.queue_version||
        remote.output.connected||!restarted&&(remote.version!==base.version||remote.transport_revision!==base.transport_revision||remote.output.generation!==base.output.generation)) {
        if(sameQueue())this.blockedReconnect=true;
        return null;
      }
      if(!stable()||queue.state.queue_version!==base.queue_version)return null;
      const started=performance.now();
      claimed=await this.remote<ClaimResult>(`/playback/sessions/${base.id}/output/claim`,'POST',{
        command_id:crypto.randomUUID(),expected_version:remote.version,client_id:base.output.id,label:base.output.label,takeover:false});
      let current=claimed.session;owned=current;
      const command=async(action:Action,values:ActionValues={})=>{
        if(!stable())throw Error('기기의 재생 명령이 변경됐습니다.');
        const result=await this.remote<CommandResult>(`/playback/sessions/${base.id}/commands`,'POST',
          {command_id:crypto.randomUUID(),expected_version:current.version,action,...values});current=result.session;owned=current;
      };
      if(current.current_entry_id!==entry)await command('select',{entry_id:entry!,play_when_ready:false});
      else if(current.desired_state==='playing')await command('pause');
      if(queue.state.repeat_mode!==base.repeat_mode)await command('repeat',{repeat_mode:queue.state.repeat_mode});
      const cursor=position()??queue.state.position;
      await command('seek',{position:cursor});
      if(!stable())throw Error('기기의 재생 명령이 변경됐습니다.');
      // Use the same cursor for the Core state and its ticket, including converted streams.
      requestingTicket=true;
      const ticket=await this.remote<PlaybackTicket>(`/playback/sessions/${base.id}/output/ticket`,'POST',{
        lease_token:claimed.lease_token,generation:current.output.generation,context:browserContext(),start:cursor});
      if(ticket.playback_id!==current.playback_id||ticket.entry_id!==current.current_entry_id)throw Error('서버 재생 상태가 변경됐습니다.');
      const leaseDeadline=started+claimed.lease_seconds*1000;
      if(!stable()||performance.now()>=leaseDeadline)throw Error('출력 연결이 만료됐습니다.');
      await this.historyWrites;
      if(this.historyError)throw Error(this.historyError);
      if(!stable()||performance.now()>=leaseDeadline)throw Error('출력 연결이 만료됐습니다.');
      if(queue.state.desired_state==='playing'&&!blocked()){
        await command('play');
        if(blocked())await command('pause');
      }
      if(!stable()||performance.now()>=leaseDeadline)throw Error('출력 연결이 만료됐습니다.');
      this.queue=null;this.baseline=null;this.queueResources.clear();this.listen=null;
      return {claim:{...claimed,session:current},started,ticket};
    } catch(error) {
      const status=(error as {status?:number})?.status;
      // A ticket can be missing while the authenticated session is still valid.
      if(sameQueue()&&(status===401||status===403||(status===404&&!requestingTicket))) {
        this.cancelDetach();throw error;
      }
      if(claimed) {
        // A failed return never leaves a silent claimed output indefinitely.
        await this.remote(`/playback/sessions/${base.id}/commands`,'POST',{
          command_id:crypto.randomUUID(),expected_version:owned!.version,action:'release_output'}).catch(()=>{});
        if(sameQueue())this.blockedReconnect=true;
      }
      return null;
    } finally {this.reconnecting=false;}
  }
  close(){void this.checkpoint(true);this.closing=true;++this.epoch;this.cancelDetach();this.resources.clear();this.onlinePlayback=null;}
  private checkpoint(full:boolean) {
    const queue=this.queue;
    if(!queue)return this.resumeWrites;
    full=full||this.resumeNeedsFull;
    const state=queue.state;
    const cursor:ResumeCursor={id:state.id,entry_id:state.current_entry_id||'',playback_id:state.playback_id,
      position:Number.isFinite(state.position)?Math.max(0,state.position):0};
    const snapshot=full?resumeQueue(state,queue.originalOrder,[...this.queueResources.values()]):undefined;
    this.lastResumeReport=performance.now();
    this.lastResumePosition=cursor.position;this.lastResumeObserved=state.observed_state;
    this.resumeWrites=this.resumeWrites.then(async()=>{
      const store=await this.store;
      if(full)await store.setMany([['core-resume',snapshot],['core-resume-position',cursor]]);
      else await store.set('core-resume-position',cursor);
      if(full){this.resumeNeedsFull=false;this.resumeError=null;}
    }).catch(error=>{
      if(full)this.resumeNeedsFull=true;
      this.resumeError=error instanceof Error?error.message:'마지막 큐를 저장하지 못했습니다.';
      window.dispatchEvent(new Event('music-core-offline-changed'));
    });
    return this.resumeWrites;
  }
  private async lastQueue() {
    await this.resumeWrites;
    const store=await this.store;
    const [queue,cursor]=await store.getMany<unknown>(['core-resume','core-resume-position']);
    return readResume(queue,cursor);
  }
  private async retentionQueues(store:PlayerStore){
    await this.resumeWrites;
    const saved=await store.get<ResumeQueue>('core-resume');
    const current:MediaBinding[]=[],resume:MediaBinding[]=[];
    for(const entry of this.queue?.state.queue??[]){
      const resource=this.queueResources.get(entry.asset_id);
      if(resource)current.push([entry.asset_id,resource.sha256]);
    }
    for(const entry of this.onlinePlayback?.queue??[]){
      const resource=this.resources.get(entry.asset_id);
      if(resource)current.push([entry.asset_id,resource.sha256]);
    }
    if(Array.isArray(saved?.resources)&&Array.isArray(saved.queue)){
      const assets=new Set(saved.queue.map(entry=>entry.asset_id));
      for(const resource of saved.resources)if(assets.has(resource.id))resume.push([resource.id,resource.sha256]);
    }
    return {current,saved:resume};
  }
  private async pinnedMedia(store:PlayerStore){
    const {current,saved}=await this.retentionQueues(store);
    return [...new Set([...current,...saved].map(([,key])=>key))];
  }
  private reclaim(store:PlayerStore){
    return reclaimRetiredMedia(store,()=>this.pinnedMedia(store),async ids=>
      (await connectionRequest<{removed:string[]}>('core-media-prune',{ids,connection_id:this.connection})).removed);
  }
  private async rollingLimit(store:PlayerStore){
    return await store.get<number>(rollingLimitKey)??defaultRollingLimit;
  }
  private async resumeSummary() {
    try {
      const saved=await this.lastQueue();
      if(!saved)return null;
      const {snapshot,current,position}=saved,store=await this.store;
      const resource=snapshot.resources.find(r=>r.id===current.asset_id);
      // List views inspect only durable references, never hash or decode music.
      const revision=resource&&await store.get<Resource>('revision:'+resource.id+':'+resource.sha256);
      const info=resource&&await store.nativeMediaInfo(resource.sha256);
      const available=!!revision&&revision.id===resource!.id&&revision.sha256===resource!.sha256&&revision.bytes===resource!.bytes&&
        info?.native===true&&info.bytes===resource!.bytes;
      return {name:snapshot.name,track:current.track,position,index:snapshot.queue.findIndex(e=>e.id===current.id),
        count:snapshot.queue.length,available,...(!available?{error:'마지막 곡의 저장 파일 정보가 없습니다. 다시 보관하세요.'}:{})};
    } catch(error) {
      this.resumeError=error instanceof Error?error.message:'마지막 큐 정보를 읽지 못했습니다.';
      return null;
    }
  }
  private record(state:PlaybackState,position:number,playing:boolean) {
    if(!state.current)return;
    const now=performance.now();
    if(!this.listen||this.listen.playback!==state.playback_id)this.listen={playback:state.playback_id,
      event:{...(this.user?{user_id:this.user}:{}),asset_id:state.current.asset_id,event_id:crypto.randomUUID(),session_id:crypto.randomUUID(),
        source:'desktop-offline-v2',played_at:new Date().toISOString()},seconds:0,wall:now,position,playing};
    const value=this.listen,wall=Math.max(0,(now-value.wall)/1000),delta=position-value.position;
    if(value.playing&&delta>0&&delta<=wall+1)value.seconds=Math.min(86400,value.seconds+Math.min(delta,wall));
    value.wall=now;value.position=position;value.playing=playing;
    if(value.seconds<=0)return;
    const body:Record<string,unknown>={...value.event,listened_seconds:value.seconds};
    this.historyWrites=this.historyWrites.then(async()=>{const store=await this.store;await store.enqueue({
      id:String(body.event_id),endpoint:'/offline/history',params:body,created:Date.now()});this.historyError=null;}).catch(error=>{
      this.historyError=error instanceof Error?error.message:'재생 기록 저장에 실패했습니다.';
      window.dispatchEvent(new Event('music-core-offline-changed'));
    });
  }
  private async syncHistory(){
    await this.historyWrites;
    await (await this.store).flush(async(endpoint,body)=>{
      const event=body as Record<string,unknown>;
      // Older saved libraries predate the cached principal. Preserve their
      // offline events, then resolve the authenticated user before sending.
      // Known principals are never reassigned; Core still enforces ownership.
      if(endpoint==='/offline/history'&&!event.user_id){
        await this.rememberUser(await this.remote('/status'));
        if(!this.user)throw Error('재생 기록을 동기화하려면 서버 계정을 확인하세요.');
        body={...event,user_id:this.user};
      }
      return this.remote(endpoint,'POST',body);
    });
  }
  private async offline(method:string,body:Record<string,unknown>={},signal?:AbortSignal,job?:AutoRefreshJob,pending?:PendingSave):Promise<unknown> {
    const store=await this.store;
    signal?.throwIfAborted();
    if(method==='POST'&&!job&&!pending&&['save','refresh','retry-save'].includes(String(body.action))){
      return withPendingSave(store,body,(request,next)=>this.offline('POST',request,signal,undefined,next));
    }
    if(method==='POST'&&body.action==='discard-save'){
      await store.cancelPendingSave(String(body.id));
      if(!this.closing)await this.reclaim(store);
      window.dispatchEvent(new Event('music-core-offline-changed'));
      return this.offline('GET');
    }
    if(method==='POST'&&body.action==='auto-refresh'){
      if(!this.closing)await this.reclaim(store);
      await refreshNextOfflinePlan(store,this.connection,signal,async next=>{await this.offline('POST',{action:'refresh',id:next.plan.id},signal,next);});
      return null;
    }
    if(!this.user)this.user=await store.get<string>('core-user')||'';
    if(method==='POST') {
      const rolling=body.action==='rolling-save';
      if((rolling||body.action==='rolling-limit')&&!rollingCacheAvailable())
        throw Error('이 기기에서는 순환 보관을 사용할 수 없습니다.');
      if(body.action==='save'||rolling||body.action==='refresh') {
        const epoch=this.epoch;
        const refreshing=body.action==='refresh';
        const requested=body.source;
        const rollingInput=rolling?rollingSelection(requested):null;
        if(rolling&&!rollingInput)throw Error('순환 보관할 곡이나 재생목록을 선택하세요.');
        if(refreshing&&body.id===rollingPlanId)throw Error('순환 보관 목록은 직접 곡을 추가해 갱신하세요.');
        const selection=!refreshing&&requested&&typeof requested==='object'?requested:undefined;
        const requestedFavorites=selection&&'favorites' in selection;
        if(requestedFavorites&&(selection.favorites!==true||Object.keys(selection).length!==1))
          throw Error('좋아요 보관 범위를 확인하세요.');
        const artistSource=selection&&'artist_id' in selection?selection as ArtistOfflineSource:undefined;
        const genre=selection&&'genre' in selection&&typeof selection.genre==='string'?selection.genre:undefined;
        let previous=rolling?await store.plan(rollingPlanId):job?.plan;
        if(!previous&&refreshing)previous=await store.plan(String(body.id));
        if(!previous&&(artistSource||genre||requestedFavorites)){
          previous=(await store.plans()).find(plan=>requestedFavorites?plan.favorites:
            artistSource?sameArtistOfflineSource(plan.artistSource,artistSource):plan.genre===genre);
        }
        const favorites=refreshing?previous?.favorites:requestedFavorites;
        const source=refreshing?planRefreshSource(previous):rollingInput??requested;
        if(refreshing&&!source)throw new OfflineRefreshSourceError('갱신할 서버 재생목록 또는 아티스트·장르 보관 목록을 찾을 수 없습니다.');
        if(pending)await store.bindPendingSaveTarget(pending.id,previous);
        if(!job&&!this.closing)await this.reclaim(store);
        const playlistId=(source as {playlist_id?:unknown}|undefined)?.playlist_id;
        const name=rolling?'순환 보관':previous?.name??String(body.name);
        let manifest=await this.remote<Manifest>('/offline/manifest','POST',source,{signal});
        for(const id of manifest.pending_remote??[]) {
          if(this.closing||epoch!==this.epoch)throw new DOMException('Aborted','AbortError');
          await job?.check(true);
          await this.remote('/offline/assets/'+encodeURIComponent(id)+'/prepare','POST',{},{signal});
        }
        if(manifest.pending_remote?.length)manifest=await this.remote<Manifest>('/offline/manifest','POST',source,{signal});
        if(manifest.pending_remote?.length)throw new OfflineRefreshSourceError('원격 음악 원본이 바뀌었습니다. 목록을 다시 확인하세요.');
        if(manifest.unavailable?.length)throw new OfflineRefreshSourceError('연결되지 않은 곡이 있습니다. 목록을 확인하세요.');
        if(favorites&&(manifest.source?.kind!=='FAVORITES'||manifest.source.favorites!==true))
          throw new OfflineRefreshSourceError('서버에서 좋아요 곡 전체를 확인할 수 없습니다.');
        if(!favorites&&(rolling||refreshing||artistSource||genre)&&!manifest.order.length)
          throw new OfflineRefreshSourceError('보관할 곡 목록이 비어 있어 기존 보관 목록을 유지했습니다.');
        if(rollingInput&&'asset_ids' in rollingInput&&!samePlanOrder(manifest.order,rollingInput.asset_ids))
          throw new OfflineRefreshSourceError('선택한 곡을 모두 확인하지 못했습니다. 기존 순환 보관 목록을 유지했습니다.');
        const max=await store.get<number>('offline-limit')||2*1024**3;
        const map=new Map(manifest.items.map(t=>[t.id,t]));
        const hashes=manifest.order.map(id=>{const track=map.get(id);if(!track)throw Error('보관 목록이 변경됐습니다.');return track.sha256;});
        const sizes=new Map(manifest.items.map(t=>[t.sha256,t.bytes]));
        const bytes=[...new Set(hashes)].reduce((sum,h)=>sum+sizes.get(h)!,0);
        if(bytes>max)throw Error('오프라인 저장 한도를 넘었습니다.');
        const rollingBudget=rolling?await this.rollingLimit(store):null;
        if(rollingBudget!==null&&bytes>rollingBudget)
          throw Error('선택한 음악이 순환 보관 한도를 넘습니다. 곡을 줄이거나 한도를 늘리세요.');
        if(job?.plan.coreAssetIds&&samePlanOrder(job.plan.coreAssetIds,manifest.order)&&samePlanOrder(job.plan.trackIds,hashes)&&
          await store.hasPlanMedia(hashes))return null;
        const verifiedPrefix=pending?await store.preparePendingSave(pending.id,name,manifest.items.length,[...sizes.keys()],
          await pendingSaveSignature([manifest.order,hashes,manifest.items.map(track=>[track.id,track.sha256,track.bytes])]),
          manifest.items.map(track=>[track.id,track.sha256])):0;
        await store.stagePlanMedia(manifest.items.map(track=>track.sha256));
        const assets=new Map<string,Resource>();
        let done=0,lastProgressEvent=-Infinity;
        const progress=async(error:string|null=null)=>{
          if(pending&&!error)await store.updatePendingSave(pending.id,null,done);
          await store.set('download-state',{name,total:manifest.items.length,done,error});
          if(error||performance.now()-lastProgressEvent>=250){
            lastProgressEvent=performance.now();
            window.dispatchEvent(new Event('music-core-offline-changed'));
          }
        };
        await progress();
        try {
          for(const track of manifest.items) {
            if(this.closing||epoch!==this.epoch)throw new DOMException('Aborted','AbortError');
            await job?.check();
            const resource={id:track.id,sha256:track.sha256,bytes:track.bytes,content_url:track.content_url};
            const saved=done<verifiedPrefix?await this.saved(track.id,resource,true):null;
            const result=saved?.resource??await connectionRequest<{bytes:number;sha256:string}>('core-media-download',{spec:resource,max_bytes:max,
              connection_id:this.connection},signal);
            if(this.closing||epoch!==this.epoch)throw new DOMException('Aborted','AbortError');
            if(result.bytes!==resource.bytes||result.sha256!==resource.sha256)throw Error('저장 파일 확인에 실패했습니다.');
            await store.saveNativeMedia(track,result.bytes,resource.sha256,{assetId:track.id});
            await store.setMany([
              ['revision:'+resource.sha256,resource],['revision:'+track.id+':'+resource.sha256,resource],
              ['core-track:'+track.id+':'+resource.sha256,track],
            ]);
            assets.set(track.id,resource);
            done++;
            await progress();
          }
          if(this.closing||epoch!==this.epoch)throw new DOMException('Aborted','AbortError');
          await job?.check(true);
          const retained=rollingBudget===null?{trackIds:hashes,coreAssetIds:manifest.order,bytes}:
            fitCoreRollingCache(hashes,manifest.order,previous,await store.mediaInfo(),rollingBudget);
          signal?.throwIfAborted();
          if(this.closing||epoch!==this.epoch)throw new DOMException('Aborted','AbortError');
          const plan={id:rolling?rollingPlanId:previous?.id??crypto.randomUUID(),name,...retained,updated:Date.now(),
            ...(!rolling&&typeof playlistId==='string'&&playlistId?{playlistId}:{}),
            ...(previous?.artistSource||artistSource?{artistSource:previous?.artistSource??artistSource}:{}),
            ...(previous?.genre||genre?{genre:previous?.genre??genre}:{}),...(favorites?{favorites:true as const}:{})};
          const pointers=[...new Set(manifest.order)].map<[string,Resource]>(id=>['asset:'+id,assets.get(id)!]);
          if(previous)await store.replacePlan(plan,previous,{automatic:!!job,
            manualRefresh:!job&&(refreshing||requestedFavorites)
              ?offlineRefreshSchedule(requestedFavorites?'unmetered':undefined):undefined,pointers,pendingId:pending?.id});
          else await store.savePlan(favorites?{...plan,autoRefresh:{mode:'unmetered',...offlineRefreshSchedule()}}:plan,pointers,pending?.id);
          await store.set('download-state',null);
        } catch(error) {
          if(job)await store.set('download-state',null);
          else await progress(pending?pendingSaveError(error,'저장 실패'):error instanceof Error?error.message:'저장 실패');
          if(!this.closing)await this.reclaim(store);
          throw error;
        }
        if(previous&&!signal?.aborted&&!this.closing)await this.reclaim(store);
        if(job)return null;
      } else if(body.action==='play') {
        const epoch=this.epoch;
        const plan=(await store.plans()).find(p=>p.id===body.id);
        if(!plan)throw Error('저장 목록을 찾을 수 없습니다.');
        const tracks=await Promise.all(plan.trackIds.map((hash,index)=>plan.coreAssetIds?.[index]?
          store.get<Track>('core-track:'+plan.coreAssetIds[index]+':'+hash):store.track(hash)));
        if(tracks.some(t=>!t))throw Error('저장곡 정보가 없습니다. 다시 보관하세요.');
        const resources=await Promise.all(plan.trackIds.map((hash,index)=>plan.coreAssetIds?.[index]?
          store.get<Resource>('revision:'+plan.coreAssetIds[index]+':'+hash):store.get<Resource>('revision:'+hash)));
        for(const resource of resources)if(!resource||!await this.saved(resource.id,resource))throw Error('저장 파일이 없습니다. 다시 보관하세요.');
        if(this.closing||epoch!==this.epoch)throw new DOMException('Aborted','AbortError');
        this.baseline=null;this.blockedReconnect=true;
        this.queue=new LocalQueue('offline:'+crypto.randomUUID());this.queue.command('replace',{},tracks as Track[]);
        this.queueResources=new Map(resources.filter((r):r is Resource=>!!r).map(r=>[r.id,r]));this.receipts.clear();
        this.queue.state.device_offline=true;
        this.queue.state.output={id:String(body.client_id),label:'저장 음악',generation:1,connected:true,expires_at:null};
        this.leaseToken=crypto.randomUUID();await this.checkpoint(true);
        if(this.closing||epoch!==this.epoch)throw new DOMException('Aborted','AbortError');
        return this.claim();
      } else if(body.action==='resume') {
        const epoch=this.epoch,saved=await this.lastQueue();
        if(!saved)throw Error('마지막 저장곡 큐가 없습니다. 저장 목록에서 곡을 선택하세요.');
        const {snapshot,current,position}=saved,expected=snapshot.resources.find(r=>r.id===current.asset_id);
        const resource=expected&&await store.get<Resource>('revision:'+expected.id+':'+expected.sha256);
        if(!expected||!resource||resource.id!==expected.id||resource.sha256!==expected.sha256||resource.bytes!==expected.bytes||
          !await this.saved(current.asset_id,resource))throw Error('마지막 곡의 저장 파일이 없거나 손상됐습니다. 다시 보관하세요.');
        if(this.closing||epoch!==this.epoch)throw new DOMException('Aborted','AbortError');
        // Stop a currently owned online output only after the saved original is
        // verified. A failed resume never silences music that is already playing.
        const release=body.release as {id?:unknown;version?:unknown}|undefined;
        if(release&&typeof release.id==='string'&&Number.isSafeInteger(release.version)) {
          await this.remote(`/playback/sessions/${encodeURIComponent(release.id)}/commands`,'POST',{
            command_id:crypto.randomUUID(),expected_version:release.version,action:'release_output'});
          if(this.closing||epoch!==this.epoch)throw new DOMException('Aborted','AbortError');
        }
        const queue=new LocalQueue('offline:'+crypto.randomUUID());
        const state={...queue.state,name:snapshot.name,queue:snapshot.queue,queue_count:snapshot.queue.length,
          current,current_entry_id:current.id,repeat_mode:snapshot.repeat_mode,shuffled:snapshot.shuffled,
          position,desired_position:position,device_offline:true};
        queue.restore(state,snapshot.original);
        queue.state={...queue.state,desired_state:'playing',observed_state:'loading',
          output:{id:String(body.client_id),label:'저장 음악',generation:1,connected:true,expires_at:null}};
        this.queue=queue;this.baseline=null;this.blockedReconnect=true;this.listen=null;this.receipts.clear();
        // Pin the saved revision rather than silently adopting a newer original.
        this.queueResources=new Map(snapshot.resources.map(r=>[r.id,{...r,content_url:''}]));
        this.leaseToken=crypto.randomUUID();await this.checkpoint(true);
        if(this.closing||epoch!==this.epoch)throw new DOMException('Aborted','AbortError');
        return this.claim();
      } else if(body.action==='forget-resume') {
        if(this.queue)throw Error('현재 저장곡 재생을 끝낸 뒤 마지막 큐를 지우세요.');
        await this.resumeWrites;
        await store.setMany([['core-resume',null],['core-resume-position',null]]);this.resumeError=null;this.resumeNeedsFull=false;
      } else if(body.action==='remove')await store.removePlan(String(body.id),await this.pinnedMedia(store),body.expected_updated);
      else if(body.action==='trim')await store.trim(await this.pinnedMedia(store));
      else if(body.action==='limit') {
        if(!Number.isSafeInteger(body.bytes)||Number(body.bytes)<1||Number(body.bytes)>32*1024**3)throw Error('저장 한도를 확인하세요.');
        await store.set('offline-limit',body.bytes);
      } else if(body.action==='rolling-limit') {
        const limit=body.bytes;
        if(!validRollingLimit(limit))throw Error('순환 보관 한도를 확인하세요.');
        const previous=await store.plan(rollingPlanId);
        if(previous){
          const retained=fitCoreRollingCache([],[],previous,await store.mediaInfo(),limit);
          await store.replacePlan({...previous,...retained},previous,{pointers:[[rollingLimitKey,limit]]});
          if(!this.closing)await this.reclaim(store);
        }else await store.set(rollingLimitKey,limit);
      } else if(body.action==='sync')await this.syncHistory();
      else throw Error('지원하지 않는 저장 작업');
      if(['remove','trim'].includes(String(body.action))) {
        const retained=await Promise.all((await store.mediaInfo()).map(t=>store.get<Resource>('revision:'+t.id)));
        const hashes=new Set([...retained.filter((t):t is Resource=>!!t).map(t=>t.sha256),...await store.stagedMediaKeys()]);
        await connectionRequest('core-media-trim',{retained:[...hashes],connection_id:this.connection});
        if(body.action==='trim')await store.set('offline-reclaim-error',null);
      }
      window.dispatchEvent(new Event('music-core-offline-changed'));
    }
    await this.historyWrites;
    const resume=await this.resumeSummary();
    return {...await store.offlineStorage(await this.pinnedMedia(store)),
      capabilities:{offline_track_retention:true},max_bytes:await store.get<number>('offline-limit')||2*1024**3,pending:(await store.scoped('outbox')).length,history_error:this.historyError,
      ...(rollingCacheAvailable()?{rolling_limit:await this.rollingLimit(store)}:{}),
      resume,resume_error:this.resumeError,download:await store.get('download-state'),
      reclaim_error:await store.get<boolean>('offline-reclaim-error'),pending_save:await store.pendingSaveSummary()};
  }
}
