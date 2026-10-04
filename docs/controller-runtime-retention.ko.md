# Controller 재생 보고와 선호도 캐시

검토일: 2026-10-04. 기준 소스는 배포된 **0.3.89 / `e4d23e2`**다. 아래 변경은0.3.90에 적용했으며 Windows 설치·실제 서버 적용과 새 재생 측정은 [성능 비교](performance.ko.md)에 따로 기록한다. 이 문서의 집중 검사 수치는 전체 앱 메모리나 Android 휴대폰 검증을 대신하지 않는다.

## 확인한 경로와 변경

| 경로 | 기존 동작 | 변경 |
|---|---|---|
| `controller/src/playback/localQueue.ts` → `presentation.ts` | 위치 보고가 같은 곡 메타데이터·출력 품질·AutoDJ 객체를 재사용해도, 표시 변경 비교가 양쪽 값을 매번 JSON으로 직렬화 | 같은 참조이면 비교 종료. 새로 디코딩된 객체는 기존 JSON 값 비교 유지 |
| `controller/src/api/directApi.ts`의 곡 선호도 조회 | 메모리 Map의 기존 512개 제한을 PATCH에서만 적용. 읽기만 하는 긴 재생·탐색에서는 방문한 값이 계속 남음 | GET·PATCH 모두 최근 사용 순서를 갱신하고 기존 512개 제한 적용 |
| 같은 API의 오래된 항목 PATCH | 513개 이상 읽은 뒤 오래된 Map 키를 수정하면, 정리 과정에서 그 키를 지우고 반환값이 `undefined`가 될 수 있음 | 저장한 값을 직접 반환. 비동기 저장 중 다른 요청이 캐시 항목을 퇴출해도 응답은 저장한 값 유지 |

선호도의 소유자는 계정별 `controller/src/api/playerStore.ts` 저장소다. Map 퇴출은 참조만 해제하며 IndexedDB 값·별점·좋아요·사용자 필드·재전송 outbox를 삭제하지 않는다. 다음 요청은 저장소에서 다시 읽는다. 버전 충돌 검사와 공급자 메타데이터 갱신, 서버 별점 변환은 기존 경로를 유지한다.

`presentationChanged`의 빠른 비교는 새 값 캐시를 만들지 않는다. Core에서 새 객체가 도착하면 기존 값 비교가 실행되어 메타데이터·커버 ID·출력 품질·AutoDJ 안내 변경을 반영한다. 같은 객체를 제자리 수정하는 경우에는 이전 JSON 비교도 양쪽에서 이미 수정된 같은 객체를 읽었으므로, 이번 변경이 추가로 변경 감지를 생략하는 것은 아니다.

## 성숙한 구현과 비교

