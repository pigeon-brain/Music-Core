"""Desktop lifecycle adapter for the SAME Core and Controller, bound to loopback."""
import sys
if '--artwork-worker' in sys.argv:
    from core.artwork_worker import main as artwork_main
    artwork_main()
    sys.exit(0)
import argparse, json, os, secrets, socket, shutil
from pathlib import Path
from fastapi import Header, HTTPException
from pydantic import BaseModel, Field
from sqlalchemy import select
import uvicorn
from core.api import create_app
from core.models import Library
from core.settings import Settings
from core.server import CoreServer


def main():
    parser=argparse.ArgumentParser();parser.add_argument('--state-dir',required=True);parser.add_argument('--port',type=int,default=0)
    args=parser.parse_args();state=Path(args.state_dir).resolve();state.mkdir(parents=True,exist_ok=True)
    token=os.environ['MUSIC_DESKTOP_TOKEN'];assert len(token)>=24
    port_file=state/'port'
    preferred=args.port or (int(port_file.read_text()) if port_file.exists() else 0)
    sock=socket.socket()
    try:sock.bind(('127.0.0.1',preferred))
    except OSError:sock.bind(('127.0.0.1',0))
    sock.listen(128)
    port_file.write_text(str(sock.getsockname()[1]))
    port=sock.getsockname()[1]
    settings=Settings('sqlite:///'+(state/'library.db').as_posix(),token,[],local_origins=[f'http://127.0.0.1:{port}'],
        scan_interval_seconds=3600,transcode_cache_dir=str(state/'transcodes'),artwork_cache_dir=str(state/'artwork'))
    app=create_app(settings)
    if not shutil.which(settings.ffmpeg):
        app.state.playback.quality.default_preferences={'mode':'original'}
    with app.state.factory() as db:
        settings.allowed_roots.extend(Path(p) for p in db.scalars(
            select(Library.root).where(~Library.root.like('navidrome:%'))))
    class Folder(BaseModel):
        path:str=Field(min_length=1,max_length=2000)
    @app.post('/api/desktop/allow-folder')
    def allow_folder(body:Folder,authorization:str=Header(default='')):
        # No browser auto-auth here. Only the desktop main process has this key.
        if not secrets.compare_digest(authorization,'Bearer '+token):raise HTTPException(403,'폴더 선택 권한이 없습니다.')
        try:path=Path(body.path).resolve(strict=True)
        except OSError:raise HTTPException(400,'폴더를 읽을 수 없습니다.') from None
        if not path.is_dir():raise HTTPException(400,'음악 폴더를 선택하세요.')
        if path not in settings.allowed_roots:settings.allowed_roots.append(path)
        return {'allowed':True}
    print(json.dumps({'port':port}),flush=True)
    CoreServer(uvicorn.Config(app,log_level='error',access_log=False,proxy_headers=False),playback_events=app.state.playback.events).run(sockets=[sock])

if __name__=='__main__':main()
