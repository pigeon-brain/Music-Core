# 독립 Go 서버 통합 후보

## 기존 Navidrome 연결 API — 2026-10-07

독립 Go 서버가 관리자 전용 `/api/providers/navidrome/probe`, `/sync`,
`/playlists`, `/playlists/{external_id}/copy`를 처리한다. 기존
`NAVIDROME_URL`, `NAVIDROME_USER`, `NAVIDROME_PASSWORD`,
`NAVIDROME_MUSIC_ROOT`를 사용하며 등록된 저장소·새 가져오기 미리보기 API도
유지한다. Python pilot에서는 원래 listener의 설정·인증에 맡긴다.

동기화는 `navidrome-primary` 매핑과 사용자별 provider state만 저장한다.
평가·재생 횟수의 큰 JSON 정수, null/누락 차이를 그대로 보존하고 Core의
직접 설정한 선호·자체 청취 기록은 바꾸지 않는다. NFC·대소문자 구분과
명시 원본 음악 루트의 정확한 하위 경로 조건을 유지한다. 중복 경로/같은
파일의 상태가 충돌하면 보류한다. `verify_duplicate_paths=true`에서는
사용 가능한 유일 후보의 크기·SHA256이 모든 별칭 원본과 일치해야 매핑한다.
원본은 스트리밍 해시에만 반영하며 파일로 저장하지 않는다.

POST 인증은 salt+MD5를 본문에만 넣고 리디렉션을 거부한다. 허용 요청은
ping/search3/getPlaylists/getPlaylist/download이며 외부 쓰기는 없다.
download에 `format=raw`를 명시해 Navidrome의 자동 다운로드 변환이 증거를
바꾸지 않게 한다. 이는 기존 Python의 암묵적 기본값을 명확히 한 차이다.
XML/JSON, 크기·해시 불일치는 증거로 인정하지 않는다.

외부 I/O 중 DB 연결을 반환한다. 검색/원본 검증 전체가 끝나면 관리자와
파일·매핑 스냅샷을 다시 확인하고 한 transaction으로 저장한다. 변경된
스냅샷은 409, 실패/반복 페이지·저장 실패는 전체 rollback이다.
새 state-import apply와 같은 사용자/instance fence를 공유한다. 목록 복사는
원본 순서·중복을 가진 Core STATIC 목록을 만들며 미연결 곡은 409로 보류한다.

무제한 메모리/시간에는 한도를 추가했다. 응답 8MiB, 검색 JSON+항목 계수
32MiB, 파일·매핑 스냅샷 계수 64MiB이고 전체 RSS 상한은 아니다. 검색/파일/
매핑은 각각 최대 100만 항목, 전체 요청 10분, 원본 한 건 60초·읽기 정지
5초다. 초과는 부분 저장 없는 실패다. 잘못된 ID/응답과 200자를 넘는 복사
목록 이름도 실패한다. 실제 계정·운영 데이터로 이 한도를 측정한 것은 아니다.

실제 Python `sync_state` 결과 24건과 path helper 23건을 Go와 대조했다.
모호한 중복 후보 분기는 in-memory fixture에서만 path unique constraint를
제거해 실행했다. 실제 PostgreSQL/HTTP에서 권한·사용자 상태 분리, 큰 정수,
순서/중복 복사·새 서버 재조회, 원본 별칭, 반복/실패 페이지, 단일 DB 연결
반환, 응답 중 파일·매핑 변경의 409와 강제 저장 실패 rollback을 확인했다.
chunked 원본의 짧음/초과/다른 해시·XML/JSON·리디렉션·취소도 검사했다.
`go test -race`, build/vet 통과. 독립 CLI 합성 음악 통합은 38개 확인을
통과했고 가져온 값·목록의 재시작 보존을 포함한다. 실제 Navidrome 계정·
운영 환경  교체 검증은 아니다. 운영은 Python 0.3.107이며 전체 목표는 진행 중이다.

2026-10-06. 운영 버전은 Python 0.3.107이다. 이번 소스 게시물은 Linux의
`-standalone` 통합 후보이며 Go 운영 교체·0.4.0 출시 완료를 뜻하지 않는다.

## 연결한 흐름

독립 CLI가 PostgreSQL, 스캔 작업 owner, 로컬 metadata worker, 카탈로그,
미디어·평가·공유 재생 세션과 빌드된 React Controller를 직접 연결한다.
Python HTTP fallback을 생성하지 않으며 미이식 API는 명시적으로 실패한다.

로컬 metadata worker는 검증한 읽기 전용 FD를 Unix socket으로 받고
고정 TagLib WASM을 Wazero에서 실행한다. 형식별 technical metadata 보정과
raw 태그 정규화, 파일 이동/누락/재등장, 아티스트·앨범 재조정과 DB 원자
게시를 같은 스캔 흐름에서 실행한다. 기본 pilot 실행 방식도 유지한다.

첫 통합 실행에서 발견한 로컬 앨범 family-key 인코딩 오류를 수정했다.
정렬한 `[]string`을 JSON 경계의 `[]any`로 변환해 첫 스캔의
`unsupported saved document value` 실패를 해결했다.

앨범 평가 쓰기는 canonical release 해석 전에 라이브러리 공유 잠금을
획득한다. 스캔 redirect 게시를 기다린 뒤 새 canonical release에 쓴다.
실제 PostgreSQL lock wait를 관측하는 회귀 검사는 원본 코드에서 실패하고
수정본에서 통과했다.

## 이번에 실제 확인한 범위

새 `musiccore_go_probe_*` DB에 기존 Alembic head 스키마를 적용하고 실제 Go
CLI를 실행했다. 운영 DB·실제 음악·운영 자격 증명은 사용하지 않았다.

- Go build/vet, metadata FD worker(정상 25개·손상 2개), standalone owner
  중복 방지·종료·재시작, 앨범 평가 경합 검사 통과.
- 로컬 폴더 등록 → durable scan → metadata/artist/album/catalog DB 저장 →
  HTTP 카탈로그 조회 → 재생 ticket → 전체 원본 SHA와 Range 바이트 일치.
- 곡·앨범 평가, 파일 이동 후 곡 ID·평가 유지, 손상 파일 partial scan의
  missing 보류, 정상 scan의 missing 판정, 재등장 후 available·평가 복구.
- loopback Subsonic 공급자에 인증한 원격 저장소 등록 → 자동 scan → DB 저장
  → 원격 ticket·stream·Range → 재스캔 ID·평가 보존 → 빈 원격 snapshot의
  missing 판정 → 재등장 복구.
- 로컬·원격 곡을 함께 담은 공유 세션·큐와 저장소·평가를 CLI 재시작 후 조회.
- Controller build 통과. 실제 브라우저에서 토큰 접속, 홈·모든 곡·검색·저장소
  화면 및 FLAC 로딩을 확인했다. 별도 15초 합성 WAV의 HTML audio는
  readyState 4, error 없음, 재생 중 currentTime 0.224 → 5.631초로 증가했다.
  일시정지 UI와 상태도 확인했다. 실제 스피커 청취나 장시간·휴대폰 시험은 아니다.

환경: Go 1.27.1 / PostgreSQL 18.6 / Python 3.14.4 / Node 22.22.1.
샌드박스가 Unix socket/로컬 IPC를 막는 경우 해당 테스트 실행 권한이 필요하다.

## 재현

`server-go/integration/standalone_http_probe.py`는 표준 Python 라이브러리만
사용하며 VM 경로가 하드코딩되어 있지 않다. 합성 음원 생성은 기존
`local_metadata_fixture.py`를 사용한다. 먼저 폐기용 DB를 만들고 기존
스키마를 초기화한다. 새 빈 스키마는 `music-core-go -initialize-database`로
Python 없이 만든다. 기존 DB는 지원 revision을 확인하고 데이터는 바꾸지 않는다.
기존 알려진 revision의 명시적 업그레이드는 아래 Go 유지보수 명령을 사용한다.
알 수 없는 revision과 수정된 스키마는 기존 migration 도구로 확인해야 한다.

```sh
cd server-go
go build -o ../output/music-core-go .
cd ..
MUSIC_DATABASE_URL="$MUSICCORE_DISPOSABLE_DATABASE_URL" output/music-core-go -initialize-database
python server-go/integration/standalone_http_probe.py \
  --binary output/music-core-go \
  --database-url "$MUSICCORE_DISPOSABLE_DATABASE_URL" \
  --controller-dir controller/dist \
  --corpus output/local-metadata-corpus-worker/synthetic-album \
  --evidence-dir output/standalone-integration-new
```

DB 이름은 `musiccore_go_probe_`로 시작해야 한다. 증거 폴더가 이미 있으면
실행을 거부한다. fixture와 CLI는 loopback에만 bind하며 종료 시 둘 다 닫는다.
증거에는 합성 라이브러리·응답·로그만 남고 인증 본문·토큰·ticket URL을
기록하지 않는다. DB와 증거 폴더는 호출자가 소유한 검증 자료로 보존한다.

## 운영 교체 전 남은 조건

- Controller가 사용하는 나머지 미이식 API와 background owner,
  외부 provider 동기화·표준 OpenSubsonic와 M3U 이관 계약의 통합 검증.
