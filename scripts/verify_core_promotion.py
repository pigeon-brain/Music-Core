"""Verify a Linux Core promotion snapshot without changing the service."""
import argparse
import hashlib
import http.client
import ipaddress
import json
import os
from pathlib import Path, PurePosixPath
import re
import shlex
import ssl
import stat
import tarfile
import time
from urllib.parse import quote, urlsplit


JSON_LIMIT = 1024 * 1024
FILE_LIMIT = 4096
CONTROLLER_LIMIT = 512 * 1024 * 1024
BINARY_LIMIT = 256 * 1024 * 1024
HTTP_TYPES = {
    '.html': {'text/html'}, '.js': {'text/javascript', 'application/javascript'},
    '.css': {'text/css'}, '.png': {'image/png'}, '.svg': {'image/svg+xml'},
    '.txt': {'text/plain'}, '.json': {'application/json'}, '.woff2': {'font/woff2'},
}
ROOT_ROUTES = {'index.html': '/', 'connect.html': '/connect.html',
               'THIRD_PARTY_NOTICES.txt': '/THIRD_PARTY_NOTICES.txt', 'Unicode-LICENSE.txt': '/Unicode-LICENSE.txt'}


class VerificationError(ValueError):
    pass


def require(condition, code):
    if not condition:
        raise VerificationError(code)


def read_json(path, expected_hash=None, mismatch='expected_plan_digest_mismatch'):
    with os.fdopen(os.open(path, os.O_RDONLY | os.O_NOFOLLOW | os.O_NONBLOCK), 'rb') as stream:
        info = os.fstat(stream.fileno())
        require(stat.S_ISREG(info.st_mode) and info.st_size <= JSON_LIMIT, 'invalid_metadata_file')
        raw = stream.read(JSON_LIMIT + 1)
        require(file_stamp(info) == file_stamp(os.fstat(stream.fileno())), 'metadata_changed')
    require(len(raw) <= JSON_LIMIT, 'metadata_too_large')
    if expected_hash is not None:
        require(hashlib.sha256(raw).hexdigest() == expected_hash, mismatch)
    return json.loads(raw)


def checked_plan(plan):
    require(isinstance(plan, dict) and type(plan.get('schema_version')) is int
            and plan['schema_version'] in (1, 2), 'invalid_plan')
    keys = {'schema_version', 'old', 'new'}
    if plan['schema_version'] == 2:
        keys.add('legacy_old')
    require(plan.keys() == keys, 'invalid_plan')
    if 'legacy_old' in plan:
        legacy = plan['legacy_old']
        require(isinstance(legacy, dict) and legacy.keys() == {'archive_sha256', 'deployment_receipt_sha256'}
                and all(isinstance(value, str) and re.fullmatch(r'[0-9a-f]{64}', value)
                        for value in legacy.values()), 'invalid_legacy_proof')
    for side in ('old', 'new'):
        expected = plan[side]
        require(isinstance(expected, dict) and expected.keys() ==
                {'source_commit', 'source_tree', 'version', 'binary_sha256', 'controller_files'}, 'invalid_identity')
        for key, length in (('source_commit', 40), ('source_tree', 40), ('binary_sha256', 64)):
            require(isinstance(expected[key], str) and re.fullmatch(r'[0-9a-f]{%d}' % length, expected[key]),
                    'invalid_identity')
        require(isinstance(expected['version'], str) and re.fullmatch(r'[0-9]+\.[0-9]+\.[0-9]+', expected['version']),
                'invalid_version')
        rows = expected['controller_files']
        require(isinstance(rows, list) and 0 < len(rows) <= FILE_LIMIT, 'invalid_controller_inventory')
        seen = set()
        for row in rows:
            require(isinstance(row, dict) and row.keys() == {'path', 'bytes', 'sha256'}, 'invalid_controller_entry')
            name = row['path']
            require(isinstance(name, str) and name and not name.startswith('/') and '\\' not in name
                    and all(piece not in ('', '.', '..') for piece in name.split('/'))
                    and name not in seen, 'invalid_controller_path')
            require(type(row['bytes']) is int and 0 <= row['bytes'] <= CONTROLLER_LIMIT
                    and isinstance(row['sha256'], str) and re.fullmatch(r'[0-9a-f]{64}', row['sha256']),
                    'invalid_controller_entry')
            seen.add(name)
        require('index.html' in seen and sum(row['bytes'] for row in rows) <= CONTROLLER_LIMIT,
                'invalid_controller_inventory')
    return plan


