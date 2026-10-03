#!/bin/bash
# Run on a new Debian VM after mounting /srv/music read-only and unpacking here.
set -euo pipefail
test "$(id -u)" = 0
cd /opt/music-core
mountpoint -q /srv/music
findmnt -no OPTIONS --target /srv/music | tr ',' '\n' | grep -qx ro
id musiccore >/dev/null 2>&1 || useradd --system --home /var/lib/music-core --create-home --shell /usr/sbin/nologin musiccore
install -d -m 0750 -o musiccore -g musiccore /var/lib/music-core /var/lib/music-core/backups
install -d -m 0750 -o root -g musiccore /etc/music-core
if ! runuser -u postgres -- psql -tAc "SELECT 1 FROM pg_roles WHERE rolname='musiccore'" | grep -q 1; then
    runuser -u postgres -- createuser musiccore
fi
if ! runuser -u postgres -- psql -tAc "SELECT 1 FROM pg_database WHERE datname='musiccore'" | grep -q 1; then
    runuser -u postgres -- createdb --owner=musiccore musiccore
fi
python3 -m venv .venv
.venv/bin/pip install --disable-pip-version-check -r requirements.lock
if ! test -e /etc/music-core/core.env; then
    .venv/bin/python - <<'PY'
import secrets
from pathlib import Path
Path('/etc/music-core/core.env').write_text(
    'MUSIC_CORE_TOKEN=' + secrets.token_urlsafe(48) + '\n'
    'MUSIC_DATABASE_URL="postgresql+psycopg:///musiccore?host=/var/run/postgresql"\n'
    'MUSIC_ALLOWED_ROOTS=\'["/srv/music"]\'\n')
PY
fi
chown root:musiccore /etc/music-core/core.env
chmod 640 /etc/music-core/core.env
runuser -u musiccore -- env MUSIC_DATABASE_URL='postgresql+psycopg:///musiccore?host=/var/run/postgresql' .venv/bin/alembic upgrade head
chmod 755 deploy/backup.sh
install -m 0644 deploy/music-core.service deploy/music-core-backup.service deploy/music-core-backup.timer /etc/systemd/system/
systemctl daemon-reload
systemctl enable --now music-core music-core-backup.timer
systemctl start music-core-backup.service
systemctl is-active music-core
curl --retry 5 --retry-connrefused --retry-delay 2 --fail --silent http://127.0.0.1:8780/health
