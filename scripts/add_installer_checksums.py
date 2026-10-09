"""Refresh internal CI checksums after adding the installer to a candidate."""
import hashlib
from pathlib import Path
import sys
root=Path(sys.argv[1])
lines=[]
for file in sorted(root.iterdir()):
    if file.is_file() and file.name!='SHA256SUMS':
        with file.open('rb') as stream:digest=hashlib.file_digest(stream,'sha256').hexdigest()
        lines.append(digest+'  '+file.name+'\n')
(root/'SHA256SUMS').write_text(''.join(lines))
