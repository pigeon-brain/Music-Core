"""Pure, conservative MusicBrainz recording/release participant matching.

Artist spelling is never evidence of recording identity. As in Picard's
mbjson.artist_credit_to_metadata, array boundaries and credited names survive;
canonical artist names, aliases and joinphrases are separate evidence. Callers
must supply the entire local album group and resolve all plausible candidates.
No music files, database rows or network resources are changed here.
"""
import math
import re
import unicodedata
from collections import Counter
from collections.abc import Mapping
from uuid import UUID


def comparison_key(value):
    """Comparison only: never use this value as an artist display name."""
    if not isinstance(value, str):
        return ''
    normalized = unicodedata.normalize('NFKD', unicodedata.normalize('NFKC', value).casefold())
    result, latin_base = [], False
    for char in normalized:
        category = unicodedata.category(char)
        if category == 'Mn':
            # Latin accent variants occur in tags. Japanese dakuten and other
            # scripts' marks distinguish actual letters and must survive.
            if not latin_base:
                result.append(char)
            continue
        latin_base = 'LATIN' in unicodedata.name(char, '')
        if not char.isspace() and category[0] != 'P' and category != 'Cf':
            result.append(char)
    return ''.join(result)


def _mbid(value):
    try:
        return str(UUID(value.strip())) if isinstance(value, str) else None
    except ValueError:
        return None


def _values(value):
    return value if isinstance(value, (list, tuple)) else [value]


_ID_KEYS = {
    'recording_id': ('musicbrainz_recording_id', 'musicbrainz_trackid',
                     'TXXX:MusicBrainz Track Id', '----:com.apple.iTunes:MusicBrainz Track Id'),
    'release_id': ('musicbrainz_release_id', 'musicbrainz_albumid',
                   'TXXX:MusicBrainz Album Id', '----:com.apple.iTunes:MusicBrainz Album Id'),
    'release_track_id': ('musicbrainz_release_track_id', 'musicbrainz_releasetrackid',
                         'TXXX:MusicBrainz Release Track Id', '----:com.apple.iTunes:MusicBrainz Release Track Id'),
}


def source_ids(tags, raw_tags=None):
    """Prefer actual tag IDs, rejecting conflicting, malformed or repeated IDs."""
    sources = [s for s in (tags, raw_tags) if isinstance(s, Mapping)]
    result = {'recording_id': None, 'release_id': None, 'release_track_id': None, 'issues': []}
    for field, names in _ID_KEYS.items():
        keys = {comparison_key(n) for n in names}
        values = [v for source in sources for key, value in source.items()
                  if comparison_key(key) in keys for v in _values(value) if v not in (None, '')]
        ids = {_mbid(v) for v in values}
        if None in ids or len(ids) > 1:
            result['issues'].append(field + ':invalid_or_conflicting')
        elif ids:
            result[field] = next(iter(ids))
    return result


def _positive(value):
    if isinstance(value, bool):
        return None
    try:
        number = float(value)
        return number if math.isfinite(number) and number > 0 else None
    except (TypeError, ValueError):
        return None


def duration_matches(local_seconds, external_ms):
    """Both times are required; allow encoding padding, not another rendition."""
    local, external = _positive(local_seconds), _positive(external_ms)
    return bool(local and external and abs(local - external / 1000) <= max(2, min(5, local * .01)))


def _position(value):
    number = _positive(str(value).split('/')[0])
    return int(number) if number and number.is_integer() else None


def _rejected(reason, **extra):
    return dict(accepted=False, confidence='none', reason=reason, credits=[], evidence={}, **extra)


