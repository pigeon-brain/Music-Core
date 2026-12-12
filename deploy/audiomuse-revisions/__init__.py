"""AudioMuse worker evidence for the configured Music Core source."""

import hashlib
import hmac
import os
import re

from flask import Blueprint, abort, jsonify, request
from plugin.api import get_db, table

blueprint = Blueprint("musiccore_revisions", __name__)
track_id = re.compile(r"[a-f0-9]{8}(?:-[a-f0-9]{4}){3}-[a-f0-9]{12}")


def install(db):
    with db.cursor() as cursor:
        cursor.execute(
            f"CREATE TABLE IF NOT EXISTS {table('receipts')} ("
            "server_id TEXT NOT NULL, asset_id TEXT NOT NULL, audio_sha256 CHAR(64) NOT NULL,"
            " embedding_sha256 CHAR(64) NOT NULL, PRIMARY KEY (server_id, asset_id))"
        )
    db.commit()


def record(song):
    server = os.environ.get("MUSICCORE_REVISION_SOURCE_ID")
    item = song.get("item_id")
    if not server or song.get("server_id") != server or not isinstance(item, str) or not track_id.fullmatch(item):
        return
    vector = song.get("musicnn_embedding")
    audio = song.get("audio_path")
    if vector is None or not audio:
        return
    vector = vector.astype("<f4", copy=False).tobytes()
    if len(vector) != 800:
        return
    with open(audio, "rb") as source:
        digest = hashlib.file_digest(source, "sha256").hexdigest()
    embedding = hashlib.sha256(vector).hexdigest()
    db = get_db()
    with db:
        with db.cursor() as cursor:
            cursor.execute(
                f"INSERT INTO {table('receipts')} (server_id,asset_id,audio_sha256,embedding_sha256)"
                " VALUES (%s,%s,%s,%s) ON CONFLICT (server_id,asset_id) DO UPDATE SET"
                " audio_sha256=EXCLUDED.audio_sha256, embedding_sha256=EXCLUDED.embedding_sha256",
                (server, item, digest, embedding),
            )


@blueprint.get("/tracks")
def revisions():
    secret = os.environ.get("MUSICCORE_REVISION_TOKEN", "")
    server = os.environ.get("MUSICCORE_REVISION_SOURCE_ID")
    if not server or not secret or not hmac.compare_digest(
        request.headers.get("X-MusicCore-Revision-Token", "").encode(), secret.encode()
    ):
        abort(401)
    from app_server_context import resolve_request_server_id

    try:
        selected = resolve_request_server_id()
    except ValueError:
        abort(404)
    if selected != server:
        abort(404)
    ids = request.args.get("ids", "").split(",")
    if not 1 <= len(ids) <= 20 or len(set(ids)) != len(ids) or any(not track_id.fullmatch(item) for item in ids):
        abort(400)
    db = get_db()
    with db:
        with db.cursor() as cursor:
            cursor.execute(
                f"SELECT asset_id,audio_sha256,embedding_sha256 FROM {table('receipts')}"
                " WHERE server_id=%s AND asset_id=ANY(%s)",
                (server, ids),
            )
            rows = cursor.fetchall()
    response = jsonify(tracks=[
        dict(id=item, audio_sha256=audio, embedding_sha256=vector) for item, audio, vector in rows
    ])
    response.headers["Cache-Control"] = "no-store"
    return response


def register(ctx):
    ctx.on_install(install)
    ctx.on_song_analyzed(record)
    ctx.add_blueprint(blueprint)
