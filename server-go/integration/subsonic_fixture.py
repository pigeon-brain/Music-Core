"""Execute Python's actual OpenSubsonic dispatcher on a synthetic token store."""
import hashlib
import json
import sys
from contextlib import contextmanager
from pathlib import Path
from types import SimpleNamespace
from urllib.parse import urlencode
from fastapi import FastAPI
from fastapi.testclient import TestClient

sys.path.insert(0,str(Path(__file__).resolve().parents[2]))
from core.subsonic import install_routes
from core.models import ApiToken

admin='synthetic-source-playlist-admin-token'
reader='synthetic-source-playlist-reader-token'
library='00000000-0000-4000-8000-000000000101'
class Store:
    def scalar(self,statement):
        digest=statement.compile().params['digest_1']
        return ApiToken(user_id='synthetic-reader',digest=digest,library_ids=[library],revoked=False) if digest==hashlib.sha256(reader.encode()).hexdigest() else None
@contextmanager
def factory():yield Store()
app=FastAPI()
install_routes(app,SimpleNamespace(admin_token=admin),factory,None,None,lambda db,actor:[library],None,None,None,None)
client=TestClient(app)
cases=[]
def add(name,endpoint='ping',method='GET',params=None,query=None,content_type=None,body=None):
    params={} if params is None else params
    query={} if query is None else query
    if method=='POST':
        query={'f':'json',**query}
        body=urlencode(params,doseq=True) if body is None else body
        content_type=content_type or 'application/x-www-form-urlencoded'
        response=client.post('/rest/'+endpoint+'.view?'+urlencode(query,doseq=True),content=body,headers={'Content-Type':content_type})
    else:
        query={'f':'json',**query,**params}
        response=client.get('/rest/'+endpoint+'.view?'+urlencode(query,doseq=True))
    cases.append(dict(name=name,endpoint=endpoint,method=method,params=params,query=query,content_type=content_type,body=body,expected=response.json()))

add('extensions unauthenticated','getOpenSubsonicExtensions')
add('missing credentials')
add('API key owner',params={'apiKey':admin})
add('API key delegated',params={'apiKey':reader})
add('API key incorrect',params={'apiKey':'synthetic-invalid'})
add('API key with username prohibited',params={'apiKey':reader,'u':'synthetic-reader'})
add('API key with empty legacy prohibited',params={'apiKey':reader,'p':''})
add('legacy owner',params={'u':'owner','p':admin})
add('legacy delegated',params={'u':'synthetic-reader','p':reader})
add('legacy wrong username',params={'u':'owner','p':reader})
add('legacy hex',params={'u':'synthetic-reader','p':'enc:'+reader.encode().hex()})
add('legacy invalid hex',params={'u':'synthetic-reader','p':'enc:xx'})
add('legacy invalid UTF8',params={'u':'synthetic-reader','p':'enc:ff'})
salt='synthetic-salt';token=hashlib.md5((admin+salt).encode()).hexdigest()
add('MD5 owner',params={'u':'owner','s':salt,'t':token})
add('MD5 other username refused',params={'u':'synthetic-reader','s':salt,'t':token})
add('MD5 no salt',params={'u':'owner','t':token})
add('mixed legacy and MD5',params={'u':'owner','p':admin,'t':token,'s':salt})
add('form last duplicate wins',method='POST',params={'p':reader,'u':'synthetic-reader'},query={'p':'invalid','u':'invalid'})
add('form format from body',method='POST',params={'apiKey':reader,'f':'json'})
add('form wrong content type',method='POST',params={'apiKey':reader},content_type='application/json',body='{}')
add('library denied',params={'apiKey':reader,'musicFolderId':'00000000-0000-4000-8000-000000000999'})
add('tokenInfo delegated','tokenInfo',params={'apiKey':reader})
add('user roles delegated','getUser',params={'apiKey':reader})
add('unknown endpoint','syntheticUnknown',params={'apiKey':reader})
root=Path(__file__).resolve().parents[1]
root.joinpath('subsonic_auth_fixture.json').write_text(json.dumps(cases,ensure_ascii=False,indent=2)+'\n',encoding='utf-8')
from datetime import datetime,timezone
from uuid import uuid5,NAMESPACE_URL
times=[]
for value in [0,1,-1,946684800000,946684800001,946684800999,1700000000123,1700000000999]:
    stamp=datetime.fromtimestamp(value/1000,timezone.utc).isoformat()
    key=f'musiccore:subsonic:synthetic-reader:synthetic-client:00000000-0000-4000-8000-000000000102:{stamp}'
    times.append(dict(milliseconds=value,stamp=stamp,event_id=str(uuid5(NAMESPACE_URL,key))))
root.joinpath('subsonic_scrobble_fixture.json').write_text(json.dumps(times,indent=2)+'\n',encoding='utf-8')
print(f'Generated {len(cases)} actual Python auth/envelope contracts and {len(times)} timestamp/UUIDv5 keys')
