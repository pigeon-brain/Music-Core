"""Twenty single-song refills on an isolated user; no decoder or owner queue control."""
import argparse
import json
import time
from pathlib import Path
from uuid import uuid4

import httpx
from sqlalchemy import delete,select
from core.models import ApiToken,ListenEvent,MixRecipe,PlaybackCommandReceipt,PlaybackSession,database
from core.settings import Settings


def main():
    parser=argparse.ArgumentParser();parser.add_argument('--in-process',action='store_true');parser.add_argument('--report',required=True)
    args=parser.parse_args();settings=Settings.from_env();engine,factory=database(settings.database_url)
    if args.in_process:
        from fastapi.testclient import TestClient
        from core.api import create_app
        app=create_app(settings);client=TestClient(app)
    else:client=httpx.Client(base_url='http://127.0.0.1:8780',timeout=30)
    user='verify_mix_balance_'+uuid4().hex;headers={'Authorization':'Bearer '+settings.admin_token}
    def call(method,path,body=None):
        response=client.request(method,'/api'+path,headers=headers,json=body)
        assert response.status_code<300,(path,response.status_code)
        return response.json()
    try:
        tracks=call('POST','/catalog/query',{'limit':100,'include_unavailable':False})['items']
        assert len(tracks)>=22
        token=call('POST','/tokens',{'user_id':user,'library_ids':sorted({t['library_id'] for t in tracks})})
        headers={'Authorization':'Bearer '+token['token']}
        recipe=call('PUT','/mix/recipes/'+str(uuid4()),{'name':'Small refill verification','expected_version':0,
            'recipe':{'exclude_recent':0,'sources':[{'name':name,'weight':weight} for name,weight in zip('ABC',[80,15,5])]}})
        state=call('PUT','/playback/current');sid=state['id'];path=f'/playback/sessions/{sid}'
        def command(action,**values):
            nonlocal state
            state=call('POST',path+'/commands',{'command_id':str(uuid4()),'expected_version':state['version'],'action':action,**values})['session']
        command('replace',source={'asset_ids':[t['id'] for t in tracks[:2]]},play_when_ready=False)
        held=call('POST',path+'/output/claim',{'command_id':str(uuid4()),'expected_version':state['version'],
            'client_id':str(uuid4()),'label':'Verification without audio'});state=held['session']
        state=call('PUT',path+'/autodj',{'command_id':str(uuid4()),'expected_version':state['version'],
            'enabled':True,'recipe_id':recipe['id'],'target':2,'low_water':1})['session']
        command('play')
        initial_ids=[q['id'] for q in state['queue']];sequence=0;timings=[]
        for step in range(20):
            if step:command('next')
            before=state;started=time.perf_counter();deadline=time.monotonic()+15
            if args.in_process:
                if step==10:
                    from core.autodj import AutoDJ
                    old=app.state.autodj;app.state.autodj=AutoDJ(old.factory,old.playback,old.discovery,old.resolve_actor)
                app.state.autodj.refill(sid)
            while True:
                # This is a synthetic connected output; it reports loading, never PCM playback.
                sequence+=1
                reply=call('POST',path+'/output/report',{'generation':held['session']['output']['generation'],
                    'lease_token':held['lease_token'],'sequence':sequence,'transport_revision':state['transport_revision'],
                    'entry_id':state['current_entry_id'],'state':'loading','position':0})
                state=reply['session']
                if state['auto_dj']['added']==step+1:break
                assert time.monotonic()<deadline,'Refill did not arrive within 15 seconds'
                time.sleep(.2)
            timings.append(round((time.perf_counter()-started)*1000,1))
            assert state['queue_count']==step+3
            assert state['current_entry_id']==before['current_entry_id'] and state['transport_revision']==before['transport_revision']
            assert state['auto_dj']['distribution']['added']==step+1
        assert [s['added'] for s in state['auto_dj']['distribution']['sources']]==[16,3,1]
        assert [q['id'] for q in state['queue'][:2]]==initial_ids and len({q['asset_id'] for q in state['queue']})==22
        assert [sum(q['origin']['source_index']==i for q in state['queue'][2:]) for i in range(3)]==[16,3,1]
        command('pause')
        report=dict(in_process=args.in_process,single_song_refills=20,weights=[80,15,5],source_counts=[16,3,1],
            refill_ms=timings,worker_recreated_after_ten=args.in_process,background_worker_verified=not args.in_process,
            initial_queue_preserved=True,transport_unchanged_by_refills=True,duplicate_assets=0,
            owner_modified=False,audio_played=False,hardware_output_verified=False)
    finally:
        with factory() as db:
            ids=select(PlaybackSession.id).where(PlaybackSession.owner_id==user)
            db.execute(delete(PlaybackCommandReceipt).where(PlaybackCommandReceipt.session_id.in_(ids)))
            db.execute(delete(PlaybackSession).where(PlaybackSession.owner_id==user))
            db.execute(delete(ListenEvent).where(ListenEvent.user_id==user))
            db.execute(delete(MixRecipe).where(MixRecipe.owner_id==user))
            db.execute(delete(ApiToken).where(ApiToken.user_id==user));db.commit()
        client.close();engine.dispose()
        if args.in_process:app.state.engine.dispose()
    Path(args.report).write_text(json.dumps(report,indent=2)+'\n',encoding='utf-8');print(json.dumps(report))


if __name__=='__main__':main()
