"""Regression: repeated small AutoDJ refills must not starve a low-weight source."""
from concurrent.futures import ThreadPoolExecutor
from threading import Barrier
from uuid import uuid4

import pytest

from core.autodj import AutoDJ
from core.discovery import Recipe,choose
from core.mix_balance import continuing_targets
from core.models import PlaybackSession,ProviderMapping
from test_autodj import setup,enable
from test_playback import changed,claim


def test_deployment_verifier_runs_twenty_real_refills_and_cleans_its_user(environment,monkeypatch,tmp_path):
    import importlib.util
    import sys
    from pathlib import Path
    from sqlalchemy import select
    from conftest import make_song
    from core.models import ApiToken,MixRecipe,PlaybackCommandReceipt
    from core.settings import Settings
    client,root,library,app=environment
    for i in range(30):make_song(root/f'{i}.wav',title=f'Verifier {i}',artist=f'Artist {i}')
    client.post(f'/api/libraries/{library}/scan')
    spec=importlib.util.spec_from_file_location('verify_balance',Path(__file__).parents[1]/'deploy/verify-mix-balance.py')
    module=importlib.util.module_from_spec(spec);spec.loader.exec_module(module)
    monkeypatch.setattr(module.Settings,'from_env',lambda:Settings(str(app.state.engine.url),'owner-secret-token-for-tests',[root]))
    monkeypatch.setattr(sys,'argv',['verify','--in-process','--report',str(tmp_path/'report.json')])
    module.main()
    with app.state.factory() as db:
        for model in [ApiToken,MixRecipe,PlaybackCommandReceipt,PlaybackSession]:assert not list(db.scalars(select(model)))