- 빈 로컬 루트/연결 상실, 수동 재조정 충돌·다중 판본·identity/evidence 사례.
- FFmpeg 변환·커버, 권한·DB 복구·동일 조건 HTTP/CPU/USS/RSS 비교,
  OS별 설치·업그레이드 패키징과 Windows/Linux/Android 어댑터 검증.
- embedded library의 complete corresponding source, 고정 TagLib submodule,
  license·rebuild 자료를 배포물에 포함. [TagLib 출처/조건](../server-go/internal/metadatalib/UPSTREAM.md).
- 운영 교체·롤백과 필요한 실검증 완료 후에만 0.4.0. 보류한 휴대폰·차량·
  전체 제품 목표는 계속 미완료다.8시간 장기 검증은2026-10-07 사용자 지시로 취소됐다.

## Go DB 초기화 연결

`-initialize-database`는 별도 명시적 작업이며 HTTP·worker·Controller와
Core 토큰 없이 실행하고 종료한다. 실행 중인 Go owner와 같은 advisory lock을
사용한다. 비어 있지 않은 미확인 스키마나 알 수 없는 revision에는 DDL을 실행하지
않는다. DDL 42테이블·인덱스·FK와 기존 Alembic revision marker는 단일 transaction에
저장한다. 시작할 때 자동으로 스키마를 변경하지 않는다.

지원 snapshot은 기존 `migrations/versions`의 head `c81925a30f62`를 새 폐기용
PostgreSQL에 적용하여 생성했다. 사용자 data, owner/ACL, psql 명령·session 설정을
포함하지 않는다. Go 초기화 결과와 Alembic 결과를 동일 pg_dump에서 정규화하여
비교했고 스키마 바이트가 같았다. 정규화 SHA256:
`9502b84fdf8cd47047e66d1e5e0204446d006fe269df255b9dc1f414e00bc9ab`.

실제 PostgreSQL 검사는 처음 생성, 재실행 시 기존 데이터 보존, 과거/미확인
revision·비어 있지 않은 스키마 거부, DDL 후반 오류의 전체 rollback과 재시도,
실행 중 owner 거부를 확인했다. Go만으로 새 DB를 만든 뒤 위 로컬·원격 HTTP 통합
흐름도 모두 통과했다. 초기화 명령은 기존 DB를 업그레이드하지 않는다.
아래의 명시적인 Go upgrade가 기존 알려진 revision을 처리한다.
향후 Alembic head 변경 시 SQL snapshot과 upgrade 계약을
함께 갱신하고 새/기존 DB를 각각 검증해야 한다.

## 기존 PostgreSQL 업그레이드 — 2026-10-07

```sh
# 기존 DB의 revision과 대기 중인 변경을 확인한다. 저장하지 않는다.
MUSIC_DATABASE_URL="$MUSICCORE_DATABASE_URL" output/music-core-go -database-plan
# 백업·복구를 확인하고 기존 Python/Go owner를 중지한 뒤 명시적으로 실행한다.
MUSIC_DATABASE_URL="$MUSICCORE_DATABASE_URL" output/music-core-go -upgrade-database
```

두 명령은 Core 토큰·Python 런타임·HTTP 서버·worker·Controller 없이 실행하고
JSON 결과를 출력한 뒤 종료한다. 시작 시 자동 업그레이드는 하지 않는다.
첫 revision `85d4cb9a8bdd`부터 head `c81925a30f62`까지 기존 단일 chain
26개를 지원한다. 빈 DB는 `-initialize-database`로 만들며 알 수 없는/다중
revision, table/column/constraint/index가 변경된 구조는 업그레이드하지 않는다.
사용자가 추가한 테이블·함수·trigger도 표준 구조와 다르면 보류한다.
거부된 DB를 표준 구조로 강제 변경하거나 revision만 덮어쓰는 명령은 없다.

원래 Alembic 함수의 실제 PostgreSQL DDL과 revision별 구조 서명을
`schema/upgrade_manifest.json`에 고정했다. 개발 테스트는 원본 migration 소스
SHA(LF 정규화)가 바뀌면 SQL/backfill/서명을 재검토하도록 실패한다. 구조 서명은 row 값·owner·
ACL을 포함하지 않는다. 원래 import receipts migration은 Python 행 순회가
있으므로 Go에서 완료 기록의 created 순서·현존 library·MusicBee prefix·
최신 service별 result와 `estimated_time=true`를 같은 규칙으로 복원한다.
보류/삭제된 library 기록은 receipt를 만들지 않는다. 원래 state_import 행은
바꾸지 않는다. JSON→JSONB 변경도 원래 migration의 두 열에만 적용한다.

Go owner와 같은 advisory lock을 얻고 기존 table set을 잠근 뒤 구조를 확인한다.
DDL·receipt backfill·revision marker는 전체 chain을 한 transaction에서 저장하고
각 단계의 구조 서명을 검사한다. 실패/취소는 함께 rollback이며 최종 commit
실패는 성공으로 보고하지 않는다. SQL/DB URL·값을 오류에 넣지 않는다.
구조 서명 1MiB, 기존 tables 100개, receipt source 각 JSON 8MiB, library/receipt
각 10만 개·보관 계수 32MiB, lock 대기 5초·statement 10분·전체 20분의
한도를 둔다. 한도 초과는 부분 업그레이드 없는 실패다.
Go guard는 Python의 실행 상태를 확인하는 도구가 아니다. 운영 전환에서는
기존 Python owner 중지와 백업 복구 확인이 별도로 필요하다.

검증 환경은 PostgreSQL 18.6이다. 원래 Alembic 함수 전체를 폐기용 스키마에
실행해 서명을 생성하고, 알려진 26개 시작 revision 각각에서 Go upgrade를
확인했다. 토큰 사용자/허용 library/폐기 여부, 목록 순서·중복·version,
큰 JSON 정수와 수동 artist override 등 기존 row/column 값 보존을 확인했다.
원래 Python receipt 결과 대조·변형된 구조/owner 거부·중간 DDL/잘못된
backfill의 전체 rollback 및 race 검사가 통과했다. 실제 Go 유지보수 CLI는
read-only plan, 과거 DB의 보존·head·재실행·owner/미확인 revision 거부·
backfill rollback과 임시 스키마 정리까지 9개 확인을 통과했다.
다른 PostgreSQL 버전·운영 크기 DB·백업 복구·운영 환경  서비스 교체는 미검증이다.

## 합성 DB cold backup/restore — 2026-10-07

`integration/database_restore_cli_probe.py`가 새 합성 DB에서 실제 Go API로
라이브러리 스캔·선호·수동 artist credits·중복 목록/재생 큐·가져오기 receipt와
서로 다른 scope/폐기 token을 만든다. Go owner를 종료한 뒤 `pg_dump -Fc`로
전체 DB를 저장하고 새 빈 DB에 `pg_restore --single-transaction --exit-on-error`
로 복원한다. 기존 관리 DB를 복구 대상으로 사용하거나 덮어쓰지 않는다.

원본/복구 DB의 42개 canonical 테이블 전체 row 값을 비교하고 Go 구조 plan을
통과한 뒤 복구 DB로 실제 Go·빌드된 Controller를 시작한다. track/album 선호,
수동 credits, 중복 목록·큐 entry ID/현재 곡/일시정지 상태, immutable receipt
재실행, scope·폐기·관리자 경계와 기존 ticket의 음원 SHA256을 확인한다.
같은 synthetic Core token을 메모리에서 유지해 서명을 비교하며 운영 인증 파일을
읽거나 복사하지 않는다. 원래 합성 음원도 수정하지 않는다.

잘린 custom archive는 별도의 새 DB에서 원자적으로 실패하는지 확인한다.
검증에 성공하면 이번 실행에서 만든 DB 3개와 임시 archive만 삭제하고 백업
SHA/크기·테이블별 row 수·원본/복구 row digest·결과/서버 로그를 보존한다.
실패한 경우 own DB/archive를 조사용으로 남기고 Go process는 종료한다.

Go 바이너리·PostgreSQL 18.6의 pg_dump/pg_restore로 실제 10개 확인이 통과했다.
이 fixture는 현재 역할로 복원하기 위해 `--no-owner --no-acl`을 사용한다.
검증한 권한은 Core의 DB token scope/폐기 상태이며 PostgreSQL role/ACL이나
OS/Tailscale 설정을 이관했다고 주장하지 않는다. 운영의 인증 설정·roles/ACL,
음악 루트와 경로 권한, 실제 크기 DB·다른 PostgreSQL 버전·운영 환경  교체/rollback은
별도 운영 게이트다. 위 upgrade 문단의 백업/복구 미검증 표기는 운영 DB 범위다.

## 원격 재생목록 연결·동기화의 Go owner

`source-playlists` 목록·미리보기·복사·연결·갱신·일시정지·해제를 독립 Go 서버에
연결했다. 소스의 `getPlaylists`/`getPlaylist`만 호출하며 원본은 변경하지 않는다.
미리보기는 선택한 source의 정확한 external ID로 한 번에 매핑하고 순서·중복·
현재 unavailable인 Core ID를 보존한다. 1,000목록/5,000곡/8MiB 응답 제한과
30초 원격 요청 제한을 유지한다. Unicode preview digest는 기존 Python 계약과
같으며, 사용자별 immutable 변경 영수증의 재시도는 원격 조회 없이 복구한다.

