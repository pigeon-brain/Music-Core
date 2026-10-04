"""Local artist facts and explicit, cached MusicBrainz/Wikipedia enrichment.

No list/detail GET performs network I/O. Only a user-requested refresh does.
Feishin's independent detail/info queries are the behavior reference, no copy.
"""
import json
import re
from collections import OrderedDict
from datetime import datetime,timezone,timedelta
from threading import Lock,BoundedSemaphore
from time import monotonic,sleep
from urllib.parse import urlparse,unquote

from fastapi import HTTPException
from sqlalchemy import select,func
from .models import Artist,ArtistProfile,TrackArtist,FileAsset,ReleaseTrack,Library,now
from .artists import canonical_id,artist_assets,PERFORMERS,mbid

_mb_lock=Lock()
_slots=BoundedSemaphore(2)
_last_mb=0.0
_search_cache=OrderedDict()
_search_lock=Lock()
USER_AGENT='MusicCore/0.3.97 (artist metadata; https://musicbrainz.org/doc/MusicBrainz_API)'


def local_detail(db,permitted,artist_id):
    aid=canonical_id(db,artist_id)
    assets=select(FileAsset.id).join(Library).where(FileAsset.id.in_(artist_assets(aid)),
        FileAsset.library_id.in_(permitted),FileAsset.status=='available',Library.status.not_in(['unavailable','not_scanned']))
    scoped=FileAsset.id.in_(assets)
    tracks,albums,duration,cover=db.execute(select(func.count(),func.count(func.distinct(ReleaseTrack.release_id)),
        func.sum(FileAsset.tags['duration'].as_float()),func.min(FileAsset.id)).join(ReleaseTrack).where(scoped)).one()
    if not tracks:raise HTTPException(404,'아티스트를 찾을 수 없습니다.')
    artist=db.get(Artist,aid)
    names=list(db.scalars(select(TrackArtist.credited_name).where(TrackArtist.artist_id==aid,
        TrackArtist.asset_id.in_(assets)).distinct().order_by(TrackArtist.credited_name).limit(20)))
    genres=set();years=set();formats=set()
    for genre,year,codec in db.execute(select(FileAsset.tags['genre'].as_string(),FileAsset.tags['year'].as_integer(),
                                             FileAsset.tags['codec'].as_string()).where(scoped).distinct()):
        if genre:
            values=json.loads(genre) if genre.startswith('[') else [genre]
            genres.update(str(v) for v in values if v)
        if year:years.add(year)
        if codec:formats.add(codec.upper())
    roles={role:count for role,count in db.execute(select(TrackArtist.role,func.count(func.distinct(TrackArtist.asset_id)))
        .where(TrackArtist.artist_id==aid,TrackArtist.asset_id.in_(assets)).group_by(TrackArtist.role))}
    peers=db.execute(select(TrackArtist.artist_id,func.min(TrackArtist.credited_name).label('name'),
        func.count(func.distinct(TrackArtist.asset_id)).label('tracks')).where(TrackArtist.asset_id.in_(assets),
        TrackArtist.artist_id!=aid,TrackArtist.role.in_(PERFORMERS)).group_by(TrackArtist.artist_id)
        .order_by(func.count(func.distinct(TrackArtist.asset_id)).desc(),func.min(TrackArtist.credited_name)).limit(8))
    profile=db.get(ArtistProfile,aid)
    return dict(id=aid,name=names[0],aliases=names,musicbrainz_id=artist.musicbrainz_id,
        tracks=tracks,albums=albums,duration=duration or 0,cover_id=cover,genres=sorted(genres)[:12],
        years=[min(years),max(years)] if years else [],formats=sorted(formats),roles=roles,
        collaborators=[dict(r._mapping) for r in peers],info=profile.values if profile else None,
        info_updated_at=profile.updated_at if profile else None)


def _read_json(url,params=None):
    # URLs used for fetching are constructed from fixed public API hosts only.
    import httpx
    with httpx.Client(timeout=httpx.Timeout(5,connect=3),follow_redirects=False,trust_env=False,
                      headers={'User-Agent':USER_AGENT,'Accept':'application/json'}) as client:
        with client.stream('GET',url,params=params) as response:
            response.raise_for_status();body=bytearray()
            for chunk in response.iter_bytes():
                body.extend(chunk)
                if len(body)>256*1024:raise ValueError('Oversized metadata response')
            return json.loads(body)


def _musicbrainz(ident):
    return _musicbrainz_read('/'+ident,{'fmt':'json','inc':'url-rels+aliases'})


def _musicbrainz_read(path,params):
    global _last_mb
    with _mb_lock:
        sleep(max(0,1.05-(monotonic()-_last_mb)))
        _last_mb=monotonic()
        return _read_json('https://musicbrainz.org/ws/2/artist'+path,params)


def _search_candidates(query):
    # Treat the supplied name literally, not as executable Lucene syntax.
    escaped=re.sub(r'([+\-!(){}\[\]^"~*?:\\/|&])',r'\\\1',query)
    value=_musicbrainz_read('',{'fmt':'json','query':'artist:"'+escaped+'"','limit':20})
    if not isinstance(value,dict) or not isinstance(value.get('artists',[]),list):
        raise ValueError('Invalid artist search response')
    candidates=[];seen=set()
    for row in value.get('artists',[])[:20]:
        if not isinstance(row,dict):continue
        ident=mbid(row.get('id'));name=row.get('name')
        if not ident or ident in seen or not isinstance(name,str) or not name.strip():continue
        seen.add(ident)
        candidates.append(dict(id=ident,name=name[:500],
            disambiguation=str(row.get('disambiguation') or '')[:1000],
            type=str(row.get('type') or '')[:100],country=str(row.get('country') or '')[:100]))
    return candidates


