# 1차 실사용 목표

음악 폴더와 Navidrome을 연결하고, OS 공통 Controller로 일반·스마트 재생목록을 조회·편집·재생한다. Android에서도 같은 Controller를 사용한다. UI 재설계는 후순위다.

## 완료 기준

- [x] PostgreSQL을 사용하는 Core에서 원본을 변경하지 않고 음악을 스캔한다.
- [x] Navidrome의 사용자 기록과 재생목록을 가져온다.
- [x] 실제 곡으로 일반 목록의 중복·순서·충돌 검사와 중첩 AND/OR/NOT 조건을 검증한다.
- [x] OS 공통 Controller로 Core 목록 조회·편집·원본 재생이 동작한다. Android 전용 목록·규칙 화면을 별도 구현하지 않는다.
- [x] 승인된 기기의 자동 접속을 확인한다.
- [x] Android 실기기에서 같은 Controller의 자동 접속·조회·편집·저장·재생을 확인한다. Android 테스트 기기 / Android 16 / Chrome 153, [검증 범위](android-verification.ko.md).
- [x] PostgreSQL 데이터 복원, 서버 재시작과 정기 백업을 검증한다.

Android 네이티브 재생·백그라운드 실행·저장은 이후 플랫폼 어댑터로 붙이고 실제 기기에서 검증한다. 공통 웹 재생을 네이티브 기능 완료로 표시하지 않는다.

## 참고 설계

- Symfonium: [스마트 필터](https://docs.symfonium.app/wiki/other/smart-filters/)를 스마트 목록으로 저장하고, [오프라인 정책](https://docs.symfonium.app/wiki/other/offline-media-cache-and-downloads/)을 목록과 별도로 지정하는 사용자 흐름을 참고한다.
- Roon: [저장한 Focus와 북마크](https://help.roonlabs.com/portal/en/kb/articles/faq-what-is-bookmark-how-can-i-save-bookmarks)의 필터·정렬 재사용을 후속 프리셋 설계에 참고한다.
- 위 내용은 공식 문서에서 확인한 동작이다. 비공개 프로그램의 내부 구현을 확인한 것으로 간주하지 않는다.
