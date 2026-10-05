"""Actual Python Discovery.preview over a wholly synthetic SQLite create_app.

No HTTP server/lifespan, background scans, music filesystem reads or network are
started. create_app supplies its real catalog/playlist/asset permission closures.
Only the Sonic provider and current clock are controlled. Exported ORM rows are
sufficient to populate transaction-local PostgreSQL fixture relations.
"""
from copy import deepcopy
from datetime import datetime, timedelta, timezone
import json
from pathlib import Path
import secrets
import tempfile
from types import SimpleNamespace
from unittest.mock import patch
from uuid import UUID

from fastapi import HTTPException
from sqlalchemy import insert, select

from core import api, catalog_sql, discovery, rules
from core.discovery import Preview
from core.models import (Library, Release, Recording, ReleaseTrack, FileAsset,
                         Artist, ArtistIndex, TrackArtist, CatalogIndex,
                         UserTags, CatalogUserTags, CoreUserState, ProviderUserState,
                         ListenEvent, Playlist, ProviderMapping)
from core.settings import Settings
from core.sync import INSTANCE


NOW = datetime(2026, 10, 5, 12, 34, 56, 123456, tzinfo=timezone.utc)
STAMP = NOW.isoformat()
OWNER, OTHER = 'synthetic-discovery-owner', 'synthetic-discovery-other'


def ident(value):
    return str(UUID(int=value))


class FixedDateTime(datetime):
    @classmethod
    def now(cls, tz=None):
        return NOW.astimezone(tz) if tz else NOW.replace(tzinfo=None)


def condition(field, op, value=None):
    return {'kind': 'condition', 'field': field, 'op': op, 'value': value}


