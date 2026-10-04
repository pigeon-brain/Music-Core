"""Recording identity is established before proposing participant boundaries."""
import copy
from uuid import UUID

import pytest

from core.artist_evidence import (artist_credit, comparison_key, duration_matches,
                                 recording_proposal, release_proposals,
                                 select_release_proposals, source_ids, title_identity,
                                 select_recording_proposal, release_consensus_proposals,
                                 selected_release_proposals)


def ident(number):
    return str(UUID(int=number))


def credit(name='Actual artist', number=1, **extra):
    return dict(name=name, joinphrase='', artist=dict(id=ident(number), name=name), **extra)


def catalog(count=4):
    tracks, assets = [], []
    for i in range(1, count + 1):
        rec = dict(id=ident(100 + i), title=f'Song {i}', length=200000 + i * 1000,
                   **{'artist-credit': [credit(f'Performer {i}', i)]})
        tracks.append(dict(id=ident(200 + i), title=f'Song {i}', position=i,
                           length=rec['length'], recording=rec))
        assets.append(dict(id=f'asset-{i}', tags=dict(title=f'Song {i}', album='The Album',
                                                    artist=['Incorrect; malformed / credit'],
                                                    album_artist=['Incorrect album artist'],
                                                    duration=201 + i - 1, disc_number=1, track_number=i),
                           raw_tags={}))
    release = dict(id=ident(500), title='The Album', **{'artist-credit': [credit('Album owner', 80)]},
                   media=[dict(position=1, **{'track-count': count}, tracks=tracks)])
    return assets, release


def test_comparison_normalizes_only_evidence_and_keeps_version_words():
    assert comparison_key('Ｆｕｌｌ　Ｃａｓｅ—É\u200b') == comparison_key('full case e')
    assert comparison_key('Song (live)') != comparison_key('Song')
    assert comparison_key('Łódź') != comparison_key('Lodz')
    assert comparison_key('ば') != comparison_key('は')


def test_recording_requires_actual_id_title_and_duration():
    assets, release = catalog()
    rec = release['media'][0]['tracks'][0]['recording']
    tags = assets[0]['tags']
    assert recording_proposal(tags, rec)['reason'] == 'missing_tag_recording_id'
    tags['musicbrainz_recording_id'] = [rec['id']]
    result = recording_proposal(tags, rec)
    assert result['accepted']
    assert result['credits'][0]['name'] == 'Performer 1'
    assert result['evidence']['recording_id'] == rec['id']
    assert result['evidence']['source_urls'] == ['https://musicbrainz.org/recording/' + rec['id']]
    tags['duration'] = 400
    assert recording_proposal(tags, rec)['reason'] == 'recording_duration_mismatch'
    tags['duration'] = 201
    tags['title'] = 'Song 1 (live)'
    assert not recording_proposal(tags, rec)['accepted']


@pytest.mark.parametrize('names', [('Earth, Wind & Fire', 'AC/DC'), ('名前（CV：人, 人）', 'A / B')])
def test_credit_arrays_preserve_literal_names_and_joinphrases(names):
    first = credit(names[0], 1)
    first['joinphrase'] = ' & '
    first['artist']['name'] = 'Canonical'
    first['artist']['aliases'] = [dict(name='Other language', locale='ja')]
    credits, evidence, error = artist_credit([first, credit(names[1], 2)])
    assert error is None
    assert [c['name'] for c in credits] == list(names)
    assert all(c['source'] == 'musicbrainz' for c in credits)
    assert evidence[0]['joinphrase'] == ' & '
    assert evidence[0]['canonical_name'] == 'Canonical'
    assert evidence[0]['aliases'][0]['name'] == 'Other language'


@pytest.mark.parametrize('malformed', [None, [], 'A / B', [{'name': 'A'}],
                                      [credit('A'), credit('B')]])
def test_missing_or_duplicate_artist_ids_never_propose_split(malformed):
    assert artist_credit(malformed)[2]


