"""Check Git and product upload candidates without printing matched data."""
import argparse
import gzip
import hashlib
import io
import json
import os
import re
import shutil
import stat
import struct
import subprocess
import sys
import tarfile
import tempfile
import zipfile
import zlib
from pathlib import Path, PurePosixPath, PureWindowsPath

scanner = Path(__file__).resolve()
# The installer places a reviewed copy in Git's private hooks directory.
# Git runs these client-side hooks at the root of the current worktree.
root = Path.cwd() if scanner.name == 'musiccore-check-publication.py' else scanner.parents[1]
git_env = dict(os.environ, GIT_NO_REPLACE_OBJECTS='1', GIT_NO_LAZY_FETCH='1', GIT_GRAFT_FILE=os.devnull)
patterns = {
    'private-key': re.compile(rb'-----BEGIN (?:RSA |DSA |EC |OPENSSH |ENCRYPTED |PGP )?PRIVATE KEY(?: BLOCK)?-----'),
    'github-token': re.compile(rb'(?:gh[pousr]_[A-Za-z0-9]{30,}|github_pat_[A-Za-z0-9_]{35,})'),
    'cloud-key': re.compile(rb'AKIA[A-Z0-9]{16}'),
    'embedded-password': re.compile(
        rb'(?i)\b(?:https?|postgres(?:ql)?|smb|ftp)://(?!user:password@)[^/\s:@]+:(?!\$\{\w+\}@)[^/@\s]{8,}@'
        rb'(?!(?:[a-z0-9.-]+\.(?:invalid|example|test)|example\.(?:org|com|net))(?=[:/?#\s\x22\x27]|$))'
        rb'(?!127\.0\.0\.1:\{port\})'),
}
binary_patterns = {kind: pattern for kind, pattern in patterns.items() if kind != 'cloud-key'}
cloud_key_characters = b'ABCDEFGHIJKLMNOPQRSTUVWXYZ0123456789'
deployment_details = {
    'private-hostname': re.compile(rb'(?i)\b[a-z0-9-]+\.(?:ts\.net|synology\.me|duckdns\.org|home\.arpa|home(?!\()|internal|lan|local)(?![a-z0-9.-])'),
    'private-address': re.compile(rb'(?<![0-9.])(?:10\.[0-9]{1,3}|172\.(?:1[6-9]|2[0-9]|3[01])|192\.168|169\.254|100\.(?:6[4-9]|[78][0-9]|9[0-9]|1[01][0-9]|12[0-7]))(?:\.[0-9]{1,3}){2}(?![0-9]|\.[0-9])'),
    'storage-path': re.compile(rb'(?i)(?<![a-z0-9/])/volume[0-9]+(?![a-z0-9])'),
    'personal-path': re.compile(rb'(?i)(?<![a-z0-9/])/(?:home|Users)/[a-z0-9_.-]+/|[a-z]:[\\/]+Users[\\/]+[a-z0-9_.-]+[\\/]+'),
}
prose_details = {
    'infrastructure-id': re.compile(
        rb'(?i)(?<![a-z0-9])(?:CT|LXC|VM)[ #_-]?\d{2,4}(?![a-z0-9])'
        + r'|(?:운영|호스트|컨테이너)[ #_-]*[0-9]{2,4}(?=[ \t\r\n,;:)]|\.(?![0-9])|$)'
          r'|(?<![0-9.])[0-9]{2,4}[ \t]*(?:운영|호스트|컨테이너)'.encode()
    ),
    'storage-path': re.compile(rb'(?i)(?<![a-z0-9/])/(?:srv|mnt/(?:data|music))/[a-z0-9_.-]'),
}
# Also catch operator shorthand without an explicit VM prefix.
operational_details = {
    'deployment-record': re.compile(
        rb'(?i)\b(?:qm|pct) (?:guest exec|config|status|start|stop|exec|set) \d{2,5}\b'
        rb'|\b(?:vmid|ctid|guest[_ -]?id|container[_ -]?id)[\x22\x27 ]*[:=#-]\s*[\x22\x27]?\d{2,5}\b'
        rb'|(?<![0-9a-z.])\d{2,5}[ \t]+(?:VM|LXC|CT)\b'
        + r'|(?:개발|대상|게스트|장비|기기|실제)\s*#?\d{2,5}\s*(?:번 서버|번 게스트|작업|단계|배포|접속|전환|이전)'
          r'|(?<![0-9.])\d{2,5}\s*(?:실제 운영|작업에는|적용은|운영은|번 (?:게스트|가상머신|장비|서버))'
          r'|(?:\b\d{1,3}\s*v?CPU\b.{0,40}(?:RAM|메모리|디스크|swap)|호스트\s+바인드|비특권\s+LXC|NAS\s+백업\s+저장소|Proxmox\s+자동\s+백업)'
          r'|(?:Tailscale|VPN)(?: 신원과 HTTPS 인증서|의 개인 연결| 안의 기존 Core 인증)'.encode()
    ),
    'credential-value': re.compile(
        rb'(?i)(?:\bbearer[ \t]+[A-Za-z0-9+_./~=-]{22,}'
        rb'|\b(?:[a-z_-]{0,32}(?:secret|token|api[_-]?key|password|passwd|passphrase))[\x22\x27]?'
        rb'[ \t]*[:=][ \t]*[\x22\x27]?(?!replace-|example-|your-)[a-z0-9+_./~=-]{20,}(?=[\s,;&\x22\x27}\]]|$))'
    ),
}
# These immutable boundaries identify previously published history. Only the
# reviewed documents can use the migration exception, and only as ancestors.
# A new commit restoring any of them is blocked, as is pushing an old tip.
prior_history = (b'd6e7522cb2f79b3905a7c9ac85c8c4e58d746e78', b'3fb0bce870861fe5c0481f4cc248adf92f127a36')
retired_documents = {
    '0701e12930cb71c8c252808346385555', '0b61b54c6c5969776e22c1f161d86028',
    '128ea048788997f06cf63abe843953ff', '15bf5c374a269c154d9369e5b4c4c33f',
    '19801b7e484e0f207e74d42d30af7d96', '22c121b2948a23ad3b52c2643cd52705',
    '3d3892a995498873656098fad9ab7072', '4ac6d1bda31e07accbed78a6c9aa4ee6',
    '4baea344b24fbbdb199907de6bdaa149', '51c8a9702a832d503a0de963c743b03f',
    '58901b461219d1c355ba5fe9e7cc6fa8', '7969003dddcd97d607700fd00ae773ec',
    '7f8adaaa3d7688b9f35d4826bbe20f92', '811559cda308dcb756d7e6670e0d846e',
    '9b4618ee06c9173eada26d59c9a00fb7', 'a8cb1e5443584e0f12b9867db560565d',
    'ade1a24bed821cc53bbb3a5ed56f3218', 'af0b3dfcb681a0294968f34bafbd785d',
    'bb751a6aba827534342f075b08506bc7', 'd1db8db2eb32310d6cf5de5dad70d913',
    'd4d1463af4f1436df6019c96d6ac9b1f', 'f28f7f6b9e156ec49110967bd64ee265',
    'f3f20acfa7ac77fc99236fab0c4d2e89', 'f6919b99d12852b50322f8235537a193',
    'f6c66fb51bfcf815b353e3a74a311533', 'fce7cbde711b3e36905773c437523b54',
}


