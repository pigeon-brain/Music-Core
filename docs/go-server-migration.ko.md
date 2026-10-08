# Go 서버 전환: 조회·원본 전송·평가·태그·청취 저장 단계

2026-10-08 현재: PostgreSQL을 유지하며 Linux 운영 서버를 독립 Go Core로 교체하고
새 전용 비특권 LXC로 이전했다. 기존 DB·인증·재생목록·큐와 NAS 원본 재생,
기존 Tailscale HTTPS 주소, 서비스 재시작과 실제 독립 백업 복구를 확인했다.
운영 UTF8 DB 교체와 실제 조회·기존 HTTPS 음원 전송도 확인했다. 0.4.0의
서버 전환 조건은 충족했으며 버전 동기화·산출물·태그/Release 발행은 아직 남아 있다.
Windows 내장 Core 후보는 실제 앱까지 검증했지만 사용자 설치본 전환은 별도
미완료다. 전체 제품 목표와 0.4.0 출시를 같은 완료 조건으로 취급하지 않는다.
현재 운영 적용 범위는 [Linux 운영 전환](go-operating-linux.ko.md),
API별 통합 범위는 [독립 서버 통합 기록](go-standalone-integration.ko.md)에 있다.
8시간 장기 검증과 타 서비스 성능 비교는 취소돼 완료 조건에 포함하지 않는다.
아래 단계별 기록의 당시 미완료 설명은 후속 통합 기록과 구분한다.

## 구현한 경계

