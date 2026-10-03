"""Read-only inventory for diagnosing source mapping; no credentials in output."""
import json
from collections import Counter

from core.providers import NavidromeAdapter
from core.settings import Settings
from core.sync import source_path_key

settings = Settings.from_env()
source = NavidromeAdapter(settings.navidrome_url, settings.navidrome_user, settings.navidrome_password)
songs = list(source.songs())
def mapped_path(song):
    return source_path_key(song.get('path', ''), settings.navidrome_music_root)


paths = Counter(mapped_path(song) for song in songs)
raw_paths = Counter(song.get('path') for song in songs)
report = {
    'songs': len(songs), 'total_size_gib': round(sum(song.get('size', 0) for song in songs) / 1024**3, 2),
    'missing_paths': sum(not song.get('path') for song in songs),
    'invalid_paths': paths.get(None, 0),
    'duplicate_paths': sum(count > 1 for path, count in paths.items() if path not in (None, '.')),
    'duplicate_exact_paths': sum(count > 1 for count in raw_paths.values()),
    'unicode_normalization_collisions': sum(count > 1 and len({song['path'] for song in songs if mapped_path(song) == path}) > 1
        for path, count in paths.items() if path not in (None, '.')),
    'duplicate_path_songs': sum(count for path, count in paths.items() if path not in (None, '.') and count > 1),
    'music_folders': dict(Counter(str(song.get('musicFolderId', 'unspecified')) for song in songs)),
    'duplicate_path_examples': [path for path, count in paths.items() if path not in (None, '.') and count > 1][:3],
    'library_folders': source.call('getMusicFolders').get('musicFolders'),
    'duplicate_example_metadata': [{key: song.get(key) for key in
        ('id', 'parent', 'path', 'size', 'duration', 'suffix', 'contentType', 'created', 'playCount', 'starred', 'userRating')}
        for song in songs if song.get('path') == next((path for path, count in raw_paths.items() if count > 1), None)],
}
print(json.dumps(report, ensure_ascii=False))
