# Go 로컬 스캔의 남은 계약

원격 소스 등록·첫 스캔의 격리 검증 뒤 다음 이식 범위다. **로컬 스캐너 구현·운영 교체가 완료됐다는 문서가 아니다.** 현재 기본 owner는 Python 0.3.107이다.

## 실제 Python 경계

| 경계 | 보존할 동작 | 기존 Go에서 재사용할 것 |
|---|---|---|
| 루트·순회 | 시작/종료 mount·inode identity 확인, 정렬 DFS, symlink 제외. outage/기존 목록이 있는데 빈 순회이면 카탈로그를 게시하지 않는다. | Linux no-follow 파일 접근·root identity·정확한 mtime. directory traversal은 아직 없다. |
| metadata | `scanner.extract`의 11개 확장자, 원래 다중 raw 태그, UTF-8 MP4 freeform, ID3 날짜, 값당 8192문자, ReplayGain/MBID/ISRC와 기술 정보. 커버 payload는 raw에 넣지 않는다. | 기존 ID3/Ogg/MP4/APE 저수준 읽기·비트레이트 보정. 가사·커버 parser는 전체 metadata extractor가 아니다. |
| 변경·해시 | size/mtime 불변이면 읽기·해시 생략. 변경 파일만 추출→SHA-256→재stat. 읽는 중 파일 변경은 오류이며 seen에는 유지한다. | 검증한 FD·취소·원본 stat 경계. |
| staging·이동 | 디스크 staging 두 번 순회. 같은 경로가 먼저이며, 기존/new digest 양쪽이 각각 하나일 때만 이동으로 판정해 ID를 보존한다. | NDJSON 방식. 원격 100k/128MiB 제한을 로컬에 무조건 적용하지 않는다. |
| 게시·누락 | 파일 오류가 하나라도 있으면 모든 missing 판정 보류. 이미 missing인 행의 보고서 개수는 원격과 다르다. | pgx 원자 저장·catalog projection·재생 revision. |
| 아티스트·앨범 | local resolution context·기존 추론 제거·수동 보호·redirect, disc/edition/중복 정리·평점/커버 상태 이전. partial에는 아티스트 reconcile만 수행한다. | 원격 artist index 저장만 이식돼 있으며 전체 local reconcile은 아직 없다. |
| 작업·예열 | remote/local dispatch, 주기 예약 범위, scan settings, commit 뒤 artwork warmer. 현재 실제 파일 watcher는 없다. | durable SQL 작업 owner. 기본 주기 0을 유지한다. |

근거: `core/scanner.py`, `scan_staging.py`, `artists.py`, `album_groups.py`, `catalog_index.py`, `jobs.py`. 합성 재현 기준은 `tests/test_core.py`, `test_scan_staging.py`, `test_scanner_id3_dates.py`, `test_album_groups.py`, `test_artist_resolution.py`다.

## 태그 라이브러리 검토 결과

FFprobe만으로 기존 Mutagen을 대체하지 않는다. 기존 합성 비교에서 MP3/ALAC/Opus의 bitrate 차이가 확인됐고 원래 다중 raw 태그 전체도 제공하지 않는다. Desktop의 music-metadata는 이미 있지만 이를 서버 필수 Node 프로세스로 옮기는 것으로 Go/native 이식을 완료 처리하지 않는다.

Navidrome 고정 커밋의 실제 adapter·go.mod를 읽었다. 이름이 같은 upstream 최신판을 바로 넣으면 안 된다. Navidrome은 `go.senan.xyz/taglib v0.11.1`을 **deluan/go-taglib `1975cb12f59d86048b8d07d04f9d6b4c80623c31`**으로 대체한다. 이 포크의 OpenStream·파일명 힌트·형식별 RawTags가 검토 후보다. 실제 코드와 [해시](reference-review.ko.md#go-로컬-스캔-태그-추출-경계--2026-10-06)를 기록했으며 **아직 의존성을 설치하거나 extractor를 연결하지 않았다**.

그대로 사용할 수 없는 차이도 확인했다.

- raw ID3 TXXX에서 마지막 field만 반환하고 일반 text frame은 `toString()`을 사용한다. Mutagen의 다중 값 배열과 동일하지 않다.
- raw MP4 ByteVectorList는 빈 값이며 IntPair는 num/total로 분리한다. 기존 UTF-8 freeform·원문 raw 계약과 비교/보완해야 한다.
- properties의 duration은 정수 ms, bitrate는 kbps다. Mutagen 기반 duration/bitrate/null 기술 정보와 별도 비교한다.
- tag/property 내부 호출 오류를 nil map/빈 properties로 바꾸고 WASM 실행 context는 Background다. 원본 read/seek 오류를 별도로 추적하고 CPU 정체·취소·메모리·종료 경계는 격리 작업자에서 검증해야 한다.
- OpenStream의 새 module에는 filesystem mount가 없다. 부모가 no-follow로 연 파일 FD만 전달하는 경계에 맞는다. WASM/C++ 코드에는 readonly stream과 no-op 쓰기 동작이 있지만 실제 원본 SHA·파일 변경·취소를 확인해야 한다.

먼저 합성 파일 corpus로 raw/normalized/기술 정보의 차이를 계량하고, 필요한 형식별 보완과 작업자 수명·자원 경계를 정한다. 기존 파일을 쓰거나 태그 정보를 포기하는 빠른 대체로 완료 처리하지 않는다. 패키지 사용 시 LGPL-2.1 출처·라이선스·재빌드 자료도 배포 구성에 포함한다.
