"""Restore only folder assignments from retained release keys; preserve user data.

Used once to narrow the first grouping rollout. The original folder release rows
were retained, so neither an old DB dump nor file writes are needed.
"""
from collections import defaultdict
from sqlalchemy import select,update
from core.models import Release,ReleaseTrack,FileAsset,AlbumUserState,ArtworkState,ArtworkOverride,ReleaseRedirect
from core.scanner import album_group_key
from core.album_groups import canonical_release

def restore_boundaries(db):
    releases={(r.library_id,r.grouping_key):r.id for r in db.scalars(select(Release))}
    targets=defaultdict(set);moves=[]
    for aid,tid,rid,lid,path,album in db.execute(select(FileAsset.id,FileAsset.release_track_id,ReleaseTrack.release_id,FileAsset.library_id,FileAsset.relative_path,FileAsset.tags['album'].as_string()).join(ReleaseTrack).where(FileAsset.status=='available')):
        target=releases.get((lid,album_group_key(path,{'album':album})))
        if target:
            targets[rid].add(target)
            if rid!=target:moves.append((tid,rid,target))
    # Keep any new user settings and never overwrite a conflicting original.
    blocked=set()
    for source,values in targets.items():
        if len(values)!=1:continue
        target=next(iter(values))
        if source==target:continue
        for model in (AlbumUserState,ArtworkState,ArtworkOverride):
            for value in db.scalars(select(model).where(model.release_id==source)):
                old=db.get(model,(value.user_id,target))
                signature=lambda x:x.values if model is AlbumUserState else x.hidden if model is ArtworkState else x.digest
                if old is not None and signature(old)!=signature(value):blocked.add(source)
    restored=0
    for tid,source,target in moves:
        if source in blocked:continue
        db.execute(update(ReleaseTrack).where(ReleaseTrack.id==tid).values(release_id=target));restored+=1
    db.flush()
    return {'restored_tracks':restored,'blocked':len(blocked),'targets':targets}

def preserve_aliases(db,result):
    for source,values in result['targets'].items():
        if len(values)!=1:continue
        target=canonical_release(db,next(iter(values)))
        if source==target:continue
        if db.scalar(select(FileAsset.id).join(ReleaseTrack).where(ReleaseTrack.release_id==source,FileAsset.status=='available').limit(1)):continue
        for model in (AlbumUserState,ArtworkState,ArtworkOverride):
            for value in db.scalars(select(model).where(model.release_id==source)):
                if db.get(model,(value.user_id,target)) is None:
                    fields={'values':dict(value.values),'version':value.version+1} if model is AlbumUserState else {'hidden':value.hidden,'version':value.version+1} if model is ArtworkState else {'data':value.data,'digest':value.digest}
                    db.add(model(user_id=value.user_id,release_id=target,**fields));db.flush()
        db.merge(ReleaseRedirect(source_id=source,target_id=target))
