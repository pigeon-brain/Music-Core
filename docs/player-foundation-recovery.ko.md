# 플레이어 기본 완성도: 공통 재생 복구

2026-10-09. 최신 사용자 지시에 따라 각 OS 플레이어의 기본 사용성을 우선하고 확장 아이디어는 [구현 방향성 정리](구현%20방향성%20정리.md)에 보류했다. 새로운 기기 제어·DSP·MA runtime을 추가하지 않는다.

## 재현과 수정

Windows/Linux 앱과 웹의 BrowserEndpoint는 재생 주소 요청·미디어 오류 이후 이미 적용한 transport revision을 보관했다. 같은 서버 상태를 다시 받아도 apply를 건너뛰어 일시적인 실패 후 재생이 복구되지 않았다. 수정 전 transient ticket 실패·원본/변환 네트워크 복구·제한 재시도 시나리오가 실패했다.

- 네트워크 오류와 ticket HTTP 408·429·5xx에 한해 1·2·4초 뒤 최대 세 번 추가 시도한다. 같은 곡·큐·재생 ID를 유지하고 새 ticket을 받아 멈춘 위치에서 다시 준비한다.
- 변환 재생은 stream offset을 포함한다. 새 ticket 뒤 metadata 준비가 다시 실패해도 원래 멈춘 위치를 다음 시도까지 보존한다.
- 잠깐의 playing 이벤트로 시도 횟수를 초기화하지 않는다. 실제 playing 상태가 30초 이어진 뒤 새 복구 예산을 허용한다.
- 일시정지·곡 변경·탐색·출력 전환·종료 시 이전 대기 작업을 취소하고 generation/출력 임대를 다시 확인한다. 지연된 ticket이 최신 명령을 덮어쓰지 않는다.
- 복구 대기는 로딩, 한도 초과는 재생 오류로 보고한다. autoplay 허용은 사용자 조작이 필요하며 자동 우회하지 않는다.
- 느린 ticket·metadata 준비 중에도 Core가 응답하는 한 출력 임대를 갱신하고 로딩과 요청 위치를 보고한다. 아직 소리가 시작하지 않았다고 0초로 위치를 덮어쓰거나 재생 중으로 보고하지 않는다.
- ticket 401·403·404·409·422 등의 영구 오류와 decode/미지원 형식 오류는 자동 재시도하지 않는다. HTMLAudioElement가 HTTP/TLS 원인을 숨긴 오류는 플랫폼이 제공한 코드 범위에서만 판단한다.
- 서버가 끝내 연결되지 않아 출력 임대가 만료되면 기존 watchdog이 재생을 멈춘다. 다시 온라인이 됐다고 다른 출력의 권한을 빼앗지 않는다. 기존 원본/변환 음질·버퍼·계정 경계는 유지한다.

## 확인 범위

합성 Audio/시간을 사용한 신규 18개와 영향받는 기존 재생 13개, 총 31개 검사를 통과했다. 원본·변환 위치, metadata 재실패, 짧은 성공 후 반복 실패와 30초 후 예산 회복, 느린 ticket/metadata의 로딩 위치·임대 보존, 지연 응답, 취소, 권한/파일 오류, 종료와 기존 lease/ended 계약을 확인했다.

실제 Firefox HTMLAudioElement에서 로컬 HTTP ticket 첫 요청을 503으로 실패시킨 뒤 동일 7초 위치에서 합성 WAV를 디코딩·재생하고 위치가 진행하는 것을 확인했다. 실제 일시정지 버튼도 적용됐다. 물리 출력 청음·휴대폰·DAC 시험으로 확대하지 않는다. 테스트 임시 서버·브라우저 프로필은 종료 후 정리한다.

공통 TypeScript/Vite 빌드를 통과했다. 원래 lint 네 규칙은 기존 경고 14개·오류 0개이며 VM Node의 TS loader 부재만 임시 esbuild loader로 보완했다. 프로젝트 lint 코드·규칙·설정은 변경하지 않는다.

이 변경은 BrowserEndpoint를 사용하는 Windows/Linux/웹 공통 경로다. Android 네이티브 Core 스트림은 이미 별도 Media3 복구 정책을 사용하며 이번에 변경하지 않았다. 앱 패키지 빌드·설치·실기기 확인과 전체 플레이어 목표 완료는 별도로 구분한다.

## 공개 구현 검토

Shaka Player v4.16.0의 [Backoff](https://github.com/shaka-project/shaka-player/blob/v4.16.0/lib/net/backoff.js)와 [StreamingEngine](https://github.com/shaka-project/shaka-player/blob/v4.16.0/lib/media/streaming_engine.js)의 시도 한도·지수 대기·실패 처리 및 파괴 상태 경계를 읽었다. Shaka는 segment/MSE 스트리밍 엔진이며 우리의 단일 파일 HTMLAudio·Core 임대/명령 계약과 다르다. 엔진·코드를 편입하면 현재 플레이어와 두 재생 상태를 유지하게 되므로 채택하지 않았다. 기존 BrowserEndpoint에 Android와 같은 제한 재준비 원칙을 적용했다. Shaka의 자동 예산 초기화 모드는 무한 재연결을 피하려고 채택하지 않았다. 소스는 복사하지 않았다.