원격 조회 중 DB 연결을 반환하고 게시 직전 인증·저장소 권한·generation을
다시 확인한다. Core 목록 버전이 달라지면 원격 내용으로 덮어쓰지 않는다.
개인 공급자 비밀번호는 기존 Fernet와 별도 key domain을 사용해 목록/source/
사용자 이름에 묶어 암호화하며 응답에 포함하지 않는다. 복사/영수증 저장,
목록/연결 상태 갱신은 각각 같은 transaction에 게시한다.

독립 서버 lifecycle이 30초마다 due 목록 하나를 선택한다. 기존
`MUSIC_SOURCE_PLAYLIST_SYNC_INTERVAL_SECONDS`의 기본 3,600초와 최소 300초를
유지한다. 비활성 연결·수동 편집·권한 회수는 건너뛰거나 해당 상태를 남긴다.
공급자 오류·missing·연결 꺼짐에서 원인이 해소되면 다음 갱신으로 복구한다.
owner 종료는 진행 중 원격 조회를 취소한다. Go runtime 없는 pilot 경로는
기존 Python fallback으로 전달한다.

실제 전체 스키마 PostgreSQL과 Go CLI의 HTTP 통합 23개 항목을 통과했다.
추가 DB 경합 검사는 single-connection pool에서도 원격 조회 중 토큰 회수,
수동 편집 보존, 자동 갱신 끄기, generation 변경·권한 회수, 암호문 전용 대상
바인딩, owner 취소의 6개 사례를 통과했다. 실제 Controller에서 등록 계정으로
목록 조회 → 곡 매핑 미리보기 → 사본 저장·자동 갱신 연결 → 일시정지까지
확인했고 브라우저 console error는 없었다. 실제 Navidrome 운영 서버나
휴대폰 검증·전체 offline playlist write 이식 완료를 뜻하지 않는다.

`standalone_http_probe.py --hold-ui-seconds 600`은 합성 전용 loopback UI 검증을
위해 최대 10분만 fixture를 유지한다. 이 옵션의 공개된 합성 인증값은 운영에
사용하지 않는다. 기본 모드는 매 실행마다 무작위 검증 자격 증명을 사용한다.

## 일반·스마트 목록 편집본과 실제 Linux 미디어

`POST /api/offline/playlists/{id}/commit`을 Go에 연결하고 원격 목록 복사와
같은 영수증 저장 경계를 사용한다. 기존 STATIC v0.3.6 digest와 SMART의
정규화 규칙·정렬·기본 500곡을 유지한다. 실제 Python 모델에서 만든 54개
입력과 영수증 SHA256 계약을 비교했다. 원격 복사 영수증을 이 경로에서
재시도해도 같은 결과다. 새 작업 ID 없이 이름/정의를 바꾸면 409이며,
기존 Core 편집·목록 종류·다른 계정과 충돌하는 변경은 적용하지 않는다.
누락 상태의 원본 ID와 중복 순서는 유지하고 권한 없는 참조는 거부한다.

실제 PostgreSQL 검사는 immutable 재시도 후 더 최신 편집 보존, SMART CAS,
동시 재시도의 단일 게시, 영수증 저장 실패의 전체 rollback을 확인했다.
실제 CLI HTTP 통합은 25항목으로 확장했고 새/재시도/충돌/SMART 카탈로그
평가와 재시작 후 상태 보존을 통과했다. 현재 웹 브라우저의 검증 범위와
Android/데스크톱 기기에 저장된 편집본의 실기기 반영 범위는 구분한다.

Ubuntu FFmpeg 8.0.1-3ubuntu2를 개발 작업 폴더에만 준비해 다음 Linux
실행 경계를 확인했다. 시스템 설치·운영 설정은 변경하지 않았다.

- 실제 WAV/FLAC 로컬 변환 및 MP3/16bit·24bit FLAC 출력의 PCM 디코딩,
  완료 캐시 Range 재사용.
- 원격 WAV/FLAC/MP3/OGG/AAC/M4A tail·faststart 입력 7개와 실제 MP3/FLAC
  출력 codec·rate·duration, 공유 producer·단일 fetch/encode·캐시 SHA/Range.
- 공급자 오류/길이 불일치 입력은 완료 캐시를 게시하지 않는다.
- JPEG/PNG/WebP, EXIF 회전·애니메이션·대형/손상 픽셀의 실제 커버 변환,
  로컬/원격 커버 HTTP·304·권한 회수·고장 후 복구.
- 폐기용 실제 DB의 출력 claim/report/prepare/transition, 원본 Range,
  실제 MP3 변환 ticket·cache Range/HEAD, 권한 회수와 SSE owner 종료.

health는 구현된 `source_playlist_sync`를 background owner로 표시하며
playlist·receipt·link의 필수 열도 readiness에서 검사한다. 전체 운영
교체, 동일 조건 제품 성능, OS 패키징·배포 라이선스 게이트는 남는다.
개발용 FFmpeg 바이너리를 제품 배포물에 포함하거나 라이선스 게이트가
완료됐다는 뜻은 아니다.

## 메타데이터 출처와 수동 공급자 매핑

Controller 곡 정보의 `GET /api/assets/{id}/provenance`도 Go에 연결했다.
원본 raw tags·normalized tags를 구분하고 현재 계정의 사용자 태그와
`navidrome-primary` 가져온 상태만 반환한다. 음악 파일을 열거나 원본 태그를
수정하지 않는다. 라이브러리 접근 권한이 있으면 missing 상태의 원본 정보도
유지하며, 다른 계정의 상태는 조회하지 않는다. 결과는 `no-store`다.

`POST /api/provider-mappings`는 설정된 관리자 인증만 허용하고 기존 곡
접근 권한을 검사한 뒤 unique(instance, external_id)와 FK를 유지한 채
`manual` 연결을 저장한다. 외부 서버 쓰기나 임의 URL 요청은 하지 않는다.
실제 PostgreSQL/HTTP에서 두 계정의 태그·외부 상태 격리, raw/normalized 구분,
missing 조회, 관리자 저장·중복 409, 일반 사용자 403, 미등록 곡 404,
추가 필드 422, 권한 회수 404와 토큰 폐기 401을 확인했다.
기존 `/api/providers/navidrome/sync` 전체 동기화는 이 조회·수동 매핑
경로의 완료로 대체하지 않는다.

## M3U 파일 교환과 표준 OpenSubsonic — 2026-10-06

Go 독립 서버에 기존 Python의 M3U preview/import/export 및 `/rest/*.view`
표준 API를 연결했다. 운영 제품 버전은 계속 Python **0.3.107**이며,
이 소스 변경을 실제 운영 교체나 전체 전환 완료로 표시하지 않는다.

M3U는 입력 경로·URL을 열지 않고 접근 가능한 DB 카탈로그에서만 찾는다.
Windows drive/UNC/file URI/POSIX 상대 위치, NFC·Unicode casefold, 가장 긴
경로 구성요소 경계, 모호한 후보 20개 표시와 전체 후보 revision을 유지한다.
UTF-8/BOM UTF-16·CP949·Shift_JIS·CP1252를 엄격하게 해석하며 HLS·잘못된
인코딩·루트 밖 경로를 구분한다. 파일 2MiB/5,000항목 한도, STATIC 가져오기,
선택 제외 확인, 중복 순서와 missing 원본 참조를 유지한다. 공유 영수증은
응답 유실 재시도에서 나중의 재스캔·로컬 편집을 덮어쓰지 않는다. STATIC과
SMART 내보내기는 목록 version/라이브러리 권한을 검사하고 UTF-8 CRLF로 쓴다.

표준 API는 API key·legacy 비밀번호/UTF-8 hex·관리자 MD5 salt 인증을 지원한다.
인증 혼용과 계정 불일치를 거절하고 브라우저 trust/Authorization 헤더만으로
표준 인증을 우회하지 않는다. JSON/XML envelope와 form POST의 반복 파라미터를
처리하며 `apiKeyAuthentication`·`formPost`만 확장 목록에 광고한다.

- 카탈로그·음악 폴더·아티스트·앨범·장르·검색·좋아요·평점·최근/빈도/연도
  앨범 목록은 같은 Go/PostgreSQL 카탈로그와 계정 상태를 사용한다.
- 표준 재생목록 CRUD와 SMART 읽기, 별도 사용자 저장 큐는 중복 순서를 유지한다.
  저장 큐를 출력 lease나 공유 세션으로 간주하지 않는다. 다시 조회할 때 현재
  권한·가용성을 재검사하며 SMART 편집은 Core가 소유한다.
- 청취 batch는 한 트랜잭션이며 Python의 timestamp/UUIDv5 이벤트 키를 유지해
  교체 전후 재전송을 중복 집계하지 않는다. 실패한 batch는 부분 저장하지 않는다.