- Go `GET /api/sources`·`PUT /api/sources/{id}` 후보를 검증했다. 관리자 권한·Fernet 호환·스캔 차단·실패 rollback·저장 직전 설정 재확인과 동시 2개 제공자 확인을 처리한다. [소스 계약·미지원 경계](go-sources.ko.md).
- `POST /api/sources/navidrome`도 후보 검증했다. 등록 전 ping/읽기 확인을 DB 밖에서 수행하고 라이브러리·소스·첫 queued 작업을 원자 저장한다. 실제 Python 등록 경로 38개·동시 등록·취소/늦은 인증·SQL 실패·새 소스의 실제 첫 worker 스캔을 포함해 관련 1,103 PASS, 0 SKIP이다. 기본 CLI와 운영 owner는 아직 바꾸지 않았다. [등록 계약·차이·증거](go-sources.ko.md).
- 기존 원격 소스의 Go 스캔 owner·작업 제출/조회·재시작 복구·durable 큐와 정기 예약도 후보 검증했다. 원격 메타데이터는 임시 디스크에 준비하고 아티스트·검색·missing·재생 revision·작업 완료를 원자 저장한다. Linux 새 빈 PostgreSQL·합성 TCP에서 최초 관련 980 PASS, 0 FAIL/0 SKIP이며 위 등록 단계에서도 회귀 검증했다. 로컬 파일 스캔과 운영 owner 활성화는 남는다. [계약·의도한 차이·자원 경계](go-scan-jobs.ko.md).
- Go가 `GET /api/browse/albums`의 인증·권한·필터·11가지 정렬·페이지 조회를 처리한다. `/go/health`는 `full_core_migrated: false`를 반환한다.
- `POST /api/catalog/query`의 곡 조회도 Go 후보로 연결했다. 7종 정렬·검색·구조화 아티스트/발매·스마트 규칙·사용자 기록·가용성·개수/페이지 계약을 읽기 전용 PostgreSQL에서 처리한다. 선택한 페이지의 메타데이터만 복원하며 전체 곡 객체를 캐시하지 않는다. 아직 잘못된 요청의 상세 검증 응답·1MiB 초과 본문·순환 발매 연결은 기존 Python 경로를 사용한다.
- Linux 원본 파일의 `POST /api/assets/{id}/playback-ticket`, `GET/HEAD /api/assets/{id}/stream`, `GET/HEAD /api/media/{id}?ticket=…`를 Go 후보로 연결했다. HMAC·만료·현재 토큰 권한·출력 임대/프리로드 조건과 루트 identity·크기·mtime을 확인한다. 검증한 파일 핸들로 Range/HEAD를 전송하며 DB 연결은 전송 전에 반환한다. 등록 원격 원본과 로컬/원격 FFmpeg 변환은 이후 격리 Go owner에서 검증했다. Linux 외 파일 접근·ticket 누락 검증은 아직 Python 경로다.
- 곡·앨범 `GET/PATCH …/preferences`를 Go 후보로 연결했다. 녹음별 곡 평가·별도 앨범 평가·외부 병합·부분 수정/삭제·버전 CAS·곡의 오프라인 영수증을 기존 스키마에 저장한다. Python과 영수증 해시/응답을 상호 재사용하며 충돌 때 평가/영수증을 함께 rollback한다. 잘못된 입력의 상세 검증·1MiB 초과 본문·순환 redirect는 아직 Python 경로다.
- `PUT /api/assets/{id}/user-tags`, `POST /api/history`, `POST /api/offline/history`를 Go 후보로 연결했다. 태그 CAS/검색 인덱스의 원자 저장, 청취 이벤트 ID 중복 방지, 오프라인 누적 진행률의 증가만 허용하는 SQL 갱신을 구현했다. 잘못된 입력의 상세 검증·1MiB 초과 본문·RFC3339 외 허용 시각 표현은 아직 Python 경로다.
- `GET /api/browse/artists`와 `GET /api/browse/artists/{id}`를 Go 후보로 연결했다. 저장된 참여자 관계·역할·별칭·redirect·권한으로 목록과 로컬 정보를 읽는다. 태그를 단어별로 재분리하거나 외부 정보를 자동 조회하지 않는다. 무검색 목록의 작은 요약만 4MiB·최대 4권한 범위로 보관하며 매 요청의 인증과 라이브러리 revision/status를 다시 확인한다. 검색·상세는 SQL에서 읽고, 상세 입력 오류와 일부 비정형 메타데이터는 아직 Python 경로다.
- 기본 CLI는 아직 Python 연동 pilot이다. 전달된 `Forwarded`, `X-Forwarded-*`, Tailscale 신원 헤더를 제거해 로컬 소유자 권한으로 승격되지 않게 한다. 아래 재생 HTTP·로컬 변환은 별도 격리 owner에서 검증했다. 파일 스캔·목록 이관/동기화·백업 등은 남았다.
- 공유 재생의 명령·영수증 저장과 음질 정책을 Go 내부 서비스로 구현했다. 실제 Python 입력953개·상태226개·음질346개와 격리 PostgreSQL의40개 동시 명령·원자 rollback을 검증했다. 세션 목록 외 HTTP 재생 API·출력 소유권·운영 교체는 아직 연결하지 않았다. [구현·검사·남은 경계](go-playback-storage.ko.md).
- 소스·세션 응답·claim/report·청취 원자 저장·복구와 준비 승인/SSE 모듈을 추가했다. 출력 입력1,726개·소스97개·조회70개·출력 상태152개·준비 승인110개·SSE86단계와 격리 DB의20개 동시 보고를 확인했다. 실제 HTTP 출력 소유자 연결과 운영 교체·성능 측정은 남았다. 서버 전환 후 Windows·Linux·Android를 함께 배포한다. [검사와 다음 경계](go-playback-output.ko.md).
- 세션 생성·음질 설정 CAS·Linux 원본의 prepare/transition 저장을 연결했다. Python 세션24개·음질47단계·전환60개/준비3개·AutoDJ187개를 비교했으며, 격리 DB의40개 생성·16개 음질 CAS·실제 전환/청취 저장·원본 변경과 영수증 실패 rollback을 검증했다. [검사와 당시 범위](go-playback-transitions.ko.md).
- 이어서 세션·명령·claim/report·quality/ticket·prepare/transition·SSE를 Go HTTP owner에 연결했다. Python 재생 HTTP 없이 실제 Linux FFprobe·FFmpeg·MP3/FLAC 변환·완료 Range/HEAD·취소/종료와 임시 PostgreSQL 저장을 검증했다. 기본 CLI와 운영 소유자는 아직 전환하지 않았다. 이후 AutoDJ 설정 PUT·참조 권한·CAS/영수증 저장과 독립 추천 계약도 검증했다. 추천 소스 조합/Preview HTTP와 자동 보충/스케줄러도 격리 검증했다. 원격 소스와 나머지 서버 경계로 이어간다. [Go Preview](go-discovery-preview.ko.md). [AutoDJ 저장](go-autodj-storage.ko.md). [자동 보충·스케줄러](go-autodj-refill.ko.md). [현재 검증·제한](go-playback-http.ko.md).
- 원격 오프라인 prepare·검증 SHA/크기 저장·캐시 다운로드와 Linux 로컬 content를 연결했다. 빈 임시 DB·합성 원본으로 실제 HTTP/FD, 권한/소스 변경·재다운로드·종료를 검증했다. [범위·차이·검증](go-remote-offline.ko.md). 이어서 정상 manifest 요청의 곡/일반·스마트 목록·중복 순서·선호·revision을 이식했다. Python 전체 응답 비교와 실제 Linux DB/HTTP의 중복·고유 5,000곡·권한·원본 변경을 확인했다. [manifest 검증](go-offline-manifest.ko.md).
- 일반·오프라인 가사도 Go 후보에 연결했다. LRC/TXT 인코딩·파일명·현재 파일/원본 버전의 계약 차이, 선택한 내장 태그와 OpenSubsonic 응답·오프라인 JSON 바이트/해시를 실제 Python·Mutagen과 비교했다. 큰 커버를 가사 요청에서 읽지 않고 읽기/압축 해제에 상한을 적용했다. Linux 합성 HTTP/DB를 검증했으며 커버·상세 입력 검증과 운영 활성화는 남았다. [가사 검증](go-lyrics.ko.md).
- 계정별 커버 identity·상태 조회/숨김 PATCH·지정 PUT/복원을 Go 후보에 연결했다. 업로드 변환은 DB 밖에서 제한된 native 작업자로 처리하고, 현재 권한·소스와 expected_version CAS·파생 이미지 저장을 원자적으로 검증했다. 실제 Python 경로 62개와 Linux TCP/DB·FD·가사 회귀를 포함해 454 PASS/0 skip이다. 상세 모델 오류·owner 활성화·패키징은 남는다. [검증과 경계](go-artwork.ko.md).
- 신뢰된 로컬/Tailscale의 무토큰 접속은 기존 Python 진입점을 사용한다. Go의 앨범 직접 조회에는 유효한 Bearer 인증이 필요하다. 전달되는 표준 서버 API·미디어 티켓·공개 상태/정적 화면은 각 기존 인증 계약을 따른다.
- PostgreSQL에 권한 범위별 앨범 요약과 정규화 검색 값을 저장한다. 요청마다 전체 앨범 객체를 Go 메모리에 유지하지 않는다. Go 생성기가 DB에 확정된 묶음/디스크/참여자 관계를 읽어 요약한다. 원본 태그를 다시 분리하거나 참여자 식별 정책을 새로 만들지 않는다.
- 파생 테이블 두 개를 추가하는 Alembic 마이그레이션이며 원본 음악·태그·곡 ID·사용자 기록은 수정하지 않는다. 최대 8가지 권한 범위를 저장하고 라이브러리 revision이 달라지면 다시 만든다.
- 조회는 읽기 전용 repeatable-read 트랜잭션 안에서 토큰 해지와 최신 라이브러리 권한을 확인한다. 일반 정렬은 선택한 페이지의 사용자 통계만 계산하고, 별점/청취 정렬은 필요한 지표를 먼저 계산한다. 직접 지정한 false·0과 외부 기록 병합 규칙을 보존한다.
- 요약이 없거나 오래되면 재인증한 쓰기 repeatable-read 트랜잭션에서 Go가 생성한다. 200앨범씩 cursor/FETCH→COPY해 전체 카탈로그를 Go 힙에 유지하지 않는다. 같은 advisory lock·원자 게시·8scope 한도를 유지하고 직렬화 실패는 새 인증/트랜잭션으로 재시도한다. 처리할 수 없는 오류는 아직 Python 경로로 돌아간다.

