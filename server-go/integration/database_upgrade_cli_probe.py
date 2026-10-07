"""Exercise actual Go maintenance CLI against synthetic historical PostgreSQL.

Requires psycopg for fixture setup only. Go -database-plan/-upgrade-database
perform their work without a Python server or token. Every test schema is new
and removed; evidence contains counts and outcomes, never DB URLs or auth.
"""
import argparse
import hashlib
import json
import os
import subprocess
import uuid
from pathlib import Path
from urllib.parse import parse_qsl,urlsplit,urlunsplit,urlencode
import psycopg

ROOT=Path(__file__).resolve().parents[2]
parser=argparse.ArgumentParser()
parser.add_argument('--binary',type=Path,required=True)
parser.add_argument('--database-url',required=True)
parser.add_argument('--evidence-dir',type=Path,required=True)
args=parser.parse_args()
url=urlsplit(args.database_url)
if url.scheme!='postgresql' or not url.path.lstrip('/').startswith('musiccore_go_probe_'):parser.error('Only a disposable PostgreSQL database is allowed.')
if url.password:parser.error('This synthetic fixture does not accept a password-bearing URL.')
run=args.evidence_dir.resolve();run.mkdir(parents=True,mode=0o700,exist_ok=False)
binary=args.binary.resolve();bundle=json.loads((ROOT/'server-go/schema/upgrade_manifest.json').read_text())
schemas=[];checks=[];result={'checks':checks}
def check(name):checks.append(name);print('PASS',name,flush=True)
def cli(schema,operation,success=True):
    params=[(k,v) for k,v in parse_qsl(url.query) if k!='options'];params.append(('options','-csearch_path='+schema))
    env=dict(os.environ,MUSIC_DATABASE_URL=urlunsplit(url._replace(query=urlencode(params))),MUSIC_CORE_TOKEN='')
    p=subprocess.run([str(binary),operation],env=env,stdout=subprocess.PIPE,stderr=subprocess.PIPE,timeout=60)
    assert (p.returncode==0)==success,(operation,'unexpected exit',p.returncode)
    assert args.database_url.encode() not in p.stdout+p.stderr,'DB configuration leaked'
    return json.loads(p.stdout) if success else None
def fixture(connection,index):
    schema='musiccore_upgrade_cli_'+uuid.uuid4().hex;schemas.append(schema)
    with connection.transaction():
        connection.execute('CREATE SCHEMA '+schema);connection.execute('SET LOCAL search_path TO '+schema)
        connection.execute('CREATE TABLE alembic_version(version_num varchar(32) NOT NULL,CONSTRAINT alembic_version_pkc PRIMARY KEY(version_num))')
        for step in bundle['steps'][:index+1]:connection.execute(step['sql'])
        connection.execute('INSERT INTO alembic_version VALUES(%s)',(bundle['steps'][index]['revision'],))
        connection.execute("INSERT INTO libraries(id,name,root,root_identity,status,scan_report) VALUES('synthetic-library','Synthetic','synthetic:','synthetic','complete','{}')")
        connection.execute("INSERT INTO recordings VALUES('synthetic-recording')")
        connection.execute("INSERT INTO releases VALUES('synthetic-release','synthetic-library','synthetic-group','合成 🎵')")
        connection.execute("INSERT INTO release_tracks VALUES('synthetic-track','synthetic-release','synthetic-recording')")
        connection.execute("INSERT INTO file_assets(id,library_id,release_track_id,relative_path,size,mtime_ns,content_hash,status,tags,raw_tags,search_text,added_at) VALUES('synthetic-asset','synthetic-library','synthetic-track','Album/a.flac','8','1','synthetic-hash','available','{\"title\":[\"合成\"],\"large\":9007199254740993}','{\"ARTIST\":[\"Literal & Credit\"]}','synthetic','2000')")
        connection.execute("INSERT INTO api_tokens VALUES('synthetic-token','synthetic-owner','synthetic-digest','[\"synthetic-library\"]',true)")
        connection.execute("INSERT INTO playlists VALUES('synthetic-list','synthetic-owner','合成 🎵','STATIC','null','[\"synthetic-asset\",\"synthetic-asset\"]','title',100,7)")
        connection.execute("INSERT INTO provider_mappings VALUES('synthetic-map','navidrome-primary','synthetic-external','synthetic-asset','manual')")
        connection.execute("INSERT INTO provider_user_state VALUES('navidrome-primary','synthetic-owner','synthetic-asset','{\"rating\":2.5,\"navidrome_play_count\":9007199254740993}','2000')")
        connection.execute("INSERT INTO state_imports VALUES('synthetic-import','synthetic-owner','2000-01-01','applied','{\"library_id\":\"synthetic-library\",\"source\":\"MusicBee CSV\"}','{\"applied\":3}')")
        connection.execute("INSERT INTO artist_indexes VALUES('synthetic-asset','synthetic-source','{}','{\"artist\":[\"Literal & Credit\"]}','{\"artist\":[\"Manual Artist\"]}',4)")
    return schema
