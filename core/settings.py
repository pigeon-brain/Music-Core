import json
import os
from dataclasses import dataclass, field
from pathlib import Path


@dataclass
class Settings:
    database_url: str
    admin_token: str
    allowed_roots: list[Path] = field(default_factory=list)
    navidrome_url: str = ""
    navidrome_user: str = ""
    navidrome_password: str = ""
    navidrome_music_root: str = ""
    local_origins: list[str] = field(default_factory=list)
    tailscale_origins: list[str] = field(default_factory=list)
    tailscale_user_ids: list[str] = field(default_factory=list)
    tailscale_node_ids: list[str] = field(default_factory=list)
    tailscale_cli: str = "tailscale"
    scan_interval_seconds: int = 0
    scan_on_startup: bool = False
    ffmpeg: str = 'ffmpeg'
    transcode_cache_dir: str = '.local/transcodes'
    transcode_cache_bytes: int = 512 * 1024 * 1024
    transcode_max_jobs: int = 2
    remote_offline_cache_bytes: int = 512 * 1024 * 1024
    source_playlist_sync_interval_seconds: int = 3600
    artwork_cache_dir: str = '.local/artwork'
    artwork_cache_bytes: int = 256 * 1024 * 1024
    artwork_max_jobs: int = 4
    artwork_precache: bool = True

    def __post_init__(self):
        if type(self.scan_interval_seconds) is not int or (self.scan_interval_seconds != 0 and not 300 <= self.scan_interval_seconds <= 604800):
            raise ValueError("MUSIC_SCAN_INTERVAL_SECONDS must be 0 or 300..604800")
        if type(self.scan_on_startup) is not bool:
            raise ValueError("MUSIC_SCAN_ON_STARTUP must be a boolean")
        if not 16 * 1024 * 1024 <= self.transcode_cache_bytes <= 64 * 1024**3 or not 1 <= self.transcode_max_jobs <= 8:
            raise ValueError('Invalid transcode cache size or concurrency')
        if type(self.remote_offline_cache_bytes) is not int or not 64 * 1024 * 1024 <= self.remote_offline_cache_bytes <= 64 * 1024**3:
            raise ValueError('Invalid remote offline cache size')
        if type(self.source_playlist_sync_interval_seconds) is not int or not 300 <= self.source_playlist_sync_interval_seconds <= 86400:
            raise ValueError('MUSIC_SOURCE_PLAYLIST_SYNC_INTERVAL_SECONDS must be 300..86400')
        if not 16 * 1024 * 1024 <= self.artwork_cache_bytes <= 64 * 1024**3 or not 1 <= self.artwork_max_jobs <= 8:
            raise ValueError('Invalid artwork cache size or concurrency')
        if type(self.artwork_precache) is not bool:
            raise ValueError('MUSIC_ARTWORK_PRECACHE must be a boolean')

    def load_trusted_access(self, path: Path):
        data = json.loads(path.read_text(encoding="utf-8-sig"))
        for key in ("local_origins", "tailscale_origins", "tailscale_user_ids", "tailscale_node_ids"):
            value = data.get(key, [])
            if not isinstance(value, list) or not all(isinstance(item, str) and item for item in value):
                raise ValueError(f"Invalid trusted access configuration: {key}")
            setattr(self, key, value)
        self.tailscale_cli = data.get("tailscale_cli", "tailscale")
        if not isinstance(self.tailscale_cli, str) or not self.tailscale_cli:
            raise ValueError("Invalid tailscale_cli")
        return self

    @classmethod
    def from_env(cls):
        token = os.environ.get("MUSIC_CORE_TOKEN", "")
        if len(token) < 24:
            raise RuntimeError("MUSIC_CORE_TOKEN must contain at least 24 characters; use scripts/dev.py locally")
        startup = os.environ.get("MUSIC_SCAN_ON_STARTUP", "false").lower()
        if startup not in {"true", "false", "1", "0"}:
            raise ValueError("MUSIC_SCAN_ON_STARTUP must be true/false or 1/0")
        precache = os.environ.get('MUSIC_ARTWORK_PRECACHE', 'true').lower()
        if precache not in {'true', 'false', '1', '0'}:
            raise ValueError('MUSIC_ARTWORK_PRECACHE must be true/false or 1/0')
        settings = cls(
            database_url=os.environ.get("MUSIC_DATABASE_URL", "sqlite:///.local/core.db"),
            admin_token=token,
            allowed_roots=[Path(p).resolve() for p in json.loads(os.environ.get("MUSIC_ALLOWED_ROOTS", "[]"))],
            navidrome_url=os.environ.get("NAVIDROME_URL", ""),
            navidrome_user=os.environ.get("NAVIDROME_USER", ""),
            navidrome_password=os.environ.get("NAVIDROME_PASSWORD", ""),
            navidrome_music_root=os.environ.get("NAVIDROME_MUSIC_ROOT", ""),
            scan_interval_seconds=int(os.environ.get("MUSIC_SCAN_INTERVAL_SECONDS", "0")),
            scan_on_startup=startup in {"true", "1"},
            ffmpeg=os.environ.get('MUSIC_FFMPEG', 'ffmpeg'),
            transcode_cache_dir=os.environ.get('MUSIC_TRANSCODE_CACHE_DIR', '.local/transcodes'),
            transcode_cache_bytes=int(os.environ.get('MUSIC_TRANSCODE_CACHE_BYTES', str(512 * 1024 * 1024))),
            transcode_max_jobs=int(os.environ.get('MUSIC_TRANSCODE_MAX_JOBS', '2')),
            remote_offline_cache_bytes=int(os.environ.get('MUSIC_REMOTE_OFFLINE_CACHE_BYTES', str(512 * 1024 * 1024))),
            source_playlist_sync_interval_seconds=int(os.environ.get('MUSIC_SOURCE_PLAYLIST_SYNC_INTERVAL_SECONDS', '3600')),
            artwork_cache_dir=os.environ.get('MUSIC_ARTWORK_CACHE_DIR', '.local/artwork'),
            artwork_cache_bytes=int(os.environ.get('MUSIC_ARTWORK_CACHE_BYTES', str(256 * 1024 * 1024))),
            artwork_max_jobs=int(os.environ.get('MUSIC_ARTWORK_MAX_JOBS', '4')),
            artwork_precache=precache in {'true', '1'},
        )
        if config := os.environ.get("MUSIC_TRUSTED_ACCESS_FILE"):
            settings.load_trusted_access(Path(config))
        return settings
