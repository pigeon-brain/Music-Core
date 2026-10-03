import pytest
from conftest import make_song
from core.models import FileAsset,CoreUserState,UserTags,ProviderUserState
from sqlalchemy import select


@pytest.mark.parametrize('sort',['title','artist','album','year','added_at'])
@pytest.mark.parametrize('descending',[False,True])
def test_light_page_matches_full_rule_path_with_unicode_and_preferences(environment,sort,descending):
    client,root,library,app=environment
    names=['Ａlpha','alpha','가나다','Éclair','éclair','Ｚebra','０１','02','']
    for i,name in enumerate(names):make_song(root/f'{i}.wav',title=name,artist=names[-i-1],album=name)
    client.post(f'/api/libraries/{library}/scan')
    with app.state.factory() as db:
        for i,asset in enumerate(db.scalars(select(FileAsset).order_by(FileAsset.relative_path))):
            asset.tags={**asset.tags,'year':2000+i%2 if i%3 else None}
            if i==0:asset.status='missing'
            rec=asset.release_track_id
            from core.models import ReleaseTrack
            rec=db.get(ReleaseTrack,rec).recording_id
            db.add(CoreUserState(user_id='owner',recording_id=rec,values={'favorite':bool(i%2),'rating':i%6}))
            db.add(UserTags(user_id='owner',recording_id=rec,values={'mood':['test']}))
            db.add(ProviderUserState(instance='navidrome-primary',user_id='owner',asset_id=asset.id,values={'navidrome_play_count':i}))
        db.commit()
    everything={'kind':'any','children':[{'kind':'condition','field':'year','op':'exists'},{'kind':'condition','field':'year','op':'missing'}]}
    body={'sort_by':sort,'descending':descending,'offset':2,'limit':3,'include_unavailable':False}
    fast=client.post('/api/catalog/query',json=body);slow=client.post('/api/catalog/query',json={**body,'rule':everything})
    assert fast.status_code==slow.status_code==200
    assert fast.json()==slow.json() and fast.json()['total']==8
    assert all(t['user_tags']=={'mood':['test']} for t in fast.json()['items'])
    assert client.post('/api/catalog/query',json={**body,'offset':100}).json()=={'total':8,'items':[]}
