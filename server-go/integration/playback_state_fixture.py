"""Capture actual Python PlaybackService.command states without a database/server.

Ownership, receipts, source resolution, asset checks and SQL commit are replaced;
the production state engine, position/repeat/shuffle helpers and snapshot run.
"""
from copy import deepcopy
from datetime import datetime, timezone
import json
from pathlib import Path
from types import SimpleNamespace
from unittest.mock import patch
from uuid import UUID

from fastapi import HTTPException
from core import playback
from core.models import PlaybackSession


def ident(value):
    return str(UUID(int=value))


NOW = datetime(2026, 10, 5, 12, 34, 56, 123456, tzinfo=timezone.utc)
ASSETS = [ident(100+i) for i in range(3)]
ORIGIN = {'kind': 'selection', 'evaluated_at': '2020-01-01T00:00:00+00:00',
          'label': '曲🎵', 'values': [True, None, 9007199254740993]}
QUEUE = [{'id': ident(i+1), 'asset_id': asset, 'origin': deepcopy(ORIGIN)}
         for i, asset in enumerate((ASSETS[0], ASSETS[1], ASSETS[0]))]
BASE = dict(id=ident(10), owner_id='synthetic-playback-state', name='合成 🎵', queue=QUEUE,
    queue_version=3, repeat_mode='off', shuffled=False, ordered_ids=[],
    auto_dj={'enabled': False, 'message': 'synthetic', 'distribution': {'counts': [9007199254740993]}},
    version=7, transport_revision=11, seek_revision=13, current_entry_id=QUEUE[1]['id'],
    desired_state='playing', desired_position=7.25, playback_id=ident(11),
    playback_started_at='2020-01-01T00:00:00+00:00', listened_seconds=2.5,
    output_id=ident(12), output_label='Synthetic output 🎵', output_generation=9,
    lease_digest='a'*64, lease_until=NOW.timestamp()+100, report_sequence=4,
    reported_entry_id=QUEUE[1]['id'], reported_revision=11, reported_state='playing',
    reported_position=12.5, reported_at=NOW.timestamp()-4, reported_error=None,
    updated_at='2020-01-02T00:00:00+00:00')
assert set(BASE) == {column.name for column in PlaybackSession.__table__.columns}


class FakeDB:
    """Production command never reaches SQL when the commit boundary is replaced."""


class ReverseRandom:
    def shuffle(self, values):
        values.reverse()

    def sample(self, values, count):
        assert count == len(values)
        return list(reversed(values))


cases = []


def add(name, action, fields=None, row_changes=None, source_ids=None, unavailable=(), now=NOW):
    data = deepcopy(BASE)
    data.update(deepcopy(row_changes or {}))
    raw = {'command_id': ident(20), 'expected_version': data['version'], 'action': action, **(fields or {})}
    if action in ('replace', 'append', 'insert_next'):
        raw.setdefault('source', {'playlist_id': ident(30)})
    body = playback.Command.model_validate(raw)
    row = SimpleNamespace(**deepcopy(data))
    service = playback.PlaybackService('synthetic-state-secret')
    service.clock = lambda: now.timestamp()
    supplied_ids = [ASSETS[0], ASSETS[1], ASSETS[0]] if source_ids is None else list(source_ids)
    source_origin = deepcopy(ORIGIN)
    generated, created, source_called = [], [], False

    def uid():
        value = ident(1000+len(generated))
        generated.append(value)
        return value

    def resolve(db, actor, source):
        nonlocal source_called
        source_called = True
        return supplied_ids, source_origin

    def assets(db, actor, entries, require_available=False):
        if action in ('replace', 'append', 'insert_next'):
            created.extend(entries)
        found = {}
        for entry in entries:
            asset = SimpleNamespace(tags={}, status='missing' if entry['asset_id'] in unavailable else 'available')
            library = SimpleNamespace(status='available')
            assert not require_available or service.available(asset, library), 'availability errors belong to storage/resolution'
            found[entry['asset_id']] = (asset, library)
        return found

    def commit(db, actor, original, state, command, digest, action, **kwargs):
        # Capture BEFORE queue_revision/version/updated_at, which belong to the
        # repository's transaction rather than applyPlaybackCommand.
        return deepcopy(state)

    record = {'name': name, 'row': data, 'payload': body.model_dump(mode='json'), 'now': now.isoformat()}
    with patch.object(service, 'owned', return_value=row), \
         patch.object(service, 'receipt', return_value=(None, 'synthetic')), \
         patch.object(service, 'assets', side_effect=assets), \
         patch.object(service, 'commit_command', side_effect=commit), \
         patch.object(playback, 'uid', side_effect=uid), \
         patch.object(playback.random, 'SystemRandom', return_value=ReverseRandom()):
        try:
            record['state'] = service.command(FakeDB(), SimpleNamespace(user_id=data['owner_id']), data['id'], body, resolve)
            record['valid'] = True
        except HTTPException as error:
            record.update(valid=False, status=error.status_code, detail=error.detail)
    assert vars(row) == data, 'Python command mutated its input row'
    # Added entry IDs have already been assigned by the repository caller. The
    # engine callback only supplies subsequent select_entry playback IDs.
    used_for_creation = len(supplied_ids) if source_called else 0
    record['new_ids'] = generated[used_for_creation:]
    if body.random_start:
        created = [entry for entry in created if entry['asset_id'] not in unavailable]
    record['added'] = deepcopy(created)
    cases.append(record)


