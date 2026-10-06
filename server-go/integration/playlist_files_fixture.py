"""Generate contract fixtures by executing the existing Python implementation.

No music files or input URLs are accessed. The catalog adapter contains only
synthetic SQL result rows; Go compares these with actual PostgreSQL results.
"""
import base64
import json
import sys
from pathlib import Path
from types import SimpleNamespace
from uuid import UUID

sys.path.insert(0, str(Path(__file__).resolve().parents[2]))
from core.playlist_files import M3UDocument, parse_document, preview

def identifier(number):
    return str(UUID(int=number,version=4))

libraries=[identifier(1000+n) for n in range(24)]
assets=[]
for n,path in enumerate(['앨범/가나다.flac','Album/Track.flac','Album/Strasse.flac','앨범/누락.flac','カナ/日本語.flac','Café/é.flac','㎏/Fullwidth.flac']):
    assets.append(dict(id=identifier(2000+n),library_id=libraries[0],path=path,status='missing' if n==3 else 'available',library_status='complete',tags={'title':f'합성 🎵 {n}'}))
for n,lib in enumerate(libraries[1:]):
    assets.append(dict(id=identifier(2100+n),library_id=lib,path='ambiguous.flac',status='available',library_status='unavailable' if n==0 else 'complete',tags={'title':f'Ambiguous {n}'}))

class Catalog:
    def __init__(self,document):
        self.libs={str(m.library_id) for m in document.mappings}|({str(document.relative_library_id)} if document.relative_library_id else set())
    def execute(self,query):
        return [(a['id'],a['library_id'],a['path'],a['status'],a['library_status']) for a in assets if a['library_id'] in self.libs]
    def scalars(self,query):
        return [SimpleNamespace(id=a['id'],tags=a['tags']) for a in assets]

cases=[]
def add(name,text=None,codec='utf-8',raw=None,**kwargs):
    document=dict(content_base64=base64.b64encode(text.encode(codec) if raw is None else raw).decode(),**kwargs)
    if 'relative_library_id' not in document and 'mappings' not in document:document['relative_library_id']=libraries[0]
    record=dict(name=name,input=document)
    try:
        parsed=M3UDocument.model_validate(document)
        record['expected']=preview(Catalog(parsed),SimpleNamespace(user_id='synthetic-reader'),parsed,lambda *_:libraries)
    except Exception as e:
        record['status']=getattr(e,'status_code',422)
    cases.append(record)

add('relative unicode order duplicate missing and labels','#EXTM3U\r\n#PLAYLIST: 합성 🎵\r\n#EXTINF:9,First\r\n앨범/가나다.flac\r\nAlbum/Track.flac\r\n앨범/가나다.flac\r\n앨범/누락.flac\r\nabsent.flac')
add('normalization NFC and full casefold','Cafe\u0301/e\u0301.flac\nALBUM/STRASSE.FLAC\nAlbum/Straße.flac\nkg/Fullwidth.flac')
add('path status and traversal','../secret.flac\nhttps://invalid.example/a.flac\nC:/outside/a.flac\n//?/C:/secret.flac\nfile:///C:/Music/Album/Track.flac\nAlbum/Track.flac',mappings=[dict(library_id=libraries[0],root='c:\\music')],relative_library_id=libraries[0])
add('UNC percent unicode and folder','file://SyntheticServer/share/앨범/%EA%B0%80%EB%82%98%EB%8B%A4.flac\n../Album/Track.flac\n../../escape.flac\nfile://host:22/no.flac\nfile:///a?private=no',playlist_folder='lists',mappings=[dict(library_id=libraries[0],root='//syntheticserver/share')],relative_library_id=libraries[0])
add('nested root segment boundary','C:/music/nested/Album/Track.flac\nC:/music-other/Album/Track.flac',mappings=[dict(library_id=libraries[1],root='C:/music'),dict(library_id=libraries[0],root='C:/music/nested')])
add('all ambiguous candidates bound revision','C:/music/ambiguous.flac',mappings=[dict(library_id=l,root='C:/music') for l in libraries[1:]])
add('utf16 little endian','앨범/가나다.flac',codec='utf-16')
add('utf16 big endian','앨범/가나다.flac',raw=b'\xfe\xff'+'앨범/가나다.flac'.encode('utf-16-be'))
add('cp949 extended Hangul','앨범/가나다.flac\n힣.flac',codec='cp949',encoding='cp949')
add('shift jis strict Japanese','カナ/日本語.flac\n〜‖−¢£¬.flac',codec='shift_jis',encoding='shift_jis')
add('western1252 euro','Café/é.flac\n€.flac',codec='cp1252',encoding='cp1252')
add('utf8 bom','Album/Track.flac',codec='utf-8-sig')
for name,raw,encoding in [('invalid utf8',b'\xff.flac','auto'),('invalid utf16 surrogate',b'\xff\xfe\x00\xd8','auto'),('invalid cp949',b'\x81 .flac','cp949'),('invalid1252',b'\x81.flac','cp1252'),('Windows jis extension',b'\xed\x40.flac','shift_jis'),('utf16 without bom',b'\x00a\x00b','auto'),('null text',b'a\x00.flac','auto')]:add(name,raw=raw,encoding=encoding)
add('HLS rejected','#EXT-X-VERSION:3\nhttps://invalid.example/stream')
add('empty comments','#EXTM3U\n#comment')
add('folder escape','Album/Track.flac',playlist_folder='../outside')
add('absolute folder rejected','Album/Track.flac',playlist_folder='/outside')
add('unselected libraries','Album/Track.flac',relative_library_id=None)
add('ungranted library','Album/Track.flac',relative_library_id=identifier(99999))
add('root must absolute','Album/Track.flac',mappings=[dict(library_id=libraries[0],root='music')])
Path(__file__).resolve().parents[1].joinpath('playlist_files_fixture.json').write_text(json.dumps(dict(libraries=libraries,assets=assets,cases=cases),ensure_ascii=False,indent=2)+'\n',encoding='utf-8')
print(f'Generated {len(cases)} actual Python M3U contracts')
