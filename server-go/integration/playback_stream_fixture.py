"""Production prepare/transition contracts; synthetic media checks and SQL.

No network or real files. File integrity and SQL fences require separate Linux
and disposable PostgreSQL tests. State, errors, receipts and listening come
from the actual PlaybackService, not a second implementation of its rules.
"""
from copy import deepcopy
from datetime import datetime, timezone
import hashlib
import json
from pathlib import Path
from types import SimpleNamespace
from unittest.mock import patch
from uuid import UUID

from fastapi import HTTPException
from core import media, playback, prepared
from core.models import FileAsset, ReleaseTrack, ListenEvent, PlaybackCommandReceipt

NOW=datetime(2026,10,5,12,34,56,123456,tzinfo=timezone.utc)
SECRET='synthetic-transition-secret'
DIGEST='a'*64
LEASE='synthetic-transition-lease-'+'b'*40
def uid(i): return str(UUID(int=i))
QUEUE=[{'id':uid(i+1),'asset_id':uid(i+101),'origin':{'kind':'selection','label':'合成🎵'}} for i in range(3)]
BASE=dict(id=uid(10),owner_id='synthetic-transition-owner',name='Synthetic',queue=QUEUE,
    queue_version=3,repeat_mode='off',shuffled=False,ordered_ids=[],auto_dj=None,version=7,
    transport_revision=11,seek_revision=13,current_entry_id=QUEUE[1]['id'],desired_state='playing',
    desired_position=7,playback_id=uid(11),playback_started_at='2020-01-01T00:00:00+00:00',
    listened_seconds=59,output_id=uid(12),output_label='Synthetic',output_generation=9,
    lease_digest=hashlib.sha256(LEASE.encode()).hexdigest(),lease_until=NOW.timestamp()+100,
    report_sequence=4,reported_entry_id=QUEUE[1]['id'],reported_revision=11,reported_state='playing',
    reported_position=119,reported_at=NOW.timestamp()-2,reported_error=None,updated_at='2020-01-02T00:00:00+00:00')
class Quality:
    def __init__(self, profile=None): self.profile=profile; self.remembered=[]
    def runtime(self,row): return {'context':{'profile_id':uid(12)}}
    def decision(self,*args): return {'profile':self.profile,'mode':'original','source':{},'reasons':[],'lossy':False,'limit_kbps':None}
    def remember(self,row,**kwargs): self.remembered.append(kwargs)
class DB:
    def __init__(self,row,duration,previous,exists): self.row=row; self.added=[];self.duration=duration;self.previous=previous;self.exists=exists
    def get(self,model,key):
        if model is FileAsset: return SimpleNamespace(id=key,content_hash='f'*64,tags={'title':'合成🎵','duration':self.previous if key==QUEUE[1]['asset_id'] else self.duration},release_track_id=uid(200))
        if model is ReleaseTrack: return SimpleNamespace(recording_id=uid(201))
        if model is ListenEvent: return SimpleNamespace() if self.exists else None
        if model is PlaybackCommandReceipt: return None
        raise AssertionError(model)
    def execute(self,statement):
        for column,value in statement._values.items(): setattr(self.row,column.name,deepcopy(value.value))
        return SimpleNamespace(rowcount=1)
    def add(self,item): self.added.append(item)
    def commit(self): pass
    def expire_all(self): pass

cases=[]
def case(name,changes=None,fields=None,claim_changes=None,duration=120,previous=120,exists=False,profile=None,token_bad=False):
    data=deepcopy(BASE);data.update(deepcopy(changes or {}));row=SimpleNamespace(**deepcopy(data))
    service=playback.PlaybackService(SECRET);service.clock=lambda:NOW.timestamp();service.quality=Quality(profile)
    db=DB(row,duration,previous,exists);actor=SimpleNamespace(user_id=data['owner_id'],credential_digest=DIGEST)
    target=prepared.plan(row,SECRET)
    # Valid baseline claims are generated independently before injected changes.
    claims={**prepared.fence(row),'exp':NOW.timestamp()+90,'entry':target['entry']['id'] if target else uid(3),
        'playback':target['playback'] if target else uid(20),'command':target['command'] if target else uid(21),
        'auth':DIGEST,'revision':'f'*64}
    claims.update(deepcopy(claim_changes or {}))
    token=prepared.issue(SECRET,claims)
    if token_bad: token=token[:-1]+('0' if token[-1]!='0' else '1')
    payload={'generation':data['output_generation'],'lease_token':LEASE,'command_id':target['command'] if target else uid(21),
        'expected_version':data['version'],'prepared_token':token,'sequence':5,'previous_position':120,'position':.5,**(fields or {})}
    body=playback.Transition.model_validate(payload)
    item=dict(name=name,row=data,payload=body.model_dump(mode='json'),claims=claims,target=target,now=NOW.isoformat(),
        duration=duration,previous_duration=previous,exists=exists,profile=profile,digest=DIGEST,secret=SECRET)
    with patch.object(service,'owned',return_value=row),patch.object(service,'view',side_effect=lambda *a,**kw:playback._snapshot(row)),patch('core.offline.checked_original',return_value=None),patch.object(playback,'uid',return_value=uid(999)):
        try:
            result=service.transition(db,actor,row.id,body)
            item.update(result=result)
        except HTTPException as error: item.update(status=error.status_code,detail=error.detail)
    item['events']=[{column.name:getattr(event,column.name) for column in ListenEvent.__table__.columns} for event in db.added if isinstance(event,ListenEvent)]
    item['receipt_hash']=next((event.request_hash for event in db.added if isinstance(event,PlaybackCommandReceipt)),None)
    cases.append(item)

