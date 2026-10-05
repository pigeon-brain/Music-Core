"""Actual Python ensure_current/create over synthetic in-memory ORM rows.

Only view serialization is replaced: the real assets() permission check runs
before capturing all stored columns. No server or remote database is opened.
"""
from contextlib import ExitStack
from copy import deepcopy
from datetime import datetime, timezone
import json
from pathlib import Path
from types import SimpleNamespace
from unittest.mock import patch
from uuid import UUID

from fastapi import HTTPException
from sqlalchemy import create_engine, delete
from sqlalchemy.exc import IntegrityError
from sqlalchemy.orm import Session
from core.models import Base, Library, Recording, Release, ReleaseTrack, FileAsset, PlaybackSession
from core.playback import NewSession, PlaybackService, install_playback_routes, _snapshot


def ident(number):
    return str(UUID(int=number))


NOW = datetime(2026,10,5,12,34,56,123456,tzinfo=timezone.utc)
PUBLIC,FOREIGN = ident(1),ident(2)
ASSET,MISSING,FOREIGN_ASSET = ident(10),ident(11),ident(12)
SESSION,OTHER_SESSION = ident(30),ident(31)
OWNER,OTHER = 'synthetic-session-owner','synthetic-session-other'
engine = create_engine('sqlite:///:memory:')
Base.metadata.create_all(engine)
db = Session(engine)
for library in (PUBLIC,FOREIGN):
    db.add(Library(id=library,name='Synthetic',root='synthetic/'+library,root_identity=library,status='ready'))
for id,library,status in ((ASSET,PUBLIC,'available'),(MISSING,PUBLIC,'missing'),(FOREIGN_ASSET,FOREIGN,'available')):
    release,recording,track = ident(int(UUID(id))+100),ident(int(UUID(id))+200),ident(int(UUID(id))+300)
    db.add(Release(id=release,library_id=library,grouping_key=release,title='Synthetic'))
    db.add(Recording(id=recording))
    db.add(ReleaseTrack(id=track,release_id=release,recording_id=recording))
    db.add(FileAsset(id=id,library_id=library,release_track_id=track,relative_path='synthetic/'+id+'.flac',
                     size='1',mtime_ns='1',content_hash='a'*64,status=status,tags={'title':'Synthetic'},raw_tags={},search_text='synthetic'))
db.commit()
service = PlaybackService('synthetic-session-secret')
service.clock = lambda:NOW.timestamp()


def capture(session,actor,row,**_):
    service.assets(session,actor,row.queue)  # Actual view's complete queue check.
    return _snapshot(row)


service.view = capture


class App:
    def __init__(self):
        self.routes = {}
    def route(self,path,**_):
        def register(function):
            self.routes[path] = function
            return function
        return register
    get = put = post = route


app = App()
install_playback_routes(app,service,lambda:None,lambda:None,None,None,None)
create = app.routes['/api/playback/sessions']
actors = {
    'regular':dict(user_id=OWNER,library_ids=[PUBLIC],admin=False),
    'narrow':dict(user_id=OWNER,library_ids=[],admin=False),
    'other':dict(user_id=OTHER,library_ids=[PUBLIC],admin=False),
    'admin':dict(user_id=OWNER,library_ids=[],admin=True),
}
cases=[]
fixed_uuid=iter(())


def uid_default(_):
    return next(fixed_uuid)


def add(name,action,session_id=None,session_name=None,actor='regular',existing=None,race=False):
    global fixed_uuid
    db.rollback()
    db.execute(delete(PlaybackSession))
    db.commit()
    fixed_uuid=iter([ident(1000+i) for i in range(20)])
    for values in existing or []:
        db.add(PlaybackSession(**deepcopy(values)))
    db.commit()
    seed = [_snapshot(row) for row in db.query(PlaybackSession).order_by(PlaybackSession.id)]
    # New session defaults have their own deterministic generation sequence.
    fixed_uuid=iter([ident(2000+i) for i in range(20)])
    record=dict(name=name,action=action,actor=actor,existing=seed,id=session_id,session_name=session_name)
    principal=SimpleNamespace(**actors[actor])
    try:
        if action == 'current':
            if race:
                commit=db.commit
                def competing_commit():
                    losing=next(row for row in db.new if isinstance(row,PlaybackSession))
                    db.expunge(losing)
                    db.add(PlaybackSession(id=ident(3000),owner_id=principal.user_id,name='기본 세션'))
                    commit()
                    db.add(losing)
                    commit()  # Actual owner/name unique violation and rollback.
                with patch.object(db,'commit',competing_commit):
                    result=service.ensure_current(db,principal)
            else:
                result=service.ensure_current(db,principal)
        else:
            result=create(NewSession(id=session_id,name=session_name),principal,db)
        record['row']=result
        if result['id'] not in {row['id'] for row in seed}:
            record['generated_columns']=['playback_id','playback_started_at','updated_at']
            if action == 'current':
                record['generated_columns'].append('id')
    except HTTPException as error:
        record['error']=dict(status=error.status_code,detail=error.detail)
    except IntegrityError:
        db.rollback()
        record['constraint_error']=True
    record['stored_count']=db.query(PlaybackSession).count()
    cases.append(record)


