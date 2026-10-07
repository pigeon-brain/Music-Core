#!/bin/sh
set -eu
package_dir=$(CDPATH= cd -- "$(dirname -- "$0")" && pwd)
: "${MUSIC_DATABASE_URL:?Set MUSIC_DATABASE_URL to the selected PostgreSQL database}"
# Credentials are supplied by the caller. Never source a file from the package.
: "${MUSIC_STATE_DIR:?Set MUSIC_STATE_DIR to an absolute writable state directory}"
case "$MUSIC_STATE_DIR" in /*) ;; *) printf '%s\n' 'MUSIC_STATE_DIR must be absolute' >&2; exit 2 ;; esac
umask 077
mkdir -p "$MUSIC_STATE_DIR"
export MUSIC_CONTROLLER_DIR="${MUSIC_CONTROLLER_DIR:-$package_dir/controller}"
export MUSIC_TRANSCODE_CACHE_DIR="${MUSIC_TRANSCODE_CACHE_DIR:-$MUSIC_STATE_DIR/transcodes}"
export MUSIC_ARTWORK_CACHE_DIR="${MUSIC_ARTWORK_CACHE_DIR:-$MUSIC_STATE_DIR/artwork}"
cd -- "$MUSIC_STATE_DIR"
exec "$package_dir/bin/music-core-go" -standalone "$@"
