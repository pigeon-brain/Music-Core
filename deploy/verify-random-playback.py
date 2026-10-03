"""Verify complete random scopes on an isolated paused session; no audio output."""
import argparse
import json
import time
from pathlib import Path
from uuid import uuid4

import httpx
from sqlalchemy import delete,select
from core.models import ApiToken,ListenEvent,Playlist,FileAsset,Library,ReleaseTrack,PlaybackCommandReceipt,PlaybackSession,TrackArtist,database
from core.settings import Settings


def main():
    parser=argparse.ArgumentParser();parser.add_argument('--in-process',action='store_true');parser.add_argument('--report',required=True)
    args=parser.parse_args();settings=Settings.from_env();engine,factory=database(settings.database_url)
    if args.in_process:
        from fastapi.testclient import TestClient
        from core.api import create_app
        app=create_app(settings);client=TestClient(app)
    else:client=httpx.Client(base_url='http://127.0.0.1:8780',timeout=30)
    user='verify_random_'+uuid4().hex;headers={'Authorization':'Bearer '+settings.admin_token}
    last_bytes=0
    def call(method,path,body=None):
        nonlocal last_bytes
        response=client.request(method,'/api'+path,headers=headers,json=body)
        last_bytes=len(response.content)
        assert response.status_code<300,(path,response.status_code)
        return response.json()
    try:
        tracks=call('POST','/catalog/query',{'limit':100,'include_unavailable':False})['items']
        assert len(tracks)>=2
        libraries=sorted({t['library_id'] for t in tracks})
        token=call('POST','/tokens',{'user_id':user,'library_ids':libraries})
        headers={'Authorization':'Bearer '+token['token']}
        state=call('PUT','/playback/current');sid=state['id'];path=f'/playback/sessions/{sid}'
        with factory() as db:
            rows=list(db.execute(select(FileAsset.id,ReleaseTrack.release_id,FileAsset.tags).join(ReleaseTrack).join(Library,FileAsset.library_id==Library.id)
                .where(FileAsset.library_id.in_(libraries),FileAsset.status=='available',Library.status.not_in(['unavailable','not_scanned']))))
        assert rows
        album=rows[0][1]
        with factory() as db:
            artist = db.scalar(select(TrackArtist.artist_id).where(TrackArtist.asset_id.in_([r[0] for r in rows])).limit(1))
            artist_tracks = set(db.scalars(select(TrackArtist.asset_id).where(TrackArtist.artist_id == artist))) if artist else set()
        playlist=call('POST','/playlists',{'name':'Random verification','kind':'STATIC','entries':[rows[0][0],rows[1][0],rows[0][0]]})
        from core.rules import normalize
        from collections import Counter
        scopes=[({'catalog':{'kind':'library'}},[r[0] for r in rows]),
            ({'catalog':{'kind':'album','album_id':album}},[r[0] for r in rows if r[1]==album]),
            ({'playlist_id':playlist['id'],'expected_playlist_version':playlist['version']},playlist['entries'])]
        if artist:scopes.append(({'catalog':{'kind':'artist','artist_id':artist}},[r[0] for r in rows if r[0] in artist_tracks]))
        counts=[];latencies=[];reply_bytes=[]
        for source,expected in scopes:
            body={'command_id':str(uuid4()),'expected_version':state['version'],'action':'replace','source':source,'random_start':True,'play_when_ready':False}
            start=time.perf_counter();result=call('POST',path+'/commands',body);latencies.append(round((time.perf_counter()-start)*1000,1));state=result['session']
            reply_bytes.append(last_bytes)
            assert state['shuffled'] and state['desired_state']=='paused' and state['output']['id'] is None
            assert Counter(q['asset_id'] for q in state['queue'])==Counter(expected)
            assert len({q['id'] for q in state['queue']})==len(expected)
            assert state['current_entry_id']==state['queue'][0]['id']
            replay=call('POST',path+'/commands',body)
            assert replay['duplicate'] and replay['session']['queue']==state['queue'] and replay['session']['current_entry_id']==state['current_entry_id']
            delta=call('GET',path+'?known_version='+str(state['version']))
            assert delta['queue'] is None and delta['queue_count']==len(expected)
            counts.append(len(expected))
        report=dict(in_process=args.in_process,scope_order=['library','album','playlist','artist'][:len(counts)],queue_counts=counts,command_ms=latencies,response_bytes=reply_bytes,
            complete_library=True,duplicates_preserved=True,idempotent_random_order=True,unchanged_queue_omitted=True,owner_modified=False,audio_played=False)
    finally:
        with factory() as db:
            ids=select(PlaybackSession.id).where(PlaybackSession.owner_id==user)
            db.execute(delete(PlaybackCommandReceipt).where(PlaybackCommandReceipt.session_id.in_(ids)))
            db.execute(delete(PlaybackSession).where(PlaybackSession.owner_id==user))
            db.execute(delete(ListenEvent).where(ListenEvent.user_id==user))
            db.execute(delete(Playlist).where(Playlist.owner_id==user))
            db.execute(delete(ApiToken).where(ApiToken.user_id==user));db.commit()
        client.close();engine.dispose()
        if args.in_process:app.state.engine.dispose()
    Path(args.report).write_text(json.dumps(report,indent=2)+'\n',encoding='utf-8');print(json.dumps(report))


if __name__=='__main__':main()
