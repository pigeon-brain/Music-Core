# Go 재생 HTTP·티켓·코덱·변환 전송

2026-10-05. Go 출력 소유자를 격리 PostgreSQL과 Linux의 실제 HTTP로 검증하는 단계다. 운영 서버와 기본 Go CLI는 아직 Python 연동 pilot이며, 제품 버전은 **0.3.107**이다. HTTP 소유자를 운영에 활성화하는 옵션은 제공하지 않았다.

## 이번 연결

- 기본/새 세션, 상태·압축 응답, 큐 명령, 출력 claim/report, quality/ticket, 다음 곡 prepare/transition, 음질 설정, 사용자별 SSE를 같은 Go runtime에 연결했다. 먼저 startup recovery를 실행하며, 이후 연결한 AutoDJ를 취소/종료하고 SSE·probe·변환 producer를 종료한 뒤 HTTP를 drain한다.
- 소유자 HTTP 경계 안에서 잘못된 요청을 Python으로 보내지 않는다. 이후 AutoDJ 설정 PUT과 [자동 보충·스케줄러](go-autodj-refill.ko.md)도 연결해 격리 검증했다. [AutoDJ 저장 검증](go-autodj-storage.ko.md). 명령 영수증/출력 generation과 전체 큐 권한은 기존 PostgreSQL 저장 서비스에서 확인한다. 응답과 이벤트를 만들 때 현재 인증·소유권·전체 큐 권한을 다시 확인한다.
- 현재 곡 티켓은 검사한 원본·실제 정책과 서명된 session/generation/playback/revision을 묶는다. 마지막 프레임을 남기는 시작 위치, repeat/shuffle 후보, 같은 파일 중복 제거, 변환 시 원본 prefetch 제외를 유지한다. 품질 협상만으로 실제 출력 스트림을 바꾸지 않는다.
- MP3/AAC/ALAC/Vorbis/Opus의 비트레이트는 확인한 파일 FD에서 읽는다. FFprobe 값을 그대로 채택하지 않고 기존 Mutagen 계약과 다른 헤더 계산을 구분한다. 캐시는 `(asset_id,content_hash)`별 FIFO 1,024개이며 같은 측정은 합치고 동시 작업은 2개로 제한한다.
- 변환은 실제 FFmpeg를 실행한다. 열린 원본 FD, 프로토콜 제한, 메타데이터 제거, stderr 폐기, 작업/시간/출력/디스크 제한을 적용한다. 진행 중에는 길이를 추정하지 않고 chunk로 전송하고, 완료 캐시에만 Range/HEAD를 제공한다. 마지막 reader 취소와 서비스 종료는 producer를 중단한다.
- 캐시 폴더·파일은 0700/0600과 FD 기준 no-follow 접근을 사용한다. 원본 size/mtime이 변환 중 바뀌면 완료 캐시를 만들지 않는다. 진행 작업과 완료 캐시의 총합도 설정 한도 안에서 유지한다.
- 큰 양수 명령 버전은 입력 오류로 바꾸지 않고 정확히 비교해 충돌 처리한다. int64로 잘라 기존 버전과 같아지는 것을 막았다. 시작 위치 소수 반올림과 리소스 크기의 Python 정수 문자열 계약도 비교했다.

## 검증 범위

| 대상 | 확인 |
|---|---|
| HTTP 입력 | 실제 Python body 228·query 30·UUID 8·큰 버전 1개 |
| 현재 곡 계약 | 실제 Python ticket/quality 73개; 시작 위치 64·후보 61·현재 항목 71·리소스 98개 비교 |
| 헤더 비트레이트 | 합성 20개, 커버 포함 9개, 손상/빈 파일 2개; Mutagen 값과 일치 |
| 변환 계약 | 실제 Python 명령/캐시 키 56개, 완료 HTTP 13개 |
| Linux 실행 | 실제 FFprobe·확인한 원본 FD, rename·timeout·출력 상한·캐시/취소·종료 검사 |
| 실제 변환 | 합성 WAV → MP3·16bit FLAC·24bit FLAC, 실제 FFmpeg PCM 재디코딩, 완료 Range·캐시 재사용 |
| 실제 Go HTTP + 임시 DB | current/create·command/claim/report·quality/ticket·원본 Range·실제 MP3·Range/HEAD·SSE 종료·401/403/409/422·큰 버전·빈 해시 |

실제 DB의 `content_hash`는 NOT NULL이며 미확정 값은 빈 문자열이다. 빈/없는 revision은 파일끼리 변환 캐시 키를 공유하지 않고 새로 변환한다. 이는 기존 빈 revision의 공유 키보다 엄격한 처리이며, 해시를 얻은 정상 파일의 캐시 재사용은 유지한다. NULL 리소스는 별도 합성 계약으로만 비교했다.

변환 중 원본 변경 검사는 실제 자식 프로세스의 pipe barrier로 완료를 막은 뒤 크기와 mtime을 각각 바꾼다. 단순 sleep으로 변경 타이밍을 추정하지 않는다. 원본 경로가 대체돼도 이미 확인한 FD를 계속 사용한다.

이번 단계에는 새 HTTP/CPU/USS/RSS 비교 측정이 없다. 코드와 동작의 검증을 성능 개선율로 표현하지 않는다. 격리 DB·합성 파일·테스트 producer를 정리하며 운영 데이터와 음악은 변경하지 않는다.

[정제한 검증 기록](measurements/2026-10-05/go-playback-http.json). Linux 실제 HTTP 검사는 Python 재생 HTTP를 시작하지 않은 임시 DB에서 통과했으며, 시험 DB와 원격 임시 폴더는 삭제했다.

## 남은 전환

AutoDJ 추천 DB 조회/Preview·자동 보충 SQL·scheduler는 이후 격리 검증을 마쳤다. 원격 소스의 스트림/feed/spool, 스캔/메타데이터/커버/가사/오프라인, 표준 API와 운영 인증·설정·readiness·패키징을 연결해야 한다. Linux 외 안전 파일 접근도 남아 있다. HTTP 입력 오류 중 일반 JSON의 위치·일부 UUID 설명·복수 추가 필드 순서는 Pydantic과 완전히 같다고 주장하지 않는다.

전체 Go 실행·권한·복구와 같은 조건의 다른 서비스 성능 비교를 마친 뒤 운영 서버를 교체하고 **0.4.0 Windows·Linux·Android 릴리즈**를 묶는다. CastFi 기능 분석은 그 이후다.

## 재현

`server-go`에서 `go test ./...`, `go vet ./...`를 실행한다. `TestPlaybackStoragePostgres`, `TestPlaybackQualityStorePostgres`, `TestPlaybackSessionStorePostgres`는 각각 `MUSIC_GO_PLAYBACK_TEST_DSN`, `MUSIC_GO_PLAYBACK_QUALITY_TEST_DSN`, `MUSIC_GO_PLAYBACK_SESSION_TEST_DSN`을 지정한다. `musiccore_go_probe_` 접두사인 폐기용 DB만 허용한다.

Linux에서 `TestPlaybackBitrate`와 `TestTranscode`를 함께 실행한다. 실제 FFmpeg/FFprobe가 있어야 물리 경계를 확인할 수 있다. fixture 생성기는 `server-go/integration/playback_*_fixture.py`, `transcode_fixture.py`이며 입력은 합성 데이터다. 재생 HTTP 서버에는 Python 프로세스를 붙이지 않는다.
