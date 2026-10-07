"""Run the original read-only Python sync against isolated in-memory catalogs."""
import json
import sys
from pathlib import Path
from sqlalchemy import create_engine, select, UniqueConstraint
from sqlalchemy.orm import Session

sys.path.insert(0,str(Path(__file__).resolve().parents[2]))
from core.models import Base, Library, FileAsset, ProviderMapping, ProviderUserState
from core.sync import path_key, source_path_key, sync_state, INSTANCE

# Only this process's disposable metadata drops the path uniqueness constraint
# to exercise the original defensive branch for a damaged legacy catalog.
for c in list(FileAsset.__table__.constraints):
    if isinstance(c,UniqueConstraint): FileAsset.__table__.constraints.remove(c)

cases=[]
base=[dict(ID='a',Path='Album/a.flac',Status='available',Size='8',Hash='synthetic'),
      dict(ID='b',Path='Duplicate.flac',Status='available',Size='8',Hash='synthetic'),
      dict(ID='c',Path='Duplicate.flac',Status='available',Size='8',Hash='synthetic'),
      dict(ID='d',Path='Missing.flac',Status='missing',Size='8',Hash='synthetic'),
      dict(ID='e',Path='Caf\u00e9/e\u0301.flac',Status='available',Size='8',Hash='synthetic')]
def case(name,songs,*,assets=base,mappings=(),verify=False,root='',matches=None):
    engine=create_engine('sqlite:///:memory:');Base.metadata.create_all(engine)
    calls=[]
    class Provider:
        def songs(self): return iter(songs)
        def original_matches(self,id,size,hash):
            calls.append([id,str(size),hash]);return (matches or {}).get(id,True)
    with Session(engine) as db:
        db.add(Library(id='lib',name='synthetic',root='synthetic:',root_identity='synthetic'))
        for a in assets: db.add(FileAsset(id=a['ID'],library_id='lib',release_track_id='synthetic-track',relative_path=a['Path'],status=a['Status'],size=int(a['Size']),content_hash=a['Hash'],mtime_ns=1,tags={},raw_tags={},search_text='synthetic'))
        for m in mappings: db.add(ProviderMapping(instance=INSTANCE,external_id=m['External'],asset_id=m['Asset'],method=m['Method']))
        db.commit()
        result=sync_state(db,Provider(),'lib','owner',verify,root)
        output_mappings=sorted([dict(External=m.external_id,Asset=m.asset_id,Method=m.method) for m in db.scalars(select(ProviderMapping))],key=lambda m:m['External'])
        output_states=sorted([dict(Asset=s.asset_id,Values=s.values) for s in db.scalars(select(ProviderUserState))],key=lambda s:s['Asset'])
    engine.dispose()
    cases.append(dict(name=name,snapshot=dict(Assets=assets,Mappings=list(mappings)),songs=songs,verify=verify,root=root,matches=matches or {},counts=result,mappings=output_mappings,states=output_states,calls=calls))
def song(id,path='Album/a.flac',**state):return dict(id=id,path=path,**state)
def mapping(id,asset):return dict(External=id,Asset=asset,Method='manual')
case('unique raw state', [song('1',starred='2000',userRating=2.5,playCount=9007199254740993,played='2000-01-01')])
case('missing defaults vs null',[song('1'),song('2','Missing.flac',playCount=None)])
case('unmatched and ambiguous',[song('1','Duplicate.flac'),song('2','../Album/a.flac'),song('3','elsewhere.flac')])
case('absolute paths explicit root',[song('1','/music/Album/a.flac'),song('2','/music-other/Album/a.flac'),song('3','/music/../Album/a.flac')],root='/music')
case('absolute root absent',[song('1','/music/Album/a.flac')])
case('NFC exact case',[song('1','Cafe\u0301/\u00e9.flac'),song('2','album/a.flac')])
case('aliases disabled',[song('1'),song('2')])
case('aliases verified',[song('1',userRating=4),song('2',userRating=4)],verify=True)
case('aliases mismatch',[song('1'),song('2')],verify=True,matches={'2':False})
case('first mismatch short circuit',[song('1'),song('2')],verify=True,matches={'1':False})
case('aliases state conflict',[song('1',userRating=4),song('2',userRating=5)],verify=True)
case('partially mapped verified',[song('1'),song('2')],verify=True,mappings=[mapping('1','a')])
case('partially mapped verification disabled',[song('1'),song('2')],mappings=[mapping('1','a')])
case('partially mapped wrong asset',[song('1'),song('2')],verify=True,mappings=[mapping('1','d')])
case('already mapped aliases skip download',[song('1'),song('2')],verify=True,mappings=[mapping('1','a'),mapping('2','a')])
case('missing asset aliases no verify',[song('1','Missing.flac'),song('2','Missing.flac')],verify=True)
case('multiple asset candidates no verify',[song('1','Duplicate.flac'),song('2','Duplicate.flac')],verify=True)
case('mapped different paths same state',[song('1'),song('2','changed.flac')],mappings=[mapping('1','a'),mapping('2','a')])
case('mapped different paths conflict',[song('1',playCount=4),song('2','changed.flac',playCount=7)],mappings=[mapping('1','a'),mapping('2','a')])
case('mapped outside library',[song('1')],mappings=[mapping('1','outside')])
case('mapped missing file retained',[song('1','unused',starred=True)],mappings=[mapping('1','d')])
case('numeric equality aliases',[song('1',userRating=1,playCount=7),song('2',userRating=True,playCount=7.0)],verify=True)
case('null count conflicts with default',[song('1',playCount=None),song('2')],verify=True)
case('empty snapshot',[])

paths=[]
for raw in ['', '.', '  ', '../a','a/../b','a//./b','Album\\a.flac','Cafe\u0301/e\u0301.flac','A.flac','a.flac',' /a','//music/a','///music/a']:
    paths.append(dict(raw=raw,root='',key=path_key(raw),source=source_path_key(raw)))
for raw,root in [('/music/a','/music'),('/music-other/a','/music'),('/music','/music'),('/music/../a','/music'),('/music/a','music'),('//music/a','/music'),('//music/a','//music'),('/music/a','/music/../'),('/Cafe\u0301/a','/Caf\u00e9'),('/music/a','/music/./')]:
    paths.append(dict(raw=raw,root=root,key=path_key(raw),source=source_path_key(raw,root)))
target=Path(__file__).resolve().parents[1]/'legacy_navidrome_fixture.json'
target.write_text(json.dumps(dict(cases=cases,paths=paths),ensure_ascii=False,separators=(',',':'))+'\n',encoding='utf-8')
print(f'{len(cases)} original sync results; {len(paths)} path results')