- 로컬·원격 원본/다운로드 Range, 가사, 커버와 변환은 기존 Go 미디어 서비스에
  연결한다. 전송 중 DB 연결을 보유하지 않는다. 원격 MP3 변환도 기존 검증된
  producer를 사용한다. MP3 상한은 지원 비트레이트 중 요청 상한 이하로 선택하며
  64kbps 미만은 거절한다. 샘플레이트는 원본/48kHz 상한과 지원 목록을 따른다.
  기존 Python이 거절하던 원격 변환과 비표준 비트레이트 선택은 명시적인 차이다.

실제 Python에서 생성한 M3U 계약 **26개**, 표준 인증/envelope 계약 **24개**,
청취 timestamp/UUIDv5 키 **8개**를 비교했다. 실제 PostgreSQL/HTTP에서는
모호한 전체 후보·권한·replay/CAS·1MiB 초과 유효 문서, 표준 조회/편집/큐,
청취 batch rollback·중복 방지, XML, WAV Range와 실제 FFmpeg MP3 전송을 확인했다.
독립 Go CLI 통합 **28항목**은 로컬/원격 스캔·재생·복구, M3U, 표준 저장 큐와
재시작 후 영수증·큐 보존까지 통과했다. Go build/vet와 변경 영향이 있는
standalone owner·offline receipt 검사도 통과했다. 무관한 전체 검사는 반복하지 않았다.

`/api/status`는 실제 표준 프로토콜·저장 큐를 광고하고 readiness에서
`subsonic_queues` 필수 열도 확인한다. 남은 가져오기·아티스트 편집/외부 정보,
trusted access·커버 warmer·기존 DB upgrade, 라이선스/OS 패키징·동일 조건
성능·실제 운영 교체 조건은 별도로 계속 진행한다.

## 커버 사전 생성·사용자 상태 가져오기 — 다음 Go 통합

독립 서버에 로컬 앨범 커버 사전 생성 owner를 연결했다. 시작 시 기존 앨범,
스캔 commit 후 추가·수정·이동이 있는 라이브러리를 예약한다. 최대 256개
라이브러리 중복 제거·최대 2개 이미지 작업·화면 요청 뒤 2초 대기를 유지한다.
원격 저장소와 계정별 커스텀 커버는 대상에서 제외하며 실제 이미지 처리 전에
DB 연결을 반환한다. foreground와 같은 Linux descriptor 검사·캐시 키를 사용하고,
스케줄러/작업을 취소·종료한 후 캐시를 닫는다. `/api/scan-settings`가 실제 상태를,
readiness가 연결된 owner와 상태 가져오기 테이블 필수 열을 확인한다.

MusicBee XML/CSV 및 Navidrome 상태의 preview·페이지 조회·apply·완료 상태 API를
Go로 연결했다. 문서 16MiB/50,000곡, 인코딩·경로·날짜·반별점·정수 청취 횟수를
검증하고 문서 경로나 XML 외부 엔티티를 열지 않는다. UTF-16/JIS/CP949 디코딩은
기존 M3U decoder를 공유한다. XML Tracks 순서·100점 척도·UTC 날짜를 보존하며,
CSV 자동 구분자 탐지는 Go CSV parser의 유효 열수 빈도로 선정한다. Python
`csv.Sniffer`의 임의 CSV 전체와 동등하다고 주장하지 않는다. 구분자는 직접 선택할 수 있다.

로컬 exact/NFC/casefold·선택적 suffix·provider 매핑, 원격 곡 ID를 계정의
라이브러리 범위에서만 대조한다. 중복·모호성·누락·미연결 루트·가용성을 구분한다.
Windows root의 Unicode casefold가 길이를 늘릴 때는 경로 component 수로 잘라
곡 이름을 잘못 자르는 기존 Python 경계를 보완했다. 미리보기는 내부 해시·이전
provider 값을 응답에서 제외하고 인증 정보를 snapshot에 저장하지 않는다.

적용은 계정/원본별 transaction fence·grants/job/현재 자산 재검사·내용 해시로
직렬화한다. 원본에는 쓰지 않으며 기존 유용한 좋아요·별점·청취 횟수·최종 시각을
union/max로 보존한다. 개별 청취 이벤트를 추가하지 않는다. 상태·job 결과·완료
receipt가 함께 commit되며 실패하면 전부 rollback한다. 적용 결과는 재시도에
그대로 반환한다. 미리보기 24시간 만료·계정별 최대 5개와 별도 완료 receipt를 유지한다.
원격 목록을 읽는 동안 DB 연결을 붙잡지 않고, 이후 토큰/소스 generation을
재검사한다. 계정의 입력 URL은 기존 관리자 설정/등록 소스 범위로 제한한다.

기존 Python에서 실행한 문서 **23개**와 matching/revision **9개**의 결과를
disposable PostgreSQL과 대조했다. 실제 PG/HTTP의 동시 적용·오래된 preview·계정별
grants·late revoke/source 변경·completion 실패 rollback을 통과했다. 실제 커버
변환 중 단일 DB 연결을 다른 쓰기에 반환하는 것, warm cache의 화면 재사용과
권한 회수·원본 삭제 검사, idle/active 취소 및 owner 재시작을 확인했다.
독립 Go CLI의 **31개 통합 확인**에는 MusicBee/원격 ID 가져오기, 커버 owner idle,
재시작 후 적용 결과/완료 receipt 보존을 추가했다. 변경된 UTF decoder의 M3U
Python 계약 26개도 통과했다. `go vet`, 독립 CLI 빌드 통과; JS/TS 변경은 없다.

이것은 소스/합성 통합 단계다. 운영 Core는 Python 0.3.107이며 Go 0.4.0 배포가
아니다. 아티스트 편집·외부 정보·legacy sync·trusted access·기존 DB upgrade,
라이선스/OS 패키징·동일 조건 성능·장기 안정성·실제 운영 교체는 계속 진행한다.

## 아티스트 수정·분리·공개 소개 — 2026-10-07

Go 독립 서버에 곡의 아티스트 크레딧 GET/PUT, 확인된 증거 초기화 DELETE,
아티스트 일괄 분리 preview/apply, 공개 소개 검색/조회 POST를 연결했다.
수동 크레딧은 원본 파일 태그·표시값·역할과 분리해 저장한다. 빈 수동 배열과
원본 복원(null)을 구분하며, 같은 저장의 재시도는 수정 버전을 다시 올리지 않는다.
외부 증거는 현재 메타데이터 해시에만 적용하고 수동 편집과 별도로 유지한다.
스캔과 같은 라이브러리→곡 ID 순서로 잠그며, 분리는 색인 source hash/version
revision과 현재 대상 집합을 다시 검사한다. 전체 변경이 하나의 transaction이다.
카탈로그 검색·라이브러리 cache revision·재생 큐 메타데이터도 함께 갱신한다.

소개 선택은 artist profile에만 저장한다. 로컬 아티스트 신원이나 음원 태그를
선택한 공개 검색 결과로 바꾸지 않는다. 기본 GET/스캔/시작에는 외부 조회가 없다.
고정 MusicBrainz/Wikidata/Wikipedia HTTPS API만 사용하며, proxy 환경변수와
redirect를 사용하지 않는다. 최대 2개 조회, MusicBrainz 호출 간격 1.1초,
응답 256KiB, 검색 20개·15분/64개 cache, 소개 4,000자·24시간 DB cache를 유지한다.
소개/이미지를 만들지 않고 실제 자료·Wikipedia CC BY-SA 출처를 표시한다.
공개 조회 전에 DB 연결을 반환하고, 저장 전에 관리자 인증·접근 가능한 아티스트·
canonical ID·기존 profile revision을 다시 검사한다. 실패는 기존 소개를 보존한다.

원래 Python의 아티스트 색인/입력 **23개**, 공개 소개/검색 **6개** 결과를 대조했다.
실제 PostgreSQL/HTTP에서 동시 분리 한 건 성공/다른 한 건 충돌, 두 번째 곡의
의도적 실패로 전체 rollback, 수동 저장 retry·권한 회수·cache 갱신·새 owner 조회,
스캔과 편집의 lock 순서를 확인했다. 공개 API는 로컬 HTTP fixture로 검증했다.
단일 DB 연결을 차단된 외부 요청 중 다른 쓰기에 반환했고, 조회 중 라이브러리가
unavailable이 되면 새 소개 저장을 거부했다. 실제 공개 서비스에 부하를 주지 않았다.

독립 Go CLI 통합 **33개**를 통과했다. 실제 파일 메타데이터/로컬·원격 scan,
Range 재생·Controller·사용자 상태·M3U/표준 API 흐름에 아티스트 수정/분리/증거
초기화와 재스캔·프로세스 재시작 후 수동 크레딧 보존을 추가했다. 합성 음원 bytes는
변경 전후 같았다. Go build/vet 통과; JS/TS 변경은 없다.

녹음/발매 증거의 외부 조회 및 보수적 후보 합의(resolve/apply)는 다음 절에 기록했다.
legacy Navidrome sync, trusted access, 기존 DB 점진 upgrade·백업 복구, 패키징/
라이선스·동일 조건 성능·장기 안정성·운영 교체도 계속 진행한다. 운영 Python
0.3.107을 아직 Go로 교체하지 않았으며 이 소스 게시를 0.4.0 운영 배포로 표현하지 않는다.

