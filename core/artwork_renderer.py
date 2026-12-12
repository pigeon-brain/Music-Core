"""Lazy bounded image workers, recycled after 32 images or five idle seconds.

Native decoder allocations die with the worker; they cannot inflate the long
running HTTP process. Disk/RAM cache hits never launch a worker.
"""
import atexit
import os
from pathlib import Path
from queue import Queue, Empty
import struct
import subprocess
import sys
from threading import Lock, Thread, Timer

from .artwork_worker import MAX_IMAGE, read_exact


class Worker:
    def __init__(self, ffmpeg=None):
        self.ffmpeg = ffmpeg
        self.lock = Lock()
        self.process = None
        self.timer = None
        self.count = 0

    def _stop(self):
        if self.timer:
            self.timer.cancel()
            self.timer = None
        process, self.process = self.process, None
        if process:
            if process.poll() is None:
                process.kill()
            process.wait(timeout=5)
            process.stdin.close()
            process.stdout.close()

    def close(self):
        with self.lock:
            self._stop()

    def render(self, art, size):
        if art is None:
            return None
        with self.lock:
            if self.timer:
                self.timer.cancel()
            if self.process is None or self.process.poll() is not None:
                self._stop()
                command = [sys.executable, '--artwork-worker'] if getattr(sys, 'frozen', False) else [sys.executable, '-m', 'core.artwork_worker']
                env = {**os.environ, 'MUSIC_FFMPEG': self.ffmpeg} if self.ffmpeg else None
                self.process = subprocess.Popen(command, stdin=subprocess.PIPE, stdout=subprocess.PIPE,
                    stderr=subprocess.DEVNULL, cwd=str(Path(__file__).resolve().parents[1]), env=env,
                    creationflags=getattr(subprocess, 'CREATE_NO_WINDOW', 0))
                self.count = 0
            process = self.process
            result = Queue(maxsize=1)
            def exchange():
                try:
                    process.stdin.write(struct.pack('!II', len(art[0]), size))
                    process.stdin.write(art[0])
                    process.stdin.flush()
                    length, = struct.unpack('!I', read_exact(process.stdout, 4))
                    if length > MAX_IMAGE:
                        raise ValueError('Invalid artwork worker response')
                    data = read_exact(process.stdout, length)
                    result.put((data, 'image/webp') if data else None)
                except Exception as error:
                    result.put(error)
            reader = Thread(target=exchange, name='artwork-pipe', daemon=True)
            reader.start()
            try:
                value = result.get(timeout=30)
                if isinstance(value, Exception):
                    raise RuntimeError('Artwork worker failed') from None
                self.count += 1
                if self.count >= 32:
                    self._stop()
                else:
                    self.timer = Timer(5, self.close)
                    self.timer.daemon = True
                    self.timer.start()
                return value
            except (Empty, RuntimeError):
                self._stop()
                raise RuntimeError('Artwork conversion failed') from None
            finally:
                reader.join(timeout=5)


class ArtworkRenderer:
    def __init__(self, jobs=2, ffmpeg=None):
        self.workers = [Worker(ffmpeg) for _ in range(min(2, max(1, jobs)))]
        self.available = Queue()
        for worker in self.workers:
            self.available.put(worker)
        atexit.register(self.close)

    def __call__(self, art, size):
        if art is None:
            return None
        worker = self.available.get()
        try:
            return worker.render(art, size)
        finally:
            self.available.put(worker)

    def close(self):
        for worker in self.workers:
            worker.close()
