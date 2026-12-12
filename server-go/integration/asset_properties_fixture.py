"""Original FastAPI properties/location oracle. All paths/config/data are synthetic."""
import hashlib
import json
import os
import sys
import tempfile
from pathlib import Path
from unittest.mock import patch
from fastapi.testclient import TestClient
from sqlalchemy import select
from sqlalchemy import create_engine
from sqlalchemy.pool import StaticPool
ROOT=Path(__file__).resolve().parents[2];sys.path.insert(0,str(ROOT))
from core.api import create_app
from core.settings import Settings
from core.models import Base
from core.scanner import root_identity
from core import catalog_index
from core.artwork_actions import windows_root
from datetime import datetime,timezone

stamp='2000-01-01T00:00:00+00:00'
tokens={'owner':'synthetic-properties-owner','reader':'synthetic-properties-reader','empty':'synthetic-properties-empty','other':'synthetic-properties-other'}
with tempfile.TemporaryDirectory(prefix='musiccore-properties-oracle-') as tmp:
    folder=Path(tmp)/'music';folder.mkdir();(folder/'Album').mkdir()
    (folder/'Album/a.flac').write_bytes(b'synthetic audio')
    os.utime(folder/'Album/a.flac',ns=(1234567891234567890,1234567891234567890))
    (folder/'Album/cover.PNG').write_bytes(b'synthetic cover')
    (folder/'Album/booklet.jpg').write_bytes(b'booklet')
    (folder/'Album/link.png').symlink_to(folder/'Album/cover.PNG')
    # Share the synthetic in-memory connection with FastAPI's request thread.
    with patch('core.models.create_engine',side_effect=lambda url,**kw:create_engine(url,poolclass=StaticPool,**kw)):
        app=create_app(Settings(database_url='sqlite:///:memory:',admin_token=tokens['owner'],allowed_roots=[],
            transcode_cache_dir=tmp+'/transcodes',artwork_cache_dir=tmp+'/artwork',artwork_precache=False))
    rows={
      'libraries':[dict(id=i,name=n,root=r,root_identity=root_identity(folder) if i=='local' else 'synthetic',status=s,scan_report={},catalog_revision=1) for i,n,r,s in [('local','A Local',str(folder),'complete'),('remote','B Remote','navidrome:synthetic','unavailable'),('private','C Private',tmp+'/private','complete')]],
      'releases':[dict(id='release',library_id='local',grouping_key='local',title='Synthetic album'),dict(id='remote-release',library_id='remote',grouping_key='remote',title='Remote album')],
      'recordings':[dict(id='rec'),dict(id='remote-rec')],
      'release_tracks':[dict(id='track',release_id='release',recording_id='rec'),dict(id='remote-track',release_id='remote-release',recording_id='remote-rec')],
      'file_assets':[],
      'remote_sources':[dict(library_id='remote',kind='navidrome',url='https://provider.invalid',username='synthetic',credential='synthetic',enabled=True,generation=1)],
      'remote_assets':[dict(asset_id='remote',source_id='remote',external_id='external',revision='synthetic',cover_id=None)],
      'user_tags':[dict(user_id='reader',recording_id='rec',values={'classification':['live']},version=3)],
      'core_user_state':[dict(user_id='reader',recording_id='rec',values={'favorite':True,'rating':4.5},version=2)],
      'artwork_states':[dict(user_id='reader',release_id='release',hidden=True,version=2)],
      'artwork_overrides':[dict(user_id='reader',release_id='release',data=b'synthetic',digest='synthetic')],
      'api_tokens':[dict(id=u,user_id=u,digest=hashlib.sha256(tokens[u].encode()).hexdigest(),library_ids=[] if u=='empty' else ['local','remote'],revoked=False) for u in ('reader','empty','other')],
    }
    for i,lib,path,size,mtime,status,duplicate,title in [('a','local','Album/a.flac','15','1234567891234567890','available',False,'First'),('b','local','Album/b.flac','9','0','missing',False,'Second'),('dup','local','Album/dup.flac','50','-1','missing',True,'Duplicate'),('private','private','Album/private.flac','90','0','available',False,'Private'),('remote','remote','Remote.flac','16','1000','available',False,'Remote')]:
        rows['file_assets'].append(dict(id=i,library_id=lib,release_track_id='remote-track' if lib=='remote' else 'track',relative_path=path,size=size,mtime_ns=mtime,content_hash='synthetic',status=status,catalog_duplicate=duplicate,
            tags={'title':title,'album':'Synthetic album','duration':2.5,'codec':'flac','sample_rate':48000,'bit_depth':24,'channels':2,'year':2024},raw_tags={'ENCODER':['Synthetic'],'BIG':9007199254740993},search_text=title.lower(),added_at=stamp))
    with app.state.factory() as db:
        for table,values in rows.items():
            if values:db.execute(Base.metadata.tables[table].insert(),values)
        catalog_index.refresh_assets(db,[r['id'] for r in rows['file_assets']]);db.commit()
        # Export original normalized indexes for the Go SQL reader too.
        rows['catalog_index']=[dict(row._mapping) for row in db.execute(select(Base.metadata.tables['catalog_index']))]
        rows['catalog_user_tags']=[dict(row._mapping) for row in db.execute(select(Base.metadata.tables['catalog_user_tags']))]
    cases=[]
    client=TestClient(app,raise_server_exceptions=False)
    for actor,asset,operation,query,status in [
        ('owner','a','properties','',200),('reader','a','properties','?album=true&release_id=ignored',200),
        ('other','a','properties','?album=1',200),('reader','b','properties','?album=false',200),
        ('reader','remote','properties','?album=true',200),('reader','dup','properties','',200),
        ('empty','a','properties','',404),('reader','private','properties','',404),
        ('reader','missing','properties','',404),('reader','a','properties','?album=bad',422),
        ('owner','a','file-location','',200),('reader','a','file-location','',200),
        ('reader','b','file-location','',200),('reader','remote','file-location','',409),
        ('empty','a','file-location','',404),('reader','private','file-location','',404),
    ]:
        with patch('core.artwork_actions.windows_root',return_value=''):
            response=client.get('/api/assets/'+asset+'/'+operation+query,headers={'Authorization':'Bearer '+tokens[actor]})
        assert response.status_code==status,(actor,asset,operation,response.status_code,response.text)
        value=response.json()
        if 'path' in value:value['path']=value['path'].replace(str(folder),'$SYNTHETIC_ROOT')
        if 'root' in value:value['root']=value['root'].replace(str(folder),'$SYNTHETIC_ROOT')
        # FastAPI validation detail records implementation-specific locations.
        cases.append(dict(actor=actor,asset=asset,operation=operation,query=query,status=status,result=None if status==422 else value))
    client.close();app.state.engine.dispose()
    rows['libraries'][0]['root']='$SYNTHETIC_ROOT';rows['libraries'][0]['root_identity']='$ROOT_IDENTITY'
    rows['libraries'][2]['root']='$PRIVATE_ROOT'
    def literal(value):
        if value is None:return 'NULL'
        if isinstance(value,bytes):return "decode('"+value.hex()+"','hex')"
        if value is True:return 'true'
        if value is False:return 'false'
        if isinstance(value,(int,float)):return str(value)
        if isinstance(value,(dict,list)):value=json.dumps(value,ensure_ascii=False,separators=(',',':'))
        return "'"+value.replace("'","''")+"'"
    statements=[]
    for table,values in rows.items():
        for row in values:statements.append('INSERT INTO '+table+' ('+','.join('"'+k+'"' for k in row)+') VALUES ('+','.join(literal(v) for v in row.values())+');')
    (ROOT/'server-go/asset_properties_fixture.sql').write_text('\n'.join(statements)+'\n',encoding='utf8')
    (ROOT/'server-go/asset_properties_fixture.json').write_text(json.dumps(cases,ensure_ascii=False,indent=2)+'\n',encoding='utf8')

