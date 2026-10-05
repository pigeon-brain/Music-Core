# Go 로컬 스캔의 남은 계약

원격 소스 등록·첫 스캔의 격리 검증 뒤 다음 이식 범위다. **로컬 스캐너 구현·운영 교체가 완료됐다는 문서가 아니다.** 현재 기본 owner는 Python 0.3.107이다.

## 실제 Python 경계

| 경계 | 보존할 동작 | 기존 Go에서 재사용할 것 |
|---|---|---|
| 루트·순회 | 시작/종료 mount·inode identity 확인, 정렬 DFS, symlink 제외. outage/기존 목록이 있는데 빈 순회이면 카탈로그를 게시하지 않는다. | Linux no-follow 순회·root identity·정확한 mtime·읽기 전후 stat/경로 교체 검증을 합성 Linux에서 확인했다. 스캔 게시와는 아직 연결되지 않았다. |
| metadata | `scanner.extract`의 11개 확장자, 원래 다중 raw 태그, UTF-8 MP4 freeform, ID3 날짜, 값당 8192문자, ReplayGain/MBID/ISRC와 기술 정보. 커버 payload는 raw에 넣지 않는다. | 기존 ID3/Ogg/MP4/APE 저수준 읽기·비트레이트 보정. 가사·커버 parser는 전체 metadata extractor가 아니다. |
| 변경·해시 | size/mtime 불변이면 읽기·해시 생략. 변경 파일만 추출→SHA-256→재stat. 읽는 중 파일 변경은 오류이며 seen에는 유지한다. | 검증한 FD·취소·원본 stat 경계. |
| staging·이동 | 디스크 staging 두 번 순회. 같은 경로가 먼저이며, 기존/new digest 양쪽이 각각 하나일 때만 이동으로 판정해 ID를 보존한다. | NDJSON 방식. 원격 100k/128MiB 제한을 로컬에 무조건 적용하지 않는다. |
| 게시·누락 | 파일 오류가 하나라도 있으면 모든 missing 판정 보류. 이미 missing인 행의 보고서 개수는 원격과 다르다. | pgx 원자 저장·catalog projection·재생 revision. |
| 아티스트·앨범 | local resolution context·기존 추론 제거·수동 보호·redirect, disc/edition/중복 정리·평점/커버 상태 이전. partial에는 아티스트 reconcile만 수행한다. | 원격 artist index 저장만 이식돼 있으며 전체 local reconcile은 아직 없다. |
| 작업·예열 | remote/local dispatch, 주기 예약 범위, scan settings, commit 뒤 artwork warmer. 현재 실제 파일 watcher는 없다. | durable SQL 작업 owner. 기본 주기 0을 유지한다. |

근거: `core/scanner.py`, `scan_staging.py`, `artists.py`, `album_groups.py`, `catalog_index.py`, `jobs.py`. 합성 재현 기준은 `tests/test_core.py`, `test_scan_staging.py`, `test_scanner_id3_dates.py`, `test_album_groups.py`, `test_artist_resolution.py`다.

## 태그 라이브러리 검토 결과

FFprobe만으로 기존 Mutagen을 대체하지 않는다. 기존 합성 비교에서 MP3/ALAC/Opus의 bitrate 차이가 확인됐고 원래 다중 raw 태그 전체도 제공하지 않는다. Desktop의 music-metadata는 이미 있지만 이를 서버 필수 Node 프로세스로 옮기는 것으로 Go/native 이식을 완료 처리하지 않는다.