def test_source_ids_accept_aligned_raw_and_normalized_tags_but_reject_conflicts():
    assert source_ids({'musicbrainz_recording_id': [ident(1)]},
                      {'TXXX:MusicBrainz Track Id': [ident(1)]})['recording_id'] == ident(1)
    assert source_ids({}, {'MUSICBRAINZ_RELEASETRACKID': [ident(2)]})['release_track_id'] == ident(2)
    result = source_ids({'musicbrainz_recording_id': [ident(1)]},
                        {'TXXX:MusicBrainz Track Id': [ident(2)]})
    assert result['issues']
    assert result['recording_id'] is None
    assert source_ids({'musicbrainz_release_id': ['not-an-id']})['issues']


def test_confirmed_release_recovers_wrong_artist_without_using_raw_artist():
    assets, release = catalog()
    result = release_proposals(assets, release)
    assert result['accepted']
    assert len(result['proposals']) == 4
    for i, proposal in enumerate(result['proposals'], 1):
        assert proposal['credits'][0]['name'] == f'Performer {i}'
        assert proposal['credits'][1]['role'] == 'album'
        assert proposal['evidence']['release_track_id'] == ident(200 + i)
        assert proposal['evidence']['unique_title_count'] == 4


def test_edition_track_credit_overrides_recording_display_name():
    assets, release = catalog()
    track = release['media'][0]['tracks'][0]
    track['artist-credit'] = [credit('リリース表記', 1)]
    result = release_proposals(assets, release)
    proposal = next(p for p in result['proposals'] if p['asset_id'] == 'asset-1')
    assert proposal['credits'][0]['name'] == 'リリース表記'
    assert proposal['evidence']['credit_scope'] == 'release_track'


def test_ambiguous_edition_rejects_without_choosing_first_search_result():
    assets, release = catalog()
    other = copy.deepcopy(release)
    other['id'] = ident(501)
    other['artist-credit'] = [credit('Different edition album artist', 81)]
    for order in ([release, other], [other, release]):
        result = select_release_proposals(assets, order)
        assert result['reason'] == 'ambiguous_release'
        assert result['proposals'] == []


def test_tagged_release_disambiguates_search_but_stale_ids_fail_timing():
    assets, release = catalog()
    for asset in assets:
        asset['tags']['musicbrainz_release_id'] = [release['id']]
    other = copy.deepcopy(release)
    other['id'] = ident(501)
    assert select_release_proposals(assets, [other, release])['accepted']
    for asset in assets:
        asset['tags']['duration'] += 50
    assert not release_proposals(assets, release, explicit=True)['accepted']


def test_release_uses_all_local_tracks_for_majority_requirement():
    assets, release = catalog(7)
    for asset in assets[3:]:
        asset['tags']['title'] = 'Unknown title'
    assert release_proposals(assets, release)['reason'] == 'insufficient_release_context'


def test_untagged_two_tracks_are_insufficient_but_tagged_single_is_validated():
    assets, release = catalog(2)
    assert not release_proposals(assets, release)['accepted']
    for asset in assets:
        asset['tags']['musicbrainz_release_id'] = [release['id']]
    assert release_proposals(assets, release, explicit=True)['accepted']
    assets[0]['tags']['duration'] += 50
    assert not release_proposals(assets, release, explicit=True)['accepted']


def test_duplicate_titles_need_positions_or_tagged_recording_identity():
    assets, release = catalog(5)
    release['media'][0]['tracks'][4]['title'] = 'Song 1'
    assets[4]['tags']['title'] = 'Song 1'
    for asset in (assets[0], assets[4]):
        asset['tags'].pop('track_number')
        asset['tags']['duration'] = 203
    result = release_proposals(assets, release)
    assert result['accepted']  # Remaining three unique titles prove context.
    rejected = [p for p in result['proposals'] if not p['accepted']]
    assert len(rejected) == 2
    assert all(p['reason'] == 'ambiguous_track' for p in rejected)


def test_duplicate_local_matches_do_not_inflate_confirmation():
    assets, release = catalog()
    assets.append(copy.deepcopy(assets[0]))
    assets[-1]['id'] = 'duplicate-file'
    assert release_proposals(assets, release)['reason'] == 'duplicate_local_track_match'


