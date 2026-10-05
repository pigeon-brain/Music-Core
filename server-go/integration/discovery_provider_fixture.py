"""Synthetic wire responses through the actual Python Navidrome adapter."""
import json
from pathlib import Path
import httpx
from core.providers import NavidromeAdapter

extension={"status":"ok","openSubsonicExtensions":[{"name":"sonicSimilarity","versions":[1]}]}
match=lambda rows:{"status":"ok","sonicMatch":rows}
row=lambda id,score:{"entry":{"id":id},"similarity":score}
cases=[]
def collect(name,roots,limit=1000):
    calls=[]
    def respond(request):
        from urllib.parse import parse_qs
        form=parse_qs(request.content.decode())
        calls.append({"method":request.url.path.split('/')[-1],"id":form.get('id'),"count":form.get('count')})
        return httpx.Response(200,json={"subsonic-response":roots[min(len(calls)-1,len(roots)-1)]})
    adapter=NavidromeAdapter('http://synthetic.invalid','fixture-user','fixture-password',httpx.MockTransport(respond))
    result={"name":name,"roots":roots,"limit":limit}
    try: result['expected']=adapter.sonic_candidates('fixture-song',limit)
    except ValueError: result['invalid']=True
    result['calls']=calls
    cases.append(result)

collect('valid',[extension,match([row('a',1),row('b',0),row('a',.5)])])
collect('mixed',[extension,match([None,3,[],{},row('a',True),row('b','0.2'),row('c',-1),row('d',2),row(None,.1),row('',.25),row('unicode曲',.125),row('a',0)])])
collect('limit-low',[extension,match([])],-1)
collect('limit-high',[extension,match([])],100000)
collect('first-1000',[extension,match([row(str(i),.5) for i in range(1002)])])
for name,versions in [('float',[1.0]),('bool',[True]),('string',['1']),('missing',[]),('wrong',[2])]:
    collect('extension-'+name,[{"status":"ok","openSubsonicExtensions":[None,{}, {"name":"other","versions":[1]}, {"name":"sonicSimilarity","versions":versions}]},match([])])
for name,value in [('null',None),('object',{}),('string','bad'),('missing',False)]:
    collect('matches-'+name,[extension,match(value) if value is not False else {"status":"ok"}])
collect('api-failure',[{"status":"failed","error":{"code":40}}])
path=Path(__file__).resolve().parents[1]/'discovery_provider_fixture.json'
path.write_text(json.dumps({"cases":cases},ensure_ascii=False,separators=(',',':'))+'\n',encoding='utf-8')
print(json.dumps({"cases":len(cases)}))