## 녹음·발매 증거 확인과 원자 적용 — 2026-10-07

독립 Go 서버의 관리자 `POST /api/browse/artists/{id}/resolve`와
`resolve/apply`를 연결했다. 이름을 구분자로 자르거나 검색의 첫 결과를 고르지 않는다.
파일의 실제 MusicBrainz 식별자, 제목, 측정 길이와 앨범 전체 문맥을 비교한다.
동일 제목의 불완전한 녹음 후보를 제거해 확실해 보이게 만들지 않으며,
판본별 녹음·참여자·표시 크레딧이 합의된 범위만 제안한다. 제목의 버전 단어와
일본어 결합 문자는 유지한다. 실제 발매 트랙의 표시 크레딧이 녹음 표시값보다 우선한다.
작곡·작사·리믹스·지휘는 확인된 녹음/작품/합의된 판본의 관계에서만 가져온다.

명시 `release_id` 선택은 다른 언어 제목의 판본 검토를 지원한다. 전체 곡 수,
위치·측정 길이·기존 식별자가 맞아야 하며, 미리보기에 원래 제목과 발매 제목의
불일치를 그대로 표시한다. 식별자 충돌을 선택으로 덮어쓰지 않는다.
기본 browse·스캔은 공개 조회를 실행하지 않는다. 음원 bytes와 `file_assets`의
태그·raw 태그·원래 제목·위치는 외부 증거를 적용해도 바꾸지 않는다.

공개 API 호출은 기존 소개의 고정 HTTPS 호스트·redirect 금지·동시 2개·1.1초
간격을 공유한다. 응답당 2MiB, 확인당 최대 40개 요청·95초 조회 budget,
최대 12앨범·300대상 곡, 앨범별 300곡과 검색 25개를 제한한다. Go에서는
조회 cache와 앨범 snapshot의 보유 bytes도 각각 8MiB로 제한하고, 실제 entity의
응답 ID를 다시 확인한다. 개별 HTTP timeout은 공통 client의 5초다.
확인 token은 15분·최대 8개·전체 2MiB의 프로세스 cache에만 저장한다.
서버 재시작 후 적용하려면 다시 확인해야 한다. 이 제한과 ID 재검사는 Python의
응답당 제한만 있는 lookup cache·15초 HTTP timeout에서 의도적으로 강화한 경계다.

외부 조회 전에 DB 연결을 반환한다. 확인 결과를 발급하기 전 현재 관리자·범위·
canonical ID·대상·제안 곡의 메타데이터 hash/version을 다시 검사한다. 적용은
현재 권한·token·canonical ID를 확인하고 스캔/분리와 같은 순서로 잠근다.
모든 곡의 source hash/version·수동 override·가용성을 먼저 확인한 뒤 한
transaction으로 색인·관계·카탈로그·라이브러리 revision·재생 큐 metadata revision을
저장한다. 오래된 확인이나 중간 실패는 전체 rollback하며, 실패한 token은 재시도할
수 있다. 재생 큐의 entry ID·순서·중복·재생 위치·전송 상태는 그대로 유지한다.

원래 Python의 합성 테스트 **65개에서 얻은 99개 대조 결과**, 앨범 외부 조회
**12개 흐름**과 literal/word query **3개**를 비교했다. 실제 PostgreSQL과 HTTP에서
증거 적용·수동 편집 우선·stale 전체 거부·두 번째 곡 실패 rollback/재시도·동시
적용 한 건만 저장·명시 판본 검토·권한/만료 처리를 검증했다. 단일 DB 연결을
차단된 공개 요청 중 다른 쓰기에 반환했고, 이후 unavailable이 된 아티스트는
결과 발급을 거부했다. 파일 행 보존, 새 server 조회, 재스캔의 증거 유지와 원본
메타데이터가 바뀌었을 때 증거 폐기도 확인했다. 관련 아티스트 검사는 `go test -race`
통과했다. 실제 공개 API 요청은 합성 HTTP fixture로 대체했다.

독립 Go CLI의 **34개 통합 확인**에 resolve 입력·인증·만료 계약을 추가했다.
정상 증거 조회/적용은 위 실제 PG/HTTP fixture에서 검증했고, CLI는 로컬/원격
스캔·Range 재생·Controller 제공·저장·프로세스 재시작을 확인했다. `go build`와
`go vet` 통과; JS/TS 변경은 없다. 현재 운영은 Python 0.3.107이다.
legacy Navidrome 연동, trusted access, 기존 DB 점진 upgrade·백업 복구,
OS 패키징·라이선스·동일 조건 성능·장기 안정성·운영 환경  운영 교체를 완료해야 한다.

## 명시 로컬·Tailscale Serve 접근 — 2026-10-07

Go 독립 서버도 기존 `MUSIC_TRUSTED_ACCESS_FILE`의 `local_origins`,
`tailscale_origins`, `tailscale_user_ids`, `tailscale_node_ids`, `tailscale_cli`
구조를 읽는다. 설정이 없으면 Bearer 인증을 유지한다. 자동 인증은 직접 TCP
peer가 loopback이고 명시한 origin과 일치할 때만 가능하다. DNS rebind Host,
다른 Origin·cross-site, 쓰기의 `X-Music-Core-Request: controller` 누락은 거부한다.
명시 토큰은 로컬에서도 그대로 검사하고 관리자에게 승격하지 않는다.
`/api/status`는 실제 `local`·`tailscale`·`token` 모드를 표시한다. 클라이언트에
서버 토큰이나 cookie를 발급하지 않고 기존 request의 자격을 수정하지 않는다.

같은 호스트 Serve의 forwarding에는 명시 origin과 단일 실제 Tailscale 주소가
필요하다. identity 표시 헤더 자체는 관리자 근거로 사용하지 않는다. 로컬
`tailscale whois --json` 결과의 Node ID·주소·KeyExpiry·Expired, 등록 사용자와
UserProfile 일치 또는 명시 등록 tagged StableID를 확인한다. 자기 호스트는
`status --json`의 Running 상태·Self IP/사용자를 확인한다. Funnel marker는
비어 있어도 거부하고, 직접 LAN/Tailscale peer나 chained forwarding은 자동
접근을 얻지 못한다. 기존 Python proxy pilot에는 이 자동 owner를 적용하지 않는다.
표준 OpenSubsonic의 별도 API key 계약도 유지한다.

조회 cache는 5초·최대 256주소다. CLI는 고정 read-only whois/status argv만
사용하고 출력 256KiB·3초·동시 2개를 제한한다. Linux에서 취소하면 자체 CLI
process group의 자식도 종료한다. 설정은 UTF-8/BOM JSON 64KiB 이내이며 잘못된
origin·값은 startup 실패로 처리한다. 기존 Python의 invalid-origin 무시와
무제한 CLI stdout보다 강화한 경계다. 실제 로그인·Serve/Funnel·권한·네트워크
설정을 생성하거나 변경하는 기능은 넣지 않았다.

실제 원본 Python `TrustedAccess.mode` **34개** 합성 결정을 대조했다. Go의
실제 PG/HTTP에서는 자동 owner·scoped token 유지·invalid token·CSRF·현재 DB
범위를 확인했다. self/cache, 만료/등록/주소 불일치, 중복 Origin, 256주소 상한,
proxy로 owner를 보내지 않는 것과 자체 가짜 CLI 실행/자식 취소를 검증했다.
관련 `go test -race`, `go build`, `go vet` 통과했다.

실제 독립 Go CLI **35개** 통합 확인에서는 임시 설정을 로드하고 자동 로컬
GET/Controller POST·출처/쓰기 marker·위조 forwarding·프로세스 재시작 뒤 설정
유지를 확인했다. Tailscale 자체 조회는 합성 fixture이며 **실제 운영 환경  Serve와
관리자 설정의 호환성은 아직 확인하지 않았다**. 운영 관리 작업의 기존 호스트
연결이 현재 불가하여 그 검증과 운영 교체/롤백 준비가 남는다. 현재 Python
0.3.107 운영을 바꾸거나 0.4.0 완료로 표시하지 않았다.


## 기존 API 동기 스캔과 명세 — 2026-10-07

원래 FastAPI 앱을 명시한 합성 Settings, 메모리 SQLite와 임시 cache로 생성해
공개 경로·HTTP method와 OpenAPI를 추출했다. lifespan은 실행하지 않으며 개인
환경 설정·라이브러리·공급자를 읽지 않는다. 원래 등록 경로112개·method/path118개를
대조해 동기 `POST /api/libraries/{library_id}/scan`과 관리자
`GET /api/openapi.json`의 누락을 확인하고 Go에 연결했다. 경로 수는 기능 완료율이
아니다. 빈 body/필수 query 없는 요청의501 결과만으로 미이식 여부를 판단하지 않는다.