@pytest.mark.parametrize('field', ['musicbrainz_recording_id', 'musicbrainz_release_track_id', 'musicbrainz_release_id'])
def test_conflicting_existing_source_ids_prevent_that_track_or_release(field):
    assets, release = catalog()
    assets[0]['tags'][field] = [ident(999)]
    result = release_proposals(assets, release)
    assert not any(p['accepted'] and p['asset_id'] == 'asset-1' for p in result['proposals'])


def test_missing_titles_ids_or_incomplete_media_never_change_credits():
    assets, release = catalog()
    release['media'][0]['tracks'][0]['recording'].pop('id')
    assert not release_proposals(assets, release)['accepted']
    assets, release = catalog()
    release['media'][0]['tracks'].pop()
    assert release_proposals(assets, release)['reason'] == 'incomplete_release_media'


def test_wrapper_matches_only_fetched_title_and_fetched_artist_pair():
    external = [credit('HEALTH', 1)]
    assert title_identity('“Health” by Major Crimes', 'Major Crimes', external)
    assert title_identity('“Major Crimes” by Health', 'Major Crimes', external)
    assert not title_identity('“Random Artist” by Major Crimes', 'Major Crimes', external)
    assert not title_identity('“Major Crimes (live)” by Health', 'Major Crimes', external)
    assert not title_identity('Health by Major Crimes', 'Major Crimes', external)
    external[0]['artist']['aliases'] = [dict(name='Fetched translated name')]
    assert title_identity('“Major Crimes” by Fetched translated name', 'Major Crimes', external)


def test_release_confirmation_handles_wrappers_without_trusting_raw_artist():
    assets, release = catalog()
    for i, asset in enumerate(assets, 1):
        asset['tags']['title'] = f'“Performer {i}” by Song {i}'
    assert release_proposals(assets, release)['accepted']


@pytest.mark.parametrize('local, external, expected', [(200, 200100, True), (200, 206000, False),
                                                      (None, 200000, False), (200, None, False),
                                                      (float('nan'), 200000, False)])
def test_duration_requires_plausible_measured_length(local, external, expected):
    assert duration_matches(local, external) is expected


def test_recording_search_matches_identity_without_fabricating_local_tag_ids():
    assets, release = catalog()
    tags = assets[0]['tags']
    original = copy.deepcopy(tags)
    recording = release['media'][0]['tracks'][0]['recording']
    unrelated = copy.deepcopy(recording)
    unrelated['title'] = 'Song 1 (live)'
    unrelated['id'] = ident(990)
    result = select_recording_proposal(tags, [unrelated, recording])
    assert result['accepted']
    assert result['confidence'] == 'matched_recording_context'
    assert result['evidence']['recording_id'] == recording['id']
    assert result['evidence']['release_id'] is None
    assert result['evidence']['credit_scope'] == 'recording'
    assert all(c['role'] == 'primary' for c in result['credits'])
    assert tags == original


def test_recording_search_refuses_equally_plausible_distinct_recordings():
    assets, release = catalog()
    recording = release['media'][0]['tracks'][0]['recording']
    other = copy.deepcopy(recording)
    other['id'] = ident(990)
    other['artist-credit'] = [credit('Other performer', 90)]
    for order in ([recording, other], [other, recording]):
        result = select_recording_proposal(assets[0]['tags'], order)
        assert result['reason'] == 'ambiguous_recording'
        assert result['credits'] == []
    assets[0]['tags']['musicbrainz_recording_id'] = [recording['id']]
    assert select_recording_proposal(assets[0]['tags'], [other, recording])['accepted']


def test_recording_search_refuses_duplicate_entity_payload_with_conflicting_credits():
    assets, release = catalog()
    recording = release['media'][0]['tracks'][0]['recording']
    other = copy.deepcopy(recording)
    other['artist-credit'][0]['name'] = '異なる表記'
    result = select_recording_proposal(assets[0]['tags'], [recording, other])
    assert result['reason'] == 'conflicting_recording_credit'
    other['artist-credit'][0]['name'] = recording['artist-credit'][0]['name']
    other['artist-credit'][0]['artist']['aliases'] = [dict(name='Fetched alias')]
    result = select_recording_proposal(assets[0]['tags'], [recording, other])
    assert result['accepted']
    assert result['evidence']['participants'][0]['aliases'][0]['name'] == 'Fetched alias'