def retired(oid):
    return hashlib.sha256(oid).hexdigest()[:32] in retired_documents


prose_extensions = {'.md', '.mdx', '.markdown', '.rst', '.txt', '.log'}
config_extensions = {'.json', '.jsonl', '.yaml', '.yml', '.toml', '.ini', '.conf', '.cfg',
                     '.xml', '.properties', '.env', '.example', '.service', '.sh', '.ps1'}
script_extensions = {'.js', '.cjs', '.mjs'}
source_extensions = script_extensions | {
    '.ts', '.tsx', '.jsx', '.py', '.go', '.kt', '.kts', '.java', '.cs', '.rs', '.swift', '.gradle',
    '.h', '.hpp', '.c', '.cpp', '.css', '.html', '.htm', '.sql', '.cmd', '.bat', '.psm1', '.tf', '.tfvars',
}
script_deployment_details = {
    **deployment_details,
    # An object property such as connections.local() is valid application code.
    'private-hostname': re.compile(
        rb'(?i)(?:[\x22\x27`]|://)(?:[a-z0-9-]+\.)+(?:ts\.net|synology\.me|duckdns\.org|home\.arpa|home|internal|lan|local)'
        rb'(?=[\x22\x27`:/?#])'
    ),
}
source_credential = re.compile(
    rb'(?i)\b\w*(?:secret|token|api[_-]?key|password|passwd|passphrase)[\x22\x27]?\s*(?::=|:|=)'
    rb'\s*[\x22\x27\x60](?!replace-|example-|your-)([a-z0-9+_./~=-]{20,})[\x22\x27\x60]'
)


def synthetic_credential(path, literal):
    test = (path.name.startswith('test_') or path.name.endswith('_test.go')
            or any(part in {'test', 'tests', 'integration'} for part in path.parts))
    return test and (re.fullmatch(rb'[a-z]+(?:-[a-z]+)+', literal) is not None
                     or re.search(rb'(?i)test|mock|fixture|sample|fake|synthetic|placeholder|dummy|temporary|'
                                  rb'example|local-|probe|disposable|^([a-z0-9])\1+$', literal) is not None)


state_extensions = {'.db', '.sqlite', '.sqlite3', '.dump', '.pem', '.key', '.pfx', '.p12', '.keystore', '.jks',
                    '.kdbx', '.ppk', '.p8', '.ovpn', '.rdp', '.env', '.mobileprovision', '.bak'}
private_folders = {'.aws', '.ssh', '.gnupg', '.obsidian', '.musiccore-tools', 'private-state', '.local'}
private_files = {'agents.md', 'local.properties', '.env', 'connections.json', 'credentials.json',
                 'authorized_keys', 'known_hosts', 'id_rsa', 'id_ed25519', '.netrc', '.git-credentials'}
# A historical benchmark abbreviated the previous release number. This exception
# applies to the original bytes at that one path, never to future edits.
benchmark_0392 = 'd56c67cbf6eb9f37e7f9deff0e96f407aa6093fb881054c4fc528b4133e92243'
# Generated by server-go/integration/trusted_access_fixture.py to exercise
# private-network validation. Changed bytes must be reviewed again.
trusted_access_fixture = '0238d7bef51f00e6ef74f0b493e79c58a39bb4006f9a627d579b52f6fff44592'
# The locked js-yaml README includes an upstream public home-directory example.
js_yaml_readme = 'aa65504ff91c42c9f5159b66e4f4e398fe6b0df07740ef37e61984220cc7a7c4'
# Existing synthetic fixtures and the network prefix in the access rules.
# A new literal in the same file changes the fingerprint and fails the scan.
fixture_literals = {
    ('controller/tests/mix-preview.tsx', 'private-hostname'): '9880857786d15c75ac696546e5ff8dc10cc618dfab78071181b8653eac933fc3',
    ('controller/tests/source-protocol.test.mjs', 'personal-path'): 'de8e727d8eec7aca0b1cd0d1f7883d356df67fcb59fb1f62d68330efc73134cd',
    ('core/access.py', 'private-address'): '4b2228c26597aecab7d5894eb1ec83d915bc2e1a75d758b3b53471ce6aa2c91c',
    ('platforms/desktop/tests/source-client.test.cjs', 'private-address'): '26702f5a55cf837a9e456c664f8446e98715ff614c9c085c9014150f05ebfc9f',
    ('scripts/test_check_publication.py', 'infrastructure-id'): '084dc9d31a0c6332103ab7051cc43b45e6a1eed0ca9d4340119f683a97097442',
    ('server-go/catalog_test.go', 'private-address'): '9fee1dbd126b61ad5eb62f3d8f5e212f23c9b2e198dc972306821b4b2b9df745',
    ('server-go/integration/probe.py', 'private-address'): '9fee1dbd126b61ad5eb62f3d8f5e212f23c9b2e198dc972306821b4b2b9df745',
    ('server-go/integration/standalone_http_probe.py', 'private-address'): 'ce5bd878572c567fcc449d5a85933950c4dfa67b35466b5adc4da03fb7228266',
    ('server-go/integration/tokens_probe.py', 'private-address'): '9fee1dbd126b61ad5eb62f3d8f5e212f23c9b2e198dc972306821b4b2b9df745',
    ('server-go/integration/trusted_access_fixture.py', 'private-address'): 'b6cb5e4989b8bede7beb6dd8efacf1a428b40493108c1c32e385f42eed194c1e',
    ('server-go/integration/trusted_access_fixture.py', 'private-hostname'): '5d0e9c416d037a0aef64ae56934ec091b7f77c97be17dd7fc01f650f8a07059c',
    ('server-go/trusted_access.go', 'private-address'): '4b2228c26597aecab7d5894eb1ec83d915bc2e1a75d758b3b53471ce6aa2c91c',
    ('server-go/trusted_access_test.go', 'private-address'): 'bc76995ed5c543b50a940d21a353104af091cc827da2beebf2866daf17598ada',
    ('tests/test_access.py', 'private-address'): 'b6cb5e4989b8bede7beb6dd8efacf1a428b40493108c1c32e385f42eed194c1e',
    ('tests/test_access.py', 'private-hostname'): '8d7895d34a5b038d59fc361b49b199276432f9b4c872687a12c48149bc41faef',
}


