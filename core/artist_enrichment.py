"""Explicit MusicBrainz recording/release evidence, independent of display parsing.

Lookup never runs from browse/startup. No source audio or raw tag is rewritten.
"""
from collections import OrderedDict
import hashlib,json,re,secrets,threading,time,unicodedata,math
from fastapi import HTTPException
from sqlalchemy import select
from .models import ArtistIndex,FileAsset,ReleaseTrack,Library
from .artists import mbid,strings,index_asset,canonical_id,artist_assets

_preview_lock=threading.Lock()
_previews=OrderedDict()
MAX_PREVIEWS=8
MAX_BYTES=2*1024*1024

def metadata_hash(asset):
    return hashlib.sha256(json.dumps([asset.tags,asset.raw_tags],sort_keys=True,ensure_ascii=False).encode()).hexdigest()

def read_musicbrainz(entity,ident=None,query=None):
    """Fixed public host, bounded HTTP read, serialized public API rate limit."""
    import httpx
    from . import artist_details as network
    if entity not in ('release','recording','artist','work'):raise ValueError('Invalid entity')
    if ident and not mbid(ident):raise ValueError('Invalid identifier')
    path='https://musicbrainz.org/ws/2/'+entity+('/'+ident if ident else '')
    params={'fmt':'json'}
    if ident:params['inc']='recordings+artist-credits+artist-rels' if entity=='release' else 'artist-credits+artist-rels+work-rels' if entity=='recording' else 'artist-rels' if entity=='work' else 'aliases'
    else:params.update(query=query,limit=25)
    with network._mb_lock:
        time.sleep(max(0,1.1-(time.monotonic()-network._last_mb)));network._last_mb=time.monotonic()
        with httpx.stream('GET',path,params=params,timeout=15,headers={'User-Agent':'MusicCore/0.3.97 (metadata resolution; https://github.com/kimwoo666/Music-Core-Next)'},follow_redirects=False,trust_env=False) as response:
            response.raise_for_status();body=bytearray()
            for chunk in response.iter_bytes():
                if len(body)+len(chunk)>MAX_BYTES:raise ValueError('Metadata response too large')
                body.extend(chunk)
    value=json.loads(body)
    if not isinstance(value,dict):raise ValueError('Invalid metadata response')
    if query:
        rows=value.get(entity+'s');count=value.get('count')
        if not isinstance(rows,list) or type(count) is not int or count<len(rows):raise ValueError('Invalid metadata search response')
    return value

def literal_query(field,value):
    escaped=re.sub(r'([+\-!(){}\[\]^"~*?:\\/|&])',r'\\\1',value)
    return field+':"'+escaped+'"'


def word_query(field,value):
    # Search punctuation variants broadly; candidate validation remains exact.
    words=[];word=''
    for char in unicodedata.normalize('NFKC',value):
        if unicodedata.category(char)[0] in ('L','N','M'):word+=char
        elif word:words.append(word);word=''
    if word:words.append(word)
    # Three leading title words keep the search bounded without trusting edition
    # punctuation/suffix tokenization. Full title/timing is checked afterward.
    return ' AND '.join(literal_query(field,w) for w in words[:3])

