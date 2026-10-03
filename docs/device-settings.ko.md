# 기기 권한·재생 설정 접근

## 적용 범위

Android 0.3.30-dev / versionCode 32, 공통 Controller.

- 탐색 메뉴에 **기기·재생 설정**을 추가했다. 관리자 권한과 관계없이 현재 플레이어의 전송 품질을 설정한다.
- Android의 근처 기기 상태, 앱 권한 설정, Bluetooth 설정, 조회용 기기 등록·해제를 첫 패널에 둔다.
- 권한이 이미 허용돼도 OS 설정 버튼이 남는다. 서버 연결 중·연결 실패 화면에서도 같은 메뉴로 기기 권한을 연다.
- 네이티브 기능 조회 실패 시 메뉴를 숨기지 않고 오류와 재시도를 표시한다. OS 설정에서 돌아오면 권한 상태를 새로 읽는다.
- 전송 품질은 두 번째 패널에서 관리한다. 기존 서버 관리와 확장 재생 화면 경로도 유지한다.

## 원인

기존 BluetoothAccess는 네이티브 기능 조회가 성공하기 전에는 null을 반환했다. 연결 실패도 숨겨졌고, 권한을 허용하면 앱 설정 버튼이 사라졌다. 별도 기기 설정 메뉴 없이 서버 관리의 전송 품질 아래에만 있었다.

## 검증

- TypeScript 검사, Vite production build, Android assembleDebug 통과.
- 실제 공통 App을 Chromium에서 구동하고 Android 브리지만 fixture로 대체했다. 비관리자 메뉴 접근, 미허용→허용 후 설정 버튼 유지, 두 OS 설정 액션, 등록→해제, 전송 상한 저장과 자동 모드 복귀를 확인했다.
- 기능 조회 실패→재시도, 서버 오프라인 상태의 권한 접근→뒤로 가기도 확인했다.
- 360/390px 모바일과 1365px 브라우저 화면을 검사했다. 좁은 화면에서 설정 버튼 줄바꿈과 가로 넘침 방지를 확인했다.
- 결과: `output/device-settings-ui.json`, 화면: `output/device-settings-*.png`.
- 운영 HTTPS/dist/APK 내장 화면 일치와 NAS 복사본 SHA-256을 확인했다. `output/device-settings-final.json`.
- 휴대폰 설치, Android 시스템 권한 창·Bluetooth 설정 창과 실제 버즈 코덱 조회는 이번에 검사하지 않았다. fixture의 허용 상태를 실기기 권한 승인으로 취급하지 않는다.

## 배포

- APK: `output/android/MusicCore-0.3.30-dev.apk`, 7,434,612 bytes.
- SHA-256: `6be231f4cae1a068752bd75b18e443d4f7ecdc72a1384f6e2917c2f6c787bd06`.
- 공통 웹 화면은 서비스 재시작·Core 코드·DB 변경 없이 반영했다.
- 이전 화면 복구점: `/path/to/music-core-backup`.
