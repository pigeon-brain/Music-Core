"""Original AlbumCatalog.facets oracle using synthetic in-memory SQLite only."""
import json
import sys
from pathlib import Path
from sqlalchemy import create_engine
from sqlalchemy.orm import Session
ROOT=Path(__file__).resolve().parents[2];sys.path.insert(0,str(ROOT))
from core.models import Base
from core.albums import AlbumCatalog

rows={
 'libraries':[dict(id=i,name=n,root='synthetic:'+i,root_identity='synthetic',status=s,scan_report={},catalog_revision=1) for i,n,s in [('public','A Public','complete'),('private','B Private','complete'),('offline','C Offline','unavailable'),('new','D New','not_scanned')]],
 'releases':[], 'recordings':[], 'release_tracks':[], 'file_assets':[],
 'artists':[dict(id='artist-a',name='A Artist',name_key='a artist'),dict(id='artist-b',name='B Artist',name_key='b artist')],
 'track_artists':[],
}
for i,lib,year,genre,codec,status,duplicate,artist in [
 ('a','public',2024,['Ｊａｚｚ','Rock'],'flac','available',False,'artist-a'),
 ('b','public',0,'Ambient','mp3','available',False,'artist-a'),
 ('c','public',-1,'Negative','aac','available',False,'artist-a'),
 ('d','public',1990,'Missing','opus','missing',False,'artist-b'),
 ('e','public',1991,'Duplicate','ogg','available',True,'artist-b'),
 ('f','private',2001,'Private','wav','available',False,'artist-b'),
 ('g','offline',2002,'Offline','wav','available',False,'artist-b'),
 ('h','new',2003,'New','wav','available',False,'artist-b'),
]:
    rows['releases'].append(dict(id='r'+i,library_id=lib,grouping_key=i,title='Synthetic '+i))
    rows['recordings'].append(dict(id='rec'+i))
    rows['release_tracks'].append(dict(id='t'+i,release_id='r'+i,recording_id='rec'+i))
    rows['file_assets'].append(dict(id=i,library_id=lib,release_track_id='t'+i,relative_path=i+'.flac',size='8',mtime_ns='1',content_hash='synthetic',status=status,catalog_duplicate=duplicate,tags={'album':'Synthetic '+i,'year':year,'genre':genre,'codec':codec,'duration':1},raw_tags={},search_text='synthetic',added_at='2000-01-01T00:00:00+00:00'))
    rows['track_artists'].append(dict(asset_id=i,release_track_id='t'+i,artist_id=artist,role='primary',position=0,credited_name='A Artist' if artist=='artist-a' else 'B Artist',name_key='a artist' if artist=='artist-a' else 'b artist',source='file'))
engine=create_engine('sqlite:///:memory:');Base.metadata.create_all(engine)
with engine.begin() as c:
    for table,values in rows.items():
        if values:c.execute(Base.metadata.tables[table].insert(),values)
cases=[]
with Session(engine) as db:
    for scope in ([],['public'],['private'],['public','offline','new'],['public','private']):
        cases.append(dict(scope=scope,result=AlbumCatalog().facets(db,scope)))
engine.dispose()
def literal(v):
    if v is None:return 'NULL'
    if v is True:return 'true'
    if v is False:return 'false'
    if isinstance(v,(int,float)):return str(v)
    if isinstance(v,(dict,list)):v=json.dumps(v,ensure_ascii=False,separators=(',',':'))
    return "'"+v.replace("'","''")+"'"
sql=[]
for table,values in rows.items():
    for row in values:
        sql.append('INSERT INTO '+table+' ('+','.join('"'+k+'"' for k in row)+') VALUES ('+','.join(literal(v) for v in row.values())+');')
(ROOT/'server-go/album_facets_fixture.sql').write_text('\n'.join(sql)+'\n',encoding='utf8')
(ROOT/'server-go/album_facets_fixture.json').write_text(json.dumps(cases,ensure_ascii=False,indent=2)+'\n',encoding='utf8')
print(len(cases),'original facets scopes')
