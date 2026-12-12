"""Original Python artist edit contracts; synthetic SQLite, no files/network."""
import copy
import hashlib
import json
import sys
from pathlib import Path
from sqlalchemy import create_engine
from sqlalchemy.orm import Session
sys.path.insert(0,str(Path(__file__).resolve().parents[2]))
from core.models import Base,Library,FileAsset,Recording,Release,ReleaseTrack,ArtistIndex
from core.artists import index_asset
from core.artist_routes import CreditsInput,SplitInput,EvidenceResetInput

engine=create_engine('sqlite://')
Base.metadata.create_all(engine)
db=Session(engine)
library='00000000-0000-4000-8000-000000000101'
db.add(Library(id=library,name='Synthetic',root='synthetic:',root_identity='synthetic',status='complete'))
tags={'artist':['合成 & Other'],'album_artist':['Synthetic Album Artist'],'title':'Synthetic','album':'Synthetic Album'}
raw={'ARTIST':['合成 & Other'],'COMPOSER':['Synthetic Composer']}
ident='00000000-0000-4000-8000-000000000102'
db.add(Recording(id=ident));db.add(Release(id=ident,library_id=library,grouping_key=ident,title='Synthetic'))
db.add(ReleaseTrack(id=ident,release_id=ident,recording_id=ident))
asset=FileAsset(id=ident,library_id=library,release_track_id=ident,relative_path='Synthetic.flac',size='1',mtime_ns='1',content_hash='synthetic',tags=tags,raw_tags=raw,search_text='synthetic')
db.add(asset);db.commit()
def snapshot(row):
 return None if row is None else dict(SourceHash=row.source_hash,Values=copy.deepcopy(row.values),FileCredits=copy.deepcopy(row.file_credits),Override=copy.deepcopy(row.override),Version=row.version)
cases=[]
def add(name,mode,expected,credits=None,evidence=None,resolution=None):
 old=db.get(ArtistIndex,ident)
 case=dict(name=name,mode=mode,input={'expected_version':expected},old=snapshot(old))
 if mode=='credits':case['input']['credits']=credits
 if evidence is not None:case['evidence']=evidence
 if resolution is not None:case['resolution']=resolution
 try:
  row=index_asset(db,asset,override_change=mode=='credits',override=credits,expected=expected,evidence_change=mode!='credits',evidence=evidence,resolution=resolution)
  db.flush();case['expected']=snapshot(row);db.commit()
 except Exception as e:
  db.rollback();case['status']=getattr(e,'status_code',500)
 cases.append(case)
add('initialize manual credits','credits',0,[{'name':'Synthetic A','role':'primary','musicbrainz_id':None},{'name':'Synthetic B','role':'featured','musicbrainz_id':'00000000-0000-4000-8000-000000000120'}])
add('lost response replay with stale version','credits',0,copy.deepcopy(cases[-1]['input']['credits']))
add('stale different write rejected','credits',0,[{'name':'Different','role':'primary','musicbrainz_id':None}])
add('clear manual and resolve known collaboration','credits',1,None,resolution=[['合成','Other'],{},[]])
add('empty manual deliberately hides credits','credits',2,[])
add('empty manual replay','credits',0,[])
add('clear empty manual restores file roles','credits',3,None)
source_hash=hashlib.sha256(json.dumps([tags,raw],sort_keys=True,ensure_ascii=False).encode()).hexdigest()
evidence={'source_hash':source_hash,'credits':[{'name':'Confirmed Synthetic','role':'primary','musicbrainz_id':'00000000-0000-4000-8000-000000000121','source':'musicbrainz','position':0}],'evidence':{'recording_id':'00000000-0000-4000-8000-000000000122','source_urls':['https://musicbrainz.org/recording/00000000-0000-4000-8000-000000000122']}}
add('confirmed evidence replaces only supplied role','evidence',4,evidence=evidence)
add('identical evidence no second write','evidence',5,evidence=evidence)
add('manual override keeps file evidence separately','credits',5,[{'name':'Manual Again','role':'primary','musicbrainz_id':None}])
add('clear manual returns confirmed evidence','credits',6,None)
add('reset evidence returns file credits','evidence',7)
add('reset absent evidence no write','evidence',8)
validation=[]
for name,mode,payload in [
 ('trim name and UUID','credits',{'expected_version':0,'credits':[{'name':'  합성  ','role':'primary','musicbrainz_id':'00000000-0000-4000-8000-000000000120'}]}),
 ('null override','credits',{'expected_version':1,'credits':None}),
 ('missing required credits','credits',{'expected_version':1}),
 ('unknown top field','credits',{'expected_version':1,'credits':None,'extra':True}),
 ('blank name','credits',{'expected_version':1,'credits':[{'name':'  ','role':'primary'}]}),
 ('unknown role','credits',{'expected_version':1,'credits':[{'name':'A','role':'unknown'}]}),
 ('unknown credit field','credits',{'expected_version':1,'credits':[{'name':'A','role':'primary','source':'file'}]}),
 ('Unicode duplicate split','split',{'names':['Ａ','a'],'expected_revision':'a'*64}),
 ('Unicode distinct split','split',{'names':['合成','Other'],'expected_revision':'a'*64}),
 ('reviewed split','split',{'names':['合成','Other'],'expected_revision':'a'*64,'preview_revision':'b'*64}),
 ('invalid split preview hash','split',{'names':['合成','Other'],'expected_revision':'a'*64,'preview_revision':'z'*64}),
 ('null split preview hash','split',{'names':['合成','Other'],'expected_revision':'a'*64,'preview_revision':None}),
 ('negative expected','evidence',{'expected_version':-1}),
]:
 case=dict(name=name,mode=mode,input=payload)
 try:
  model={'credits':CreditsInput,'split':SplitInput,'evidence':EvidenceResetInput}[mode]
  case['expected']=model.model_validate(payload).model_dump(mode='json',exclude_unset=mode=='split')
 except Exception:case['status']=422
 validation.append(case)
