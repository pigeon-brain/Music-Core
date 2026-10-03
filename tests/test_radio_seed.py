from uuid import uuid4

import pytest
from sqlalchemy import delete
from core.models import MixRecipe,PlaybackSession,PlaybackCommandReceipt,ProviderMapping
from core.playback import _hash
from test_autodj import setup,enable
from test_playback import changed


def radio(environment,sources=None):
    client,tracks,app,_,state=setup(environment)
    with app.state.factory() as db:
        for i,t in enumerate(tracks):db.add(ProviderMapping(instance='navidrome-primary',external_id=str(i),asset_id=t['id']))
        db.commit()
    calls=[]
    class Provider:
        def sonic_candidates(self,seed,limit,**kwargs):
            calls.append(seed)
            return [{'external_id':str(i),'similarity':1-i/100} for i in range(len(tracks))]
    app.state.discovery.provider=lambda:Provider()
    recipe=client.put('/api/mix/recipes/'+str(uuid4()),json={'name':'Radio','expected_version':0,
        'recipe':{'count':10,'exclude_recent':0,'sources':sources or [
            {'name':'Sonic','kind':'sonic','seed_asset_id':tracks[-1]['id']}]}}).json()
    return client,tracks,app,recipe,state,calls


@pytest.mark.parametrize('mode,index',[('fixed',19),('current',0),('queue_tail',1)])
def test_seed_resolves_each_refill_without_mutating_recipe_or_transport(environment,mode,index):
    client,tracks,app,recipe,state,calls=radio(environment)
    state,path,body=enable(client,state,recipe,sonic_seed_mode=mode)
    assert client.put(path,json=body).json()['duplicate']
    app.state.autodj.refill(state['id'])
    after=client.get(f"/api/playback/sessions/{state['id']}").json()
    assert calls==[str(index)] and after['queue_count']==7
    assert after['auto_dj']['sonic_seed_mode']==mode
    if mode=='fixed':assert after['auto_dj']['last_seed'] is None
    else:assert after['auto_dj']['last_seed']=={'asset_id':tracks[index]['id'],'title':tracks[index]['metadata']['title']}
    assert after['queue'][:2]==state['queue']
    for name in ('current_entry_id','transport_revision','seek_revision','playback_id','output'):
        assert after[name]==state[name]
    for entry in after['queue'][2:]:
        assert entry['origin']['seed_asset_id']==tracks[index]['id'] and entry['origin']['seed_mode']==mode
    with app.state.factory() as db:
        row=db.get(PlaybackSession,state['id'])
        assert row.auto_dj['recipe']==recipe['recipe']
        assert db.get(MixRecipe,recipe['id']).config==recipe['recipe']
    selected=after['queue'][-1];state=changed(client,after,'select',entry_id=selected['id'])
    next_seed=19 if mode=='fixed' else next(i for i,t in enumerate(tracks) if t['id']==selected['asset_id'])
    app.state.autodj.refill(state['id'])
    after=client.get(f"/api/playback/sessions/{state['id']}").json()
    assert calls==[str(index),str(next_seed)] and after['queue_count']==13
    assert len({q['track']['id'] for q in after['queue']})==13
    app.state.playback.recover(app.state.factory)
    restored=client.get(f"/api/playback/sessions/{state['id']}").json()
    assert restored['auto_dj']==after['auto_dj'] and restored['desired_state']=='paused'


