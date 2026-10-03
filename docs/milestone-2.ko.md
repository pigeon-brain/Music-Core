# 2차 목표 — 공통 재생 세션과 영속 큐

1차 목표에서 확인한 실제 음악·일반/스마트 목록·PC/Android 공통 Controller를 바탕으로, 브라우저 메모리에 있던 큐를 Core의 PostgreSQL로 옮겼다. UI/UX 재설계는 후순위다.

## 완료 기준

- [x] 사용자별 재생 세션과 순서·중복을 보존하는 큐를 PostgreSQL에 저장한다.
- [x] 곡·일반 목록·스마트 목록 결과로 큐를 만들고 다음 재생/추가/이동/제거를 수행한다. 스마트 결과를 넣은 시점의 순서를 명시한다.
- [x] 큐 버전과 명령 ID로 동시 편집 충돌 및 요청 재시도에 의한 중복 변경을 막는다.
- [x] 같은 React/TypeScript Controller를 PC와 Android에서 사용해 현재 세션·큐·곡·재생 상태를 공유한다.
- [x] 출력 장치의 실제 재생 보고와 Core의 요청 상태를 구분한다. 끊긴 브라우저를 재생 중이라고 표시하지 않는다.
- [x] 재접속·Core 재시작 후 큐를 보존하고, 브라우저 출력의 소유권 충돌과 오래된 상태 보고를 처리한다.
- [x] 실제 운영 음악으로 두 Controller 간 제어·권한·충돌·복구를 검증하고 배포한다.
- [x] 로컬 운영 문서에 실제 제공하는 세션·큐 사용법과 운영 방법을 반영한다.

현재 브라우저 출력의 수명은 해당 브라우저에 의존한다. Controller를 닫아도 재생하는 독립 Endpoint, Android 네이티브 백그라운드·미디어 세션·저장, DSP·멀티룸은 각각 후속 어댑터와 실제 출력 검증이 필요하다. 이번 목표로 이 기능들을 완료 처리하지 않는다.

API와 세션 모델은 OS 공통으로 구현한다. Android 전용 목록·규칙·세션 화면을 별도로 만들지 않는다. NAS 원본 읽기 전용과 기존 Navidrome 사용자 데이터의 소유권을 유지한다.

## 근거

- [현재 검증 결과](status.ko.md), [사용법과 API 경계](playback-sessions.ko.md).
- Python 42개, Controller 7개 테스트·TypeScript·Vite 빌드 통과.
- 운영 PostgreSQL 검증: `deploy/verify-playback.py`, `playback-api.json`.
- Android 테스트 기기 실제 Android와 PC의 동일 세션·큐·출력 이전·원격 일시정지·다음 곡 확인. `output/playwright/playback/`의 로컬 증거는 공개 배포에 포함하지 않는다.
- Core 중단 후 출력 정지와 확인 불가 표시, 재시작 시 큐·현재 항목·161.844595초 위치 보존: `playback-restart.json`.
- DB 스냅샷을 별도 PostgreSQL에 복원해 신규 세션/명령을 포함한 15개 테이블의 모든 행 수·해시 일치.
