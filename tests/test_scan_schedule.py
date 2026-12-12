from datetime import datetime, timedelta, timezone

import pytest
from sqlalchemy import event, select

from conftest import make_song
from core.jobs import ScanJobs
from core.models import Library, ScanJob
from core.settings import Settings


def test_schedule_uses_finished_attempt_survives_restart_and_deduplicates(environment):
    _, _, library, app = environment
    timestamp = datetime.now(timezone.utc)
    with app.state.factory() as db:
        db.add(ScanJob(library_id=library, status='failed', created_at=(timestamp-timedelta(hours=2)).isoformat(),
                       finished_at=(timestamp-timedelta(minutes=10)).isoformat()))
        db.commit()
    jobs = ScanJobs(app.state.factory, 3600)
    assert jobs.enqueue_due(timestamp) == []
    queued = jobs.enqueue_due(timestamp+timedelta(hours=1))
    assert len(queued) == 1
    restarted = ScanJobs(app.state.factory, 3600)
    assert restarted.enqueue_due(timestamp+timedelta(hours=2)) == []


def test_schedule_new_library_waits_interval_and_stop_prevents_submission(environment):
    _, _, _, app = environment
    jobs = ScanJobs(app.state.factory, 3600)
    assert jobs.enqueue_due(jobs.started_at+timedelta(seconds=3599)) == []
    assert len(jobs.enqueue_due(jobs.started_at+timedelta(seconds=3601))) == 1
    jobs.stop()
    assert jobs.enqueue_due(jobs.started_at+timedelta(days=1)) == []


def test_schedule_respects_manual_scan_time_and_disabled_default(environment):
    _, _, library, app = environment
    timestamp=datetime.now(timezone.utc)
    with app.state.factory() as db:
        db.get(Library,library).last_scan=timestamp.isoformat()
        db.commit()
    assert ScanJobs(app.state.factory).enqueue_due(timestamp+timedelta(days=99)) == []
    jobs=ScanJobs(app.state.factory,3600)
    assert jobs.enqueue_due(timestamp+timedelta(minutes=59)) == []


def test_scan_schedule_status_requires_admin(environment):
    client, _, library, _ = environment
    status=client.get('/api/scan-settings').json()
    assert status.pop('artwork_precache')['enabled'] is False
    assert status == dict(interval_seconds=0,scan_on_startup=False,worker_count=1,schedule_error=None)
    token=client.post('/api/tokens',json={'user_id':'reader','library_ids':[library]}).json()['token']
    assert client.get('/api/scan-settings',headers={'Authorization':'Bearer '+token}).status_code==403


@pytest.mark.parametrize('value', ['-1','1','299','604801','1.5','NaN'])
def test_scan_interval_invalid_values_fail_startup(monkeypatch,value):
    monkeypatch.setenv('MUSIC_CORE_TOKEN','valid-test-token-with-24-characters')
    monkeypatch.setenv('MUSIC_SCAN_INTERVAL_SECONDS',value)
    with pytest.raises(ValueError): Settings.from_env()


def test_scan_startup_boolean_is_not_truthy_string(monkeypatch):
    monkeypatch.setenv('MUSIC_CORE_TOKEN','valid-test-token-with-24-characters')
    monkeypatch.setenv('MUSIC_SCAN_INTERVAL_SECONDS','3600')
    monkeypatch.setenv('MUSIC_SCAN_ON_STARTUP','false')
    assert Settings.from_env().scan_on_startup is False
    monkeypatch.setenv('MUSIC_SCAN_ON_STARTUP','tru')
    with pytest.raises(ValueError): Settings.from_env()


def test_unchanged_scan_never_loads_tag_payloads_or_audio(environment,monkeypatch):
    import core.scanner as scanner
    client, root, library, app=environment
    make_song(root/'one.wav')
    assert client.post(f'/api/libraries/{library}/scan').json()['added']==1
    def forbidden(*args): raise AssertionError('unchanged audio was read')
    monkeypatch.setattr(scanner,'extract',forbidden)
    monkeypatch.setattr(scanner,'hash_file',forbidden)
    statements=[]
    def capture(conn,cursor,statement,parameters,context,executemany):
        if statement.lstrip().upper().startswith('SELECT') and 'file_assets' in statement: statements.append(statement)
    event.listen(app.state.engine,'before_cursor_execute',capture)
    try:
        report=client.post(f'/api/libraries/{library}/scan').json()
    finally: event.remove(app.state.engine,'before_cursor_execute',capture)
    assert report['unchanged']==1 and report['errors']==[]
    assert statements and all('file_assets.tags' not in sql and 'file_assets.raw_tags' not in sql and 'file_assets.search_text' not in sql for sql in statements)


