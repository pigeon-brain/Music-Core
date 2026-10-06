"""Actual Python PlaylistCommit input and immutable receipt-hash oracle.

Run from the repository with its existing Python dependencies:
  python server-go/integration/offline_playlist_fixture.py .
Only synthetic documents are validated; no DB/server is opened.
"""
import hashlib,json,sys,copy
from pathlib import Path
root=Path(sys.argv[1]);sys.path.insert(0,str(root))
from core.offline_playlists import PlaylistCommit
playlist='00000000-0000-4000-8000-000000000103'
asset='00000000-0000-4000-8000-000000000102'
base={'operation_id':'00000000-0000-4000-8000-000000000104','user_id':'synthetic-reader','expected_version':0,'name':'  합성 🎵  ','entries':[asset,asset]}
rule={'kind':'condition','field':'title','op':'contains','value':'Synthetic'}
cases=[]
def add(name,changes=None,drop=None):
 body=copy.deepcopy(base)
 if changes:body.update(changes)
 if drop:body.pop(drop)
 raw=json.dumps(body,ensure_ascii=False,separators=(',',':'))
 try:
  model=PlaylistCommit.model_validate_json(raw);value=model.model_dump(mode='json');valid=True
  payload=dict(value)
  if model.origin is None:payload.pop('origin')
  if model.kind=='STATIC':
   for k in ('kind','rule','sort_by','limit'):payload.pop(k)
  canonical=json.dumps({'playlist_id':playlist,**payload},sort_keys=True,separators=(',',':'))
  digest=hashlib.sha256(canonical.encode()).hexdigest()
 except ValueError:value=None;digest=None;valid=False
 cases.append({'name':name,'raw':raw,'valid':valid,'normalized':value,'digest':digest})
add('static legacy duplicates unicode')
add('smart defaults',{'kind':'SMART','rule':rule,'entries':[]})
add('smart explicit null defaults',{'kind':'SMART','rule':rule,'entries':[],'sort_by':None,'limit':None})
add('smart explicit settings',{'kind':'SMART','rule':rule,'entries':[],'sort_by':'added_at','limit':'1_000'})
add('origin',{'origin':{'source_id':'00000000-0000-4000-8000-000000000101','external_id':'remote','preview_revision':'a'*64,'skip_unmatched':'true'}})
for key in ('operation_id','user_id','expected_version','name'):add('missing '+key,drop=key)
for key,value in [('name',''),('name','\u001c\u3000\n'),('name','x'*201),('user_id',''),('user_id','x'*101),('user_id',None),('operation_id','wrong'),('operation_id',123),('kind',None),('kind','wrong'),('expected_version',-1),('expected_version',None),('expected_version',1.2),('expected_version','1e1'),('entries',None),('entries',['wrong']),('entries',[123]),('entries',[asset]*5001),('rule',rule),('sort_by','title'),('limit',100),('unknown',True)]:add('invalid '+key+' '+str(value)[:30],{key:value})
for key,value in [('expected_version',True),('expected_version','1_000'),('expected_version',1.0),('expected_version',10**100),('entries',[]),('origin',None),('operation_id','{00000000-0000-4000-8000-000000000104}'),('entries',['00000000000040008000000000000102']),('name','<name>\u2028\n')]:add('coercion '+key+' '+str(value)[:25],{key:value})
for key,value in [('rule',None),('entries',[asset]),('sort_by',''),('sort_by','wrong'),('limit',0),('limit',5001),('rule',{'kind':'all','children':[]}),('rule',{'kind':'condition','field':'year','op':'gt','value':True})]:
 change={'kind':'SMART','rule':rule,'entries':[]};change[key]=value;add('smart invalid '+key+' '+str(value),change)
origin={'source_id':'00000000-0000-4000-8000-000000000101','external_id':'remote','preview_revision':'a'*64,'skip_unmatched':False}
for key,value in [('source_id','wrong'),('external_id',''),('external_id','x'*501),('preview_revision','A'*64),('skip_unmatched',None),('unknown',1)]:
 row=dict(origin);row[key]=value;add('origin invalid '+key,{'origin':row})
(root/'server-go/offline_playlists_input_fixture.json').write_text(json.dumps(cases,ensure_ascii=False,indent=2)+'\n')
print('Actual Python contract cases:',len(cases),'valid:',sum(x['valid'] for x in cases))
