from pathlib import Path
from types import SimpleNamespace
import pytest
from core.scan_staging import ScanStaging


def test_spool_roundtrip_order_and_exception_cleanup():
    folder=None
    with pytest.raises(RuntimeError):
        with ScanStaging() as rows:
            folder=Path(rows.directory.name)
            for n in range(200):
                rows[f'{n}.flac']=(SimpleNamespace(st_size=100+n,st_mtime_ns=10**18+n),{'artist':['가수'],'year':None},{'lyrics':['가사'*8000]},str(n))
            assert len(rows)==200
            for n,(path,(stat,tags,raw,digest)) in enumerate(rows.items()):
                assert path==f'{n}.flac' and stat.st_mtime_ns==10**18+n and tags=={'artist':['가수'],'year':None}
                assert raw=={'lyrics':['가사'*8000]} and digest==str(n)
            raise RuntimeError('Interrupted scan')
    assert not folder.exists()
