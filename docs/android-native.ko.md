# Android 네이티브 어댑터

## OpenSubsonic 직접 연결 개발 상태 (2026-10-03)

공통 공급자·큐를 그대로 사용하고, Android 네이티브 어댑터에 계정 저장·OkHttp 인증 요청·Media3 직접 재생·원본 파일 저장을 추가했다. Core 앱/서버 실행을 직접 연결의 필수 조건으로 두지 않는다. 공통 화면은 APK에 포함한다.

- Kotlin 컴파일과 계정·인증·연결 전환 관련 7개 단위 검사는 통과했다.
- 이 Windows 작업 경로의 한글 문자에서 Gradle 9.6.1 테스트 worker가 이미 컴파일한 클래스를 찾지 못했다. 임시 ASCII 클래스 경로에 같은 산출물을 복사하면 7개 검사가 모두 실행됐다. 실제 앱 클래스 오류로 단정하지 않으며, 이 진단용 경로 변경은 APK에 포함하지 않는다.
- **미완료:** Activity가 사라진 뒤의 직접 연결 청취 기록, 프로세스 재생성 복구, 직접 연결 Android Auto와 휴대폰 실제 재생·오프라인 검증.
- 이 코드 상태를 새 APK 설치 완료로 표현하지 않는다. 기존 Core Media3/오프라인 어댑터와 Windows 0.3.56 직접 연결의 검증 결과를 구분한다.

## 전송 품질·출력 정보 (0.3.27-dev / code 29)

공통 전송 설정에서 자동/원본/직접 상한을 저장한다. Media3 AudioTrack의 실제 routedDevice·PCM 형식과 OS 종량제 판정을 Core에 보고하고 현재 위치에서 정책 변경을 적용한다. 고해상도 PCM은 가능한 경우 float 출력 경로를 사용한다. 근처 기기 권한·Companion 등록을 사용자가 승인하면 실제 A2DP 출력의 코덱 조회를 시도한다. OS 숨김 API 제한은 우회하지 않으며 실패 사유를 표시한다. 실제 무선 kbps는 측정하지 않는다. [등록 방법·한계](native-output.ko.md). 변환 스트림은 원본 오프라인/임시 캐시와 분리하며, 시간 탐색·복구 때 서버 offset을 중복 적용하지 않는다. 실기기 확인은 보류. [사용·제약](stream-quality.ko.md).


## 구조와 사용

`platforms/android`는 공통 React Controller의 빌드 결과를 APK에 포함한다. 별도 Kotlin 목록·스마트 규칙 화면은 없다. WebView의 제품 API 호출은 공통 TypeScript 클라이언트를 거쳐 Android HTTP 어댑터로 전송한다. 지정한 HTTPS Core origin만 허용하고 인증서 오류·리다이렉트로 우회하지 않는다.