## 같은 조건의 측정

### Go 폴더 탐색·토큰 발급/폐기 · 최신 미배포 후보

폴더 탐색은 응답 85건과 Python 종료 후 조회/권한 변경을 격리 PostgreSQL에서 검증했다. 같은 조건 곡100개·폴더100개 중앙값/p95는 Python **18.445/20.875ms**, Go **6.585/7.762ms**다. [CPU·메모리·실패 계약·입력 경계](performance/Go-folders-candidate-2026-10-05.md).

토큰 발급/폐기는 응답·DB 92건, 두 구현 간 사용/폐기, Python 종료 후 저장과 동시 발급20개를 검증했다. 같은 조건 중앙값은 발급 **2.015→1.063ms**, 폐기 **2.090→1.013ms**다. [조건·보안·미완료](performance/Go-tokens-candidate-2026-10-05.md).

### Go 아티스트 조회 · 최신 미배포 후보

새 격리 DB의 782명에서 예열 10회·ABBA 각 구현 80회로 비교했다. Python/Go 중앙값은 목록 **1.903→0.576ms**, 대표 별칭 검색 **13.265→4.343ms**, 상세 **7.158→1.393ms**다. 같은 Go의 별도 전후 구간에서는 목록 **33.564→0.577ms**, 대표 검색 **23.921→4.032ms**이며 상세 **1.532→1.703ms**는 소폭 증가했다. 제한된 목록 캐시·반복 파일 읽기 제거·일치 ID 선별을 적용했다. 응답 108건·전체 페이지·권한/상태/캐시 갱신·Python 종료 후 조회와 동시 4건을 확인했다. [조건·원인·p95·CPU·메모리·미완료](performance/Go-artists-candidate-2026-10-05.md).

### Go 태그·청취 기록 · 최신 미배포 후보

새 폐기용 PostgreSQL 복사본에서 예열 10회·ABBA 각 구현 80회로 비교했다. 태그 저장/검색 인덱스 중앙값 **4.505→1.502ms**, 온라인 청취 **3.501→1.371ms**, 오프라인 누적 진행률 **3.543→1.370ms**다. HTTP/저장 상태 비교 80건, Go/Go·Python/Python·혼합 동시 요청 45그룹, 인덱스 실패 시 원본 태그/버전 rollback과 Python 종료 후 독립 저장·검색·집계를 통과했다. 공통 helper에 영향을 받는 평가 회귀 104건/51쌍도 통과했다. [조건·p95·CPU·메모리·한계](performance/Go-user-data-candidate-2026-10-05.md).

### Go 곡·앨범 평가 API · 최신 미배포 후보

새 PostgreSQL 복사본의 생성 곡·외부 평가·독립 사용자에서 작업별 예열 10회, 같은 호스트 loopback keep-alive ABBA 구현별 80회로 비교했다. 곡 조회 **2.292→0.706ms**, 앨범 조회 **3.454→1.399ms**, 곡 저장/영수증 **5.272→1.719ms**, 앨범 저장 **5.724→2.659ms** 중앙값이다. Go의 불필요한 앨범 집계 2회→1회 변경은 별도 같은 조건 비교에서 **3.072→2.608ms(15.1%)**였다.

104개 HTTP 계약과 51쌍의 실제 동시 요청을 비교했다. 곡/앨범 CAS 충돌, 영수증 상호 사용·내용 충돌·다른 녹음 쓰기의 원자 rollback, 권한 철회·토큰 폐기, Python 종료 후 조회/저장을 확인했다. Windows Go 검사/vet·Linux 빌드/fixture/HTTP 검증 통과. 세부 입력 오류까지 Python 없이 실행한 것은 아니며 운영 배포는 하지 않았다. [조건·p95·CPU·메모리·제약](performance/Go-preferences-candidate-2026-10-05.md) · [정제한 수치](measurements/2026-10-05/go-preferences-candidate.json).

### Go 곡 조회 연결·SQL 최적화 · 최신 미배포 후보

2026-10-05, 새 격리 복사본 **8,732곡**, 100개 페이지. 같은 호스트 loopback HTTP keep-alive, 정렬별 예열 10회, 비교 쌍마다 ABBA 각 구현 80회다. Python/Go 비교와 수정 전/후 Go 비교는 같은 DB에서 각각 실행했다.

