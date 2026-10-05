"""Compare saved synthetic Mutagen and TagLib observations; no audio is opened.

This describes an unadapted library, not production extractor compatibility.
"""
import argparse
from collections import Counter
import json
from pathlib import Path


def folded(raw):
    result = {}
    for key, values in (raw or {}).items():
        result.setdefault(key.casefold(), []).extend(values)
    return result


def compare(fixture, observations):
    expected = [case for case in fixture['cases'] if case['filename']]
    names = [item['filename'] for item in observations]
    if len(set(names)) != len(names) or set(names) != {case['filename'] for case in expected}:
        raise ValueError('synthetic observations must contain each available case exactly once')
    by_name = {item['filename']: item for item in observations}
    rows = []
    for case in expected:
        native = by_name[case['filename']]
        original, actual = case.get('raw') or {}, native.get('raw') or {}
        technical = case.get('tags') or {}
        keys = set(original) | set(actual)
        rows.append({
            'name': case['name'], 'format': case['format'], 'filename': case['filename'],
            'oracle_status': case['status'], 'native_error': native.get('error'),
            'original_sha256_preserved': native['before_sha256'] == native['after_sha256'] == case['sha256'],
            'raw_equal': original == actual,
            'raw_equal_after_key_casefold': folded(original) == folded(actual),
            'raw_differing_keys': sorted(key for key in keys if original.get(key) != actual.get(key)),
            'properties': native['properties'],
            'oracle_technical': {key: technical.get(key) for key in (
                'duration', 'bitrate', 'bit_depth', 'channels', 'sample_rate', 'has_embedded_art')},
        })
    normal = [row for row in rows if row['oracle_status'] == 'ok']
    return {
        'schema_version': 1, 'scope': 'synthetic unadapted TagLib observations; not a performance measurement',
        'cases_total': len(fixture['cases']), 'files_observed': len(rows),
        'normal_files': len(normal), 'normal_formats': sorted({row['format'] for row in normal}),
        'unavailable_formats': sorted({case['format'] for case in fixture['cases'] if case['status'] == 'unavailable'}),
        'oracle_status_counts': dict(Counter(case['status'] for case in fixture['cases'])),
        'original_sha256_preserved': all(row['original_sha256_preserved'] for row in rows),
        'normal_raw_equal': sum(row['raw_equal'] for row in normal),
        'normal_raw_equal_after_key_casefold': sum(row['raw_equal_after_key_casefold'] for row in normal),
        'native_error_count': sum(bool(row['native_error']) for row in rows),
        'oracle_errors_accepted_by_native': [row['filename'] for row in rows
                                              if row['oracle_status'] == 'error' and not row['native_error']],
        'cases': rows,
    }


if __name__ == '__main__':
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument('--fixture', type=Path, required=True)
    parser.add_argument('--observations', type=Path, required=True)
    parser.add_argument('--output', type=Path, required=True)
    args = parser.parse_args()
    result = compare(json.loads(args.fixture.read_text(encoding='utf-8')),
                     json.loads(args.observations.read_text(encoding='utf-8')))
    args.output.write_text(json.dumps(result, ensure_ascii=False, indent=2) + '\n', encoding='utf-8')
    print(json.dumps({key: value for key, value in result.items() if key != 'cases'}, ensure_ascii=False))
