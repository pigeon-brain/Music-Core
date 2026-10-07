"""Generate PostgreSQL upgrade SQL and structural oracles from actual Alembic.

Only an explicitly supplied musiccore_go_probe_* database is accepted. Every
object is in a new test-owned schema that is dropped even after a failed run.
The one Python data migration is marked for the separate Go backfill; the same
original function is executed online to validate its DDL and receipt behavior.
"""
import argparse
import ast
import copy
import hashlib
import importlib.util
import io
import json
import sys
import uuid
from pathlib import Path
from urllib.parse import urlsplit
from alembic.migration import MigrationContext
from alembic.operations import Operations
from sqlalchemy import create_engine, text

ROOT=Path(__file__).resolve().parents[2]
sys.path.insert(0,str(ROOT))
parser=argparse.ArgumentParser()
parser.add_argument('--database-url',required=True)
args=parser.parse_args()
url=urlsplit(args.database_url)
if url.scheme not in ('postgresql','postgresql+psycopg') or not url.path.lstrip('/').startswith('musiccore_go_probe_'):parser.error('Only an explicitly selected disposable PostgreSQL database is allowed.')
modules={}
for p in sorted((ROOT/'migrations/versions').glob('*.py')):
    spec=importlib.util.spec_from_file_location('fixture_'+p.stem,p);m=importlib.util.module_from_spec(spec);spec.loader.exec_module(m)
    assert not m.branch_labels and not m.depends_on
    modules[m.revision]=(m,p)
chain=[];previous=None
while len(chain)<len(modules):
    nexts=[(m,p) for m,p in modules.values() if m.down_revision==previous]
    assert len(nexts)==1,'Migration chain must remain linear'
    m,p=nexts[0];chain.append((m,p));previous=m.revision
assert previous=='c81925a30f62'
inspect=(ROOT/'server-go/schema/inspect.sql').read_text()
steps=[]
for m,p in chain:
    buf=io.StringIO();mc=MigrationContext.configure(dialect_name='postgresql',opts={'as_sql':True,'output_buffer':buf,'literal_binds':True})
    with Operations.context(mc):
        if m.revision=='c8b472b681fa':
            tree=ast.parse(p.read_text());f=copy.deepcopy(next(n for n in tree.body if isinstance(n,ast.FunctionDef) and n.name=='upgrade'))
            f.body=f.body[:1] # op.create_table; online-only row iteration follows.
            ns=dict(vars(m));exec(compile(ast.Module(body=[f],type_ignores=[]),str(p),'exec'),ns);ns['upgrade']()
        else:m.upgrade()
    sql=buf.getvalue()
    assert sql and not any(x in sql.upper() for x in ('BEGIN;','COMMIT;','ROLLBACK;','DROP TABLE','TRUNCATE '))
    steps.append(dict(revision=m.revision,parent=m.down_revision or '',source=p.name,source_sha256=hashlib.sha256(p.read_bytes().replace(b'\r\n',b'\n')).hexdigest(),sql=sql,backfill=m.revision=='c8b472b681fa'))
schema='musiccore_migration_fixture_'+uuid.uuid4().hex
engine=create_engine(args.database_url.replace('postgresql://','postgresql+psycopg://',1))
receipt_oracle=[]
try:
    with engine.begin() as c:
        c.exec_driver_sql('CREATE SCHEMA "'+schema+'"')
        c.exec_driver_sql('SET LOCAL search_path TO "'+schema+'"')
        c.exec_driver_sql('CREATE TABLE alembic_version(version_num varchar(32) NOT NULL, CONSTRAINT alembic_version_pkc PRIMARY KEY(version_num))')
        for step,(m,p) in zip(steps,chain):
            if step['backfill']:
                c.exec_driver_sql("INSERT INTO libraries(id,name,root,root_identity,status,scan_report) VALUES('synthetic-library','Synthetic','synthetic:','synthetic','complete','{}')")
                jobs=[('01','2000-01-01','applied',{'library_id':'synthetic-library','source':'MusicBee XML'},{'applied':3}),
                    ('02','2000-01-02','applied',{'library_id':'synthetic-library','source':'Navidrome'},{'applied':2}),
                    ('03','2000-01-03','applied',{'library_id':'synthetic-library','source':'MusicBee CSV'},{'applied':4,'estimated_time':False}),
                    ('04','2000-01-04','preview',{'library_id':'synthetic-library','source':'MusicBee CSV'},None),
                    ('05','2000-01-05','applied',{'library_id':'deleted-library','source':'MusicBee CSV'},{'applied':9}),
                    ('06','2000-01-06','applied',{'library_id':'synthetic-library'},None)]
                for id,created,status,snapshot,result in jobs:
                    c.execute(text('INSERT INTO state_imports(id,user_id,created_at,status,snapshot,result) VALUES(:id,\'synthetic-owner\',:created,:status,CAST(:snapshot AS json),CAST(:result AS json))'),dict(id=id,created=created,status=status,snapshot=json.dumps(snapshot),result=json.dumps(result)))
            with Operations.context(MigrationContext.configure(c)):m.upgrade()
            c.execute(text('DELETE FROM alembic_version'))
            c.execute(text('INSERT INTO alembic_version VALUES(:revision)'),dict(revision=m.revision))
            structural='\n'.join(c.execute(text(inspect)).scalars())+'\n'
            step['schema_sha256']=hashlib.sha256(structural.encode()).hexdigest()
            if step['backfill']:
                receipt_oracle=[dict(r) for r in c.execute(text('SELECT * FROM state_import_receipts ORDER BY user_id,library_id,service')).mappings()]
        c.exec_driver_sql('DROP SCHEMA "'+schema+'" CASCADE')
finally:engine.dispose()
output=ROOT/'server-go/schema/upgrade_manifest.json'
output.write_text(json.dumps(dict(head=previous,steps=steps,receipt_oracle=receipt_oracle),ensure_ascii=False,separators=(',',':'))+'\n',encoding='utf8')
print(f'{len(steps)} actual migrations, structural signatures and original receipt backfill oracle; temporary schema removed')