def test_recording_search_does_not_ignore_source_tag_conflicts_or_stale_id():
    assets, release = catalog()
    recording = release['media'][0]['tracks'][0]['recording']
    tags = assets[0]['tags']
    tags['musicbrainz_recording_id'] = [ident(990)]
    assert not select_recording_proposal(tags, [recording])['accepted']
    assert select_recording_proposal(tags, [recording],
                                     {'musicbrainz_trackid': [recording['id']]})['reason'] == 'conflicting_source_ids'
    tags.pop('musicbrainz_recording_id')
    tags['musicbrainz_release_track_id'] = [ident(201)]
    assert select_recording_proposal(tags, [recording])['reason'] == 'release_track_identity_unverified'


@pytest.mark.parametrize('field', ['length', 'id'])
def test_recording_search_does_not_discard_incomplete_same_title_candidates(field):
    assets, release = catalog()
    recording = release['media'][0]['tracks'][0]['recording']
    other = copy.deepcopy(recording)
    other['id'] = ident(990)
    other.pop(field)
    assert select_recording_proposal(assets[0]['tags'], [recording, other])['reason'] == 'incomplete_recording_context'


def editions():
    assets, release = catalog()
    other = copy.deepcopy(release)
    other['id'] = ident(501)
    for track in other['media'][0]['tracks']:
        track['id'] = ident(int(UUID(track['id'])) + 1000)
    return assets, release, other


def test_editions_can_establish_recording_consensus_without_claiming_release():
    assets, release, other = editions()
    result = release_consensus_proposals(assets, [release, other])
    assert result['accepted']
    assert result['evidence']['release_id'] is None
    assert len(result['proposals']) == len(assets)
    for proposal in result['proposals']:
        evidence = proposal['evidence']
        assert evidence['release_id'] is None
        assert evidence['release_track_id'] is None
        assert evidence['credit_scope'] == 'recording_consensus'
        assert len(evidence['source_urls']) == 3
        assert set(evidence['candidate_release_ids']) == {release['id'], other['id']}
        assert {c['role'] for c in proposal['credits']} == {'primary', 'album'}


def test_edition_consensus_excludes_disagreeing_album_participants():
    assets, release, other = editions()
    other['artist-credit'] = [credit('Different album owner', 90)]
    result = release_consensus_proposals(assets, [release, other])
    assert result['accepted']
    assert all({c['role'] for c in p['credits']} == {'primary'} for p in result['proposals'])
    assert all(all(person['role'] == 'primary' for person in p['evidence']['participants'])
               for p in result['proposals'])


def test_edition_display_variants_use_only_unanimous_recording_credit():
    assets, release, other = editions()
    other['media'][0]['tracks'][0]['artist-credit'] = [credit('日本語のリリース表記', 1)]
    result = release_consensus_proposals(assets, [release, other])
    proposal = next(p for p in result['proposals'] if p['asset_id'] == 'asset-1')
    assert proposal['accepted']
    assert proposal['credits'][0]['name'] == 'Performer 1'
    assert proposal['evidence']['credit_scope'] == 'recording_consensus'
    other['media'][0]['tracks'][0]['recording']['artist-credit'][0]['name'] = '異なる録音表記'
    result = release_consensus_proposals(assets, [release, other])
    proposal = next(p for p in result['proposals'] if p['asset_id'] == 'asset-1')
    assert not proposal['accepted']
    assert proposal['reason'] == 'conflicting_recording_credit'


@pytest.mark.parametrize('change', ['recording_id', 'participant_id'])
def test_consensus_refuses_track_when_recording_or_performer_identity_differs(change):
    assets, release, other = editions()
    track = other['media'][0]['tracks'][0]
    if change == 'recording_id':
        track['recording']['id'] = ident(990)
    else:
        track['recording']['artist-credit'] = [credit('Different performer', 90)]
    result = release_consensus_proposals(assets, [release, other])
    proposal = next(p for p in result['proposals'] if p['asset_id'] == 'asset-1')
    assert not proposal['accepted']
    assert proposal['reason'] == 'conflicting_recording_consensus'
    assert all(p['accepted'] for p in result['proposals'] if p['asset_id'] != 'asset-1')


