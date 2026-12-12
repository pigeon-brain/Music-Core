"""One bounded scanner worker with durable status; no request needs to stay open."""
import queue
import threading
from datetime import datetime, timezone
from functools import partial

from fastapi import HTTPException
from sqlalchemy import select, update

from .album_groups import lock_album_library
from .models import Library, RemoteSource, ScanJob, ScanJobRequest, now
from .scanner import scan
from .scan_failures import ScanFailure, ScanFailureCode, ScanHTTPFailure, scan_failure_code
from .scan_schedule import auto_scan_state
from .scan_retry import (ACTIVE_SCAN_MESSAGE, RETRY_UNAVAILABLE_MESSAGE, ROOT_VERIFICATION_MESSAGE,
                         SOURCE_CHANGED_MESSAGE, assert_retry_source, retry_metadata, source_scope)


SCAN_JOB_FAILURE_KEY = '__musiccore_scan_failure_v1'


def job_data(job, db=None):
    progress = dict(job.progress or {})
    failure = progress.pop(SCAN_JOB_FAILURE_KEY, None)
    progress.pop("__musiccore_go_http_failure", None)
    value = {"id": job.id, "library_id": job.library_id, "status": job.status,
             "created_at": job.created_at, "finished_at": job.finished_at,
             "progress": progress, "error": job.error}
    code = failure.get("code") if isinstance(failure, dict) else None
    if isinstance(code, str) and code in {item.value for item in ScanFailureCode}:
        value["failure"] = {"code": code}
    elif job.status == "interrupted":
        value["failure"] = {"code": ScanFailureCode.INTERRUPTED}
    if db is not None:
        value.update(retry_metadata(db, job))
    return value


class InterruptedScan(Exception):
    pass


def _scheduled_libraries():
    disabled = select(RemoteSource.library_id).where(
        RemoteSource.library_id == Library.id, RemoteSource.enabled.is_(False)
    ).exists()
    return select(Library.id, Library.last_scan).where(~disabled)


