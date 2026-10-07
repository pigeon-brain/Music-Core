# 기존 데스크톱 SQLite를 Go PostgreSQL로 이전

기존 `local-core/library.db`와 `core.key`를 보존하면서 새 UTF8 PostgreSQL DB로
옮기는 일회성 도구다. 실행 중인 Python Core의 대체 서버는 Go이며, Python은
닫힌 SQLite의 안전한 내보내기에만 사용한다. PostgreSQL/FFmpeg는 별도 설치다.
사용자 Windows 설치본에 적용한 것으로 간주하지 않는다.

## 절차

1. 기존 앱과 내장 Core를 정상 종료하고 별도로 백업한다. 비어 있지 않은 WAL/
   journal이 있으면 내보내기를 거부한다. 파일을 임의로 삭제하지 말고 기존 Core의
   정상 종료/checkpoint부터 확인한다. 기존 DB·음악·key를 새 배포 파일로 덮어쓰지 않는다.
2. 새 PostgreSQL UTF8 DB와 기존 계정을 준비한다. `MUSIC_DATABASE_URL`에는
   새 대상 연결을, `MUSIC_CORE_TOKEN`에는 기존 `core.key` 값을 비공개 환경 변수로
   넣는다. 대화/로그에 출력하지 않는다. 기존 서버의 자동 연결 토큰을 교체하지 않는다.
3. 소스에서는 `python scripts/export_desktop_sqlite.py --database <기존DB>
   --key-file <기존key> --output-dir <존재하지_않는_새폴더>`를 실행한다.
   서버 ZIP에서는 `tools/export_desktop_sqlite.py`를 사용한다. Python 3.11 이상
   표준 라이브러리만 사용한다. 새 폴더에는 원본의 private backup, transfer.ndjson,
   SHA256 manifest가 생긴다. 이 폴더는 사용자 데이터이므로 GitHub에 올리지 않는다.
4. Go 실행 파일로 `--initialize-database`를 먼저 실행한다. 이어
   `--import-desktop-snapshot <transfer.ndjson> --desktop-snapshot-sha256 <manifest의snapshot_sha256>`을
   실행한다. 두 명령은 별도 실행이며 대상의 업무 테이블 41개가 모두 비어 있어야 한다.
   실행 중인 Go owner, 기존 행, 모르는 schema, 잘못된 key/SHA, 잘린 snapshot이면
   가져오기를 거부한다. 운영 DB를 자동 초기화하거나 기존 행을 지우지 않는다.
5. 가져오기 프로세스 종료 코드 0과 stdout의 `verified:true` JSON을 함께 확인한다.
   이 JSON을 **원래 프로필**의 `local-core/postgres-import.json`에 UTF8(BOM 없음)으로
   저장한다. JSON에는 token/연결 문자열 대신 fingerprint가 들어 있다. stdout을
   저장하는 데 실패했거나 commit 성공이 불확실하면 다시 덮어쓰지 말고 대상 DB를
   확인한다. 원본 SQLite는 그대로 남는다. 성공 receipt 없이 Go 실행을 허용하지 않는다.
6. 데스크톱 Go opt-in 설정에 같은 대상 DB, 새 Go 실행 파일과 공통 Controller를
   지정한다. 원본 폴더가 같은 OS에서 유지되어야 한다. 앱에서 곡·좋아요·재생목록·
   원본 재생·정상 종료/재시작을 확인한다. Go로 쓴 뒤 Python을 다시 켜면 두 DB는
   별개로 변경되므로 자동 양방향 동기화나 무손실 rollback을 약속하지 않는다.

## 보존과 실패 처리

고정 Alembic head `c81925a30f62`의 41개 업무 테이블을 컬럼 **이름**으로 매핑한다.
기존 SQLite에는 Alembic marker가 없고 물리적 컬럼 순서도 PostgreSQL과 다르다.
알려진 additive 컬럼 세 개의 누락만 snapshot에서 기본값으로 채운다. 원본 schema는
수정하지 않는다. 미지원 원본은 별도 복사본에서 기존 버전의 migration부터 확인한다.

가져오기는 FK/PK를 켠 상태의 단일 PostgreSQL transaction이다. 42개 테이블을
잠그고 empty 확인→COPY→전체 SHA→41개 테이블의 count/typed row fingerprint를
재독해한 뒤 commit한다. 실패는 전체 rollback한다. Unicode, SQL NULL/JSON null,
64비트 정수, 큰 JSON 숫자, binary cover, 중복 playlist occurrence와 sealed provider
ciphertext를 보존한다. JSON의 키 순서/숫자 표기는 의미 기준으로 비교한다.