@pytest.mark.parametrize('weights,groups', [([80,15,5],[1]*1000),([80,15,5],[2]*500),([80,15,5],[1,7,2,30,60]*10),([1000,1,1],[1]*1002),([1]*16,[1]*160)])
def test_small_and_varying_refills_retain_long_run_ratios(weights,groups):
    selected=[0]*len(weights)
    for count in groups:
        targets=continuing_targets(weights,count,selected)
        assert sum(targets)==count and min(targets)>=0
        selected=[old+added for old,added in zip(selected,targets)]
    assert selected==[sum(groups)*w//sum(weights) for w in weights]


def test_completed_allocation_does_not_depend_on_refill_boundaries_or_large_counters():
    weights=[17,3,1]
    one=continuing_targets(weights,101,[0,0,0]);split=[0,0,0]
    for n in [1,2,8,5,50,35]:split=[a+b for a,b in zip(split,continuing_targets(weights,n,split))]
    assert split==one
    huge=[w*10**16 for w in weights]
    assert continuing_targets(weights,101,huge)==one


def test_shortfall_retains_source_debt_and_never_relaxes_diversity_or_counts_failed_attempts():
    recipe=Recipe.model_validate({'count':2,'artist_gap':2,'sources':[{'name':'A','weight':1},{'name':'B','weight':1}]})
    def item(name):return {'track':{'id':name,'recording_id':name,'release_id':name,'metadata':{'artist':[name]}},'method':'library'}
    targets=continuing_targets([1,1],2,[0,0]);pools=[[item('a'),item('b')],[]]
    result=choose(recipe,pools,'seed',source_targets=targets)
    assert result['selected']==1 and result['shortfall']==1
    counts=[s['selected'] for s in result['sources']];assert counts==[1,0]
    single=recipe.model_copy(update={'count':1})
    for _ in range(5):
        targets=continuing_targets([1,1],1,counts);assert targets==[0,1]
        assert choose(single,pools,'seed',source_targets=targets)['selected']==0
    result=choose(single,[[],[item('c')]],'seed',source_targets=targets)
    assert result['selected']==1 and result['items'][0]['source_index']==1
    # Even a due source cannot replay a recording or break the artist window.
    assert choose(single,[[],[item('c')]],'seed',excluded_recordings=['c'],source_targets=targets)['selected']==0
    assert choose(single,[[],[item('c')]],'seed',history=[item('c')['track']],source_targets=targets)['selected']==0


def small_session(environment):
    client,tracks,app,_,state=setup(environment)
    recipe=client.put('/api/mix/recipes/'+str(uuid4()),json={'name':'80-15-5','expected_version':0,
        'recipe':{'exclude_recent':0,'sources':[{'name':name,'weight':weight} for name,weight in zip('ABC',[80,15,5])]}}).json()
    state,path,body=enable(client,state,recipe,target=2,low_water=1)
    return client,tracks,app,recipe,state,path,body


def test_actual_queue_commits_one_at_a_time_and_preserves_distribution_across_recovery(environment):
    client,_,app,recipe,state,path,body=small_session(environment)
    original=list(state['queue']);sid=state['id']
    for step in range(10):
        if step:
            state=changed(client,state,'next')
        if step==5:
            old=app.state.autodj
            app.state.playback.recover(app.state.factory)
            recovered=client.get(f'/api/playback/sessions/{sid}').json()
            assert recovered['auto_dj']['distribution']==state['auto_dj']['distribution']
            state=claim(client,recovered,takeover=True)['session'];state=changed(client,state,'play')
            app.state.autodj=AutoDJ(old.factory,old.playback,old.discovery,old.resolve_actor)
        app.state.autodj.refill(sid)
        after=client.get(f'/api/playback/sessions/{sid}').json()
        assert after['queue_count']==state['queue_count']+1
        assert after['current_entry_id']==state['current_entry_id']
        assert after['transport_revision']==state['transport_revision']
        assert after['auto_dj']['distribution']['added']==step+1
        state=after
    assert state['queue'][:2]==original
    assert [s['added'] for s in state['auto_dj']['distribution']['sources']]==[8,1,1]
    assert len({q['asset_id'] for q in state['queue']})==12
    assert [sum(q.get('origin',{}).get('source_index')==i for q in state['queue'][2:]) for i in range(3)]==[8,1,1]
    assert client.put(path,json=body).json()['session']['auto_dj']['distribution']==state['auto_dj']['distribution']
    # Explicitly activating a recipe again starts a new allocation period.
    reset,_,_=enable(client,state,recipe,target=2,low_water=1)
    assert reset['auto_dj']['distribution']['added']==0


@pytest.mark.parametrize('interrupt',['queue','lease','concurrent'])
def test_discarded_refill_does_not_advance_persistent_allocation(environment,interrupt):
    client,tracks,app,_,state,_,_=small_session(environment)
    preview=app.state.discovery.preview;barrier=Barrier(2)
    def delayed(db,actor,body,**kwargs):
        result=preview(db,actor,body,**kwargs)
        if interrupt=='queue':changed(client,state,'append',source={'asset_ids':[tracks[-1]['id']]})
        elif interrupt=='lease':
            with app.state.factory() as other:
                row=other.get(PlaybackSession,state['id']);row.lease_until=0;other.commit()
        else:barrier.wait(timeout=10)
        return result
    app.state.discovery.preview=delayed
    if interrupt=='concurrent':
        with ThreadPoolExecutor(2) as pool:list(pool.map(lambda _:app.state.autodj.refill(state['id']),range(2)))
    else:app.state.autodj.refill(state['id'])
    after=client.get(f"/api/playback/sessions/{state['id']}").json()
    expected=1 if interrupt=='concurrent' else 0
    assert after['auto_dj']['distribution']['added']==expected
    assert after['auto_dj']['added']==expected


def test_legacy_session_starts_counting_without_rewriting_old_queue_or_added_total(environment):
    client,_,app,_,state,_,_=small_session(environment)
    with app.state.factory() as db:
        row=db.get(PlaybackSession,state['id']);config=dict(row.auto_dj);config.pop('distribution');config['added']=300;row.auto_dj=config;db.commit()
    app.state.autodj.refill(state['id'])
    after=client.get(f"/api/playback/sessions/{state['id']}").json()
    assert after['queue'][:2]==state['queue'] and after['auto_dj']['added']==301
    assert after['auto_dj']['distribution']['added']==1


def test_zero_share_does_not_contact_sonic_provider(environment):
    client,tracks,app,_,state,_,_=small_session(environment)
    recipe=client.put('/api/mix/recipes/'+str(uuid4()),json={'name':'Mostly library','expected_version':0,
        'recipe':{'exclude_recent':0,'sources':[{'name':'Library','weight':999},
            {'name':'Sonic','weight':1,'kind':'sonic','seed_asset_id':tracks[-1]['id']}]}}).json()
    state,_,_=enable(client,state,recipe,target=2,low_water=1)
    with app.state.factory() as db:
        db.add(ProviderMapping(instance='navidrome-primary',external_id='balance-seed',asset_id=tracks[-1]['id']));db.commit()
    app.state.discovery.provider=lambda:pytest.fail('Zero share contacted provider')
    app.state.autodj.refill(state['id'])
    after=client.get(f"/api/playback/sessions/{state['id']}").json()
    assert after['queue_count']==3 and [s['added'] for s in after['auto_dj']['distribution']['sources']]==[1,0]
