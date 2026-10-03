# 재생 제어 응답

## 사용

현재 기기에서 소리가 나고 있을 때 **일시정지·정지·다음/이전 곡**을 누르면 로컬 플레이어부터 멈추고 Core에 명령을 보낸다. Android 앱 화면의 명령 결과는 다음 상태 조회를 기다리지 않고 재생 서비스에 전달한다. 잠금 화면·Bluetooth 버튼도 같은 로컬 중단 경로를 사용한다. 다음 곡의 시작에는 새 음원 준비 시간이 필요하며, 다른 출력 기기를 원격으로 조작할 때는 네트워크와 기기의 상태 조회 지연이 남는다. 명령이 실패하면 Core 상태로 다시 맞추고 오류를 표시한다.

Android **0.3.29-dev / code 31**, `output/android/MusicCore-0.3.29-dev.apk`. 앱 데이터 삭제 없이 업데이트한다. 서버 공통 Controller도 반영했다. Windows/Linux 포터블 실행 파일 0.3.27은 새 서버 화면을 읽는다.

## 구현

- 이전 공통 화면은 Core 명령 응답 뒤 브라우저 플레이어를 제어했다. Android 화면의 API 응답은 서비스에 전달하지 않아 2초 주기 조회에 의존했다. MediaSession 명령도 네트워크 mutex와 HTTP 응답 뒤 실제 디코더를 변경했다.
- BrowserEndpoint는 로컬 출력 소유권이 있을 때 클릭 시 pause를 먼저 실행하고 진행 중 apply 세대를 무효화한다. 명령 대기 동안 이전 poll/ticket이 소리를 다시 켜지 못한다. Core 응답을 반영한 뒤 잠금을 해제하며, 명령 실패 후 새 상태를 읽지 못하면 조회 성공까지 침묵을 유지한다.
- Android WebView API 어댑터는 현재 서비스/동일 세션/유효 lease를 확인한 후 메인 루퍼에서 먼저 pause한다. Core 큐 명령은 기존 공통 API 한 번으로 처리한다. 결과를 서비스에 바로 전달하며 대기 중 음소거, 최신 명령 ID, 이전 응답/출력 세대 확인을 적용한다. 큐 선정 로직을 Android에 복제하지 않는다.
- MediaSession의 pause/stop/next/previous는 gate 획득 전에 같은 로컬 중단을 적용한다. 명령 완료·실패 시 유효 세션의 Core 상태로 정합성을 맞춘다. 상태 조회 실패/출력 양도에는 기존 lease watchdog과 소유권 검사를 유지한다.
- 서버 스키마·Core API 변경 없음. 연결된 Bluetooth 수신기의 버퍼를 직접 비우거나 전송된 PCM을 회수하는 기능은 아니다.

## 검증

- 브라우저 출력 회귀 테스트 16개, Android Core 서비스/Media3·기기 경로 테스트 15개 통과. HTTP 대기, 잠긴 polling gate, 오래된 poll·ticket·명령 결과, 출력 양도, 명령 실패와 재동기화, 기존 변환 시작 루프를 포함한다.
- 실제 공통 화면 + 분리 Core + Chromium HTMLAudio에서 명령 HTTP를 750ms 지연시켰다. 실제 HTTP 응답 약 779~781ms, 클릭→pause 이벤트: 일시정지 17.5ms, 다음 13.8ms, 이전 12.4ms. 일시정지·재개·곡 변경을 실제 버튼으로 확인했다. 이는 테스트 PC 브라우저 측정이며 물리 스피커/Android/버즈 실청 수치가 아니다.
- 증거: `output/transport-response-browser.json`, `output/transport-response-controls.png`, `output/transport-response-final.json`, Android JUnit XML.
- APK/운영 HTTPS/로컬 dist 바이트 일치, NAS 사본 SHA-256 확인. Core 프로세스와 DB 유지. 폰 설치와 실제 버튼→버즈 소리 중단 지연은 미검증.
- 웹 복구: `/path/to/music-core-backup`. 앱은 데이터 삭제 없이 더 높은 code로 이전 코드를 재패키징한다.