def git(*args):
    return subprocess.check_output(['git', *args], cwd=root, env=git_env, stderr=subprocess.PIPE)


def matching(data, *groups):
    return {kind for group in groups for kind, pattern in group.items() if pattern.search(data)}


def sensitive_name(name):
    path = PurePosixPath(name)
    candidate = name
    if path.suffix.lower() in prose_extensions | config_extensions:
        candidate += '\n' + path.stem
    return matching(candidate.encode('utf-8', 'surrogateescape'), patterns, deployment_details, prose_details,
                    operational_details)


def report_path(name):
    if sensitive_name(name):
        digest = hashlib.sha256(name.encode('utf-8', 'surrogateescape')).hexdigest()
        return f'<redacted filename {digest}>'
    return name


def private_state(name):
    path = PurePosixPath(name.lower())
    private_env = path.name.startswith('.env.') and path.suffix not in {'.example', '.sample', '.template'}
    return (path.name in private_files or bool(private_folders.intersection(path.parts))
            or path.name.endswith('-signing.json') or path.match('docs/handoff*')
            or path.parts[:2] in {('docs', 'operations'), ('docs', 'source'), ('docs', 'benchmarks')}
            or private_env or path.suffix in state_extensions
            or re.search(r'\.(?:db|sqlite3?)-(?:wal|shm|journal)$', path.name) is not None)


def file_problems(name, data, *, artifact=False, historical=False):
    path = PurePosixPath(name.lower())
    if private_state(name):
        yield 'private-state'
    if not artifact and len(data) > 50 * 1024 * 1024:
        yield 'large-artifact'
    yield from sensitive_name(name)
    source = not artifact and path.suffix in source_extensions
    text = path.suffix in prose_extensions | config_extensions or path.name in {'dockerfile', 'makefile'}
    if (text or source) and not historical and operational_details['deployment-record'].search(data):
        yield 'deployment-record'
    if text:
        if (path.suffix in prose_extensions or path.name.endswith(('.env', '.yaml', '.yml', '.toml', '.conf', '.ini'))
                or (path.suffix == '.json' and not path.name.endswith(('_fixture.json', '-lock.json')))):
            if operational_details['credential-value'].search(data):
                yield 'credential-value'
    if artifact and data.startswith((b'MZ', b'\x7fELF')):
        yield from matching(data, binary_patterns)
        # Chromium machine code contains longer byte sequences with this prefix.
        if any((match.start() == 0 or data[match.start() - 1] not in cloud_key_characters)
               and (match.end() == len(data) or data[match.end()] not in cloud_key_characters)
               for match in patterns['cloud-key'].finditer(data)):
            yield 'cloud-key'
    else:
        yield from matching(data, patterns)
    if source:
        if any(not synthetic_credential(path, literal) for literal in source_credential.findall(data)):
            yield 'credential-value'
        for kind, pattern in {**script_deployment_details, 'infrastructure-id': prose_details['infrastructure-id']}.items():
            hits = set(pattern.findall(data))
            if hits and hashlib.sha256(b'\0'.join(sorted(hits))).hexdigest() != fixture_literals.get((name, kind)):
                yield kind
    elif text or (
            artifact and path.suffix in script_extensions | {'.htm', '.html', '.sql', '.map'}):
        details = matching(data, script_deployment_details if path.suffix in script_extensions else deployment_details)
        if (name == 'server-go/trusted_access_fixture.json'
                and hashlib.sha256(data).hexdigest() == trusted_access_fixture):
            details.difference_update(('private-address', 'private-hostname'))
        if (artifact and ('/' + name).endswith('/resources/app/node_modules/js-yaml/README.md')
                and hashlib.sha256(data).hexdigest() == js_yaml_readme):
            details.discard('personal-path')
        yield from details
    if path.suffix in prose_extensions:
        details = matching(data, prose_details)
        if (name == 'docs/performance/0.3.92.md'
                and hashlib.sha256(data).hexdigest() == benchmark_0392):
            details.discard('infrastructure-id')
        yield from details


artifact_member_limit = 512 * 1024 * 1024
artifact_total_limit = 2 * 1024 * 1024 * 1024
artifact_entry_limit = 50_000


def archive_kind(name):
    name = name.lower()
    if name.endswith(('.tar.gz', '.tgz', '.tar')):
        return 'tar'
    if name.endswith(('.zip', '.apk', '.jar')):
        return 'zip'
    if name.endswith('.appimage'):
        return 'appimage'
    if name.endswith('.7z'):
        return '7z'
    if name.endswith('.gz'):
        return 'gzip'
    if name.endswith(('.asar', '.rar', '.bz2', '.xz', '.zst')):
        return 'unsupported'
    return None


def archive_path(name):
    path = PurePosixPath(name.replace('\\', '/'))
    if (not path.parts or path.is_absolute() or '..' in path.parts
            or any(':' in part or any(ord(char) < 32 for char in part) for part in path.parts)):
        raise ValueError('Unsafe archive path')
    return path.as_posix()


def artifact_name_problems(name):
    parts = PurePosixPath(name.lower()).parts
    if ((private_folders | private_files).intersection(parts)
            or any(pair in {('docs', 'benchmarks'), ('docs', 'source'), ('docs', 'operations')}
                   for pair in zip(parts, parts[1:]))):
        yield 'private-state'
    yield from sensitive_name(name)


