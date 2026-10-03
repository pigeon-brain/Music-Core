"""Imported snapshots are separate from Core edits and individual listen events."""
from collections import defaultdict
from datetime import datetime, timezone


def timestamp(value):
    if not value:
        return None
    try:
        date = value if isinstance(value, datetime) else datetime.fromisoformat(str(value).replace('Z', '+00:00'))
        if date.tzinfo is None:
            date = date.replace(tzinfo=timezone.utc)
        return date.astimezone(timezone.utc).isoformat()
    except (TypeError, ValueError, OverflowError):
        return None


def merge_states(rows):
    """Sum independent services; repeated snapshots/aliases of one service overlap."""
    result = defaultdict(dict)
    for asset_id, instance, values in rows:
        merged = result[asset_id]
        source = 'musicbee' if instance.startswith('musicbee:') else 'navidrome'
        if 'favorite' in values:
            merged['favorite'] = merged.get('favorite', False) or bool(values['favorite'])
        if values.get('rating') is not None:
            merged['rating'] = max(merged.get('rating', 0), values['rating'])
        count = max(0, int(values.get('imported_play_count', values.get('navidrome_play_count', 0)) or 0))
        last = timestamp(values.get('imported_last_played', values.get('navidrome_last_played')))
        merged[source + '_play_count'] = max(merged.get(source + '_play_count', 0), count)
        merged[source + '_last_played'] = max(filter(None, [merged.get(source + '_last_played'), last]), default=None)
        merged['imported_last_played'] = max(filter(None, [merged.get('imported_last_played'), last]), default=None)
    for merged in result.values():
        merged['imported_play_count'] = merged.get('musicbee_play_count', 0) + merged.get('navidrome_play_count', 0)
    return dict(result)
