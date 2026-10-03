"""Check isolated playlist writes against PostgreSQL; preserve all existing owner data."""
import argparse
import json
import time
from concurrent.futures import ThreadPoolExecutor
from pathlib import Path
from uuid import uuid4

import httpx
from sqlalchemy import delete
from core.models import ApiToken, Playlist, PlaylistReceipt, database
from core.settings import Settings


def main():
    parser=argparse.ArgumentParser();parser.add_argument('--in-process',action='store_true');parser.add_argument('--report',required=True)
    args=parser.parse_args();settings=Settings.from_env();engine,factory=database(settings.database_url)
    if args.in_process:
        from fastapi.testclient import TestClient
        from core.api import create_app
        app=create_app(settings);client=TestClient(app)
    else:client=httpx.Client(base_url='http://127.0.0.1:8780',timeout=60)
    headers={'Authorization':'Bearer '+settings.admin_token};user='verify_playlist_'+uuid4().hex
    def request(method,path,body=None):
        r=client.request(method,'/api'+path,headers=headers,json=body);assert r.status_code<300,(method,path,r.status_code);return r.json()
    try:
        tracks=request('POST','/catalog/query',{'limit':100,'include_unavailable':False})['items']
        token=request('POST','/tokens',{'user_id':user,'library_ids':sorted({t['library_id'] for t in tracks})})
        headers={'Authorization':'Bearer '+token['token']}
        ids=[t['id'] for t in tracks]*50;ident=str(uuid4());path='/offline/playlists/'+ident+'/commit'
        body={'user_id':user,'operation_id':str(uuid4()),'expected_version':0,'name':'Isolated sync verification','entries':ids}
        start=time.perf_counter();first=request('POST',path,body);ms=round((time.perf_counter()-start)*1000,1)
        assert first['entries']==ids and first['version']==1
        with ThreadPoolExecutor(2) as pool:results=list(pool.map(lambda _:request('POST',path,body),range(2)))
        assert all(r==first for r in results)
        second={**body,'operation_id':str(uuid4()),'expected_version':1,'entries':[ids[1],ids[0],ids[1]]}
        changed=request('POST',path,second);assert changed['version']==2
        assert request('POST',path,body)==first
        assert request('GET','/playlists/'+ident)['entries']==second['entries']
        assert client.post('/api'+path,headers=headers,json={**second,'operation_id':str(uuid4())}).status_code==409
        manifest=request('POST','/offline/manifest',{'playlist_id':ident})
        assert manifest['source']['entries']==manifest['order']==second['entries']
        request('DELETE','/playlists/'+ident+'?expected_version=2')
        assert request('POST',path,second)==changed
        assert client.get('/api/playlists/'+ident,headers=headers).status_code==404
        report={'in_process':args.in_process,'playlist_entries':len(ids),'unique_assets':len(tracks),'commit_ms':ms,
            'concurrent_retry_identical':True,'duplicates_preserved':True,'lost_response_not_reapplied':True,
            'stale_edit_conflict':True,'deleted_list_not_resurrected':True,'owner_data_changed':False}
    finally:
        with factory() as db:
            db.execute(delete(PlaylistReceipt).where(PlaylistReceipt.user_id==user))
            db.execute(delete(Playlist).where(Playlist.owner_id==user))
            db.execute(delete(ApiToken).where(ApiToken.user_id==user));db.commit()
        client.close();engine.dispose()
        if args.in_process:app.state.engine.dispose()
    Path(args.report).write_text(json.dumps(report,indent=2)+'\n');print(json.dumps(report))


if __name__=='__main__':main()