def artist_credit(credit_array, role='primary'):
    """Parse ordered MB arrays without splitting any individual credited name.

    Return (credits, participant_evidence, error). Absence of an entity MBID
    prevents proposals; free text artist strings are not entity boundaries.
    """
    if role not in ('primary', 'featured', 'album', 'composer', 'lyricist', 'remixer', 'conductor'):
        return [], [], 'invalid_role'
    if not isinstance(credit_array, list) or not credit_array:
        return [], [], 'missing_artist_credit'
    credits, participants, seen = [], [], set()
    for item in credit_array:
        if not isinstance(item, Mapping) or not isinstance(item.get('artist'), Mapping):
            return [], [], 'invalid_artist_credit'
        artist = item['artist']
        ident = _mbid(artist.get('id'))
        name = item.get('name')
        if name is None:
            name = artist.get('name')
        if not ident or not isinstance(name, str) or not name.strip() or ident in seen:
            return [], [], 'invalid_or_duplicate_artist_credit'
        joinphrase = item.get('joinphrase', '')
        if not isinstance(joinphrase, str):
            return [], [], 'invalid_artist_credit'
        seen.add(ident)
        credits.append(dict(name=name.strip(), role=role, position=len(credits),
                            musicbrainz_id=ident, source='musicbrainz'))
        raw_aliases = artist.get('aliases')
        raw_aliases = raw_aliases if isinstance(raw_aliases, list) else []
        aliases = [dict(name=a['name'], locale=a.get('locale'), type=a.get('type'),
                        primary=a.get('primary', False))
                   for a in raw_aliases if isinstance(a, Mapping)
                   and isinstance(a.get('name'), str) and a['name'].strip()]
        participants.append(dict(musicbrainz_id=ident, credited_name=name.strip(),
                                 canonical_name=artist.get('name') if isinstance(artist.get('name'), str) else None, aliases=aliases,
                                 joinphrase=joinphrase, role=role,
                                 source_url='https://musicbrainz.org/artist/' + ident))
    return credits, participants, None


_TITLE_WRAPPER = re.compile(r'''^\s*[“"‘'](.+?)[”"’']\s+by\s+(.+?)\s*$''', re.I)


def title_identity(local_title, external_title, credit_array=None):
    """Validate literal title/artist wrappers against fetched participants.

    Some soundtracks store both fields in TITLE, occasionally reversed. Only
    the exact externally supplied title plus an exact externally supplied
    artist display, canonical name or fetched alias proves this wrapper.
    """
    title = comparison_key(external_title)
    if not title:
        return False
    if comparison_key(local_title) == title:
        return True
    if not isinstance(local_title, str):
        return False
    wrapper = _TITLE_WRAPPER.fullmatch(local_title)
    if not wrapper:
        return False
    _, participants, error = artist_credit(credit_array)
    if error:
        return False
    displays = {''.join(p['credited_name'] + p['joinphrase'] for p in participants),
                ''.join((p['canonical_name'] or p['credited_name']) + p['joinphrase'] for p in participants)}
    if len(participants) == 1:
        displays.update(a['name'] for a in participants[0]['aliases'])
    artist_keys = {comparison_key(n) for n in displays if comparison_key(n)}
    left, right = map(comparison_key, wrapper.groups())
    return (left == title and right in artist_keys) or (right == title and left in artist_keys)


def recording_proposal(tags, recording, raw_tags=None):
    """Accept an exact tagged recording only after title and timing validation."""
    if not isinstance(tags, Mapping):
        return _rejected('invalid_local_tags')
    ids = source_ids(tags, raw_tags)
    if ids['issues']:
        return _rejected('conflicting_source_ids')
    if not isinstance(recording, Mapping) or not _mbid(recording.get('id')):
        return _rejected('missing_recording_id')
    ident = _mbid(recording['id'])
    if not ids['recording_id']:
        return _rejected('missing_tag_recording_id')
    if ids['recording_id'] != ident:
        return _rejected('recording_id_mismatch')
    if not title_identity(tags.get('title'), recording.get('title'), recording.get('artist-credit')):
        return _rejected('recording_title_mismatch')
    if not duration_matches(tags.get('duration'), recording.get('length')):
        return _rejected('recording_duration_mismatch')
    credits, participants, error = artist_credit(recording.get('artist-credit'))
    if error:
        return _rejected(error)
    return dict(accepted=True, confidence='confirmed_recording_id', reason=None, credits=credits,
                evidence=dict(recording_id=ident, release_id=None, release_track_id=None,
                              source_urls=['https://musicbrainz.org/recording/' + ident],
                              participants=participants, credit_scope='recording',
                              title=recording['title'], duration_ms=recording.get('length')))


