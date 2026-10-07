"""Export the original FastAPI schema/routes without a server or user config.

Explicit in-memory SQLite and test-owned temporary cache directories are used.
The application lifespan is never started; no library/provider is contacted.
"""
import json
import sys
import tempfile
import warnings
from pathlib import Path
from fastapi.routing import APIRoute

ROOT=Path(__file__).resolve().parents[2]
sys.path.insert(0,str(ROOT))
from core.api import create_app
from core.settings import Settings

with tempfile.TemporaryDirectory(prefix='musiccore-api-schema-') as tmp:
    settings=Settings(database_url='sqlite:///:memory:',admin_token='synthetic-schema-not-a-real-owner-token',
        allowed_roots=[],transcode_cache_dir=tmp+'/transcodes',artwork_cache_dir=tmp+'/artwork',artwork_precache=False)
    app=create_app(settings)
    routes=[dict(path=r.path,methods=sorted(r.methods),schema=r.include_in_schema) for r in app.routes if isinstance(r,APIRoute)]
    with warnings.catch_warnings():
        warnings.simplefilter('ignore',UserWarning) # Original multi-method operation IDs.
        schema=app.openapi()
    app.state.engine.dispose()
    schema['x-musiccore-contract-source']='core.api.create_app: explicit synthetic Settings; Python runtime not required by Go'
    target=ROOT/'server-go/schema/api_contract.json'
    target.write_text(json.dumps(schema,ensure_ascii=False,separators=(',',':'))+'\n',encoding='utf8')
    (ROOT/'server-go/api_routes_fixture.json').write_text(json.dumps(routes,ensure_ascii=False,separators=(',',':'))+'\n',encoding='utf8')
    print(f'{len(routes)} original registered routes, {sum(len(r["methods"]) for r in routes)} method/path contracts, OpenAPI bytes {target.stat().st_size}')