case('normal transition and listening')
case('existing listening event',exists=True)
case('no listening threshold',changes={'listened_seconds':0})
case('no previous acknowledgment',changes={'reported_revision':10})
case('continuation removed',changes={'auto_dj':{'enabled':True,'continuation':{'expires_at':NOW.timestamp()+60}}})
for mode in ('off','one','all'):
    for shuffled in (False,True):
        for current in QUEUE:
            case(f'{mode}/{shuffled}/{current["id"]}',changes={'repeat_mode':mode,'shuffled':shuffled,'current_entry_id':current['id'],'reported_entry_id':current['id']})
for position in (0,1,15): case(f'next position {position}',fields={'position':position})
for position in (118.9,119,120,121,121.001):case(f'previous ended position {position}',fields={'previous_position':position})
for duration in (None,0,True,False,.25,14):case(f'next duration {duration}',duration=duration,fields={'position':15})
case('expired lease',changes={'lease_until':NOW.timestamp()})
case('incorrect lease',fields={'lease_token':'x'*64})
case('generation overflow',fields={'generation':18446744073709551625})
case('stale expected version',fields={'expected_version':6})
case('version overflow',fields={'expected_version':18446744073709551623})
case('sequence repeated',fields={'sequence':4})
case('sequence huge',fields={'sequence':18446744073709551625})
case('wrong command',fields={'command_id':uid(88)})
case('invalid signed token',token_bad=True)
for key,value in (('exp',NOW.timestamp()),('auth','b'*64),('revision','e'*64),('entry',uid(80)),('playback',uid(81)),('command',uid(82)),('v',6),('t',10),('from',uid(83)),('generation',18446744073709551625)):
    case(f'claim mismatch {key}',claim_changes={key:value})
case('paused has no target',changes={'desired_state':'paused'})
case('missing current has no target',changes={'current_entry_id':None})
case('quality converted rejects',profile={'codec':'mp3','kbps':192})
case('backwards report time',changes={'reported_at':NOW.timestamp()+2})

prepare=[]
for changes in ({},{'repeat_mode':'one'},{'repeat_mode':'all','shuffled':True,'current_entry_id':QUEUE[-1]['id']}):
    data=deepcopy(BASE);data.update(changes);row=SimpleNamespace(**data)
    service=playback.PlaybackService(SECRET);service.clock=lambda:NOW.timestamp();service.quality=Quality()
    actor=SimpleNamespace(user_id=data['owner_id'],credential_digest=DIGEST);db=DB(row,120,120,False)
    body=playback.PrepareNext(generation=row.output_generation,lease_token=LEASE,expected_version=row.version)
    with patch.object(service,'owned',return_value=row),patch('core.offline.checked_original',return_value=None),patch.object(media.time,'time',return_value=NOW.timestamp()):
        result=service.prepare_next(db,actor,row.id,body)
    value=result['next'];ticket=value['url'].split('?ticket=')[1]
    payload=ticket.split('.')[0];import base64
    media_claims=json.loads(base64.urlsafe_b64decode(payload+'='*((4-len(payload)%4)%4)))
    token_claims=prepared.verify(SECRET,value.pop('token'));value.pop('url')
    prepare.append({'row':data,'target':prepared.plan(row,SECRET),'claims':token_claims,'media_claims':media_claims,'next':value})

out=Path(__file__).resolve().parents[1]/'playback_stream_fixture.json'
out.write_text(json.dumps({'secret':SECRET,'digest':DIGEST,'now':NOW.isoformat(),'cases':cases,'prepare':prepare},ensure_ascii=True,separators=(',',':')),encoding='utf-8')
print(json.dumps({'cases':len(cases),'prepare':len(prepare),'valid':sum('result' in c for c in cases)}))