@pytest.mark.parametrize('role', ['composer', 'lyricist', 'remixer', 'conductor'])
def test_relationship_roles_preserve_entity_boundaries(role):
    credits, _, error = artist_credit([credit('Related contributor')], role)
    assert error is None
    assert credits[0]['role'] == role


def test_unordered_release_matches_reordered_whole_album_with_position_evidence():
    assets, release = catalog()
    for asset in assets:
        asset['tags']['track_number'] = 5 - asset['tags']['track_number']
        asset['tags']['disc_number'] = 2
    assert not release_proposals(assets, release)['accepted']
    result = release_proposals(assets, release, unordered=True)
    assert result['accepted']
    assert result['evidence']['matching_order'] == 'unordered'
    for i, proposal in enumerate(result['proposals'], 1):
        assert proposal['evidence']['local_track_number'] == 5 - i
        assert proposal['evidence']['local_disc_number'] == 2
        assert proposal['evidence']['track_number'] == i
        assert proposal['evidence']['disc_number'] == 1
    assert select_release_proposals(assets, [release], unordered=True)['accepted']


@pytest.mark.parametrize('count', [1, 2])
def test_unordered_single_or_two_tracks_never_waive_context_even_with_ids(count):
    assets, release = catalog(count)
    for asset in assets:
        asset['tags']['musicbrainz_release_id'] = [release['id']]
        asset['tags']['track_number'] = 9
    assert not release_proposals(assets, release, explicit=True, unordered=True)['accepted']


@pytest.mark.parametrize('field', ['musicbrainz_recording_id', 'musicbrainz_release_track_id', 'musicbrainz_release_id'])
def test_unordered_matching_keeps_source_id_constraints(field):
    assets, release = catalog()
    assets[0]['tags'][field] = [ident(999)]
    for asset in assets:
        asset['tags']['track_number'] = 9
    result = release_proposals(assets, release, unordered=True)
    assert not any(p['accepted'] and p['asset_id'] == 'asset-1' for p in result['proposals'])


def test_unordered_consensus_does_not_claim_source_positions_across_editions():
    assets, release, other = editions()
    for asset in assets:
        asset['tags']['track_number'] = 9
    result = release_consensus_proposals(assets, [release, other], unordered=True)
    assert result['accepted']
    for proposal in result['proposals']:
        assert proposal['evidence']['local_track_number'] == 9
        assert proposal['evidence']['release_track_id'] is None
        assert 'track_number' not in proposal['evidence']


def test_selected_release_reviews_translated_titles_with_complete_positions_and_timing():
    assets, release = catalog(3)
    for i, asset in enumerate(assets, 1):
        asset['tags']['title'] = f'翻訳された曲名 {i}'
        asset['tags']['album'] = '翻訳されたアルバム'
    original = copy.deepcopy(assets)
    assert not release_proposals(assets, release)['accepted']
    result = selected_release_proposals(assets, release)
    assert result['accepted']
    assert result['confidence'] == 'selected_release_review'
    assert assets == original
    for i, proposal in enumerate(result['proposals'], 1):
        assert proposal['credits'][0]['name'] == f'Performer {i}'
        assert proposal['evidence']['local_title'] == f'翻訳された曲名 {i}'
        assert proposal['evidence']['source_title'] == f'Song {i}'
        assert proposal['evidence']['local_album'] == '翻訳されたアルバム'
        assert proposal['evidence']['source_album'] == 'The Album'
        assert proposal['evidence']['title_matches'] is False
        assert proposal['evidence']['album_matches'] is False
        assert proposal['evidence']['matching_order'] == 'administrator_selected'
        assert 'musicbrainz_recording_id' not in assets[i - 1]['tags']


@pytest.mark.parametrize('field', ['musicbrainz_recording_id', 'musicbrainz_release_track_id', 'musicbrainz_release_id'])
def test_selected_release_never_overrides_contradicting_source_ids(field):
    assets, release = catalog(3)
    assets[0]['tags'][field] = [ident(999)]
    result = selected_release_proposals(assets, release)
    assert result['reason'] == 'conflicting_source_ids'
    assert result['proposals'] == []