from unittest.mock import patch
from core.artist_details import fetch_info,_search_candidates
info_cases=[]
for name,relations,responses,ident in [
 ('no invented biography or image',[],{},'00000000-0000-4000-8000-000000000120'),
 ('Wikipedia biography image and attribution',[{'type':'wikipedia','url':{'resource':'https://ko.wikipedia.org/wiki/합성_가수'}},{'type':'official homepage','url':{'resource':'https://synthetic.invalid/artist'}}],{'ko.wikipedia.org':{'query':{'pages':{'1':{'extract':'Synthetic biography','thumbnail':{'source':'https://upload.wikimedia.org/synthetic.jpg'}}}}}},'00000000-0000-4000-8000-000000000120'),
 ('Wikipedia failure keeps public MusicBrainz facts',[{'type':'wikipedia','url':{'resource':'http://en.wikipedia.org/wiki/Synthetic'}}],{},'00000000-0000-4000-8000-000000000120'),
 ('Wikidata chooses Korean sitelink',[{'type':'wikidata','url':{'resource':'https://www.wikidata.org/wiki/Q12'}}],{'www.wikidata.org':{'entities':{'Q12':{'sitelinks':{'enwiki':{'title':'English'},'kowiki':{'title':'합성 가수'}}}}},'ko.wikipedia.org':{'query':{'pages':{'1':{'extract':'Synthetic Korean','thumbnail':{'source':'https://other.invalid/image.jpg'}}}}}},'00000000-0000-4000-8000-000000000120'),
 ('MusicBrainz mismatched identity',[],{},'00000000-0000-4000-8000-000000000121'),
]:
 value={'id':'00000000-0000-4000-8000-000000000120','type':'Person','country':'KR','area':{'name':'Synthetic Area'},'life-span':{'begin':'2000'},'disambiguation':'Synthetic only','relations':relations}
 def read(url,params=None):
  from urllib.parse import urlsplit
  return responses[urlsplit(url).hostname]
 case={'name':name,'id':ident,'value':value,'responses':responses}
 try:
  with patch('core.artist_details._musicbrainz',return_value=value),patch('core.artist_details._read_json',side_effect=read):case['expected']=fetch_info(ident)
 except ValueError:case['status']=502
 info_cases.append(case)
search_value={'artists':[{'id':'00000000-0000-4000-8000-000000000120','name':'Synthetic','country':'KR'},{'id':'00000000-0000-4000-8000-000000000120','name':'duplicate'},{'id':'wrong','name':'bad'}]}
with patch('core.artist_details._musicbrainz_read',return_value=search_value):search_expected=_search_candidates('A + B / 合成')
Path(__file__).resolve().parents[1].joinpath('artist_edits_fixture.json').write_text(json.dumps({'tags':tags,'raw':raw,'cases':cases,'validation':validation,'info_cases':info_cases,'search':{'query':'A + B / 合成','value':search_value,'expected':search_expected}},ensure_ascii=False,indent=2)+'\n')
db.close();engine.dispose()
print('Generated',len(cases),'original artist index,',len(validation),'input,',len(info_cases)+1,'public metadata contracts')
