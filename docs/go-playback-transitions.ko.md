# Go 공유 재생: 세션 생성·음질 저장·다음 곡 전환

2026-10-05. 공유 재생 내부 서비스의 실제 저장 경로를 확대했다. **운영 서버는 여전히 Python이며 기본 Go CLI도 pilot이다.** 이후 [Go 재생 HTTP·코덱·실제 변환](go-playback-http.ko.md)을 격리 검증했다. 제품 버전은 0.3.107이다. 기기 재생이나 Go 전체 교체가 완료됐다고 판단하지 않는다.

## 구현

- 기본 세션 생성 경합은 owner와 기본 이름의 unique 제약에 따라 rollback 후 재조회한다. 명시적 생성은 기존 ID의 owner/name 불일치를 409로 처리하며, 다른 ID의 같은 이름 충돌을 임의로 성공 처리하지 않는다. 응답 전에 현재 인증·소유권·전체 큐 권한을 재확인한다.
- 음질 설정은 owner/profile별 기본값, 첫 저장 version 0, 이후 CAS 갱신을 유지한다. 실패한 쓰기는 설정이나 버전을 바꾸지 않는다. 커밋 뒤 최신 인증과 설정을 다시 읽는다. 명시적 출력 Context를 기억하고 120초 만료·profile 우선순위·기존 어댑터의 원본 전송을 보존한다.
- 다음 곡 준비는 lease·generation·version 확인 후 결정적인 다음 occurrence/셔플 계획을 만든다. 검증된 Linux 원본 핸들로 루트 identity·크기·mtime을 확인하고 원본 해시, 이전 playback, transport, version, generation과 90초 만료를 승인에 묶는다. 미디어 티켓도 별도로 서명한다.
- 변환 스트림이 남아 있으면 원본의 prepared transition을 만들지 않는다. 공개 view가 이전 곡의 stream을 숨기는 것과 내부 준비 검사가 기존 변환 여부를 확인하는 것을 구분한다. 런타임 복사본을 반환해 외부 수정이 저장 Context/stream을 바꾸지 못하게 한다.
- 자연 전환은 lease 확인 후 영수증 중복을 처리한다. 새 요청은 서명·만료·모든 fence·credential digest·결정적인 다음 항목·command ID·증가한 sequence를 검사한다. 원본 변경과 변환 설정 변경은 거절한다. 이전 곡의 종료·청취 시간과 다음 곡의 위치를 각각 검사한다.
- 전환 상태, 이전 곡의 청취 이벤트와 명령 영수증을 같은 트랜잭션에 저장한다. UPDATE에는 version/generation/report sequence를 함께 걸며, 후속 INSERT 실패는 상태도 rollback한다. 중복 요청은 현재 세션과 원래 영수증을 돌려주며 다시 전환하지 않는다.
- AutoDJ의 입력·설정 상태·refill snapshot/seed/분배·최신 fence·결과 적용·오류 상태를 이식했다. 기존 fixed seed의 영수증 해시와 정수 배분의 동률 순서를 보존한다. 추천 서비스 호출, references 권한 검사, SQL 저장과 스케줄러 연결은 남아 있다.

## 검증

| 대상 | 검사 | 결과 |
|---|---|---|
| 세션 생성 | 실제 Python fixture 24개, 31개 초기 필드·Unicode 이름 | 일치; 격리 DB에서 40개 동시 생성·소유권·grant 변경·토큰 폐기 확인 |
| 음질 설정 | 실제 Python CRUD 17개, 결정/runtime/view 30단계 | 23개 결정 일치; 헤더 측정이 필요한 7개는 명시적 미구현 경계로 반환 |
| 설정 동시 저장 | 격리 DB의 첫 생성·갱신 각 8개 | CAS 적용 1개·충돌 7개씩, owner/profile 격리와 rollback 확인 |
| 다음 곡 계약 | 실제 Python transition 60개, prepare 응답·서명 claims 3개 | 상태·오류·청취 기준·영수증 해시·토큰 내용 일치 |
| 실제 다음 곡 저장 | Go 내부 서비스 + 격리 PostgreSQL + 합성 Linux 파일 | prepare/transition·중복 요청·큰 generation 거절·청취 이벤트·원본 변경 거절·영수증 실패 rollback 확인 |
| AutoDJ | 실제 Python 입력43·설정15·refill28·오류4·counts10·배분78·추가 경계9 | 총187개 비교 통과; 추천/스케줄러/SQL 실행 검증을 뜻하지 않음 |
| 빌드·회귀 | Windows 전체 `go test ./...`·`go vet ./...`, Linux 전체 `TestPlayback` | 통과; 이전 소스·출력·SSE·준비 승인 계약 포함 |

시험은 운영 DB를 읽기 전용으로 복제한 `musiccore_go_probe_` DB에서 실행했다. Python backend 프로세스는 시작하지 않았다. 재생 전환 시험의 파일은 합성 바이트이며 실제 음악을 수정하거나 디코딩하지 않았다. 세션 fixture 24개 중 관리자 기본 이름이 복사본에 이미 있는 두 사례는 기존 행을 건드리지 않고 skip했으며, 나머지 사례와 동시 생성 검사는 실행했다. Go→Python 토큰 교차 검사의 선택적 로컬 venv 검사는 Linux 바이너리에서 skip하고, 기존 로컬 교차 검증을 유지했다. race detector는 실행하지 않았다. 시험 DB·폴더·일회성 바이너리와 비공개 실패 로그는 정리했다. [정제한 기록](measurements/2026-10-05/go-playback-transitions.json).

## 남은 연결

이 단계에서 분리했던 MP3/M4A/MP4/OGG/OPUS의 헤더 비트레이트 경계는 후속 HTTP 단계에서 실제 측정으로 연결했다. 당시 명시적으로 미구현 처리한 7개 결정도 이제 실제 Python 기대값과 비교한다. [현재 검증 범위](go-playback-http.ko.md). 원격 원본과 Linux 외 안전 파일 접근은 남아 있다.

현재 곡 quality/ticket·prefetch·변환과 단일 출력 소유자의 HTTP·SSE·복구는 후속 격리 단계에서 연결했다. 다음은 AutoDJ 추천·스케줄러·SQL이다. 이어서 소스·스캔·오프라인·복구·패키징까지 Python 없는 실행을 검증하고 운영을 교체한다. 같은 조건 성능 비교 후 Windows·Linux·Android를 묶어 릴리즈하며, 그 전에는 0.4.0으로 올리지 않는다. 이번 단계에는 새 HTTP/CPU/USS/RSS 개선 수치가 없다.

## 재현

```powershell
$env:PYTHONPATH = (Get-Location).Path
.\.venv\Scripts\python.exe server-go/integration/playback_session_fixture.py
.\.venv\Scripts\python.exe server-go/integration/playback_quality_store_fixture.py
.\.venv\Scripts\python.exe server-go/integration/playback_stream_fixture.py
.\.venv\Scripts\python.exe server-go/integration/playback_autodj_fixture.py
```

PG 검사는 `MUSIC_GO_PLAYBACK_TEST_DSN`, `MUSIC_GO_PLAYBACK_SOURCES_TEST_DSN`, `MUSIC_GO_PLAYBACK_SESSION_TEST_DSN`, `MUSIC_GO_PLAYBACK_QUALITY_TEST_DSN`으로 지정하며, 모두 `musiccore_go_probe_`로 시작하는 폐기용 DB만 허용한다. 실제 원본 전환 저장 검사는 Linux에서 `TestPlaybackStoragePostgres`의 하위 검증으로 실행된다.