def _release_tracks(release):
    flattened, track_ids, discs = [], set(), set()
    media = release.get('media')
    if not isinstance(media, list) or not media:
        return [], 'missing_release_tracks'
    for medium in media:
        if not isinstance(medium, Mapping) or not _position(medium.get('position')):
            return [], 'invalid_release_media'
        if _position(medium['position']) in discs:
            return [], 'duplicate_release_media'
        discs.add(_position(medium['position']))
        tracks = medium.get('tracks')
        if not isinstance(tracks, list):
            return [], 'missing_release_tracks'
        if medium.get('track-count') is not None and _position(medium['track-count']) != len(tracks):
            return [], 'incomplete_release_media'
        positions = set()
        for track in tracks:
            if not isinstance(track, Mapping) or not isinstance(track.get('recording'), Mapping):
                return [], 'invalid_release_track'
            tid, rid = _mbid(track.get('id')), _mbid(track['recording'].get('id'))
            position = _position(track.get('position'))
            title = track.get('title') or track['recording'].get('title')
            if not tid or not rid or not position or not comparison_key(title):
                return [], 'incomplete_release_track'
            if tid in track_ids or position in positions:
                return [], 'duplicate_release_track'
            track_ids.add(tid)
            positions.add(position)
            flattened.append(dict(track=track, title=title, key=comparison_key(title),
                                  recording_id=rid, release_track_id=tid,
                                  disc=_position(medium['position']), position=position,
                                  duration=track.get('length') or track['recording'].get('length')))
    return (flattened, None) if flattened else ([], 'missing_release_tracks')


def _match_track(tags, raw, candidates, release_id, unordered=False):
    ids = source_ids(tags, raw)
    if ids['issues']:
        return None, 'conflicting_source_ids'
    if ids['release_id'] and ids['release_id'] != release_id:
        return None, 'release_id_mismatch'
    title = comparison_key(tags.get('title'))
    if not title:
        return None, 'missing_track_title'
    matches = [t for t in candidates if title_identity(tags.get('title'), t['title'],
               t['track'].get('artist-credit', t['track']['recording'].get('artist-credit')))]
    for field in ('release_track_id', 'recording_id'):
        if ids[field]:
            matches = [t for t in matches if t[field] == ids[field]]
    disc, position = _position(tags.get('disc_number')), _position(tags.get('track_number'))
    if disc and not unordered:
        matches = [t for t in matches if t['disc'] == disc]
    if position and not unordered:
        matches = [t for t in matches if t['position'] == position]
    if not matches:
        return None, 'track_identity_mismatch'
    matches = [t for t in matches if duration_matches(tags.get('duration'), t['duration'])]
    if not matches:
        return None, 'track_duration_mismatch'
    if len(matches) != 1:
        return None, 'ambiguous_track'
    return matches[0], None