def search_info(db,permitted,artist_id,query):
    local_detail(db,permitted,artist_id)
    query=query.strip()
    if not 1<=len(query)<=200:raise HTTPException(422,'검색할 아티스트 이름을 입력하세요.')
    with _search_lock:
        cached=_search_cache.get(query)
        if cached and monotonic()-cached[0]<900:
            _search_cache.move_to_end(query)
            return {'candidates':cached[1]}
    if not _slots.acquire(blocking=False):raise HTTPException(429,'정보 조회 중입니다. 잠시 후 다시 시도하세요.')
    import httpx
    try:
        try:candidates=_search_candidates(query)
        except (httpx.HTTPError,ValueError):raise HTTPException(502,'아티스트 검색 서비스에 연결하지 못했습니다.') from None
        with _search_lock:
            _search_cache[query]=(monotonic(),candidates)
            _search_cache.move_to_end(query)
            while len(_search_cache)>64:_search_cache.popitem(last=False)
        return {'candidates':candidates}
    finally:_slots.release()


def _safe_link(url):
    parsed=urlparse(url)
    return url[:2000] if parsed.scheme=='https' and parsed.hostname and not parsed.username and not parsed.password else None


def fetch_info(ident):
    import httpx
    value=_musicbrainz(ident)
    if value.get('id')!=ident:raise ValueError('Artist ID mismatch')
    info=dict(musicbrainz_id=ident,type=value.get('type'),country=value.get('country'),
              area=(value.get('area') or {}).get('name'),life_span=value.get('life-span') or {},
              disambiguation=value.get('disambiguation') or '',biography='',image_url=None,
              links=[dict(label='MusicBrainz',url='https://musicbrainz.org/artist/'+ident)])
    wikipedia=None;wikidata=None
    for relation in value.get('relations',[]):
        url=(relation.get('url') or {}).get('resource','');parsed=urlparse(url)
        if relation.get('type')=='wikipedia' and re.fullmatch(r'[a-z-]+\.wikipedia\.org',parsed.hostname or ''):
            wikipedia=url
        if relation.get('type')=='wikidata' and parsed.hostname in ('wikidata.org','www.wikidata.org'):
            entity=parsed.path.rsplit('/',1)[-1]
            if re.fullmatch('Q[0-9]+',entity):wikidata=entity
        if relation.get('type') in ('official homepage','discogs','wikidata') and _safe_link(url) and len(info['links'])<8:
            info['links'].append(dict(label={'official homepage':'공식 사이트','discogs':'Discogs','wikidata':'Wikidata'}[relation['type']],url=url))
    try:
        if not wikipedia and wikidata:
            entity=_read_json('https://www.wikidata.org/w/api.php',{'action':'wbgetentities','ids':wikidata,'props':'sitelinks','format':'json'})
            links=entity.get('entities',{}).get(wikidata,{}).get('sitelinks',{})
            for language in ('ko','en','ja'):
                title=(links.get(language+'wiki') or {}).get('title')
                if title:
                    from urllib.parse import quote
                    wikipedia='https://'+language+'.wikipedia.org/wiki/'+quote(title.replace(' ','_'));break
        if wikipedia:
            parsed=urlparse(wikipedia)
            if parsed.scheme!='https' or not re.fullmatch(r'[a-z-]+\.wikipedia\.org',parsed.hostname or '') or not parsed.path.startswith('/wiki/'):
                raise ValueError('Invalid Wikipedia relation')
            pages=_read_json('https://'+parsed.hostname+'/w/api.php',dict(action='query',prop='extracts|pageimages',exintro=1,
                explaintext=1,exchars=4000,piprop='thumbnail',pithumbsize=512,redirects=1,format='json',titles=unquote(parsed.path[6:]).replace('_',' ')))
            page=next(iter(pages.get('query',{}).get('pages',{}).values()),{})
            info['biography']=str(page.get('extract') or '')[:4000]
            image=page.get('thumbnail',{}).get('source','')
            if urlparse(image).scheme=='https' and urlparse(image).hostname=='upload.wikimedia.org':info['image_url']=image
            info['links'].append(dict(label='Wikipedia · CC BY-SA',url=wikipedia))
    except (httpx.HTTPError,ValueError,StopIteration):
        info['warning']='Wikipedia 소개·사진을 가져오지 못했습니다.'
    return info


def update_info(db,permitted,artist_id,musicbrainz_id=None):
    detail=local_detail(db,permitted,artist_id);aid=detail['id']
    profile=db.get(ArtistProfile,aid)
    linked=mbid((profile.values or {}).get('musicbrainz_id')) if profile else None
    ident=musicbrainz_id or linked or detail['musicbrainz_id']
    if not ident:raise HTTPException(422,'아티스트 이름을 검색한 뒤 소개에 연결할 대상을 선택하세요.')
    if profile and linked==ident and datetime.fromisoformat(profile.updated_at)>datetime.now(timezone.utc)-timedelta(hours=24):
        return detail
    if not _slots.acquire(blocking=False):raise HTTPException(429,'정보 조회 중입니다. 잠시 후 다시 시도하세요.')
    import httpx
    try:
        try:values=fetch_info(ident)
        except (httpx.HTTPError,ValueError):raise HTTPException(502,'아티스트 정보 서비스에 연결하지 못했습니다. 기존 정보는 유지됩니다.') from None
        values={**values,'musicbrainz_id':ident}
        if profile:profile.values=values;profile.updated_at=now()
        else:db.add(ArtistProfile(artist_id=aid,values=values,updated_at=now()))
        db.commit()
        return local_detail(db,permitted,aid)
    finally:_slots.release()
