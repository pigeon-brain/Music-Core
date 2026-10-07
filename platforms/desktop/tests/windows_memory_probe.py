"""Read only this owned packaged app's process tree; no environment/credentials."""
import argparse
import json
import os
from pathlib import Path
import time
import psutil

parser = argparse.ArgumentParser(description=__doc__)
parser.add_argument('--pid', type=int, required=True)
parser.add_argument('--package-directory', type=Path, required=True)
args = parser.parse_args()
assert os.name == 'nt'
package = args.package_directory.resolve(strict=True)
process = psutil.Process(args.pid)
assert Path(process.exe()).resolve() == package / 'MusicCore.exe'
samples = []
for _ in range(5):
    player, core = [], []
    for child in [process, *process.children(recursive=True)]:
        try:
            executable = Path(child.exe()).resolve()
            if not executable.is_relative_to(package):
                continue
            memory = child.memory_full_info()
            cpu = child.cpu_times()
            value = dict(rss_bytes=memory.rss, uss_bytes=memory.uss, cpu_seconds=cpu.user + cpu.system)
            (core if executable.name == 'music-core-go.exe' else player).append(value)
        except psutil.NoSuchProcess:
            continue
    def total(items):
        return {key: sum(value[key] for value in items) for key in ('rss_bytes', 'uss_bytes', 'cpu_seconds')} | {'processes': len(items)}
    samples.append({'player': total(player), 'core': total(core)})
    time.sleep(.25)
print(json.dumps({'psutil': psutil.__version__, 'fixture_tracks': 1, 'phase': 'idle_after_synthetic_browser_playback', 'samples': samples,
                  'rss_is_sum_of_working_sets_shared_pages_can_overlap': True, 'uss_uses_private_resident_pages': True,
                  'production_target_met': False}))