Navidrome 고정 커밋의 실제 adapter·go.mod를 읽었다. 이름이 같은 upstream 최신판을 바로 넣으면 안 된다. Navidrome은 `go.senan.xyz/taglib v0.11.1`을 **deluan/go-taglib `1975cb12f59d86048b8d07d04f9d6b4c80623c31`**으로 대체한다. 이 포크의 OpenStream·파일명 힌트·형식별 RawTags가 검토 후보다. 실제 코드와 [해시](reference-review.ko.md#go-로컬-스캔-태그-추출-경계--2026-10-06)를 기록했다. **별도 개발용 `integration/taglib_probe` 모듈에만 설치해 합성 비교했다. 운영 Go 의존성과 extractor에는 연결하지 않았다.**

그대로 사용할 수 없는 차이도 확인했다.

- raw ID3 TXXX에서 마지막 field만 반환하고 일반 text frame은 `toString()`을 사용한다. Mutagen의 다중 값 배열과 동일하지 않다.
- raw MP4 ByteVectorList는 빈 값이며 IntPair는 num/total로 분리한다. 기존 UTF-8 freeform·원문 raw 계약과 비교/보완해야 한다.
- properties의 duration은 정수 ms, bitrate는 kbps다. Mutagen 기반 duration/bitrate/null 기술 정보와 별도 비교한다.
- tag/property 내부 호출 오류를 nil map/빈 properties로 바꾸고 WASM 실행 context는 Background다. 원본 read/seek 오류를 별도로 추적하고 CPU 정체·취소·메모리·종료 경계는 격리 작업자에서 검증해야 한다.
- OpenStream의 새 module에는 filesystem mount가 없다. 부모가 no-follow로 연 파일 FD만 전달하는 경계에 맞는다. WASM/C++ 코드에는 readonly stream과 no-op 쓰기 동작이 있지만 실제 원본 SHA·파일 변경·취소를 확인해야 한다.

먼저 합성 파일 corpus로 raw/normalized/기술 정보의 차이를 계량하고, 필요한 형식별 보완과 작업자 수명·자원 경계를 정한다. 기존 파일을 쓰거나 태그 정보를 포기하는 빠른 대체로 완료 처리하지 않는다. 패키지 사용 시 LGPL-2.1 출처·라이선스·재빌드 자료도 배포 구성에 포함한다.

## 파일 순회·해시 구현 검증 — 2026-10-06

`scan_local_path_linux.go`는 디렉터리 FD와 O_PATH/O_NOFOLLOW로 항목을 먼저 분류한다. 일반 파일만 `/proc/self/fd`로 읽기 전용으로 열고 callback이 끝나면 닫는다. procfs가 없으면 중단하며 경로 재열기로 우회하지 않는다. 루트·부모 디렉터리·파일 교체, 취소와 callback 오류는 실패로 반환한다. 루트 자체 symlink는 기존처럼 허용하되 재지정은 거절하고 루트 아래 symlink는 모두 제외한다. 음원 확장자를 가진 FIFO/장치는 읽지 않고 순회를 실패시킨다. Python의 FIFO 정체 가능성보다 강화한 경계다.

`scan_local_file.go`는 64KiB 버퍼로 SHA-256을 계산하고 읽기 전후 size/mtime과 취소를 검사한다. 정렬된 파일부터 처리한 뒤 정렬된 하위 디렉터리로 내려간다. 파일 descriptor를 callback 밖으로 보관할 수 없다. 파일 시스템의 스냅샷은 아니며 bind mount나 복구된 동일 stat의 쓰기까지 방지한다고 주장하지 않는다.

운영 DB·음악·서비스를 건드리지 않는 실제 Linux 합성 실행에서 일반 서비스 계정 **PASS 40, FAIL 0, SKIP 1**을 확인했다. SKIP은 CAP_MKNOD가 없는 합성 장치 검사이며 해당 검사만 별도 root 실행으로 **PASS 1, FAIL 0, SKIP 0**을 확인했다. 개수에는 하위 사례와 기존 원본 접근 검사가 포함된다. 반복 순회 20회 후 FD 누수, 링크·교체·FIFO·읽기 전용·취소를 확인했다. 임시 Linux 프로세스 0과 작업 폴더 삭제도 확인했다. [정제한 실행 증거](performance/Go-local-scan-foundation-2026-10-06.json).

Linux 외 구현은 unsupported다. 로컬 작업 dispatch·변경 비교·이동·누락·앨범/아티스트 reconcile·게시가 남아 있다. 루트 identity의 파일별 재검증 비용과 큰 디렉터리 메모리도 실제 스캐너 연결 뒤 같은 조건으로 측정해야 한다. 이 검사는 속도/RSS/USS 개선을 측정한 것이 아니다.

## 실제 Mutagen/TagLib 합성 비교 — 2026-10-06

실제 `core.scanner.extract`를 읽는 생성기와 28행 manifest를 추가했다. 정상 음원 25개/10개 형식, 손상 MP3·빈 MP4 2개, APE 1개 미검증이다. APE는 현재 FFmpeg에 encoder가 없으므로 정상 시험에 포함하지 않는다. 다중 ARTIST/ARTISTS·ID3 날짜·MP4 freeform·track/disc pair·MBID·ReplayGain·8192문자 경계·작은 embedded cover를 포함한다. 재생성한 manifest와 원본 SHA가 동일했고 TagLib 읽기 전후 27개 SHA 모두 보존됐다.

| 확인 항목 | 현재 Mutagen 결과 | 보완 전 TagLib 포크 결과 |
|---|---|---|
| raw 전체 일치 | 비교 기준 | 0/25. 키 대소문자만 통일해도 6/25이며 다중 값·freeform 등의 실제 차이가 남음 |
| MP3 bitrate | 128000 bits/s | 134 kbps. 단위 환산만으로 동일하지 않음 |
| Ogg Vorbis bitrate | 128000 bits/s | 221 kbps. 계산 의미 차이를 확인해야 함 |
| FLAC bitrate | 802896 bits/s | 803 kbps. 정수 반올림 차이 |
| ALAC bitrate | 1536000 bits/s | 1536 kbps. 단위 환산 시 이 사례는 일치 |
| Opus sample rate | null | 48000 Hz |
| MP4 track/disc pair | 현재 정규화 값 null | num/total 태그 제공 |
| WavPack raw 텍스트 | 현재 빈 map | 실제 텍스트 제공 |
| Ogg/Opus cover | 현재 false | 이미지 존재를 반환 |
| 손상 MP3 | 오류 | open 성공·0 길이/채널/샘플레이트. 호출 오류 은폐와 유효성 검증 보완 필요 |
| 빈 MP4 | 오류 | open 실패 |

위 값은 짧은 합성 음원의 관측이다. 변환 속도나 실제 라이브러리 정확도 측정으로 확대하지 않는다. 현재 Python의 누락도 그대로 재현했으며, 그 버그를 유지해야 한다는 뜻은 아니다. 수정할 metadata 필드는 수동 수정·기존 ID/상태를 보존하는 이식 계약과 함께 결정한다. 원문 값 보존·기술 정보·손상 입력·격리 작업자 자원 제한을 보완하기 전에는 운영으로 채택하지 않는다.

[형식별 정제한 비교 JSON](performance/Go-local-metadata-parity-2026-10-06.json), [재현 절차](../server-go/integration/taglib_probe/README.md). 커밋 `918ae9c`의 GitHub 게시·원격 일치, Windows 실행 프로세스, WSL, Linux 테스트 실행파일과 합성 음원의 SHA를 확인한 뒤 로컬 산출물 31개 **58.00MiB**를 삭제했다. 합성 음원 디렉터리·Go 테스트/TagLib 실행파일·일회성 검증 스크립트가 대상이며 정리 스크립트도 사용 후 삭제했다. manifest·비교 원자료·측정 기록·재현 소스·개발 의존성은 보존했다. 현재 설치본 0.3.107의 표준 정리 검사에서도 추가 삭제 대상과 오류는 0이다. [정리 기록](performance/Go-local-scan-cleanup-2026-10-06.json).

## 원래 다중 raw 텍스트 보완 — 2026-10-06

TagLib bridge를 그대로 저장하면 사라지는 값을 보완하기 위해 기존 bounded
lyrics/artwork ReaderAt·ID3 인코딩/압축·Ogg packet 경계를 재사용했다.
새 `scan_local_raw*.go`는 검증된 읽기 전용 FD에서 ID3/FLAC/Vorbis/Opus/
MP4/WAV/AIFF/APEv2 텍스트를 읽는다. 새 production 의존성은 추가하지 않았다.
기술 정보 추출과 스캔 작업·DB 저장은 연결되지 않은 상태다.

| 경계 | 구현과 검증 |
|---|---|
| 다중 값 | TPE1/TXXX/COMM/USLT/USER, ID3v1 보완과 v2 우선, 날짜·장르, MP4 UTF-8 freeform·signed 정수·bool, Vorbis 순서, APE의 마지막 대소문자 key와 다중 문자열 |
| 원본·취소 | 읽기 전후 size/mtime, caller seek 위치와 SHA 불변, 취소·닫힌 FD·IO 실패 전달. 경로 검증은 앞서 구현한 순회가 소유 |
| 그림·오디오 | APIC/covr/FLAC 그림 블록·Vorbis base64·APE binary 그림과 MP4 mdat를 건너뜀. 3MiB 그림 뒤의 텍스트, 32MiB MP4 payload를 작은 읽기 예산으로 검증. 그림 존재 표시이며 내부 이미지 유효성 검사는 별도 |
| 자원 | 단일 metadata read 2MiB·누적 read 16MiB, 값 65,536개, retained text/구조 계정 4MiB. 값은 8192 Unicode 문자로 자르고 큰 원래 문자열 backing을 붙잡지 않도록 복사. 제한 초과는 오류이며 부분 값을 성공으로 저장하지 않음. 프로세스 RSS 상한이나 성능 측정이 아님 |

기존 Mutagen oracle의 모든 필드와 파일 SHA가 유지되는지 확인한 뒤
`corrected_raw`와 `corrected_has_embedded_art`를 별도로 추가했다.
APETextValue는 실제 Mutagen 배열을 순회해 기대값을 얻으며 Go 테스트에
아티스트 이름이나 태그 값을 하드코딩하지 않는다.

정상 **25개/10개 형식의 전체 raw**가 corrected oracle과 일치했다.
그중 22개는 기존 Python raw와도 그대로 일치하며 WavPack 3개는 기존에
누락된 텍스트를 복구했다. Ogg·Opus·WavPack의 각 covered 사례는 기존의
false를 그림 존재 true로 보완했다. 손상 MP3·빈 MP4를 거절하고 **27개
모두 읽기 전후 SHA와 caller seek 불변**을 확인했다. APE codec 파일은
인코더 부재로 미검증이며 APE 태그의 합성 단위 검사는 별도로 수행했다.

Windows와 실제 Linux 서비스 계정 각각 **PASS 67, FAIL 0, SKIP 0**이며
개수에는 하위 사례가 포함된다. `go vet`·Linux build도 통과했다.
Linux 임시 프로세스 0과 작업 폴더 삭제를 확인했다.
[정제한 결과·소스 해시](performance/Go-local-raw-metadata-2026-10-06.json).

지원 밖의 ID3 revision/암호화/모호한 v2.4 정수 frame size/Unicode 숫자
날짜·장르/큰 정수 날짜/복수 TORY, 특수 APE Lyrics3 footer는 명시적인
오류로 반환한다. ID3 v2.2/3의 whole-tag unsync는 그림을 포함한 body를
읽어야 하므로 단일 읽기 제한이 적용된다. 손상 구조는 Mutagen보다
엄격하게 거절할 수 있다. 이 경우 실제 scanner에서는 seen을 유지하고
오류를 보고해야 하며 누락 판정을 실행하면 안 된다. 정상 음원 25개
통과가 모든 파일 형식·metadata extractor 완료를 증명하지 않는다.

다음은 bounded 기술 정보 추출·TagLib 오류 은폐/취소/worker 수명 보완,
형식별 bitrate/duration 보정과 정규화 후 로컬 스캔의 staging·이동·누락·
아티스트/앨범 reconcile·원자 게시를 연결하는 작업이다. 성능과 운영
교체가 확인되기 전 버전을 0.4.0으로 변경하지 않는다.

검증 코드·oracle·결과를 `edb73b4`로 GitHub에 게시하고 원격 커밋 일치를
확인했다. Windows 프로세스·실행 중 WSL 1개에서 exe/cwd/fd/maps/cmdline
사용 여부, Linux 실행파일·합성 파일 SHA와 삭제 경로를 검사한 뒤
실행파일·합성 음원·일회성 검증 스크립트 **29개/48.45MiB**를 삭제했다.
정리 스크립트도 종료 후 제거했다. 원자료와 재현 소스는 보존했다.
현재 0.3.107 설치본의 표준 정리 추가 대상과 오류는 0이다.
[정리 기록](performance/Go-local-raw-cleanup-2026-10-06.json).