empty = {'queue': [], 'current_entry_id': None, 'ordered_ids': []}
no_current = {'current_entry_id': None}
unknown_current = {'current_entry_id': ident(99)}
shuffled = {'queue': [QUEUE[2], QUEUE[1], QUEUE[0]], 'shuffled': True,
            'ordered_ids': [entry['id'] for entry in QUEUE]}
pending = {'auto_dj': {'enabled': True, 'message': 'waiting', 'continuation':
    {'entry_id': QUEUE[1]['id'], 'playback_id': ident(11), 'expires_at': NOW.timestamp()+60},
    'extra': {'large': 9007199254740993}}}

for label, continuation in (('null', None), ('empty object', {}), ('empty list', []),
                            ('false', False), ('zero', 0), ('empty text', '')):
    add('pause false continuation '+label, 'pause',
        row_changes={'auto_dj': {'enabled': True, 'message': 'original', 'continuation': continuation}})

for action in ('play', 'pause', 'stop', 'next', 'previous', 'clear', 'release_output'):
    for label, changes in (('normal', {}), ('empty', empty), ('no current', no_current),
                           ('unknown current', unknown_current), ('stopped', {'desired_state': 'stopped'}),
                           ('paused', {'desired_state': 'paused'}), ('pending continuation', pending),
                           ('reported mismatch', {'reported_revision': 10}),
                           ('reported entry mismatch', {'reported_entry_id': QUEUE[0]['id']})):
        add(f'{action} {label}', action, row_changes=changes)

for mode in ('off', 'one', 'all'):
    add(f'repeat {mode}', 'repeat', {'repeat_mode': mode})
    add(f'repeat {mode} pending', 'repeat', {'repeat_mode': mode}, pending)
    for action in ('next', 'previous'):
        for index in (0, 2):
            add(f'{action} repeat {mode} index {index}', action,
                row_changes={'repeat_mode': mode, 'current_entry_id': QUEUE[index]['id']})
            add(f'{action} shuffled repeat {mode} index {index}', action,
                row_changes={**shuffled, 'repeat_mode': mode, 'current_entry_id': QUEUE[index]['id']})

for enabled in (True, False):
    for label, changes in (('normal', {}), ('shuffled', shuffled), ('empty', empty),
                           ('no current', no_current), ('unknown current', unknown_current),
                           ('current last', {'current_entry_id': QUEUE[-1]['id']}),
                           ('partial original order', {**shuffled, 'ordered_ids': [QUEUE[1]['id']]}),
                           ('pending', pending)):
        add(f'shuffle {enabled} {label}', 'shuffle', {'shuffled': enabled}, changes)

for action in ('move', 'remove', 'select'):
    for index in range(3):
        fields = {'entry_id': QUEUE[index]['id']}
        add(f'{action} entry {index}', action, fields)
        add(f'{action} shuffled entry {index}', action, fields, shuffled)
        add(f'{action} pending entry {index}', action, fields, pending)
    add(f'{action} absent entry', action, {'entry_id': ident(99)})
    add(f'{action} empty queue', action, {'entry_id': QUEUE[0]['id']}, empty)