| 곡 정렬 · 중앙값 / p95 | Python | 최신 Go |
|---|---:|---:|
| 제목 | 34.674 / 37.411ms | 16.528 / 17.662ms |
| 연도 | 34.432 / 37.842ms | 24.918 / 26.511ms |
| 전체 청취 횟수 | 52.175 / 55.200ms | 39.978 / 41.961ms |

| 같은 Go 코드의 SQL 수정 전후 | 수정 전 중앙값 / p95 | 수정 후 중앙값 / p95 | 중앙값 감소 |
|---|---:|---:|---:|
| 제목 | 34.620 / 37.416ms | 17.158 / 18.640ms | 50.4% |
| 연도 | 35.573 / 38.630ms | 25.100 / 26.291ms | 29.4% |
| 전체 청취 횟수 | 40.673 / 44.855ms | 39.066 / 41.476ms | 4.0% |

실행 계획에서 개수/페이지 조회가 materialized 후보 ID를 다시 `file_assets`에 연결해 전체 곡 테이블을 반복 조회하는 것을 확인했다. 기본 조회는 권한 조건을 직접 적용하고, 통계 입력에만 권한 후보를 유지했다. 외부 기록은 두 단계 GROUP BY를 한 단계로 줄였으며 서비스별 최대 횟수의 합·NULL·로컬 false/0 우선순위를 보존한다. 캐시·스키마·원본 자료 변경은 없다.

애플리케이션 user+system CPU는 요청당 제목 Python/Go **14.125/5.250ms**, 연도 **14.500/5.500ms**, 전체 청취 **16.875/5.750ms**다. `/proc/<pid>/stat`의 10ms tick을 각 80요청에 나눈 값으로 PostgreSQL·클라이언트·재생 엔진 CPU는 제외한다. 전체 시스템 CPU 개선율로 사용하지 않는다.

혼합 조회 후 Python USS/RSS **118.69/140.27MiB**, Go **21.59/21.59MiB**, 수정 전 Go **21.25/21.26MiB**였다. 각각 1회 관측이며 이번 SQL 변경을 메모리 감소로 표현하지 않는다. 이행 중 Python+Go 합은 **140.27/161.87MiB**이고 PostgreSQL은 제외한다. 이전 앨범 전용 관측과 요청/할당 이력이 달라 직접 증감률을 계산하지 않는다.

- 209개 Python/최신 Go 응답과 209개 수정 전 Go 응답, **전체 8,732곡의 모든 메타데이터**가 정확히 일치했다. 7종 양방향 정렬·검색·규칙·권한 철회·토큰 폐기·사용자 수정 반영을 포함한다.
- PostgreSQL fixture 3개로 누락/비공개/중복 파일·NULL 정렬·아티스트 ID/역할·발매 연결·3값 논리·외부 별칭/날짜·큰 정수 합계를 확인했다. Linux에서 실제 실행했고 각 트랜잭션은 rollback했다.
- Python 종료 후 유효한 곡 페이지가 동일하게 반환됐다. 오류 검증을 포함한 전체 Core 독립 실행은 아직 아니다.
- Windows Go 검사·vet, Linux 빌드 통과. 운영 서버/음원은 변경하지 않았고 격리 DB·서버 프로세스·원격 임시 폴더는 정리했다. 미디어 경로는 별도 미검증 작업이다.

[이번 측정 기록](performance/Go-tracks-candidate-2026-10-05.md) · [정제한 수치](measurements/2026-10-05/go-tracks-candidate.json).

### Go 요약 생성기 이식 후 · 미배포 후보

2026-10-05 새 격리 복사본 **822앨범**, 50개 페이지, 같은 호스트 HTTP keep-alive. 정렬별 예열 10회, Python/Go ABBA 구현별 80회다. 이전 818앨범의 Go 전후 측정과 개선율을 섞지 않는다.

| 항목 | Python | Go 생성기 포함 후보 |
|---|---:|---:|
| 제목 중앙값 / p95 | 9.774 / 10.804ms | 7.366 / 8.710ms |
| 별점 중앙값 / p95 | 35.857 / 38.156ms | 27.885 / 29.892ms |
| 청취 횟수 중앙값 / p95 | 35.324 / 37.250ms | 33.999 / 36.419ms |
| 혼합 조회 후 USS / RSS | 75.56 / 96.98MiB | 19.81 / 19.82MiB |

이행 중 합은 USS/RSS **95.37/116.80MiB**이며 PostgreSQL을 제외한 1회 관측이다. CPU·플레이어 메모리는 이번에 측정하지 않았다. 서버 전체가 19MiB라는 뜻이 아니다.

- 189개 HTTP 응답·권한/폐기·선호도 즉시 반영과 **822개 전체 파생 요약**을 비교했다. DB 내 동일 아티스트 ID의 여러 표기 그룹 21개도 이번 복사본에서 일치했다. 기존 대표명 선택은 SQL 순서에 의존하므로 모든 DB/실행계획에서 확정된 대표명 정책이라고 일반화하지 않는다.
- `SUM(float8)` 순서에 따른 약 1e-12초 차이가 있었다. 재생시간 합계에만 **절대 1e-9초** 허용오차를 두며, ID·권한·곡 수·별점·크기·정규화 키 등 나머지는 정확히 비교했다.
- Python 종료 후 요약 테이블 삭제→첫 생성·3종 페이지 응답 186.815ms(1회), 다시 삭제→동시 첫 조회 4건, revision 증가→갱신을 통과했다. 이 숫자는 반복 통계나 이전 생성기 대비 개선율이 아니다.
- 실제 PostgreSQL TEMP TABLE/rollback fixture 3개로 구조화/수동 참여자·private/누락·다중 디스크·큰 정수·revision·8scope·실패 rollback·408앨범 3batch를 확인했다. 비대표 파일의 손상된 year는 기존과 같이 대표 year 해석에 영향을 주지 않는다.
- Go 검사·vet·Linux 빌드 통과. 운영 DB·음악·설치 서버를 변경하지 않았고 임시 DB/프로세스/복사본은 정리했다.

