"""Execute original Python document and matching contracts on synthetic data.

The SQLite catalog is in memory; no music paths or provider URLs are opened.
Go consumes the same catalog in disposable PostgreSQL.
"""
import base64
import json
import plistlib
import sys
from datetime import datetime, timezone
from pathlib import Path
from types import SimpleNamespace
from sqlalchemy import create_engine
from sqlalchemy.orm import Session

sys.path.insert(0, str(Path(__file__).resolve().parents[2]))
from core.models import Base, Library, FileAsset, Recording, Release, ReleaseTrack, ProviderUserState, ProviderMapping, RemoteAsset
from core.musicbee_import import parse_musicbee
from core.state_imports import MusicBeeInput, match_rows, summary, digest

library='00000000-0000-4000-8000-000000000101'
assets=[dict(id=f'00000000-0000-4000-8000-{n:012}',path=path,status=status,hash=f'synthetic-{n}') for n,path,status in [
    (102,'Album/Synthetic.flac','available'),(103,'Album/Strasse.flac','available'),
    (104,'Cafe\u0301/e\u0301.flac','available'),(105,'Missing.flac','missing'),
    (106,'A/Same.flac','available'),(107,'B/Same.flac','available'),
    (108,'Dupe/Name.flac','available'),(109,'DUPE/name.flac','available')]]
engine=create_engine('sqlite://')
Base.metadata.create_all(engine)
db=Session(engine)
db.add(Library(id=library,name='Synthetic',root='synthetic:',root_identity='synthetic',status='complete'))
for a in assets:
    db.add(Recording(id=a['id']))
    db.add(Release(id=a['id'],library_id=library,grouping_key=a['id'],title='Synthetic'))
    db.add(ReleaseTrack(id=a['id'],release_id=a['id'],recording_id=a['id']))
    db.add(FileAsset(id=a['id'],library_id=library,release_track_id=a['id'],relative_path=a['path'],size='1',mtime_ns='1',content_hash=a['hash'],status=a['status'],tags={},raw_tags={},search_text='synthetic'))
    db.add(RemoteAsset(asset_id=a['id'],source_id=library,external_id='external-'+a['id'],revision=a['hash']))
db.add(ProviderMapping(instance='navidrome-primary',external_id='mapped-song',asset_id=assets[0]['id']))
db.add(ProviderUserState(instance='synthetic-state-import',user_id='synthetic-reader',asset_id=assets[0]['id'],values={'favorite':True,'rating':2.5,'navidrome_play_count':8}))
db.commit()
documents=[]
def add(name,text=None,raw=None,codec='utf-8',**options):
    payload={'library_id':library,'content_base64':base64.b64encode(text.encode(codec) if raw is None else raw).decode(),**options}
    c={'name':name,'input':payload}
    try:
        result=parse_musicbee(MusicBeeInput.model_validate(payload))
        c['expected']={'rows':result[0],'fields':result[1],'kind':result[2]}
    except Exception as e:c['status']=getattr(e,'status_code',422)
    documents.append(c)
