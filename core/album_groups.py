"""Reconcile stable local files, never rename/delete media or rewrite raw tags.

Album boundaries stay folder scoped. Disc folders may share their parent;
repeated extraction folders may share an ancestor. Edition/artist/format
differences and conflicting manual album settings prevent a merge.
"""
from collections import defaultdict
import hashlib
import json
from pathlib import Path
import re
from sqlalchemy import select, update, delete
from sqlalchemy.orm import load_only
from .models import (FileAsset, ReleaseTrack, Release, ReleaseRedirect, Library,
                     AlbumUserState, ArtworkState, ArtworkOverride, RemoteAsset)
from .rules import normalize

DISC=re.compile(r'^(?:cd|dis[ck]|disk)[\s._-]*0*([1-9][0-9]*)$',re.I)
RELEASE_UUID = re.compile(r'[0-9a-f]{8}(?:-[0-9a-f]{4}){3}-[0-9a-f]{12}', re.ASCII)
EDITION_GROUP_PREFIX = 'mbr1:'
MANUAL_EDITION_GROUP_PREFIX = 'manual-edition-v1:'


def manual_album_edition_anchor(scope, edition):
    digest = hashlib.sha256(f'{scope}:{edition}'.encode()).hexdigest()
    return f'{MANUAL_EDITION_GROUP_PREFIX}{digest[:32]}:'


def manual_album_edition_group(release_id, edition, scopes):
    if len(scopes) == 1 and (scope := next(iter(scopes))) is not None:
        suffix = hashlib.sha256(release_id.encode()).hexdigest()[:13]
        return manual_album_edition_anchor(scope, edition) + suffix
    return MANUAL_EDITION_GROUP_PREFIX + release_id


def lock_album_library(db, library_id):
    """Serialize album publication against manual state without invalidating the catalog."""
    return db.execute(update(Library).where(Library.id == library_id)
                      .values(catalog_revision=Library.catalog_revision)
                      .execution_options(synchronize_session=False)).rowcount == 1


def musicbrainz_release_id(values):
    """Return a single canonical release ID only when every tag agrees."""
    if not isinstance(values, (list, tuple)):
        return None
    edition = None
    for value in values:
        if not isinstance(value, str):
            return None
        ident = value.lower()
        if (not RELEASE_UUID.fullmatch(ident) or ident == '00000000-0000-0000-0000-000000000000'
                or edition is not None and edition != ident):
            return None
        edition = ident
    return edition


def protect_existing_album(db, release_id):
    grouping_key = db.execute(select(Release.grouping_key).where(
        Release.id == release_id).with_for_update()).scalar_one()
    if grouping_key.startswith(MANUAL_EDITION_GROUP_PREFIX):
        return True
    for model in (AlbumUserState, ArtworkState, ArtworkOverride):
        if db.scalar(select(model.release_id).where(model.release_id == release_id).limit(1)) is not None:
            return True
    if db.scalar(select(ReleaseRedirect.source_id).where(
            (ReleaseRedirect.source_id == release_id) | (ReleaseRedirect.target_id == release_id)).limit(1)) is not None:
        return True
    tags = db.scalars(select(FileAsset.tags['musicbrainz_release_id']).join(ReleaseTrack)
                      .where(ReleaseTrack.release_id == release_id))
    editions = {edition for values in tags if (edition := musicbrainz_release_id(values))}
    return len(editions) > 1


def album_folder(relative, album, disc):
    parent=Path(relative).parent
    match=DISC.fullmatch(parent.name)
    # Explicit disk metadata must agree with the folder; never infer a disk tag.
    if match and disc and int(match[1])==int(disc) and parent.parent.name:
        parent=parent.parent
    while parent.parent.name and normalize(parent.name)==normalize(parent.parent.name):
        parent=parent.parent
    # Preserve the scanner's existing exact named-album ancestor convention.
    for folder in (parent,*parent.parents):
        if folder.name and normalize(folder.name)==normalize(album or ''):
            parent=folder
            while parent.parent.name and normalize(parent.name)==normalize(parent.parent.name):parent=parent.parent
            break
    return parent.as_posix()


def canonical_release(db, rid):
    seen=set()
    while rid not in seen:
        seen.add(rid)
        redirect=db.get(ReleaseRedirect,rid)
        if redirect is None:return rid
        rid=redirect.target_id
    raise ValueError('앨범 연결에 순환이 있습니다.')