def file_stamp(info):
    return info.st_dev, info.st_ino, info.st_size, info.st_mtime_ns, info.st_ctime_ns


def checked_hash(stream, limit):
    info = os.fstat(stream.fileno())
    require(stat.S_ISREG(info.st_mode) and 0 <= info.st_size <= limit, 'invalid_file')
    remaining = info.st_size
    digest = hashlib.sha256()
    while remaining:
        chunk = stream.read(min(remaining, 1024 * 1024))
        require(bool(chunk), 'file_changed')
        digest.update(chunk)
        remaining -= len(chunk)
    stamp = file_stamp(info)
    require(stamp == file_stamp(os.fstat(stream.fileno())), 'file_changed')
    return digest.hexdigest(), stamp


def controller_paths(root):
    require(root.is_dir() and not root.is_symlink(), 'invalid_controller_root')
    files = {}
    entries = 0
    for directory, subdirs, names in os.walk(root, onerror=raise_walk_error):
        entries += len(subdirs) + len(names)
        require(entries <= FILE_LIMIT, 'invalid_controller_inventory')
        for name in subdirs:
            require(stat.S_ISDIR((Path(directory)/name).lstat().st_mode), 'invalid_controller_file')
        for name in names:
            path = Path(directory)/name
            info = path.lstat()
            require(stat.S_ISREG(info.st_mode), 'invalid_controller_file')
            files[path.relative_to(root).as_posix()] = file_stamp(info)
    return files


def raise_walk_error(error):
    raise error


def verify_controller(root, rows):
    observed = controller_paths(root)
    expected = {row['path']: row for row in rows}
    require(observed.keys() == expected.keys(), 'controller_inventory_mismatch')
    for name, row in expected.items():
        require(observed[name][2] == row['bytes'], 'controller_file_mismatch')
        path = root.joinpath(*PurePosixPath(name).parts)
        with os.fdopen(os.open(path, os.O_RDONLY | os.O_NOFOLLOW | os.O_NONBLOCK), 'rb') as stream:
            digest, stamp = checked_hash(stream, row['bytes'])
        require(stamp == observed[name] and digest == row['sha256'], 'controller_file_mismatch')
    require(observed == controller_paths(root), 'controller_changed')
    canonical = json.dumps([expected[path] for path in sorted(expected)], sort_keys=True, separators=(',', ':'))
    return hashlib.sha256(canonical.encode()).hexdigest()


def process_starttime(proc):
    # The process name may contain spaces and right parentheses.
    fields = (proc/'stat').read_bytes().rsplit(b') ', 1)[1].split()
    return int(fields[19])


def controller_route(name):
    if name in ROOT_ROUTES:
        return ROOT_ROUTES[name]
    if not name.startswith('assets/'):
        return None
    require(all(re.fullmatch(r'[A-Za-z0-9_.-]+', part) and part not in ('.', '..')
                and not part.startswith('.') for part in name.split('/'))
            and PurePosixPath(name).suffix in HTTP_TYPES, 'invalid_public_controller_path')
    return '/' + quote(name, safe='/')


