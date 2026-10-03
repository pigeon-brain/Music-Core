from uuid import uuid4
from sqlalchemy import select
import pytest
from core.models import ApiToken
from test_discovery import collection
from test_playback import changed,claim


def setup(environment):
    client,tracks,app=collection(environment)
    app.state.autodj.stop()
    app.state.autodj.stopped.clear()  # Test fills explicitly, without a timing-dependent worker.
    recipe=client.put('/api/mix/recipes/'+str(uuid4()),json={'name':'Mix','expected_version':0,
        'recipe':{'count':10,'exclude_recent':0,'sources':[{'name':'Library'}]}}).json()
    state=client.put('/api/playback/current').json()
    state=changed(client,state,'replace',source={'asset_ids':[t['id'] for t in tracks[:2]]})
    state=claim(client,state)['session']
    return client,tracks,app,recipe,state


def enable(client,state,recipe,**extra):
    body={'command_id':str(uuid4()),'expected_version':state['version'],'enabled':True,
        'recipe_id':recipe['id'],'target':6,'low_water':2,**extra}
    path=f"/api/playback/sessions/{state['id']}/autodj"
    response=client.put(path,json=body)
    assert response.status_code==200,response.text
    return response.json()['session'],path,body


def test_refill_preserves_transport_queue_and_hides_credentials(environment):
    client,tracks,app,recipe,state=setup(environment)
    state,path,body=enable(client,state,recipe)
    assert 'credential_digest' not in str(state) and 'recipe' not in state['auto_dj']
    assert client.put(path,json=body).json()['duplicate']
    app.state.autodj.refill(state['id'])
    after=client.get(f"/api/playback/sessions/{state['id']}").json()
    assert after['queue_count']==7 and after['auto_dj']['added']==5
    assert after['queue'][:2]==state['queue']
    assert len({v['asset_id'] for v in after['queue']})==7
    for key in ['current_entry_id','transport_revision','seek_revision','playback_id','desired_state','output']:
        assert after[key]==state[key]
    app.state.autodj.refill(state['id'])
    assert client.get(f"/api/playback/sessions/{state['id']}").json()['version']==after['version']
    replaced=changed(client,after,'replace',source={'asset_ids':[tracks[-1]['id']]})
    assert not replaced['auto_dj']['enabled']


def test_refill_discards_result_if_queue_changes_during_discovery(environment):
    client,tracks,app,recipe,state=setup(environment)
    state,_,_=enable(client,state,recipe)
    preview=app.state.discovery.preview
    def competing(db,actor,body,**kwargs):
        result=preview(db,actor,body,**kwargs)
        changed(client,state,'append',source={'asset_ids':[tracks[-1]['id']]})
        return result
    app.state.discovery.preview=competing
    app.state.autodj.refill(state['id'])
    after=client.get(f"/api/playback/sessions/{state['id']}").json()
    assert after['queue_count']==3 and after['queue'][-1]['asset_id']==tracks[-1]['id']
    assert after['auto_dj']['added']==0


@pytest.mark.parametrize('during_preview',[False,True])
def test_revoked_token_disables_background_refill(environment,during_preview):
    client,tracks,app,_,_=setup(environment)
    token=client.post('/api/tokens',json={'user_id':'listener','library_ids':[environment[2]]}).json()['token']
    client.headers['Authorization']='Bearer '+token
    recipe=client.put('/api/mix/recipes/'+str(uuid4()),json={'name':'Private','expected_version':0,
        'recipe':{'exclude_recent':0,'sources':[{'name':'Library'}]}}).json()
    state=client.put('/api/playback/current').json()
    state=changed(client,state,'replace',source={'asset_ids':[tracks[0]['id']]})
    state=claim(client,state)['session']
    state,_,_=enable(client,state,recipe)
    def revoke():
        with app.state.factory() as db:
            row=db.scalar(select(ApiToken).where(ApiToken.user_id=='listener'));row.revoked=True;db.commit()
    if during_preview:
        original=app.state.discovery.preview
        def delayed(db,actor,body,**kwargs):
            result=original(db,actor,body,**kwargs);revoke();return result
        app.state.discovery.preview=delayed
    else:revoke()
    app.state.autodj.refill(state['id'])
    from core.models import PlaybackSession
    with app.state.factory() as db:
        row=db.get(PlaybackSession,state['id'])
        assert not row.auto_dj['enabled'] and len(row.queue)==1


def test_autodj_honors_queue_tail_diversity_and_pause(environment):
    client,tracks,app,recipe,state=setup(environment)
    state,_,_=enable(client,state,recipe)
    preview=app.state.discovery.preview
    def inspect(db,actor,body,**kwargs):
        assert str(body.recent_asset_ids[-1])==state['queue'][-1]['asset_id']
        assert kwargs['exclude_assets']==[v['asset_id'] for v in state['queue']]
        return preview(db,actor,body,**kwargs)
    app.state.discovery.preview=inspect
    app.state.autodj.refill(state['id'])
    after=client.get(f"/api/playback/sessions/{state['id']}").json()
    paused=changed(client,after,'pause')
    app.state.autodj.refill(state['id'])
    assert client.get(f"/api/playback/sessions/{state['id']}").json()['version']==paused['version']


def test_lease_expiry_during_provider_request_does_not_append(environment):
    from core.models import PlaybackSession
    client,tracks,app,recipe,state=setup(environment)
    state,_,_=enable(client,state,recipe)
    original=app.state.discovery.preview
    def delayed(db,actor,body,**kwargs):
        result=original(db,actor,body,**kwargs)
        with app.state.factory() as other:
            row=other.get(PlaybackSession,state['id']);row.lease_until=0;other.commit()
        return result
    app.state.discovery.preview=delayed
    app.state.autodj.refill(state['id'])
    after=client.get(f"/api/playback/sessions/{state['id']}").json()
    assert after['queue_count']==2 and after['auto_dj']['added']==0


def test_slow_recommendations_do_not_block_another_session(environment):
    import threading
    client,tracks,app,recipe,slow=setup(environment)
    slow,_,_=enable(client,slow,recipe)
    fast_recipe=client.put('/api/mix/recipes/'+str(uuid4()),json={'name':'Fast','expected_version':0,
        'recipe':{'exclude_recent':0,'sources':[{'name':'Fast'}]}}).json()
    fast=client.post('/api/playback/sessions',json={'id':str(uuid4()),'name':'Second session'}).json()
    fast=changed(client,fast,'replace',source={'asset_ids':[t['id'] for t in tracks[:2]]})
    fast=claim(client,fast)['session'];fast,_,_=enable(client,fast,fast_recipe)
    entered=threading.Event();release=threading.Event();finished=threading.Event()
    preview=app.state.discovery.preview;refill=app.state.autodj.refill
    def delayed(db,actor,body,**kwargs):
        if body.recipe.sources[0].name=='Library':
            entered.set();assert release.wait(10)
        return preview(db,actor,body,**kwargs)
    def observed(session_id):
        refill(session_id)
        if session_id==fast['id']:finished.set()
    app.state.discovery.preview=delayed;app.state.autodj.refill=observed
    app.state.autodj.start()
    try:
        assert entered.wait(6) and finished.wait(6)
        assert not release.is_set()
        after=client.get(f"/api/playback/sessions/{fast['id']}").json()
        assert after['queue_count']==7 and after['auto_dj']['added']==5
    finally:
        release.set();app.state.autodj.stop()