- 패키지: `org.musiccore.android`, Android 8/API 26 이상, compile/target 36.
- 검증용 빌드: `0.3.24-dev` / versionCode 26. 배포 파일은 `output/android/MusicCore-0.3.24-dev.apk`다. 상태 표시줄·내비게이션·컷아웃·키보드 여백을 네이티브 컨테이너에서 처리한다. 공통 저장 필터와 AutoDJ 소스별 누적 추가 수 화면을 포함하며 Kotlin에 규칙/배분 업무 로직을 추가하지 않았다. 기존 `0.2.0-dev`에 오프라인 기능이 들어 있다고 취급하지 않는다. 공통 AutoDJ 기준 곡 화면, 스트리밍 오류 복구와 Core의 다음 곡 사전 승인을 포함한다. 폰 설치/실사용은 보류다. [최신 수정·검증 범위](now-playing.ko.md).
- Android 뒤로 버튼/제스처는 공통 화면의 확장 재생 화면·메뉴·곡 정보·이전 화면을 먼저 처리한다. API 33 이상은 OnBackInvokedCallback, 이전은 legacy 콜백으로 연결하고 늦은 JS 응답·중복 Back·Activity 종료를 처리한다. 네이티브에 화면/목록 로직을 복제하지 않는다.
- M3U 파일 선택·저장은 시스템 SAF 어댑터를 사용한다. 최대 2MiB, 사용자 선택 문서 URI, 요청 ID·계정·화면 수명 검사를 적용하며 전체 저장소 권한은 추가하지 않는다. 경로/인코딩/곡 선택은 공통 화면과 Core가 담당한다. [사용법](playlist-files.ko.md).
- Media3 1.10.1의 ExoPlayer·MediaLibraryService·MediaSession. 서버 큐와 출력 임대는 Core가 관리하며 서비스가 조회·실제 위치 보고를 담당한다.
- 다음 한 곡을 Core가 정하고 Media3 playlist에 준비한다. 자동 전환 뒤 디코더를 다시 준비하거나 위치를 되돌리지 않는다. 명령 변경·응답 유실·다음 파일 오류·계정 경계를 처리한다. 구형 Core에서는 기존 종료 보고 경로를 사용한다. [사용·검증·gapless 한계](prepared-playback.ko.md).
- 화면 종료와 재생 서비스 수명을 분리했다. MediaSession을 명시적으로 서비스에 등록한다. 오디오 포커스 상실·이어폰 분리에는 일시정지를 요청한다.
- Core 출력은 15초 임대 만료 시 멈춘다. 사용자가 **저장된 음악**에서 재생을 시작하면 별도의 기기 큐를 사용한다. Core 큐는 교체하지 않는다.
- 잠금 화면/시스템 미디어 키와 Android Auto용 앨범·목록·검색 MediaLibrary 계약을 제공한다. **저장된 음악 → 보관 목록 → 곡**은 Core 접속 없이 탐색·재생한다. 한 곡을 고르면 그 저장 목록 전체를 큐로 열고 고른 중복 항목 위치에서 시작한다. 준비·일시정지 상태의 곡 이동은 자동 재생하지 않는다. 이 구현의 존재와 실제 차량/Bluetooth 검증은 구분한다.
- 오프라인 전용 검색 요청은 저장곡 제목·아티스트·앨범에서 단어별 포함 검색을 한다. 일반 서버 검색이 실패한 경우에도 저장곡을 조회한다. 결과는 곡 ID 중복을 제거하며 최대 5,000곡이다. 검색 요청 메타데이터를 전달하는 시스템 재생 요청도 처리한다. 실제 차량 음성 인식/Assistant 검증은 남아 있다.
- 저장 목록 갱신·다운로드·보관 해제는 구독 중인 미디어 화면에 최대 0.5초 주기로 모아 변경 알림을 보낸다. 계정·목록 revision·중복 위치가 달라진 오래된 선택은 재조회하도록 거절한다.
- 다운로드·SQLite·작업 예약은 플랫폼 코드, 저장 관리·충돌 선택 화면은 공통 Controller다. [오프라인 계약](offline.ko.md).
- 저장곡의 순서·위치·반복·셔플 순서와 누적 청취는 SQLite v8에 보관한다. 공통 화면의 **이어서 재생** 또는 활성화한 시스템 재생 버튼으로 복원하며 앱 실행 시 자동 재생하지 않는다. 위치/이력 쓰기는 직렬 I/O 작업열을 사용한다.

- SQLite v8은 커버·가사 캐시·목록 편집본·누적 청취와 전송 요청을 보관하며 v1~v7의 목록·이력·다운로드를 보존한다. WebView는 계정 범위를 검사하는 로컬 URL로 커버를 읽는다. 파일 접근 권한은 열지 않는다. 현재 곡의 작은 썸네일만 MediaSession에 제공한다.

완료된 목록은 자동 갱신 중에도 원본 revision과 순서를 유지한다. 기기에서 직접 편집한 순서는 별도 보관하고, 새 결과는 파일 확인 후 공개한다. 공통 화면의 다운로드 수·재생 가능 수·파일 누락 안내와 선택 참조를 함께 사용한다. [사용·이행·검증](offline-snapshots.ko.md).

## 확인한 것 / 남은 것

2026-09-30 실제 Android 테스트 기기/API 36에서 이전 네이티브 빌드의 원본 FLAC 재생 위치 진행과 Core 보고를 확인했다. HTML audio에 소스를 넣지 않고 Media3로 재생했다.

