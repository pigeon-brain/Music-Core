"""Read-only comparison of every imported source ID, path and user-state value."""
import json
import unicodedata
from pathlib import Path, PurePosixPath

from sqlalchemy import select

from core.models import FileAsset, ProviderMapping, ProviderUserState, database
from core.providers import NavidromeAdapter
from core.settings import Settings
from core.sync import INSTANCE


def main():
    settings = Settings.from_env()
    source = NavidromeAdapter(settings.navidrome_url, settings.navidrome_user, settings.navidrome_password)
    songs = list(source.songs())
    engine, factory = database(settings.database_url)
    with factory() as db:
        links = {row.external_id: row.asset_id for row in db.scalars(select(ProviderMapping).where(ProviderMapping.instance == INSTANCE))}
        assets = {row.id: row for row in db.scalars(select(FileAsset))}
        states = {row.asset_id: row.values for row in db.scalars(select(ProviderUserState).where(
            ProviderUserState.instance == INSTANCE, ProviderUserState.user_id == 'owner'))}
    for song in songs:
        assert song['id'] in links, 'A source ID is not connected'
        asset = assets[links[song['id']]]
        relative = PurePosixPath(song['path']).relative_to(settings.navidrome_music_root).as_posix()
        assert unicodedata.normalize('NFC', relative) == unicodedata.normalize('NFC', asset.relative_path)
        state = states[asset.id]
        assert state['favorite'] == bool(song.get('starred'))
        assert state['rating'] == song.get('userRating')
        assert state['navidrome_play_count'] == song.get('playCount', 0)
        assert state['navidrome_last_played'] == song.get('played')
    engine.dispose()
    report = {'source_songs': len(songs), 'all_paths_match': True, 'all_user_states_match': True,
              'favorite_songs': sum(bool(song.get('starred')) for song in songs),
              'rated_songs': sum(bool(song.get('userRating')) for song in songs),
              'source_play_count_sum': sum(song.get('playCount', 0) for song in songs), 'source_writes': 0}
    Path('/var/lib/music-core/verification/provider-state.json').write_text(json.dumps(report, indent=2) + '\n')
    print(json.dumps(report))


if __name__ == '__main__':
    main()
