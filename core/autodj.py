"""Refill an explicitly enabled Core session without holding its lock during provider I/O."""
import threading
import time
from concurrent.futures import ThreadPoolExecutor
from uuid import UUID
from typing import Literal
from pydantic import Field
from fastapi import Depends,HTTPException
from sqlalchemy import select,update,and_,or_
from .models import PlaybackSession,MixRecipe,uid
from .playback import Input,_snapshot
from .discovery import Preview,Recipe
from .mix_balance import continuing_targets,counts_from


def public_state(config,waiting=False):
    if not config:return None
    result={**{key:config.get(key) for key in ('enabled','recipe_id','recipe_name','recipe_version','target','low_water','message','added','last_fill','last_seed')},
            'waiting_until':config['continuation']['expires_at'] if waiting else None,
            'sonic_seed_mode':config.get('sonic_seed_mode','fixed')}
    if config.get('enabled') and config.get('continuation') and not waiting:
        result['message']='다음 곡 대기가 끝났습니다. 재생을 눌러 다시 시작하세요.'
    balance=config.get('distribution')
    if balance:
        sources=config['recipe']['sources'];counts=counts_from(config,len(sources))
        result['distribution']={'since':balance.get('since'),'added':sum(counts),
            'sources':[{'name':source['name'],'weight':source.get('weight',100),'added':counts[i]} for i,source in enumerate(sources)]}
    return result


class Configure(Input):
    command_id:UUID
    expected_version:int=Field(ge=1)
    enabled:bool
    recipe_id:UUID|None=None
    target:int=Field(default=20,ge=2,le=100)
    low_water:int=Field(default=5,ge=0,le=30)
    sonic_seed_mode:Literal['fixed','current','queue_tail']='fixed'


