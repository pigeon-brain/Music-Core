# Go 소스 등록·목록·연결 설정

2026-10-06. 운영 서버는 Python 0.3.107이며 이 문서는 Go 후보 검증 범위다. 원격 소스 등록부터 첫 스캔까지 격리 검증했으며, 로컬 파일 스캔·운영 교체는 남아 있다.

## 이식한 경로

| 경로 | Go 후보 동작 |
|---|---|
| `GET /api/sources` | 관리자 인증 후 목록 조회. 암호문은 SQL에서 선택하거나 응답에 넣지 않는다. |
| `PUT /api/sources/{id}` | 이름·활성 상태·선택적 비밀번호 변경. 활성 소스는 연결 확인 성공 후 저장한다. |
| `POST /api/sources/navidrome` | 관리자 인증·URL/HTTP 동의·계정/이름 정규화·중복 확인. 연결과 읽기 확인 후 라이브러리·소스·첫 queued 작업을 한 번에 저장하고 201을 반환한다. |
| 내부 `ping`·`search3` 확인 | 공유 HTTP runtime, POST salted MD5, 리디렉션 거절. 등록은 ping 다음 songCount=1/albumCount=0/artistCount=0 search3를 확인한다. |

기존 Python Pydantic 모델·URL 정규화·실제 FastAPI 응답을 합성 fixture로 추출했다. 누락/null 비밀번호는 기존 암호문을 유지한다. 비활성화는 연결하지 않으며 암호문을 읽을 수 없는 소스도 비활성화할 수 있다. 비밀번호는 라이브러리 ID에 묶인 기존 Fernet 형식이며 Python→Go와 Go→Python 복호화를 확인했다.

연결 확인 전 읽기 트랜잭션을 닫는다. 성공 후 새 트랜잭션에서 관리자 권한·소스 설정·generation·라이브러리 이름·스캔 상태를 다시 확인한다. 소스와 라이브러리 행을 잠그고 비밀번호·활성 상태·generation·이름을 함께 저장한다. 동시 요청 하나가 저장되면 이전 스냅샷의 요청은 409다. 기존 Python의 동시 덮어쓰기를 그대로 가져오지 않았다.

등록도 확인 중 DB 연결을 반환하고 저장 직전 다시 인증한다. 같은 URL·계정의 동시 등록은 DB unique key로 한 건만 저장하며 다른 요청의 임시 라이브러리도 rollback한다. 기존 Python은 소스를 commit한 뒤 `scans.submit`을 별도로 호출해 작업 저장 실패 시 빈 소스만 남는다. Go는 세 행을 같은 트랜잭션에서 저장하며 실제 job 제약 실패로 모두 사라지는 것을 검증했다. 입력과 암호문을 반환하지 않고 등록 응답의 job은 기존 `/scans`의 저장 형식을 사용한다.

## 자원·실패 경계

- 확인 요청은 runtime 전체에서 동시 2개다. 대기 중에는 DB 연결과 응답 버퍼를 보유하지 않는다.
- 확인 호출마다 대기 포함 전체 15초, 응답 헤더와 각 body read 유휴 5초, 압축 전후 각각 8MiB를 제한한다. 등록의 ping·search3는 각각 15초이며 등록 전체 45초 안에 DB 저장을 마친다. gzip·zlib·raw deflate를 지원한다.
- 요청 취소와 runtime 종료는 대기·네트워크 작업을 취소한다. 연결 실패·종료·DB 쓰기 실패 때 새 설정이 일부 저장되지 않는다.
- queued/running 스캔 중 설정을 거절하고 저장 직전에도 재확인한다. [Go 원격 스캔 제출자](go-scan-jobs.ko.md)도 같은 라이브러리 행 잠금을 사용한다. 연결 확인 중 제출된 queued 작업을 실제 PostgreSQL에서 확인해 늦은 설정 저장이 409인 것을 검증했다.
- 비밀번호·URL·제공자 오류 원문은 실패 응답에 넣지 않는다. 제공자 오류 코드는 0~999 정수만 표시하며 다른 값은 `unknown`이다.

## 확인 결과

### 등록부터 첫 Go 스캔

Linux 실제 TLS/HTTP + 새 빈 임시 PostgreSQL에서 관련 검사 **1,103 PASS, 0 FAIL, 0 SKIP**이다. 상위 검사 40개와 하위 검사의 합이며 HTTP 요청 수나 서로 다른 등록 수가 아니다. 기존 소스·스캔 회귀 검사도 포함한다. [등록 검사 이름·소스/바이너리 SHA·정리 증거](performance/Go-source-registration-2026-10-06.json).

| 검사 | 근거 |
|---|---|
| 실제 Python 등록 경로 38개 | 모델/인증·201 응답·정규화·저장 값·제공자 순서·HTTP 동의·중복·오류와 secret-safe 422. 네 가지 성공 사례의 job·라이브러리·암호 복호화를 비교했다. |
| Go 실제 제공자·DB | TLS/HTTP POST·salt/MD5·ping→search3·읽기 중 DB 연결 반환·저장 전 빈 상태·SQL 제약 rollback·동시 등록 201/409에 대응하는 저장 결과. |
| 수명·권한 | 요청 취소·스캔 owner 종료·연결 확인 후 관리자 인증 변경 때 세 행을 저장하지 않는다. 잘못된 모델과 missing/reader 인증이 겹치는 401/403 순서도 비교했다. |
| 첫 스캔 | 등록 응답의 실제 queued ID를 Go worker가 처리해 합성 곡 3개·관계·보고서·작업 complete를 저장했다. |
| 응답 헤더 | 201/202를 한 번만 기록해 Content-Length·압축 관련 헤더가 status 이후 유실되지 않게 했다. |

