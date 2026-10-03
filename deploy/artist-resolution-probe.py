import json,hashlib,time,statistics
from sqlalchemy import select,func
from core.models import database,Library,ArtistIndex,FileAsset
from core.settings import Settings
from core.artists import refresh_split_candidates,ArtistCatalog,reconcile
from core.artist_details import local_detail
from core.albums import AlbumCatalog
engine,factory=database(Settings.from_env().database_url)
def invariant():
 with factory() as db:
  digest=hashlib.sha256();manual=hashlib.sha256()
  for row in db.execute(select(FileAsset.id,FileAsset.tags,FileAsset.raw_tags).order_by(FileAsset.id)):digest.update(json.dumps(tuple(row),sort_keys=True,ensure_ascii=False).encode())
  for row in db.execute(select(ArtistIndex.asset_id,ArtistIndex.override).order_by(ArtistIndex.asset_id)):manual.update(json.dumps(tuple(row),sort_keys=True).encode())
  return dict(tags_sha=digest.hexdigest(),overrides_sha=manual.hexdigest(),files=db.scalar(select(func.count()).select_from(FileAsset)))
before=invariant();start=time.perf_counter();changed=refresh_split_candidates(factory);elapsed=time.perf_counter()-start
assert invariant()==before,'Original tags or manual edits changed'
with factory() as db:
 assert reconcile(db)==0,'Reconciliation must be idempotent'
 scope=list(db.scalars(select(Library.id)));artists=ArtistCatalog();albums=AlbumCatalog()
 rows=artists.browse(db,scope,'',0,100000)['items'];ado=[a for a in rows if a['name']=='Ado']
 result=dict(changed_tracks=changed,reindex_seconds=elapsed,invariants=before,ado_count=len(ado),ado=ado,
  artist_count=len(rows),files=db.scalar(select(func.count()).select_from(FileAsset)),metrics={})
 for key,action in [('artists',lambda:artists.browse(db,scope,'',0,100)),('ado_detail',lambda:local_detail(db,scope,ado[0]['id'])),('ado_albums',lambda:albums.browse(db,scope,'',0,100,'title',artist_id=ado[0]['id'],user_id='owner'))]:
  samples=[]
  for i in range(12):
   start=time.perf_counter();value=action();samples.append((time.perf_counter()-start)*1000)
  result['metrics'][key]=dict(median_ms=statistics.median(samples[2:]),p95_ms=max(samples[2:]))
 result['artist_cache_bytes']=artists.bytes;assert artists.bytes<=artists.max_bytes
 result['collaboration_names']=[a['name'] for a in rows if a['name'].startswith(('Ado','80KIDZ','Adeliae'))]
 detail=local_detail(db,scope,ado[0]['id']);result['ado_detail']={k:detail[k] for k in ('tracks','albums','genres','years','roles','collaborators')}
print(json.dumps(result,ensure_ascii=False))