class ScanJobs:
    def __init__(self, factory, interval_seconds=0, scan_on_startup=False):
        self.factory = factory
        self.pending = queue.Queue()
        self.stopping = threading.Event()
        self.lock = threading.Lock()
        self.worker = None
        self.scheduler = None
        self.interval_seconds = interval_seconds
        self.scan_on_startup = scan_on_startup
        self.schedule_error = None
        self.scan_library = scan
        self.started_at = datetime.now(timezone.utc)

    def start(self):
        # Deploy runs exactly one Uvicorn worker. Interrupted scans never mark
        # files missing; the scanner commits its catalog changes at completion.
        with self.factory() as db:
            db.execute(update(ScanJob).where(ScanJob.status.in_(["queued", "running"]))
                       .values(status="interrupted", finished_at=now(), error="서버가 다시 시작됐습니다. 스캔을 다시 실행하세요."))
            db.commit()
        self.worker = threading.Thread(target=self._work, name="music-scanner", daemon=True)
        self.worker.start()
        if self.scan_on_startup:
            self._enqueue_automatic(self.started_at, "startup")
        if self.interval_seconds:
            self.scheduler = threading.Thread(target=self._schedule, name="music-scan-scheduler", daemon=True)
            self.scheduler.start()

    def enqueue_due(self, timestamp=None):
        """Use durable attempt times so failures/restarts do not create a retry loop."""
        if not self.interval_seconds or self.stopping.is_set():
            return []
        return self._enqueue_automatic(timestamp or datetime.now(timezone.utc), "scheduled")

    def _enqueue_automatic(self, stamp, initiator):
        with self.factory() as db:
            ids = list(db.scalars(_scheduled_libraries().with_only_columns(Library.id)))
        queued = []
        for library_id in ids:
            if self.stopping.is_set():
                break
            job = self.submit(library_id, initiator=initiator, stamp=stamp)
            if job is not None:
                queued.append(job)
        return queued

    def auto_scan_state(self, db, library_id, stamp=None, initiator=None):
        return auto_scan_state(db, library_id, stamp or datetime.now(timezone.utc), self.interval_seconds,
                               self.scan_on_startup, self.started_at, initiator)

    def _schedule(self):
        # Periodic stat scans also work on SMB mounts where notifications can be absent.
        while not self.stopping.wait(30):
            try:
                self.enqueue_due()
                self.schedule_error = None
            except Exception as error:
                self.schedule_error = f"정기 스캔 예약 실패 ({type(error).__name__})"

    def stop(self):
        self.stopping.set()
        self.pending.put(None)
        if self.scheduler:
            self.scheduler.join(timeout=2)
        if self.worker:
            self.worker.join(timeout=5)

    @staticmethod
    def _active(db, library_id):
        return db.scalar(select(ScanJob).where(ScanJob.library_id == library_id,
            ScanJob.status.in_(["queued", "running"])).order_by(ScanJob.created_at, ScanJob.id).limit(1))

    @staticmethod
    def _new_job(db, library_id, fingerprint, retry_of=None, initiator="manual", status="queued"):
        job = ScanJob(library_id=library_id, status=status)
        db.add(job)
        db.flush()
        db.add(ScanJobRequest(job_id=job.id, operation={}, source_fingerprint=fingerprint, retry_of=retry_of, initiator=initiator))
        return job

    def _queue(self, db, library_id, fingerprint, retry_of=None, initiator="manual"):
        job = self._new_job(db, library_id, fingerprint, retry_of, initiator)
        job_id = job.id
        value = job_data(job, db if retry_of else None)
        db.commit()
        self.pending.put(job_id)
        return value

    def submit(self, library_id, *, initiator="manual", stamp=None):
        with self.lock, self.factory() as db:
            if not lock_album_library(db, library_id):
                raise HTTPException(404, "라이브러리를 찾을 수 없습니다.")
            if initiator != "manual" and self.auto_scan_state(db, library_id, stamp, initiator)["status"] != "ready":
                return None
            current = self._active(db, library_id)
            if current:
                request = db.get(ScanJobRequest, current.id)
                if request is not None and request.operation != {}:
                    raise HTTPException(409, ACTIVE_SCAN_MESSAGE)
                return job_data(current)
            fingerprint, _, _ = source_scope(db, library_id)
            return self._queue(db, library_id, fingerprint, initiator=initiator)

    def retry(self, job_id):
        with self.lock, self.factory() as db:
            library_id = db.scalar(select(ScanJob.library_id).where(ScanJob.id == job_id))
            if library_id is None or not lock_album_library(db, library_id):
                raise HTTPException(404, "스캔 작업을 찾을 수 없습니다.")
            job = db.get(ScanJob, job_id)
            metadata = retry_metadata(db, job)
            if child_id := metadata.get("retry_job_id"):
                return job_data(db.get(ScanJob, child_id), db)
            state = metadata.get("retry", {})
            if not state.get("eligible"):
                reason = state.get("reason")
                message = {"root_verification_required": ROOT_VERIFICATION_MESSAGE,
                           "source_changed": SOURCE_CHANGED_MESSAGE}.get(reason, RETRY_UNAVAILABLE_MESSAGE)
                raise HTTPException(409, message)
            if self._active(db, library_id):
                raise HTTPException(409, ACTIVE_SCAN_MESSAGE)
            request = db.get(ScanJobRequest, job_id)
            return self._queue(db, library_id, request.source_fingerprint, job_id)

    def scan_now(self, library_id):
        """Preserve the synchronous report while recording its manual full attempt."""
        with self.lock, self.factory() as db:
            if not lock_album_library(db, library_id):
                raise HTTPException(404, "라이브러리를 찾을 수 없습니다.")
            if self._active(db, library_id):
                raise HTTPException(409, ACTIVE_SCAN_MESSAGE)
            fingerprint, _, _ = source_scope(db, library_id)
            job = self._new_job(db, library_id, fingerprint, status="running")
            job_id = job.id
            db.commit()
        try:
            report = self.scan_library(self.factory, library_id)
        except Exception as error:
            self._record_error(job_id, error)
            raise
        self._record_report(job_id, report)
        return report

    def _record_report(self, job_id, report):
        status = report["status"]
        code = None
        if status == "unavailable":
            status = "failed"
            report = dict(report)
            failure = report.pop("failure", {})
            code = failure.get("code", ScanFailureCode.STORAGE_UNAVAILABLE)
        self._save(job_id, status=status, progress=report, failure_code=code, running_only=True,
                   finished_at=report.get("finished_at") or now())

    def _record_error(self, job_id, error):
        # Runtime exception text can contain internal connection details.
        kind = 'ValueError' if isinstance(error, ScanFailure) else (
            'HTTPException' if isinstance(error, ScanHTTPFailure) else type(error).__name__)
        self._save(job_id, status="failed", failure_code=scan_failure_code(error), running_only=True,
                   error=f"스캔 실패 ({kind})", finished_at=now())

    def _save(self, job_id, *, failure_code=None, running_only=False, **values):
        with self.factory() as db:
            if failure_code is not None:
                progress = values.get("progress")
                if progress is None:
                    progress = db.scalar(select(ScanJob.progress).where(ScanJob.id == job_id))
                values["progress"] = {**(progress or {}), SCAN_JOB_FAILURE_KEY: {"code": failure_code}}
            target = update(ScanJob).where(ScanJob.id == job_id)
            if running_only:
                target = target.where(ScanJob.status == "running")
            db.execute(target.values(**values))
            db.commit()

    def _work(self):
        while not self.stopping.is_set():
            job_id = self.pending.get()
            if job_id is None or self.stopping.is_set():
                return
            with self.factory() as db:
                job = db.get(ScanJob, job_id)
                if job is None or job.status != "queued":
                    continue
                library_id = job.library_id
                request = db.get(ScanJobRequest, job_id)
                fingerprint = request.source_fingerprint if request and request.retry_of else None
                claimed = db.execute(update(ScanJob).where(ScanJob.id == job_id, ScanJob.status == "queued")
                                     .values(status="running"))
                db.commit()
                if claimed.rowcount != 1:
                    continue
            try:
                def progress(value):
                    if self.stopping.is_set():
                        raise InterruptedScan()
                    self._save(job_id, progress=value, running_only=True)
                options = {"progress": progress}
                if fingerprint is not None:
                    options["retry_fence"] = partial(assert_retry_source, library_id=library_id, expected=fingerprint)
                report = self.scan_library(self.factory, library_id, **options)
                self._record_report(job_id, report)
            except InterruptedScan:
                self._save(job_id, status="interrupted", failure_code=ScanFailureCode.INTERRUPTED, running_only=True,
                           error="서버 종료로 스캔을 중단했습니다. 다시 실행하세요.", finished_at=now())
            except Exception as error:
                self._record_error(job_id, error)