def release_proposals(assets, release, explicit=False, unordered=False):
    """Confirm whole-album context, then propose each uniquely matched track.

    ``assets`` are {id, tags, raw_tags} mappings from the entire local group.
    Explicit means fetched by a tag ID; it does not waive identity checks.
    Search results remain suggestions until callers resolve other editions.
    Unordered removes local position constraints only and always requires
    whole-group context, including for explicitly tagged small releases.
    """
    assets = list(assets)
    if not assets or not isinstance(release, Mapping) or not _mbid(release.get('id')):
        return _rejected('missing_release_id', matches=[], proposals=[])
    rid = _mbid(release['id'])
    if any(not isinstance(a, Mapping) or not isinstance(a.get('tags'), Mapping) or not a.get('id') for a in assets):
        return _rejected('invalid_local_assets', matches=[], proposals=[])
    if len({str(a['id']) for a in assets}) != len(assets):
        return _rejected('duplicate_local_assets', matches=[], proposals=[])
    ids = [source_ids(a['tags'], a.get('raw_tags')) for a in assets]
    if any(i['issues'] or i['release_id'] and i['release_id'] != rid for i in ids):
        return _rejected('conflicting_source_ids', matches=[], proposals=[])
    anchored = any(i['release_id'] == rid for i in ids)
    if explicit and not anchored:
        return _rejected('missing_tag_release_id', matches=[], proposals=[])
    title = comparison_key(release.get('title'))
    if not title or any(comparison_key(a['tags'].get('album')) != title for a in assets):
        return _rejected('release_title_mismatch', matches=[], proposals=[])
    candidates, error = _release_tracks(release)
    if error:
        return _rejected(error, matches=[], proposals=[])
    matched, rejected = [], []
    for asset in assets:
        track, reason = _match_track(asset['tags'], asset.get('raw_tags'), candidates, rid, unordered=unordered)
        if track:
            matched.append((asset, track))
        else:
            rejected.append(dict(asset_id=str(asset['id']), **_rejected(reason)))
    if len({t['release_track_id'] for _, t in matched}) != len(matched):
        return _rejected('duplicate_local_track_match', matches=[], proposals=[])
    title_counts = Counter(t['key'] for t in candidates)
    unique_titles = {t['key'] for _, t in matched if title_counts[t['key']] == 1}
    small_tagged_release = (explicit and not unordered and len(assets) <= 2 and len(matched) == len(assets)
                            and all(i['release_id'] == rid for i in ids))
    if (len(unique_titles) < 3 and not small_tagged_release) or len(matched) <= len(assets) / 2:
        return _rejected('insufficient_release_context', matches=[], proposals=[])
    album, album_people, error = artist_credit(release.get('artist-credit'), 'album')
    if error:
        return _rejected(error, matches=[], proposals=[])
    confidence = 'confirmed_release_id' if anchored else 'matched_release_context'
    proposals = list(rejected)
    for asset, match in matched:
        track = match['track']
        # Picard: edition-specific track artist-credit overrides recording.
        scoped = track if 'artist-credit' in track else track['recording']
        credits, people, error = artist_credit(scoped.get('artist-credit'))
        if error:
            proposals.append(dict(asset_id=str(asset['id']), **_rejected(error)))
            continue
        rec_id, rt_id = match['recording_id'], match['release_track_id']
        evidence = dict(recording_id=rec_id, release_id=rid, release_track_id=rt_id,
                        source_urls=['https://musicbrainz.org/release/' + rid,
                                     'https://musicbrainz.org/recording/' + rec_id],
                        participants=people + album_people,
                        credit_scope='release_track' if scoped is track else 'recording',
                        title=match['title'], duration_ms=match['duration'],
                        disc_number=match['disc'], track_number=match['position'],
                        local_disc_number=_position(asset['tags'].get('disc_number')),
                        local_track_number=_position(asset['tags'].get('track_number')),
                        matching_order='unordered' if unordered else 'ordered',
                        matched_track_count=len(matched), unique_title_count=len(unique_titles),
                        local_track_count=len(assets), release_track_count=len(candidates))
        proposals.append(dict(asset_id=str(asset['id']), accepted=True, confidence=confidence,
                              reason=None, credits=credits + album, evidence=evidence))
    return dict(accepted=True, confidence=confidence, reason=None, credits=[],
                evidence=dict(release_id=rid, source_urls=['https://musicbrainz.org/release/' + rid],
                              matching_order='unordered' if unordered else 'ordered'),
                matches=[dict(asset_id=str(a['id']), release_track_id=t['release_track_id']) for a, t in matched],
                proposals=proposals)


def select_release_proposals(assets, releases, unordered=False):
    """Reject competing plausible editions instead of selecting result order."""
    assets = list(assets)
    candidates = [release_proposals(assets, r, unordered=unordered) for r in releases]
    accepted = [r for r in candidates if r['accepted']]
    if len(accepted) != 1:
        return _rejected('ambiguous_release' if accepted else 'no_confirmed_release',
                         matches=[], proposals=[], candidate_results=candidates)
    return accepted[0]


def _credit_identity(credits):
    return tuple((c['role'], c['musicbrainz_id']) for c in credits)


def _credit_display(credits):
    return tuple((c['role'], c['musicbrainz_id'], c['name']) for c in credits)


