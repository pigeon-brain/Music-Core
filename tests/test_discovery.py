from uuid import uuid4
import httpx
from conftest import make_song
from core.discovery import Recipe,choose
from core.models import ProviderMapping
from core.providers import NavidromeAdapter


def collection(environment):
    client,root,library,app=environment
    for i in range(20):make_song(root/f'{i}.wav',title=f'Track {i:02d}',artist=f'Artist {i}',album=f'Album {i}',genre='Jazz' if i<12 else 'Rock')
    client.post(f'/api/libraries/{library}/scan')
    return client,client.post('/api/catalog/query',json={}).json()['items'],app


def test_mixer_exact_weights_and_deterministic_preview(environment):
    client,tracks,_=collection(environment)
    recipe={'count':10,'exclude_recent':0,'sources':[
        {'name':'Jazz','weight':60,'rule':{'kind':'condition','field':'genre','op':'eq','value':'Jazz'}},
        {'name':'Rock','weight':40,'rule':{'kind':'condition','field':'genre','op':'eq','value':'Rock'}}]}
    body={'recipe':recipe,'seed':str(uuid4())}
    result=client.post('/api/discovery/preview',json=body)
    assert result.status_code==200,result.text
    data=result.json()
    assert data['selected']==10 and data['shortfall']==0
    assert [s['selected'] for s in data['sources']]==[6,4]
    assert len({v['track']['recording_id'] for v in data['items']})==10
    assert client.post('/api/discovery/preview',json=body).json()==data


def test_diversity_never_silently_relaxes_and_deduplicates_recordings():
    recipe=Recipe.model_validate({'count':6,'artist_gap':2,'album_gap':2,'exclude_recent':0,'sources':[{'name':'all'}]})
    def item(asset,recording,artist,album):return {'track':{'id':asset,'recording_id':recording,'release_id':album,'metadata':{'artist':[artist]}},'similarity':None}
    pool=[item('a','a','same','one'),item('duplicate-a','a','same','one'),item('b','b','other','two'),item('c','c','same','three')]
    data=choose(recipe,[pool],'fixed')
    assert data['selected']==2 and data['shortfall']==4
    assert len({r['track']['recording_id'] for r in data['items']})==2
    assert len({r['track']['metadata']['artist'][0] for r in data['items']})==2


def test_recipe_conflicts_ownership_and_reference_permissions(environment):
    client,tracks,_=collection(environment)
    path='/api/mix/recipes/'+str(uuid4())
    body={'name':'Daily','expected_version':0,'recipe':{'sources':[{'name':'Library'}]}}
    created=client.put(path,json=body).json()
    assert created['version']==1 and client.put(path,json=body).json()==created
    assert client.put(path,json={**body,'name':'Different'}).status_code==409
    updated=client.put(path,json={**body,'name':'Updated','expected_version':1}).json()
    assert updated['version']==2
    assert client.delete(path+'?expected_version=1').status_code==409
    token=client.post('/api/tokens',json={'user_id':'other','library_ids':[]}).json()['token']
    auth={'Authorization':'Bearer '+token}
    assert client.get('/api/mix/recipes',headers=auth).json()==[]
    assert client.put(path,json={**body,'expected_version':2},headers=auth).status_code==404
    assert client.post('/api/discovery/preview',json={'recipe':{'sources':[{'name':'Radio','kind':'sonic','seed_asset_id':tracks[0]['id']}] }},headers=auth).status_code==404
    assert client.delete(path+'?expected_version=2').status_code==200


def test_sonic_mapping_filter_and_provider_failure_are_explicit(environment):
    client,tracks,app=collection(environment)
    with app.state.factory() as db:
        for i,track in enumerate(tracks[:4]):db.add(ProviderMapping(instance='navidrome-primary',external_id=str(i),asset_id=track['id']))
        db.commit()
    class Provider:
        def sonic_candidates(self,seed,limit,**kwargs):return [{'external_id':'0','similarity':1},{'external_id':'unknown','similarity':.99},{'external_id':'2','similarity':.9},{'external_id':'1','similarity':.8},{'external_id':'3','similarity':.7}]
    app.state.discovery.provider=lambda:Provider()
    body={'recipe':{'count':10,'exclude_recent':0,'sources':[{'name':'Radio','kind':'sonic','seed_asset_id':tracks[0]['id']}]},'seed':str(uuid4())}
    data=client.post('/api/discovery/preview',json=body).json()
    assert [v['track']['id'] for v in data['items']]==[tracks[i]['id'] for i in [2,1,3]]
    assert data['shortfall']==7 and all(v['method']=='sonic' for v in data['items'])
    class Failed:
        def sonic_candidates(self,*args,**kwargs):raise ValueError('provider failed')
    app.state.discovery.provider=lambda:Failed()
    failed=client.post('/api/discovery/preview',json=body).json()
    assert failed['selected']==0 and len(failed['warnings'])==1


def test_sonic_adapter_accepts_only_normalized_finite_scores():
    def handler(request):
        assert request.method=='POST' and not request.url.query
        rows=[{'entry':{'id':'ok'},'similarity':.9},{'entry':{'id':'wrong'},'similarity':1.1},
              {'entry':{'id':'bool'},'similarity':True},{'entry':{},'similarity':.2}]
        response={'openSubsonicExtensions':[{'name':'sonicSimilarity','versions':[1]}]} if 'getOpenSubsonicExtensions' in request.url.path else {'sonicMatch':rows}
        return httpx.Response(200,json={'subsonic-response':{'status':'ok',**response}})
    adapter=NavidromeAdapter('https://provider.example','user','test-password',httpx.MockTransport(handler))
    assert adapter.sonic_candidates('seed')==[{'external_id':'ok','similarity':.9}]


def test_analysis_status_reports_unsupported_only_to_admin(environment):
    client, _, library, _ = environment
    path = '/api/discovery/analysis-status'
    response = client.get(path)
    assert response.status_code == 200
    assert response.headers['cache-control'] == 'no-store'
    value = response.json()
    assert value.pop('checked_at')
    assert value == {'configured': False, 'provider': 'audiomuse', 'scope': 'engine',
                     'state': 'unavailable', 'reason': 'unsupported'}
    token = client.post('/api/tokens', json={'user_id': 'synthetic-reader', 'library_ids': [library]}).json()['token']
    assert client.get(path, headers={'Authorization': f'Bearer {token}'}).status_code == 403
    query = path + '?library_id=synthetic&asset_id=synthetic&server=synthetic'
    assert client.get(query, headers={'Authorization': ''}).status_code == 401
    assert client.get(query, headers={'Authorization': f'Bearer {token}'}).status_code == 403
    assert client.get(query).status_code == 422
