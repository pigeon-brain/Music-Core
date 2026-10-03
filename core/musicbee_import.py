"""Read exported library documents in memory. Never open paths inside them."""
import base64
import csv
import io
import math
import plistlib
import re
from datetime import datetime, timedelta, timezone

MAX_BYTES = 16 * 1024 * 1024
MAX_ROWS = 50000
ALIASES = {
    'path': ['Location', 'File Path', '파일 경로', '경로', 'Path'],
    'folder': ['Folder', '폴더'], 'filename': ['Filename', 'File Name', '파일 이름'],
    'title': ['Name', 'Title', '제목', '곡 이름'],
    'favorite': ['Love', 'Loved', 'Favorite', 'Favourite', '좋아요', '사랑함'],
    'rating': ['Rating', '평점', '별점'],
    'count': ['Play Count', 'PlayCount', '재생 횟수'],
    'last': ['Play Date UTC', 'Last Played', '마지막 재생', '최근 재생'],
}


def header(value):
    return re.sub(r'[\s_<>-]', '', value).casefold()


def state_row(values, rating_scale, date_format, utc_offset):
    state, errors = {}, []
    for key in ('favorite', 'rating', 'count', 'last'):
        if key not in values:
            continue
        value = values[key]
        try:
            if key == 'favorite':
                token = str(value).strip().casefold()
                if token not in {'', '0', 'false', 'no', 'n', '아니오', '1', 'true', 'yes', 'y', '♥', '❤', '♥︎', '예', 'love', 'loved'}:
                    raise ValueError()
                state['favorite'] = token in {'1', 'true', 'yes', 'y', '♥', '❤', '♥︎', '예', 'love', 'loved'}
            elif key in {'rating', 'count'}:
                number = float(value or 0)
                if not math.isfinite(number) or number < 0:
                    raise ValueError()
                if key == 'rating':
                    if number > rating_scale:
                        raise ValueError()
                    state['rating'] = number * 5 / rating_scale
                else:
                    if not number.is_integer() or number > 2147483647:
                        raise ValueError()
                    state['imported_play_count'] = int(number)
            elif value:
                if isinstance(value, datetime):
                    date = value.replace(tzinfo=timezone.utc) if value.tzinfo is None else value
                else:
                    try:
                        date = datetime.fromisoformat(str(value).replace('Z', '+00:00'))
                    except ValueError:
                        patterns = {'dmy': '%d/%m/%Y %H:%M', 'mdy': '%m/%d/%Y %H:%M', 'ymd': '%Y-%m-%d %H:%M'}
                        date = datetime.strptime(str(value), patterns[date_format])
                    if date.tzinfo is None:
                        date = date.replace(tzinfo=timezone(timedelta(minutes=utc_offset)))
                if date > datetime.now(timezone.utc) + timedelta(minutes=5):
                    raise ValueError()
                state['imported_last_played'] = date.astimezone(timezone.utc).isoformat()
        except (ValueError, TypeError, OverflowError, KeyError):
            errors.append({'favorite': '좋아요', 'rating': '별점', 'count': '재생 횟수', 'last': '최근 재생 시각'}[key] + ' 형식 오류')
    return state, errors


def parse_musicbee(document):
    try:
        raw = base64.b64decode(document.content_base64, validate=True)
        if len(raw) > MAX_BYTES:
            raise ValueError('파일은 16MiB까지 지원합니다.')
        encoding = document.encoding
        if encoding == 'auto':
            encoding = 'utf-16' if raw.startswith((b'\xff\xfe', b'\xfe\xff')) else 'utf-8-sig'
        text = raw.decode('utf-8-sig' if encoding == 'utf-8' else encoding, errors='strict')
    except (UnicodeError, ValueError) as error:
        raise ValueError('파일을 읽을 수 없습니다. 크기(16MiB)와 문자 인코딩을 확인하세요.') from error
    if '\x00' in text:
        raise ValueError('MusicBee에서 내보낸 XML 또는 CSV 파일을 선택하세요. .mbl 파일은 지원하지 않습니다.')
    xml = text.lstrip().startswith('<') and not text.lstrip().startswith(('<File', '<파일', '<Folder'))
    if xml:
        # plistlib disables external entities; also reject declared entities/internal DTDs explicitly.
        if re.search(r'<!ENTITY|<!DOCTYPE[^>]*\[', text, re.I):
            raise ValueError('사용자 정의 XML 엔티티는 허용하지 않습니다.')
        try:
            text = re.sub(r'^\s*<\?xml[^?]*\?>', '', text)
            root = plistlib.loads(text.strip().encode('utf-8'), fmt=plistlib.FMT_XML)
            tracks = root.get('Tracks')
            if not isinstance(tracks, dict):
                raise ValueError()
            raw_rows = list(tracks.values())
        except Exception:
            raise ValueError('MusicBee의 iTunes 호환 XML 라이브러리 파일이 아닙니다.') from None
    else:
        try:
            delimiter = {'tab': '\t', 'comma': ',', 'semicolon': ';'}.get(document.delimiter)
            if delimiter is None:
                delimiter = csv.Sniffer().sniff(text[:65536], delimiters=',\t;').delimiter
            reader = csv.DictReader(io.StringIO(text), delimiter=delimiter)
            raw_rows = []
            for row in reader:
                if len(raw_rows) >= MAX_ROWS:
                    raise ValueError('한 번에 50,000곡까지 가져올 수 있습니다.')
                if None in row:
                    raise ValueError('CSV 열 수가 맞지 않습니다. 구분자를 확인하세요.')
                raw_rows.append(row)
        except csv.Error:
            raise ValueError('CSV 구분자를 선택하거나 XML로 다시 내보내세요.') from None
    if not raw_rows or len(raw_rows) > MAX_ROWS:
        raise ValueError('파일에는 1~50,000곡이 있어야 합니다.')
    aliases = {header(alias): key for key, names in ALIASES.items() for alias in names}
    rows, found = [], set()
    for i, raw_row in enumerate(raw_rows, 1):
        if not isinstance(raw_row, dict):
            raise ValueError('곡 정보 형식이 올바르지 않습니다.')
        values = {}
        for name, value in raw_row.items():
            key = aliases.get(header(str(name)))
            if key:
                if key in values:
                    raise ValueError('같은 의미의 열이 중복되어 있습니다: ' + key)
                values[key] = value
        found.update(set(values) & {'favorite', 'rating', 'count', 'last'})
        path = str(values.get('path') or '')
        if not path and values.get('folder') and values.get('filename'):
            path = str(values['folder']).rstrip('/\\') + '/' + str(values['filename'])
        state, errors = state_row(values, 100 if xml else document.rating_scale, document.date_format, document.utc_offset_minutes)
        if not path or len(path) > 4000:
            errors.append('파일 경로 없음 또는 너무 긴 경로')
        rows.append({'row': i, 'path': path[:4000], 'title': str(values.get('title') or '')[:500], 'values': state, 'errors': errors})
    if not found:
        raise ValueError('좋아요·평점·재생 횟수·최근 재생 열이 없습니다. 내보내기 항목을 확인하세요.')
    return rows, sorted(found), 'XML' if xml else 'CSV'