def http_connection(base):
    require(not any(char.isspace() or ord(char) < 32 for char in base)
            and not any(char in base for char in '\\?#'), 'invalid_http_origin')
    url = urlsplit(base)
    require(url.hostname and url.path in ('', '/') and url.username is None and url.password is None
            and '%' not in url.netloc, 'invalid_http_origin')
    if url.scheme == 'https':
        context = ssl.SSLContext(ssl.PROTOCOL_TLS_CLIENT)
        context.load_default_certs()
        return http.client.HTTPSConnection(url.hostname, url.port, timeout=5, context=context)
    require(url.scheme == 'http', 'invalid_http_origin')
    try:
        address = ipaddress.ip_address(url.hostname)
    except ValueError:
        raise VerificationError('invalid_http_origin') from None
    require(address.is_loopback, 'invalid_http_origin')
    return http.client.HTTPConnection(str(address), url.port, timeout=5)


def configured_bearer(path):
    with os.fdopen(os.open(path, os.O_RDONLY | os.O_NOFOLLOW | os.O_NONBLOCK), 'rb') as stream:
        info = os.fstat(stream.fileno())
        require(stat.S_ISREG(info.st_mode) and info.st_size <= 65536 and info.st_mode & 0o077 == 0,
                'invalid_credential_file')
        raw = stream.read(65537)
        require(len(raw) <= 65536 and file_stamp(info) == file_stamp(os.fstat(stream.fileno())),
                'invalid_credential_file')
    values = []
    for line in raw.decode('utf-8').splitlines():
        key, separator, value = line.partition('=')
        if separator and key.strip() == 'MUSIC_CORE_TOKEN':
            values.append(shlex.split(value, comments=False))
    require(len(values) == 1 and len(values[0]) == 1
            and re.fullmatch(r'[\x21-\x7e]{24,4096}', values[0][0]), 'invalid_credential_key')
    return values[0][0]


def http_body(connection, route, types, limit, deadline, bearer=None, expected=None):
    require(time.monotonic() < deadline, 'http_verification_timeout')
    headers = {'Accept-Encoding': 'identity', 'Cache-Control': 'no-cache'}
    if bearer is not None:
        headers['Authorization'] = 'Bearer ' + bearer
    connection.request('GET', route, headers=headers)
    with connection.getresponse() as response:
        require(response.status == 200, 'http_unexpected_status')
        require(response.headers.get_content_type() in types
                and len(response.headers.get_all('Content-Type', [])) == 1,
                'http_content_type_mismatch')
        require(response.getheader('Content-Encoding', 'identity').lower() == 'identity',
                'http_content_encoding_mismatch')
        declared_length = response.length
        require(declared_length is None or declared_length <= limit, 'http_body_too_large')
        body = bytearray()
        digest = hashlib.sha256()
        size = 0
        while True:
            require(time.monotonic() < deadline, 'http_verification_timeout')
            chunk = response.read1(min(65536, limit - size + 1))
            if not chunk:
                break
            size += len(chunk)
            require(size <= limit, 'http_body_too_large')
            if expected is None:
                body.extend(chunk)
            else:
                digest.update(chunk)
        require(declared_length is None or size == declared_length, 'http_body_length_mismatch')
        if expected is not None:
            require(size == limit and digest.hexdigest() == expected, 'http_controller_file_mismatch')
        return body


def verify_http(base, credential_file, rows):
    routes = [(controller_route(row['path']), row) for row in rows]
    connection = http_connection(base)
    deadline = time.monotonic() + 45
    try:
        json_types = {'application/json'}
        health = json.loads(http_body(connection, '/health', json_types, 32768, deadline))
        require(isinstance(health, dict) and health.get('status') == 'ok'
                and health.get('database') == 'postgresql' and health.get('mode') == 'standalone-migration'
                and health.get('python_fallback') is False, 'http_health_mismatch')
        if credential_file is not None:
            bearer = configured_bearer(credential_file)
            status = json.loads(http_body(connection, '/api/status', json_types, 1024 * 1024, deadline, bearer))
            require(isinstance(status, dict) and status.get('admin') is True and status.get('auth_mode') == 'token',
                    'http_authenticated_status_mismatch')
        for route, row in routes:
            if route is not None:
                http_body(connection, route, HTTP_TYPES[PurePosixPath(row['path']).suffix], row['bytes'],
                          deadline, expected=row['sha256'])
    finally:
        connection.close()
    return {'http_checked': True, 'http_controller_files': sum(route is not None for route, _ in routes),
            'http_auth_checked': credential_file is not None}