def proposals_for_album(assets,fetch=None,release_hint=None):
    from .artist_evidence import source_ids,release_proposals,release_consensus_proposals,selected_release_proposals,recording_proposal,select_recording_proposal,comparison_key
    fetch=fetch or read_musicbrainz
    import httpx
    unavailable=(httpx.HTTPError,ValueError,TimeoutError)
    proposals={};cache={}
    def get(entity,ident=None,query=None):
        key=(entity,ident,query)
        if key not in cache:cache[key]=fetch(entity,ident,query=query)
        return cache[key]
    releases={source_ids(a['tags'],a['raw_tags']).get('release_id') for a in assets}-{None}
    if release_hint:
        result=selected_release_proposals(assets,get('release',release_hint))
        for p in result.get('proposals',[]):
            if p['accepted']:proposals[p['asset_id']]=p
    elif len(releases)==1:
        ident=next(iter(releases));result=release_proposals(assets,get('release',ident),explicit=True)
        for p in result.get('proposals',[]):
            if p['accepted']:proposals[p['asset_id']]=p
    elif not releases:
        titles={str(a['tags'].get('album') or '').strip() for a in assets}
        if len(titles)==1 and next(iter(titles)):
            title=next(iter(titles))
            title=''.join(c for c in title if unicodedata.category(c)!='Cf')
            search=get('release',query=literal_query('release',title))
            if search.get('count')==0 and word_query('release',title):search=get('release',query=word_query('release',title))
            candidates=[]
            # A truncated result cannot establish agreement across editions.
            for item in search.get('releases',[]) if search.get('count',0)<=25 else []:
                ident=mbid(item.get('id'))
                if ident and comparison_key(item.get('title',''))==comparison_key(title):candidates.append(get('release',ident))
            if candidates:
                if any(str(a['tags'].get('title','')).lstrip().startswith(('“','"','‘',"'")) for a in assets):
                    # Only fetched aliases may explain spelling in TITLE wrappers.
                    for candidate in candidates:
                        for medium in candidate.get('media',[]):
                            for track in medium.get('tracks',[]):
                                for credit in track.get('artist-credit',track.get('recording',{}).get('artist-credit',[])):
                                    artist=credit.get('artist',{});ident=mbid(artist.get('id'))
                                    if not ident:continue
                                    try:artist['aliases']=get('artist',ident).get('aliases',[])
                                    except unavailable:pass
                result=release_consensus_proposals(assets,candidates)
                if not result['accepted']:result=release_consensus_proposals(assets,candidates,unordered=True)
                for p in result.get('proposals',[]):
                    if p['accepted']:proposals[p['asset_id']]=p
    for a in assets if not release_hint else []:
        ident=source_ids(a['tags'],a['raw_tags']).get('recording_id')
        if ident and a['id'] not in proposals:
            p=recording_proposal(a['tags'],get('recording',ident),a['raw_tags'])
            if p['accepted']:proposals[a['id']]={**p,'asset_id':a['id']}
        elif not ident and a['id'] not in proposals:
            title=a['tags'].get('title')
            if not isinstance(title,str) or not title.strip():continue
            query=literal_query('recording',title)
            duration=a['tags'].get('duration')
            if isinstance(duration,(int,float)) and not isinstance(duration,bool) and math.isfinite(duration) and duration>0:
                margin=max(2,min(5,duration*.01))*1000
                query+=f' AND dur:[{max(1,int(duration*1000-margin))} TO {int(duration*1000+margin)}]'
            try:result=get('recording',query=query)
            except unavailable:continue
            if result.get('count',0)>25:continue
            p=select_recording_proposal(a['tags'],result.get('recordings',[]),a['raw_tags'])
            if p['accepted']:proposals[a['id']]={**p,'asset_id':a['id']}
    for p in proposals.values():
        ident=p['evidence'].get('recording_id')
        if not ident:continue
        try:recording=get('recording',ident)
        except unavailable:continue
        # Relations belong to the confirmed recording, never to a name match.
        relation_credits=[];relation_people=[];urls=[]
        sources=[recording]
        rid=p['evidence'].get('release_id')
        if rid:sources.append(get('release',rid))
        elif p['evidence'].get('candidate_release_ids'):
            editions=[get('release',rid) for rid in p['evidence']['candidate_release_ids']]
            # Missing edition relations do not establish a common album credit.
            relations=[r for r in editions[0].get('relations',[]) if all(r in e.get('relations',[]) for e in editions[1:])]
            sources.append({'relations':relations})
        for relation in recording.get('relations',[]):
            if relation.get('target-type')=='work' and relation.get('type')=='performance':
                work=relation.get('work',{});wid=mbid(work.get('id'))
                if wid:
                    try:sources.append(get('work',wid));urls.append('https://musicbrainz.org/work/'+wid)
                    except unavailable:pass
        from .artist_evidence import artist_credit
        roles={'composer':'composer','lyricist':'lyricist','remixer':'remixer','conductor':'conductor'}
        seen=set()
        for source in sources:
            for relation in source.get('relations',[]):
                role=roles.get(relation.get('type'));artist=relation.get('artist')
                if not role or relation.get('target-type')!='artist' or not isinstance(artist,dict):continue
                credits,people,error=artist_credit([{'artist':artist}],role)
                if error:continue
                key=(role,credits[0]['musicbrainz_id'])
                if key in seen:continue
                seen.add(key);relation_credits.extend(credits);relation_people.extend(people)
        p['credits'].extend(relation_credits);p['evidence']['participants'].extend(relation_people)
        p['evidence']['source_urls']=list(dict.fromkeys(p['evidence']['source_urls']+urls))
    return list(proposals.values())

