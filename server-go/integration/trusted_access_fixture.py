"""Original Python trust decisions, synthetic requests and local identities only."""
import copy
import json
import sys
from pathlib import Path
from types import SimpleNamespace
root = Path(__file__).resolve().parents[2]
sys.path.insert(0,str(root))
from core.access import TrustedAccess
from fastapi import Request, HTTPException

settings = dict(local_origins=["http://127.0.0.1:8780","http://localhost:8780"], tailscale_origins=["https://tail-example.ts.net:8443"], tailscale_user_ids=["42"],tailscale_node_ids=["n-approved-tagged"],tailscale_cli="synthetic-cli-unused")
base = {"Node":{"ID":7,"StableID":"n-owner-device","User":42,"Addresses":["100.90.80.70/32"],"KeyExpiry":"2999-01-01T00:00:00Z"},"UserProfile":{"ID":42}}
serve = {"X-Forwarded-For":"100.90.80.70","X-Forwarded-Host":"tail-example.ts.net:8443","X-Forwarded-Proto":"https","X-Music-Core-Request":"controller"}
cases=[]
def capture(name, peer="127.0.0.1", host="127.0.0.1:8780", method="GET", headers=None, identity=base):
    h={"Host":host,**(headers or {})}
    request=Request(dict(type="http",http_version="1.1",scheme="http",method=method,path="/api/status",root_path="",query_string=b"",server=("127.0.0.1",8780),client=(peer,10000),headers=[(k.lower().encode(),str(v).encode()) for k,v in h.items()]))
    access=TrustedAccess(SimpleNamespace(**settings));access.whois=lambda address:copy.deepcopy(identity)
    row=dict(name=name,peer=peer,method=method,headers=h,identity=identity)
    try:row["mode"]=access.mode(request) or ""
    except HTTPException as e:row["status"]=e.status_code
    cases.append(row)
capture("local approved")
capture("local mapped IPv6",peer="::ffff:127.0.0.1")
capture("local IPv6 transport",peer="::1",host="localhost:8780")
capture("remote direct",peer="192.0.2.10")
capture("tailnet direct",peer="100.90.80.70",headers=serve)
capture("DNS rebind",host="evil.invalid")
capture("wrong browser origin",headers={"Origin":"https://evil.invalid"})
capture("cross site",headers={"Sec-Fetch-Site":"cross-site"})
capture("missing write marker",method="POST")
capture("local approved write",method="POST",headers={"X-Music-Core-Request":"controller","Origin":"http://127.0.0.1:8780/"})
capture("fake forwarded local",headers={"X-Forwarded-For":"127.0.0.1"})
capture("fake display login",headers={"Tailscale-User-Login":"synthetic-invalid"})
capture("verified Serve",headers=serve)
capture("verified Serve write",method="POST",headers={**serve,"Origin":"https://tail-example.ts.net:8443"})
capture("Serve wrong browser origin",headers={**serve,"Origin":"https://evil.invalid"})
capture("Serve missing write marker",method="POST",headers={k:v for k,v in serve.items() if k!="X-Music-Core-Request"})
capture("Funnel marker",headers={**serve,"Tailscale-Funnel-Request":"?1"})
capture("Funnel empty marker",headers={**serve,"Tailscale-Funnel-Request":""})
capture("Serve unconfigured origin",headers={**serve,"X-Forwarded-Host":"tail-example-2.ts.net"})
capture("Serve chained address",headers={**serve,"X-Forwarded-For":"100.90.80.70, 100.90.80.71"})
capture("Serve outside tailnet",headers={**serve,"X-Forwarded-For":"192.0.2.10"})
capture("Serve unknown identity",headers=serve,identity=None)
for name,changes,profile in [("other user",{"User":99},{"ID":99}),("profile mismatch",{}, {"ID":99}), ("expired node",{"Expired":True},None), ("wrong addresses",{"Addresses":["100.80.70.60/32"]},None), ("expired key",{"KeyExpiry":"2000-01-01T00:00:00Z"},None), ("invalid key",{"KeyExpiry":"invalid"},None), ("zero key",{"KeyExpiry":"0001-01-01T00:00:00Z"},None), ("missing ID",{"ID":None},None), ("unenrolled tagged",{"Tags":["tag:server"]},None),("enrolled tagged",{"Tags":["tag:server"],"StableID":"n-approved-tagged"},None),("malformed address",{"Addresses":["invalid"]},None), ("verified tail IPv6",{"Addresses":["fd7a:115c:a1e0::42/128"]},None)]:
    value=copy.deepcopy(base);value["Node"].update(changes)
    if profile is not None:value["UserProfile"]=profile
    capture(name,headers={**serve,**({"X-Forwarded-For":"fd7a:115c:a1e0::42"} if name=="verified tail IPv6" else {})},identity=value)
Path(root/"server-go/trusted_access_fixture.json").write_text(json.dumps(dict(settings=settings,cases=cases),ensure_ascii=False,indent=2)+"\n")
print("Captured",len(cases),"original Python trust decisions")
