# Go Core의 Linux 운영 전환

2026-10-08 UTC. Linux 음악 서버는 독립 Go Core로 교체했고, 전용 비특권 LXC로
이전했다. PostgreSQL과 공통 React Controller를 유지한다. 기존 음악 서버의
Tailscale 신원과 HTTPS 인증서를 서비스 중복 실행 없이 이전해 접속 주소도 유지했다.
원래 VM은 서비스와 자동 시작을 끄고 전원을 종료했다. 디스크와 최신 전체 백업은
복구용으로 보존한다.

## 곡 조회 문자셋 수정과 운영 DB 교체

후속 실제 사용에서 일반 곡·좋아요·즐겨 듣는 곡·앨범 수록곡 조회가
`SQLSTATE 22P05`로 실패하는 사례를 확인했다. 운영 DB의 문자셋이 `SQL_ASCII`여서
한글·일본어 등의 JSON Unicode 이스케이프를 jsonb로 변환하지 못하는 원인이다.
토큰 변경이나 사용자 JSON 원본 삭제로 해결할 문제가 아니다.

운영 서비스를 중지하고 최종 cold dump를 새 UTF8 DB에 복원해 실제 교체했다.
42개 테이블의 87,734행을 타입을 보존한 JSON 전체 SHA-256·행 수로 대조했으며,
모든 시퀀스의 `last_value`와 `is_called`도 일치했다. DB 이름을 교체하기 전에
전체 일치를 확인했고 원래 SQL_ASCII DB와 cold dump는 복구용으로 보존했다.
기존 API 토큰·권한·폐기 상태도 같은 행으로 유지했으며 새 토큰을 발급하지 않았다.

서비스 재시작 후 같은 운영 실행본에서 일반 곡·좋아요·즐겨 듣는 곡·일본어 검색·
앨범 수록곡 조회가 통과했다. 기존 HTTPS 인증서 검증을 켠 경로에서도 같은 토큰으로
좋아요·즐겨 듣는 곡과 사용자가 오류를 보고한 일본어 앨범의 6개 수록곡을 조회했다.
Controller와 실제 NAS 원본 전체 SHA-256·HTTP Range도 확인했다. 검사는 운영
컨테이너에서 기존 Tailscale 자기 주소를 통해 실행했으며 휴대폰 실기기 검증을
완료한 것으로 해석하지 않는다.
새 설치에서는 기본 template의 문자셋을 그대로 물려받지 말고
`createdb --template=template0 --encoding=UTF8 --lc-collate=C --lc-ctype=C`
옵션과 서버용 DB 소유자를 명시한다. SQL_ASCII를 UTF8로 바꾼 것으로 가정하거나
`pg_database` 카탈로그를 직접 수정하지 않는다.

재발 방지 코드에서는 standalone 시작과 DB 초기화 전에 실제 `server_encoding`을
조회해 UTF8을 요구한다. 지원하지 않는 문자셋이면 스키마 쓰기나 runtime worker
시작 전에 설명과 함께 거부하며 DB는 수정하지 않는다. 이 검사를 추가한 새 바이너리는
아직 운영에 배포하지 않았다. 이번 수정은 DB 교체이며 아래 운영 실행본은 유지한다.

별도 PostgreSQL의 SQL_ASCII DB에서 Unicode JSON 변환의 `22P05` 오류를 재현하고,
초기화·시작 거부 후 기존 테이블과 JSON 원문이 보존되는 것을 확인했다. UTF8 DB에서는
실제 초기화/시작 검사와 좋아요 곡 조회에서 한글·일본어·이모지 메타데이터가 통과했다.
같이 영향을 받는 초기화의 반복 실행·비어 있지 않은 스키마 거부·DDL rollback·소유권
잠금 검사도 통과했다. 해당 검사는 실제 PostgreSQL에서 실행했으며 skip하지 않았다.
`go build ./...`와 `go vet ./...`도 통과했다.

## 실제 적용한 실행본

- 소스 커밋: `cceb8a512bbe068b986a55c3e5363af02060cc71`.
- 소스 트리: `0a3002a51fb62d8f1f14213049f1dc17a417ff74`.
- Linux amd64 런타임 SHA-256:
  `6ede799f6ea30cce846fb2ca8d8ae7af219e1b20f59bc3149c0d28af45925882`.
- 바이너리 SHA-256:
  `2aab589e704fce92a61c4044c421d7e77465121cde51c697fbde4d939d7dd8bc`.
- Debian 13, PostgreSQL 17.11, Go standalone, Tailscale 1.102.4.
- 비특권 컨테이너: 2 CPU, RAM 1 GiB, swap 512 MiB, 전용 디스크 16 GiB.
  NAS 음원은 읽기 전용 호스트 바인드로 제공하며 컨테이너 백업 대상에서 제외한다.
- Core는 비관리자 서비스 계정과 기존 systemd 샌드박스로 실행한다.
  DB는 로컬 Unix 소켓의 peer 인증을 사용하며 Python HTTP fallback은 생성하지 않는다.

## 데이터와 실제 재생 검증

