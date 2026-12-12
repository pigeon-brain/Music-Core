"""Core-owned candidate filtering, strict diversity and weighted playlist recipes."""
import math
import random
import time
from collections import Counter,deque
from typing import Literal
from uuid import UUID,uuid4

from fastapi import Depends,HTTPException,Query,Request,Response
from pydantic import BaseModel,ConfigDict,Field,model_validator
from sqlalchemy import select,update,delete
from sqlalchemy.exc import IntegrityError

from .models import ListenEvent,MixRecipe,ProviderMapping,now
from .rules import Rule,evaluate,normalize,validate_tree
from .sync import INSTANCE


class Input(BaseModel):
    model_config=ConfigDict(extra='forbid')


class MixSource(Input):
    name:str=Field(min_length=1,max_length=100)
    kind:Literal['library','playlist','sonic']='library'
    weight:int=Field(default=100,ge=1,le=1000)
    playlist_id:UUID|None=None
    seed_asset_id:UUID|None=None
    rule:Rule|None=None

    @model_validator(mode='after')
    def fields(self):
        self.name=self.name.strip()
        if not self.name:raise ValueError('소스 이름을 입력하세요.')
        if (self.playlist_id is not None)!=(self.kind=='playlist') or (self.seed_asset_id is not None)!=(self.kind=='sonic'):
            raise ValueError('소스 종류에 맞는 재생목록 또는 기준 곡을 선택하세요.')
        if self.rule:validate_tree(self.rule)
        return self


class Recipe(Input):
    sources:list[MixSource]=Field(min_length=1,max_length=16)
    count:int=Field(default=30,ge=1,le=500)
    rule:Rule|None=None
    artist_gap:int=Field(default=0,ge=0,le=100)
    album_gap:int=Field(default=0,ge=0,le=100)
    exclude_recent:int=Field(default=30,ge=0,le=1000)
    exclude_asset_ids:list[UUID]=Field(default_factory=list,max_length=5000)

    @model_validator(mode='after')
    def valid_rules(self):
        if self.rule:validate_tree(self.rule)
        return self


class Preview(Input):
    recipe:Recipe
    seed:UUID=Field(default_factory=uuid4)
    recent_asset_ids:list[UUID]=Field(default_factory=list,max_length=1000)


class RecipeSave(Input):
    name:str=Field(min_length=1,max_length=200)
    recipe:Recipe
    expected_version:int=Field(ge=0)

    @model_validator(mode='after')
    def nonempty(self):
        self.name=self.name.strip()
        if not self.name:raise ValueError('믹스 이름을 입력하세요.')
        return self


def recipe_data(row):
    return {'id':row.id,'name':row.name,'version':row.version,'recipe':row.config}


def quotas(sources,count):
    total=sum(s.weight for s in sources)
    exact=[count*s.weight/total for s in sources]
    result=[math.floor(n) for n in exact]
    for i in sorted(range(len(sources)),key=lambda i:(-(exact[i]-result[i]),i))[:count-sum(result)]:result[i]+=1
    return result


def artist_keys(track):
    ids = track['metadata'].get('artist_ids')
    if ids: return {'id:' + value for value in ids}
    value=track['metadata'].get('artist') or []
    return {normalize(x) for x in (value if isinstance(value,list) else [value]) if x}


def choose(recipe,pools,seed,history=(),excluded_recordings=(),*,source_targets=None):
    """Never relax filters or quotas silently. An impossible mix returns a visible shortfall."""
    rng=random.Random(str(seed));targets=quotas(recipe.sources,recipe.count) if source_targets is None else source_targets
    if len(targets)!=len(recipe.sources) or any(type(n) is not int or n<0 for n in targets) or sum(targets)!=recipe.count:
        raise ValueError('Invalid source targets')
    queues=[]
    for source,pool in zip(recipe.sources,pools):
        rows=list(pool)
        if source.kind!='sonic':rng.shuffle(rows)
        queues.append(rows)
    selected=[];counts=[0]*len(queues);used=set(excluded_recordings)
    artist_cache={}
    def keys(track):
        key=track['id']
        if key not in artist_cache:artist_cache[key]=artist_keys(track)
        return artist_cache[key]
    artist_window=deque();album_window=deque();blocked_artists=Counter();blocked_albums=Counter()
    def remember(track):
        if recipe.artist_gap:
            artists=keys(track);artist_window.append(artists);blocked_artists.update(artists)
            if len(artist_window)>recipe.artist_gap:blocked_artists.subtract(artist_window.popleft())
        if recipe.album_gap:
            album=track.get('release_id');album_window.append(album);blocked_albums[album]+=1
            if len(album_window)>recipe.album_gap:blocked_albums[album_window.popleft()]-=1
    for track in list(history)[-max(recipe.artist_gap,recipe.album_gap):]:remember(track)
    def allowed(candidate):
        track=candidate['track']
        if track['recording_id'] in used:return False
        if recipe.artist_gap and any(blocked_artists[key]>0 for key in keys(track)):return False
        if recipe.album_gap and track.get('release_id') and blocked_albums[track['release_id']]>0:return False
        return True
    while len(selected)<recipe.count:
        # Spread this batch's allocations. Rescan because an artist may become eligible later.
        priorities=sorted(range(len(queues)),key=lambda i:(counts[i]/targets[i] if targets[i] else 2,i))
        picked=False
        for i in priorities:
            if counts[i]>=targets[i]:continue
            at=next((j for j,candidate in enumerate(queues[i]) if allowed(candidate)),None)
            if at is None:continue
            candidate=queues[i].pop(at);track=candidate['track']
            selected.append({**candidate,'source_index':i,'reason':recipe.sources[i].name})
            used.add(track['recording_id']);remember(track);counts[i]+=1;picked=True;break
        if not picked:break
    return {'items':selected,'requested':recipe.count,'selected':len(selected),'shortfall':recipe.count-len(selected),
        'sources':[{'name':s.name,'weight':s.weight,'requested':targets[i],'selected':counts[i],'candidates':len(pools[i])} for i,s in enumerate(recipe.sources)]}