### 집계 최적화 후 · 이전 후보 측정

2026-10-05, 운영 DB의 **새 격리 복사본**, 818앨범, 50개 페이지. 같은 DB·호스트의 HTTP keep-alive에서 최적화 전/후 Go 실행을 ABBA 순서로 비교했다. 정렬별 예열 10회, 구현별 80회다. 아래 이전 812앨범 실행과 직접 개선율을 계산하지 않는다.

| 정렬 | 수정 전 중앙값 / p95 | 수정 후 중앙값 / p95 | 중앙값 감소 |
|---|---:|---:|---:|
| 제목 | 7.766 / 8.318ms | 6.306 / 7.009ms | 18.8% |
| 별점 | 37.702 / 40.408ms | 28.162 / 29.584ms | 25.3% |
| 청취 횟수 | 38.029 / 40.650ms | 33.753 / 34.919ms | 11.2% |

같은 복사본의 Python/최신 Go 비교도 별도 ABBA 실행으로 확인했다.

| 항목 | Python | 최신 Go 후보 |
|---|---:|---:|
| 제목 중앙값 / p95 | 8.588 / 9.242ms | 6.290 / 6.934ms |
| 별점 중앙값 / p95 | 36.730 / 39.715ms | 28.432 / 29.520ms |
| 청취 횟수 중앙값 / p95 | 35.763 / 38.363ms | 33.843 / 35.019ms |
| 혼합 조회 후 USS / RSS | 78.71 / 100.23MiB | 18.82 / 18.82MiB |

Go 수정 전 USS/RSS는 18.41/18.41MiB였다. 이번 수정은 메모리 감소가 아니라 SQL 집계 비용 감소다. 각 메모리는 1회 관측이며 PostgreSQL은 제외한다. 이행 중 Python+최신 Go 합은 USS/RSS 97.52/119.06MiB이므로 전체 Core가 18MiB로 줄었다고 해석하지 않는다. CPU·플레이어 메모리·동시 접속 부하는 미측정이다.

189개 Python/Go 응답 비교, 같은 토큰의 라이브러리 권한 철회, 변경 기록의 즉시 반영, revision 무효화를 통과했다. 임시 PostgreSQL 테이블로 30개 집계 사례를 실행해 false·0·NULL·서비스 별칭·같은 녹음의 여러 파일·다른 사용자·비공개/누락 파일·bigint 범위를 넘는 합을 확인했다. Python 종료 후 예열된 제목/별점/청취 조회도 통과했다. `go test ./...`, `go vet ./...` 및 Linux 바이너리 빌드를 확인했다. 운영 서버 교체와 원본 음원 읽기는 하지 않았다.

### 최초 후보 · 이전 측정 보존

운영 DB의 **격리 복사본**, 812앨범, 50개 페이지, 같은 호스트의 loopback HTTP keep-alive, 정렬별 예열 10회, ABBA 각 구현 80회. PostgreSQL 메모리는 제외한다. 운영 배포나 플레이어 측정이 아니다.

| 항목 | Python | Go 후보 | 결과 |
|---|---:|---:|---|
| 제목 정렬 중앙값 / p95 | 8.618 / 9.981ms | 6.368 / 7.219ms | 중앙값 26.1% 감소 |
| 별점 정렬 중앙값 / p95 | 37.216 / 39.366ms | 39.616 / 43.132ms | 중앙값 6.4% 증가 |
| 청취 횟수 정렬 중앙값 / p95 | 37.163 / 39.576ms | 38.633 / 41.877ms | 중앙값 4.0% 증가 |
| 혼합 조회 후 USS | 78.61MiB | 18.73MiB | 각 프로세스 1회 관측 |
| 혼합 조회 후 RSS | 100.19MiB | 18.74MiB | 각 프로세스 1회 관측 |
| 이행 중 Python + Go USS / RSS | — | 97.35 / 118.93MiB | 전체 Core 절감 수치가 아님 |

188개 응답을 비교했다. 사용자별 권한·빈 페이지·정렬 방향·검색·디스크·좋아요·0.5 별점·외부 기록·토큰 해지·위조 헤더·파일 누락에 따른 무효화를 포함한다. Python 관련 검사 5건, Go 단위 검사 및 `go vet`를 확인했다. CPU와 OS별 플레이어 메모리는 재측정하지 않았다.

## 확인된 비용과 다음 작업

언어 차이만 비교한 측정이 아니다. 기존 Python은 앨범 요약을 메모리에 보유하고 새 Go는 PostgreSQL 요약을 읽는다. 메모리 구조와 SQL이 함께 달라졌다.

첫 Go 구현은 별점 정렬이 약 66ms였다. 실행 계획에서 요약 테이블의 부족한 통계와 generic plan의 반복 인덱스 탐색을 확인했다. 생성 후 `ANALYZE`, Go 연결의 `force_custom_plan`, 정렬에 필요한 지표만 계산하는 SQL로 줄였다. 최초 후보의 별점·청취 정렬은 Python보다 느렸다.