운영 VM의 PostgreSQL은 실제로 17.11이었다. 기존 스키마의 PG17/18 NOT NULL
카탈로그 표현 차이를 고친 뒤 원래 Python DB의 모든 40개 테이블을 행 해시로
대조해 Go로 교체했다. Go 운영을 LXC로 이전할 때는 원래 서버를 먼저 중지하고
최신 DB의 모든 42개 테이블을 복구 후 대조했다. 실행본 83개 파일도 SHA-256과
크기로 확인했다.

기존 관리자 인증, 라이브러리/재생목록/세션 ID, 재생목록 항목과 버전, 실제 큐와
큐 버전, Controller, 실제 NAS 원본 전체 SHA와 HTTP Range, 기존 로컬 신뢰 접속과
무인증 Host 위조 거절을 확인했다. 가용 음원 8,763개의 크기·mtime·접근 권한과
기존 missing 95개를 확인했고, 32개 원본의 전체 SHA를 대조했다. 검증 후 컨테이너
네임스페이스에 맞게 라이브러리 root identity만 재설정했다.

읽기 전용 NAS FD를 SCM_RIGHTS로 전달하는 Go metadata worker와 TagLib WASM을
실제 서비스 샌드박스에서 실행했다. 실제 Go 출력 임대에서 FFmpeg MP3 변환,
ffprobe 결과와 Range 전송도 확인했으며 시험용 세션/프로필은 정리했다.

Core와 Tailscale 재시작 후에도 동일한 검증을 통과했다. 기존 HTTPS 호스트명을
SNI로 사용하고 인증서 검증을 켜 관리자 인증, Controller, 실제 원본 음원 SHA와
Range를 확인했다. 이 HTTPS 검사는 컨테이너에서 기존 Tailscale 자기 주소로
실행했다. 휴대폰 실기기나 모든 외부 클라이언트의 DNS 동작을 확인한 것으로
해석하지 않는다. 컨테이너 OS 자체의 MagicDNS 이름 조회는 현재 되지 않으며,
같은 제약이 이전 VM에도 있었다.

## 백업과 복구

최종 운영 컨테이너 전체를 기존 NAS 백업 저장소에 저장한 뒤, 새로 만든 별도
시험 컨테이너에 실제 복구했다. 시험 컨테이너는 NIC를 차단하고 복제 Tailscale을
중지해 운영 서버와 같은 신원이 동시에 접속하지 않게 했다. 복구된 83개 런타임,
PostgreSQL revision `c81925a30f62`, 42개 테이블, 기존 인증과 실제 NAS 원본 재생을
확인했다. 서비스 인증 파일의 비공개 권한과 원래 호스트명 HTTPS 인증서의 유효성도
확인했다. 원래 VM의 최신 전체 백업 하나를 보호해 보존하고 이전 백업은 정리했다.
기존 Proxmox 자동 백업 작업의 대상만 원래 VM에서 새 LXC로 교체했다. NAS에
화·금 23:30(Asia/Seoul), snapshot/zstd로 백업하고 최근 4개를 유지한다. 다른
게스트의 백업 설정은 유지했다. 임시 복구시험 컨테이너는 검증 후 삭제했다.

운영 재시작과 백업은 개발 VM의 전용 SSH 키와 대상에 한정한 Proxmox API 토큰으로
관리한다. 원본의 개인 SSH·GitHub·Codex 인증은 복사하지 않았다. 인증값·사설 주소·
실제 사용자 DB·원본 음악은 저장소나 배포 산출물에 포함하지 않는다.

## 완료 범위와 남은 작업

Linux의 실제 서버 교체와 전용 LXC 이전, 운영 UTF8 DB 교체는 완료했다. 전체 제품
목표와 0.4.0 출시는 아직 완료하지 않았다. Windows 내장 Go Core·공통 Controller의
실제 앱 실행·조회·재생·저장된 DPAPI 토큰 복호화·재시작 및 후보 산출물 검증은
[패키징 문서](desktop-go-package.ko.md)에 기록했다. 사용자 설치본 전환과
플랫폼별 설치/업데이트 적용은 남아 있다. metadata WASM은 고정 소스와
하위 모듈에서 실제 재빌드했고 기존 520,717바이트 배포 파일과 SHA-256이 완전히
일치했다. 재빌드 모듈의 읽기·취소·오류 복구·메모리 제한 검사도 통과했다.
도구 버전·체크섬·재현 명령은 [출처 문서](../server-go/internal/metadatalib/UPSTREAM.md)에 있다.
휴대폰 실기기 검증은 보류 상태로 유지한다. 사용자가 취소한 8시간 장기 재생과
타 서비스 성능 비교를 완료 조건으로 다시 넣지 않는다.

재시작 직후 Go RSS 약 24 MiB는 단일 시점의 프로세스 관찰이다. 컨테이너 전체
메모리는 PostgreSQL·Tailscale·OS·파일 캐시를 포함하므로 서로 구분하고, 이 수치를
Navidrome과 동일 조건으로 비교한 개선율로 표현하지 않는다.
