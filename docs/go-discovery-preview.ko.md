# Go 추천·믹스 Preview

2026-10-05. 운영 버전은 0.3.107이며 운영 서버는 아직 Python이다. 이번 구현은 격리된 Go 후보의 `/api/discovery/preview` 연결이다. 기본 CLI와 운영 소유자를 교체한 단계는 아니다.

## 연결한 동작

- 라이브러리·일반/스마트 재생목록·OpenSubsonic 음향 추천을 기존 비중·seed·아티스트/앨범 간격으로 조합한다. 최근 청취·큐·기준 곡의 녹음을 제외하며 부족한 후보를 임의로 다른 소스로 채우지 않는다.
- 검색의 정규화 인덱스와 Discovery의 원래 메타데이터 조건을 구분한다. 조건과 아티스트 간격에 필요한 필드만 조회하고 선택한 곡의 상세 응답만 복원한다. 사용자 태그·명시적 null·외부 기록 병합·구조화 아티스트의 우선순위를 유지한다.
- 외부 제공자 호출 전에 읽기 트랜잭션을 끝내 DB 연결을 반환한다. 제공자 응답 후 새 snapshot에서 토큰·라이브러리 권한·재생목록 소유권·기준 곡을 다시 검사한다. 그동안 기준 곡의 외부 mapping이 바뀌면 이전 응답으로 곡을 고르지 않는다.
- 같은 외부 기준 곡의 응답/실패를 한 요청 안에서 재사용한다. 명시적 소스 할당 0만 제공자 호출을 생략한다. 단순히 비중 계산의 결과가 0이라는 이유로 기존 호출 계약을 바꾸지 않는다.
- 제공자 오류는 해당 소스의 경고와 shortfall로 반환한다. 요청 취소는 제공자 context까지 전달한다. 제공자 주소는 서버 설정에서만 정하며 요청 본문으로 접속 주소를 바꾸지 않는다.
- HTTP owner는 명시한 discovery runtime이 있을 때만 활성화된다. 인증 실패·잘못된 본문·미지원 메서드와 제공자 실패를 Python 프록시로 넘기지 않는다.

## 실제 검증

| 검사 | 결과 |
|---|---|
| 실제 Python `Discovery.preview` | 합성 SQLite의 실제 `create_app`·카탈로그·목록·권한 closure에서 74개 사례 생성 |
| Linux PostgreSQL 전체 응답 비교 | 정상 63개·권한/참조 오류 11개 일치; 140곡·125곡 별도 라이브러리·빈 외부 ID 포함 |
| 원래 메타데이터 평가 | 실제 Python 6,138개 중 정상/UNKNOWN 5,499개·Python 오류 634개 일치; 비어 있지 않은 dict 텍스트 변환 5개는 명시적 미지원 |
| 필드별 DB 조회 | 기존 상세 복원과 값/자료형 일치, 오래된 정규화 인덱스와 원래 태그의 차이, 빈 필드 SQL 확인 |
| 실제 Go HTTP | POST 상세 응답·401/405/422·본문 제한·프록시 호출 0 확인 |
| 외부 요청 중 DB 자원 | 연결 1개인 pool에서 제공자 callback이 같은 연결을 확보해 조회/수정 가능 |
| 외부 요청 중 변경 | 토큰 해지·권한 철회·곡/목록 삭제·목록 소유권·기준/후보 mapping 변경 재검사 |
| 실패·취소 | 제공자 실패 shortfall과 요청 취소 후 DB 연결 재사용 확인 |
| 빌드·검사 | Windows 표적 Go 테스트·vet, Linux 교차 빌드와 실제 실행 통과 |

실제 DB 검사는 `musiccore_go_probe_` 임시 DB와 connection-local TEMP 관계를 사용한다. Python 재생/추천 HTTP를 시작하지 않았고, 운영 데이터는 수정하지 않았다. 임시 DB와 원격 폴더는 종료 후 삭제했다. [정제한 기록](measurements/2026-10-05/go-discovery-preview.json).

## 남은 경계

입력 오류는 native 422로 거절하지만 Pydantic의 세부 위치·문구를 모두 복제하지 않았다. 고립 surrogate·비표준 NaN/Infinity와 키 순서에 의존하는 dict 텍스트 조건은 완전 호환을 보장하지 않는다. 이 경우 조용히 조건을 무시하거나 Python으로 되돌리지 않는다.

전체 라이브러리 후보에서 필요한 필드는 아직 후보 수에 비례해 메모리에 보유한다. 필요한 필드만 읽도록 한 것을 RSS/USS 감소 측정으로 표현하지 않는다. 같은 조건의 추천 HTTP·CPU·RSS/USS 비교는 남아 있다.

이후 AutoDJ 자동 보충 SQL·버전/임대/continuation fence·스케줄러도 연결하고 격리 검증했다. [보충·종료·권한 검사](go-autodj-refill.ko.md). 운영 전환·장기 검증·Windows/Linux/Android 통합 0.4.0 배포는 남아 있다.

재현: `server-go`에서 `go test -run '^TestDiscovery' ./...`. 실제 PostgreSQL 검사는 `MUSIC_GO_DISCOVERY_TEST_DSN`을 지정하며 DB명은 `musiccore_go_probe_` 접두사여야 한다. fixture 생성기는 `integration/discovery_preview_fixture.py`와 `integration/discovery_rules_fixture.py`다.