동기 스캔은 기존 durable 단일 작업자에 제출하고 최종 scanner report를 HTTP200으로
반환한다. `/scans`의202 job envelope를 반환하지 않는다. 동일 라이브러리의 queued/
running 작업에 합류하므로 기존 Python 직접 호출의 동시 스캔400 거부와 다르며,
중복 실행을 하지 않는다. 대기 중 DB lease를 반환하고200ms마다 짧은 관리자 인증/
결과 조회를 한다. 큰 로컬 스캔에 고정 HTTP deadline을 새로 부여하지 않는다.
HTTP 요청 취소는 대기를 끝내고 durable 작업은 유지한다. worker 종료는503,
ValueError는400, unavailable 보고서는 원래처럼200이다. 저장된 실패는 기존 job의
정제된 오류만 반환하므로 private path/연결 오류를 노출하지 않는다. typed
HTTPException의 세부 status/detail을 durable job에서 보존하는 것은 남은 호환 검토다.
지원하지 않는 라이브러리는501이며 pilot은 기존 Python 처리 경로를 유지한다.

명세 조회는 현재 관리자 인증·GET만 허용하고 no-store로 제공한다. 원래 앱의
public schema를 binary에 embed하며 Go 실행 때 Python이나 설정 파일을 읽지
않는다. 명세는 호환 목표를 설명하며 독립 서버 전체 이식 완료 선언이 아니다.
health의 full_core_migrated=false와 기존 미이식 route501 경계는 유지한다.

새 경로의 실제 PG/race 검사에서 부분 완료 report, 작업 중복 억제, 대기 취소,
관리자/reader/존재하지 않는 library 경계, failure·unavailable 처리를 확인했다.
변경 영향이 있는 기존 ScanJobs 검사도 통과했다. 새 실제 Go CLI 검증은5개:
관리자 명세·method/auth, 동기 스캔 권한, 실제 Linux metadata→durable catalog,
원본 FLAC 전체 SHA 재생/원본 보존, 재스캔 asset ID 유지/중복 방지를 확인했다.
새 합성 DB는 검증 뒤 삭제하고 측정 증거는 로컬에 보존했다. build와 vet 통과.
JS/TS 변경은 없다. 실제운영 환경  교체·전체 API 호환·OS 패키징·동일 조건 성능은 미완료다.


## Controller 앨범 필터와 명시적 색인 준비 — 2026-10-07

실제 Controller의 AlbumFilters와 HomeMixes가 요청하는
`GET /api/browse/album-facets`를 Go에 연결했다. genres, years, formats는 현재
권한 범위의 재생성 가능한 album projection에서 distinct 값만 조회한다. 원래
Python facets가 최대1백만 앨범 전체 payload와 사용자 통계를 hydrate하는 경로를
그대로 복제하지 않는다. 원본 태그나 사용자 상태를 변경하지 않고 이미 검증한
Go projection 생성기·동일 advisory lock·현재 library revision 검사를 재사용한다.
라이브러리 revision 변경이나 scope eviction이면 새 인증 transaction에서 발행/
재조회하며3회 안에 안정화되지 않으면409다. 요청 제한은50초다. 메모리 개선율은
측정하지 않았으며 claim하지 않는다.

원래 계약처럼 genres는 Unicode NFKC/casefold 정렬, years는 음수가 아닌 값의
내림차순(0포함), formats는 원래 upper-case 목록의 정렬이다. normalize 동률의
genre는 raw 문자열로 tie-break한다. artists는 scoped available file의 distinct
Artist 이름/ID를 사용하고 libraries는 현재 허용된 목록 전체다. 원래 artists
조회가 duplicate·unavailable library의 available file도 포함하는 세부 계약을
보존하며 genres/years/formats는 album projection의 source filter를 따른다.
`years_only`는 원래 Python처럼 반환 구조를 바꾸지 않는다. 응답은 no-store다.

`POST /api/browse/album-projection`도 기존 생성기에 직접 연결했다. 일반 scoped
사용자가 자신의 색인만 준비할 수 있고, cold 결과는 scope_id/ rebuilt=true/count,
같은 revision의 warm 결과는 scope_id/rebuilt=false이며 count를 새로 넣지 않는다.
read-only/prepare 요청 모두 현재 토큰을 다시 검사한다. 기존 browse 자동 준비
경로도 같은 발행 helper를 사용한다.

원래 Python AlbumCatalog.facets를 in-memory SQLite의 합성 자료로 실행한5개
scope 결과를 실제 PostgreSQL Go HTTP 응답과 비교했다. 공개/비공개/빈 범위,
offline/not_scanned, missing/duplicate, genre 배열/Unicode·format·year0/음수,
원래 artist/libraries 경계가 일치했다. revision 갱신, warm 결과 계약, 라이브러리
범위 제거, 토큰 폐기와 method405를 확인했다. 관련 projection/신규 race 검사,
build/vet 통과. 실제 Go CLI 검증은 앞선5개에 실제 스캔 색인→Controller facets와
빈 범위/폐기 토큰 확인을 추가한7개가 통과했고 새 fixture DB는 삭제했다.

실제 Controller가 쓰는 file-location/properties도 Go route 누락으로 확인돼
다음 이식 대상으로 남는다. 전체 method/path 존재 또는 작은
성공 검사만으로 전체 API/제품 완료를 선언하지 않는다. 운영 환경 교체·동일 조건
성능·OS 패키징·보류한 실기기는 여전히 미완료다.


## Controller 파일 위치·곡/앨범 속성 — 2026-10-07

`GET /api/assets/{asset_id}/file-location`과 `/properties?album=true`를 Go로
연결했다. 원래 `core/artwork_actions.py`의 계약과 기존 Go metadata/catalog,
artwork-state, read-only FD·root identity 및128개 candidate 선택 경계를 재사용했다.
새 OS별 오디오/메타데이터 엔진이나 Controller 구현을 추가하지 않았다.

일반 scoped 사용자는 상대 경로만 받는다. 원본 root/전체 파일 경로와 CIFS의
실제 Windows UNC root는 관리자에게만 제공한다. UNC는 기존 Linux mountinfo의
가장 깊은 실제 CIFS mount에서 계산하며 계정·네트워크 접속이나 추측 mapping을
추가하지 않는다. snapshot은1MiB 이내이고 현재 설정이나 인증 파일을 읽지 않는다.
원격 공급자는 위치 조회409이고 속성에는 원격 상대 경로·DB metadata만 제공한다.
파일 위치 조회는 큰 원본 태그/커버 bytea를 읽지 않는다.

속성은 기존 catalog hydration으로 기술 정보·사용자별 태그/버전·상태/평가·
청취 정보를 합친다. 원본 raw tags와 큰 JSON 정수를 보존한다. 수정 시각은 원래
Python int(ns)/1e9 float→UTC microsecond 계약을 유지한다. 앨범 총계는 원래처럼
선택한 library의 available·비중복 파일만 합산하고, 표시 곡 목록은 같은 release의
현재 허용 scope에서 title순 최대100개(저장된 unavailable도 포함)를 사용한다.
선택한 asset의 실제 release가 기준이며 원래 endpoint처럼 추가 release_id query는
별도 대상 변경에 사용하지 않는다. 커버 상태·custom 유무는 현재 사용자만 조회한다.

폴더 이미지 목록은 DB lease를 반환한 후 검증한 Linux FD에서만 열거한다.
symlink/FIFO/장치·탈출 경로를 따르지 않으며 기존 casefold 정렬·최대128개·
한 파일32MiB 후보 경계를 유지한다. 이름과 크기만 반환하고 이미지 payload나
음악 원본을 읽거나 쓰지 않는다. 폴더 열거 후 현재 권한과 DB 응답 snapshot,
root/audio/parent와 선택 후보의 identity를 다시 검사한다. revoke401·scope 제거404,
DB snapshot/파일 교체409로 stale 정보를 반환하지 않는다. 외부 I/O가 없는 원격/
저장 상태 조회는 한 read-only transaction으로 끝낸다. 요청 context는20초이며
실제 NAS kernel I/O의 동작·지연은 운영 환경에서 따로 확인해야 한다.

원래 properties의 느슨한 경로 확인과 달리 로컬 available 파일의 기록된 size/
mtime도 검증한다. 원본이 바뀌면 스캔/조회409를 반환하며, 저장된 악성 relative
경로도409로 거부한다. Python의 상세 validation 배열은 복제하지 않고 invalid
album query422를 정제된 detail로 반환한다. GET 이외 method는405/Allow GET이다.
unsupported OS의 로컬 FD 작업은 pilot에서 기존 Python에 위임하며 Windows
단독 Go 운영이 완성됐다고 표시하지 않는다.

원래 FastAPI를 합성 in-memory SQLite(테스트 request thread와 StaticPool 공유),
임시 파일·명시 Settings로 실행한 HTTP16건과 Go 실제 PostgreSQL 응답을 비교했다.
원격/누락/duplicate, 사용자별 상태·태그/커버, 큰 raw JSON 정수, album totals/
표시 목록과 private/빈 scope를 확인했다. CIFS snapshot8개·timestamp9개도 원래
Python과 일치했다. 실제 PG의 단일 request 연결에서 재조회 직전 revoke/grant/
태그/path 변경을 넣어 오래된 결과를 거부했다. candidate/parent/audio 교체와
취소도 검증했고 관련 race 검사·Linux build/vet, Windows adapter cross-build 통과.
Windows 실행·패키징 또는 실제 NAS/운영 환경  운영 확인은 아니다.