def extraction_command(*args, capture=False):
    return subprocess.run(args, check=True, timeout=180, stdin=subprocess.DEVNULL,
                          stdout=subprocess.PIPE if capture else subprocess.DEVNULL,
                          stderr=subprocess.DEVNULL).stdout


def check_extraction_sizes(sizes):
    total = 0
    for count, size in enumerate(sizes, start=1):
        total += size
        if count > artifact_entry_limit or size > artifact_member_limit or total > artifact_total_limit:
            raise ValueError('Installer extraction limit exceeded')


def appimage_offset(path):
    with path.open('rb') as stream:
        header = stream.read(64)
        if (len(header) != 64 or header[:6] != b'\x7fELF\x02\x01'
                or header[8:11] != b'AI\x02'):
            raise ValueError('Expected a 64-bit type 2 AppImage')
        section_table, = struct.unpack_from('<Q', header, 40)
        section_size, section_count = struct.unpack_from('<HH', header, 58)
        offset = section_table + section_size * section_count
        if offset < 64 or offset >= path.stat().st_size:
            raise ValueError('Invalid AppImage section table')
        stream.seek(offset)
        if stream.read(4) != b'hsqs':
            raise ValueError('AppImage is missing its SquashFS payload')
    return offset


def extract_appimage(path, destination):
    options = ('-strict-errors', '-no-xattrs', '-processors', '2', '-offset', str(appimage_offset(path)))
    listing = extraction_command('unsquashfs', *options, '-lln', str(path), capture=True)
    sizes = []
    for line in listing.splitlines():
        member = re.fullmatch(rb'([dl-])\S*\s+\d+/\d+\s+(\d+)\s+\S+\s+\S+\s+squashfs-root(?:/.*)?', line)
        if member is None:
            raise ValueError('Unexpected SquashFS member metadata')
        sizes.append(int(member[2]) if member[1] == b'-' else 0)
    check_extraction_sizes(sizes)
    extraction_command('unsquashfs', *options, '-no-progress', '-dest', str(destination), str(path))


def extract_7z(path, destination, kind):
    executable = next((tool for name in ('7zz', '7z') if (tool := shutil.which(name))), None)
    if not executable:
        raise RuntimeError('7zz or 7z is required for installer inspection')
    listing = extraction_command(executable, 'l', '-slt', '-ba', '-sccUTF-8', '-t' + kind,
                                 '--', str(path), capture=True).decode('utf-8')
    records = [record.splitlines() for record in listing.strip().split('\n\n')]
    seen = set()
    sizes = []
    for record in records:
        if not record or not record[0].startswith('Path = '):
            raise ValueError('Missing or invalid installer member listing')
        name = archive_path(record[0][7:]).casefold()
        if (name in seen or any(' = ' not in line for line in record)
                or any(line.startswith(('Symbolic Link = ', 'Hard Link = ', 'Alternate Stream = ',
                                        'Path = ')) for line in record[1:])):
            raise ValueError('Unexpected installer member metadata')
        seen.add(name)
        fields = dict(line.split(' = ', 1) for line in record)
        size = fields.get('Size', '')
        if size.isdecimal():
            sizes.append(int(size))
        elif kind == 'Nsis' and fields.get('Method') == 'Deflate' and fields.get('Packed Size', '').isdecimal():
            # NSIS omits some decoded sizes. Bound DEFLATE expansion by its
            # maximum 258-byte repeat encoded with at least two bits.
            sizes.append(int(fields['Packed Size']) * 1032)
        else:
            raise ValueError('Unknown installer member size')
    check_extraction_sizes(sizes)
    extraction_command(executable, 'x', '-y', '-t' + kind, '-o' + str(destination), '--', str(path))


