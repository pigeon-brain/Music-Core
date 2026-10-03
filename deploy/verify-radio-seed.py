"""Check real AudioMuse-backed refill on isolated sessions; never use an owner's output."""
import argparse,json,time
from pathlib import Path
from uuid import uuid4
import httpx
from sqlalchemy import delete,select
from core.models import ApiToken,MixRecipe,PlaybackSession,PlaybackCommandReceipt,database
from core.settings import Settings


def main():
    parser=argparse.ArgumentParser();parser.add_argument('--in-process',action='store_true');parser.add_argument('--report',required=True)
    parser.add_argument('--seed',default='7b19bb06-2035-494f-b7ef-25eca7bcca2a')
    args=parser.parse_args();settings=Settings.from_env();engine,factory=database(settings.database_url)
    if args.in_process:
        from core.api import create_app
        from fastapi.testclient import TestClient
        app=create_app(settings);client=TestClient(app)
    else:client=httpx.Client(base_url='http://127.0.0.1:8780',timeout=45)
    user='verify_radio_'+uuid4().hex;headers={'Authorization':'Bearer '+settings.admin_token}
    def call(method,path,body=None):
        response=client.request(method,'/api'+path,headers=headers,json=body)
        assert response.status_code<300,(path,response.status_code);return response.json()
    try:
        seed_track=call('POST','/catalog/query',{'asset_ids':[args.seed],'limit':1})['items'][0]
        token=call('POST','/tokens',{'user_id':user,'library_ids':[seed_track['library_id']]})
        headers={'Authorization':'Bearer '+token['token']}
        base={'count':5,'exclude_recent':0,'sources':[{'name':'Sonic','kind':'sonic','seed_asset_id':args.seed}]}
        candidates=call('POST','/discovery/preview',{'recipe':base})['items']
        assert len(candidates)>=2
        tail=candidates[0]['track']['id'];fixed=candidates[1]['track']['id']
        base['sources'][0]['seed_asset_id']=fixed
        saved=call('PUT','/mix/recipes/'+str(uuid4()),{'name':'Isolated radio verification','expected_version':0,'recipe':base})
        results=[]
        for mode in ('fixed','current','queue_tail'):
            state=call('POST','/playback/sessions',{'id':str(uuid4()),'name':'Verification '+mode})
            path=f"/playback/sessions/{state['id']}"
            def command(action,**kw):
                nonlocal state
                state=call('POST',path+'/commands',{'command_id':str(uuid4()),'expected_version':state['version'],'action':action,**kw})['session']
            command('replace',source={'asset_ids':[args.seed,tail]})
            state=call('PUT',path+'/autodj',{'command_id':str(uuid4()),'expected_version':state['version'],'enabled':True,
                'recipe_id':saved['id'],'target':4,'low_water':1,'sonic_seed_mode':mode})['session']
            held=call('POST',path+'/output/claim',{'command_id':str(uuid4()),'expected_version':state['version'],
                'client_id':str(uuid4()),'label':'Verification protocol output, no audio'})
            state=held['session'];sequence=0;last_report=time.monotonic()
            for batch in range(2):
                before=state;count=3 if batch==0 else 4
                expected=fixed if mode=='fixed' else state['current']['asset_id'] if mode=='current' else state['queue'][-1]['asset_id']
                start=time.perf_counter();deadline=time.monotonic()+25
                if args.in_process:app.state.autodj.refill(state['id'])
                while True:
                    state=call('GET',path)
                    if state['auto_dj']['added']>=before['auto_dj']['added']+count:break
                    assert time.monotonic()<deadline,(mode,state['auto_dj']['message'])
                    if time.monotonic()-last_report>4:
                        sequence+=1
                        call('POST',path+'/output/report',{'generation':state['output']['generation'],'lease_token':held['lease_token'],
                            'sequence':sequence,'transport_revision':state['transport_revision'],'entry_id':state['current_entry_id'],
                            'state':'loading','position':0})
                        last_report=time.monotonic()
                    time.sleep(.15)
                elapsed=round((time.perf_counter()-start)*1000,1)
                assert state['queue'][:len(before['queue'])]==before['queue']
                added=state['queue'][len(before['queue']):];assert len(added)==count
                for item in added:
                    assert item['origin']['seed_asset_id']==expected and item['origin']['seed_mode']==mode
                    assert item['origin']['method']=='sonic' and 0<=item['origin']['similarity']<=1
                for key in ('current_entry_id','transport_revision','seek_revision','playback_id'):
                    assert state[key]==before[key]
                assert len({q['track']['id'] for q in state['queue']})==len(state['queue'])
                assert state['auto_dj']['sonic_seed_mode']==mode
                if mode!='fixed':assert state['auto_dj']['last_seed']['asset_id']==expected
                results.append({'mode':mode,'batch':batch+1,'added':len(added),'elapsed_ms':elapsed,'seed_correct':True})
                if batch==0:command('select',entry_id=state['queue'][-1]['id'])
            command('release_output')
        assert next(r for r in call('GET','/mix/recipes') if r['id']==saved['id'])['recipe']==saved['recipe']
        report={'in_process':args.in_process,'batches':results,'saved_recipe_unchanged':True,'queue_and_transport_preserved':True,
            'owner_modified':False,'audio_output_verified':False}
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