- **TanStack Query 5.90.2 / MIT / `0eaafe08212f1caceb67259046c53d9b1a1a4f9b`**: [`packages/query-core/src/utils.ts`](https://github.com/TanStack/query/blob/0eaafe08212f1caceb67259046c53d9b1a1a4f9b/packages/query-core/src/utils.ts)의 `replaceEqualDeep`은 참조가 같으면 반환하고, 새 객체에서는 하위 값을 비교해 공유한다. `replaceData`의 JSON 직렬화 가능 값 계약도 확인했다. 우리 로컬 큐는 이미 변경되지 않은 값을 공유하므로 첫 참조 비교만 적용했다. 재귀 구조 공유·트리 사본이나 Query 런타임을 추가하면 현재 경로에 불필요한 작업과 의존성이 생기므로 편입하지 않았다.
- **node-lru-cache 11.2.2 / ISC / `375406d360c9fb87e101c505b8fe26a1336e3f48`**: [`src/index.ts`](https://github.com/isaacs/node-lru-cache/blob/375406d360c9fb87e101c505b8fe26a1336e3f48/src/index.ts)의 `get`·기존 키 `set`은 최근 사용 위치로 옮기고, 새 키 `set`은 최대 개수에서 가장 오래된 항목을 퇴출한다. 크기·TTL·비동기 fetch 실패 정책과 별도로 개수 제한을 확인했다. 우리 512개 선호도 캐시는 영속 저장소에서 재조회할 수 있어 Map의 삭제·재삽입과 기존 개수 제한만 적용했다. TTL·연결 리스트·fetch 관리나 새 의존성은 넣지 않았다.

고정 버전의 실제 소스와 LICENSE를 읽어 비교했으며, upstream 코드를 직접 복사하지 않았다. 캐시 미스·저장 실패·버전 충돌의 의미는 Music Core의 기존 저장/API 경계에 남는다.

## 집중 검사

`controller/tests/runtime-retention.test.mjs`의 네 검사는 변경 전 **세 실패·한 통과**였다. 동일 참조 직렬화가 계속 발생하고, 읽기 캐시가 퇴출되지 않으며, 오래된 항목 PATCH 응답이 사라지는 문제를 각각 재현했다.

변경 후 새 네 검사와 `controller/tests/direct-provider.test.mjs`의 기존 15개 공급자 검사, 합계 **19개 통과**:

- 로컬 재생 보고 1,000회에서 큐 참조 유지·화면 변경 없음·같은 값 직렬화 없음.
- 새 객체의 같은 값은 표시 변경 없음. 별점·좋아요·커버·참여 아티스트·품질·AutoDJ 안내·큐 변경은 감지.
- 512개 초과 조회에서 최근 읽은 항목 유지, 퇴출한 항목 저장소 재조회, 별점 4.5·좋아요·사용자 필드·버전 보존 및 오래된 버전 PATCH의 409 유지.
- 513개 조회 후 오래된 항목 PATCH 응답, 같은 계정의 새 API 인스턴스에서 별점 3.5·좋아요 복원, 다른 계정 격리.
- 기존 공급자 큐 명령·중복 처리·빈 큐·목록 페이지·원본 오프라인 저장·별점·스마트 목록·청취 재전송·동시 outbox 쓰기 검사를 함께 통과.

## 1,000회 보고의 직렬화 기록

동일한 `LocalQueue.report` 결과 쌍을 변경 전 `e4d23e2` 함수와 현재 함수에 각각 전달했다. 곡 하나, ASCII 메모 4,000자, 같은 메타데이터·품질·AutoDJ 참조를 사용했다. 계측 대상은 이 세 값의 `JSON.stringify` 호출과 반환 문자열이다.

| 계측 | 변경 전 | 변경 후 |
|---|---:|---:|
| 호출 수 | 6,000 | 0 |
| 생성 문자열의 UTF-8 바이트 합계 | 8,424,000 | 0 |
| 생성 문자열의 UTF-16 코드 단위 합계 | 8,424,000 | 0 |

각 문자열 길이를 더한 누적 생성량이며 동시에 보관되는 양이나 JS 힙 사용량이 아니다. fixture 문자열이 ASCII여서 바이트 수와 코드 단위 수가 같다. 보고 주기·실제 메타데이터 크기가 다른 실행에는 이 합계를 그대로 적용할 수 없다. **전체 앱 USS/RSS·실제 힙·CPU 절감률은 이 검사에서 측정하지 않았다.**

원시 기록과 실행 보조 파일은 ignored `.local/controller-presentation-1000.json`, `.local/measure-controller-presentation.mjs`에 보존하고 일회성 번들은 삭제했다. 부모 통합 검증에서 TypeScript `--noEmit`과 Vite production 빌드가 통과했다. 첫 Vite 실행은 sandbox의 상위 디렉터리 읽기 거부로 실패했고, 승인된 동일 명령 실행으로 빌드를 확인했다. 플랫폼 패키지의 Controller13개 파일과 frozen Core 복사본 SHA가 같았으며 Windows 설치·기존 연결2개 및 실제 서버 적용을 확인했다. 전체 앱 실제 재생 수치는 [성능 비교](performance.ko.md)에 분리했다. 전체 플랫폼 요구의 미완료 범위는 [구현 점검](implementation-audit.ko.md)에 유지하며 Android 휴대폰 검증은 사용자 요청으로 보류 중이다.

## 제외한 Desktop 시작 후보: LocalFiles 지연 생성

`platforms/desktop/main.cjs`는 현재 등록 화면·Core 서버·OpenSubsonic 연결에서도 `LocalFiles`를 만든다. `local-files.cjs` 생성자는 SQLite 연결, WAL과 테이블/인덱스를 준비한다. `metadata-reader.cjs` 생성자는 작은 큐와 필드만 만들며, 실제 파서 Worker는 첫 `read`에서 생성한다. 파일 모드의 `select`에서만 생성하는 후보를 ignored 임시 진입점에서 비교했고 **제품 `main.cjs`는 수정하지 않았다.** 모듈의 `require`는 양쪽에서 유지했다.

새 Windows Electron 44.5.1 프로세스·독립 임시 프로필로 모드별 두 쌍을 실행했다. 첫 쌍은 현재→후보, 다음 쌍은 후보→현재 순서다. 숨긴 전체 Controller 창을 띄우고 2.5초 후 각 10개 표본을 100ms 간격으로 읽었다. Core 서버/OpenSubsonic은 빈 loopback 카탈로그, 파일 모드는 빈 음악 폴더다. 오디오 재생·파서 Worker·별도 로컬 Core 프로세스는 없다. 프로필이나 사용자 DB를 복사하거나 읽지 않았다.

아래 값은 **시작별 중앙값 두 개의 평균**, 단위 MiB, `현재 → 후보`다. psutil의 `memory_full_info`로 측정했고 전체 값은 소유한 Electron main과 재귀 자식 프로세스의 합이다. RSS 합계에는 프로세스 사이 공유 페이지가 중복 계산될 수 있다.

| 모드 | main USS | main RSS | 전체 USS | 전체 RSS |
|---|---:|---:|---:|---:|
| 등록 화면 | 26.091 → 26.427 | 100.839 → 101.058 | 67.393 → 67.536 | 307.975 → 304.757 |
| Core 서버 연결 | 32.842 → 32.646 | 110.717 → 110.010 | 78.471 → 78.361 | 319.578 → 319.094 |
| OpenSubsonic 연결 | 32.797 → 32.725 | 112.260 → 113.007 | 87.133 → 87.445 | 343.186 → 343.561 |
| 파일 폴더 | 31.426 → 31.816 | 110.738 → 109.799 | 86.068 → 86.273 | 342.020 → 340.016 |

전체 USS의 쌍별 `후보−현재`는 등록 **+0.686/−0.398MiB**, Core 서버 **−0.848/+0.629MiB**, OpenSubsonic **+0.510/+0.115MiB**, 파일 **+0.434/−0.023MiB**였다. main USS도 비파일 모드에서 방향이 바뀌었다. 이 표본으로 지속적인 USS 절감이 입증되지 않아 메모리 최적화로 채택하지 않았다. RSS 차이를 CPU나 재생 성능 개선율로 환산하지 않는다.

후보의 DB/WAL 생성 생략은 비파일 세 모드의 후보 실행 모두에서 확인했고, 파일 모드에서는 양쪽 모두 생성했다. 현재 `player-protocol.cjs`는 선택 연결이 없으면 인증 오류를 반환하고, 파일 모드에서만 `files.file`·`files.artwork`를 읽는다. 향후 지연 생성을 채택한다면 최초 폴더 등록, 비파일→파일 전환, 파일 간 전환, 이미 시작된 스캔, 잘못된 경로 및 protocol의 null 경계를 별도로 검사해야 한다. 이 시작 비교는 그 전환 검증이나 실제 재생 측정을 완료한 것이 아니다.

원시 160개 표본과 실행 도구는 ignored `.local/localfiles-startup-report.json`, `.local/measure-localfiles-startup.py`에 보존했다. 이 검사에서 소유한 앱·loopback 서버·임시 프로필은 종료/삭제했고, 남은 소유 Electron 프로세스와 임시 프로필 디렉터리는 각각 0개다. 실제 설치본·저장된 사용자 연결·설정·음악·DB는 변경하지 않았다.