queue = [dict(id=ident(50),asset_id=ASSET,origin={'kind':'selection'}),
         dict(id=ident(51),asset_id=MISSING,origin={'kind':'selection'})]
with ExitStack() as stack:
    for key in ('id','playback_id'):
        stack.enter_context(patch.object(PlaybackSession.__table__.columns[key].default,'arg',uid_default))
    for key in ('playback_started_at','updated_at'):
        stack.enter_context(patch.object(PlaybackSession.__table__.columns[key].default,'arg',lambda _:NOW.isoformat()))
    add('current creates 31 defaults','current')
    add('current unique race recovers committed winner','current',race=True)
    add('current other owner independent','current',actor='other',existing=[dict(id=SESSION,owner_id=OWNER,name='기본 세션')])
    add('current reuses existing','current',existing=[dict(id=SESSION,owner_id=OWNER,name='기본 세션',queue=queue,version=7)])
    add('current other named row does not become default','current',existing=[dict(id=SESSION,owner_id=OWNER,name='Named')])
    add('current lost grant','current',actor='narrow',existing=[dict(id=SESSION,owner_id=OWNER,name='기본 세션',queue=queue)])
    add('current administrator ignores scope','current',actor='admin',existing=[dict(id=SESSION,owner_id=OWNER,name='기본 세션',queue=queue)])
    add('current deleted asset denied','current',actor='admin',existing=[dict(id=SESSION,owner_id=OWNER,name='기본 세션',queue=[dict(id=ident(52),asset_id=ident(999),origin={})])])
    for name in (' 合成 🎵 ','\t\n\r\u3000Name\u00a0\x1f','\u200b','기본 세션','Ａ Straße', 'x'*200):
        add('create strip '+repr(name),'create',SESSION,name)
    for name in (' ','\t\n\r\u3000\x1c\x1f'):
        add('create empty stripped '+repr(name),'create',SESSION,name)
    add('create exact existing','create',SESSION,' 合成 🎵 ',existing=[dict(id=SESSION,owner_id=OWNER,name='合成 🎵',queue=queue,version=9)])
    add('create existing name mismatch','create',SESSION,'Different',existing=[dict(id=SESSION,owner_id=OWNER,name='合成 🎵')])
    add('create existing owner mismatch','create',SESSION,'合成 🎵',existing=[dict(id=SESSION,owner_id=OTHER,name='合成 🎵')])
    add('create same owner/name different ID is DB constraint','create',SESSION,'合成 🎵',existing=[dict(id=OTHER_SESSION,owner_id=OWNER,name='合成 🎵')])
    add('create different owner same name succeeds','create',SESSION,'合成 🎵',existing=[dict(id=OTHER_SESSION,owner_id=OTHER,name='合成 🎵')])
    add('create replay lost grant','create',SESSION,'Queue',actor='narrow',existing=[dict(id=SESSION,owner_id=OWNER,name='Queue',queue=queue)])
    add('create replay administrator scope bypass','create',SESSION,'Queue',actor='admin',existing=[dict(id=SESSION,owner_id=OWNER,name='Queue',queue=queue)])
    add('create replay foreign asset denied','create',SESSION,'Queue',existing=[dict(id=SESSION,owner_id=OWNER,name='Queue',queue=[dict(id=ident(52),asset_id=FOREIGN_ASSET,origin={})])])

assert all(len(record['row']) == 31 for record in cases if 'row' in record)
target=Path(__file__).resolve().parents[1]/'playback_session_fixture.json'
target.write_text(json.dumps(dict(now=NOW.isoformat(),actors=actors,cases=cases),ensure_ascii=True,separators=(',',':'))+'\n',encoding='utf-8')
db.close()
engine.dispose()
print(f'{len(cases)} actual Python session store cases; synthetic in-memory database only')
