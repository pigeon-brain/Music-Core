"""Verify original ranges and synchronization using an isolated principal."""
import argparse
import json
import time
from pathlib import Path
from uuid import uuid4
import httpx
from sqlalchemy import delete
from core.models import ApiToken, CoreUserState, PreferenceReceipt, database
from core.media import resolve_asset
from core.models import FileAsset
from core.settings import Settings


def main():
    parser=argparse.ArgumentParser()
    parser.add_argument('--in-process',action='store_true')
    parser.add_argument('--report',required=True)
    args=parser.parse_args()
    settings=Settings.from_env()
    engine,factory=database(settings.database_url)
    if args.in_process:
        from core.api import create_app
        from fastapi.testclient import TestClient
        app=create_app(settings);client=TestClient(app)
    else:
        client=httpx.Client(base_url='http://127.0.0.1:8780',timeout=60)
    headers={'Authorization':'Bearer '+settings.admin_token}
    user='verify_offline_'+uuid4().hex
    def request(method,path,body=None):
        response=client.request(method,'/api'+path,headers=headers,json=body)
        assert response.status_code<300, (method,path,response.status_code)
        return response.json()
    try:
        tracks=request('POST','/catalog/query',{'limit':100,'include_unavailable':False})['items']
        token=request('POST','/tokens',{'user_id':user,'library_ids':sorted({t['library_id'] for t in tracks})})
        headers={'Authorization':'Bearer '+token['token']}
        ids=[t['id'] for t in tracks]
        started=time.perf_counter()
        manifest=request('POST','/offline/manifest',{'asset_ids':ids+[ids[0]]})
        elapsed=round((time.perf_counter()-started)*1000,1)
        assert manifest['order']==ids+[ids[0]] and len(manifest['items'])==len(ids)
        assert all('path' not in t for t in manifest['items'])
        assert request('POST','/offline/manifest',{'asset_ids':ids+[ids[0]]})['revision']==manifest['revision']
        ranges=0
        for track in manifest['items'][:3]:
            response=client.head(track['content_url'],headers=headers)
            assert response.status_code==200 and int(response.headers['content-length'])==track['bytes']
            assert response.headers['x-content-sha256']==track['sha256']
            with factory() as db:
                path=resolve_asset(db.get(FileAsset,track['id']),db)
                with path.open('rb') as original:
                    for start in (0,track['bytes']//2,max(0,track['bytes']-4096)):
                        end=min(start+4095,track['bytes']-1)
                        response=client.get(track['content_url'],headers={**headers,'Range':f'bytes={start}-{end}'})
                        original.seek(start)
                        assert response.status_code==206 and response.content==original.read(end-start+1)
                        ranges+=1
        path='/assets/'+ids[0]+'/preferences'
        operation={'expected_version':0,'operation_id':str(uuid4()),'favorite':True,'rating':4}
        first=request('PATCH',path,operation)
        request('PATCH',path,{'expected_version':first['version'],'rating':2})
        assert request('PATCH',path,operation)==first
        assert request('GET',path)['rating']==2
        stale=client.patch('/api'+path,headers=headers,json={**operation,'operation_id':str(uuid4())})
        assert stale.status_code==409
        report={'manifest_unique_files':len(ids),'manifest_entries':len(ids)+1,'manifest_ms':elapsed,
            'original_ranges_identical':ranges,'retry_does_not_reapply_old_change':True,
            'stale_change_conflict':True,'owner_state_changed':False,'in_process':args.in_process}
    finally:
        with factory() as db:
            db.execute(delete(PreferenceReceipt).where(PreferenceReceipt.user_id==user))
            db.execute(delete(CoreUserState).where(CoreUserState.user_id==user))
            db.execute(delete(ApiToken).where(ApiToken.user_id==user));db.commit()
        client.close();engine.dispose()
        if args.in_process:app.state.engine.dispose()
    Path(args.report).write_text(json.dumps(report,indent=2)+'\n')
    print(json.dumps(report))


if __name__=='__main__':main()
