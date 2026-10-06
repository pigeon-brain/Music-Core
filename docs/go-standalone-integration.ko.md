# 독립 Go 서버 통합 후보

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
Alembic 스키마를 적용한다. 현재 standalone 실행에 Python 서버는 필요 없지만
**DB 초기화/마이그레이션은 아직 Python Alembic 의존**이다.

```sh
cd server-go
go build -o ../output/music-core-go .
cd ..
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

- Controller가 사용하는 미이식 API와 background owner, 특히 원격 재생목록
  연결/동기화, provenance/관리·외부 provider 계약의 구현과 통합 검증.
- 빈 로컬 루트/연결 상실, 수동 재조정 충돌·다중 판본·identity/evidence 사례.
- FFmpeg 변환·커버, 권한·DB 복구·동일 조건 HTTP/CPU/USS/RSS 비교,
  Python 없이 DB 초기화 가능한 패키징과 Windows/Linux/Android 어댑터 검증.
- embedded library의 complete corresponding source, 고정 TagLib submodule,
  license·rebuild 자료를 배포물에 포함. [TagLib 출처/조건](../server-go/internal/metadatalib/UPSTREAM.md).
- 운영 교체·롤백과 필요한 실검증 완료 후에만 0.4.0. 보류한 휴대폰·차량·
  장시간 검증과 전체 제품 목표는 계속 미완료다.
