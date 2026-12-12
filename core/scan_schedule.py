"""Bounded automatic full-scan policy derived from durable scan history."""
from datetime import datetime, timedelta, timezone

from sqlalchemy import DateTime, cast, func, or_, select

from .models import Library, ScanJob, ScanJobRequest
from .scan_retry import source_scope


FAILURE_LIMIT = 3
STARTUP_COOLDOWN = 300
STORAGE_RETRY_DELAYS = (60, 300, 900)
DETERMINISTIC = {"authentication", "permission", "invalid_format"}
FAILURE_KEY = "__musiccore_scan_failure_v1"


def auto_scan_state(db, library_id, stamp, interval, startup, started, initiator=None):
    state = {"status": "disabled", "consecutive_failures": 0, "failure_limit": FAILURE_LIMIT}
    if not interval and not startup:
        return state

    fingerprint, kind, enabled = source_scope(db, library_id)
    if kind is not None and (kind != "navidrome" or not enabled):
        return state

    latest = func.coalesce(ScanJob.finished_at, ScanJob.created_at)
    postgres = db.bind.dialect.name == "postgresql"
    chronological = cast(latest, DateTime(timezone=True)) if postgres else func.julianday(latest)
    if postgres:
        from sqlalchemy.dialects.postgresql import JSONB
        full = cast(ScanJobRequest.operation, JSONB) == {}
    else:
        full = func.json(ScanJobRequest.operation) == "{}"
    active = db.scalar(select(ScanJob.id).where(ScanJob.library_id == library_id,
                     ScanJob.status.in_(("queued", "running"))).limit(1))
    history = (select(ScanJob.status, latest, ScanJob.progress, ScanJobRequest.initiator, ScanJobRequest.source_fingerprint)
               .join(ScanJobRequest, ScanJobRequest.job_id == ScanJob.id)
               .where(ScanJob.library_id == library_id, full)
               .order_by(chronological.desc().nulls_last(), ScanJob.id.desc()).limit(FAILURE_LIMIT + 1))

    reason = None
    failed_at = None
    waiting_for_storage = False
    for status, instant, progress, origin, saved_fingerprint in db.execute(history):
        if saved_fingerprint != fingerprint:
            break
        if status in {"queued", "running"} and origin != "manual":
            continue
        if status not in {"failed", "interrupted"}:
            break
        count = state["consecutive_failures"]
        failure = (progress or {}).get(FAILURE_KEY)
        code = failure.get("code") if isinstance(failure, dict) else None
        storage_failure = kind is None and bool(interval) and code in ("storage_unavailable", "timeout")
        if not count:
            waiting_for_storage = storage_failure
            failed_at = datetime.fromisoformat(instant)
            if isinstance(code, str) and code in DETERMINISTIC:
                reason = code
        elif waiting_for_storage != storage_failure:
            break
        state["consecutive_failures"] = count + 1
        if origin == "manual" or state["consecutive_failures"] == FAILURE_LIMIT:
            break
    if active is not None:
        return {**state, "status": "active"}
    if waiting_for_storage:
        next_at = failed_at + timedelta(seconds=STORAGE_RETRY_DELAYS[state["consecutive_failures"] - 1])
        if stamp < next_at:
            return {**state, "status": "waiting", "reason": "storage_recovery",
                    "next_at": next_at.astimezone(timezone.utc).isoformat()}
        return {**state, "status": "ready"}
    if reason or state["consecutive_failures"] == FAILURE_LIMIT:
        return {**state, "status": "paused", "reason": reason or "failure_limit"}

    state["status"] = "ready"
    if initiator == "startup" or not interval:
        if failed_at:
            next_at = failed_at + timedelta(seconds=interval or STARTUP_COOLDOWN)
            if stamp < next_at:
                state.update(status="waiting", reason="startup_cooldown", next_at=next_at.isoformat())
        return state

    legacy_full = (ScanJobRequest.job_id.is_(None)
                   & (func.coalesce(ScanJob.progress["folder_path"].as_string(), "") == "")
                   & (func.coalesce(ScanJob.progress["recovery"].as_string(), "") == "")
                   & ~func.coalesce(ScanJob.progress["verify_contents"].as_boolean(), False))
    attempt = db.scalar(select(latest).outerjoin(ScanJobRequest, ScanJobRequest.job_id == ScanJob.id)
                        .where(ScanJob.library_id == library_id, or_(full, legacy_full))
                        .order_by(chronological.desc().nulls_last(), ScanJob.id.desc()).limit(1))
    last = db.scalar(select(Library.last_scan).where(Library.id == library_id))
    previous = max((datetime.fromisoformat(t) for t in (last, attempt) if t), default=started)
    next_at = previous + timedelta(seconds=interval)
    if stamp < next_at:
        state.update(status="waiting", next_at=next_at.astimezone(timezone.utc).isoformat())
    return state