def snapshot(connection,schema):
    with connection.transaction():
        connection.execute('SET LOCAL search_path TO '+schema)
        tables=[r[0] for r in connection.execute("SELECT relname FROM pg_class WHERE relnamespace=(SELECT oid FROM pg_namespace WHERE nspname=current_schema()) AND relkind='r' ORDER BY relname")]
        return {table:[r[0] for r in connection.execute('SELECT row_to_json(r) FROM '+table+' r ORDER BY row_to_json(r)::text')] for table in tables if table!='alembic_version'}
try:
    with psycopg.connect(args.database_url,autocommit=True) as c:
        try:
            schema=fixture(c,11);before=snapshot(c,schema)
            plan=cli(schema,'-database-plan')
            assert plan['current_revision']==bundle['steps'][11]['revision'] and len(plan['pending_revisions'])==14 and plan['applied'] is False
            assert snapshot(c,schema)==before
            check('actual Go read-only plan without Core token or HTTP server')
            upgraded=cli(schema,'-upgrade-database');assert upgraded['applied'] is True
            after=snapshot(c,schema)
            for table,rows in before.items():
                assert len(rows)==len(after[table]),table
                for old,new in zip(rows,after[table]):assert all(new[k]==v for k,v in old.items()),table
            check('historical CLI upgrade preserves all original rows and column values')
            receipt=after['state_import_receipts'][0]
            assert receipt['service']=='musicbee' and receipt['summary']=={'applied':3,'estimated_time':True}
            check('actual CLI original completed-import receipt backfill')
            assert len(after)==42-1 # All canonical tables, excluding revision marker.
            head=cli(schema,'-database-plan');assert head['current_revision']==bundle['head'] and head['pending_revisions']==[]
            check('actual CLI reaches canonical 42-table Alembic head')
            cli(schema,'-upgrade-database');assert snapshot(c,schema)==after
            check('repeat maintenance preserves auth grants duplicates manual artist and provider state')
            c.execute('SELECT pg_advisory_lock(714260102)')
            try:cli(schema,'-upgrade-database',False)
            finally:c.execute('SELECT pg_advisory_unlock(714260102)')
            assert snapshot(c,schema)==after;check('actual CLI rejects active Go database owner')
            c.execute('UPDATE '+schema+".alembic_version SET version_num='unknown'");cli(schema,'-upgrade-database',False)
            assert snapshot(c,schema)==after;check('unknown historical marker rejected without row changes')
            bad=fixture(c,16)
            c.execute('UPDATE '+bad+".state_imports SET snapshot='{\"library_id\":\"synthetic-library\",\"source\":null}'")
            bad_before=snapshot(c,bad);cli(bad,'-upgrade-database',False)
            assert snapshot(c,bad)==bad_before
            assert c.execute('SELECT version_num FROM '+bad+'.alembic_version').fetchone()[0]==bundle['steps'][16]['revision']
            check('actual CLI malformed backfill rolls back new tables data and revision together')
        finally:
            for schema in reversed(schemas):c.execute('DROP SCHEMA IF EXISTS '+schema+' CASCADE')
            check('all native CLI fixture schemas removed')
except Exception as e:
    result['error']=type(e).__name__
    raise
finally:
    (run/'result.json').write_text(json.dumps(result,ensure_ascii=False,indent=2))
    print('Evidence:',run/'result.json',flush=True)