최신 후보는 서비스별 집계 후 다시 파일별로 합치던 단계를 한 번의 파일별 집계로 줄였다. 별점·좋아요의 중간 녹음별 MAX도 결과를 보존하며 생략했다. 청취 횟수는 동일 녹음 중복 제거와 서비스별 최대값 합산을 유지한다. 페이지 응답의 사용자 통계를 다시 계산하는 비용은 남아 있다. 영속 사용자 집계는 쓰기·동기화·무효화 계약을 먼저 정해야 하므로 이번에 추가하지 않았다.

종료 신호 때 HTTP listener가 닫히자 주 실행이 먼저 끝나던 문제도 수정했다. 최대 5초 동안 진행 중 응답의 종료를 기다린다. 실제 loopback 요청으로 응답 전체 전달과 listener 오류를 검사했다. 5초를 넘는 스트림/SSE의 재연결·복구 검증은 남아 있다.

다음에는 사용자 상태/청취 집계의 영속 요약과 갱신 계약을 검토하고, 스캔·표준 서버 API·스트림·세션 등의 권한/복구 계약을 이식한다. 전체 계약과 배포 검증이 남아 있으므로 운영 서버는 교체하지 않는다.

## 저장 조건·믹스 정의

저장 필터 GET/PUT/DELETE와 믹스 정의 GET/PUT/DELETE를 Go 후보로 이식했다. 계정 소유권·참조 권한·버전 CAS·필터 변경 영수증을 유지한다. HTTP 비교 112건·동시 요청 쌍 39건·영수증 실패 rollback 6건과 Python 종료 후 CRUD를 격리 PostgreSQL에서 확인했다. 입력 모델 fixture 필터 72건·믹스 201건을 비교했다. 상세 입력 오류와 추천 결과 생성·AutoDJ는 남아 있다. [측정·차이·미완료](performance/Go-rule-documents-candidate-2026-10-05.md).

## 전체 전환에 남은 범위

로컬 스캔의 Linux FD 순회·읽기 전후 해시 경계를 합성 환경에서 확인했다.
실제 Mutagen/TagLib 27개 파일 비교 뒤 별도 bounded raw reader로 다중 값
보존과 WavPack 텍스트·그림 존재를 보완했다. 정상 25개 raw와 손상 2개
입력을 Windows/Linux에서 검증했지만 기술 정보·worker가 남아 운영
extractor로 채택하지 않았다. 로컬 스캔 게시와
이동/누락·아티스트/앨범 reconcile도 아직 연결되지 않았다.
[구현 증거와 남은 계약](go-local-scan-boundary.ko.md).

커버의 원본/썸네일/오프라인 Go 경로는 합성 Linux에서 권한·DB·파일·FFmpeg 계약을 검사했다. 원본은 캐시하지 않고 썸네일만 제한된 캐시를 사용한다. 최초 이미지별 FFmpeg CLI 시작 비용은 느렸지만 **재사용 native 작업자가 격리 검사 165개와 Pillow 대비 변환 중앙값 약 24~68% 감소를 확인했다.** 두 이미지 작업자의 USS 관측 최대값은 39.38→26.74MiB이며 서버 전체 측정은 아니다. 이어서 실제 TCP/빈 PostgreSQL의 CLI/native 검사 22개를 통과했고 캐시 없는 Go HTTP 중앙값은 로컬 58.951→8.635ms·원격 62.581→8.510ms다. 304는 소폭 증가했다. 계정별 커버 상태·PUT/PATCH도 실제 TCP/PostgreSQL과 Python 계약으로 검증했다. 전체 예열·스캔/예열·owner 활성화·플랫폼 어댑터/패키징은 남아 운영 적용을 보류한다. [기능 검증·현재 측정과 남은 범위](go-artwork.ko.md).

### 일반·스마트 재생목록

목록 정의 CRUD와 항목 조회를 Go 후보로 이식했다. Python/Go 응답 비교 121건·동시 수정 9쌍·Python 종료 후 CRUD/항목을 격리 PostgreSQL에서 확인했다. 일반 목록은 중복/원래 순서와 누락 파일을 보존한다. 같은 조건 100곡 조회 중앙값은 Python 16.719ms·Go 6.578ms이며, 별도 Go 전후 비교에서 불필요한 개수 조회/정렬을 제거해 7.480→5.929ms다. 상세 입력 오류·이관·외부 동기화·오프라인 변경 영수증·M3U 출력은 남아 있다. [측정·검증·경계](performance/Go-playlists-candidate-2026-10-05.md).

