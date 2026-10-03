"""OpenSubsonic transport over the same permissions, catalog and media services.

Protocol reference: opensubsonic/open-subsonic-api, API reference and endpoints.
Advertise only implemented extensions. Never grant trusted-browser auth here.
"""
import hashlib
import json
import secrets
SERVER_VERSION="0.1.0"
from datetime import datetime, timezone
from types import SimpleNamespace
from urllib.parse import parse_qsl
from uuid import uuid5, NAMESPACE_URL
from xml.etree.ElementTree import Element, SubElement, tostring
from fastapi import HTTPException, Request
from fastapi.responses import JSONResponse, Response, FileResponse
from sqlalchemy import select, func
from .models import ApiToken, FileAsset, ReleaseTrack, CoreUserState, Playlist, ListenEvent, SubsonicQueue, now
from .media import resolve_playable, media_revision
from .remote_media import RemoteMedia


class ProtocolError(Exception):
    def __init__(self, code, message):
        self.code, self.message = code, message


def envelope(data, format='xml', headers=None):
    body = {'status':'ok', 'version':'1.16.1', 'type':'MusicCore', 'serverVersion':SERVER_VERSION, 'openSubsonic':True, **data}
    if format == 'json':
        return JSONResponse({'subsonic-response': body}, headers=headers)
    def fill(node, values):
        for key, value in values.items():
            if value is None:
                continue
            if isinstance(value, list):
                for entry in value:
                    child = SubElement(node, 'version' if key == 'versions' else key)
                    if isinstance(entry, dict): fill(child, entry)
                    else: child.text = str(entry)
            elif isinstance(value, dict):
                fill(SubElement(node, key), value)
            else:
                node.set(key, str(value).lower() if isinstance(value, bool) else str(value))
    root = Element('subsonic-response', xmlns='http://subsonic.org/restapi')
    fill(root, body)
    return Response(tostring(root, encoding='utf-8', xml_declaration=True), media_type='text/xml', headers=headers)