def reconcile(db, library_id, *, verify_files=True):
    library=db.get(Library,library_id)
    if library is None or library.root.startswith(('navidrome:','subsonic:')):return {'merged':0,'duplicates':0,'deferred':0,'conflicts':0}
    keys=('album','album_artist','year','musicbrainz_release_id','codec','disc_number','track_number','title')
    # Only compact grouping fields enter Python, never raw tags/lyrics/artwork.
    query=select(FileAsset.id,FileAsset.release_track_id,ReleaseTrack.release_id,FileAsset.relative_path,
                 FileAsset.content_hash,FileAsset.size,FileAsset.mtime_ns,FileAsset.catalog_duplicate,FileAsset.status,
                 Release.grouping_key,*[FileAsset.tags[k] for k in keys]).select_from(FileAsset).join(
                     ReleaseTrack, ReleaseTrack.id == FileAsset.release_track_id).join(
                     Release, Release.id == ReleaseTrack.release_id).outerjoin(RemoteAsset, RemoteAsset.asset_id == FileAsset.id)
    rows=db.execute(query.where(FileAsset.library_id==library_id,RemoteAsset.asset_id.is_(None))).all()
    families=defaultdict(list); deferred=0
    known_editions = defaultdict(set)
    edition_groups = set()
    changed_editions = set()
    manual_editions = set()
    root=Path(library.root).resolve() if verify_files else None
    for row in rows:
        aid,tid,rid,path,digest,size,mtime,hidden,status,grouping_key,*values=row
        if grouping_key.startswith(EDITION_GROUP_PREFIX):
            edition_groups.add(rid)
        if grouping_key.startswith(MANUAL_EDITION_GROUP_PREFIX):
            manual_editions.add(rid)
        tags=dict(zip(keys,values))
        edition = musicbrainz_release_id(tags['musicbrainz_release_id'])
        if rid in edition_groups and (not edition or not grouping_key.startswith(EDITION_GROUP_PREFIX+edition.replace('-', '')+':')):
            changed_editions.add(rid)
        if edition:
            known_editions[rid].add(edition)
        if status != 'available':
            continue
        if verify_files:
            try:
                candidate=root/path
                st=candidate.stat()
                if candidate.is_symlink() or not candidate.resolve().is_relative_to(root) or (st.st_size,st.st_mtime_ns)!=(int(size),int(mtime)):
                    deferred+=1;continue
            except OSError:deferred+=1;continue
        folder=album_folder(path,tags['album'],tags['disc_number'])
        release_tags = (edition,) if edition else tuple(sorted(tags['musicbrainz_release_id'] or []))
        identity=(folder,normalize(tags['album'] or ''),tuple(sorted(normalize(x) for x in tags['album_artist'] or [])),
                  tags['year'],release_tags,tags['codec'])
        families[identity].append(dict(id=aid,track=tid,release=rid,path=path,hash=digest,hidden=hidden,tags=tags))
    merged=0;duplicates=0;conflicts=0;ambiguous=0;touched=set()
    memberships=defaultdict(set)
    for identity,items in families.items():
        for item in items:memberships[item['release']].add(identity)
    redirected=set(db.scalars(select(ReleaseRedirect.source_id)))
    def manual(model,rids):
        statement=select(model).where(model.release_id.in_(rids))
        if model is ArtworkOverride:statement=statement.options(load_only(model.user_id,model.release_id,model.digest))
        return { (v.user_id,v.release_id):v for v in db.scalars(statement) }
    for identity,items in families.items():
        rids={x['release'] for x in items}
        legacy = rids - edition_groups
        if len(rids)>1 and (rids & manual_editions or 1 < len(legacy) < len(rids)
                            or any(len(memberships[rid])>1 or len(known_editions[rid])>1 or rid in changed_editions for rid in rids)):
            ambiguous+=1;continue
        settings=[manual(model,rids) for model in (AlbumUserState,ArtworkState,ArtworkOverride)] if len(rids)>1 else [{},{},{}]
        conflicting=False
        for index,values in enumerate(settings):
            users=defaultdict(set)
            for (user,rid),v in values.items():
                signature=json.dumps(v.values,sort_keys=True) if index==0 else str(v.hidden) if index==1 else v.digest
                users[user].add(signature)
            conflicting=conflicting or any(len(v)>1 for v in users.values())
        if conflicting:
            conflicts+=1;continue
        candidates=sorted(rids,key=lambda rid:(len(legacy)==1 and rid not in legacy,rid in redirected,
                           min((len(Path(x['path']).parts),x['path']) for x in items if x['release']==rid),rid))
        target=candidates[0]
        if target in redirected:
            db.execute(delete(ReleaseRedirect).where(ReleaseRedirect.source_id==target));redirected.discard(target)
        moved=[x['track'] for x in items if x['release']!=target]
        if moved:
            db.execute(update(ReleaseTrack).where(ReleaseTrack.id.in_(moved)).values(release_id=target))
            merged+=len(rids-{target});touched.update(rids-{target})
            for index,values in enumerate(settings):
                model=(AlbumUserState,ArtworkState,ArtworkOverride)[index]
                for (user,rid),v in values.items():
                    if db.get(model,(user,target)) is None:
                        fields={'values':dict(v.values),'version':v.version+1} if index==0 else {'hidden':v.hidden,'version':v.version+1} if index==1 else {'data':v.data,'digest':v.digest}
                        db.add(model(user_id=user,release_id=target,**fields))
                        if model is ArtworkOverride:
                            db.flush();db.expire(v,['data'])
        replicas=defaultdict(list)
        for item in items:
            t=item['tags'];replicas[(item['hash'],t['disc_number'],t['track_number'],normalize(t['title'] or ''))].append(item)
        for copies in replicas.values():
            copies.sort(key=lambda x:(len(Path(x['path']).parts),x['path'],x['id']))
            primary_folder=Path(copies[0]['path']).parent
            for n,item in enumerate(copies):
                flag=Path(item['path']).parent!=primary_folder;duplicates+=int(flag)
                if flag!=item['hidden']:
                    db.execute(update(FileAsset).where(FileAsset.id==item['id']).values(catalog_duplicate=flag))
                    touched.add(target)
        db.flush()
        for source in rids-{target}:
            # A deferred file or another edition still using the ID prevents redirect.
            active=db.scalar(select(FileAsset.id).join(ReleaseTrack).where(ReleaseTrack.release_id==source,FileAsset.status=='available').limit(1))
            if not active:db.merge(ReleaseRedirect(source_id=source,target_id=target))
    if merged or touched:
        library.catalog_revision+=1
        from .queue_revision import catalog_changed
        catalog_changed(db)
    return {'merged':merged,'duplicates':duplicates,'deferred':deferred,'conflicts':conflicts,'ambiguous':ambiguous}