class AutoDJ:
    def __init__(self,factory,playback,discovery,resolve_actor):
        self.factory,self.playback,self.discovery,self.resolve_actor=factory,playback,discovery,resolve_actor
        self.stopped=threading.Event();self.thread=None;self.retry_after={}
        self.backoff_lock=threading.Lock();self.executor=None;self.pending={};self.last_attempt={}

    def start(self):
        self.stopped.clear()
        self.executor=ThreadPoolExecutor(max_workers=2,thread_name_prefix='music-core-autodj-fill')
        self.thread=threading.Thread(target=self.run,name='music-core-autodj',daemon=True);self.thread.start()

    def stop(self):
        self.stopped.set()
        if self.thread:self.thread.join(timeout=2)
        if self.executor:self.executor.shutdown(wait=True,cancel_futures=True)

    def backoff(self,session_id,seconds):
        with self.backoff_lock:self.retry_after[session_id]=time.monotonic()+seconds

    def fill_safely(self,session_id):
        try:self.refill(session_id)
        except Exception:self.backoff(session_id,30)

    def dispatch(self):
        self.pending={key:future for key,future in self.pending.items() if not future.done()}
        with self.factory() as db:
            ids=list(db.scalars(select(PlaybackSession.id).where(
                PlaybackSession.auto_dj['enabled'].as_boolean()==True,
                PlaybackSession.lease_until>self.playback.clock(),
                or_(PlaybackSession.desired_state=='playing',and_(PlaybackSession.desired_state=='stopped',
                    PlaybackSession.auto_dj['continuation']['expires_at'].as_float()>self.playback.clock())))))
        with self.backoff_lock:
            self.retry_after={key:value for key,value in self.retry_after.items() if key in ids}
            eligible=[key for key in ids if key not in self.pending and self.retry_after.get(key,0)<=time.monotonic()]
        self.last_attempt={key:value for key,value in self.last_attempt.items() if key in ids}
        for session_id in sorted(eligible,key=lambda key:self.last_attempt.get(key,0)):
            if self.stopped.is_set() or len(self.pending)>=2:break
            self.last_attempt[session_id]=time.monotonic()
            self.pending[session_id]=self.executor.submit(self.fill_safely,session_id)

    def run(self):
        while not self.stopped.wait(2):
            try:
                self.dispatch()
            except Exception:pass  # Database/service shutdown; never interrupt an existing output.

    def configure(self,db,actor,session_id,body):
        row=self.playback.owned(db,actor,session_id,lock=True)
        saved,digest=self.playback.receipt(db,row,body,'autodj')
        if saved:return self.playback.response(db,actor,row,saved.result,True)
        if row.version!=body.expected_version:raise HTTPException(409,'재생 큐가 변경됐습니다. 다시 확인하세요.')
        state=_snapshot(row)
        if body.enabled:
            if row.repeat_mode!='off' or row.shuffled:raise HTTPException(409,'AutoDJ를 켜려면 반복과 셔플을 끄세요.')
            if not row.queue:raise HTTPException(409,'먼저 곡이나 믹스를 재생하세요.')
            if body.low_water>=body.target:raise HTTPException(422,'채우기 기준은 유지할 곡 수보다 작아야 합니다.')
            recipe=db.get(MixRecipe,str(body.recipe_id)) if body.recipe_id else None
            if recipe is None or recipe.owner_id!=actor.user_id:raise HTTPException(404,'저장한 믹스를 선택하세요.')
            saved_recipe=Recipe.model_validate(recipe.config)
            if body.sonic_seed_mode!='fixed' and not any(s.kind=='sonic' for s in saved_recipe.sources):
                raise HTTPException(422,'음향 추천 소스가 있는 믹스에서 기준 곡을 바꿀 수 있습니다.')
            self.discovery.references(db,actor,saved_recipe)
            state['auto_dj']={'enabled':True,'recipe_id':recipe.id,'recipe_name':recipe.name,'recipe_version':recipe.version,
                'recipe':recipe.config,'target':body.target,'low_water':body.low_water,'credential_digest':actor.credential_digest,
                'sonic_seed_mode':body.sonic_seed_mode,'last_seed':None,
                'distribution':{'version':1,'counts':[0]*len(saved_recipe.sources),'since':self.playback.stamp()},
                'message':'남은 곡 수를 확인합니다.','added':0,'last_fill':None}
            for key in ('addition_history', 'recent_addition_recordings'):
                if key in (row.auto_dj or {}):
                    state['auto_dj'][key] = row.auto_dj[key]
        else:
            state['auto_dj']={**(row.auto_dj or {}),'enabled':False,'message':'꺼짐'}
            state['auto_dj'].pop('continuation',None)
        result=self.playback.commit_command(db,actor,row,state,body,digest,'autodj')
        with self.backoff_lock:self.retry_after.pop(session_id,None)
        return result

    def refill(self,session_id):
        with self.factory() as db:
            row=db.get(PlaybackSession,session_id)
            if row is None or not row.auto_dj or not row.auto_dj.get('enabled') or not self.playback.connected(row):return
            waiting=self.playback.awaiting_autodj(row)
            if row.desired_state!='playing' and not waiting:return
            config=dict(row.auto_dj);version=row.version
            if row.repeat_mode!='off' or row.shuffled:
                self.record_error(db,row,'반복과 셔플을 끄면 다시 채웁니다.');return
            index=next((i for i,item in enumerate(row.queue) if item['id']==row.current_entry_id),-1)
            if index<0:return
            remaining=len(row.queue)-index-1
            if remaining>config['low_water']:return
            try:
                actor=self.resolve_actor(db,row.owner_id,config['credential_digest'])
                self.playback.owned(db,actor,row.id)
                settings=Recipe.model_validate(config['recipe']).model_copy(update={'count':config['target']-remaining+int(waiting)})
                counts=counts_from(config,len(settings.sources))
                targets=continuing_targets([s.weight for s in settings.sources],settings.count,counts)
                mode=config.get('sonic_seed_mode','fixed');last_seed=None
                if mode!='fixed':
                    seed=row.queue[index if mode=='current' else -1]
                    asset,_=self.playback.assets(db,actor,[seed],require_available=True)[seed['asset_id']]
                    # Keep the saved recipe and the activated snapshot unchanged. Resolve once
                    # per refill; the version check below rejects a concurrent queue advance.
                    settings=settings.model_copy(update={'sources':[
                        s.model_copy(update={'seed_asset_id':UUID(seed['asset_id'])}) if s.kind=='sonic' else s for s in settings.sources]})
                    last_seed={'asset_id':asset.id,'title':asset.tags.get('title') or ''}
                recent=row.queue[-1000:]
                result=self.discovery.preview(db,actor,Preview(recipe=settings,recent_asset_ids=[item['asset_id'] for item in recent]),
                    exclude_assets=[item['asset_id'] for item in row.queue],cancelled=self.stopped.is_set,source_targets=targets)
            except HTTPException as error:
                self.record_error(db,row,'접근 권한 또는 저장된 믹스의 연결을 확인하세요.',disable=error.status_code in (401,403,404));return
            except Exception:
                self.record_error(db,row,'추천 후보를 불러오지 못했습니다. 잠시 후 다시 시도합니다.');return
            deficits=', '.join(f"{s['name']} {s['selected']}/{s['requested']}" for s in result['sources'] if s['selected']<s['requested'])[:200]
            if not result['items']:
                self.record_error(db,row,'비중을 유지할 후보가 부족합니다. '+deficits+' '+(' '.join(result['warnings'])[:200]));return
            if self.stopped.is_set():return
            # Provider I/O can outlive a token, output lease or concurrent edit.
            db.expire_all()
            row=db.get(PlaybackSession,session_id)
            if row is None or row.version!=version or not self.playback.connected(row):return
            if waiting:
                if not self.playback.awaiting_autodj(row):return
            elif row.desired_state!='playing':return
            try:
                actor=self.resolve_actor(db,row.owner_id,config['credential_digest'])
                self.playback.owned(db,actor,row.id)
            except HTTPException:
                self.record_error(db,row,'AutoDJ 접근 권한이 만료됐습니다.',disable=True);return
            # Preserve the current item and all future/manual inserts. Retain 1,000 past entries for previous/history policy.
            queue=row.queue[max(0,index-1000):]
            added=[{'id':uid(),'asset_id':item['track']['id'],'origin':{'kind':'autodj','recipe_id':config['recipe_id'],
                'recipe_name':config['recipe_name'],'recipe_version':config['recipe_version'],'reason':item['reason'],
                'method':item['method'],'similarity':item.get('similarity'),'source_index':item['source_index'],
                'seed_asset_id':str(settings.sources[item['source_index']].seed_asset_id) if item['method']=='sonic' else None,
                'seed_mode':mode if item['method']=='sonic' else None,'evaluated_at':self.playback.stamp()}} for item in result['items']]
            if len(queue)+len(added)>5000:
                self.record_error(db,row,'재생 큐 한도에 도달했습니다. 다음 곡 수를 줄이세요.');return
            self.playback.assets(db,actor,added,require_available=True)
            for item in result['items']:counts[item['source_index']]+=1
            config.update(added=config.get('added',0)+len(added),last_fill=self.playback.stamp(),last_seed=last_seed,
                distribution={'version':1,'counts':counts,'since':(config.get('distribution') or {}).get('since') or self.playback.stamp()},
                message=f"{len(added)}곡 추가"+(f" · 부족 소스: {deficits}" if result['shortfall'] else ''))
            state=_snapshot(row)
            config.pop('continuation',None)
            state.update(queue=queue+added,auto_dj=config,version=version+1,updated_at=self.playback.stamp())
            if waiting:
                self.playback.select_entry(state,added[0]['id'],'playing')
            self.playback.queue_revision(row,state)
            values={key:value for key,value in state.items() if value!=getattr(row,key)}
            guard=[PlaybackSession.id==session_id,PlaybackSession.version==version,PlaybackSession.lease_until>self.playback.clock()]
            if waiting:guard.append(PlaybackSession.auto_dj['continuation']['expires_at'].as_float()>self.playback.clock())
            changed=db.execute(update(PlaybackSession).where(*guard).values(**values).execution_options(synchronize_session=False))
            if changed.rowcount!=1:db.rollback();return
            db.commit();self.backoff(session_id,2)

    def record_error(self,db,row,message,disable=False):
        config={**row.auto_dj,'message':message,'enabled':False if disable else row.auto_dj['enabled']}
        if disable:config.pop('continuation',None)
        if config!=row.auto_dj:
            db.execute(update(PlaybackSession).where(PlaybackSession.id==row.id,PlaybackSession.version==row.version)
                .values(auto_dj=config,version=row.version+1,updated_at=self.playback.stamp()).execution_options(synchronize_session=False));db.commit()
        self.backoff(row.id,30)


def install_autodj_route(app,service,auth,session):
    @app.put('/api/playback/sessions/{session_id}/autodj')
    def configure(session_id:UUID,body:Configure,actor=Depends(auth),db=Depends(session)):
        return service.configure(db,actor,str(session_id),body)
