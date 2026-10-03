# Android 시스템 바와 화면 여백

## 사용

- 수정 APK: **0.3.21-dev / versionCode 23**. 배포 위치는 **`output/android/MusicCore-0.3.21-dev.apk`**다.
- 기존 Music Core 위에 업데이트 설치한다. 앱 데이터 삭제는 필요 없다.
- Android의 제스처/3버튼 내비게이션, 시스템 바 표시·숨김에 따라 앱 영역을 다시 계산한다. 앱이 사용자의 시스템 바 설정을 강제로 바꾸지는 않는다.
- 가로 화면의 카메라 컷아웃·측면 내비게이션과 키보드 영역도 피한다. 키보드를 닫으면 원래 앱 영역으로 돌아간다.

## 수정

이전 MainActivity는 API 30 이상에서만 WebView 자체에 padding을 설정했다. 웹의 고정 위치 버튼이 사용하는 표시 영역을 바깥 컨테이너로 제한하지 않았고 displayCutout 처리가 없었다.

`ControllerWindow`가 WebView를 FrameLayout 안에 넣고 AndroidX WindowInsetsCompat으로 시스템 바·컷아웃·IME의 각 방향 최대 여백을 적용한다. 따라서 하단 고정 재생바, 상단 메뉴, 서랍 화면이 동일한 축소 viewport를 사용한다. 숨겨진 바의 최대 높이를 계속 예약하지 않으며 매 이벤트의 실제 여백으로 덮어써 누적되지 않는다.

부모가 처리한 inset은 0으로 바꿔 자식에게 계속 전달한다. CSS safe area와 IME 여백의 중복 적용 및 오래된 여백이 남는 문제를 피한다. `adjustResize`, attach 시 첫 inset 요청, 밝은 화면에 맞는 시스템 아이콘 설정을 함께 적용했다. 공통 Controller·Core·재생 서비스·음원 전송·SQLite 스키마는 변경하지 않았다.

## 검증과 한계

- Robolectric의 Android API **26·29·34·36**에서 관련 검사 **12개 통과**.
- 하단 48→24→0→48 전환, 반복 이벤트의 비누적, 키보드 표시·크기 변경·닫기, 가로 컷아웃/측면 바, 숨겨진 바의 공간 반환, 자식에게 전달되는 0 inset 갱신을 검사했다.
- PC 검사는 실제 FrameLayout과 일반 자식 View의 배치·크기·inset 전달을 확인한다. Robolectric은 Chromium 렌더러를 실행하지 않으므로 실제 WebView 렌더링/터치나 휴대폰 통과를 뜻하지 않는다.
- APK 빌드 성공. Core/Controller 전체 검사는 이번 Android 화면 수정으로 다시 실행하지 않았다.
- 실기기에서는 제스처/3버튼 각각에서 상단 메뉴·하단 재생 버튼 터치, 키보드 열기/닫기, 회전 후 화면을 확인해야 한다. 폰 검사는 기존 사용자 요청에 따라 보류한다.

근거: `platforms/android/app/src/test/java/org/musiccore/android/ControllerWindowTest.kt`, `output/android-insets.json`. [참고 분석](reference-review.ko.md).
