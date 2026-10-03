import hashlib
import os

from core.models import FileAsset
from test_playback import setup, changed, claim


def ticket(client, owner):
    state=owner['session']
    return client.post(f"/api/playback/sessions/{state['id']}/output/ticket",json={
        'generation':state['output']['generation'],'lease_token':owner['lease_token']})


def test_cache_resources_are_originals_and_do_not_change_queue(environment):
    client, ids, state, app=setup(environment)
    state=changed(client,state,'replace',source={'asset_ids':[ids[0],ids[1],ids[1]]})
    owner=claim(client,state);before=client.get(f"/api/playback/sessions/{state['id']}").json()
    result=ticket(client,owner).json()
    assert len(result['cache_next'])==1
    for resource in [result['cache_current'],*result['cache_next']]:
        r=client.get(resource['content_url']);assert r.status_code==200
        assert len(r.content)==resource['bytes'] and hashlib.sha256(r.content).hexdigest()==resource['sha256']
        assert client.get(resource['content_url'],headers={'Authorization':''}).status_code==401
    stream=client.get(result['url'],headers={'Authorization':'','Range':'bytes=7-37'})
    assert stream.status_code==206
    assert stream.content==client.get(result['cache_current']['content_url']).content[7:38]
    after=client.get(f"/api/playback/sessions/{state['id']}").json()
    assert {k:v for k,v in after.items() if k!='server_time'}=={k:v for k,v in before.items() if k!='server_time'}


def test_repeat_policy_and_optional_missing_next(environment):
    client,ids,state,app=setup(environment)
    state=changed(client,state,'replace',source={'asset_ids':ids},start_index=1)
    owner=claim(client,state)
    assert ticket(client,owner).json()['cache_next']==[]
    state=changed(client,owner['session'],'repeat',repeat_mode='all')
    assert [r['asset_id'] for r in ticket(client,owner).json()['cache_next']]==[ids[0]]
    state=changed(client,state,'repeat',repeat_mode='one')
    assert ticket(client,owner).json()['cache_next']==[]
    state=changed(client,state,'repeat',repeat_mode='all')
    state=changed(client,state,'shuffle',shuffled=True)
    # Shuffled wrap is drawn on advance; never predict it with the old queue head.
    entries=state['queue'];state=changed(client,state,'select',entry_id=entries[-1]['id'])
    assert ticket(client,owner).json()['cache_next']==[]
    state=changed(client,state,'shuffle',shuffled=False)
    state=changed(client,state,'replace',source={'asset_ids':ids})
    with app.state.factory() as db:
        db.get(FileAsset,ids[1]).status='missing';db.commit()
    result=ticket(client,owner)
    assert result.status_code==200 and result.json()['cache_next']==[]


def test_audio_revision_binds_ticket_before_and_after_rescan(environment):
    client,ids,state,app=setup(environment)
    state=changed(client,state,'replace',source={'asset_ids':[ids[0]]});owner=claim(client,state)
    first=ticket(client,owner).json()
    with app.state.factory() as db:
        asset=db.get(FileAsset,ids[0]);path=environment[1]/asset.relative_path
    stat=path.stat();data=bytearray(path.read_bytes());data[-1]^=1;path.write_bytes(data)
    os.utime(path,ns=(stat.st_atime_ns,stat.st_mtime_ns+1_000_000))
    assert client.get(first['url']).status_code==409
    assert ticket(client,owner).status_code==409
    assert client.post(f'/api/libraries/{environment[2]}/scan').status_code==200
    current=ticket(client,owner).json()
    assert current['cache_current']['sha256']!=first['cache_current']['sha256']
    assert client.get(first['url']).status_code==409
    assert client.get(current['url']).content==bytes(data)
    assert client.get(first['cache_current']['content_url']).status_code==409


def test_cached_playback_still_requires_current_lease_and_permission(environment):
    client,ids,state,app=setup(environment)
    state=changed(client,state,'replace',source={'asset_ids':ids});owner=claim(client,state)
    first=ticket(client,owner).json()
    claim(client,owner['session'],takeover=True)
    assert ticket(client,owner).status_code==409
    assert client.get(first['url']).status_code==409