class ArtifactCheck:
    def __init__(self, label):
        self.label = label
        self.count = 0
        self.bytes = 0
        self.problems = {(label, kind) for kind in artifact_name_problems(label)}

    def add(self, name, kinds):
        self.problems.update((f'{self.label}!{name}', kind) for kind in kinds)

    def read(self, stream):
        data = stream.read(min(artifact_member_limit, artifact_total_limit - self.bytes) + 1)
        self.bytes += len(data)
        if len(data) > artifact_member_limit or self.bytes > artifact_total_limit:
            raise ValueError('Artifact decompression limit exceeded')
        return data

    def member(self, prefix, name, data, depth):
        label = prefix + name
        self.count += 1
        if self.count > artifact_entry_limit:
            raise ValueError('Artifact file count limit exceeded')
        self.add(label, file_problems(name, data, artifact=True))
        kind = archive_kind(name)
        if kind in {'tar', 'zip', 'gzip'}:
            self.archive(io.BytesIO(data), kind, label + '!', depth + 1)
        elif kind == '7z' and prefix == '' and name == '$PLUGINSDIR/app-64.7z':
            with tempfile.TemporaryDirectory(prefix='musiccore-publication-') as work:
                archive = Path(work) / 'payload.7z'
                archive.write_bytes(data)
                destination = Path(work) / 'payload'
                extract_7z(archive, destination, '7z')
                self.directory(destination, label + '!')
        elif kind:
            self.add(label, ('uninspected-archive',))

    def archive(self, stream, kind, prefix='', depth=0):
        if depth > 3:
            raise ValueError('Artifact nesting limit exceeded')
        if kind == 'gzip':
            with gzip.GzipFile(fileobj=stream) as archive:
                name = prefix.rstrip('!').rsplit('!', 1)[-1][:-3]
                self.member(prefix, name, self.read(archive), depth)
            return
        if kind == 'zip':
            with zipfile.ZipFile(stream) as archive:
                self.entries(prefix, archive.infolist(), lambda entry: entry.filename,
                             lambda entry: 'directory' if entry.is_dir() else 'special'
                             if stat.S_IFMT(entry.external_attr >> 16) not in (0, stat.S_IFREG) else 'file',
                             archive.open, depth)
        elif stream.read(2) == b'\x1f\x8b':
            stream.seek(0)
            with gzip.GzipFile(fileobj=stream) as uncompressed:
                self.tar(uncompressed, prefix, depth)
                # Finish reading the gzip stream to verify the CRC and size.
                padding_limit = 1024 * 1024
                padding = uncompressed.read(padding_limit + 1)
                if len(padding) > padding_limit or any(padding):
                    raise ValueError('Unexpected data after the tar archive')
        else:
            stream.seek(0)
            self.tar(stream, prefix, depth)

    def tar(self, stream, prefix, depth):
        with tarfile.open(fileobj=stream, mode='r|') as archive:
            self.entries(prefix, archive, lambda entry: entry.name,
                         lambda entry: 'directory' if entry.isdir() else 'file' if entry.isreg() else 'special',
                         archive.extractfile, depth)

    def entries(self, prefix, entries, filename, entry_type, open_entry, depth):
        seen = set()
        for entry in entries:
            name = archive_path(filename(entry))
            if name in seen:
                raise ValueError('Duplicate artifact member')
            seen.add(name)
            if len(seen) > artifact_entry_limit:
                raise ValueError('Artifact entry count limit exceeded')
            self.add(prefix + name, artifact_name_problems(name))
            kind = entry_type(entry)
            if kind == 'file':
                with open_entry(entry) as stream:
                    self.member(prefix, name, self.read(stream), depth)
            elif kind == 'special':
                self.add(prefix + name, ('special-archive-member',))
        if not seen:
            raise ValueError('Empty artifact archive')

    def directory(self, root, prefix=''):
        if not root.is_dir() or not any(root.iterdir()):
            raise ValueError('Empty installer payload')
        for path in root.rglob('*'):
            name = archive_path(path.relative_to(root).as_posix())
            self.add(prefix + name, artifact_name_problems(name))
            mode = path.lstat().st_mode
            if stat.S_ISLNK(mode):
                target = os.readlink(path)
                if (PureWindowsPath(target).drive or Path(target).is_absolute()
                        or not path.resolve().is_relative_to(root) or not path.exists()):
                    self.add(prefix + name, ('unsafe-symbolic-link',))
                self.add(prefix + name, sensitive_name(target))
            elif stat.S_ISREG(mode):
                with path.open('rb') as stream:
                    self.member(prefix, name, self.read(stream), 0)
            elif not stat.S_ISDIR(mode):
                self.add(prefix + name, ('special-archive-member',))

    def inspect(self, path):
        if path.is_symlink() or not path.is_file() or path.stat().st_size > artifact_member_limit:
            raise ValueError('Expected a regular artifact file')
        kind = archive_kind(path.name)
        if kind in {'zip', 'tar'}:
            with path.open('rb') as stream:
                self.archive(stream, kind)
        elif kind == 'appimage' or path.suffix.lower() == '.exe':
            with tempfile.TemporaryDirectory(prefix='musiccore-publication-') as work:
                destination = Path(work) / 'payload'
                if kind == 'appimage':
                    extract_appimage(path, destination)
                else:
                    extract_7z(path, destination, 'Nsis')
                    if not (destination / '$PLUGINSDIR' / 'app-64.7z').is_file():
                        raise ValueError('NSIS installer is missing the application payload')
                self.directory(destination)
        else:
            raise ValueError('Unsupported product artifact format')


def check_artifacts(names):
    problems = set()
    count = 0
    for name in names:
        path = Path(name).absolute()
        check = ArtifactCheck(path.name)
        try:
            check.inspect(path)
        except (OSError, RuntimeError, ValueError, EOFError, subprocess.SubprocessError,
                struct.error, tarfile.TarError, zipfile.BadZipFile, zlib.error):
            check.problems.add((path.name, 'uninspected-artifact'))
        problems.update(check.problems)
        count += check.count
    return count, problems


# Keep the Git export projection aligned with package_go_linux.py. The build
# adds vendor and upstream sources after exporting these project files.
source_selectors = (
    'server-go', 'controller', 'platforms/desktop', 'platforms/android', 'platforms/musicbee',
    'scripts/package_go_linux.py', 'scripts/check-publication.py', 'scripts/package_desktop_go_candidate.py',
    'scripts/export_desktop_sqlite.py', 'scripts/test_export_desktop_sqlite.py', 'core/scanner.py',
    'docs/desktop-sqlite-transfer.ko.md', 'docs/desktop-go-package.ko.md',
    '.github/workflows/desktop-go-windows.yml', '.github/workflows/player-release-build.yml',
    'LICENSE', 'THIRD_PARTY.md', 'VERSION',
)


def source_projection(tree, platform):
    plugin = 'deploy/audiomuse-revisions'
    plugin_selectors = (plugin, 'docs/analysis-status.ko.md') if git('ls-tree', tree, '--', plugin) else ()
    snapshot = git('archive', '--format=tar', tree, '--', *source_selectors, *plugin_selectors, f'deploy/go-{platform}')
    projection = {}
    with tarfile.open(fileobj=io.BytesIO(snapshot), mode='r:') as archive:
        for entry in archive:
            if not (entry.isdir() or entry.isreg()):
                raise ValueError('Unsupported project source entry')
            name = archive_path(entry.name)
            data = archive.extractfile(entry).read() if entry.isreg() else None
            projection['MusicCore/' + name] = data
    return projection


