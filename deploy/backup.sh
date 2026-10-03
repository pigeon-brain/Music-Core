#!/bin/sh
set -eu
umask 077
directory=/var/lib/music-core/backups
mkdir -p "$directory"
stamp=$(date -u +%Y%m%dT%H%M%SZ)
pg_dump --format=custom --file="$directory/$stamp.dump.partial" musiccore
pg_restore --list "$directory/$stamp.dump.partial" >/dev/null
mv "$directory/$stamp.dump.partial" "$directory/$stamp.dump"
# Source music is excluded; retain the three most recent complete dumps.
find "$directory" -maxdepth 1 -type f -name '*.dump' -printf '%f\n' | sort -r | tail -n +4 | while IFS= read -r old; do
    rm -- "$directory/$old"
done
