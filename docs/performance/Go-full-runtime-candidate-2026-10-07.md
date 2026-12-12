# 독립 Go 전체 Core 합성 workload — 2026-10-07

Python 전체 앱과 Python fallback 없는 Go 독립 서버를 같은 Linux 개발 VM의
같은 합성 PostgreSQL·256개 FLAC·토큰·HTTP 조건으로 비교했다. 공통 응답은
JSON 전체를 대조했다. 각 구현을10회 예열하고 Python→Go→Go→Python 순서로
구간당40회, 구현당80회를 실행했다. artwork precache는 두 구현 모두 켰고
정기 스캔은 껐다. Python은3.14.4다. 실제운영 환경  운영 설치본 측정은 아니다.

| 조회 | Python 중앙값/p95(ms) | Go 중앙값/p95(ms) | Core CPU ms/요청 Python→Go |
|---|---:|---:|---:|
| catalog100곡 |16.792/18.128|9.694/10.852|12.750→7.375|
| albums30개 |5.606/6.569|3.045/3.584|3.000→0.500|
| artists30개 |1.357/2.129|0.466/0.624|1.125→0.250|
| asset properties |8.409/9.817|6.252/7.229|6.250→3.250|

부하 후 Core+살아 있는 자식의 합산 RSS/USS는 Python107.301/83.938MiB,
Go26.258/24.402MiB였다. 해당 시점 두 구현은 각각1개 process였다.
PostgreSQL·OS·Controller/browser·desktop·개발 도구는 제외한다.
메타데이터 스캔 시 작업 프로세스를 포함한 최대값과 서버 전체 메모리 사용량은 이 측정에서 제외했다.
RSS 합산은 공유 page가 중복될 수 있고 CPU delta는 Linux tick 단위다.

Go 단독 통합은 다음5단계를 통과했다.

1. 실제 metadata 스캔으로256곡을2.404초에 DB 게시했다.
2. 저장 필터/믹스의 native 오류·정상 CRUD와 immutable receipt 재실행을 확인했다.
3. Python/Go 응답과 위 ABBA workload를 대조하고 Python을 종료했다.
4. 4개 client가60.084초에6,072개 원본 SHA256·Range·catalog 요청을 완료했다.
   media ticket을1회 갱신하고 SSE heartbeat4회를 받았다. 토큰 폐기로 SSE가
   종료됐고 이미 발급된 첫/갱신 ticket은 원래 계약대로403, 새 SSE 요청은401이었다.
5. 실제 Go 종료/재시작 뒤 중복2곡 큐·catalog·revocation·256개 원본 SHA를
   보존했다. 다른 계정의 session 조회는 관리자여도404였으며, 같은 사용자에게
   새로 발급한 token으로 해당 큐를 확인했다. 합성 DB/시험 process를 정리했다.

전송 구간의51개 자원 sample에서 Go 최대 RSS32.027/USS30.172MiB였다.
초기 harness에는 driver/URL 및 원래 권한 응답을 잘못 기대한 오류가 있었으며
이를 수정한 최종 성공 run의 숫자만 위 표에 사용했다. 앞선180초 전송 raw와
실패 증거는 로컬에 유지한다. 실제 audible playback·운영 복구를 통과했다고
해석하지 않는다.8시간 장기 검증과 Navidrome/Feishin 등 타 서비스 성능 비교는
2026-10-07 최신 사용자 지시로 취소됐으며 전환/출시 필수 조건에서 제외한다.

재현 도구는 `server-go/integration/standalone_runtime_probe.py`다. 명시한
`musiccore_go_probe_*` 관리 DB 아래 새 합성 DB만 만들고, caller가 고른 새
evidence 폴더와 기존 synthetic corpus를 사용한다. 실제 서버·음악·인증·설정은
읽지 않는다. credential/ticket/HTTP response body는 증거에 쓰지 않는다.
duration은60..600초로 제한하며 이번 성공 run은60초다.8시간 실행 옵션은 제거했다.
기존 corpus·FFmpeg·Python 개발 의존성이 필요하며 새 설치/계정 연결은 하지 않는다.

[정제한 숫자와 조건](Go-full-runtime-candidate-2026-10-07.json).
이는 Go 후보 검증이며 전체 migration 완료/0.4.0/운영 환경 교체 선언이 아니다.