실기기 instrumentation 4개 통과: HTTPS origin 검증, 서비스 명령의 일회용 내부 capability, MediaLibrary 탐색·검색, 원본 전송. FLAC 83,525,596바이트와 MP3 4,932,017바이트의 SHA-256은 독립 원본 값과 일치했다. 측정 시간은 각각 2.032초/0.176초였다. `output/native-instrumentation.txt`가 근거다.

첫 화면 꺼짐 검사에서 서비스 유지 문제를 발견해 세션 등록을 수정했다. 이후 검사는 USB 연결이 끊겨 완료하지 못했다. **백그라운드·잠금 화면·Bluetooth·Android Auto 실사용 통과로 표시하지 않는다.**

사용자가 폰 검사를 나중으로 미뤘다. 최신 공통 화면 내장·native HTTP·오프라인 APK는 빌드 검증만 했으며 휴대폰 설치/실행 검증은 보류다. 이전 원격 WebView에서 나타난 DNS 오류의 해결도 최신 APK 실기기에서 다시 확인해야 한다.

추가 instrumentation `OfflineStoreTest`는 목록 중복·공유 파일 보호·저장 한도·변경 충돌을 검사하도록 작성했으나 아직 실행하지 않았다. 차량 헤드유닛, Bluetooth 하드웨어, 장시간/절전/재부팅, 네트워크 전환 검사는 남아 있다.

## 빌드

Windows 한글 경로에서는 Gradle의 JVM 인수 파일 인코딩을 맞추기 위해 아래 COMPAT 옵션을 사용한다. Linux/macOS는 생략할 수 있다. JVM 테스트 114개는 PC에서 실행하며 실기기 검사를 대신하지 않는다. 선택 실행하는 실제 Core 조회 1개는 별도다. Robolectric 4.17/API 34는 테스트 의존성이며 APK 런타임에 넣지 않는다.

공통 Controller를 먼저 `npm run build`하고 Android 디렉터리에서 다음을 실행한다.

```powershell
.\gradlew.bat --no-daemon '-Dorg.gradle.jvmargs=-Xmx2048m -Dfile.encoding=COMPAT' -PcoreUrl=https://music.example.com :app:testDebugUnitTest :app:assembleDebug :app:assembleDebugAndroidTest
```

`app/build/outputs/apk/debug/app-debug.apk`를 사용한다. Core 토큰이나 NAS/Navidrome 비밀번호는 APK에 넣지 않는다. 토큰은 현재 프로세스 메모리에만 두므로 토큰 인증 사용자는 프로세스가 종료되면 다시 입력해야 한다. 현재 운영 Tailscale 자동 인증 경로에는 토큰 재입력이 필요 없다.

기기 검사 재개 시: 최신 APK 설치 → Tailscale 연결 → 원본 재생 → 화면 꺼짐/알림 제어 → Bluetooth → 네트워크 차단 후 저장곡 → 재접속 충돌/이력 → Android Auto 순서로 확인한다. DAC·Bluetooth 출력의 bit-perfect 여부는 파일 해시 검사와 별도다.

## 일반 목록 편집 동기화

공통 Controller에서 오프라인 일반 목록 생성·이름/곡/순서 편집·충돌 비교를 제공한다. Android는 SQLite v6로 편집본과 전송 요청을 보존한다. Core 영수증은 목록 변경과 원자적으로 저장되며 중복 재시도가 새 상태를 덮어쓰지 않는다. Core 100·Controller 11·Android 41 검사, 운영 PostgreSQL 5,000항목·충돌·재시도와 데이터 보존 검사 통과. APK 0.3.6-dev / code 8은 폰 미설치·실기기 미검증이다. 스마트 규칙 오프라인 편집은 0.3.14에서 추가했다. 자동 병합은 없다. [스마트 편집 사용법](offline-smart.ko.md). [자세한 사용/검증](offline.ko.md).


## 임시 재생 캐시

Media3의 단일 캐시 인스턴스와 LRU를 사용한다. 기본 128MiB, 사용자가 0(끔) 또는 16~2048MiB로 설정한다. 다음 두 곡의 앞부분 미리 받기는 네트워크·임대·실제 재생 상태를 검사한다. 원본/계정별 key이며 API 토큰을 디스크에 저장하지 않는다. [사용법과 검증 경계](stream-cache.ko.md).

