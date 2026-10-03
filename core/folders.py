"""Lazy folder projections over indexed local catalog paths, never the filesystem."""
import hashlib
import re
from uuid import UUID

from fastapi import Depends, HTTPException, Query
from sqlalchemy import case, exists, func, select

from .models import FileAsset, Library, RemoteSource


def relative_folder(value):
    if (value.startswith('/') or '\\' in value or re.match(r'^[A-Za-z]:', value)
            or any(ord(c)<32 for c in value)
            or value and any(part in ('', '.', '..') for part in value.split('/'))):
        raise HTTPException(400, '폴더 경로는 라이브러리 안의 상대 경로여야 합니다.')
    return value


def folder_id(library_id, path):
    return 'folder_' + hashlib.sha256(f'{library_id}\0{path}'.encode()).hexdigest()


class FolderCatalog:
    def __init__(self, tracks, query_type):
        self.tracks, self.query_type = tracks, query_type

    @staticmethod
    def local_libraries(permitted):
        return (Library.id.in_(permitted), ~Library.root.startswith('navidrome:'),
                ~exists(select(1).where(RemoteSource.library_id==Library.id)))

    def browse(self, db, actor, permitted, library_id=None, path='', offset=0, limit=100,
               folder_offset=0, folder_limit=100):
        path=relative_folder(path)
        result=dict(library_id=library_id, path=path, name='폴더', parent_path=None,
                    folders=[], items=[], total=0, folder_total=0, offset=offset, limit=limit,
                    folder_offset=folder_offset, folder_limit=folder_limit)
        position=lambda text: func.strpos(text, '/') if db.bind.dialect.name=='postgresql' else func.instr(text, '/')
        if library_id is None:
            if path: raise HTTPException(400, '폴더 경로를 조회하려면 라이브러리를 선택하세요.')
            roots=select(Library.id, Library.name).where(*self.local_libraries(permitted),
                Library.status.notin_(['unavailable', 'not_scanned']))
            result['folder_total']=db.scalar(select(func.count()).select_from(roots.subquery()))
            if folder_limit:
                has_children=exists(select(1).where(FileAsset.library_id==Library.id,
                    FileAsset.status=='available', position(FileAsset.relative_path)>0))
                roots=roots.add_columns(has_children).order_by(Library.name, Library.id).offset(folder_offset).limit(folder_limit)
                result['folders']=[dict(id=folder_id(lid,''), library_id=lid, path='', name=name, has_children=children)
                                   for lid,name,children in db.execute(roots)]
            return result
        if library_id not in permitted:
            raise HTTPException(404, '라이브러리를 찾을 수 없습니다.')
        library=db.execute(select(Library.name, Library.root, Library.status).where(Library.id==library_id)).first()
        if library is None: raise HTTPException(404, '라이브러리를 찾을 수 없습니다.')
        if library.root.startswith('navidrome:') or db.scalar(select(RemoteSource.library_id).where(RemoteSource.library_id==library_id)):
            raise HTTPException(501, '이 서버 라이브러리는 폴더 경로를 제공하지 않습니다.')
        if library.status in ('unavailable', 'not_scanned'):
            raise HTTPException(409, '라이브러리를 사용할 수 없습니다. 폴더 연결과 스캔 상태를 확인하세요.')
        result.update(name=path.rsplit('/',1)[-1] if path else library.name,
                      parent_path=path.rpartition('/')[0] if path else None)
        prefix=path+'/' if path else ''
        scope=[FileAsset.library_id==library_id, FileAsset.status=='available']
        if prefix:
            if db.bind.dialect.name=='sqlite':
                # SQLite's existing unique (library_id, relative_path) index can
                # seek this literal binary range, including names containing %/_.
                scope.extend((FileAsset.relative_path>=prefix, FileAsset.relative_path<prefix[:-1]+'0'))
            else:
                # Locale collations cannot safely use the binary range above.
                # Escape LIKE wildcards and let PostgreSQL use its path index
                # when its collation supports prefix optimization.
                escaped=prefix.replace('\\','\\\\').replace('%','\\%').replace('_','\\_')
                scope.append(FileAsset.relative_path.like(escaped+'%', escape='\\'))
            if not db.scalar(select(FileAsset.id).where(*scope).limit(1)):
                raise HTTPException(404, '스캔된 폴더를 찾을 수 없습니다.')
        tail=func.substr(FileAsset.relative_path, len(prefix)+1)
        candidates=select(FileAsset.id.label('id'), tail.label('tail')).where(*scope).subquery()
        slash=position(candidates.c.tail)
        name=func.substr(candidates.c.tail, 1, slash-1)
        nested=position(func.substr(candidates.c.tail, slash+1))>0
        folders=select(name.label('name'), func.max(case((nested,1), else_=0)).label('children')).where(slash>0).group_by(name)
        result['folder_total']=db.scalar(select(func.count()).select_from(folders.subquery()))
        if folder_limit:
            result['folders']=[dict(id=folder_id(library_id, prefix+name), name=name, library_id=library_id,
                                   path=prefix+name, has_children=bool(children))
                for name,children in db.execute(folders.order_by(name).offset(folder_offset).limit(folder_limit))]
        direct=select(candidates.c.id).where(slash==0)
        result['total']=db.scalar(select(func.count()).select_from(direct.subquery()))
        if limit and result['total']:
            ids=list(db.scalars(direct.order_by(candidates.c.tail, candidates.c.id).offset(offset).limit(limit)))
            if ids:
                # Explicit physical IDs preserve copies hidden by album grouping.
                # Reuse all catalog preferences/artist serialization for this page.
                tracks=self.tracks(db, actor, self.query_type(asset_ids=ids, library_ids=[library_id],
                    include_unavailable=False, limit=len(ids)))['items']
                by_id={t['id']:t for t in tracks}
                result['items']=[by_id[aid] for aid in ids if aid in by_id]
        return result


def install_folder_routes(app, permitted, tracks, query_type, auth, session):
    catalog=FolderCatalog(tracks, query_type)
    @app.get('/api/browse/folders')
    def folders(library_id: UUID | None = None, path: str = Query(default='', max_length=2000),
                offset: int = Query(default=0, ge=0), limit: int = Query(default=100, ge=0, le=100),
                folder_offset: int = Query(default=0, ge=0), folder_limit: int = Query(default=100, ge=0, le=100),
                actor=Depends(auth), db=Depends(session)):
        return catalog.browse(db, actor, permitted(db,actor), str(library_id) if library_id else None,
                              path, offset, limit, folder_offset, folder_limit)