mounts=[]
for root,snapshot in [('/srv/music',''),('/srv/music/Album','1 0 0:1 / /srv/music rw - cifs //server/share rw'),
    ('/srv/music','1 0 0:1 / /srv/music rw - cifs //server/share rw'),
    ('/srv/music2','1 0 0:1 / /srv/music rw - cifs //server/share rw'),
    ('/srv/Music Files/Album','1 0 0:1 / /srv/Music\\040Files rw - cifs //server/Music\\040Files rw'),
    ('/srv/music/sub/Album','1 0 0:1 / /srv/music rw - cifs //server/one rw\n2 1 0:2 / /srv/music/sub rw - cifs //server/two rw'),
    ('/srv/music','1 0 0:1 / /srv/music rw - ext4 /dev/synthetic rw'),
    ('/srv/music','1 0 0:1 / /srv/music rw - cifs //server/a rw\n2 1 0:2 / /srv/music rw - cifs //server/z rw'),
    ('/srv/library/Album','1 0 0:1 /Music\\040Files/releases /srv/library rw - cifs //server/share rw'),
    ('/srv/library','1 0 0:1 /Music/releases /srv/library rw - cifs //server/share/Music rw'),
]:
    with patch.object(Path,'is_file',return_value=True),patch.object(Path,'read_text',return_value=snapshot):result=windows_root(root)
    mounts.append(dict(root=root,snapshot=snapshot,result=result))
times=[]
for ns in ('0','-1','1','999','1000','1000000000','1234567891234567890','1700000000000000500','253402300798999000000'):
    value=datetime.fromtimestamp(int(ns)/1e9,timezone.utc).isoformat() if int(ns)>0 else None
    times.append(dict(ns=ns,result=value))
(ROOT/'server-go/asset_properties_helpers_fixture.json').write_text(json.dumps(dict(mounts=mounts,times=times),ensure_ascii=False,indent=2)+'\n',encoding='utf8')
print(len(cases),'original property/location HTTP cases;',len(mounts),'mounts;',len(times),'timestamps')
