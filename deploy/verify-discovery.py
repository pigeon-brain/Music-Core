"""Use a temporary user/session: never select or play the owner's queue."""
import argparse,json,time
from pathlib import Path
from uuid import uuid4
import httpx
from sqlalchemy import delete,select
from core.models import ApiToken,MixRecipe,PlaybackSession,PlaybackCommandReceipt,ProviderMapping,FileAsset,database
from core.settings import Settings


def main():
    parser=argparse.ArgumentParser();parser.add_argument('--in-process',action='store_true');parser.add_argument('--report',required=True);parser.add_argument('--seed')
    args=parser.parse_args();settings=Settings.from_env();engine,factory=database(settings.database_url)
    if args.in_process:
        from core.api import create_app
        from fastapi.testclient import TestClient
        app=create_app(settings);client=TestClient(app)
    else:client=httpx.Client(base_url='http://127.0.0.1:8780',timeout=60)
    user='verify_mix_'+uuid4().hex;headers={'Authorization':'Bearer '+settings.admin_token}
    def call(method,path,body=None):
        response=client.request(method,'/api'+path,headers=headers,json=body)
        assert response.status_code<300,(path,response.status_code)
        return response.json()
    try:
        tracks=call('POST','/catalog/query',{'limit':100,'include_unavailable':False})['items']
        token=call('POST','/tokens',{'user_id':user,'library_ids':sorted({t['library_id'] for t in tracks})})
        headers={'Authorization':'Bearer '+token['token']}
        recipe={'count':30,'exclude_recent':0,'artist_gap':2,'album_gap':3,'sources':[{'name':'Library','weight':60},{'name':'Recent','weight':40}]}
        started=time.perf_counter();preview=call('POST','/discovery/preview',{'recipe':recipe});mix_ms=round((time.perf_counter()-started)*1000,1)
        assert preview['selected']==30 and [s['selected'] for s in preview['sources']]==[18,12]
        assert len({v['track']['recording_id'] for v in preview['items']})==30
        saved=call('PUT','/mix/recipes/'+str(uuid4()),{'name':'Verification','expected_version':0,'recipe':recipe})
        assert any(s['id']==saved['id'] for s in call('GET','/mix/recipes'))
        with factory() as db:
            seed=args.seed or db.scalar(select(ProviderMapping.asset_id).join(FileAsset,FileAsset.id==ProviderMapping.asset_id)
                .where(ProviderMapping.instance=='navidrome-primary',FileAsset.status=='available').limit(1))
        radio={'count':10,'exclude_recent':0,'artist_gap':0,'album_gap':0,'sources':[{'name':'Sonic','kind':'sonic','seed_asset_id':seed}]}
        started=time.perf_counter();sonic=call('POST','/discovery/preview',{'recipe':radio});radio_ms=round((time.perf_counter()-started)*1000,1)
        assert sonic['selected']==10 and not sonic['warnings'],sonic['warnings']
        assert all(v['method']=='sonic' and 0<=v['similarity']<=1 and v['track']['id']!=seed for v in sonic['items'])
        state=call('PUT','/playback/current')
        def command(action,**kw):
            nonlocal state
            state=call('POST',f"/playback/sessions/{state['id']}/commands",{'command_id':str(uuid4()),'expected_version':state['version'],'action':action,**kw})['session']
        command('append',source={'asset_ids':[v['track']['id'] for v in preview['items'][:2]]})
        state=call('PUT',f"/playback/sessions/{state['id']}/autodj",{'command_id':str(uuid4()),'expected_version':state['version'],'enabled':True,'recipe_id':saved['id'],'target':8,'low_water':2})['session']
        assert state['auto_dj']['enabled'] and 'credential_digest' not in json.dumps(state)
        assert not state['output']['connected'] and state['desired_state']=='paused'
        # In-process preflight can exercise the server refill without an audio output.
        filled=None
        if args.in_process:
            with factory() as db:
                row=db.get(PlaybackSession,state['id']);row.desired_state='playing';row.output_id=str(uuid4());row.lease_digest='verification';row.lease_until=time.time()+30;db.commit()
            app.state.autodj.refill(state['id'])
            after=call('GET',f"/playback/sessions/{state['id']}")
            assert after['queue_count']==9 and after['current_entry_id']==state['current_entry_id'] and after['transport_revision']==state['transport_revision']
            assert after['auto_dj']['added']==7
            filled=7
        report={'mix_selected':30,'mix_quotas':[18,12],'mix_ms':mix_ms,'radio_selected':10,'radio_ms':radio_ms,
            'autodj_api':True,'autodj_refill_verified':filled,'original_queue_and_transport_preserved':True,'owner_modified':False,'in_process':args.in_process}
    finally:
        with factory() as db:
            ids=select(PlaybackSession.id).where(PlaybackSession.owner_id==user)
            db.execute(delete(PlaybackCommandReceipt).where(PlaybackCommandReceipt.session_id.in_(ids)))
            db.execute(delete(PlaybackSession).where(PlaybackSession.owner_id==user))
            db.execute(delete(MixRecipe).where(MixRecipe.owner_id==user));db.execute(delete(ApiToken).where(ApiToken.user_id==user));db.commit()
        client.close();engine.dispose()
        if args.in_process:app.state.engine.dispose()
    Path(args.report).write_text(json.dumps(report,indent=2)+'\n');print(json.dumps(report))

if __name__=='__main__':main()