def inspect_source_artifact(path, expected_sha256, tree, platform):
    if path.is_symlink() or not path.is_file() or path.stat().st_size > artifact_member_limit:
        raise ValueError('Expected a regular source archive')
    if not re.fullmatch(r'[0-9a-f]{64}', expected_sha256):
        raise ValueError('Expected an authenticated SHA-256 for the source archive')
    projection = source_projection(tree, platform)
    seen = set()
    files = set()
    problems = set()
    total = 0
    build = None
    with path.open('rb') as raw:
        # The CI artifact's authenticated digest binds every bundled dependency
        # byte, including upstream test fixtures intentionally carrying fake keys.
        if hashlib.file_digest(raw, 'sha256').hexdigest() != expected_sha256:
            return 0, {(path.name, 'source-digest-mismatch')}
        raw.seek(0)
        with gzip.GzipFile(fileobj=raw) as stream, tarfile.open(fileobj=stream, mode='r|') as archive:
            for entry in archive:
                name = archive_path(entry.name)
                total += entry.size
                if (name != entry.name.rstrip('/') or name in seen or len(seen) >= artifact_entry_limit
                        or not (entry.isreg() or entry.isdir()) or not 0 <= entry.size <= artifact_member_limit
                        or total > artifact_total_limit):
                    raise ValueError('Unsupported source archive entry')
                seen.add(name)
                if entry.isreg():
                    files.add(name)
                if name in projection:
                    expected = projection.pop(name)
                    if entry.isdir() != (expected is None) or (entry.isreg() and (
                            entry.size != len(expected) or archive.extractfile(entry).read() != expected)):
                        problems.add((path.name, 'source-tree-mismatch'))
                    if expected is not None:
                        project_name = name.removeprefix('MusicCore/')
                        problems.update((f'{path.name}!{name}', kind)
                                        for kind in file_problems(project_name, expected))
                elif name == 'BUILD.json' and entry.isreg() and entry.size <= 64 * 1024:
                    build = json.load(archive.extractfile(entry))
                elif not (name == 'MusicCore' and entry.isdir()
                          or any(name == prefix and entry.isdir() or name.startswith(prefix + '/') for prefix in (
                              'MusicCore/server-go/vendor', 'go-toolchain-source', 'third-party'))):
                    problems.add((path.name, 'unexpected-source-entry'))
            # Complete gzip verification after tar's logical end-of-file.
            padding_limit = 1024 * 1024
            padding = stream.read(padding_limit + 1)
            if len(padding) > padding_limit or any(padding):
                raise ValueError('Unexpected data after the source tar archive')
    if projection:
        problems.add((path.name, 'source-tree-mismatch'))
    if (not isinstance(build, dict) or build.get('source_tree') != tree
            or build.get('target') != f'{platform}/amd64'
            or build.get('source_archive') != f'music-core-go-{tree[:12]}-source.tar.gz'
            or not isinstance(build.get('bridge_commit'), str)
            or not re.fullmatch(r'[0-9a-f]{40}', build['bridge_commit'])):
        problems.add((path.name, 'invalid-source-build-record'))
    else:
        bridge = 'third-party/go-taglib-' + build['bridge_commit']
        required = {'MusicCore/server-go/vendor/modules.txt', 'go-toolchain-source/LICENSE',
                    'go-toolchain-source/PATENTS', 'go-toolchain-source/README.md',
                    'go-toolchain-source/VERSION', 'go-toolchain-source/src/go.mod',
                    f'{bridge}/taglib.wasm', f'{bridge}/taglib/CMakeLists.txt',
                    f'{bridge}/taglib/3rdparty/utfcpp/CMakeLists.txt'}
        if not required <= files:
            problems.add((path.name, 'incomplete-source-dependencies'))
    return len(files), problems


def check_source_artifacts(names, expected_hashes, tree):
    if not re.fullmatch(r'[0-9a-f]{40}', tree) or git('cat-file', '-t', tree).strip() != b'tree':
        raise ValueError('Expected an immutable Git tree object ID')
    count = 0
    problems = set()
    for name, expected in zip(names, expected_hashes, strict=True):
        path = Path(name)
        platform = re.search(r'-(windows|linux)-source\.tar\.gz$', path.name, re.IGNORECASE)
        try:
            if platform is None:
                raise ValueError('Expected an explicit platform source archive name')
            checked, findings = inspect_source_artifact(path, expected, tree, platform[1].lower())
            count += checked
            problems.update(findings)
        except (OSError, ValueError, EOFError, subprocess.SubprocessError, tarfile.TarError, zlib.error):
            problems.add((path.name, 'uninspected-source-artifact'))
    return count, problems


def read_object(cat, oid, kind):
    cat.stdin.write(oid + b'\n')
    cat.stdin.flush()
    header = cat.stdout.readline().split()
    if len(header) != 3 or header[:2] != [oid, kind]:
        raise RuntimeError('Cannot read a Git object from the upload candidate')
    size = int(header[2])
    data = cat.stdout.read(size)
    if len(data) != size or cat.stdout.read(1) != b'\n':
        raise RuntimeError('Incomplete Git object in the upload candidate')
    return data


def snapshot_entries(trees):
    for tree in trees:
        for entry in git('ls-tree', '-rz', '--full-tree', tree).split(b'\0'):
            if entry:
                metadata, path = entry.split(b'\t', 1)
                mode, _, oid = metadata.split()
                yield path, mode, oid


def changed_entries(commits):
    """Inspect every new snapshot, including side branches and merge resolutions."""
    if not commits:
        return
    data = subprocess.check_output(
        ['git', 'diff-tree', '--stdin', '--root', '-r', '-m', '--raw', '--no-abbrev',
         '--no-renames', '--no-commit-id', '--diff-filter=ACMRT', '-z'],
        input=b'\n'.join(commits) + b'\n', cwd=root, env=git_env, stderr=subprocess.PIPE)
    fields = data.split(b'\0')
    if fields.pop() or len(fields) % 2:
        raise RuntimeError('Invalid Git change set')
    for index in range(0, len(fields), 2):
        _, mode, _, oid, status = fields[index].split()
        if status not in (b'A', b'M', b'T'):
            raise RuntimeError('Unexpected Git object change')
        yield fields[index + 1], mode, oid


def history_entries(commits, prior):
    for entry in changed_entries(prior):
        yield entry, retired(entry[2])
    for entry in changed_entries(set(commits) - prior):
        yield entry, False