실제 Go CLI 합성 통합은10개가 통과했다. 독립 scan→catalog→Controller HTML과
속성 계약→사용자 태그 저장→같은 폴더 PNG를 실제 FFmpeg로 커버 지정→원본
FLAC 전체 SHA 재생→재스캔 동일 asset→Go 프로세스 종료/재시작 후 사용자 태그·
커버/버전 보존→다시 원음 재생을 연결했다. 새 fixture DB는 삭제하고 원본/측정
증거는 로컬에 보존했다. 브라우저 속성 dialog 조작 자체는 이번에 검사하지
않았고 JS/TS 변경은 없다. API 입력/실패 전체 호환·장기 재생·동일 조건 성능·
패키징/라이선스·218 실제 운영 교체는 계속 진행해야 한다.

## Native 요청 오류·인증 순서 — 2026-10-07

이식된 토큰/재생목록/곡·앨범 선호/사용자 태그/온라인·오프라인 청취 기록에서
잘못된 입력이 pilot fallback을 타고 standalone501이 되는 문제를 고쳤다.
해당 경로의 method 오류는405/Allow, 필드·query 오류는422로 처리한다.
새 validation helper는 기존 parser를 그대로 사용하고 입력을 저장하지 않는다.
JSON 구문 오류는 원래 FastAPI처럼 인증 전에422, 빈 본문과 모델/query 검증은
현재 인증 후422로 처리한다. 토큰 생성의 관리자 dependency도 먼저 확인한다.
폐기/잘못된 토큰401, 일반 사용자 토큰 생성403을 유지한다. 잘못된 앨범 UUID와
잘못된 JSON이 함께 있을 때도 JSON 검사를 먼저 한다. release cycle로 인해
선호 조회를 처리하지 못하면 standalone에서는 정제한503을 반환한다.

본문 한도1MiB 초과는413으로 거부한다. Python JSON에서 허용하는NaN/Infinity는
문자열 내부를 바꾸지 않고 stdlib JSON scanner로 구문만 확인한 뒤, 현재 권한을
확인하고 원래 앱의 rejected non-finite 직렬화 ValueError와 같은400을 반환한다.
이들은 기존 모델·DB 입력 경로에 전달하지 않는다. 오류 detail은 한국어 문자열로
정제하며 원래 validation 배열의 input/ctx나 요청·토큰·DB 오류를 반사하지 않는다.
Controller의 기존 client.ts는 detail 문자열/배열을 모두 처리한다. JS/TS 변경 없다.
pilot에서는 원래 요청 byte·path·method·credential을 그대로 Python에 전달하고
신뢰할 수 없는 identity header 제거를 유지한다.

명시 합성 Settings/in-memory SQLite의 원본 FastAPI HTTP327건과 실제 PostgreSQL
Go 응답 status를 비교했다.8가지 쓰기 경로의 잘못된 필드/구문/null/content-type,
owner/reader/invalid/revoked/미인증, DELETE version query, invalid album UUID와
구문 복합 오류, method/비정상 숫자를 확인했다. 오류 no-store·민감 input 미노출,
playlists/tags/state/receipts/listen_events 무변경을 함께 확인했다. 기존 parser
oracle·pilot byte 보존·album canonicalization 경합을 포함한 관련 race 검사와
Linux build/vet를 통과했다. 실제 Go 단독 CLI는12개 통과: 모델/인증/admin 오류와
유효한 playlist create→오류·version conflict 무변경→정상 update→잘못된 DELETE
무변경→정상 delete에 기존 scan/속성/edit/원음 SHA/재시작 흐름을 연결했다.
새 fixture DB와 Go 프로세스는 종료·삭제했다. 증거는 로컬에 보존한다.

이는 전체 API 실패 계약 완료가 아니다. 검증 배열의 byte 동등성은 요구하지
않았으며, UTF-16/UTF-32 같은 기존 exotic wire encoding과 일부 Python-valid
arbitrary precision version은 standalone 입력 한계로 남는다. 다른 handler의
parse fallback/typed scan failure, 장기 재생, 패키징/라이선스, 동일 조건 성능과
실제운영 환경  운영 전환을 계속 검증해야 한다. 운영0.3.107/전체 goal/0.4.0은 미완료다.

## Linux candidate 패키지·소스 — 2026-10-07

`scripts/package_go_linux.py`는 명시 Git tree에서 server-go/Controller/필요한
desktop 버전 manifest/배포 recipe와 고지만 가져온다. 기존 site WIP·미추적 자료,
인증·설정·DB·음원·전체 Git 이력은 읽거나 묶지 않는다. 새 output 경로만 허용하고
기존 output을 덮어쓰지 않는다. 고정 archive SHA와 embedded WASM SHA를 먼저
확인하며 symlink/장치/절대·탈출 경로 archive를 거부한다. unsafe entry4건의
거부·무생성을 확인했다. 네트워크 fetch나 설치/서비스 설정은 이 script가 하지 않는다.

소스 archive에는 프로젝트 소스/recipe, Go1.27.1 runtime/stdlib 소스, go.mod/
go.sum 기반 vendor source, 고정 go-taglib bridge, 그 TagLib gitlink와 필수
UTF-8 C++ nested gitlink까지 실제 소스가 있다. runtime에는 Go 정적 amd64 ELF,
같은 tree에서 새로 tsc/Vite build한 Controller, 실행 script와 공개 config 예시,
Go·Wazero NOTICE/x/sys patent·metadata·TagLib/UTFcpp·Controller10개 production
dependency notices 및 원래 logo notices가 들어 있다. Controller build가 desktop
버전 manifest를 참조하는 경계도 source에 포함했다. npm 의존성은 같은 lock의
기존 개발 cache를 읽고 임시 source link는 제거한다. FFmpeg/native worker,
PostgreSQL, Node/Electron/Python/GUI/GPT 실행파일은 runtime에 포함하지 않는다.

run-core.sh는 caller가 공급한 기존 DB/token과 별도 절대 state 경로를 사용한다.
파일에서 secret을 자동으로 읽거나 인증/로그인/원래 서비스 설정을 바꾸지 않는다.
설치 폴더와 state/cache를 분리하고 내부 metadata worker는 같은 Go binary다.
기본 listen은 기존 standalone의127.0.0.1:8781이며 기존proxy 연결은 운영 단계다.

검증 candidate tree `ae42466875fabecacf8c0206b0205167fe16db05`의 runtime archive
14,153,912bytes(약13.50MiB), companion source44,454,838bytes(약42.40MiB)다.
83개 runtime manifest 항목과 manifest 자체, 양쪽 archive SHA256을 검증했다.
Source archive에서 실제 TagLib/UTFcpp/bridge·vendor·Go runtime 소스 존재를
확인했다. 별도 새 폴더에 runtime을 풀어 실제 run-core.sh로 새 합성DB를 초기화,
Controller→scan→속성→tags/cover→playlist 오류·정상CRUD→FLAC 원음SHA→실제
Go 종료/재시작 보존의12개 통합이 통과했다. 새 DB/Go process와 빌드 임시 source,
불완전 이전candidate 및 중복 추출물은 정리하고 검증한 archive와 증거를 보존한다.

source archive와 recipe는 LGPL library를 수정해 WASM을 대체하고 Go binary를
재빌드할 수 있게 제공한다. WASI SDK/CMake/Binaryen 실행·WASM byte-identical
재현은 이번에 확인하지 않았다. Windows, 실제 서비스 계정/운영 환경  DB roles·ACL/
NAS·운영크기 복구/교체·같은 조건 성능·장기 재생은 여전히 미완료다. 이 후보를
운영0.4.0으로 태그하거나 이전 운영본을 삭제하지 않는다. 사용법은
[Linux 실행 안내](../deploy/go-linux/README.ko.md)에 있다.

## SSE 종료·rule 문서 native 실패·전체 Core workload — 2026-10-07

클라이언트가 TCP 알림을 읽지 않을 때 queue만 닫아서는 막힌 write가 끝나지
않는 문제를 고쳤다. request/owner 취소 시 response deadline으로 write를
끊고 callback 종료를 기다린 뒤 handler를 반환한다. frame 전송에만15초 제한을
두며 flush 뒤 해제해 정상 idle SSE의 전체 수명을 제한하지 않는다.
실제 TCP backpressure 종료와16초 idle 뒤 heartbeat/changed를 확인했다.
기존 SSE 계약/인증 refresh/경합을 포함한 영향 범위의 race 검사를 통과했다.

저장 필터와 믹스의 잘못된 body/query/path/method도 standalone501 대신
원래의422/405와 현재 인증401을 반환한다. JSON 구문 오류는 인증 전에,
model/query/path 오류는 인증 뒤 처리한다. pilot byte 전달과 정상 저장·영수증은
유지한다. 원본 FastAPI의165개 추가 HTTP 사례와 실제 PG/race에서 no-store,
민감 입력 미반사·필터/영수증/믹스 무변경을 확인했다. JS/TS 변경은 없다.