def preview(db,permitted,artist_id,fetch=None,release_hint=None):
    fetch=fetch or read_musicbrainz
    started=time.monotonic();request_count=0;shared_cache={}
    def bounded_fetch(entity,ident=None,query=None):
        nonlocal request_count
        key=(entity,ident,query)
        if key not in shared_cache:
            if request_count>=40 or time.monotonic()-started>95:raise ValueError('Lookup budget exceeded')
            request_count+=1;shared_cache[key]=fetch(entity,ident,query=query)
        return shared_cache[key]
    aid=canonical_id(db,artist_id)
    target=list(db.scalars(select(FileAsset.id).join(Library).where(FileAsset.id.in_(artist_assets(aid)),FileAsset.library_id.in_(permitted),FileAsset.status=='available',FileAsset.catalog_duplicate.is_(False),Library.status.not_in(['unavailable','not_scanned']))))
    if not target:raise HTTPException(404,'아티스트를 찾을 수 없습니다.')
    release_ids=list(db.scalars(select(ReleaseTrack.release_id).join(FileAsset,FileAsset.release_track_id==ReleaseTrack.id).where(FileAsset.id.in_(target)).distinct().limit(13)))
    if len(release_ids)>12 or len(target)>300:raise HTTPException(422,'한 번에 12앨범·300곡까지 확인합니다. 앨범별로 확인하세요.')
    proposed=[];unresolved=[];target_set=set(target)
    for release_id in release_ids:
        rows=list(db.scalars(select(FileAsset).join(ReleaseTrack).where(ReleaseTrack.release_id==release_id,FileAsset.library_id.in_(permitted),FileAsset.status=='available',FileAsset.catalog_duplicate.is_(False)).limit(301)))
        if len(rows)>300:
            unresolved.extend(a.id for a in rows if a.id in target_set)
            continue
        raw=[{'id':a.id,'tags':a.tags,'raw_tags':a.raw_tags} for a in rows]
        try:found=proposals_for_album(raw,bounded_fetch,release_hint)
        except Exception as exc:
            # Public failures leave all prior data intact; do not leak URLs or details.
            import httpx
            if not isinstance(exc,(httpx.HTTPError,ValueError,TimeoutError)):raise
            unresolved.extend(a.id for a in rows if a.id in target_set);continue
        by_id={p['asset_id']:p for p in found}
        for asset in rows:
            if asset.id not in target_set:continue
            old=db.get(ArtistIndex,asset.id)
            if old and old.override is not None:continue
            p=by_id.get(asset.id)
            if not p:unresolved.append(asset.id);continue
            proposed.append({'asset_id':asset.id,'title':asset.tags.get('title') or '', 'expected_version':old.version if old else 0,'source_hash':metadata_hash(asset),'credits':p['credits'],'evidence':{**p['evidence'],'match_confidence':p['confidence']},'before':(old.values or {}).get('artist_credits',[]) if old else []})
    result={'token':secrets.token_urlsafe(24),'artist_id':str(artist_id),'canonical_artist_id':aid,'proposals':proposed,'unresolved':len(unresolved),'tracks':len(target)}
    serialized=json.dumps(result,ensure_ascii=False).encode()
    if len(serialized)>MAX_BYTES:raise HTTPException(422,'확인할 정보가 너무 많습니다.')
    with _preview_lock:
        for token,(at,_,_) in list(_previews.items()):
            if time.monotonic()-at>900:_previews.pop(token)
        _previews[result['token']]=(time.monotonic(),tuple(sorted(permitted)),result)
        while len(_previews)>MAX_PREVIEWS or sum(len(json.dumps(p[2],ensure_ascii=False).encode()) for p in _previews.values())>MAX_BYTES:_previews.popitem(last=False)
    return result

def apply_preview(db,permitted,artist_id,token):
    aid=canonical_id(db,artist_id)
    with _preview_lock:
        saved=_previews.get(token)
    if not saved or time.monotonic()-saved[0]>900 or saved[1]!=tuple(sorted(permitted)) or saved[2]['canonical_artist_id']!=aid:raise HTTPException(409,'확인 결과가 만료됐습니다. 다시 확인하세요.')
    rows=saved[2]['proposals'];ids=sorted(r['asset_id'] for r in rows)
    list(db.scalars(select(FileAsset.id).where(FileAsset.id.in_(ids)).order_by(FileAsset.id).with_for_update()))
    for row in rows:
        asset=db.get(FileAsset,row['asset_id']);db.refresh(asset);old=db.get(ArtistIndex,asset.id)
        if metadata_hash(asset)!=row['source_hash'] or (old.version if old else 0)!=row['expected_version'] or old and old.override is not None:raise HTTPException(409,'곡 정보가 변경됐습니다. 다시 확인하세요.')
    changed=0
    for row in rows:
        asset=db.get(FileAsset,row['asset_id']);old=db.get(ArtistIndex,asset.id)
        prior=old.version if old else 0
        evidence={k:row[k] for k in ('source_hash','credits','evidence')}
        index_asset(db,asset,evidence_change=True,evidence=evidence,expected=prior)
        changed+=(db.get(ArtistIndex,asset.id).version!=prior)
    if changed:
        from .queue_revision import catalog_changed
        catalog_changed(db)
    db.commit()
    with _preview_lock:_previews.pop(token,None)
    return {'changed':changed,'unresolved':saved[2]['unresolved']}