def select_recording_proposal(tags, recordings, raw_tags=None):
    """Match complete bounded title search without inventing local tag IDs.

    Callers must supply every plausible result, fetching full recording
    artist-credit arrays. Search order conveys no identity evidence.
    """
    if not isinstance(tags, Mapping):
        return _rejected('invalid_local_tags')
    ids = source_ids(tags, raw_tags)
    if ids['issues']:
        return _rejected('conflicting_source_ids')
    if ids['release_track_id'] and not ids['recording_id']:
        return _rejected('release_track_identity_unverified')
    plausible = []
    for recording in recordings:
        if not isinstance(recording, Mapping):
            continue
        ident = _mbid(recording.get('id'))
        if ids['recording_id'] and ident != ids['recording_id']:
            continue
        if not title_identity(tags.get('title'), recording.get('title'), recording.get('artist-credit')):
            continue
        # An exact title with missing identity/timing cannot be ruled out as
        # another rendition. Do not silently discard it from a complete search.
        if not ident or not _positive(recording.get('length')):
            return _rejected('incomplete_recording_context')
        if duration_matches(tags.get('duration'), recording.get('length')):
            plausible.append(recording)
    if not plausible:
        return _rejected('no_confirmed_recording')
    if len({_mbid(r['id']) for r in plausible}) != 1:
        return _rejected('ambiguous_recording')
    parsed = [artist_credit(r.get('artist-credit')) for r in plausible]
    if any(error for _, _, error in parsed):
        return _rejected('invalid_artist_credit')
    if len({_credit_display(credits) for credits, _, _ in parsed}) != 1:
        return _rejected('conflicting_recording_credit')
    # Equal entity ID + equal credited display is deterministic; aliases may
    # differ between payloads, so merge those entity-specific evidence arrays.
    credits, people, _ = parsed[0]
    people = _merge_participants([p for _, p, _ in parsed])
    ident = _mbid(plausible[0]['id'])
    return dict(accepted=True, confidence='matched_recording_context',
                reason=None, credits=credits,
                evidence=dict(recording_id=ident, release_id=None, release_track_id=None,
                              source_urls=['https://musicbrainz.org/recording/' + ident],
                              participants=people, credit_scope='recording',
                              title=plausible[0]['title'], duration_ms=plausible[0].get('length')))


def _merge_participants(groups):
    """Merge only metadata already attributed to an exact artist entity ID."""
    merged = {}
    for group in groups:
        for participant in group:
            key = (participant['role'], participant['musicbrainz_id'], participant['credited_name'])
            if key not in merged:
                merged[key] = {**participant, 'aliases': list(participant.get('aliases', []))}
            else:
                for alias in participant.get('aliases', []):
                    if alias not in merged[key]['aliases']:
                        merged[key]['aliases'].append(alias)
    return list(merged.values())


def release_consensus_proposals(assets, releases, unordered=False):
    """Recover unanimous recordings across editions without claiming a release.

    Every accepted edition must identify each proposed local track as the same
    recording and ordered performer IDs. The recording's own credited display
    must also agree; edition display strings never choose a canonical name.
    """
    assets, releases = list(assets), list(releases)
    accepted = [(r, result) for r in releases
                if (result := release_proposals(assets, r, unordered=unordered))['accepted']]
    if not accepted:
        return _rejected('no_confirmed_release', matches=[], proposals=[])
    if len(accepted) == 1:
        return accepted[0][1]
    by_asset = [{p['asset_id']: p for p in result['proposals']} for _, result in accepted]
    proposals, matches = [], []
    for asset in assets:
        aid = str(asset['id'])
        editions = [m.get(aid) for m in by_asset]
        if any(not p or not p['accepted'] for p in editions):
            proposals.append(dict(asset_id=aid, **_rejected('incomplete_recording_consensus')))
            continue
        rec_ids = {p['evidence']['recording_id'] for p in editions}
        primary = [[c for c in p['credits'] if c['role'] == 'primary'] for p in editions]
        if len(rec_ids) != 1 or len({_credit_identity(c) for c in primary}) != 1:
            proposals.append(dict(asset_id=aid, **_rejected('conflicting_recording_consensus')))
            continue
        rec_id = next(iter(rec_ids))
        recording_arrays = []
        for (release, _), proposal in zip(accepted, editions):
            tracks, _ = _release_tracks(release)
            track = next(t for t in tracks if t['release_track_id'] == proposal['evidence']['release_track_id'])
            recording_arrays.append(artist_credit(track['track']['recording'].get('artist-credit')))
        if any(error for _, _, error in recording_arrays) \
                or any(_credit_identity(c) != _credit_identity(primary[0]) for c, _, _ in recording_arrays) \
                or len({_credit_display(c) for c, _, _ in recording_arrays}) != 1:
            proposals.append(dict(asset_id=aid, **_rejected('conflicting_recording_credit')))
            continue
        credits = list(recording_arrays[0][0])
        people = _merge_participants([p for _, p, _ in recording_arrays])
        albums = [[c for c in p['credits'] if c['role'] == 'album'] for p in editions]
        if len({_credit_display(c) for c in albums}) == 1:
            credits.extend(albums[0])
            people.extend(_merge_participants([[p for p in proposal['evidence']['participants']
                                                if p['role'] == 'album'] for proposal in editions]))
        source_urls = sorted({url for p in editions for url in p['evidence']['source_urls']})
        evidence = dict(recording_id=rec_id, release_id=None, release_track_id=None,
                        source_urls=source_urls, participants=people, credit_scope='recording_consensus',
                        candidate_release_ids=sorted(p['evidence']['release_id'] for p in editions),
                        title=editions[0]['evidence']['title'],
                        duration_ms=editions[0]['evidence']['duration_ms'],
                        local_disc_number=_position(asset['tags'].get('disc_number')),
                        local_track_number=_position(asset['tags'].get('track_number')),
                        matching_order='unordered' if unordered else 'ordered',
                        local_track_count=len(assets), consensus_edition_count=len(accepted))
        proposals.append(dict(asset_id=aid, accepted=True, confidence='matched_recording_context',
                              reason=None, credits=credits, evidence=evidence))
        matches.append(dict(asset_id=aid, recording_id=rec_id))
    if not matches:
        return _rejected('conflicting_recording_consensus', matches=[], proposals=proposals)
    return dict(accepted=True, confidence='matched_recording_context', reason=None, credits=[],
                evidence=dict(release_id=None, release_track_id=None,
                              source_urls=sorted({u for _, r in accepted for u in r['evidence']['source_urls']}),
                              credit_scope='recording_consensus',
                              matching_order='unordered' if unordered else 'ordered'), matches=matches, proposals=proposals)


