# 오픈소스 플레이어의 버그와 기능 요청 검토

2026-10-05. issue 보고, 릴리스에 적힌 수정, 직접 읽은 고정 소스, Music Core의 재현을 구분한다. 닫힌 issue 자체를 수정 완료의 근거로 삼지 않는다.

## 적용과 확인 대상

| 공개 근거 | 사용자 문제 | Music Core 판단 |
|---|---|---|
| [Supersonic 릴리스](https://github.com/supersonic-app/supersonic/releases), 0.21.0 #866·#867 | 취소 경합, 저장 큐 복원 중 순간 재생 | 같은 원인이라고 추정하지 않고 비동기 취소/큐 상태 경계를 검사했다. 아래 우리 재현 3건 수정. 시작 시 자동 재생과 OS 복원은 별도 후속 확인 |
| 같은 릴리스 0.21.1 #895·#875 | 큐 길이 변경/셔플의 인덱스 오류, 앨범 셔플 회귀 | 이번 기존 큐·되돌리기 검사에 포함된 동작을 유지한다. 큰 큐 교체/공급자 전환·실제 네이티브 셔플은 후속 재현 대상이며 해결했다고 표시하지 않음 |
| [Feishin #1063](https://github.com/jeffvli/feishin/issues/1063) | 다음 곡 자동 진행이 멈춘다는 Windows/macOS 보고 | 오래된 버전의 닫힌 보고. 우리 Browser/Native Endpoint의 ended·stale report·전환을 실제 재생으로 확인할 대상이며 현재 같은 버그가 있다고 단정하지 않음 |
| [Feishin #2128](https://github.com/jeffvli/feishin/issues/2128) | 커버 Play가 한 곡/목록 중 무엇을 재생하는지 선택 요청 | 사용자가 승인한 곡 선택→Next/Play/Last 동작을 유지한다. 목록 전체를 암묵적으로 재생하도록 변경하거나 아직 필요하지 않은 전역 설정을 추가하지 않음 |
| Supersonic 0.22.0 #803 | 아티스트 소개가 잘려 끝을 읽지 못함 | 이미 가져온 소개의 펼치기/접기를 적용한다. 추가 네트워크 요청/큰 이미지 없이 전체 텍스트를 읽을 수 있게 한다. 실제 변경·확인은 [디자인 기록](player-design-0.4.ko.md) |
| [Feishin #130](https://github.com/jeffvli/feishin/issues/130) | 작은 창의 전체 재생 화면/조작부 잘림 | 세 보기와 긴 이름·큐·320/390px를 검증. 현재 해당 가로 넘침은 재현되지 않았으며 빈 재생 상태/정보 위계를 개선 |

## 직접 읽은 소스

Supersonic 고정 커밋 `9885b1c1ba3ff61409e539c9e6f510966bbd1d48`(v0.21.0).

- [backend/playbackmanager.go](https://github.com/supersonic-app/supersonic/blob/9885b1c1ba3ff61409e539c9e6f510966bbd1d48/backend/playbackmanager.go): 명령 큐로 엔진 변경을 처리하고 저장 상태용 `SetQueueState`와 일반 `LoadItems`를 구분한다. waveform 교체의 context cancel과 비동기 image job을 읽었다. 이것을 우리 외부 소스 조회와 같은 구현으로 표현하지 않는다.
- [backend/savedplayqueue.go](https://github.com/supersonic-app/supersonic/blob/9885b1c1ba3ff61409e539c9e6f510966bbd1d48/backend/savedplayqueue.go): 서버 큐 읽기 실패 시 로컬 복원, 저장 큐의 ServerID 일치, 현재 index/position 복원을 확인했다. 우리 계정별 PlayerStore/LocalQueue 구조를 그대로 쓰며 Supersonic 엔진/저장 형식은 편입하지 않는다.

Feishin 고정 커밋 `e62242824d8a6edcc43b5c3e83424496eaad3ca4`의 full-screen CSS/메타데이터/이미지 전환은 [별도 기록](player-design-0.4.ko.md)에 있다. 공개 코드를 복사하지 않고 기존 공통 Controller에 필요한 실패 경계와 화면 동작만 적용했다.

## 우리 앱에서 재현한 큐 경합 3건

기준 `7eefcbb`, `controller/src/api/directApi.ts`. 명령은 `expected_version`을 검사한 후 비동기 소스를 기다리고 큐를 수정했다. 그 사이 취소·다른 명령·동일 명령의 재시도가 들어와도 수정 직전 검사가 없었다.

1. 지연된 Replace보다 새 Pause가 먼저 완료되면 Replace가 최신 Pause를 덮어썼다.
2. 소스 조회 중 Abort한 요청은 오류를 반환하면서 큐를 이미 바꿨다.
3. 동일 `command_id`의 동시 Append가 두 번 적용됐다.

새 regression test 세 개를 **수정 전에 실행해 모두 실패**를 확인했다. 소스 완료 후 취소·영수증·최신 version을 다시 검사하고, 저장소를 기다리기 전에 적용 영수증을 게시해 수정했다. 기존 큐 소유권·서버 CAS를 바꾸지 않는다.

`direct-command-race.test.mjs`·`playback.test.mjs`·`queue-undo.test.mjs` **25건 통과**, 타입 검사·lint(기존 경고 13개)·Controller 빌드 통과. 실제 재생·Android 실기기·전체 성능·배포 확인은 별도다. 다음에는 복원된 paused 상태, 공급자/출력 전환, ended 뒤 자동 진행과 지연된 이전 출력 보고를 같은 방식으로 확인한다.