새 실제 CLI 통합은256곡 metadata→DB, rule CRUD/receipt, 전체 Python/Go
ABBA 응답·성능, Go 단독 동시 원음/Range/catalog+ticket 갱신+SSE revocation,
실제 재시작·사용자 session 격리·중복 큐·원본 SHA 보존의5단계를 통과했다.
정제 숫자/범위는 [전체 Core workload](performance/Go-full-runtime-candidate-2026-10-07.md).
Linux build/vet 통과, 새 합성 DB와 시험 process/cache/음악은 정리했다.

현재 측정은 개발 VM·합성 HTTP 전송이다. 다른 handler의 상세 실패 계약,
패키지 WASM 실제 rebuild, Windows와
운영 환경 인증/PG roles·ACL/NAS·실제 크기 복구·service 교체/rollback은 남아 있다.
8시간 장기 검증과 타 서비스 성능 비교는 최신 지시로 취소됐다. 기존 관리 연결이
이 실행 환경에 없어218 단계는 진행할 수 없으며 로컬 Go 구현/검증까지 차단하는
사유는 아니다. 운영은 여전히
Python0.3.107이다. 기존 Linux archive는 앞선 source tree의 candidate이며,
이번 변경을 포함한 운영 release로 취급하지 않는다. 전체 목표와0.4.0은 미완료다.


## 공급자·오프라인 목록·가져오기 오류와 스캔 HTTP 원인 — 2026-10-07

공급자 매핑, 오프라인 목록, 가져오기 preview/get/apply의 잘못된 body/path/query와
method를 원래 auth 순서에 맞췄다. standalone501 대신401/403/422/405를 반환하고
pilot에서는 원본 bytes를 복원해 전달한다. preview의24MiB envelope와 apply의64KiB
cap을 보존하며, MusicBee 파일 디코딩 전에 현재 권한을 확인한다.

동기 스캔은 공개 HTTP 실패의 status/detail을 durable owner를 거쳐 유지한다.
설정 변경409가 일반500으로 바뀌지 않는다. scan_jobs progress 내부 envelope를
공개 async 응답에서 제거하므로 기존 진행률과 class-only error label은 유지한다.
wrapper/일반 오류의 private text는 저장하지 않는다. 구현·rollback 차이는
[원본 코드 분석](reference-review.ko.md)에 기록했다.

원본 FastAPI305개 HTTP 사례,1MiB 초과 import의 인증/모델/body cap,
영향 범위 PG/race4.414초와 build/vet를 통과했다. 실제 Go CLI·새 DB의15단계로
스캔→관리자 provider mapping/provenance→중복 entry offline commit/replay→
MusicBee preview/apply/replay→실제 재시작 후 목록/가져오기/태그/커버 보존→
원음 SHA 일치를 확인했다. 시험 DB와 process는 종료·정리했다.
검증 binary SHA256 `3c7cbce15372b3aa3b300daf45b16cdd9b88fc97c1c7aa72f2346e33b87b738c`.

8시간 장기 검증·타 서비스 비교는 취소됐으며 필수 gate가 아니다. 로컬 Go 작업은
진행 중이며운영 환경  접근 부재를 전체 차단으로 취급하지 않는다.218 운영은 아직
Python0.3.107이고 실제 교체/운영 크기 복구/OS 패키징·WASM rebuild는 미완료다.
218 작업에는 원본 Windows/로컬 운영 문서의 기존 승인된 관리 실행 연결이 필요하다.
새 로그인·SSH 설정 변경·비밀 파일 복사 대신 그 실행 환경/도구를 다시 연결한다.


### 현재 source의 Linux 후보 패키지

위 변경을 게시한 커밋 `239b34dd51908207f196dd1cd9fa450eb3e9717e`의 tree
`9210119800ed098e29ef91b61d3223e665156b1e`로 후보를 새로 만들었다.
GOPROXY off/vendor/static Go와 해당 Controller build를 사용했고 runtime83파일,
source archive792개 선택 Git 경로의 원본 byte 일치, TagLib/utfcpp 전체 source와
license, archive SHA와 runtime manifest를 확인했다. 압축에서 꺼낸 별도 Go build와
Controller로 실제 CLI15단계도 통과했다. 시험 DB/process와 중복 중간 파일은 정리했다.

- Runtime:14,157,282bytes, SHA256 `950ba9b6777d9fecdfb8a9ab4342ec05b189bb6a4945cef6455fb2fdb9f462cf`.
- Corresponding source:44,482,972bytes, SHA256 `4e2ea79e9da157c861722fe0bf6e57becfc17b232abff1b8590254ee3976e601`.
- Packaged executable SHA256 `d6b45f66ab197de74e0e9052de35d2a7ebe1f0080b1673f91fa474f28759ca1f`.

현재 후보이며 운영 release/0.4.0/운영 환경  교체를 뜻하지 않는다. WASM은 pinned
embedded checksum과 포함 source를 확인한 상태이며 실제 rebuild 재현은 남아 있다.

## 컬렉션 조회와 등록 API 인증 경계 — 2026-10-07

누락된 `/api/browse/collections/{kind}/{collection_id}`를 Go에 이식했다.
앨범·일반/SMART 목록의 순서, 중복 occurrence, 가용성, revision을 기존 공유
재생큐와 같은 resolver로 계산한다. 페이지 응답에는 JSON/no-store를 명시하고
현재 snapshot과 expected_revision이 다르면409를 반환한다. 정수값인 소수 query와
큰 offset은 원본처럼 처리하며 unavailable 항목은 revision에 포함한다.

원본 Python의76개 collection HTTP fixture에서 적용 가능한 resolver 결과의 전체
metadata/순서/revision을 비교하고, 기존97개 queue source 계약을 함께 검증했다.
등록 API의 인증 없는 요청224개와 수정한19개 handler의 입력/관리자 경계228개,
총452개 원본 HTTP status를 native PG/race에서 확인했다. 실패 guard를 쓰는
아티스트·M3U·source playlist·offline·artwork·lyrics·discovery·라이브러리 등의
영향 범위 저장/경합 검사를 통과했다. source registry의 기존 pilot 오류 소유권과
privacy-safe 메시지를 유지한다. 상세 Pydantic 오류 배열 전체를 동일하게 만든
검증이나 모든 valid payload의 기능 완료를 의미하지 않는다.

실제 Go process와 새 disposable DB의16단계가 통과했다. 스캔·컬렉션 페이지→
중복 재생큐 등록→곡 missing 전환→옛 revision 조회/명령409→저장된 queue와
version/queue_version 무변경→가용성 복구→서버 재시작 보존을 확인했다.
가용성에 따라 바뀌는 HTTP hydration과 DB의 원본 queue 보존을 구분했다.
재생 티켓의 FLAC byte/SHA, 오프라인 목록과 가져오기 receipt도 유지된다.
build/vet 및 diff whitespace 검사를 통과했고 JS/TS는 수정하지 않았다.

이번 Go 소스는 앞서 만든 Linux candidate archive 이후의 변경이다. 운영 환경에는
아직 적용하지 않았고0.4.0은 올리지 않았다. 8시간 검증·타 서비스 비교는 취소
상태이며 WASM rebuild/OS별 실행 검증과 실제 운영 교체가 남아 있다.

### 컬렉션 변경을 포함한 최신 Linux 후보

소스 `8cf9a127c7d1316f3b39b720ea27f24bac21fb14`, tree
`af6ed125fdcb75d67b5d4abdbff7b002c9652d28`로 Linux 정적 Go/Controller를 다시
빌드했다. runtime83개 manifest 파일과 source799개 선택 Git 경로를 검증했다.
고정 TagLib/UTFcpp source와 라이선스, embedded WASM checksum도 유지한다.

- `music-core-go-af6ed125fdcb-linux-amd64.tar.gz`:14,168,701B,
  SHA256 `de4d05e88aea532e56e7cafa116ac21902d637271e1bce8b25037e6ce399f2d4`
- `music-core-go-af6ed125fdcb-source.tar.gz`:44,490,678B,
  SHA256 `32e7cdb8a6d13e51a0c7b13c24c189d82968fa772c81da692a34edb0fa30177a`
- archive 내부 Go SHA256
  `7c57cba302f7248c28d8a72ff770ef3c36955487ad313dd9ffab0f1b9ffb9a3f`

패키지 내부 실행파일/Controller와 새 합성 DB로16단계 통합을 다시 확인했다.
DB/process와 합성 파일/cache/unpacked runtime, 이전92101198 압축본을 정리해
87,353,447B를 제거했다. 현재 압축본·결과·개발 의존성과 사용자 작업은 보존한다.
현재 archive는 검증한 개발 후보이며 실제218 배포나0.4.0 release가 아니다.
WASI SDK/CMake/Binaryen이 이 환경에 없어 WASM 재빌드를 수행하지 않았다.
비Linux 로컬 스캔/metadata adapter는 아직 unsupported이며 Windows 실행 검증도
남는다. 이 범위를 완료로 처리하거나 Linux 검증과 혼동하지 않는다.
새 후보 검증 후 이전 후보의 중복 압축은 제거하고 기존 측정/검증 JSON은 보존했다.