@pytest.mark.parametrize('change, reason', [
    ('count', 'selected_release_track_count_mismatch'),
    ('duplicate_position', 'selected_release_position_mismatch'),
    ('missing_disc', 'selected_release_position_mismatch'),
    ('wrong_position', 'selected_release_position_mismatch'),
    ('duration', 'selected_release_duration_mismatch'),
    ('missing_external_count', 'incomplete_release_media'),
])
def test_selected_release_requires_complete_count_positions_and_durations(change, reason):
    assets, release = catalog(3)
    if change == 'count':
        assets.pop()
    elif change == 'duplicate_position':
        assets[1]['tags']['track_number'] = 1
    elif change == 'missing_disc':
        assets[0]['tags'].pop('disc_number')
    elif change == 'wrong_position':
        assets[0]['tags']['track_number'] = 9
    elif change == 'duration':
        assets[0]['tags']['duration'] += 40
    else:
        release['media'][0].pop('track-count')
    result = selected_release_proposals(assets, release)
    assert result['reason'] == reason
    assert result['proposals'] == []


def test_selected_release_accepts_existing_source_ids_when_all_match():
    assets, release = catalog(3)
    for asset, track in zip(assets, release['media'][0]['tracks']):
        asset['tags'].update(musicbrainz_recording_id=[track['recording']['id']],
                             musicbrainz_release_id=[release['id']],
                             musicbrainz_release_track_id=[track['id']])
    result = selected_release_proposals(assets, release)
    assert result['accepted']
    assert all(p['evidence']['title_matches'] and p['evidence']['album_matches'] for p in result['proposals'])


def test_selected_release_reserves_known_reordered_titles_before_translated_position():
    assets, release = catalog(3)
    assets[0]['tags']['title'] = 'Translated English rendition'
    assets[1]['tags']['title'] = 'Song 1'
    assets[2]['tags']['title'] = 'Song 3'
    result = selected_release_proposals(assets, release)
    assert result['accepted']
    proposals = {p['asset_id']: p for p in result['proposals']}
    assert proposals['asset-1']['evidence']['recording_id'] == ident(102)
    assert proposals['asset-2']['evidence']['recording_id'] == ident(101)
    assert proposals['asset-3']['evidence']['recording_id'] == ident(103)
    assert not proposals['asset-1']['evidence']['position_matches']
    assert not proposals['asset-2']['evidence']['position_matches']
    assert proposals['asset-3']['evidence']['position_matches']
    assert proposals['asset-1']['evidence']['local_track_number'] == 1
    assert proposals['asset-1']['evidence']['track_number'] == 2


def test_selected_release_refuses_ambiguous_remaining_translated_renditions():
    assets, release = catalog(4)
    assets[0]['tags']['title'] = 'Song 3'
    assets[1]['tags']['title'] = 'Song 4'
    assets[2]['tags']['title'] = 'Translated song A'
    assets[3]['tags']['title'] = 'Translated song B'
    for asset in assets:
        asset['tags']['duration'] = 200
    for track in release['media'][0]['tracks']:
        track['length'] = 200000
    result = selected_release_proposals(assets, release)
    assert result['reason'] == 'selected_release_ambiguous_match'
    assert result['proposals'] == []


def test_selected_release_reordered_anchors_keep_source_id_constraints():
    assets, release = catalog(3)
    assets[0]['tags']['title'] = 'Translated English rendition'
    assets[1]['tags']['title'] = 'Song 1'
    assets[1]['tags']['musicbrainz_recording_id'] = [ident(101)]
    assert selected_release_proposals(assets, release)['accepted']
    assets[1]['tags']['musicbrainz_recording_id'] = [ident(102)]
    assert selected_release_proposals(assets, release)['reason'] == 'conflicting_source_ids'
    assets[1]['tags']['musicbrainz_recording_id'] = [ident(999)]
    result = selected_release_proposals(assets, release)
    assert result['reason'] == 'conflicting_source_ids'
    assert result['proposals'] == []
