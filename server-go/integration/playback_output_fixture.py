"""Run production Python claim/report/listening/recover with a synthetic SQL boundary.

No DB or media access. The actual service handles lease/error ordering, snapshot,
advance, listening thresholds, receipts and recovery; fake SQL only applies its
bound UPDATE values and captures added events. Never uses personal metadata.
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
from core import playback
from core.models import FileAsset, ListenEvent, PlaybackCommandReceipt, PlaybackSession, ReleaseTrack

NOW = datetime(2026, 10, 5, 12, 34, 56, 123456, tzinfo=timezone.utc)
SECRET = 'synthetic-output-secret'
def ident(i): return str(UUID(int=i))
QUEUE = [{'id': ident(i+1), 'asset_id': ident(100+i), 'origin': {'label': '合成🎵', 'integer': 9007199254740993}} for i in range(3)]
TOKEN = 'synthetic-lease-token-'+'a'*40
BASE = dict(id=ident(10), owner_id='synthetic-output-owner', name='合成🎵', queue=QUEUE,
    queue_version=3, repeat_mode='off', shuffled=False, ordered_ids=[], auto_dj=None,
    version=7, transport_revision=11, seek_revision=13, current_entry_id=QUEUE[1]['id'],
    desired_state='playing', desired_position=7.25, playback_id=ident(11),
    playback_started_at='2020-01-01T00:00:00+00:00', listened_seconds=2.5,
    output_id=ident(12), output_label='Synthetic output', output_generation=9,
    lease_digest=hashlib.sha256(TOKEN.encode()).hexdigest(), lease_until=NOW.timestamp()+100,
    report_sequence=4, reported_entry_id=QUEUE[1]['id'], reported_revision=11,
    reported_state='playing', reported_position=12.5, reported_at=NOW.timestamp()-4,
    reported_error=None, updated_at='2020-01-02T00:00:00+00:00')
assert set(BASE) == {column.name for column in PlaybackSession.__table__.columns}

class FakeDB:
    def __init__(self, row, duration, exists=False, saved=None):
        self.row, self.duration, self.exists, self.saved = row, duration, exists, saved
        self.added = []
    def execute(self, statement):
        for column, value in statement._values.items():
            setattr(self.row, column.name, deepcopy(value.value))
        return SimpleNamespace(rowcount=1)
    def get(self, model, key):
        if model is FileAsset: return SimpleNamespace(tags={'duration': self.duration}, release_track_id=ident(200))
        if model is ReleaseTrack: return SimpleNamespace(recording_id=ident(201))
        if model is ListenEvent: return SimpleNamespace() if self.exists else None
        if model is PlaybackCommandReceipt: return self.saved
        raise AssertionError(model)
    def add(self, item): self.added.append(item)
    def commit(self): pass
    def expire_all(self): pass
    def scalars(self, statement): return [self.row] if self.row.output_id is not None else []
    def __enter__(self): return self
    def __exit__(self, *args): pass

class ReverseRandom:
    def shuffle(self, items): items.reverse()

cases=[]
def add(kind, name, changes=None, fields=None, duration=120, exists=False, now=NOW, saved=None):
    data=deepcopy(BASE); data.update(deepcopy(changes or {}))
    row=SimpleNamespace(**deepcopy(data))
    if kind=='claim':
        payload={'command_id': ident(20), 'expected_version':data['version'], 'client_id':data['output_id'] or ident(12), 'label':' Synthetic 🎵 ', **(fields or {})}
        body=playback.Claim.model_validate(payload)
    elif kind=='report':
        payload={'generation':data['output_generation'], 'lease_token':TOKEN, 'sequence':5,
                 'transport_revision':data['transport_revision'], 'entry_id':data['current_entry_id'],
                 'state':'playing', 'position':16, **(fields or {})}
        body=playback.Report.model_validate(payload)
    else: body=None
    service=playback.PlaybackService(SECRET); service.clock=lambda:now.timestamp()
    db=FakeDB(row,duration,exists,saved)
    generated=[]
    def uid():
        value=ident(1000+len(generated)); generated.append(value); return value
    item={'kind':kind, 'name':name, 'row':data, 'now':now.isoformat(), 'duration':duration, 'exists':exists}
    if body: item['payload']=body.model_dump(mode='json')
    if saved: item['saved']={'result':saved.result,'request_hash':saved.request_hash}
    with patch.object(service,'owned',return_value=row), \
         patch.object(service,'view',side_effect=lambda db,actor,row,*args,**kwargs:playback._snapshot(row)), \
         patch.object(playback,'uid',side_effect=uid), \
         patch.object(playback.random,'SystemRandom',return_value=ReverseRandom()):
        try:
            if kind=='claim': result=service.claim(db,SimpleNamespace(user_id=data['owner_id']),data['id'],body)
            elif kind=='report': result=service.report(db,SimpleNamespace(user_id=data['owner_id']),data['id'],body)
            else:
                service.recover(lambda:db); result={'session':playback._snapshot(row)}
            item.update(valid=True,result=result)
        except HTTPException as error: item.update(valid=False,status=error.status_code,detail=error.detail)
    item['new_ids']=generated
    item['events']=[{column.name:getattr(event,column.name) for column in ListenEvent.__table__.columns} for event in db.added if isinstance(event,ListenEvent)]
    cases.append(item)

add('claim','same device renew')
add('claim','other device denied',fields={'client_id':ident(13)})
add('claim','explicit takeover',fields={'client_id':ident(13),'takeover':True})
add('claim','stale before takeover',fields={'expected_version':6,'client_id':ident(13),'takeover':True})
add('claim','oversize version rejected',fields={'expected_version':10**100})
for changes in ({'lease_until':NOW.timestamp()}, {'lease_until':None}, {'lease_digest':None}, {'output_id':None}, {'reported_revision':10}, {'reported_entry_id':None}, {'current_entry_id':None}):
    add('claim','claim boundary '+str(len(cases)),changes,{'client_id':ident(13)})
for continuation in (None,{},[],False,0,'',{'expires_at':NOW.timestamp()+60}):
    add('claim','claim continuation '+str(len(cases)),{'auto_dj':{'enabled':True,'continuation':continuation}})
for delta in (-2,0,2,4,4.999999,5,5.000001,30):
    add('report','wall position delta '+str(delta),fields={'position':12.5+delta})
for state in ('loading','playing','paused','stopped','blocked','error','ended'):
    add('report','state '+state,fields={'state':state,'position':120 if state=='ended' else 16})
    for desired in ('paused','stopped'):
        add('report','state '+state+' desired '+desired,{'desired_state':desired},fields={'state':state,'position':120 if state=='ended' else 16})
for fields in ({'sequence':4},{'sequence':3,'transport_revision':1,'entry_id':None},{'transport_revision':12},{'entry_id':ident(999)},
               {'lease_token':'b'*40},{'generation':8},{'generation':10**100},{'sequence':10**100},{'transport_revision':10**100}):
    add('report','report fence '+str(len(cases)),fields=fields)
for expiry in (NOW.timestamp()-1,NOW.timestamp(),NOW.timestamp()+0.000001,None):
    add('report','lease expiry '+str(expiry),{'lease_until':expiry})
for fields in ({'position':120},{'position':121},{'position':121.000001},{'position':118.999999,'state':'ended'}, {'position':119,'state':'ended'}):
    add('report','duration boundary '+str(len(cases)),fields=fields)
for duration in (None,0,-1,'120',True,False,0.5,1,1.5,30,120,480,481,1000,9007199254740993):
    for exists in (False,True):
        add('report','duration/listen '+str(len(cases)),{'listened_seconds':240},duration=duration,exists=exists,fields={'position':0.5 if isinstance(duration,(int,float)) and 0<duration<30 else 16})
for listened in (57.999,58,59.999,60):
    add('report','listen threshold '+str(listened),{'listened_seconds':listened},fields={'position':14.5})
for changes in ({'reported_at':None},{'reported_revision':10},{'reported_entry_id':None},{'reported_state':'loading'}, {'reported_at':NOW.timestamp()+1}):
    add('report','listen guard '+str(len(cases)),changes)
for index in (0,1,2):
    for repeat in ('off','one','all'):
        for shuffled in (False,True):
            add('report','ended advance '+str(len(cases)),{'current_entry_id':QUEUE[index]['id'],'reported_entry_id':QUEUE[index]['id'],
                 'repeat_mode':repeat,'shuffled':shuffled},fields={'state':'ended','position':120})
for continuation in (None,{},[],False,0,'',{'expires_at':NOW.timestamp()+60}):
    for state in ('blocked','error','loading'):
        add('report','autodj error '+str(len(cases)),{'auto_dj':{'enabled':True,'continuation':continuation}},fields={'state':state,'error':'unknown'})
add('report','autodj ended wait',{'current_entry_id':QUEUE[2]['id'],'reported_entry_id':QUEUE[2]['id'],'auto_dj':{'enabled':True}},fields={'state':'ended','position':120})
add('report','empty stopped',{'queue':[],'current_entry_id':None,'reported_entry_id':None,'desired_state':'stopped'},fields={'state':'stopped','entry_id':None,'position':0})
for changes in ({},{'reported_revision':10},{'reported_entry_id':None},{'current_entry_id':None},{'output_id':None}, {'auto_dj':{'enabled':True,'continuation':{'expires_at':123}}}):
    add('recover','recovery '+str(len(cases)),changes)

path=Path(__file__).resolve().parents[1]/'playback_output_fixture.json'
path.write_text(json.dumps(cases,ensure_ascii=True,separators=(',',':'),allow_nan=False)+'\n',encoding='utf-8')
print(json.dumps({'cases':len(cases),'valid':sum(case['valid'] for case in cases),'events':sum(len(case['events']) for case in cases)}))