def test_dynamic_sources_share_provider_request_and_preserve_weighted_filters(environment):
    client,tracks,app,recipe,state,calls=radio(environment)
    sources=[{'name':genre,'kind':'sonic','weight':1,'seed_asset_id':tracks[-1-i]['id'],
        'rule':{'kind':'condition','field':'genre','op':'eq','value':genre}} for i,genre in enumerate(('Jazz','Rock'))]
    sources.append({'name':'Library','kind':'library','weight':1})
    recipe=client.put('/api/mix/recipes/'+recipe['id'],json={'name':'Mixed','expected_version':1,
        'recipe':{'count':10,'exclude_recent':0,'sources':sources}}).json()
    state,_,_=enable(client,state,recipe,sonic_seed_mode='queue_tail')
    app.state.autodj.refill(state['id'])
    after=client.get(f"/api/playback/sessions/{state['id']}").json();added=after['queue'][2:]
    assert calls==['1'] and len(added)==5
    assert [sum(q['origin']['reason']==name for q in added) for name in ('Jazz','Rock','Library')]==[2,2,1]
    for q in added:
        if q['origin']['method']=='sonic':assert q['origin']['reason'] in q['track']['metadata']['genre']
        else:assert q['origin']['seed_asset_id'] is None and q['origin']['seed_mode'] is None


def test_current_seed_change_during_provider_request_discards_candidate_batch(environment):
    client,tracks,app,recipe,state,calls=radio(environment)
    state,_,_=enable(client,state,recipe,sonic_seed_mode='current')
    provider=app.state.discovery.provider()
    class Delayed:
        def sonic_candidates(self,*args,**kwargs):
            result=provider.sonic_candidates(*args,**kwargs)
            changed(client,state,'next')
            return result
    app.state.discovery.provider=lambda:Delayed()
    app.state.autodj.refill(state['id'])
    after=client.get(f"/api/playback/sessions/{state['id']}").json()
    assert calls==['0'] and after['current']['asset_id']==tracks[1]['id']
    assert after['queue_count']==2 and after['auto_dj']['added']==0 and after['auto_dj']['last_seed'] is None


def test_unmapped_dynamic_seed_has_visible_shortfall_without_fallback(environment):
    client,tracks,app,recipe,state,calls=radio(environment)
    with app.state.factory() as db:
        db.execute(delete(ProviderMapping).where(ProviderMapping.instance=='navidrome-primary',ProviderMapping.external_id=='1'));db.commit()
    state,_,_=enable(client,state,recipe,sonic_seed_mode='queue_tail')
    app.state.autodj.refill(state['id'])
    after=client.get(f"/api/playback/sessions/{state['id']}").json()
    assert not calls and after['queue']==state['queue'] and after['auto_dj']['enabled']
    assert 'Navidrome' in after['auto_dj']['message'] and after['auto_dj']['last_seed'] is None


def test_default_receipts_remain_compatible_and_mode_is_part_of_command_identity(environment):
    from core.autodj import Configure
    client,tracks,app,recipe,state,calls=radio(environment)
    state,path,body=enable(client,state,recipe)
    old=Configure.model_validate(body).model_dump(mode='json');old.pop('sonic_seed_mode')
    with app.state.factory() as db:
        saved=db.get(PlaybackCommandReceipt,(state['id'],body['command_id']))
        assert saved.request_hash==_hash({'action':'autodj','body':old})
        row=db.get(PlaybackSession,state['id']);config=dict(row.auto_dj);config.pop('sonic_seed_mode');config.pop('last_seed');row.auto_dj=config;db.commit()
    assert client.put(path,json=body).json()['duplicate']
    assert client.put(path,json={**body,'sonic_seed_mode':'current'}).status_code==409
    assert client.get(f"/api/playback/sessions/{state['id']}").json()['auto_dj']['sonic_seed_mode']=='fixed'
    app.state.autodj.refill(state['id']);assert calls==['19']


def test_seed_mode_requires_a_sonic_source_and_rejects_unknown_values(environment):
    client,tracks,app,recipe,state=setup(environment)
    body={'command_id':str(uuid4()),'expected_version':state['version'],'enabled':True,
        'recipe_id':recipe['id'],'sonic_seed_mode':'current'}
    path=f"/api/playback/sessions/{state['id']}/autodj"
    assert client.put(path,json=body).status_code==422
    assert client.put(path,json={**body,'sonic_seed_mode':'random'}).status_code==422
    assert client.get(f"/api/playback/sessions/{state['id']}").json()['version']==state['version']
