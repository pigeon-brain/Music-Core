"""Golden normalized inputs and receipt hashes from the actual Python model."""
import hashlib
import json
from pathlib import Path
from core.api import PreferenceInput
from pydantic import ValidationError

asset = 'synthetic-初音<&>🎵'
cases = []
inputs = [{'expected_version':v,'favorite':f} for v in (0,1,True,' 1_0 ','2.0',2.0) for f in (True,False,None,'YES',0)]
inputs += [{'expected_version':0,'rating':r} for r in (0,-0.0,.5,1,1.5,5,None)]
inputs += [{'expected_version':2,'rating':4,'operation_id':op} for op in (None,'{12345678-1234-5678-ABCD-1234567890AB}','urn:uuid:12345678-1234-5678-abcd-1234567890ab')]
inputs += [{'expected_version':0,'rating':r} for r in ('1.5',True,False,-1,5.5,.25,[],{})]
inputs += [{},{'favorite':True},{'expected_version':0},{'expected_version':-1,'favorite':True},
           {'expected_version':0,'favorite':True,'extra':1},{'expected_version':0,'favorite':'maybe'},
           {'expected_version':0,'favorite':True,'operation_id':'bad'}]
for body in inputs:
    try:
        value = PreferenceInput.model_validate(body).model_dump(mode='json',exclude_unset=True)
        digest = hashlib.sha256(json.dumps({'asset_id':asset,**value},sort_keys=True).encode()).hexdigest()
        cases.append({'input':body,'valid':True,'normalized':value,'hash':digest})
    except ValidationError:
        cases.append({'input':body,'valid':False})
Path('server-go/preferences_input_fixture.json').write_text(json.dumps({'asset':asset,'cases':cases},ensure_ascii=False,indent=2)+'\n',encoding='utf-8')
