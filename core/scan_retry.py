"""Source identity and public metadata for durable manual scan retries."""
import hashlib

from sqlalchemy import select

from .models import Library, RemoteSource, ScanJobRequest
from .scan_failures import ScanFailureCode, ScanHTTPFailure


SOURCE_CHANGED_MESSAGE = "저장소 설정이 변경됐습니다. 새 스캔을 요청해 주세요."
ROOT_VERIFICATION_MESSAGE = "교체 폴더를 다시 확인해 주세요."
RETRY_UNAVAILABLE_MESSAGE = "이 스캔 작업의 원래 범위를 재시도할 수 없습니다. 새 스캔을 요청해 주세요."
ACTIVE_SCAN_MESSAGE = "이 라이브러리에서 다른 스캔 또는 복구 작업이 진행 중입니다."


def source_scope(db, library_id):
    row = db.execute(select(Library.root, Library.root_identity, RemoteSource.kind,
                            RemoteSource.generation, RemoteSource.enabled)
                     .outerjoin(RemoteSource).where(Library.id == library_id)).one_or_none()
    if row is None:
        raise ScanHTTPFailure(ScanFailureCode.SOURCE_CHANGED, 409, SOURCE_CHANGED_MESSAGE)
    root, identity, kind, generation, enabled = row
    fields = ("v1", library_id, root, identity, kind or "",
              "" if generation is None else str(generation),
              "false" if enabled is False else "true")
    digest = hashlib.sha256(("".join(field + "\0" for field in fields)).encode()).hexdigest()
    return digest, kind, enabled


def assert_retry_source(db, library_id, expected):
    fingerprint, _, _ = source_scope(db, library_id)
    if fingerprint != expected:
        raise ScanHTTPFailure(ScanFailureCode.SOURCE_CHANGED, 409, SOURCE_CHANGED_MESSAGE)


def operation_view(operation):
    if operation == {}:
        return {"kind": "full"}
    if operation == {"verify_contents": True}:
        return {"kind": "verify_contents"}
    if operation == {"recovery": "verify"}:
        return {"kind": "root_verify"}
    if isinstance(operation, dict) and operation.get("recovery") == "apply":
        return {"kind": "root_apply"}
    if isinstance(operation, dict) and set(operation) == {"folder_path"} and isinstance(operation["folder_path"], str):
        return {"kind": "folder", "folder_path": operation["folder_path"]}
    return {"kind": "unsupported"}


def retry_metadata(db, job):
    request = db.get(ScanJobRequest, job.id)
    value = {}
    if request is not None:
        operation = operation_view(request.operation)
        if operation["kind"] != "unsupported":
            value["operation"] = operation
        if request.retry_of:
            value["retry_of"] = request.retry_of
    if job.status not in {"failed", "interrupted"}:
        return value
    if request is None:
        reason = "legacy_scope_unknown"
    else:
        child_id = db.scalar(select(ScanJobRequest.job_id).where(ScanJobRequest.retry_of == job.id))
        if child_id:
            value["retry_job_id"] = child_id
            reason = "already_retried"
        elif operation["kind"] == "root_apply":
            reason = "root_verification_required"
        else:
            fingerprint, kind, enabled = source_scope(db, job.library_id)
            if fingerprint != request.source_fingerprint:
                reason = "source_changed"
            elif operation["kind"] != "full" or kind is not None and (kind != "navidrome" or not enabled):
                reason = "operation_unsupported"
            else:
                value["retry"] = {"eligible": True}
                return value
    value["retry"] = {"eligible": False, "reason": reason}
    return value
