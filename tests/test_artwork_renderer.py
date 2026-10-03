from io import BytesIO
import time
from PIL import Image
from core.artwork import resize_artwork
from core.artwork_renderer import ArtworkRenderer


def test_worker_reuse_crash_recovery_recycle_and_idle_exit():
    with BytesIO() as output:
        Image.new('RGB', (900, 700), 'purple').save(output, 'PNG')
        art = (output.getvalue(), 'image/png')
    renderer = ArtworkRenderer(1)
    try:
        expected = resize_artwork(art, 384)
        assert renderer(art, 384) == expected
        worker = renderer.workers[0]
        process = worker.process
        assert renderer(art, 384) == expected and worker.process is process
        process.kill(); process.wait()
        assert renderer(art, 384) == expected and worker.process is not process
        process = worker.process
        worker.count = 31
        assert renderer(art, 384) == expected
        assert process.poll() is not None and worker.process is None
        assert renderer((b'broken', 'image/png'), 384) is None
        process = worker.process
        process.wait(timeout=10)
        assert worker.process is None
    finally:
        renderer.close()