def check_trees(trees, commits=(), tags=(), *, verified=(), prior=frozenset()):
    checked = set()
    problems = set()
    reachable = set(commits).union(verified)
    with subprocess.Popen(['git', 'cat-file', '--batch'], cwd=root, env=git_env,
                          stdin=subprocess.PIPE, stdout=subprocess.PIPE, stderr=subprocess.DEVNULL) as cat:
        for kind, objects in ((b'commit', commits), (b'tag', tags)):
            for oid in objects:
                headers, separator, message = read_object(cat, oid, kind).partition(b'\n\n')
                if not separator:
                    raise RuntimeError('Invalid Git metadata in the upload candidate')
                if kind == b'commit' and any(line[7:] not in reachable for line in headers.splitlines()
                                             if line.startswith(b'parent ')):
                    raise RuntimeError('The reachable Git history is incomplete')
                # Do not scan inline signature bytes as prose.
                identities = b'\n'.join(line for line in headers.splitlines()
                                        if line.startswith((b'author ', b'committer ', b'tagger ', b'tag ')))
                if kind == b'tag':
                    message = message.partition(b'\n-----BEGIN PGP SIGNATURE-----')[0]
                marker = f'<{kind.decode("ascii")} {oid.decode("ascii")}>'
                problems.update((marker, problem) for problem in
                                matching(identities + b'\n' + message, patterns, deployment_details, prose_details,
                                         operational_details))
        entries = history_entries(commits, prior) if commits else ((row, False) for row in snapshot_entries(trees))
        for (path, mode, oid), historical in entries:
            name = path.decode('utf-8', 'surrogateescape')
            key = path, mode, oid, historical
            if key in checked:
                continue
            checked.add(key)
            if private_state(name):
                problems.add((name, 'private-state'))
                continue
            if mode == b'160000':
                problems.add((name, 'uninspected-gitlink'))
                continue
            if mode == b'120000':
                problems.add((name, 'symbolic-link'))
            data = read_object(cat, oid, b'blob')
            problems.update((name, kind) for kind in file_problems(name, data, historical=historical))
        cat.stdin.close()
        if cat.wait():
            raise RuntimeError('Cannot finish reading Git blobs from the upload candidate')
    return len(checked), problems


def check_checkout(staged):
    if staged:
        entries = git('diff', '--cached', '--name-only', '--no-renames', '--diff-filter=ACMRT', '-z')
        index = {}
        for entry in git('ls-files', '--stage', '-z').split(b'\0'):
            if entry:
                metadata, path = entry.split(b'\t', 1)
                mode, _, stage = metadata.split()
                if stage == b'0':
                    index[path] = mode
    else:
        entries = git('ls-files', '--cached', '--others', '--exclude-standard', '-z')
    names = set(entries.decode('utf-8', 'surrogateescape').split('\0')) - {''}
    problems = set()
    for name in names:
        path = root / name
        if private_state(name):
            problems.add((name, 'private-state'))
            continue
        if staged:
            mode = index.get(name.encode('utf-8', 'surrogateescape'))
            if mode == b'160000':
                problems.add((name, 'uninspected-gitlink'))
                continue
            if mode == b'120000':
                problems.add((name, 'symbolic-link'))
            data = git('show', ':' + name)
        elif not path.resolve().is_relative_to(root):
            problems.add((name, 'outside-checkout'))
            continue
        elif path.is_symlink():
            problems.add((name, 'symbolic-link'))
            continue
        elif path.is_file():
            data = path.read_bytes()
        else:
            continue
        problems.update((name, kind) for kind in file_problems(name, data))
    return len(names), problems


def check_files(names):
    problems = set()
    for name in names:
        path = Path(name)
        if path.is_symlink() or not path.is_file():
            raise RuntimeError('Expected a regular publication input file')
        problems.update((path.name, kind) for kind in file_problems(path.name, path.read_bytes()))
    return len(names), problems


def resolve_commit(ref):
    oid = git('rev-parse', '--verify', '--end-of-options', ref + '^{object}').strip()
    tags = []
    while git('cat-file', '-t', oid).strip() == b'tag':
        tags.append(oid)
        target = git('cat-file', 'tag', oid).split(b'\n', 1)[0]
        if not re.fullmatch(rb'object [0-9a-f]{40}(?:[0-9a-f]{24})?', target):
            raise RuntimeError('Invalid annotated tag target')
        oid = target.split()[1]
    commit = git('rev-parse', '--verify', '--end-of-options', oid + b'^{commit}').strip()
    return commit, tags


def history(ref):
    commit, tags = resolve_commit(ref)
    pairs = [row.split() for row in git('rev-list', '--format=%H %T', '--no-commit-header', commit).splitlines()]
    commits = [commit for commit, _ in pairs]
    trees = tuple(dict.fromkeys(tree for _, tree in pairs))
    return commits, trees, tags


def check_incremental(refs):
    """Cache only commit IDs after a clean scan. Rule changes invalidate the cache."""
    git_dir = Path(os.fsdecode(git('rev-parse', '--path-format=absolute', '--git-common-dir').rstrip(b'\n')))
    cache = git_dir / 'musiccore-publication'
    cache.mkdir(mode=0o700, exist_ok=True)
    record = cache / hashlib.sha256(scanner.read_bytes()).hexdigest()
    verified = set()
    if record.is_file():
        verified = {line for line in record.read_bytes().splitlines()
                    if re.fullmatch(rb'[0-9a-f]{40}(?:[0-9a-f]{24})?', line)}
    tips, tags, problems = set(), set(), set()
    for ref, name in refs:
        problems.update(('<ref name>', kind) for kind in sensitive_name(name))
        tip, annotations = resolve_commit(ref)
        tips.add(tip)
        tags.update(annotations)
    # Even a cached commit can become the tip of a new branch or tag. Check
    # its object IDs without re-reading file contents or exposing filenames.
    if any(retired(oid) for _, _, oid in snapshot_entries(tips)):
        problems.add(('<outgoing snapshot>', 'deployment-record'))
    commits = set(git('rev-list', *tips).splitlines()) if tips else set()
    pending = commits - verified
    prior = set()
    if pending:
        for boundary in prior_history:
            exists = subprocess.run(['git', 'cat-file', '-e', boundary], cwd=root, env=git_env,
                                    stdout=subprocess.DEVNULL, stderr=subprocess.DEVNULL)
            if exists.returncode == 0:
                prior.update(git('rev-list', boundary).splitlines())
    count, findings = check_trees((), pending, tags, verified=verified, prior=prior & pending)
    problems.update(findings)
    if not problems and pending:
        # Concurrent writes can only trigger another scan, never a false success.
        with tempfile.NamedTemporaryFile(dir=cache, delete=False) as output:
            output.write(b'\n'.join(sorted(verified | pending)) + b'\n')
        os.replace(output.name, record)
    return count, problems, dict(checkedCommits=len(pending), cachedCommits=len(commits & verified),
                                 checkedTags=len(tags), prePolicyCommits=len(prior & pending))


def push_refs(lines):
    for line in lines:
        local, oid, destination, remote_oid = line.rstrip(b'\n').split(b' ')
        if (not re.fullmatch(rb'[0-9a-f]{40}(?:[0-9a-f]{24})?', oid)
                or not re.fullmatch(rb'[0-9a-f]+', remote_oid) or len(oid) != len(remote_oid)):
            raise ValueError('Invalid Git push input')
        if oid.strip(b'0'):
            yield oid.decode('ascii'), os.fsdecode(destination)