for before in (None, QUEUE[0]['id'], QUEUE[1]['id'], QUEUE[2]['id'], ident(99)):
    add(f'move before {before}', 'move', {'entry_id': QUEUE[1]['id'], 'before_entry_id': before}, shuffled)
for ready in (None, False, True):
    add(f'select ready {ready}', 'select', {'entry_id': QUEUE[2]['id'], 'play_when_ready': ready})
add('remove duplicated entry IDs', 'remove', {'entry_id': QUEUE[1]['id']},
    {'queue': [QUEUE[0], QUEUE[1], QUEUE[1], QUEUE[2]], 'ordered_ids': [entry['id'] for entry in QUEUE]})
add('move duplicated entry IDs', 'move', {'entry_id': QUEUE[1]['id'], 'before_entry_id': QUEUE[0]['id']},
    {'queue': [QUEUE[0], QUEUE[1], QUEUE[1], QUEUE[2]]})

for position in (0, 7.25, 86400):
    add(f'seek {position}', 'seek', {'position': position})
    add(f'seek {position} pending', 'seek', {'position': position}, pending)
add('seek no current', 'seek', {'position': 1}, no_current)
add('seek unknown current', 'seek', {'position': 1}, unknown_current)
add('seek empty', 'seek', {'position': 1}, empty)
add('release no output', 'release_output', row_changes={'output_id': None, 'output_label': None,
    'lease_digest': None, 'lease_until': None, 'output_generation': 0})
add('release expired output', 'release_output', row_changes={'lease_until': NOW.timestamp()-1})

for action in ('replace', 'append', 'insert_next'):
    for label, changes in (('normal', {}), ('shuffled', shuffled), ('empty', empty),
                           ('no current', no_current), ('unknown current', unknown_current), ('pending', pending)):
        add(f'{action} {label}', action, row_changes=changes)
    add(f'{action} empty resolution', action, source_ids=[])
    add(f'{action} one added', action, source_ids=[ASSETS[0]])
for start in (0, 1, 2, 3):
    for ready in (None, False, True):
        add(f'replace start {start} ready {ready}', 'replace', {'start_index': start, 'play_when_ready': ready})
for asset in (ASSETS[0], ASSETS[1], ASSETS[2]):
    add(f'replace start asset {asset}', 'replace', {'start_asset_id': asset})
add('replace null optional fields', 'replace', {'start_index': None, 'start_asset_id': None,
    'play_when_ready': None, 'random_start': None})
add('replace shuffled start 2', 'replace', {'start_index': 2}, shuffled)
for ready in (None, False, True):
    add(f'replace random ready {ready}', 'replace', {'random_start': True, 'play_when_ready': ready})
    add(f'replace random unavailable ready {ready}', 'replace', {'random_start': True, 'play_when_ready': ready},
        source_ids=[ASSETS[0], ASSETS[2], ASSETS[1], ASSETS[2]], unavailable=[ASSETS[2]])
add('replace random no playable', 'replace', {'random_start': True}, source_ids=[ASSETS[2]], unavailable=[ASSETS[2]])
add('append queue limit', 'append', row_changes={'queue': [QUEUE[0]]*playback.MAX_QUEUE}, source_ids=[ASSETS[0]])

for action, fields in (('play', {}), ('pause', {}), ('replace', {}), ('shuffle', {'shuffled': True}),
                       ('seek', {'position': 1}), ('clear', {}), ('release_output', {})):
    add(f'{action} stale version', action, {**fields, 'expected_version': 6}, pending)
add('play zero microseconds', 'play', row_changes={'desired_state': 'stopped'}, now=NOW.replace(microsecond=0))

# Only the 20,000-entry boundary row uses a lossless fixture codec. Python ran
# the full array above; Go expands this identical repeated value before calling
# the engine. No command state or error is produced by this codec.
boundary = next(case for case in cases if case['name'] == 'append queue limit')
full_queue = boundary['row']['queue']
assert len(full_queue) == playback.MAX_QUEUE and all(entry == full_queue[0] for entry in full_queue)
boundary['row_queue_repetitions'] = len(full_queue)
boundary['row']['queue'] = [full_queue[0]]

path = Path(__file__).resolve().parents[1] / 'playback_state_fixture.json'
path.write_text(json.dumps(cases, ensure_ascii=True, separators=(',', ':'))+'\n', encoding='utf-8')
print(f'{len(cases)} actual Python playback command cases ({sum(case["valid"] for case in cases)} states)')