등록은 기존과 같이 search3의 성공 envelope를 확인하며 검색 내용 전체를 검증하는 단계는 아니다. malformed searchResult3가 status=ok이면 등록 가능하고 실제 스캔에서 별도 거절한다. malformed error 배열의 Python AttributeError는 Go에서 원문 없는 JSON 500으로 처리한다. SQL 큐에는 Python 메모리 pending 목록이 없다. 이 차이들을 완전한 내부 상태 일치로 표현하지 않는다.

Windows 순수 계약·컴파일·vet와 Linux 컴파일·vet를 통과했다. 실제 DB 검증은 Linux며 운영 교체·전체 성능 개선 측정은 아니다.

소스 커밋 `4467403`의 비공개 GitHub 게시·원격 SHA를 확인했다. 서버 임시 DB·프로세스·작업 폴더를 정리했고, Windows CIM과 실행 중인 WSL의 사용 여부·검증 바이너리 SHA를 확인한 뒤 이번 로컬 실행파일/전송 스크립트 **2개·47.00MiB**를 삭제했다. 추가 구버전 정리 대상과 오류는 없다. 현재 설치본·소스·개발 의존성·검사 기록은 보존한다.

### 이전 목록·설정 단계

Linux 실제 TCP + 신규 빈 임시 PostgreSQL: **325 PASS, 0 FAIL, 0 SKIP**. 상위·하위 검사 수의 합이며 독립 HTTP 요청 325회를 뜻하지 않는다.

| 검사 | 범위 |
|---|---|
| 실제 Python 입력 | 모델 164개, URL 60개, 비밀번호 길이 7개 |
| 실제 Python 설정 경로 | PUT 23개 응답·저장 상태·제공자 호출 횟수, GET 목록·빈 목록 |
| 제공자 TCP | Python adapter fixture 42개, 압축·8MiB 경계·salt/POST·리디렉션·Unicode |
| 트랜잭션·권한 | 관리자/일반 owner 계정 구분, 늦은 설정·비밀번호·스캔 변경, 동시 업데이트 200/409, SQL 제약 실패 시 전체 rollback |
| 수명·자원 | 네트워크 확인 중 DB 연결 반환, 요청/owner 취소, 동시 2개·대기 종료, 실제 TCP 유휴 5초·가상 시간 전체 15초 |
| 암호화 | 양방향 Python/Go Fernet, 다른 라이브러리·키 거절 |

Windows 순수 입력·제공자·암호화와 기존 remote runtime 검사를 통과했고 Windows/Linux 컴파일·vet를 확인했다. DB 쓰기 검증은 Linux다. race 검사는 CGO 도구체인이 없어 실행하지 않았으며 경합은 실제 동시 HTTP·취소 사례로 확인했다. 이 검사는 HTTP 성능·서버 전체 USS/RSS 개선 측정이 아니다.

서버 측 임시 프로세스·DB 0개, 임시 폴더 삭제를 확인했다. 소스 커밋 `b28b2f5`를 GitHub에 게시하고 원격 SHA를 확인한 뒤 Windows CIM과 실행 중인 모든 WSL의 exe/cwd/fd/maps/cmdline 참조를 검사했다. 로컬 검사 실행파일과 일회용 전송 도구 2개, **46.22MiB**를 삭제했다. 현재 설치본·후보 소스·의존성·검사 기록은 보존했다. [검사 이름·SHA·정리 증거](performance/Go-source-registry-2026-10-06.json).

## 남은 전환

로컬 파일 스캔·재조정·감시, 스캔 설정/커버 예열, 운영 활성화·OS 패키징은 남아 있다. 기존/신규 원격 소스의 작업자·제출/재시작 복구·카탈로그 원자 갱신은 [후보 검증](go-scan-jobs.ko.md)을 마쳤다. runtime이 없는 일반 pilot에서는 등록과 스캔 제출을 Go가 처리하지 않는다.

일반 CLI는 remote runtime을 활성화하지 않는다. PUT에 runtime이 없거나 미지원 소스 종류/URL, 1MiB 초과 본문·다른 Content-Type이면 pilot에 남긴다. Python이 정규화하는 비정형 URL 6개는 Go HTTP 전송과 호환되지 않는다. 요청 JSON의 BOM/UTF16·단독 surrogate는 일반 422, 제공자 응답의 NaN/Infinity·단독 surrogate와 br/zstd는 미지원이다. 독립 실행 전 이 호환 경계·HEAD/405도 정리해야 한다.

[전체 전환 상태](go-server-migration.ko.md)를 유지한다. 0.4.0은 실제 운영 Go 교체 검증 후 올린다.