| 범위 | 현재 Python에 남은 작업 |
|---|---|
| 카탈로그·요약 생성 | 라이브러리 등록/스캔, 메타데이터 추출, 이동·누락·revision, 아티스트 수정/외부 정보 가져오기, 곡 수정과 독립 요청 검증. 앨범/디스크/참여자 요약 생성·곡 조회·아티스트 목록/로컬 상세·폴더 탐색은 Go 후보로 이식·격리 검증 완료 |
| 미디어 전송 | Linux 원본 Range/HEAD·티켓, 헤더 비트레이트, 실제 FFmpeg 변환·작업/캐시·취소/종료·완료 Range/HEAD는 격리 후보에서 검증. 등록 원격 소스 자격 증명·원본 스트림/티켓과 FFmpeg pipe/spool·실제 변환 티켓도 격리 검증. 원격 오프라인 prepare·SHA 검증/캐시 다운로드, Linux 로컬 content·정상 manifest·일반/오프라인 가사도 격리 검증. 커버, Linux 외 원본 접근, 운영 장기 전송은 남음 |
| 재생 상태 | 세션 생성/상태·큐·명령 영수증/CAS, 출력 임대·보고·전환, quality/ticket·SSE·startup recovery의 Go HTTP owner를 격리 검증. AutoDJ 설정·추천 Preview·보충 SQL·scheduler와 실제 owner 시작/종료도 격리 검증. 실제 Endpoint/Zone/DSP와 운영 소유자 교체는 남음 |
| 사용자 데이터 | 곡·앨범 평가 GET/PATCH·곡 영수증·태그/검색 인덱스 저장·청취 중복 제거·오프라인 누적 체크포인트는 격리 후보에서 검증. 세부 입력 오류·일부 시각 입력·외부 기록 동기화는 남음 |
| 목록·소스·추천 | 저장 필터·믹스 정의와 일반/스마트 목록 CRUD·항목 조회·정상 offline manifest, 추천 소스 조합/Preview·AutoDJ 보충은 격리 Go 후보 검증 완료. 상세 입력 오류·목록 이관/동기화·오프라인 변경 영수증/M3U 출력, OpenSubsonic 표준 API, 공급자 등록/동기화·부가 파일은 남음 |
| 운영 구성 | 관리자 Bearer 토큰 발급/폐기는 격리 Go 후보 검증 완료. 특수/상세 입력 오류, 로컬/Tailscale 인증, 설정·정적 화면·주기 작업, DB 의존성 readiness, API/스트림별 timeout, 서비스·설치·업그레이드·백업/복구는 남음 |
| 데스크톱 내장 Core | 기본은 기존 SQLite/PyInstaller. Go 후보의 동적 loopback/readiness·명시 폴더 등록·EOF 종료/재시작을 연결하고 합성 통합으로 확인했다. SQLite→PostgreSQL 데이터 이전·DB 제공 방식과 실제 앱 설치/패키징은 남음. [상세 범위](go-windows-files.ko.md) |

앨범 조회와 요약 생성은 Python 없는 첫 요청/revision 갱신을, 곡 조회·아티스트 목록/로컬 상세·Linux 원본 Range·곡/앨범 평가 저장은 Python 종료 후 응답을 격리 검증했다. 재생 HTTP·로컬 변환·추천/AutoDJ도 별도 Go owner에서 검증했다. [원격 소스 자격 증명·원본 전송](go-remote-original.ko.md)은 빈 임시 DB와 합성 제공자로 PostgreSQL/HTTP를 검증했다. [원격 변환](go-remote-transcode.ko.md)도 실제 FFmpeg·합성 제공자/DB에서 검증했다. [오프라인 준비/다운로드](go-remote-offline.ko.md)·[정상 manifest](go-offline-manifest.ko.md)·[일반/오프라인 가사](go-lyrics.ko.md)도 합성 HTTP/DB와 Linux FD에서 검증했다. 다음은 소스 등록/스캔, 아티스트 수정/외부 정보·커버, 나머지 사용자 쓰기, 이관/표준 API와 내장 Core/패키징까지 계약을 옮긴다. 기존 OS 네이티브 오디오 엔진과 Core 없는 직접 소스 연결을 Go 서버 전환 때문에 다시 만들 필요는 없다.

`/go/health`는 프로세스 응답 확인이며 DB/요약 생성의 준비 완료 검사가 아니다. 권한 범위 8개를 넘는 퇴출 경합, 재생 중 권한 철회, 장기 스트림/SSE와 장애 재연결도 검증해야 한다. 예열된 앨범 조회 성공만으로 전체 전환을 완료 처리하지 않는다.

### 공유 재생 이식 순서와 소유권

세션 목록 조회를 Go 후보에서 검증했다. 실제 응답20건·gzip/identity6쌍·76개 세션의31개 저장 필드 불변24회와 Python 종료 후 권한 변경을 확인했다. 같은 조건50세션·큐100개 중앙값은 Python20.397ms·Go7.871ms이며 별도 Go 전후 SQL 비교는11.340→7.696ms다. 작은 목록은0.684→0.780ms로 소폭 늘었다. [전체 수치·압축·한계](performance/Go-playback-sessions-candidate-2026-10-05.md).

실제 Python 구현과 공통 Controller를 다시 확인했다. 큐는 곡마다 occurrence entry ID를 가지며 세션 version·queue version·transport revision·seek revision이 서로 다르다. 축약 응답도 전체 큐의 권한을 먼저 확인한다. 관리자도 타 사용자 세션을 읽지 못한다. 명령의 정규화 해시·버전 CAS·영수증은 함께 저장하며 재전송은 원래 applied version과 현재 live 세션을 반환한다.

출력 경로를 개별 URL만으로 전환하면 안 되는 이유가 있다. `QualityService.outputs`의 context/stream은 세션·세대별 Python 메모리에 있다. report와 ticket을 서로 다른 프로세스가 처리하면 정책 상태를 공유하지 않는다. Python 시작 recovery는 출력이 있는 세션의 임대를 폐기하므로 Go와 함께 실행하면 정상 재생도 중단할 수 있다. claim/report/ticket/prepare-next/transition·음질 runtime·SSE·재시작 복구의 소유자는 함께 전환한다.

먼저 상태를 바꾸지 않는 목록을 이식하고, 세션 저장/조회·명령/CAS/영수증을 구현한다. 소스 해석은 직접 asset IDs, 일반/스마트 목록, catalog/query, revision이 있는 collection 순서로 옮긴다. 전체 출력을 넘길 때 15초 lease·90초 준비 승인·원본 revision·청취/영수증 원자 저장·AutoDJ와의 경합·재시작 후 새 출력 claim을 격리 DB에서 확인한다. 큐 명령 입력은 현재 20,000개를 허용하고 AutoDJ 보충의 별도 5,000 제한과 구분한다.

