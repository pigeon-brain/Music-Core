# Go 원격 원본 전송 후보

운영 서버와 기본 CLI는 아직 Python/pilot이다. 아래는 격리 Go 재생 owner에 명시적으로 연결해 검증한 범위이며, 전체 원격 소스 지원이나 운영 교체 완료를 의미하지 않는다.

## 이식한 경로

- PostgreSQL에 등록된 Navidrome 소스·RemoteAsset을 조회하고 현재 권한·파일/라이브러리 상태·소스 활성 상태·원본 revision을 확인한다.
- 기존 domain-separated SHA-256 키와 Fernet 암호문을 그대로 읽는다. 비밀번호는 라이브러리 ID와 결합되어 있으며 키 변경·변조·다른 라이브러리의 암호문을 거부한다. 기존 데이터 형식을 다시 쓰지 않는다.
- 클라이언트에는 Core 서명 티켓만 제공한다. 서버 간 요청은 POST form의 Subsonic 인증과 `format=raw`를 사용한다. 비밀번호·제공자 URL·제공자의 오류 본문/비밀 헤더를 응답에 넣지 않는다.
- 직접 원본·재생 티켓·현재 출력 티켓의 GET/HEAD/단일 Range를 연결한다. 현재 출력 티켓은 매 요청마다 토큰/라이브러리 권한·세대·현재 곡·출력 임대·원본 revision을 다시 확인한다.
- 제공자 I/O 전에 PostgreSQL 트랜잭션을 끝낸다. 음원은 64KiB 버퍼로 전달하며 메모리 전체 적재나 원본 디스크 캐시는 만들지 않는다. `feed`는 이후 FFmpeg 입력에 연결할 수 있도록 같은 검사와 writer 종료를 제공한다.
- MIME·identity encoding·Content-Length·Content-Range·수신 바이트 수를 검사한다. 16GiB 전송 상한을 유지한다. 헤더 전 오류는 상태 코드로 반환하고, 본문 중 오류는 HTTP 응답을 중단한다. 음원 뒤에 JSON을 붙이거나 손상된 전송을 완료 처리하지 않는다.
- 연결/TLS 5초·헤더 30초·읽기/쓰기 idle 30초를 적용한다. 전체 음악에 30초 제한을 걸지 않는다. 연결별 deadline이 다른 스트림의 진행으로 연장되는 문제를 피하기 위해 전용 client는 HTTP/1.1을 사용한다. 종료 시 진행 요청을 취소하고 body/release 종료를 기다린다.

## 실제 검증

2026-10-05, Go 1.27.1 Windows 표적 검사와 `go vet`, Linux amd64 교차 빌드를 확인했다. Linux 검사 서버에서는 **빈 `musiccore_go_probe_` DB를 생성**하고 마이그레이션한 뒤 합성 메타데이터만 넣었다. 운영 DB 덤프/복사와 실제 음악 파일 접근은 하지 않았다. Python HTTP 서버도 시작하지 않았다. 검사 후 임시 DB·작업 폴더를 삭제했으며 기존 운영 health는 정상이다.

| 검사 | 결과 |
|---|---|
| 실제 Python 원격 응답 fixture | validate 64건·요청 Range 18건을 Go와 비교 |
| 실제 Python 자격 증명/URL fixture | registry 44건·URL 37건을 Go와 비교 |
| 원격 HTTP | POST/auth/raw·원본 SHA-256·Range 200/206·HEAD 즉시 종료·리다이렉트 차단·헤더/오류 비공개 통과 |
| 본문/수명 | 크기 초과·중도 종료·writer 오류·모든 경로 close·downstream 취소·runtime close 대기 통과 |
| 시간 제한 | 30초 idle 마감과 40초 동안 진행되는 전송을 가상 시간으로 확인 |
| PostgreSQL + HTTP | 소스 꺼짐·암호문 손상·revision/파일/라이브러리 변경·토큰 폐기·권한 철회·임대 만료·출력 세대/현재 곡 변경·오류 상태 보존·변환 원본 오전송 방지·본문 중단 통과 |
| DB 연결 반환 | 최대 연결 1개인 pool을 제공자 handler에서 다시 획득함으로써 I/O 중 DB 점유 없음 확인 |
| 기존 로컬 경로 회귀 | `TestPlaybackStoragePostgres`의 실제 owner HTTP/로컬 변환·티켓 검사 및 기존 원본 Range/HEAD/티켓/안전 경로 검사 통과 |

Linux 실행은 top-level 21개 검사, 하위 사례 포함 PASS 401개, skip 0개다. 이 숫자는 fixture와 기존 회귀 검사도 포함하며 새로운 기능 401개를 뜻하지 않는다. 정제한 실행 요약은 [검증 기록](performance/Go-remote-original-candidate-2026-10-05.json)에 보존했다.

이번 단계에서는 HTTP 속도·CPU·RSS·USS를 재측정하지 않았다. 구조상 전체 음원을 적재하지 않지만 메모리 개선율이나 외부 서비스 대비 우위를 주장하지 않는다.

## 명시적인 호환 차이

- 실제 HTTP 헤더에서 Go가 표현하지 못하는 Unicode 숫자 2건, 기존 Python의 내부 ValueError/AttributeError 2건은 안전한 502로 거부한다. 206에서 길이 헤더가 없어도 추론한 본문이 16GiB를 넘으면 거부한다.
- registry 39건은 Python 결과/오류와 일치한다. 비문자열 비밀번호·객체 unpack·라이브러리 결합 불일치·지원하지 않는 kind·중간 base64 padding의 5건은 명시적으로 거부한다. URL 34건은 일치하며 잘못된 percent escape·escaped host·DEL 경로 3건은 거부한다.
- `feed`도 원본 응답에서 선언한 Content-Length를 검증한다. 원격 size=0일 때도 선언한 길이와 다른 깨끗한 EOF를 성공으로 처리하지 않는다.

fixture는 합성 키/비밀번호/`.example.test` 주소만 사용한다. 실제 자격 증명은 포함하지 않는다.

## 남은 범위

원격 FFmpeg pipe·seek/spool·변환 producer 연결은 이후 [격리 Linux 검증](go-remote-transcode.ko.md)을 완료했다. 변환 서비스가 없는 owner는 503을 반환하며 변환 티켓을 원본으로 대체하지 않는다. 원격 오프라인 해시 검증·전송 lease·atomic publish는 이후 [격리 Linux 검증](go-remote-offline.ko.md)을 완료했다. 오프라인 manifest·소스 등록/변경/스캔 API, 커버·가사, 실제 제공자별 호환·장기 전송과 운영 owner 활성화는 남아 있다. 기본 pilot은 기존 Python adapter를 사용한다.

관련 파일은 `remote_source.go`, `remote_media.go`, `media.go`, `playback_ticket.go`다. `MUSIC_GO_REMOTE_MEDIA_TEST_DSN`이 `musiccore_go_probe_` DB를 가리킬 때만 PostgreSQL 합성 검사를 실행한다. 설치본과 0.3.107 버전은 바꾸지 않았으며 0.4.0 운영 교체/통합 릴리즈는 아직 미완료다.
