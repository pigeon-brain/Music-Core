# Android 0.3.107-dev

[APK 다운로드](https://github.com/kimwoo666/Music-Core/releases/download/v0.3.107/MusicCore-0.3.107-dev.apk) · [릴리스와 SHA-256](https://github.com/kimwoo666/Music-Core/releases/tag/v0.3.107)

비공개 저장소이므로 접근 권한이 있는 GitHub 계정으로 로그인한 상태에서 다운로드한다. 기존 개발 서명과 applicationId를 유지하며 versionCode는 107이다. 기존 앱에 업데이트 설치할 수 있다. 서버 주소·사용자 계정은 APK에 포함하지 않는다.

## 포함한 변경

- 최신 공통 Controller의 랜덤 믹스에서 앨범 목록을 바로 표시하고 검색 옆에서 곡/앨범을 선택한다. 목록 재생·큐에 추가를 쉽게 표시한다.
- 상세설정은 접고 제목 제외와 일반 조건은 선택 사항이다. 스마트 목록의 여러 제외 조건과 NOT 편집을 유지한다.
- 공통 재생 화면의 긴 텍스트·별점·음량/재생 바·알림 닫기와 앨범 미리보기 통일 등 0.3.97 이후 변경을 포함한다.

## 확인 범위

Android APK 빌드·기존 서명 일치·DEX 내부 versionCode107/versionName0.3.107-dev·빈 기본 서버 주소·공통 Controller37개 파일의 바이트 일치를 확인했다. 기존 연결/오프라인/네이티브 백그라운드 어댑터를 포함한다. 이번에는 Android 소스 기능을 새로 이식하지 않고 최신 공통 화면을 패키징했다.

휴대폰 실제 설치·백그라운드 장시간 재생·차량·USS/RSS/CPU는 이번 배포에서 새로 확인하지 않았다. 기존 공통 화면 검사는 [0.3.107 화면 검증](random-mix-browser-0.3.107.ko.md)을 따른다.

이번 GitHub 산출물은 Android APK·manifest·SHA256SUMS다. Windows0.3.107은 로컬 설치본이며 이 릴리스에 ZIP을 추가하지 않았다. Linux·서버 산출물은 갱신하지 않았다. 운영 Core는 기존 Python이고 미완료 Go 후보를 서버 교체 완료로 표시하지 않는다. 프론트는 beta이며 0.4.0은 Go 운영 교체 검증 후다.
