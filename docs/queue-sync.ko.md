# 대규모 재생 큐 동기화

0.3.38-dev/code 40, Windows 0.3.38. 검토·배포: 2026-10-02.

## 동작

- 상태 명령의 `version`과 큐/메타데이터의 `queue_version`을 분리했다. 새 클라이언트는 **실제로 보유한 전체 큐**의 변경 번호를 `known_queue_version`으로 보낸다.
- 일시정지·곡 넘김·탐색·반복 모드·출력 전환·자연 전환은 큐가 그대로라면 `queue: null`과 현재 곡/재생 상태만 반환한다.
- 추가·삭제·이동·실제 셔플 순서 변경·AutoDJ 보충/과거 항목 정리 시 큐 변경 번호를 같은 DB 트랜잭션에서 올린다. 중복 곡은 별도 항목 ID를 유지한다. 끝→처음 반복 중 재셔플도 포함한다.
- 스캔의 실제 메타데이터/가용성 변경, 수동 아티스트 편집은 기존 큐 정보를 무효화한다. 변경 없는 스캔은 큐를 다시 보내지 않는다. 현재는 드문 카탈로그 편집 때 모든 세션을 무효화하는 단순한 정책이다.
- 조회 힌트는 명령 본문·중복 처리 해시와 분리한다. 같은 명령을 재전송하며 전체 응답을 요청해도 영수증을 재사용한다. 구버전 앱의 `known_version`과 전체 큐 응답은 유지한다.
- 권한은 매 조회 시 검증한다. 세션 목록 조회는 곡 수/접근 권한만 검사하며 전체 태그·아티스트 메타데이터를 읽지 않는다.
- 압축을 허용한 클라이언트에 `/api/playback/` JSON만 gzip 레벨 1, 2KB 이상부터 적용한다. `/api/media`, 트랜스코딩, 오프라인 다운로드·Range 경로에는 적용하지 않는다.
- 공통 Controller는 변경 번호가 일치하는 큐만 재사용한다. 보유 큐가 없으면 조건 없이 전체 조회로 복구한다. Android 서비스는 Controller와 자체 큐가 다르면 서버에서 다시 받고, 변경 없는 재생 상태에 전체 MediaItem 목록을 재구성하지 않는다.

## 측정

PC SQLite/TestClient 합성 데이터. 첫 1회를 제외한 3회 중앙값이며 동시 사용자·장시간 부하 측정은 아니다. 기존 동작의 전송 상태 변경 후 전체 큐 응답과 새 동작을 같은 API에서 비교했다.

| 큐 크기 | 전체 JSON | 전체 조회 | 압축 전송량 | 변경 없는 큐의 재생 상태 | 상태 조회 |
| --- | ---: | ---: | ---: | ---: | ---: |
| 10,000 | 7,504,786 bytes | 1,402.55ms | 707,957 bytes | 1,619 bytes | 50.93ms |
| 20,000 | 15,028,386 bytes | 2,992.92ms | 1,415,727 bytes | 1,618 bytes | 80.46ms |

운영 VM의 **별도 PostgreSQL 복원본**, 실제 태그 8,531곡: 전체 8,723,355 bytes / 967.76ms, gzip 1,850,077 bytes / 1,056.49ms, 큐 생략 상태 1,932 bytes / 46.63ms. 압축은 네트워크 바이트를 줄이며 전체 응답 생성 CPU를 제거하는 방식은 아니다.

최초 조회·실제 큐 변경 뒤에는 여전히 전체 큐를 생성한다. JSON 열 로드/권한 검사/현재 위치 찾기/클라이언트 메모리는 곡 수에 비례한다. 항목별 diff·서버 페이지 큐·10만 곡 스캐너를 완성했다고 표현하지 않는다. 일반 재생목록 최대 5,000개, 재생 큐 최대 20,000개 제한은 유지한다.

## 검증

- Core 관련 93개: 큐 명령·중복/동시 수정·권한·셔플/반복·AutoDJ·자연 전환·스캔/아티스트·신규 동기화 계약. 데스크톱 SQLite 기존 테이블의 추가 열 이행과 재시작 반복도 검사.
- Controller 22개: 이전 응답 무시·큐 재사용/불일치 복구·명령 즉시 무음·출력 임대·네이티브 전달·드래그. TypeScript/Vite 통과.
- Android 38개: QueueSync 3, PreparedPlayback 10, CoreHttp 6, CoreMediaLibrary 6, CoreStreamRecovery 13. 실제 Media3 연속 WAV 디코딩을 포함하는 JVM/Robolectric 검사이며 실물 휴대폰/Bluetooth 검증은 아니다.
- 실제 브라우저에서 로컬 Core 전체 랜덤 재생→일시정지→다음 곡→재생 화면: 큐 유지, 작은 명령 응답, renderer 오류 없음.
- Windows 0.3.38을 운영 HTTPS Core에 연결해 큐 변경 번호 조회·생략 응답·재생 화면 확인. renderer 오류 없음.
- 운영 DB 복원본 Alembic upgrade/check, 변경 전후 모든 기존 열의 지문 일치, 8,531곡 큐/명령/출력 연결 및 원본 65,536바이트 Range 비교. 음원 응답에는 gzip 미적용.

## 배포·복구

- DB revision `f519c7e3a842`: `playback_sessions.queue_version` 기본값 1을 추가한다. PostgreSQL은 서비스 계정으로 Alembic을 실행한다. 기존 Windows SQLite에는 Core 시작 시 같은 열을 추가한다.
- 운영 백업: `/path/to/music-core-backup`. `code.tar.gz`, `core.env`, `before.dump`, 서비스 정지 직후의 `pre-apply.dump`. `preflight.log`는 비공개 운영 진단 자료.
- APK: `output/android/MusicCore-0.3.38-dev.apk`, 7,471,901 bytes. SHA256 `04449bf0d43a694712b6099a2cc439fd799495a6ca60059f2c2b604335462324`.
- APK·Windows Controller·내장 로컬 Core·운영 HTTPS의 공통 빌드 파일 바이트 일치. 최신 휴대폰 설치/실사용 검사는 사용자 요청으로 보류.
- 기존 코드로 복구할 때 추가 열을 삭제할 필요는 없다. DB 전체 되돌리기는 배포 이후 청취/목록 수정까지 되돌리므로 통상적인 코드 복구와 구분한다.

근거 보고서: `output/queue-sync-benchmark.json`, `queue-sync-deployment.json`, `queue-sync-release.json`, `queue-sync-ui.json`, `queue-sync-windows.json` (개인 운영 산출물, 공개 소스 배포 대상 아님).