def verify_legacy_old(archive_path, receipt_path, pins, expected):
    record = read_json(receipt_path, pins['deployment_receipt_sha256'], 'legacy_receipt_digest_mismatch')
    require(isinstance(record, dict) and record.get('server_and_web_deployed') is True
            and record.get('runtime_sha256') == pins['archive_sha256']
            and all(record.get(key) == expected[key]
                    for key in ('source_commit', 'source_tree', 'version', 'binary_sha256')),
            'legacy_receipt_identity_mismatch')
    controller = {row['path']: row for row in expected['controller_files']}
    checked = set()
    build = None
    binary_verified = False
    seen = set()
    expanded_size = 0
    with os.fdopen(os.open(archive_path, os.O_RDONLY | os.O_NOFOLLOW | os.O_NONBLOCK), 'rb') as stream:
        digest, stamp = checked_hash(stream, CONTROLLER_LIMIT)
        require(digest == pins['archive_sha256'], 'legacy_archive_digest_mismatch')
        stream.seek(0)
        with tarfile.open(fileobj=stream, mode='r|gz') as archive:
            for member in archive:
                name = member.name
                expanded_size += member.size
                require(name not in seen and len(seen) < FILE_LIMIT and 0 <= expanded_size <= 2 * CONTROLLER_LIMIT,
                        'invalid_legacy_archive')
                seen.add(name)
                if name == 'BUILD.json':
                    require(member.isfile() and member.size <= JSON_LIMIT, 'invalid_legacy_archive')
                    build = json.load(archive.extractfile(member))
                elif name == 'bin/music-core-go':
                    require(member.isfile() and member.size <= BINARY_LIMIT, 'invalid_legacy_archive')
                    require(hashlib.file_digest(archive.extractfile(member), 'sha256').hexdigest()
                            == expected['binary_sha256'], 'legacy_archive_binary_mismatch')
                    binary_verified = True
                elif name.startswith('controller/') and not member.isdir():
                    relative = name.removeprefix('controller/')
                    row = controller.get(relative)
                    require(row and member.isfile() and member.size == row['bytes'], 'legacy_archive_controller_mismatch')
                    require(hashlib.file_digest(archive.extractfile(member), 'sha256').hexdigest() == row['sha256'],
                            'legacy_archive_controller_mismatch')
                    checked.add(relative)
        require(stamp == file_stamp(os.fstat(stream.fileno())), 'legacy_archive_changed')
    require(isinstance(build, dict) and build.get('source_tree') == expected['source_tree']
            and build.get('target') == 'linux/amd64' and 'source_commit' not in build and 'version' not in build
            and binary_verified and checked == controller.keys(), 'legacy_archive_identity_mismatch')
    return build


def verify_process_unchanged(proc, binary, starttime, stamp):
    require(process_starttime(proc) == starttime, 'process_changed')
    with (proc/'exe').open('rb') as current:
        require(file_stamp(os.fstat(current.fileno())) == stamp and file_stamp(binary.lstat()) == stamp,
                'running_executable_changed')
    require(process_starttime(proc) == starttime, 'process_changed')


