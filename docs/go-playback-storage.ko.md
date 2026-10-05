# Go 공유 재생: 명령·저장·음질 정책

2026-10-05. Go 내부 서비스의 큐 명령·영수증 저장과 음질 정책을 구현하고 검증했다. **HTTP 출력 소유권 전환과 운영 배포는 아직 하지 않았다.** 세션 목록 외 재생 API는 계속 Python으로 전달한다. 제품 버전은 0.3.107이다.

## 구현

- 명령 입력은 실제 Python `Command`·`NewSession`의 UUID·숫자·불리언·필수 항목·추가 항목 금지 계약을 따른다. 모든 소스 구조를 검증하지만 그 소스들의 실제 조회 경로가 모두 이식된 것은 아니다.
- 영수증은 Python의 Unicode 원문 JSON·정렬·기본 null 생략 계약으로 해시한다. 한글이나 부동소수점 표현이 달라 같은 명령이 다른 요청으로 취급되는 것을 방지한다. HTTP 연결 전의 입력 오류·큰 정수·특수 인코딩은 아직 기존 경로가 필요하다.
- 큐는 물리적 곡 ID와 별개인 항목 ID를 유지한다. 최대 20,000개, 같은 곡의 여러 항목, 원래 셔플 순서 복원, 선택·이동·삭제·반복·재생·일시정지·정지·이동·출력 해제를 구현했다. 새 사용자 명령은 지연 AutoDJ 대기를 취소하고 재전송은 취소하지 않는다.
- 저장은 소유자·전체 큐 권한 확인, 행 잠금, 기존 영수증 확인, 버전 비교, 변경 행과 영수증을 같은 트랜잭션에서 저장하는 순서다. 재전송은 최초 applied version과 현재 저장 상태를 반환한다. DB에 저장한 해시와 실제 자격 증명으로만 처리하며 사용자 이름 `owner`로 관리자 여부를 판단하지 않는다.
- `queue_version`은 큐가 바뀔 때만 증가한다. transport·seek revision은 별도로 갱신한다. 실패한 자산·가용성·곡 길이 검사는 저장을 진행하지 않는다.
- 음질 runtime은 세션·출력 세대별 context/stream과 120초 만료를 보존한다. 이전 곡의 stream은 숨기고 같은 출력의 context는 유지한다. 사용자/profile별 설정, MP3 전송 상한, 확인된 PCM 한도의 FLAC 변환 정책과 context 없는 구형 어댑터의 원본 전송을 구현했다. 정책 결정은 실제 변환·출력이 적용됐다는 증명이 아니다.

## 실제 검사

| 범위 | 검사 | 결과 |
|---|---|---|
| Python 입력 모델 | 953개 입력 사례 | 유효 356개 중 native 340개·위임 16개; 잘못된 입력 거절 일치 |
| 명령 영수증 | 실제 Python receipt 해시 324개·유한 실수 표현 526개 | Go와 일치 |
| 명령 상태 변경 | 실제 `PlaybackService.command` 226개 | 성공 상태 199개·HTTP 오류 27개 일치; 원래 31필드 snapshot 불변; 빈 대기 설정 보존 |
| 음질 정책·runtime | 실제 Python 346개 | 설정 13·정책 311·service decision 3·runtime 14·view 5개 일치 |
| PostgreSQL 저장 | 운영 DB의 폐기용 복사본에서 Go 내부 서비스 실행 | 중복 항목·revision·live replay·권한 철회·파일 가용성·곡 길이 검사 통과 |
| 원자 저장 | UPDATE 이후 영수증 INSERT 실패, 다른 writer의 version 변경 | 전체 rollback·CAS 충돌 확인 |
| 동시 같은 명령 | 20개 동시 요청 | 최초 적용 1개·중복 19개 |
| 동시 다른 명령 | 같은 expected version의 20개 동시 요청 | 성공 1개·409 충돌 19개 |
| 설정 격리 | PostgreSQL의 owner/profile 조회 | 다른 사용자의 설정이 노출되지 않음 |
| 빌드·검사 | Windows `go test ./...`·`go vet ./...`, Linux 재생 검사·바이너리 빌드 | 통과 |

PostgreSQL 검사에는 별도 Python backend를 시작하지 않았다. Go 함수와 실제 DB를 직접 호출한 검사이며 HTTP 공유 재생·실제 출력·Go 재시작 검증으로 확대 해석하지 않는다. 운영 DB는 복사본 생성에만 읽었고 새 시험 행은 복사본 안에만 썼다. 작업 종료 후 복사본과 임시 실행 폴더를 삭제했다. [정제한 검사 기록](measurements/2026-10-05/go-playback-storage.json).

## 남은 출력 전환

이후 소스 해석·조회 응답·claim/report·청취 원자 저장·복구와 준비 승인/SSE 모듈을 추가했다. Context 입력과 조회 응답의 구조화 아티스트 값도 구현했다. [후속 검증과 남은 범위](go-playback-output.ko.md)를 따른다. 세션 생성/조회·명령·ticket·준비 전환·SSE·복구·AutoDJ를 실제 API로 연결하고 Python과 혼합 writer 검사를 해야 한다. 음질 설정 CRUD·codec header bitrate 측정·변환 전송도 남았다.

출력 runtime과 recovery의 소유자를 함께 넘긴 뒤 Python 없는 재생·권한 변경·재연결·재시작·준비 승인 만료·원본 변경을 검증한다. 전체 Go 대체와 배포 검증을 통과한 뒤 0.4.0으로 변경한다. 이번 단계는 HTTP·CPU·USS/RSS 비교를 새로 측정하지 않았으며 성능 개선율이나 플레이어 목표 달성을 주장하지 않는다.

## 재현

Core venv에서 아래 세 generator를 실행하면 현재 Python 구현에서 fixture를 다시 생성한다. 개인정보나 실제 음악 파일은 사용하지 않는다.

```powershell
$env:PYTHONPATH = (Get-Location).Path
.\.venv\Scripts\python.exe server-go/integration/playback_input_fixture.py
.\.venv\Scripts\python.exe server-go/integration/playback_state_fixture.py
.\.venv\Scripts\python.exe server-go/integration/playback_quality_fixture.py
```

Go의 `TestPlaybackPythonInputs`, `TestPlaybackPythonCommandStates`, `TestPlaybackQuality*`가 fixture를 소비한다. `TestPlaybackStoragePostgres`는 `MUSIC_GO_PLAYBACK_TEST_DSN`의 DB명이 `musiccore_go_probe_`로 시작할 때만 실행한다. 데이터 복사·삭제는 운영 절차에 따라 소유한 폐기용 DB에서 진행한다. 테스트가 만든 합성 행 외 기존 복사본 자료를 변경하지 않는다.

실제 참고 구현과 프로젝트의 다른 계약은 [공유 재생 분석](reference-review.ko.md#go-공유-재생-계약-분석--2026-10-05)에 기록했다. GPL 참조 코드를 편입하지 않았다.
