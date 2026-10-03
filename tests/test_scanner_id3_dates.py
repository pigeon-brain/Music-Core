from mutagen.id3 import TDRC
from mutagen.wave import WAVE
from conftest import make_song
from core.scanner import extract

def test_id3_timestamp_preserves_release_year(tmp_path):
    song = tmp_path / 'dated.wav'
    make_song(song)
    audio = WAVE(song)
    audio.tags.add(TDRC(encoding=3, text='1998-07-21'))
    audio.save()
    result = extract(song)
    assert result[0]['year'] == 1998