기존 로컬 key의 fingerprint와 대상 연결 문자열 fingerprint를 receipt에 묶는다.
데스크톱 실행기는 receipt와 원본 SQLite SHA를 확인하며 nonempty WAL/journal이나
원본 변경이 생기면 Go 시작을 거부한다. 이 receipt는 같은 사용자의 데이터 이전
증거이며 새 인증 수단이 아니다. 이전 뒤 snapshot/legacy 복사본의 정리는 실제 앱과
백업 검증 이후에만 한다. 사용자 원본/키는 이 도구가 삭제하지 않는다.

## 실제 검증 범위

원래 SQLAlchemy 모델에서 생성한 41개 테이블의 합성 SQLite와 15개 행을 사용한다.
Unicode/큰 숫자/좋아요/별점/재생 기록/중복 큐와 목록/BLOB/비활성 원격 소스를
포함한다. Linux 실제 Go child에서 이전→조회→WAV 전체 바이트 재생→종료/재시작,
SQLite/key 바이트 보존과 원본/WAL 변경 거부를 확인했다. 잘못된 key, 늦은 SHA
오류, 잘린 입력/추가 행, 실행 중 owner, 기존 대상 행 보존은 실제 PostgreSQL
transaction으로 검사한다. Windows CI에도 같은 fresh DB/fixture/추출 ZIP 실행을
연결했다. Windows CI 결과 및 사용자 실제 설치 적용은 별도로 기록한다.

Windows의 첫 native 실행에서는 sqlite3 Connection 컨텍스트가 transaction만
끝내고 핸들을 닫지 않아 자체 fixture 정리가 실패했다. exporter·fixture·시험에서
`contextlib.closing`으로 실제 연결을 닫도록 수정했으며 실패 시 private 출력 정리도
연결 종료 이후에 실행한다. 최종 native 결과는 별도 기록한다.

입력 제한은 전체 transfer 64GiB, 한 NDJSON 행 64MiB다. 유효하지 않은 Unicode,
비유한 float 또는 JSON 숫자 길이/지수 제한을 넘는 값도 가져오기를 거부한다.
대형 artwork 등으로 제한에 걸리면 원본은 그대로 남으며 별도 이전 검토가 필요하다.


## 최종 Windows native 결과

소스 `6d554a921ec9ee2c78406ce4f1aae95cf64a25ef`, tree
`9383acbc75d598589243e7edcfd08c344d65158e`의
[Windows CI 37694080763](https://github.com/kimwoo666/Music-Core/actions/runs/37694080763)가
성공했다. 실제 Windows 빌드/vet, stdlib exporter 두 시험, Go PASS 기록 105개
(skip/fail 0, canonical 시험은 두 단계에서 실행), 추출 ZIP CLI 여섯 흐름과
기존 desktop child 네 흐름, 새 SQLite 이전 child 네 흐름을 확인했다.
Windows PostgreSQL 17에서도 늦은 SHA 실패의 전부 rollback, owner/기존 데이터
거부, 41개 테이블의 typed readback과 Unicode/큰 숫자/BLOB/sealed bytes 보존을
통과했다. 이전한 DB로 실제 Go child를 시작해 WAV 전체 바이트를 재생하고
정상 종료/재시작 후 key/SQLite/좋아요를 확인했다. 새 source WAL/base 변경은
Go 시작을 거부했다. 시험 cluster와 임시 파일도 종료/정리했다.

별도 Linux cross-build Windows 후보 ZIP은 86개 manifest와 SHA를 검증했다.
runtime SHA256 `9d0f04d2ad06eface89395570cd1a12f73df232e526ad1e9759c832d8978ee0d`,
대응 source archive SHA256 `ac09034eadcb294062e677299de299e715cfce3e1c3e7c43b307f7387ef00a74`다.
이 ZIP 자체를 사용자 Windows에서 설치/실행한 결과와 CI가 같은 소스로 직접
만든 ZIP의 실행 결과를 구분한다. 사용자 앱/실제 DB 전환, PostgreSQL 제공,
전체 Go 완료와 0.4.0 출시가 완료된 것은 아니다.
