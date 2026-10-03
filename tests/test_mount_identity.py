from pathlib import Path
from core.scanner import root_identity,parsed_mounts


def test_fresh_mount_snapshot_detects_disconnect_and_ignores_reboot_device_numbers(tmp_path,monkeypatch):
    folder=tmp_path/'music';folder.mkdir()
    content=['25 1 0:34 / '+folder.as_posix()+' rw - cifs //nas/music rw']
    original_exists=Path.exists;original_read=Path.read_text
    monkeypatch.setattr(Path,'exists',lambda p:True if p==Path('/proc/self/mountinfo') else original_exists(p))
    monkeypatch.setattr(Path,'read_text',lambda p,*a,**k:content[0] if p==Path('/proc/self/mountinfo') else original_read(p,*a,**k))
    first=root_identity(folder);assert root_identity(folder)==first
    content[0]=content[0].replace('0:34','0:99');assert root_identity(folder)==first
    content[0]='1 0 8:1 / / rw - ext4 /dev/root rw';assert root_identity(folder)!=first
    content[0]='26 1 0:100 / '+folder.as_posix()+' rw - cifs //nas/other rw';assert root_identity(folder)!=first
    assert parsed_mounts.cache_info().currsize<=2


def test_resolve_asset_rejects_parent_escape_and_links_inside_library(tmp_path):
    from types import SimpleNamespace
    from fastapi import HTTPException
    import pytest
    from core.media import resolve_asset
    root=tmp_path/'music';root.mkdir();(root/'album').mkdir();(root/'album'/'track.wav').write_bytes(b'audio')
    library=SimpleNamespace(root=str(root),root_identity=root_identity(root),status='complete')
    db=SimpleNamespace(get=lambda *args:library)
    asset=SimpleNamespace(library_id='library',status='available',relative_path='album/track.wav')
    assert resolve_asset(asset,db)==root/'album'/'track.wav'
    for value in ['../private.wav',str(tmp_path/'private.wav'),'album']:
        asset.relative_path=value
        with pytest.raises(HTTPException):resolve_asset(asset,db)
    try:(root/'link').symlink_to(root/'album',target_is_directory=True)
    except OSError:pytest.skip('Symlinks require developer mode on this Windows host')
    asset.relative_path='link/track.wav'
    with pytest.raises(HTTPException):resolve_asset(asset,db)