def selected_release_proposals(assets, release):
    """Review an administrator-selected album association, never auto search.

    Callers MUST show the source and local titles/albums before and after, and
    require explicit application of this reviewed association. This function
    must never select a candidate automatically or be used as search fallback.
    Translated or damaged text may differ. Complete local position coverage
    is required, but exact title/timing anchors may prove a different order.
    All measured timings and every existing source identifier must agree.
    """
    assets = list(assets)
    if not assets or not isinstance(release, Mapping) or not _mbid(release.get('id')):
        return _rejected('missing_release_id', matches=[], proposals=[])
    rid = _mbid(release['id'])
    if any(not isinstance(a, Mapping) or not isinstance(a.get('tags'), Mapping) or not a.get('id') for a in assets):
        return _rejected('invalid_local_assets', matches=[], proposals=[])
    if len({str(a['id']) for a in assets}) != len(assets):
        return _rejected('duplicate_local_assets', matches=[], proposals=[])
    tracks, error = _release_tracks(release)
    if error:
        return _rejected(error, matches=[], proposals=[])
    if any('track-count' not in medium for medium in release['media']):
        return _rejected('incomplete_release_media', matches=[], proposals=[])
    if len(assets) != len(tracks):
        return _rejected('selected_release_track_count_mismatch', matches=[], proposals=[])
    by_position = {(t['disc'], t['position']): t for t in tracks}
    local_positions, options = set(), {}
    for asset in assets:
        tags = asset['tags']
        position = (_position(tags.get('disc_number')), _position(tags.get('track_number')))
        if None in position or position not in by_position or position in local_positions:
            return _rejected('selected_release_position_mismatch', matches=[], proposals=[])
        local_positions.add(position)
        ids = source_ids(tags, asset.get('raw_tags'))
        if ids['issues'] or ids['release_id'] and ids['release_id'] != rid:
            return _rejected('conflicting_source_ids', matches=[], proposals=[])
        candidates = [t for t in tracks
                      if (not ids['recording_id'] or ids['recording_id'] == t['recording_id'])
                      and (not ids['release_track_id'] or ids['release_track_id'] == t['release_track_id'])]
        if not candidates:
            return _rejected('conflicting_source_ids', matches=[], proposals=[])
        if ids['recording_id'] or ids['release_track_id']:
            title_anchors = [t for t in tracks if duration_matches(tags.get('duration'), t['duration'])
                             and title_identity(tags.get('title'), t['title'],
                                 t['track'].get('artist-credit', t['track']['recording'].get('artist-credit')))]
            if len(title_anchors) == 1 and title_anchors[0] not in candidates:
                return _rejected('conflicting_source_ids', matches=[], proposals=[])
        candidates = [t for t in candidates if duration_matches(tags.get('duration'), t['duration'])]
        if not candidates:
            return _rejected('selected_release_duration_mismatch', matches=[], proposals=[])
        options[str(asset['id'])] = candidates
    if local_positions != set(by_position):
        return _rejected('selected_release_position_mismatch', matches=[], proposals=[])
    assignments, reserved = {}, set()
    # Reserve every unambiguous exact-title anchor before considering local
    # positions. This prevents a translated first track taking a known second
    # track's recording merely because the imported order differs.
    for asset in assets:
        exact = [t for t in options[str(asset['id'])] if title_identity(asset['tags'].get('title'), t['title'],
                 t['track'].get('artist-credit', t['track']['recording'].get('artist-credit')))]
        if len(exact) == 1:
            track = exact[0]
            if track['release_track_id'] in reserved:
                return _rejected('selected_release_ambiguous_match', matches=[], proposals=[])
            assignments[str(asset['id'])] = track
            reserved.add(track['release_track_id'])
    # Position association is permitted only for this explicit reviewed mode.
    for asset in assets:
        aid, tags = str(asset['id']), asset['tags']
        if aid in assignments:
            continue
        preferred = by_position[(_position(tags.get('disc_number')), _position(tags.get('track_number')))]
        if preferred in options[aid] and preferred['release_track_id'] not in reserved:
            assignments[aid] = preferred
            reserved.add(preferred['release_track_id'])
    # Remaining timing evidence must resolve uniquely; never choose result
    # order or a speculative permutation when two renditions remain plausible.
    while len(assignments) < len(assets):
        progress = False
        for asset in assets:
            aid = str(asset['id'])
            if aid in assignments:
                continue
            remaining = [t for t in options[aid] if t['release_track_id'] not in reserved]
            if not remaining:
                return _rejected('selected_release_ambiguous_match', matches=[], proposals=[])
            if len(remaining) == 1:
                assignments[aid] = remaining[0]
                reserved.add(remaining[0]['release_track_id'])
                progress = True
        if not progress:
            return _rejected('selected_release_ambiguous_match', matches=[], proposals=[])
    matched = [(asset, assignments[str(asset['id'])]) for asset in assets]
    album, album_people, error = artist_credit(release.get('artist-credit'), 'album')
    if error:
        return _rejected(error, matches=[], proposals=[])
    proposals = []
    for asset, match in matched:
        track, tags = match['track'], asset['tags']
        scoped = track if 'artist-credit' in track else track['recording']
        credits, people, error = artist_credit(scoped.get('artist-credit'))
        if error:
            return _rejected(error, matches=[], proposals=[])
        title_matches = title_identity(tags.get('title'), match['title'], scoped.get('artist-credit'))
        album_matches = bool(comparison_key(release.get('title')) and
                             comparison_key(tags.get('album')) == comparison_key(release.get('title')))
        evidence = dict(recording_id=match['recording_id'], release_id=rid,
                        release_track_id=match['release_track_id'],
                        source_urls=['https://musicbrainz.org/release/' + rid,
                                     'https://musicbrainz.org/recording/' + match['recording_id']],
                        participants=people + album_people,
                        credit_scope='release_track' if scoped is track else 'recording',
                        local_title=tags.get('title'), local_album=tags.get('album'),
                        source_title=match['title'], source_album=release.get('title'),
                        title_matches=title_matches, album_matches=album_matches,
                        title=match['title'], duration_ms=match['duration'],
                        disc_number=match['disc'], track_number=match['position'],
                        local_disc_number=_position(tags.get('disc_number')),
                        local_track_number=_position(tags.get('track_number')),
                        position_matches=(_position(tags.get('disc_number')), _position(tags.get('track_number')))
                                         == (match['disc'], match['position']),
                        matching_order='administrator_selected',
                        local_track_count=len(assets), release_track_count=len(tracks))
        proposals.append(dict(asset_id=str(asset['id']), accepted=True,
                              confidence='selected_release_review', reason=None,
                              credits=credits + album, evidence=evidence))
    return dict(accepted=True, confidence='selected_release_review', reason=None, credits=[],
                evidence=dict(release_id=rid, source_urls=['https://musicbrainz.org/release/' + rid],
                              matching_order='administrator_selected'),
                matches=[dict(asset_id=str(a['id']), release_track_id=t['release_track_id']) for a, t in matched],
                proposals=proposals)