add('CSV aliases fractional rating and timezone','Location,Love,Rating,Play Count,Last Played,Name\nAlbum/Synthetic.flac,true,2.5,7,02/01/2000 12:30,합성 🎵\nMissing.flac,false,0,0,,Missing')
add('CSV semicolon 100 scale','파일 경로;좋아요;별점;재생 횟수;최근 재생\nAlbum/Synthetic.flac;♥;70;2147483647;2000-01-01T00:00:00Z',rating_scale=100,date_format='ymd')
add('CSV tab cp949 folder filename','Folder\tFilename\tLove\tRating\n앨범\t가나다.flac\t예\t3.5',codec='cp949',encoding='cp949')
add('CSV shift jis','Path,Love\nカナ/日本語.flac,loved',codec='shift_jis',encoding='shift_jis')
add('CSV utf16','Path,Rating\nAlbum/Synthetic.flac,5',codec='utf-16')
add('CSV utf16 explicit','Path,Rating\nAlbum/Synthetic.flac,5',codec='utf-16',encoding='utf-16')
add('CSV quoted path','Path,Love,Title\n"Album/a,b.flac",no,"合成, title"')
add('CSV invalid state retains errors','Path,Love,Rating,Play Count,Last Played\na.flac,wat,6,1.5,invalid\nb.flac,0,nan,-1,9999-12-31T00:00:00Z')
add('CSV short row null love','Path,Love,Rating\na.flac',delimiter='comma')
add('CSV duplicate aliases','Path,Love,Loved\na.flac,1,0')
add('CSV extra fields','Path,Rating\na.flac,5,extra')
add('CSV no state','Path,Title\na.flac,Title')
add('CSV no rows','Path,Love\n')
add('CSV BOM','Path,Love\na.flac,true',codec='utf-8-sig')
add('UTF16 no BOM explicit',raw=b'\x00a\x00b',encoding='utf-16')
add('invalid unicode',raw=b'\xffabc')
add('null mbl rejected',raw=b'a\x00b')
tracks={'17':{'Location':'file:///C:/Music/Album/Synthetic.flac','Name':'合成','Rating':70,'Play Count':9,'Play Date UTC':datetime(2000,1,2,3,4,5,tzinfo=timezone.utc)},'2':{'Location':'Missing.flac','Rating':50},'1':{'Location':'Album/Strasse.flac','Rating':0}}
xml=plistlib.dumps({'Tracks':tracks},fmt=plistlib.FMT_XML,sort_keys=False)
add('XML ordered tracks and UTC datetime',raw=xml)
add('XML UTF16 declaration',raw=xml.decode().replace('encoding="UTF-8"','encoding="UTF-16"').encode('utf-16'))
add('XML trailing extra root',raw=xml+b'<plist><dict/></plist>')
add('XML external entity never opened','<!DOCTYPE plist [<!ENTITY x SYSTEM "file:///not-opened">]><plist><dict><key>Tracks</key><dict/></dict></plist>')
add('XML missing Tracks','<plist><dict><key>Other</key><string>nothing</string></dict></plist>')
add('XML wrong track object','<plist><dict><key>Tracks</key><dict><key>1</key><string>wrong</string></dict></dict></plist>')

matches=[]
def match(name,paths,root='',auto=False,mode='path',status='complete',denied=False):
    lib=db.get(Library,library);lib.status=status;db.commit()
    rows=[]
    for i,path in enumerate(paths):
        row={'row':i+1,'path':path,'title':'Synthetic','values':{'rating':2.5,'favorite':True,'imported_play_count':7},'errors':[]}
        if mode!='path':row['external_id']=path
        rows.append(row)
    snapshot={'library_id':library,'source_root':root,'instance':'synthetic-state-import','rows':rows,'match_mode':mode,'auto_match':auto}
    case={'name':name,'snapshot':snapshot,'library_status':status,'denied':denied}
    try:
        result=match_rows(db,SimpleNamespace(user_id='synthetic-reader'),snapshot,lambda *_:[] if denied else [library])
        case['expected']={'rows':result,'summary':summary(result),'revision':digest(result)}
    except Exception as e:case['status']=getattr(e,'status_code',422)
    matches.append(case)
match('relative Unicode casefold availability duplicates',['Album/Synthetic.flac','ALBUM/Straße.flac','Café/é.flac','Missing.flac','absent','Album/Synthetic.flac','dupe/name.flac'])
match('absolute windows root and segment guards',['C:/Music/Album/Synthetic.flac','c:/music/Album/Strasse.flac','C:/Music-other/Album/Synthetic.flac','../escape','https://invalid.example/song'],root='C:/Music')
match('auto suffix matching',['D:/Other/Album/Synthetic.flac','Same.flac','top/A/Same.flac','dupe/name.flac'],auto=True)
match('provider ID mapping first',['mapped-song','unknown'],mode='provider_id')
match('remote IDs without paths',['external-'+assets[0]['id'],'external-'+assets[3]['id'],'unknown'],mode='external_id')
match('library unavailable',['Album/Synthetic.flac'],status='unavailable')
match('library not scanned',['Album/Synthetic.flac'],status='not_scanned')
match('relative source root rejected',['Album/Synthetic.flac'],root='music')
match('denied library',['Album/Synthetic.flac'],denied=True)
Path(__file__).resolve().parents[1].joinpath('state_import_fixture.json').write_text(json.dumps({'library':library,'assets':assets,'documents':documents,'matches':matches},ensure_ascii=False,indent=2)+'\n',encoding='utf-8')
db.close();engine.dispose()
print(f'Generated {len(documents)} original Python document and {len(matches)} matching contracts')
