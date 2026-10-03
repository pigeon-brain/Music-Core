"""One bounded scanner worker with durable status; no request needs to stay open."""
import queue
import threading
from datetime import datetime, timezone

from sqlalchemy import func, select, update

from .models import Library, ScanJob, now
from .scanner import scan


def job_data(job):
    return {"id": job.id, "library_id": job.library_id, "status": job.status,
            "created_at": job.created_at, "finished_at": job.finished_at,
            "progress": job.progress, "error": job.error}


class InterruptedScan(Exception):
    pass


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
            with self.factory() as db:
                for library_id in db.scalars(select(Library.id)):
                    self.submit(library_id)
        if self.interval_seconds:
            self.scheduler = threading.Thread(target=self._schedule, name="music-scan-scheduler", daemon=True)
            self.scheduler.start()

    def enqueue_due(self, timestamp=None):
        """Use durable attempt times so failures/restarts do not create a retry loop."""
        if not self.interval_seconds or self.stopping.is_set():
            return []
        timestamp = timestamp or datetime.now(timezone.utc)
        with self.factory() as db:
            latest = dict(db.execute(select(ScanJob.library_id, func.max(func.coalesce(ScanJob.finished_at, ScanJob.created_at)))
                                     .group_by(ScanJob.library_id)).all())
            active = set(db.scalars(select(ScanJob.library_id).where(ScanJob.status.in_(["queued", "running"]))))
            due = []
            for library_id, last_scan in db.execute(select(Library.id, Library.last_scan)):
                previous = max([datetime.fromisoformat(t) for t in (latest.get(library_id), last_scan) if t]
                               or [self.started_at])
                if library_id not in active and (timestamp - previous).total_seconds() >= self.interval_seconds:
                    due.append(library_id)
        return [self.submit(library_id) for library_id in due if not self.stopping.is_set()]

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

    def submit(self, library_id):
        with self.lock, self.factory() as db:
            current = db.scalar(select(ScanJob).where(ScanJob.library_id == library_id,
                ScanJob.status.in_(["queued", "running"])))
            if current:
                return job_data(current)
            job = ScanJob(library_id=library_id)
            db.add(job)
            db.commit()
            value = job_data(job)
            self.pending.put(job.id)
            return value

    def _save(self, job_id, **values):
        with self.factory() as db:
            db.execute(update(ScanJob).where(ScanJob.id == job_id).values(**values))
            db.commit()

    def _work(self):
        while not self.stopping.is_set():
            job_id = self.pending.get()
            if job_id is None or self.stopping.is_set():
                return
            with self.factory() as db:
                job = db.get(ScanJob, job_id)
                library_id = job.library_id
            self._save(job_id, status="running")
            try:
                def progress(value):
                    if self.stopping.is_set():
                        raise InterruptedScan()
                    self._save(job_id, progress=value)
                report = self.scan_library(self.factory, library_id, progress=progress)
                status = "failed" if report["status"] == "unavailable" else report["status"]
                self._save(job_id, status=status, progress=report, finished_at=now())
            except InterruptedScan:
                self._save(job_id, status="interrupted", error="서버 종료로 스캔을 중단했습니다. 다시 실행하세요.", finished_at=now())
            except Exception as error:
                # Runtime exception text can contain internal connection details.
                self._save(job_id, status="failed", error=f"스캔 실패 ({type(error).__name__})", finished_at=now())