기존 Go `pythonCompactJSON`은 ensure_ascii=True, 재생 `_hash`는 False다. 한글 이름을 포함한 명령·기본값/null 생략·UUID/float 정규화는 전용 Python fixture로 비교해야 한다. 재생 JSON의 2,048바이트 gzip 경계도 유지하며 SSE/음원은 버퍼링하거나 압축하지 않는다. [실제 참고 소스와 차이](reference-review.ko.md#go-공유-재생-계약-분석--2026-10-05).

PostgreSQL 생성기 fixture는 `MUSIC_GO_PROJECTION_TEST_DSN`의 DB명이 `musiccore_go_probe_`로 시작할 때만 실행한다. TEMP TABLE 안에서 검사하고 rollback한다. `go test -run TestProjectionPostgres -v`로 실행한다.

곡 fixture는 같은 DB명 경계의 `MUSIC_GO_TRACKS_TEST_DSN`과 `go test -run TestTracksPostgres -v`를 사용한다. `GO_TRACKS_PROFILE_DIR`을 지정하면 실제 복사본의 실행 계획/CPU 프로파일을 해당 디렉터리에 저장한다. 이 원자료에는 개인 목록/조건이 포함될 수 있어 공개하지 않는다. `integration/tracks_probe.py`는 곡 계약 비교와 ABBA HTTP/애플리케이션 CPU·USS/RSS를 측정한다. 선택적인 `GO_TRACKS_BASELINE_BINARY`는 수정 전 Go와의 같은 DB 비교에 사용한다.

## 개발 실행과 복구

### Linux 원본 전송 검증

합성 원본을 격리 복사본의 시험 라이브러리에 등록하고 Python/Go HTTP 계약 64개·원본 SHA-256·티켓 상호 사용·권한 철회/폐기·현재/프리로드 출력 fence·임대 만료·Range/HEAD·경로/루트/원본 변경을 비교했다. 전송 취소 8회 후 정상 요청, Python 종료 후 Go 원본 Range를 확인했다. 기존 음악 파일은 읽거나 수정하지 않았다.

같은 조건 ABBA 40회에서 256KiB Range 중앙값/p95는 Python **2.656/3.183ms**, Go **0.833/1.118ms**다. HEAD는 **1.910/2.476 → 0.750/0.947ms**, 티켓은 **2.009/3.080 → 0.733/0.901ms**다. 메모리·CPU 포함 범위와 미완료 사항은 [원본 후보 기록](performance/Go-original-stream-candidate-2026-10-05.md)에 있다. 외부 서비스의 이번 조건 비교·플레이어 목표·운영 교체 완료를 의미하지 않는다.

`server-go/integration/media_response_fixture.py`는 Core venv에서 합성 파일만으로 실제 Starlette FileResponse 164개 GET/HEAD 응답·ETag 7개와 합성 Python 티켓을 생성한다. fixture의 Starlette 버전/소스 해시를 보존한다. `TestOriginalPythonResponseContract`, `TestOriginalPythonETag`, `TestMediaTicketPythonCompatibility`가 이를 소비한다. Linux `TestOpenOriginal*`은 readonly·링크·FIFO·루트 교체를 검사한다. `integration/media_probe.py`는 `musiccore_go_probe_` DB와 소유한 `/var/tmp/musiccore-go-probe-*` 작업 폴더에서만 실행되며 시작 조건을 코드에서 검사한다. 원격·변환 경로와 Linux 외 OS는 계속 기존 어댑터를 사용한다.

Go 1.27.1. 기존 Python 환경 설정과 같은 `MUSIC_DATABASE_URL` 및 `MUSIC_CORE_TOKEN`을 사용한다. 먼저 **격리 PostgreSQL DB**를 준비하고 해당 DB에서 Python Alembic 마이그레이션과 Core를 실행한다. 실제 인증 값은 소스/명령 기록에 넣지 않는다.

```sh
cd server-go
go test ./...
go vet ./...
go build -trimpath -o music-core-go .
./music-core-go -listen 127.0.0.1:8781 -backend http://127.0.0.1:8780
```

`integration/probe.py`는 `musiccore_go_probe_` 접두사의 폐기 가능한 DB만 받는다. Go 프로그램과 Python 코드가 같은 작업 폴더에 있어야 한다. 이 도구는 비교 과정에서 테스트 기록을 생성하므로 운영 DB에 실행하지 않는다. 실제 환경에서의 DB 복사/삭제는 운영 절차를 따른다.

집계 fixture는 `GO_PROBE_SQL_DIR`을 지정한 `go test`가 `ranking-fixture.sql`로 내보내며 integration probe가 격리 DB에서 실행한다. 파일이 없으면 결과의 `ranking_fixture_passed`는 false다. `GO_CATALOG_BASELINE_BINARY`를 지정하면 같은 복사본에서 이전 Go 바이너리와 추가 ABBA 비교를 한다. DB 주소·인증·개인 목록이 포함된 원자료는 공개하지 않는다.

복구는 Go 진입점을 내리고 기존 Python 진입점으로 되돌리는 방식이다. 파생 테이블은 기존 API 사용에 필요하지 않다. 마이그레이션 downgrade는 파생 테이블만 제거하지만 반드시 DB 백업 후 진행한다.

참고 소스와 차이는 [분석 기록](reference-review.ko.md), 의존성과 배포 라이선스는 [THIRD_PARTY](../THIRD_PARTY.md)에 있다.