def verify_running(pid, package, controller, expected, legacy_build=None, http_check=None):
    proc = Path('/proc')/str(pid)
    starttime = process_starttime(proc)
    binary = package/'bin/music-core-go'
    build_path = package/'BUILD.json'
    build = read_json(build_path)
    identity = {key: expected[key] for key in ('source_commit', 'source_tree', 'version')}
    if legacy_build is None:
        require(isinstance(build, dict) and all(build.get(key) == value for key, value in identity.items())
                and build.get('target') == 'linux/amd64', 'package_build_identity_mismatch')
    else:
        require(build == legacy_build, 'legacy_package_build_mismatch')
    with (proc/'exe').open('rb') as executable:
        digest, stamp = checked_hash(executable, BINARY_LIMIT)
        require(file_stamp(binary.lstat()) == stamp, 'running_executable_inode_mismatch')
        require(digest == expected['binary_sha256'], 'running_executable_digest_mismatch')
        controller_digest = verify_controller(controller, expected['controller_files'])
        require(read_json(build_path) == build, 'package_build_identity_changed')
        verify_process_unchanged(proc, binary, starttime, stamp)
        http_receipt = {}
        if http_check is not None:
            http_receipt = http_check()
            verify_process_unchanged(proc, binary, starttime, stamp)
    return {**identity, 'binary_sha256': digest, 'controller_inventory_sha256': controller_digest,
            'controller_files': len(expected['controller_files']), **http_receipt}


def main(argv=None):
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument('--stage', choices=('preflight', 'postflight'), required=True)
    parser.add_argument('--plan', type=Path, required=True)
    parser.add_argument('--expected-plan-sha256', required=True,
                        help='Plan digest obtained from the trusted build/deployment record')
    parser.add_argument('--pid', type=int, required=True)
    parser.add_argument('--package-root', type=Path, required=True)
    parser.add_argument('--controller-root', type=Path, required=True,
                        help='The active Controller directory from the service configuration')
    parser.add_argument('--legacy-old-archive', type=Path)
    parser.add_argument('--legacy-old-receipt', type=Path)
    parser.add_argument('--http-base-url', help='Postflight origin using HTTPS or a literal loopback HTTP address')
    parser.add_argument('--http-credential-file', type=Path, help='Restricted service environment file for optional API status check')
    args = parser.parse_args(argv)
    receipt = {'schema_version': 1, 'stage': args.stage, 'success': False, 'http_checked': False}
    try:
        require(args.pid > 0 and re.fullmatch(r'[0-9a-f]{64}', args.expected_plan_sha256),
                'invalid_verification_input')
        plan = checked_plan(read_json(args.plan, args.expected_plan_sha256))
        expected = plan['old' if args.stage == 'preflight' else 'new']
        receipt['plan_sha256'] = args.expected_plan_sha256
        legacy_build = None
        use_legacy = args.stage == 'preflight' and 'legacy_old' in plan
        require((args.legacy_old_archive is not None) == use_legacy
                and (args.legacy_old_receipt is not None) == use_legacy, 'legacy_proof_required_or_unexpected')
        if use_legacy:
            legacy_build = verify_legacy_old(args.legacy_old_archive, args.legacy_old_receipt, plan['legacy_old'], expected)
        require((args.http_base_url is None or args.stage == 'postflight')
                and (args.http_credential_file is None or args.http_base_url is not None), 'invalid_http_stage')
        http_check = None
        if args.http_base_url is not None:
            def http_check():
                return verify_http(args.http_base_url, args.http_credential_file, expected['controller_files'])
        receipt.update(verify_running(args.pid, args.package_root, args.controller_root, expected, legacy_build, http_check))
        receipt['identity_source'] = 'legacy_archive_and_deployment_receipt' if use_legacy else 'package_build'
        if use_legacy:
            receipt['legacy_proof'] = plan['legacy_old']
        receipt['success'] = True
    except VerificationError as error:
        receipt['failure'] = str(error)
    except (OSError, ValueError, IndexError, RecursionError, tarfile.TarError, EOFError, http.client.HTTPException):
        receipt['failure'] = 'unreadable_verification_input'
    print(json.dumps(receipt, sort_keys=True))
    return 0 if receipt['success'] else 1


if __name__ == '__main__':
    raise SystemExit(main())
