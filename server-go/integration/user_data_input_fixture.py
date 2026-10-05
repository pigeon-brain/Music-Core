"""Golden input/normalization from Python models; no server or database writes."""
from datetime import timezone
import json
from pathlib import Path
from pydantic import ValidationError
from core.api import TagsInput,HistoryInput,OfflineHistoryInput
from core.catalog_index import normalized_texts

cases=[]
def add(kind,body):
    try:
        model={'tags':TagsInput,'history':HistoryInput,'offline':OfflineHistoryInput}[kind].model_validate(body)
        value=model.model_dump(mode='json')
        if kind!='tags':value['played_at']=model.played_at.astimezone(timezone.utc).isoformat()
        cases.append(dict(kind=kind,input=body,valid=True,normalized=value,
            texts=normalized_texts(model.values,True) if kind=='tags' else None))
    except ValidationError:cases.append(dict(kind=kind,input=body,valid=False))

for value in ({},{'mood':[' Calm ','Straße','ＦＦＩ','İ','Σς','初音ミク','한글']},{'empty':[]},
    {'Ⅻ_연주-1':['Ⅻ','🎵']},{'a':['x'*200]}, {'a':['x'*201]}, {'a':['\u001c']},
    {'a':[' ']},{'a':[2]},{'a':None},{'a':'x'},{'a.b':['x']},{'a'+'x'*64:['x']},
    {'e\u0301':['x']},{'a':['x']*51},{str(i):['v'] for i in range(51)}):
    add('tags',{'values':value,'expected_version':'2.0'})
for version in (False,0,7,-1,1.5,None):add('tags',{'values':{},'expected_version':version})
base=dict(event_id='{12345678-1234-5678-ABCD-1234567890AB}',asset_id='synthetic',source='core-browser-endpoint',
    session_id='test',played_at='2020-02-03T09:04:05.123456789+09:00',listened_seconds=30)
for kind in ('history','offline'):
    body={**base,**({'user_id':'synthetic-user','source':'android-offline-v2'} if kind=='offline' else {})}
    add(kind,body)
    for stamp in ('2020-02-03T00:04:05Z','2020-02-02T19:04:05-05:00','2020-02-03T00:04:05.000001Z',
                  '2020-01-01','2020-02-03T00:04:05','9999-01-01T00:00:00Z'):
        add(kind,{**body,'played_at':stamp})
    for seconds in (True,False,' 3.5 ',.125,86400,86401,0,-1,'NaN',None):add(kind,{**body,'listened_seconds':seconds})
    for change in ({'event_id':'bad'},{'session_id':''},{'source':''},{'extra':True}):add(kind,{**body,**change})
    add(kind,{k:v for k,v in body.items() if k!='source'})
Path('server-go/user_data_input_fixture.json').write_text(json.dumps(cases,ensure_ascii=False,indent=2)+'\n',encoding='utf-8')
