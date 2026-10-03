# 공통 앱과 OS별 구성

근거: 사용자 원안 [11.2 앱은 웹부터 시작한다](source/platform-plan.ko.md), 원안 3·8·9장, 사용자의 OS 공통 구조 재확인.

```text
Music Core (공통 서버)
  라이브러리 · 사용자 데이터 · 스마트 규칙 · 추천 · 서버 재생 세션/큐
          ↕ 공통 API
Controller (React / TypeScript, 하나의 코드)
  탐색 · 검색 · 목록/규칙 편집 · 재생/장치 제어 · DSP 설정
          ↕ 플랫폼 어댑터 계약
  Web     Android      Windows/Linux/macOS      iOS
  브라우저  앱 패키징     앱 패키징/오디오 장치       후속 어댑터
           MediaSession 네이티브 출력/미디어 키     네이티브 재생
           저장/백그라운드
```

## 공통으로 유지할 부분

- 목록·스마트 규칙의 데이터, 검증, 권한, 버전 충돌은 Core가 소유한다.
- 사용자가 조작하는 검색·목록·규칙 화면은 `controller` 한 곳에서 구현한다.
- `controller/src/api/client.ts`는 제품 API 통신과 인증·오류 처리를 공통으로 담당한다. Android는 이 클라이언트에 HTTP 전송 어댑터를 제공한다. 화면이 닫힌 뒤의 출력 보고·파일 전송은 플랫폼 서비스가 같은 Core 계약으로 수행하며 제품 규칙이나 목록 화면을 복제하지 않는다.
- 서버 재생 세션과 큐는 Core의 PostgreSQL이 소유하고 Controller 여러 개가 동일 상태를 본다. `usePlayback`이 공통 제어를, `BrowserEndpoint`가 HTML audio·기기 보고를 담당한다. 네이티브 어댑터도 같은 세션·명령·출력 권한 API를 사용한다. [현재 동작과 경계](playback-sessions.ko.md).
- Core 저장소로 등록한 Navidrome과 AudioMuse는 Core 어댑터를 통한다. 별도로 공통 플레이어의 OpenSubsonic 공급자가 Navidrome에 직접 연결한다. 직접 모드의 큐·오프라인 목록·보류 쓰기는 공통 플레이어가 소유하고 플랫폼 어댑터가 네이티브 인증·음원 전송·백그라운드 재생을 담당한다. Windows 0.3.56은 앱 번들 화면에서 Core 없이 직접 연결한다. Android의 직접 연결 백그라운드 기록·복구는 개발 중이다.
- Core는 `/rest/*.view` OpenSubsonic API도 제공한다. 다른 플레이어의 표준 탐색·미디어·기록·목록 요청은 같은 권한·카탈로그를 사용한다. [현재 지원 범위](opensubsonic.ko.md).

## OS별로 분리할 부분

- 설치/업데이트, 시스템 미디어 세션, 오디오 출력 장치, 파일 저장소, 백그라운드 작업과 플랫폼 권한.
- 플랫폼이 제공하지 않는 기능은 지원 불가로 알린다. 웹으로 포장했다는 이유만으로 오프라인·백그라운드·USB DAC를 지원한다고 표시하지 않는다.
- 웹은 현재 기본 구현이다. 데스크톱 패키징은 원안의 Tauri 등을 검토하고, Android도 공통 Controller를 유지하는 방식으로 플랫폼 어댑터를 붙인다.

`NavidromeAndroid`는 초기 참고 프로토타입이며 제품 Controller의 별도 구현으로 확대하지 않는다.

Android 검증용 APK는 동일 `controller/dist`를 포함하고 Media3·MediaSession·WorkManager·SQLite 어댑터를 연결한다. [네이티브 검증 범위](android-native.ko.md), [오프라인 계약](offline.ko.md). 명시적으로 저장곡 재생을 선택했을 때만 기기 큐를 사용하며 Core의 공유 큐를 덮어쓰지 않는다.
