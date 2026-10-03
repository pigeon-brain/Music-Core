import threading
import time

from conftest import make_song
from core.jobs import ScanJobs
from core.models import ScanJob


def test_scan_runs_without_holding_request_and_reuses_pending_job(environment, monkeypatch):
    import core.scanner as scanner
    client, root, library, _ = environment
    make_song(root / 'one.wav')
    entered, release = threading.Event(), threading.Event()
    original = scanner.hash_file
    def delayed(path):
        entered.set()
        assert release.wait(3)
        return original(path)
    monkeypatch.setattr(scanner, 'hash_file', delayed)
    response = client.post(f'/api/libraries/{library}/scans')
    assert response.status_code == 202
    job_id = response.json()['id']
    try:
        assert entered.wait(3)
        assert client.get('/health').status_code == 200
        assert client.post(f'/api/libraries/{library}/scans').json()['id'] == job_id
        progress = client.get(f'/api/scans/{job_id}').json()
        assert progress['status'] == 'running'
        assert progress['progress']['stage'] == 'reading'
        scoped = client.post('/api/tokens', json={'user_id': 'reader', 'library_ids': [library]}).json()
        headers = {'Authorization': f"Bearer {scoped['token']}"}
        assert client.get('/api/scans', headers=headers).status_code == 403
        assert client.post(f'/api/libraries/{library}/scans', headers=headers).status_code == 403
    finally:
        release.set()
    deadline = time.monotonic() + 3
    while time.monotonic() < deadline:
        job = client.get(f'/api/scans/{job_id}').json()
        if job['status'] not in {'queued', 'running'}:
            break
        time.sleep(.01)
    assert job['status'] == 'complete', job
    assert job['progress']['added'] == 1
    assert client.post('/api/catalog/query', json={}).json()['total'] == 1


def test_startup_marks_unfinished_jobs_interrupted(environment):
    _, _, library, app = environment
    with app.state.factory() as db:
        job = ScanJob(library_id=library, status='running', progress={'files_read': 120})
        db.add(job)
        db.commit()
        job_id = job.id
    recovered = ScanJobs(app.state.factory)
    recovered.start()
    try:
        with app.state.factory() as db:
            job = db.get(ScanJob, job_id)
            assert job.status == 'interrupted'
            assert job.progress['files_read'] == 120
            assert job.finished_at
    finally:
        recovered.stop()
