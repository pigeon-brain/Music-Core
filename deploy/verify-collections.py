"""Exercise collection browsing/queue selection with a private verification user, never an audio output."""
import argparse,json,time
from pathlib import Path
from uuid import uuid4
import httpx
from sqlalchemy import delete,select
from core.models import ApiToken,Playlist,PlaybackSession,PlaybackCommandReceipt,database
from core.settings import Settings


def main():
    parser=argparse.ArgumentParser();parser.add_argument('--in-process',action='store_true');parser.add_argument('--report',required=True)
    args=parser.parse_args();settings=Settings.from_env();engine,factory=database(settings.database_url)
    if args.in_process:
        from core.api import create_app
        from fastapi.testclient import TestClient
        app=create_app(settings);client=TestClient(app)
    else:client=httpx.Client(base_url='http://127.0.0.1:8780',timeout=45)
    user='verify_collection_'+uuid4().hex;headers={'Authorization':'Bearer '+settings.admin_token}
    def call(method,path,body=None,status=200):
        response=client.request(method,'/api'+path,headers=headers,json=body)
        assert response.status_code==status,(path,response.status_code)
        return response.json()
    try:
        rows=call('POST','/catalog/query',{'include_unavailable':False,'limit':100})['items'];assert len(rows)>=2
        token=call('POST','/tokens',{'user_id':user,'library_ids':list({r['library_id'] for r in rows})},status=201)
        headers={'Authorization':'Bearer '+token['token']}
        state=call('POST','/playback/sessions',{'id':str(uuid4()),'name':'Collection verification'},status=201)
        path=f"/playback/sessions/{state['id']}/commands"
        def replace(view,index=0,ready=False,**changes):
            nonlocal state
            body={'command_id':str(uuid4()),'expected_version':state['version'],'action':'replace','play_when_ready':ready,'start_index':index,
                'source':{'collection':{'kind':view['kind'],'id':view['id'],'expected_revision':view['revision']}},**changes}
            result=call('POST',path,body);state=result['session'];return body
        album=call('GET',f"/browse/collections/album/{rows[0]['release_id']}?limit=100")
        assert album['total']>0
        replace(album)
        assert [e['asset_id'] for e in state['queue']][:len(album['items'])]==[r['id'] for r in album['items']]
        assert state['desired_state']=='paused' and not state['output']['connected']
        entries=[rows[0]['id'],rows[1]['id'],rows[0]['id']]
        playlist=call('POST','/playlists',{'name':'Private duplicate verification','kind':'STATIC','entries':entries},status=201)
        view=call('GET',f"/browse/collections/playlist/{playlist['id']}?offset=2&limit=1")
        request=replace(view,2)
        assert [e['asset_id'] for e in state['queue']]==entries and state['current_entry_id']==state['queue'][2]['id']
        assert call('POST',path,request)['duplicate']
        paused_id=state['current_entry_id'];before=state['version']
        updated=call('PUT','/playlists/'+playlist['id'],{'name':playlist['name'],'kind':'STATIC','entries':entries[::-1][1:],'expected_version':1})
        stale={**request,'command_id':str(uuid4()),'expected_version':state['version']}
        call('POST',path,stale,status=409)
        after=call('GET',f"/playback/sessions/{state['id']}")
        assert after['version']==before and after['current_entry_id']==paused_id and after['desired_state']=='paused'
        call('GET',f"/browse/collections/playlist/{playlist['id']}?expected_revision={view['revision']}",status=409)
        large=[rows[i%len(rows)]['id'] for i in range(5000)]
        call('PUT','/playlists/'+playlist['id'],{'name':playlist['name'],'kind':'STATIC','entries':large,'expected_version':updated['version']})
        start=time.perf_counter();page=call('GET',f"/browse/collections/playlist/{playlist['id']}?offset=4900&limit=100")
        elapsed=round((time.perf_counter()-start)*1000,1)
        assert page['total']==5000 and [r['id'] for r in page['items']]==large[4900:]
        replace(page,4999)
        assert len(state['queue'])==5000 and state['current_entry_id']==state['queue'][4999]['id'] and state['desired_state']=='paused'
        report={'in_process':args.in_process,'album_items':album['total'],'duplicate_index':2,'prepare_paused':True,'stale_rejected':True,
            'idempotent_retry':True,'large_entries':5000,'distinct_assets':len(rows),'page_items':100,'page_elapsed_ms':elapsed,
            'owner_modified':False,'output_claimed':False,'audio_output_verified':False}
    finally:
        with factory() as db:
            sessions=select(PlaybackSession.id).where(PlaybackSession.owner_id==user)
            db.execute(delete(PlaybackCommandReceipt).where(PlaybackCommandReceipt.session_id.in_(sessions)))
            db.execute(delete(PlaybackSession).where(PlaybackSession.owner_id==user))
            db.execute(delete(Playlist).where(Playlist.owner_id==user));db.execute(delete(ApiToken).where(ApiToken.user_id==user));db.commit()
        client.close();engine.dispose()
        if args.in_process:app.state.engine.dispose()
    Path(args.report).write_text(json.dumps(report,indent=2)+'\n');print(json.dumps(report))


if __name__=='__main__':main()
