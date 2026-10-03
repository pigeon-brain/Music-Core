"""Stateless, short-lived authorization for one Core-selected natural transition."""
import base64
import hashlib
import hmac
import json
from uuid import UUID

from fastapi import HTTPException

TTL = 90


def fence(row):
    return {'session': row.id, 'generation': row.output_generation, 'v': row.version,
            't': row.transport_revision, 'from': row.playback_id}


def matches(row, claims, now):
    return bool(row and row.desired_state == 'playing' and row.lease_digest and row.lease_until and
                row.lease_until > now and claims.get('exp', 0) > now and
                all(claims.get(k) == v for k, v in fence(row).items()))


def plan(row, secret):
    """Choose from the authoritative queue, including repeat and a stable shuffle wrap.

    No random state or receipt is written until the output actually crosses the boundary.
    Ranking the entries by keyed hashes gives repeated preparations the same permutation.
    """
    if row.desired_state != 'playing':
        return None
    index = next((i for i, e in enumerate(row.queue) if e['id'] == row.current_entry_id), -1)
    if index < 0:
        return None
    seed = json.dumps(fence(row), sort_keys=True, separators=(',', ':'))
    def digest(label):
        return hmac.new(secret.encode(), f'music-next/v1:{seed}:{label}'.encode(), hashlib.sha256).digest()
    queue = row.queue
    target = index if row.repeat_mode == 'one' else index + 1
    if target >= len(queue):
        if row.repeat_mode != 'all':
            return None
        if row.shuffled and len(queue) > 1:
            queue = sorted(queue, key=lambda e: digest(e['id']))
            if queue[0]['id'] == row.current_entry_id:
                queue[0], queue[1] = queue[1], queue[0]
        target = 0
    return {'entry': queue[target], 'queue': queue,
            'playback': str(UUID(bytes=digest('playback')[:16], version=4)),
            'command': str(UUID(bytes=digest('command')[:16], version=4))}


def issue(secret, claims):
    payload = base64.urlsafe_b64encode(json.dumps(claims, separators=(',', ':')).encode()).decode().rstrip('=')
    signature = hmac.new(secret.encode(), ('music-transition/v1:' + payload).encode(), hashlib.sha256).hexdigest()
    return payload + '.' + signature


def verify(secret, token):
    try:
        payload, signature = token.split('.')
        expected = hmac.new(secret.encode(), ('music-transition/v1:' + payload).encode(), hashlib.sha256).hexdigest()
        if len(token) > 2048 or not hmac.compare_digest(signature, expected):
            raise ValueError()
        result = json.loads(base64.urlsafe_b64decode(payload + '=' * (-len(payload) % 4)))
        if not isinstance(result, dict):
            raise ValueError()
        return result
    except (ValueError, TypeError):
        raise HTTPException(409, '다음 곡 승인이 유효하지 않습니다. 최신 상태를 확인하세요.') from None
