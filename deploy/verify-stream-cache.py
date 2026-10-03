"""Use an isolated principal/output to verify versioned cache resources and original ranges."""
import argparse
import hashlib
import json
import time
from pathlib import Path
from uuid import uuid4

import httpx
from sqlalchemy import delete,select
from core.media import resolve_asset
from core.models import ApiToken,FileAsset,PlaybackSession,PlaybackCommandReceipt,database
from core.settings import Settings


def main():
    parser=argparse.ArgumentParser();parser.add_argument('--in-process',action='store_true');parser.add_argument('--report',required=True)
    args=parser.parse_args();settings=Settings.from_env();engine,factory=database(settings.database_url)
    if args.in_process:
        from fastapi.testclient import TestClient
        from core.api import create_app
        app=create_app(settings);client=TestClient(app)
    else:client=httpx.Client(base_url='http://127.0.0.1:8780',timeout=60)
    user='verify_cache_'+uuid4().hex;headers={'Authorization':'Bearer '+settings.admin_token}
    def request(method,path,body=None):
        r=client.request(method,'/api'+path,headers=headers,json=body);assert r.status_code<300,(method,path,r.status_code);return r.json()
    try:
        tracks=request('POST','/catalog/query',{'limit':3,'include_unavailable':False})['items']
        token=request('POST','/tokens',{'user_id':user,'library_ids':sorted({t['library_id'] for t in tracks})})
        headers={'Authorization':'Bearer '+token['token']}
        state=request('PUT','/playback/current')
        path=f"/playback/sessions/{state['id']}"
        state=request('POST',path+'/commands',{'command_id':str(uuid4()),'expected_version':state['version'],
            'action':'replace','source':{'asset_ids':[t['id'] for t in tracks]}})['session']
        def claim(state,takeover=False):return request('POST',path+'/output/claim',{'command_id':str(uuid4()),
            'expected_version':state['version'],'client_id':str(uuid4()),'label':'Isolated verification','takeover':takeover})
        owner=claim(state);state=owner['session'];body={'generation':state['output']['generation'],'lease_token':owner['lease_token']}
        start=time.perf_counter();ticket=request('POST',path+'/output/ticket',body);ms=round((time.perf_counter()-start)*1000,2)
        assert [t['asset_id'] for t in ticket['cache_next']]==[t['id'] for t in tracks[1:]]
        resources=[ticket['cache_current'],*ticket['cache_next']];ranges=0;prefixes=[]
        for i,item in enumerate(resources):
            with factory() as db:
                asset=db.get(FileAsset,item['asset_id']);original=resolve_asset(asset,db)
                assert item['sha256']==asset.content_hash and item['bytes']==int(asset.size)
                urls=[item['content_url']]+([ticket['url']] if i==0 else [])
                with original.open('rb') as file:
                    for url in urls:
                        for begin in (0,item['bytes']//2,max(0,item['bytes']-4096)):
                            end=min(begin+4095,item['bytes']-1)
                            r=client.get(url,headers={**headers,'Range':f'bytes={begin}-{end}'})
                            file.seek(begin);assert r.status_code==206 and r.content==file.read(end-begin+1);ranges+=1
                    end=min(item['bytes'],4*1024*1024)-1
                    r=client.get(item['content_url'],headers={**headers,'Range':f'bytes=0-{end}'})
                    file.seek(0);assert r.status_code==206 and r.content==file.read(end+1)
                    prefixes.append({'bytes':len(r.content),'sha256':hashlib.sha256(r.content).hexdigest()})
        newer=claim(state,True)
        assert client.post('/api'+path+'/output/ticket',headers=headers,json=body).status_code==409
        assert client.get(ticket['url'],headers={**headers,'Range':'bytes=0-15'}).status_code==409
        report={'in_process':args.in_process,'tracks':len(resources),'ticket_ms':ms,'matching_original_ranges':ranges,
            'matching_prefixes':prefixes,'next_queue_order_correct':True,'replaced_lease_rejected':True,
            'owner_data_changed':False,'hardware_output_verified':False}
    finally:
        with factory() as db:
            sessions=select(PlaybackSession.id).where(PlaybackSession.owner_id==user)
            db.execute(delete(PlaybackCommandReceipt).where(PlaybackCommandReceipt.session_id.in_(sessions)))
            db.execute(delete(PlaybackSession).where(PlaybackSession.owner_id==user))
            db.execute(delete(ApiToken).where(ApiToken.user_id==user));db.commit()
        client.close();engine.dispose()
        if args.in_process:app.state.engine.dispose()
    Path(args.report).write_text(json.dumps(report,indent=2)+'\n');print(json.dumps(report))


if __name__=='__main__':main()
