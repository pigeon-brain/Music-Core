"""Read-only artist/API verification; never changes owner state or audio output."""
import argparse
import json
import time
from pathlib import Path
import httpx
from sqlalchemy import select, func
from core.models import FileAsset, Library, ArtistIndex, TrackArtist, database
from core.settings import Settings


def main():
    p=argparse.ArgumentParser();p.add_argument('--in-process',action='store_true');p.add_argument('--report',required=True)
    args=p.parse_args();settings=Settings.from_env();engine,factory=database(settings.database_url)
    if args.in_process:
        from fastapi.testclient import TestClient
        from core.api import create_app
        app=create_app(settings);client=TestClient(app)
    else:client=httpx.Client(base_url='http://127.0.0.1:8780',timeout=30)
    headers={'Authorization':'Bearer '+settings.admin_token}
    def call(method,path,body=None):
        response=client.request(method,'/api'+path,headers=headers,json=body)
        assert response.status_code==200,(path,response.status_code)
        return response.json()
    try:
        with factory() as db:
            total=db.scalar(select(func.count()).select_from(FileAsset))
            indexed=db.scalar(select(func.count()).select_from(ArtistIndex))
            assert total==indexed
            values=list(db.scalars(select(ArtistIndex.values)))
            multi=sum(len(v.get('artist_ids',[]))>1 for v in values)
            mismatches=sum(bool(v.get('artist_credit_issues')) for v in values)
            credits=db.execute(select(TrackArtist.artist_id, TrackArtist.asset_id).join(FileAsset,TrackArtist.asset_id==FileAsset.id)
                .join(Library,FileAsset.library_id==Library.id).where(FileAsset.status=='available',Library.status.not_in(['unavailable','not_scanned']))).all()
            expected={}
            for aid,fid in credits:expected.setdefault(aid,set()).add(fid)
        start=time.perf_counter();first=call('GET','/browse/artists?limit=100');browse_ms=round((time.perf_counter()-start)*1000,1)
        assert first['total']==len(expected)
        for row in first['items']:assert row['tracks']==len(expected[row['id']])
        checks=0
        subjects=sorted(expected,key=lambda ident:len(expected[ident]),reverse=True)[:5]
        for ident in subjects:
            tracks=call('POST','/catalog/query',{'artist_id':ident,'limit':5000,'include_unavailable':False})
            assert tracks['total']==len(expected[ident])
            found={row['id'] for row in tracks['items']}
            for offset in range(5000,tracks['total'],5000):
                found.update(row['id'] for row in call('POST','/catalog/query',{'artist_id':ident,'limit':5000,'offset':offset,'include_unavailable':False})['items'])
            assert found==expected[ident]
            checks+=1
        report=dict(in_process=args.in_process,assets=indexed,artists=len(expected),multi_artist_tracks=multi,
            credit_id_warnings=mismatches,artist_pages_checked=checks,browse_ms=browse_ms,
            complete_credit_sets=True,read_only=True,owner_modified=False,audio_played=False)
        Path(args.report).write_text(json.dumps(report,indent=2)+'\n',encoding='utf-8');print(json.dumps(report))
    finally:
        client.close();engine.dispose()
        if args.in_process:app.state.engine.dispose()


if __name__=='__main__':main()