def test_automatic_budget_holds_across_restart_and_manual_full_resets(environment):
    from core.models import ScanJobRequest

    client, root, library, app = environment
    make_song(root / 'recovery.wav')
    base = datetime.now(timezone.utc) - timedelta(days=1)
    jobs = ScanJobs(app.state.factory, 300, scan_on_startup=True)
    with app.state.factory() as db:
        db.get(Library, library).last_scan = (base - timedelta(hours=1)).isoformat()
        db.commit()

    def state():
        with app.state.factory() as db:
            return jobs.auto_scan_state(db, library, base + timedelta(days=2))

    def fail(job, stamp, code):
        with app.state.factory() as db:
            current = db.get(ScanJob, job['id'])
            current.status = 'failed'
            current.finished_at = stamp.isoformat()
            current.progress = {'__musiccore_scan_failure_v1': {'code': code}}
            db.commit()

    for attempt in range(3):
        stamp = base + timedelta(minutes=5*attempt)
        due = jobs.enqueue_due(stamp)
        assert len(due) == 1
        fail(due[0], stamp, 'timeout')
        assert jobs._enqueue_automatic(stamp + timedelta(seconds=1), 'startup') == []
        assert jobs.enqueue_due(stamp + timedelta(minutes=4)) == []
    assert state() == {'status': 'paused', 'reason': 'failure_limit', 'consecutive_failures': 3, 'failure_limit': 3}

    jobs = ScanJobs(app.state.factory, 300, scan_on_startup=True)
    assert jobs.enqueue_due(base + timedelta(days=1)) == []
    assert jobs._enqueue_automatic(base + timedelta(days=1), 'startup') == []
    with app.state.factory() as db:
        latest = db.scalar(select(ScanJobRequest).where(ScanJobRequest.initiator == 'scheduled').limit(1))
        scoped = ScanJob(library_id=library, status='failed', finished_at=(base + timedelta(hours=1)).isoformat())
        db.add(scoped)
        db.flush()
        db.add(ScanJobRequest(job_id=scoped.id, operation={'folder_path': 'Target'},
                              source_fingerprint=latest.source_fingerprint, initiator='manual'))
        db.commit()
    assert state()['consecutive_failures'] == 3

    # The existing synchronous endpoint remains available while auto scan is paused.
    success = client.post(f'/api/libraries/{library}/scan')
    assert success.status_code == 200 and success.json()['status'] == 'complete'
    assert state() == {'status': 'ready', 'consecutive_failures': 0, 'failure_limit': 3}

    job = jobs.enqueue_due(base + timedelta(days=1, hours=1))[0]
    fail(job, base + timedelta(days=1, hours=1), 'permission')
    assert state()['reason'] == 'permission' and state()['consecutive_failures'] == 1
    assert jobs.enqueue_due(base + timedelta(days=2)) == []
    assert jobs.submit(library)['status'] == 'queued'


def test_startup_only_cooldown_and_admin_library_metadata(environment):
    client, _, library, app = environment
    jobs = app.state.scans
    jobs.scan_on_startup = True
    stamp = datetime.now(timezone.utc)
    failed = ScanJobs(app.state.factory).submit(library)
    with app.state.factory() as db:
        job = db.get(ScanJob, failed['id'])
        job.status, job.finished_at = 'interrupted', stamp.isoformat()
        db.commit()
    expected = client.get('/api/libraries').json()[0]['auto_scan']
    assert expected['status'] == 'waiting'
    assert expected['reason'] == 'startup_cooldown'
    assert datetime.fromisoformat(expected['next_at']) == stamp + timedelta(minutes=5)
    reader = client.post('/api/tokens', json={'user_id':'reader', 'library_ids':[library]}).json()['token']
    assert 'auto_scan' not in client.get('/api/libraries', headers={'Authorization':'Bearer '+reader}).json()[0]
    separate = ScanJobs(app.state.factory, scan_on_startup=True)
    assert separate._enqueue_automatic(stamp + timedelta(seconds=299), 'startup') == []
    assert len(separate._enqueue_automatic(stamp + timedelta(seconds=300), 'startup')) == 1