def build():
    public, private, offline, new, remote, bulk = [ident(i) for i in range(1, 7)]
    album, second_album, private_album, remote_album, bulk_album = [ident(i) for i in range(20, 25)]
    artist, another_artist = ident(30), ident(31)
    static, smart, empty, foreign_playlist, forbidden, deleted_ref, no_index_list, admin_list = [ident(i) for i in range(40, 48)]
    models = [Library, Release, Recording, ReleaseTrack, FileAsset, Artist, ArtistIndex,
              TrackArtist, CatalogIndex, UserTags, CatalogUserTags, CoreUserState,
              ProviderUserState, ListenEvent, Playlist, ProviderMapping]
    with tempfile.TemporaryDirectory(prefix='musiccore-go-discovery-preview-fixture-') as folder:
        # All runtime paths are synthetic and confined to this temporary folder.
        settings = Settings(database_url='sqlite:///:memory:', admin_token=secrets.token_hex(32),
                            scan_interval_seconds=0, scan_on_startup=False, artwork_precache=False,
                            transcode_cache_dir=str(Path(folder) / 'transcodes'),
                            artwork_cache_dir=str(Path(folder) / 'artwork'))
        app = api.create_app(settings)
        db = app.state.factory()
        service = app.state.discovery
        asset_rows = {}

        def save(model, values):
            db.execute(insert(model), deepcopy(values))

        def dataset():
            result = {}
            for model in models:
                columns = list(model.__table__.columns)
                rows = [{column.name: value for column, value in zip(columns, row)}
                        for row in db.execute(select(*columns))]
                # Sorting exported rows does not alter the actual Python input
                # order. Production catalog/listening SQL supplies its own order.
                result[model.__tablename__] = sorted(rows, key=lambda row: json.dumps(row, sort_keys=True, ensure_ascii=True))
            return result

        try:
            for library_id, status in [(public, 'ready'), (private, 'ready'), (offline, 'unavailable'),
                                       (new, 'not_scanned'), (remote, 'scanning'), (bulk, 'ready')]:
                save(Library, {'id': library_id, 'name': 'Synthetic', 'root': 'synthetic/'+library_id,
                               'root_identity': library_id, 'status': status})
            for release_id, library_id in [(album, public), (second_album, public), (private_album, private),
                                            (remote_album, remote), (bulk_album, bulk)]:
                save(Release, {'id': release_id, 'library_id': library_id,
                               'grouping_key': release_id, 'title': '合成 🎵'})
            for artist_id, name in [(artist, 'Structured'), (another_artist, 'Other Structured')]:
                save(Artist, {'id': artist_id, 'name': name, 'name_key': api.normalize(name)})

            def asset(number, *, library=public, release=album, status='available', duplicate=False,
                      recording=None, tags=None, credits=None, indexed=True):
                asset_id, track_id = ident(number), ident(number+300000)
                recording_id = recording or ident(number+600000)
                if db.get(Recording, recording_id) is None:
                    save(Recording, {'id': recording_id})
                save(ReleaseTrack, {'id': track_id, 'release_id': release, 'recording_id': recording_id})
                metadata = {'title': 'Song '+str(number), 'artist': ['Raw '+str(number)], 'album': '合成 🎵',
                            'year': 2024, 'duration': 120.5, 'disc_number': 1, 'track_number': number,
                            'genre': ['Synthetic'], 'favorite': False, 'rating': 1.5}
                metadata.update(tags or {})
                values = {'id': asset_id, 'library_id': library, 'release_track_id': track_id,
                          'relative_path': 'synthetic/'+asset_id+'.flac', 'size': '1', 'mtime_ns': '1',
                          'content_hash': 'a'*64, 'status': status, 'catalog_duplicate': duplicate,
                          'tags': metadata, 'raw_tags': {}, 'search_text': api.normalize(metadata['title']),
                          'added_at': (NOW-timedelta(days=number % 5)).isoformat()}
                save(FileAsset, values)
                asset_rows[asset_id] = (recording_id, metadata)
                if credits is not None:
                    save(ArtistIndex, {'asset_id': asset_id, 'source_hash': 'a'*64, 'file_credits': {},
                                       'values': credits, 'override': None})
                indexed_values = {**metadata, **(credits or {})}
                if indexed:
                    save(CatalogIndex, {'asset_id': asset_id,
                                        'texts': api.catalog_index.normalized_texts(indexed_values),
                                        **{key: None if indexed_values.get(key) is None else api.normalize(indexed_values.get(key) or '')
                                           for key in ['title', 'artist', 'album']}})
                return asset_id

            a = asset(100, tags={'title': 'Ａlpha Straße 100% literal_', 'artist': ['Raw Hidden'], 'composer': ['Raw Composer']},
                      credits={'artist': ['Structured One'], 'artist_ids': [artist],
                               'album_artist': ['Structured Album'], 'album_artist_ids': [artist],
                               'composer': ['Indexed Composer'], 'composer_ids': [another_artist],
                               'year': 9999, 'ignored': 'synthetic-not-public'})
            b = asset(101, tags={'title': 'Beta', 'artist': ['Different raw name'], 'year': 2001},
                      credits={'artist': ['Different display name'], 'artist_ids': [artist]})
            c = asset(102, release=second_album, tags={'title': 'Gamma', 'artist': ['ＳＴＲＡＳＳＥ'], 'year': 1999})
            d = asset(103, tags={'title': 'Delta', 'artist': ['Straße'], 'year': None})
            e = asset(104, release=second_album, tags={'title': 123, 'artist': [True, '', False, 0, ' Boolean raw '],
                                                    'genre': 'Scalar Genre', 'year': 2020})
            missing = asset(105, status='missing', tags={'title': 'Missing'})
            duplicate = asset(106, duplicate=True, tags={'title': 'Catalog Duplicate'})
            alternate = asset(107, recording=asset_rows[a][0], release=second_album,
                              tags={'title': 'Alternate recording', 'artist': ['Raw Alt'], 'year': 2022})
            hidden = asset(108, library=private, release=private_album, tags={'title': 'Private', 'artist': ['Private Artist']})
            unavailable = asset(109, library=offline, tags={'title': 'Unavailable library'})
            unscanned = asset(110, library=new, tags={'title': 'Unscanned library'})
            remote_asset = asset(111, library=remote, release=remote_album, tags={'title': 'Remote available', 'artist': 'Solo Scalar'})
            no_index = asset(112, indexed=False, tags={'title': 'No catalog index'})
            blank = asset(113, tags={'title': [], 'artist': [], 'genre': None, 'year': 0})
            empty_mapping = asset(114, tags={'title': 'Empty external ID mapping'})
            for number in range(1000, 1125):
                asset(number, library=bulk, release=bulk_album,
                      tags={'title': f'Bulk {number:04}', 'artist': [f'Bulk Artist {number%7}'], 'year': 1970})
            for asset_id, artist_id, name in [(a, artist, 'Structured One'), (b, artist, 'Different display name')]:
                save(TrackArtist, {'asset_id': asset_id, 'role': 'primary', 'position': 0,
                                   'release_track_id': ident(int(UUID(asset_id))+300000), 'artist_id': artist_id,
                                   'credited_name': name, 'name_key': api.normalize(name), 'source': 'synthetic'})
            user_tags = {'기분': ['편안함', 'ＨＡＰＰＹ'], 'synthetic': ['Large', 'literal%_']}
            save(UserTags, {'user_id': OWNER, 'recording_id': asset_rows[a][0], 'values': user_tags, 'version': 7})
            save(CatalogUserTags, {'user_id': OWNER, 'recording_id': asset_rows[a][0],
                                   'texts': api.catalog_index.normalized_texts(user_tags, True)})
            save(CoreUserState, {'user_id': OWNER, 'recording_id': asset_rows[a][0], 'values': {'favorite': False, 'rating': None}, 'version': 3})
            save(CoreUserState, {'user_id': OWNER, 'recording_id': asset_rows[b][0], 'values': {'favorite': True, 'rating': 4.5}, 'version': 2})
            for asset_id, instance, values in [
                    (a, 'musicbee:synthetic-1', {'imported_play_count': 7, 'favorite': True, 'rating': 3,
                                                'imported_last_played': (NOW-timedelta(days=2)).isoformat()}),
                    (a, 'musicbee:synthetic-2', {'imported_play_count': 4, 'rating': 4}),
                    (a, 'navidrome:synthetic', {'navidrome_play_count': 5, 'favorite': False,
                                               'navidrome_last_played': (NOW-timedelta(days=1)).isoformat()})]:
                save(ProviderUserState, {'user_id': OWNER, 'asset_id': asset_id, 'instance': instance,
                                         'values': values, 'fetched_at': STAMP})
            for event_number, user, asset_id, days in [(80, OWNER, b, .5), (81, OWNER, b, .5),
                                                       (82, OWNER, c, 5), (83, OTHER, a, .25)]:
                save(ListenEvent, {'event_id': ident(event_number), 'user_id': user,
                                   'recording_id': asset_rows[asset_id][0], 'played_at': (NOW-timedelta(days=days)).isoformat(),
                                   'source': 'synthetic', 'session_id': 'synthetic-session', 'listened_seconds': 60.5})
            playlist_values = [
                (static, OWNER, 'STATIC', [b, missing, a, a, duplicate, no_index, alternate, c], None, 'title', 100),
                (smart, OWNER, 'SMART', [], condition('year', 'gte', 2000), 'total_play_count', 3),
                (empty, OWNER, 'STATIC', [], None, 'title', 100),
                (foreign_playlist, OTHER, 'STATIC', [a], None, 'title', 100),
                (forbidden, OWNER, 'STATIC', [a, hidden], None, 'title', 100),
                (deleted_ref, OWNER, 'STATIC', [a, ident(8888)], None, 'title', 100),
                (no_index_list, OWNER, 'STATIC', [no_index], None, 'title', 100),
                (admin_list, 'owner', 'STATIC', [hidden, a], None, 'title', 100)]
            for playlist_id, owner, kind, entries, criterion, sort_by, limit in playlist_values:
                save(Playlist, {'id': playlist_id, 'owner_id': owner, 'name': '合成 '+playlist_id[-2:], 'kind': kind,
                                'entries': entries, 'rule': criterion, 'sort_by': sort_by, 'limit': limit, 'version': 7})
            # More than one external ID may map to one asset; seed lookup picks
            # the first external ID, candidate score collapse takes the maximum.
            mappings = [('seed-z', a), ('seed-a', a), ('candidate-b', b), ('candidate-b-alias', b),
                        ('candidate-c', c), ('candidate-d', d), ('candidate-alt', alternate),
                        ('candidate-private', hidden), ('candidate-missing', missing), ('candidate-duplicate', duplicate),
                        ('seed-c', c), ('seed-missing', missing), ('seed-offline', unavailable), ('seed-private', hidden),
                        ('', empty_mapping)]
            for number, (external_id, asset_id) in enumerate(mappings):
                save(ProviderMapping, {'id': ident(4000+number), 'instance': INSTANCE,
                                       'external_id': external_id, 'asset_id': asset_id, 'method': 'synthetic'})
            save(ProviderMapping, {'id': ident(4100), 'instance': 'synthetic-other-instance',
                                   'external_id': 'candidate-c', 'asset_id': e, 'method': 'synthetic'})
            db.commit()
            initial_dataset = dataset()

            actors = {
                'regular': {'user_id': OWNER, 'library_ids': [public, offline, new, remote], 'admin': False},
                'narrow': {'user_id': OWNER, 'library_ids': [public], 'admin': False},
                'empty': {'user_id': OWNER, 'library_ids': [], 'admin': False},
                'other': {'user_id': OTHER, 'library_ids': [public, private], 'admin': False},
                'admin': {'user_id': 'owner', 'library_ids': [], 'admin': True},
                'owner_name': {'user_id': 'owner', 'library_ids': [public], 'admin': False},
                'bulk': {'user_id': OWNER, 'library_ids': [bulk], 'admin': False}}
            default_candidates = [{'external_id': name, 'similarity': score} for name, score in [
                ('candidate-c', .6), ('candidate-b', .7), ('candidate-b', .2), ('candidate-b-alias', .95),
                ('candidate-d', .95), ('candidate-alt', .99), ('candidate-private', .98),
                ('candidate-missing', .97), ('candidate-duplicate', .96), ('unmapped-result', .94)]]
            provider_default = {'results': {external_id: default_candidates for external_id in
                                            ['seed-a', 'candidate-c', 'candidate-missing', 'seed-offline', 'candidate-private', '']}}
            cases = []

            def source(name='Library', kind='library', weight=100, rule=None, reference=None):
                value = {'name': name, 'kind': kind, 'weight': weight}
                if rule is not None:
                    value['rule'] = rule
                if kind == 'playlist':
                    value['playlist_id'] = reference or static
                if kind == 'sonic':
                    value['seed_asset_id'] = reference or a
                return value

            def add(name, sources=None, *, actor='regular', count=6, rule=None, recent=(),
                    exclude_recent=0, excluded=(), exclude_assets=(), artist_gap=0, album_gap=0,
                    targets=None, provider=None, cancelled=False, seed=ident(9999)):
                raw = {'recipe': {'sources': sources or [source()], 'count': count,
                                  'artist_gap': artist_gap, 'album_gap': album_gap,
                                  'exclude_asset_ids': list(excluded)}, 'seed': seed,
                       'recent_asset_ids': list(recent)}
                if exclude_recent is not None:
                    raw['recipe']['exclude_recent'] = exclude_recent
                if rule is not None:
                    raw['recipe']['rule'] = rule
                body = Preview.model_validate(raw)
                config = deepcopy(provider if provider is not None else provider_default)
                calls, factory_calls = [], []

                class Provider:
                    def sonic_candidates(self, external_id, maximum, *, deadline, cancelled):
                        calls.append({'external_id': external_id, 'maximum': maximum, 'deadline': deadline,
                                      'cancelled_supplied': cancelled is not None})
                        failure = config.get('failures', {}).get(external_id)
                        if failure == 'value':
                            raise ValueError('synthetic provider failure')
                        if failure == 'http':
                            raise HTTPException(502, 'synthetic provider failure')
                        return deepcopy(config.get('results', {}).get(external_id, []))

                def factory():
                    factory_calls.append(True)
                    if config.get('factory_failure') == 'http':
                        raise HTTPException(409, 'synthetic provider not configured')
                    if config.get('factory_failure') == 'value':
                        raise ValueError('synthetic provider not configured')
                    return Provider()

                original_provider = service.provider
                service.provider = factory
                principal = SimpleNamespace(**actors[actor])
                case = {'name': name, 'actor': actor, 'body': body.model_dump(mode='json'),
                        'recent_history': body.model_dump(mode='json')['recent_asset_ids'],
                        'exclude_assets': list(exclude_assets), 'source_targets': targets,
                        'cancelled': cancelled, 'provider': config}
                # Direct snapshot tests can supply these seed-keyed results;
                # full callback tests also exercise factory and method failures.
                case['provider_config'] = deepcopy(config.get('results', {}))
                for external_id, failure in config.get('failures', {}).items():
                    case['provider_config'][external_id] = {'failure': failure}
                case['provider_factory_failure'] = config.get('factory_failure')
                before = deepcopy(case)
                try:
                    case['expected'] = service.preview(db, principal, body, exclude_assets=exclude_assets,
                                                       cancelled=(lambda: True) if cancelled else None,
                                                       source_targets=targets)
                except HTTPException as error:
                    case['error'] = {'status': error.status_code, 'detail': error.detail}
                except (ValueError, TypeError, IndexError) as error:
                    case['error_type'] = type(error).__name__
                finally:
                    service.provider = original_provider
                assert before == {key: case[key] for key in before}, name
                case['provider_calls'] = calls
                case['provider_factory_calls'] = len(factory_calls)
                cases.append(case)

            with patch.object(rules, 'datetime', FixedDateTime), patch.object(catalog_sql, 'datetime', FixedDateTime), \
                    patch.object(discovery, 'time', SimpleNamespace(monotonic=lambda: 1000.0)):
                add('library all available candidates', count=20)
                add('library scoped narrow', actor='narrow', count=20)
                add('library no grants', actor='empty', count=20)
                add('DB owner name is not administrator', actor='owner_name', rule=condition('title', 'contains', 'private'), count=3)
                add('administrator ignores empty library scope', actor='admin', rule=condition('title', 'contains', 'private'), count=3)
                add('catalog all_items exceeds default100', actor='bulk', count=130)
                add('canonical normalized Preview seed', seed='{'+ident(9999).upper()+'}', count=2)
                for playlist_id, label in [(static, 'static duplicates missing no-index'), (smart, 'smart stored limit and descending counts'),
                                           (empty, 'empty'), (foreign_playlist, 'foreign owner'), (forbidden, 'foreign asset'),
                                           (deleted_ref, 'deleted asset'), (no_index_list, 'no catalog index'), (ident(9998), 'nonexistent')]:
                    add('playlist '+label, [source('Playlist', 'playlist', reference=playlist_id)], count=8)
                add('owned admin playlist references private asset', [source('Admin playlist', 'playlist', reference=admin_list)], actor='admin', count=5)
                add('owner-name regular playlist denied private asset', [source('Owner playlist', 'playlist', reference=admin_list)], actor='owner_name', count=5)
                add('administrator does not bypass playlist ownership', [source('Other playlist', 'playlist', reference=static)], actor='admin', count=5)
                add('mixed weighted quotas and shared recording dedup', [source('Library', weight=70), source('Static', 'playlist', weight=30)], count=10)
                add('explicit target allocation overrides weights', [source('Library', weight=999), source('Static', 'playlist', weight=1)], count=5, targets=[1, 4])
                add('zero playlist target validates owner but skips asset permission',
                    [source('Private entries', 'playlist', reference=forbidden), source('Library')], count=5, targets=[0, 5])
                add('zero playlist target still validates foreign owner',
                    [source('Foreign owner', 'playlist', reference=foreign_playlist), source('Library')], count=5, targets=[0, 5])
                add('mixed source and recipe rules', [source('Newer', rule=condition('year', 'gte', 2000)),
                                                    source('Older', 'playlist', rule=condition('year', 'lt', 2000))],
                    count=6, rule=condition('artist', 'not_contains', 'Raw Hidden'))
                add('structured artist ID diversity', count=8, artist_gap=2, album_gap=1)
                add('history structured artist IDs overrides labels', count=5, recent=[a, a, ident(9998), hidden, missing, duplicate], artist_gap=1)
                for field, op, value, label in [
                        ('artist', 'contains', 'structured', 'structured artist'),
                        ('artist', 'contains', 'raw hidden', 'raw artist overridden'),
                        ('composer', 'contains', 'indexed composer', 'structured composer'),
                        ('composer', 'contains', 'raw composer', 'raw composer overridden'),
                        ('title', 'contains', '123', 'raw numeric text str'),
                        ('artist', 'contains', 'true', 'raw boolean text str'),
                        ('genre', 'eq', 'scalar genre', 'raw scalar genre'),
                        ('user.기분', 'contains', 'happy', 'custom tags normalized'),
                        ('favorite', 'eq', True, 'Core overrides provider favorite'),
                        ('rating', 'missing', None, 'Core explicit null rating'),
                        ('total_play_count', 'gte', 12, 'merged source counts'),
                        ('last_played', 'newer_than_days', 1, 'frozen recent date'),
                        ('title', 'missing', None, 'raw blank title'),
                        ('year', 'missing', None, 'raw null year')]:
                    add('recipe rule '+label, rule=condition(field, op, value), count=8)
                add('NOT unknown raw metadata stays unknown', rule={'kind': 'not', 'children': [condition('year', 'gte', 2020)]}, count=10)
                add('SMART and hydrated metadata filtered separately', [source('Smart', 'playlist', reference=smart)],
                    rule=condition('favorite', 'eq', True), count=5)
                add('default recent database recording exclusion', count=10, exclude_recent=None)
                add('recent events use rows before recording dedup one', count=10, exclude_recent=1)
                add('recent events use rows before recording dedup two', count=10, exclude_recent=2)
                add('recent events include third recording', count=10, exclude_recent=3)
                add('explicit recent history tail recording exclusion', count=10, recent=[a, c, b, a], exclude_recent=2)
                add('recent IDs unavailable foreign deleted ignored', count=10, recent=[hidden, missing, duplicate, no_index, ident(9998)], exclude_recent=5)
                add('recipe exclusion removes alternate recording', count=10, excluded=[a, a, missing, hidden, ident(9998)])
                add('AutoDJ exclude_assets removes alternate recording', count=10, exclude_assets=[alternate, hidden, ident(9998)])
                add('history no exclusion when exclude_recent zero', count=10, recent=[a, b, c], exclude_recent=0)
                add('other user listening state independent', actor='other', count=10, exclude_recent=1)
                add('sonic score collapse rank unavailable ignored', [source('Sonic', 'sonic')], count=8)
                add('sonic same seed fetched only once', [source('One', 'sonic'), source('Two', 'sonic')], count=6)
                add('sonic two seeds factory shared', [source('One', 'sonic'), source('Two', 'sonic', reference=c)], count=6)
                add('sonic seed and alternate recording always excluded', [source('Sonic', 'sonic'), source('Library')], count=10)
                add('sonic zero allocation not fetched but seed excluded', [source('Sonic', 'sonic'), source('Library')], count=8,
                    targets=[0, 8], provider={'factory_failure': 'http'})
                add('sonic rounded zero quota still fetched without explicit targets',
                    [source('Sonic', 'sonic', weight=1), source('Library', weight=1000)], count=1)
                add('sonic zero allocation still validates foreign seed', [source('Hidden', 'sonic', reference=hidden), source('Library')],
                    count=6, targets=[0, 6])
                add('sonic unmapped seed', [source('Unmapped', 'sonic', reference=e)], count=4)
                add('sonic empty external ID is mapped', [source('Empty mapping', 'sonic', reference=empty_mapping)], count=4)
                add('sonic empty analyzed candidates', [source('Empty', 'sonic')], count=4, provider={'results': {'seed-a': []}})
                add('sonic only unavailable or private candidates', [source('Unavailable', 'sonic')], count=4,
                    provider={'results': {'seed-a': [item for item in default_candidates
                                                   if item['external_id'] in {'candidate-private', 'candidate-missing', 'candidate-duplicate', 'unmapped-result'}]}})
                for error in ['value', 'http']:
                    add('sonic provider method failure '+error, [source('Failure', 'sonic')], count=4,
                        provider={'failures': {'seed-a': error}})
                    add('sonic provider factory failure '+error, [source('Factory', 'sonic')], count=4,
                        provider={'factory_failure': error})
                add('sonic cached failure not requested again', [source('One', 'sonic'), source('Two', 'sonic')], count=6,
                    provider={'failures': {'seed-a': 'value'}})
                add('sonic cancellation before provider', [source('Cancelled', 'sonic')], count=4, cancelled=True)
                add('sonic missing-file seed permitted', [source('Missing seed', 'sonic', reference=missing)], count=4)
                add('sonic unavailable-library seed permitted', [source('Offline seed', 'sonic', reference=unavailable)], count=4)
                add('sonic nonexistent seed denied', [source('Deleted seed', 'sonic', reference=ident(9998))], count=4)
                add('sonic private seed regular denied', [source('Private seed', 'sonic', reference=hidden)], count=4)
                add('sonic private seed administrator permitted', [source('Private seed', 'sonic', reference=hidden)], actor='admin', count=4)
                add('sonic owner-name regular private seed denied', [source('Private seed', 'sonic', reference=hidden)], actor='owner_name', count=4)

            by_name = {case['name']: case for case in cases}
            bulk_result = by_name['catalog all_items exceeds default100']['expected']
            assert bulk_result['selected'] == 125 and bulk_result['sources'][0]['candidates'] == 125
            assert by_name['recipe rule structured artist']['expected']['selected'] == 1
            assert by_name['recipe rule raw artist overridden']['expected']['selected'] == 0
            sonic_result = by_name['sonic score collapse rank unavailable ignored']['expected']
            assert [item['track']['id'] for item in sonic_result['items']] == [b, d, c]
            assert [item['similarity'] for item in sonic_result['items']] == [.95, .95, .6]
            assert by_name['sonic zero allocation not fetched but seed excluded']['provider_calls'] == []
            assert len(by_name['sonic rounded zero quota still fetched without explicit targets']['provider_calls']) == 1
            assert by_name['sonic empty external ID is mapped']['provider_calls'][0]['external_id'] == ''
            assert 'expected' in by_name['zero playlist target validates owner but skips asset permission']
            assert by_name['zero playlist target still validates foreign owner']['error']['status'] == 404
            assert dataset() == initial_dataset, 'read-only preview changed persistent rows'
            return {'now': STAMP, 'monotonic': 1000.0, 'provider_instance': INSTANCE,
                    'actors': actors, 'dataset': initial_dataset, 'cases': cases}
        finally:
            db.close()
            # No lifespan was started; lazy render workers were never spawned.
            app.state.artwork_warmer.cache.renderer.close()
            app.state.engine.dispose()


if __name__ == '__main__':
    fixture = build()
    target = Path(__file__).resolve().parents[1] / 'discovery_preview_fixture.json'
    target.write_text(json.dumps(fixture, ensure_ascii=True, separators=(',', ':'))+'\n', encoding='utf-8')
    print(json.dumps({'cases': len(fixture['cases']),
                      'success': sum('expected' in case for case in fixture['cases']),
                      'errors': sum('error' in case or 'error_type' in case for case in fixture['cases']),
                      'tables': len(fixture['dataset']), 'assets': len(fixture['dataset']['file_assets'])}))