class Discovery:
    def __init__(self,catalog,playlist_items,owned_playlist,accessible_asset,provider):
        self.catalog,self.playlist_items,self.owned_playlist,self.accessible_asset,self.provider=catalog,playlist_items,owned_playlist,accessible_asset,provider

    def references(self,db,actor,recipe):
        for source in recipe.sources:
            if source.kind=='playlist':self.owned_playlist(db,actor,str(source.playlist_id))
            if source.kind=='sonic':self.accessible_asset(db,actor,str(source.seed_asset_id))

    def preview(self,db,actor,body,*,exclude_assets=(),cancelled=None,source_targets=None):
        deadline=time.monotonic()+20
        recipe=body.recipe;self.references(db,actor,recipe)
        tracks=self.catalog(db,actor)
        by_id={t['id']:t for t in tracks}
        history=[by_id[str(i)] for i in body.recent_asset_ids if str(i) in by_id]
        recent=list(db.scalars(select(ListenEvent.recording_id).where(ListenEvent.user_id==actor.user_id)
            .order_by(ListenEvent.played_at.desc(),ListenEvent.event_id).limit(recipe.exclude_recent))) if recipe.exclude_recent else []
        excluded={by_id[str(i)]['recording_id'] for i in recipe.exclude_asset_ids if str(i) in by_id}
        excluded.update(by_id[str(i)]['recording_id'] for i in exclude_assets if str(i) in by_id)
        if recipe.exclude_recent:excluded.update(t['recording_id'] for t in history[-recipe.exclude_recent:])
        excluded.update(recent)
        for source in recipe.sources:
            if source.seed_asset_id and str(source.seed_asset_id) in by_id:excluded.add(by_id[str(source.seed_asset_id)]['recording_id'])
        pools=[];warnings=[];sonic_cache={};provider=None
        for source_index,source in enumerate(recipe.sources):
            # AutoDJ already knows which sources have a share in this refill.
            # In particular, do not fetch AudioMuse when its current allocation is zero.
            if source_targets is not None and source_targets[source_index]==0:
                pools.append([]);continue
            scores={}
            if source.kind=='playlist':
                rows=self.playlist_items(str(source.playlist_id),actor,db)['items']
            elif source.kind=='sonic':
                seed=db.scalar(select(ProviderMapping).where(ProviderMapping.instance==INSTANCE,ProviderMapping.asset_id==str(source.seed_asset_id)).order_by(ProviderMapping.external_id))
                rows=[]
                if seed is None:warnings.append(f'{source.name}: 기준 곡이 Navidrome에 연결되지 않았습니다.')
                else:
                    try:
                        if seed.external_id not in sonic_cache:
                            if time.monotonic()>=deadline or (cancelled and cancelled()):raise ValueError('추천 요청 시간 초과')
                            if provider is None:provider=self.provider()
                            try:sonic_cache[seed.external_id]=provider.sonic_candidates(seed.external_id,1000,deadline=deadline,cancelled=cancelled)
                            except ValueError:
                                sonic_cache[seed.external_id]=None
                                raise
                        candidates=sonic_cache[seed.external_id]
                        if candidates is None:raise ValueError('추천 소스 응답 실패')
                        mappings={m.external_id:m.asset_id for m in db.scalars(select(ProviderMapping).where(ProviderMapping.instance==INSTANCE,ProviderMapping.external_id.in_([c['external_id'] for c in candidates])))}
                        for item in candidates:
                            asset=mappings.get(item['external_id'])
                            if asset in by_id:
                                scores[asset]=max(scores.get(asset,0),item['similarity'])
                        rows=[by_id[asset] for asset in sorted(scores,key=lambda asset:(-scores[asset],asset))]
                        if not rows:warnings.append(f'{source.name}: 분석된 추천 후보가 없거나 Core의 접근 가능한 곡과 연결되지 않았습니다.')
                    except (ValueError,HTTPException):warnings.append(f'{source.name}: 음향 추천 연결을 확인하세요. 이 소스는 채우지 않았습니다.')
            else:rows=tracks
            pool=[];seen=set()
            for track in rows:
                if track['id'] in seen or track['id'] not in by_id or not track['available']:continue
                track=by_id[track['id']];seen.add(track['id'])
                if recipe.rule and evaluate(recipe.rule,track['metadata']) is not True:continue
                if source.rule and evaluate(source.rule,track['metadata']) is not True:continue
                if track['recording_id'] in excluded:continue
                pool.append({'track':track,'similarity':scores.get(track['id']),'method':'sonic' if source.kind=='sonic' else source.kind})
            pools.append(pool)
        result=choose(recipe,pools,body.seed,history,excluded,source_targets=source_targets)
        return {**result,'seed':str(body.seed),'warnings':warnings,'source':'Core rule and diversity policy'}