def install_routes(app, settings, factory, catalog, query_type, permitted, asset_for, albums, artwork, lyrics):
    def number(params, name, default=0, maximum=5000):
        try:
            value = int(params.get(name, default))
        except (TypeError, ValueError):
            raise ProtocolError(10, 'Invalid ' + name) from None
        if value < 0 or value > maximum:
            raise ProtocolError(10, 'Invalid ' + name)
        return value

    def authenticate(p, db):
        key = p.get('apiKey')
        if key and any(k in p for k in ('u', 'p', 't', 's')) or 'p' in p and ('t' in p or 's' in p):
            raise ProtocolError(43, 'Multiple authentication mechanisms')
        token = key or p.get('p')
        if token and token.startswith('enc:'):
            try: token = bytes.fromhex(token[4:]).decode('utf-8')
            except (ValueError, UnicodeError): raise ProtocolError(40, 'Invalid credentials') from None
        digest = hashlib.sha256((token or '').encode()).hexdigest()
        owner = hashlib.sha256(settings.admin_token.encode()).hexdigest()
        if p.get('t'):
            if not p.get('s') or p.get('u') != 'owner' or len(p['s']) > 1024:
                raise ProtocolError(40, 'Invalid credentials')
            expected = hashlib.md5((settings.admin_token + p['s']).encode()).hexdigest()
            if not secrets.compare_digest(p['t'], expected): raise ProtocolError(40, 'Invalid credentials')
            digest = owner
        if secrets.compare_digest(digest, owner):
            if not key and p.get('u') != 'owner': raise ProtocolError(40, 'Invalid credentials')
            return SimpleNamespace(user_id='owner', admin=True, library_ids=[], credential_digest=digest)
        saved = db.scalar(select(ApiToken).where(ApiToken.digest == digest, ApiToken.revoked.is_(False)))
        if saved is None or not key and p.get('u') != saved.user_id:
            raise ProtocolError(44 if key else 40, 'Invalid credentials')
        return SimpleNamespace(user_id=saved.user_id, admin=False, library_ids=saved.library_ids, credential_digest=digest)

    def song(row):
        m = row['metadata']; names = m.get('artist') or []; artist_ids = m.get('artist_ids') or []
        artists = [dict(id=i, name=n) for i,n in zip(artist_ids, names)]
        result = dict(id=row['id'], parent=row['release_id'], albumId=row['release_id'], isDir=False,
            title=m.get('title') or row['path'], album=m.get('album') or '', artist=', '.join(names),
            artistId=artist_ids[0] if artist_ids else None, artists=artists, coverArt=row['id'],
            duration=int(m.get('duration') or 0), year=m.get('year'), track=m.get('track_number'), discNumber=m.get('disc_number'),
            suffix=str(m.get('codec') or '').lower(), contentType='audio/' + str(m.get('codec') or '').lower(),
            bitRate=int(m.get('bitrate') or 0), samplingRate=m.get('sample_rate'), bitDepth=m.get('bit_depth'),
            playCount=m.get('total_play_count', 0), userRating=m.get('rating') or 0,
            genre=', '.join(m.get('genre') or []), path=row['path'], type='music')
        if m.get('favorite'): result['starred'] = now()
        return {k:v for k,v in result.items() if v is not None}

    def album(row):
        refs = row.get('artist_refs') or []
        return dict(id=row['id'], name=row['title'], title=row['title'], artist=', '.join(row['artists']),
            artistId=refs[0]['id'] if refs else None, artists=refs, coverArt=row['cover_id'],
            songCount=row['count'], duration=int(row['duration']), created=row['added'], year=row['year'])

    def list_songs(db, actor, **kwargs):
        return catalog(db, actor, query_type(**kwargs))

    def playlist_data(db, actor, item, include_entries=True):
        if item.owner_id != actor.user_id: raise ProtocolError(70, 'Playlist not found')
        if not include_entries:
            ids=item.entries
            if item.kind == 'SMART':
                from .catalog_sql import catalog_page
                ids,_=catalog_page(db,actor.user_id,permitted(db,actor),query_type(rule=item.rule,sort_by=item.sort_by,limit=item.limit))
            durations=dict(db.execute(select(FileAsset.id,FileAsset.tags['duration'].as_float()).where(
                FileAsset.id.in_(ids),FileAsset.library_id.in_(permitted(db,actor)),FileAsset.status=='available')).all())
            available=[i for i in ids if i in durations]
            return dict(id=item.id,name=item.name,owner=item.owner_id,public=False,songCount=len(available),
                duration=int(sum(durations[i] or 0 for i in available)),created=now(),changed=now(),coverArt=available[0] if available else None)
        result = catalog(db, actor, query_type(rule=item.rule, sort_by=item.sort_by, limit=item.limit), all_items=True) if item.kind == 'SMART' else list_songs(db, actor, asset_ids=item.entries, limit=5000)
        lookup = {row['id']:row for row in result['items']}
        tracks = result['items'][:item.limit] if item.kind == 'SMART' else [lookup[i] for i in item.entries if i in lookup]
        return dict(id=item.id, name=item.name, owner=item.owner_id, public=False, songCount=len(tracks),
            duration=int(sum(t['metadata'].get('duration') or 0 for t in tracks)), created=now(), changed=now(),
            coverArt=tracks[0]['id'] if tracks else None, entry=[song(t) for t in tracks])

    def run(endpoint, p, db, actor, request):
        scope = permitted(db, actor); library = p.get('musicFolderId')
        if library and library not in scope: raise ProtocolError(50, 'Library permission denied')
        scope = [library] if library else scope
        if endpoint in ('ping', 'getLicense'): return {} if endpoint == 'ping' else {'license':{'valid':True}}
        if endpoint == 'tokenInfo': return {'tokenInfo':{'username':actor.user_id}}
        if endpoint == 'getMusicFolders':
            from .models import Library
            return {'musicFolders':{'musicFolder':[{'id':l.id,'name':l.name} for l in db.scalars(select(Library).where(Library.id.in_(scope)))]}}
        if endpoint in ('getArtists', 'getIndexes'):
            from . import artists
            values = artists.browse(db, scope, '', 0, 1000000)['items']; groups = {}
            for a in values:
                groups.setdefault(a['name'][0].upper() if a['name'] else '#', []).append(dict(id=a['id'],name=a['name'],albumCount=a['albums']))
            return {('artists' if endpoint == 'getArtists' else 'indexes'):{'index':[dict(name=n,artist=v) for n,v in groups.items()], 'ignoredArticles':''}}
        if endpoint in ('getArtist', 'getArtistInfo2', 'getArtistInfo'):
            from .models import Artist
            from .artists import canonical_id
            item = db.get(Artist, canonical_id(db,p.get('id')))
            if not item: raise ProtocolError(70, 'Artist not found')
            values = albums.browse(db,scope,'',0,1000000,'title',artist_id=item.id)['items']
            if not values: raise ProtocolError(70, 'Artist not found')
            if endpoint != 'getArtist':
                from .artist_details import local_detail
                detail=local_detail(db,scope,item.id);info=detail['info'] or {}
                return {endpoint[3:4].lower()+endpoint[4:]:{'similarArtist':[],
                    'musicBrainzId':item.musicbrainz_id or '', 'biography':info.get('biography',''),
                    'largeImageUrl':info.get('image_url') or ''}}
            return {'artist':dict(id=item.id,name=item.name,albumCount=len(values),album=[album(a) for a in values])}
        if endpoint in ('getAlbum', 'getSong'):
            values = list_songs(db, actor, library_ids=scope, **({'release_id':p.get('id')} if endpoint == 'getAlbum' else {'asset_ids':[p.get('id')]}), limit=5000)['items']
            if not values: raise ProtocolError(70, 'Music not found')
            if endpoint == 'getSong': return {'song':song(values[0])}
            values.sort(key=lambda t:(t['metadata'].get('disc_number') or 1,t['metadata'].get('track_number') or 0,str(t['metadata'].get('title') or '').casefold(),t['id']))
            from .album_groups import canonical_release
            found = next((a for a in albums.browse(db,scope,'',0,1000000,'title')['items'] if a['id']==canonical_release(db,p.get('id'))), None)
            if not found: raise ProtocolError(70, 'Album not found')
            return {'album':{**album(found),'song':[song(t) for t in values]}}
        if endpoint in ('getAlbumList2', 'getAlbumList'):
            kind=p.get('type','newest'); sort={'newest':'added','alphabeticalByArtist':'artist','alphabeticalByName':'title','random':'random','byGenre':'title','starred':'title','highest':'title','frequent':'title','recent':'title','byYear':'title'}.get(kind)
            if sort is None: raise ProtocolError(0, 'Album list type is not supported: '+kind)
            offset=number(p,'offset',maximum=10000000);size=number(p,'size',10,500)
            ranked=kind in ('highest','frequent','recent','byYear')
            result=albums.browse(db,scope,'',0 if ranked else offset,1000000 if ranked else size,sort,
                seed=secrets.token_hex(8),genre=p.get('genre'),favorite=True if kind=='starred' else None,user_id=actor.user_id)
            if kind == 'byYear':
                start=number(p,'fromYear',maximum=9999);end=number(p,'toYear',9999,9999)
                result['items']=[a for a in result['items'] if a['year'] is not None and min(start,end)<=int(a['year'])<=max(start,end)]
                result['items'].sort(key=lambda a:(int(a['year']),a['id']),reverse=start>end)
                result['total']=len(result['items']);result['items']=result['items'][offset:offset+size]
            elif ranked:
                from .catalog_sql import CatalogSQL
                planner=CatalogSQL(db,actor.user_id,scope,query_type())
                field={'highest':'rating','frequent':'total_play_count','recent':'total_last_played'}[kind]
                column=planner.value(field);rank=func.avg(column) if kind=='highest' else func.sum(column) if kind=='frequent' else func.max(column)
                statement=planner.statement.with_only_columns(ReleaseTrack.release_id,rank.label('rank')).group_by(ReleaseTrack.release_id)
                statement=statement.having(rank>0 if kind!='recent' else rank.is_not(None))
                result['total']=db.scalar(select(func.count()).select_from(statement.subquery()))
                ids=list(db.scalars(statement.order_by(rank.desc(),ReleaseTrack.release_id).offset(offset).limit(size)))
                lookup={a['id']:a for a in result['items']};result['items']=[lookup[i] for i in ids if i in lookup]
            return ({'albumList2' if endpoint.endswith('2') else 'albumList':{'album':[album(a) for a in result['items']]}}, {'X-Total-Count':str(result['total'])})
        if endpoint == 'getGenres':
            result=albums.browse(db,scope,'',0,1000000,'title')['items'];genres={}
            for item in result:
                for name in item['genres']:
                    value=genres.setdefault(name,dict(value=name,songCount=0,albumCount=0));value['songCount']+=item['count'];value['albumCount']+=1
            return {'genres':{'genre':list(genres.values())}}
        if endpoint in ('search3', 'search2'):
            query=p.get('query','').strip('"'); key='searchResult3' if endpoint=='search3' else 'searchResult2'
            from . import artists
            ac=number(p,'artistCount',20); bc=number(p,'albumCount',20); sc=number(p,'songCount',20)
            return {key:{'artist':[dict(id=a['id'],name=a['name'],albumCount=a['albums']) for a in artists.browse(db,scope,query,number(p,'artistOffset',maximum=10000000),ac)['items']] if ac else [],
                'album':[album(a) for a in albums.browse(db,scope,query,number(p,'albumOffset',maximum=10000000),bc,'title')['items']] if bc else [],
                'song':[song(t) for t in list_songs(db,actor,library_ids=scope,query=query,offset=number(p,'songOffset',maximum=10000000),limit=sc)['items']] if sc else []}}
        if endpoint in ('getStarred2','getStarred'):
            result=catalog(db,actor,query_type(library_ids=scope,rule={'kind':'condition','field':'favorite','op':'eq','value':True}),all_items=True)
            return {('starred2' if endpoint.endswith('2') else 'starred'):{'artist':[],'album':[],'song':[song(t) for t in result['items']]}}
        if endpoint in ('getRandomSongs','getSongsByGenre'):
            query=query_type(library_ids=scope,rule={'kind':'condition','field':'genre','op':'eq','value':p.get('genre','')} if p.get('genre') else None)
            from .catalog_sql import CatalogSQL
            planner=CatalogSQL(db,actor.user_id,scope,query)
            size=number(p,'size' if endpoint=='getRandomSongs' else 'count',10,500)
            ids=list(db.scalars(planner.statement.order_by(func.random() if endpoint=='getRandomSongs' else FileAsset.id).offset(number(p,'offset',maximum=10000000)).limit(size)))
            values=list_songs(db,actor,asset_ids=ids,limit=max(1,size))['items'] if ids else []
            key='randomSongs' if endpoint=='getRandomSongs' else 'songsByGenre'
            return {key:{'song':[song(t) for t in values]}}
        if endpoint in ('getCoverArt','getLyricsBySongId'):
            asset_for(db,actor,p.get('id'))
            if endpoint=='getCoverArt': return artwork(p['id'],request,384 if number(p,'size',384,960)<=384 else 960,actor,db)
            payload=json.loads(lyrics(p['id'],actor,db).body)
            lines=[dict(value=l['text'],start=int(l['time']*1000)) for l in payload.get('lines',[])] if payload.get('synced') else [dict(value=l) for l in payload.get('text','').splitlines()]
            return {'lyricsList':{'structuredLyrics':[dict(lang='und',synced=bool(payload.get('synced')),line=lines)] if lines else []}}
        if endpoint in ('stream','download'):
            a=asset_for(db,actor,p.get('id')); path=resolve_playable(a,db,app.state.sources)
            rate=number(p,'maxBitRate',0,320)
            if rate and endpoint=='stream' and p.get('format')!='raw':
                if isinstance(path,RemoteMedia): raise ProtocolError(0,'Remote transcoding is not supported')
                profile=dict(codec='mp3',kbps=rate,sample_rate=min(int(a.tags.get('sample_rate') or 44100),48000),channels=2)
                return app.state.transcoder.response(path,media_revision(a,db),profile,number(p,'timeOffset',0,86400))
            return path.response() if isinstance(path,RemoteMedia) else FileResponse(path,headers={'Cache-Control':'private, no-store'})
        if endpoint in ('star','unstar','setRating'):
            ids=p.getlist('id'); values=[]
            if len(ids)>5000: raise ProtocolError(10,'Too many IDs')
            for aid in ids: values.extend(list_songs(db,actor,asset_ids=[aid],limit=1)['items'])
            for rid in p.getlist('albumId'): values.extend(list_songs(db,actor,release_id=rid,limit=5000)['items'])
            for aid in p.getlist('artistId'): values.extend(list_songs(db,actor,artist_id=aid,limit=5000)['items'])
            rating=number(p,'rating',maximum=5) if endpoint=='setRating' else None
            for rid in {v['recording_id'] for v in values}:
                old=db.get(CoreUserState,(actor.user_id,rid)); new=dict(old.values if old else {})
                new.update({'rating':rating} if rating is not None else {'favorite':endpoint=='star'})
                if old: old.values=new; old.version+=1
                else: db.add(CoreUserState(user_id=actor.user_id,recording_id=rid,values=new))
            db.commit();return {}
        if endpoint=='scrobble':
            if p.get('submission','true')=='false': return {}
            ids=p.getlist('id'); times=p.getlist('time')
            if len(ids)>5000 or times and len(times)!=len(ids): raise ProtocolError(10,'Invalid scrobble batch')
            for i,aid in enumerate(ids):
                a=asset_for(db,actor,aid); rec=db.get(ReleaseTrack,a.release_track_id).recording_id
                stamp=datetime.fromtimestamp(int(times[i])/1000,timezone.utc) if times else datetime.now(timezone.utc)
                if stamp>datetime.now(timezone.utc): raise ProtocolError(10,'Future scrobble time')
                eid=str(uuid5(NAMESPACE_URL,f'musiccore:subsonic:{actor.user_id}:{p.get("c")}:{aid}:{stamp.isoformat()}'))
                if not db.get(ListenEvent,eid): db.add(ListenEvent(event_id=eid,user_id=actor.user_id,recording_id=rec,
                    source='opensubsonic',session_id=p.get('c','unknown')[:100],played_at=stamp.isoformat(),listened_seconds=max(1,float(a.tags.get('duration') or 1))))
            db.commit();return {}
        if endpoint=='savePlayQueue':
            ids=p.getlist('id');current=p.get('current') or None
            if len(ids)>5000 or ids and current not in ids: raise ProtocolError(10,'Invalid play queue')
            for aid in set(ids): asset_for(db,actor,aid)
            position=number(p,'position',0,86400000)
            item=db.get(SubsonicQueue,actor.user_id)
            if item is None: item=SubsonicQueue(user_id=actor.user_id);db.add(item)
            item.entries=ids;item.current=current if ids else None;item.position=position if ids else 0
            item.client=p.get('c','unknown')[:100];item.updated_at=now();db.commit();return {}
        if endpoint=='getPlayQueue':
            item=db.get(SubsonicQueue,actor.user_id)
            if not item: return {'playQueue':{'username':actor.user_id,'entry':[]}}
            # Re-check current permissions: saved queues are not authorization.
            values=list_songs(db,actor,asset_ids=item.entries,limit=5000)['items'] if item.entries else []
            lookup={v['id']:song(v) for v in values}
            queue=[lookup[aid] for aid in item.entries if aid in lookup]
            current=item.current if item.current in lookup else None
            return {'playQueue':dict(username=actor.user_id,changed=item.updated_at,changedBy=item.client,
                current=current,position=item.position if current else 0,entry=queue)}
        if endpoint=='getPlaylists':
            return {'playlists':{'playlist':[playlist_data(db,actor,item,False) for item in db.scalars(select(Playlist).where(Playlist.owner_id==actor.user_id))]}}
        if endpoint in ('createPlaylist','updatePlaylist','deletePlaylist'):
            pid=p.get('playlistId') if endpoint!='deletePlaylist' else p.get('id')
            item=db.get(Playlist,pid) if pid else None
            if pid and (not item or item.owner_id!=actor.user_id): raise ProtocolError(70,'Playlist not found')
            if item and item.kind!='STATIC': raise ProtocolError(50,'Smart playlist is managed by Core')
            if endpoint=='deletePlaylist':
                if not item: raise ProtocolError(10,'Missing playlist ID')
                db.delete(item);db.commit();return {}
            if not item:
                if endpoint!='createPlaylist' or not p.get('name','').strip(): raise ProtocolError(10,'Missing playlist name or ID')
                item=Playlist(owner_id=actor.user_id,name=p['name'].strip()[:200],kind='STATIC',entries=[],limit=5000);db.add(item)
            entries=list(item.entries or [])
            if endpoint=='createPlaylist': entries=p.getlist('songId')
            else:
                remove={number({'index':v},'index',maximum=max(0,len(entries)-1)) for v in p.getlist('songIndexToRemove')}
                entries=[i for n,i in enumerate(entries) if n not in remove]+p.getlist('songIdToAdd')
            if len(entries)>5000: raise ProtocolError(10,'Playlist is too large')
            for aid in set(entries): asset_for(db,actor,aid)
            if p.get('name') is not None:
                if not p['name'].strip(): raise ProtocolError(10,'Empty playlist name')
                item.name=p['name'].strip()[:200]
            item.entries=entries;item.version=(item.version or 0)+1
            db.commit();return {'playlist':playlist_data(db,actor,item)} if endpoint=='createPlaylist' else {}
        if endpoint=='getPlaylist':
            item=db.get(Playlist,p.get('id'))
            if not item: raise ProtocolError(70,'Playlist not found')
            return {'playlist':playlist_data(db,actor,item)}
        if endpoint in ('getNowPlaying','getInternetRadioStations'):
            return {'nowPlaying':{'entry':[]}} if endpoint=='getNowPlaying' else {'internetRadioStations':{'internetRadioStation':[]}}
        if endpoint=='getScanStatus': return {'scanStatus':{'scanning':False,'count':db.scalar(select(func.count()).select_from(FileAsset).where(FileAsset.library_id.in_(scope),FileAsset.status=='available'))}}
        if endpoint=='getUser': return {'user':dict(username=actor.user_id,adminRole=actor.admin,streamRole=True,downloadRole=True,scrobblingEnabled=True,folder=scope)}
        raise ProtocolError(0,'Endpoint is not supported: '+endpoint)

    @app.api_route('/rest/{endpoint}', methods=['GET','POST','HEAD'])
    async def dispatch(endpoint: str, request: Request):
        from starlette.datastructures import QueryParams
        from starlette.concurrency import run_in_threadpool
        params=list(request.query_params.multi_items())
        if request.method=='POST':
            if request.headers.get('content-type','').split(';')[0]!='application/x-www-form-urlencoded':
                return envelope({'status':'failed','error':{'code':10,'message':'Use form POST'}},request.query_params.get('f','xml'))
            body=await request.body()
            if len(body)>65536: return envelope({'status':'failed','error':{'code':10,'message':'Request too large'}},request.query_params.get('f','xml'))
            params.extend(parse_qsl(body.decode('utf-8'),keep_blank_values=True))
        p=QueryParams(params);name=endpoint.removesuffix('.view')
        def handle():
            try:
                if name=='getOpenSubsonicExtensions':
                    result={'openSubsonicExtensions':[dict(name='apiKeyAuthentication',versions=[1]),dict(name='formPost',versions=[1])]}
                else:
                    with factory() as db:
                        actor=authenticate(p,db);result=run(name,p,db,actor,request)
                if isinstance(result,Response): return result
                data,headers=result if isinstance(result,tuple) else (result,None)
                return envelope(data,p.get('f','xml'),headers)
            except ProtocolError as error:
                return envelope({'status':'failed','error':{'code':error.code,'message':error.message}},p.get('f','xml'))
            except HTTPException as error:
                return envelope({'status':'failed','error':{'code':50 if error.status_code==403 else 70 if error.status_code==404 else 0,'message':str(error.detail)}},p.get('f','xml'))
            except (ValueError,TypeError,OverflowError):
                return envelope({'status':'failed','error':{'code':10,'message':'Invalid parameters'}},p.get('f','xml'))
        return await run_in_threadpool(handle)