def install_hooks():
    """Keep a reviewed, worktree-independent scanner in the local Git directory."""
    configured = subprocess.run(['git', 'config', '--get', 'core.hooksPath'], cwd=root, env=git_env,
                                stdout=subprocess.DEVNULL, stderr=subprocess.DEVNULL)
    if configured.returncode != 1:
        raise SystemExit('Custom Git hooks configuration found. Existing hooks were left untouched.')
    hooks = Path(os.fsdecode(git('rev-parse', '--path-format=absolute', '--git-common-dir').rstrip(b'\n'))) / 'hooks'
    if hooks.is_symlink():
        raise SystemExit('Cannot install in a linked hooks directory.')
    hooks.mkdir(mode=0o700, exist_ok=True)
    copy = hooks / 'musiccore-check-publication.py'
    receipt = hooks / 'musiccore-check-publication.sha256'
    data = scanner.read_bytes()
    wrappers = {
        hooks / name: ('#!/bin/sh\nexec python3 -I "$(dirname "$0")/musiccore-check-publication.py" '
                       + argument + '\n').encode()
        for name, argument in (('pre-commit', '--staged'), ('pre-merge-commit', '--staged'),
                               ('commit-msg', '--message "$1"'), ('pre-push', '--pre-push'))
    }
    if any(path.is_symlink() or (path.exists() and not path.is_file()) for path in (*wrappers, copy, receipt)):
        raise SystemExit('Unexpected hook path. Existing hooks were left untouched.')
    if any(path.exists() and path.read_bytes() != expected for path, expected in wrappers.items()):
        raise SystemExit('A hook is already in use. Existing hooks were left untouched.')
    if copy.exists() or receipt.exists():
        if (not copy.exists() or not receipt.exists()
                or receipt.read_bytes() != hashlib.sha256(copy.read_bytes()).hexdigest().encode()):
            raise SystemExit('The installed scanner has local edits. Existing hooks were left untouched.')
    files = {copy: data, receipt: hashlib.sha256(data).hexdigest().encode(), **wrappers}
    for path, content in files.items():
        with tempfile.NamedTemporaryFile(dir=hooks, delete=False) as target:
            target.write(content)
        os.chmod(target.name, 0o700 if path in wrappers else 0o600)
        os.replace(target.name, path)
    print(json.dumps({'installedHooks': sorted(path.name for path in wrappers)}))


def main():
    parser = argparse.ArgumentParser(description=__doc__)
    selection = parser.add_mutually_exclusive_group()
    selection.add_argument('--install-hooks', action='store_true', help='Install or refresh the local Git publication hooks')
    selection.add_argument('--staged', action='store_true', help='Inspect staged content instead of working files')
    selection.add_argument('--ref', help='Inspect a single immutable Git snapshot for archive or tree uploads')
    selection.add_argument('--history', help='Inspect a commit or tag, its reachable snapshots and Git metadata before pushing')
    selection.add_argument('--incremental', nargs='+', help='Inspect all uncached commits, changed files and tag annotations')
    selection.add_argument('--pre-push', action='store_true', help='Check the outgoing Git objects on standard input')
    selection.add_argument('--message', type=Path, help='Check the proposed commit message without printing it')
    selection.add_argument('--files', nargs='+', help='Inspect the exact standalone text or configuration inputs')
    selection.add_argument('--artifacts', nargs='+', help='Inspect product tar/zip archives, APKs, type 2 AppImages and NSIS installers (uses unsquashfs and 7zz or 7z for installers)')
    selection.add_argument('--source-artifacts', nargs='+', help='Compare release source archives with their Git export and authenticated CI digests')
    parser.add_argument('--source-tree', help='Immutable Git tree for --source-artifacts')
    parser.add_argument('--source-sha256', nargs='+', help='Authenticated CI digest of each --source-artifacts input, in input order')
    args = parser.parse_args()
    if args.source_artifacts and (not args.source_tree or not args.source_sha256
                                  or len(args.source_artifacts) != len(args.source_sha256)):
        parser.error('--source-artifacts requires --source-tree and one --source-sha256 per input')
    if not args.source_artifacts and (args.source_tree or args.source_sha256):
        parser.error('--source-tree and --source-sha256 require --source-artifacts')
    report = {}
    if args.install_hooks:
        install_hooks()
        return False
    if args.pre_push or args.incremental:
        if git('rev-parse', '--is-shallow-repository').strip() != b'false':
            parser.error('Publication requires a complete Git history')
        refs = push_refs(sys.stdin.buffer) if args.pre_push else ((ref, ref) for ref in args.incremental)
        count, problems, report = check_incremental(refs)
    elif args.message:
        count = 0
        problems = {('<commit message>', kind) for kind in
                    matching(args.message.read_bytes(), patterns, deployment_details, prose_details, operational_details)}
    elif args.history:
        if git('rev-parse', '--is-shallow-repository').strip() != b'false':
            parser.error('--history requires a complete Git history')
        commits, trees, tags = history(args.history)
        count, problems = check_trees(trees, commits, tags)
        problems.update(('<ref name>', kind) for kind in sensitive_name(args.history))
        report.update(checkedTrees=len(trees), checkedCommits=len(commits), checkedTags=len(tags))
    elif args.ref:
        tree = git('rev-parse', '--verify', '--end-of-options', args.ref + '^{tree}').decode('ascii').strip()
        count, problems = check_trees([tree])
    elif args.files:
        count, problems = check_files(args.files)
    elif args.artifacts:
        count, problems = check_artifacts(args.artifacts)
    elif args.source_artifacts:
        count, problems = check_source_artifacts(args.source_artifacts, args.source_sha256, args.source_tree)
    else:
        count, problems = check_checkout(args.staged)
    report['checkedFiles'] = count
    report['problems'] = [dict(path=report_path(name), kind=kind) for name, kind in sorted(problems)]
    print(json.dumps(report))
    return bool(problems)


if __name__ == '__main__':
    try:
        raise SystemExit(main())
    except (OSError, subprocess.CalledProcessError, RuntimeError, ValueError):
        raise SystemExit('Could not complete publication check. Check the local Git objects and input.') from None