def install_discovery_routes(app,service,auth,session):
    def owned(db,actor,recipe_id):
        row=db.get(MixRecipe,str(recipe_id))
        if row is None or row.owner_id!=actor.user_id:raise HTTPException(404,'믹스를 찾을 수 없습니다.')
        return row

    @app.post('/api/discovery/preview')
    def preview(body:Preview,actor=Depends(auth),db=Depends(session)):
        return service.preview(db,actor,body)

    @app.get('/api/discovery/analysis-status')
    def analysis_status(request: Request, response: Response, actor=Depends(auth)):
        if not actor.admin:
            raise HTTPException(403, '관리자 권한이 필요합니다.')
        if request.url.query:
            raise HTTPException(422, '분석 상태 조회는 쿼리 매개변수를 받지 않습니다.')
        response.headers['Cache-Control'] = 'no-store'
        return {'configured': False, 'provider': 'audiomuse', 'scope': 'engine',
                'state': 'unavailable', 'reason': 'unsupported', 'checked_at': now()}

    @app.get('/api/mix/recipes')
    def recipes(actor=Depends(auth),db=Depends(session)):
        return [recipe_data(row) for row in db.scalars(select(MixRecipe).where(MixRecipe.owner_id==actor.user_id).order_by(MixRecipe.name))]

    @app.put('/api/mix/recipes/{recipe_id}')
    def save(recipe_id:UUID,body:RecipeSave,actor=Depends(auth),db=Depends(session)):
        service.references(db,actor,body.recipe)
        row=db.get(MixRecipe,str(recipe_id));config=body.recipe.model_dump(mode='json')
        if row is None:
            if body.expected_version!=0:raise HTTPException(409,'믹스가 삭제됐습니다.')
            row=MixRecipe(id=str(recipe_id),owner_id=actor.user_id,name=body.name,config=config,version=1);db.add(row)
        else:
            if row.owner_id!=actor.user_id:raise HTTPException(404,'믹스를 찾을 수 없습니다.')
            if body.expected_version==0 and row.version==1 and row.name==body.name and row.config==config:return recipe_data(row)
            changed=db.execute(update(MixRecipe).where(MixRecipe.id==row.id,MixRecipe.version==body.expected_version)
                .values(name=body.name,config=config,version=body.expected_version+1).execution_options(synchronize_session=False))
            if changed.rowcount!=1:raise HTTPException(409,'다른 곳에서 믹스가 변경됐습니다. 다시 불러오세요.')
        try:db.commit()
        except IntegrityError:
            db.rollback();raise HTTPException(409,'동시에 믹스를 저장했습니다. 다시 불러오세요.') from None
        db.expire_all();return recipe_data(owned(db,actor,recipe_id))

    @app.delete('/api/mix/recipes/{recipe_id}')
    def remove(recipe_id:UUID,expected_version:int=Query(ge=1),actor=Depends(auth),db=Depends(session)):
        row=owned(db,actor,recipe_id)
        changed=db.execute(delete(MixRecipe).where(MixRecipe.id==row.id,MixRecipe.version==expected_version))
        if changed.rowcount!=1:raise HTTPException(409,'믹스가 변경됐습니다. 다시 불러오세요.')
        db.commit();return {'deleted':True}
