import time
from uuid import uuid4
import httpx
import pytest
from core.providers import NavidromeAdapter
from core.models import ProviderMapping
from core.discovery import Recipe,choose
from test_discovery import collection


def test_failed_duplicate_seed_is_only_requested_once_and_library_still_fills(environment):
    client,tracks,app=collection(environment)
    with app.state.factory() as db:
        db.add(ProviderMapping(instance='navidrome-primary',external_id='seed',asset_id=tracks[0]['id']));db.commit()
    calls=[]
    class Failed:
        def sonic_candidates(self,*args,**kw):calls.append(kw['deadline']);raise ValueError('timeout')
    app.state.discovery.provider=lambda:Failed()
    seed={'kind':'sonic','seed_asset_id':tracks[0]['id'],'weight':1}
    response=client.post('/api/discovery/preview',json={'recipe':{'count':9,'exclude_recent':0,'sources':[
        {**seed,'name':'one'},{**seed,'name':'two'},{'name':'Library','weight':1}]}})
    data=response.json()
    assert response.status_code==200 and len(calls)==1
    assert data['selected']==3 and data['shortfall']==6 and len(data['warnings'])==2


def test_sonic_rejects_expired_cancelled_and_oversized_response():
    calls=[]
    def handler(request):calls.append(request);return httpx.Response(200,content=b' '* (8*1024*1024+1))
    adapter=NavidromeAdapter('https://provider.example','user','password',httpx.MockTransport(handler))
    with pytest.raises(ValueError):adapter.sonic_candidates('seed',deadline=time.monotonic()-1)
    with pytest.raises(ValueError):adapter.sonic_candidates('seed',cancelled=lambda:True)
    assert calls==[]
    with pytest.raises(ValueError,match='크기'):adapter.sonic_candidates('seed')
    assert len(calls)==1


def test_cached_extension_and_request_timeout_budget():
    requests=[]
    def handler(request):
        requests.append(request)
        value={'openSubsonicExtensions':[{'name':'sonicSimilarity','versions':[1]}]} if 'getOpenSubsonicExtensions' in request.url.path else {'sonicMatch':[]}
        return httpx.Response(200,json={'subsonic-response':{'status':'ok',**value}})
    adapter=NavidromeAdapter('https://provider.example','user','password',httpx.MockTransport(handler))
    deadline=time.monotonic()+1
    adapter.sonic_candidates('first',deadline=deadline);adapter.sonic_candidates('second',deadline=deadline)
    assert len(requests)==3
    assert all(0<r.extensions['timeout']['read']<=1 for r in requests)


def test_diversity_sliding_window_handles_collaborations_and_history():
    def item(id,artists,album):return {'track':{'id':id,'recording_id':id,'release_id':album,'metadata':{'artist':artists}}}
    a=item('a',['ONE','two'],'x');b=item('b',['three'],'y');c=item('c',['four'],'z');d=item('d',['one'],'w')
    recipe=Recipe.model_validate({'count':3,'artist_gap':2,'album_gap':2,'sources':[{'name':'Sonic','kind':'sonic','seed_asset_id':str(uuid4())}]})
    result=choose(recipe,[[d,b,c]],'fixed',history=[a['track']])
    assert [r['track']['id'] for r in result['items']]==['b','c','d']
