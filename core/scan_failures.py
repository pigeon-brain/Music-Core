"""Safe failure codes shared by the provider boundary and scan job ledger."""
from enum import StrEnum

from fastapi import HTTPException


class ScanFailureCode(StrEnum):
    AUTHENTICATION = 'authentication'
    PERMISSION = 'permission'
    TIMEOUT = 'timeout'
    CONNECTION = 'connection'
    INVALID_FORMAT = 'invalid_format'
    STORAGE_UNAVAILABLE = 'storage_unavailable'
    SOURCE_CHANGED = 'source_changed'
    INTERRUPTED = 'interrupted'
    INTERNAL = 'internal'


class ScanFailure(ValueError):
    def __init__(self, code, message):
        super().__init__(message)
        self.code = code


class ScanHTTPFailure(HTTPException):
    def __init__(self, code, status, message):
        super().__init__(status, message)
        self.code = code


def scan_failure_code(error):
    if isinstance(error, (ScanFailure, ScanHTTPFailure)):
        return error.code
    if isinstance(error, PermissionError):
        return ScanFailureCode.PERMISSION
    if isinstance(error, TimeoutError):
        return ScanFailureCode.TIMEOUT
    if isinstance(error, ConnectionError):
        return ScanFailureCode.CONNECTION
    return ScanFailureCode.INTERNAL


def remote_http_failure_code(status):
    return {
        401: ScanFailureCode.AUTHENTICATION,
        403: ScanFailureCode.PERMISSION,
        408: ScanFailureCode.TIMEOUT,
        504: ScanFailureCode.TIMEOUT,
        502: ScanFailureCode.CONNECTION,
        503: ScanFailureCode.CONNECTION,
    }.get(status, ScanFailureCode.INTERNAL)


def remote_api_failure_code(code):
    if code in (40, 41):
        return ScanFailureCode.AUTHENTICATION
    if code == 50:
        return ScanFailureCode.PERMISSION
    if code in (None, 10, 20, 30):
        return ScanFailureCode.INVALID_FORMAT
    return ScanFailureCode.INTERNAL