## 스트리밍 오류 복구

Media3 기본 전송 재시도 이후 임시 통신 오류만 새 재생 주소로 최대 3회 재준비한다. 멈춘 위치와 큐를 보존하며, 대기 중 최신 Core 명령·출력 세대·계정·임대를 재확인한다. 임대 만료 후 자동 출력 탈취는 하지 않는다. 오류 상태의 MediaSession prepare도 기존 Core 명령을 사용한다. 저장곡은 네트워크 실패의 자동 대체 경로로 사용하지 않는다. [정확한 동작과 PC 검증](playback-recovery.ko.md).

## 서버 앨범·목록 탐색

서버 앨범/목록의 한 곡을 고르면 Core가 전체 큐를 열고 선택한 중복 위치를 유지한다. Android는 계정·목록·revision·인덱스를 전달하고 정렬/스마트 규칙은 Core에서 실행한다. 준비와 일시정지 선택은 재생 의도를 유지한다. 새 Core API가 필요하며 실제 차량 검증은 보류다. [사용법·호환·검증](media-library.ko.md).


## 공통 목록 화면 0.3.11

긴 목록 표시를 추가한 빌드는 **0.3.11-dev / versionCode 13**이다. 공통 앨범·재생목록·큐의 100행 페이지 처리와 현재 곡 찾기를 포함한다. 네이티브 어댑터 코드는 변경하지 않았다. Controller 14개·TypeScript·Vite·APK 빌드, HTTPS/로컬/APK의 공통 화면 3파일 일치를 확인했다. 직전 Android 70개·Core 119개는 이번에 재실행하지 않았으며 폰 설치·실기기 시험은 보류다. [목록 사용·검증](large-lists.ko.md), `output/large-list-apk.json`.


## 조회 전송 취소 0.3.12

**0.3.12-dev / versionCode 14**에서 도입했다. 공통 검색 취소를 Android JSON HTTP의 OkHttp Call 취소까지 연결한다. GET/HEAD·조회 POST에만 Controller 취소를 적용하고 저장/재생 명령과 독립 서비스/Worker는 분리한다. 기본 전체 12초, 오프라인 manifest 60초, 추천 미리보기 45초 한도다. Controller 18·Android 76·실제 Core 읽기 전용 조회 1개 통과, APK/계측 APK 빌드 및 공통 화면 해시 일치. 음원 HTTP 경로는 유지하며 폰 설치/실사용은 보류다. [사용·검증](query-cancellation.ko.md).

## AutoDJ 자연 종료 대기 0.3.13

Core가 자연 종료를 반영하면 정지 heartbeat를 보내 연결을 유지하고, 이후 새 재생 ID를 받으면 새 ticket으로 처음 위치에서 준비한다. Core의 사용자 조작·임대·60초 마감 검사를 따른다. Android 77개 검사 통과, 선택 실행용 실제 Core HTTP 검사 1개는 이번 실행에서 제외했다. APK/계측 APK 빌드 완료. 휴대폰 설치·백그라운드 실사용은 보류다. [동작과 근거](autodj-continuation.ko.md).

## 스마트 목록 편집 0.3.14

공통 Controller에서 규칙·정렬·최대 곡 수를 편집하며 Android는 정의와 고정 전송 요청을 SQLite v6에 보관한다. 기존 완료본 재생·스마트 사본·충돌 비교를 지원한다. Core 151·Controller 21·Android 83개 통과, 실제 Core 조회 선택 검사 1개는 제외했다. APK 0.3.14-dev/code 16 및 계측 APK 빌드, 운영 HTTPS/로컬/APK 화면 일치. 폰 설치·실사용 검사는 보류다. [사용·호환·검증](offline-smart.ko.md).

## 누적 청취와 재개 0.3.15

짧은 청취도 SQLite v8에 보관하며 같은 큐/곡/원본을 이어 들으면 같은 이벤트로 누적한다. Core 기능 확인·누적 최대값·본문 일치 응답 정리·계정 격리·100건/60초 작업 한도를 적용한다. Core 157·Android 92개 및 APK/계측 APK 빌드 완료. 폰 실사용과 강제 종료 시험은 보류다. [사용법·검증](offline-history.ko.md).
