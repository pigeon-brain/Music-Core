# Go 오프라인 다운로드 목록 후보

2026-10-06. `POST /api/offline/manifest`의 정상 요청을 Go 후보에 연결했다. 운영 서버·기본 CLI·Windows 내장 Core는 아직 Python이며 버전은 0.3.107이다.

## 계약과 구현

- 곡 ID 최대 5,000개 또는 소유한 일반/스마트 재생목록 하나를 선택한다. 곡의 반복 등장과 재생 순서는 `order`에 보존하고, `items`·다운로드 용량은 자산 ID별 한 번만 계산한다. 같은 녹음의 다른 자산을 임의로 합치지 않는다.
- 일반 목록의 `source.entries`에는 원래 순서·중복·누락 파일을 모두 남긴다. 스마트 목록은 저장된 조건·정렬·상한·버전을 담고 `entries`는 빈 배열로 둔다. 실제 선택 결과는 현재 권한과 가용성으로 평가한다.
- 명시한 곡과 일반 목록의 참조를 현재 권한으로 다시 확인한다. 비공개·존재하지 않는 참조는 404, 토큰 폐기·미인증은 401이다. 스마트 목록은 허용된 곡만 조회한다.
- 반복되지 않는 ID를 선별해 곡을 복원하고, 자산/소스/검증 기록과 현재 사용자의 선호를 묶음 SQL로 읽는다. 원본 검사도 자산별 한 번이다. 전체 라이브러리 메타데이터 캐시나 곡별 SQL 조회를 추가하지 않았다.
- 로컬 원본은 기존 Linux 루트 identity·크기·mtime 검사와 열린 FD를 사용한다. 변경 원본은 409로 거절한다. 서버 경로는 정상·누락 곡 응답 모두에서 제외한다.
- 원격 검증 기록이 현재 revision/generation과 맞고 30일 이내이면 검증한 SHA-256·실제 크기를 사용한다. 나머지는 `pending_remote`에 두고 양수인 저장 크기만 예상 용량으로 센다. 목록 조회는 원격 네트워크 I/O·파일 다운로드·바이트 캐시 보관을 시작하지 않는다.
- 누락 곡만 선택했어도 해당 원격 소스의 비활성·자격 증명 오류를 먼저 확인한다. 소스 종류·주소가 손상된 DB 행도 Go에서 거절하며, 이는 기존 Python adapter 진입점보다 엄격한 부분이다.
- 녹음별 현재 사용자 overrides/version을 담고, 외부 자료와 병합한 favorite/rating을 유지한다. 직접 지정한 false·null도 보존한다. 용량 합산은 `big.Int`로 처리해 64비트 초과 값도 반올림하지 않는다.
- 목록 revision은 revision 필드를 넣기 전 전체 문서의 Python 정렬·Unicode·숫자 JSON 바이트에 SHA-256을 적용한다. Go의 일반 JSON 직렬화로 발생하는 `1.0`, 음수 0, 지수, Unicode escaping 차이는 기존 검증된 helper로 맞춘다.

읽기는 read-only repeatable-read 트랜잭션을 사용한다. 원본 음악·태그·선호·검증 기록을 쓰지 않는다. PostgreSQL과 파일 시스템이 하나의 원자 snapshot인 것은 아니며 다운로드 시점의 원본·권한 재검사는 별도 content 경로가 담당한다.

## 확인한 범위

| 검사 | 결과와 범위 |
|---|---|
| 실제 Python manifest fixture 46개 | 전체 응답·revision 39개, 로컬 검사 오류 1개, 잘못된 size의 controlled error 1개 통과. pure builder 밖의 서비스 경계 3개와 구조 누락 snapshot 2개는 명시적 skip |
| 실제 Pydantic 입력 17개 | 허용/거절·UUID 정규화·중복·5,000/5,001개 경계 일치. 상세 422 응답 동등성 검사는 아님 |
| JSON 바이트 | 실제 Python golden 20개에서 RawMessage/숫자/typed 값 경로 52개 비교, 비유한 수·손실 Unicode·미지원 값 20개 거절 확인 |
| 실제 Linux HTTP/PostgreSQL 12사례 | 합성 local/remote·일반/스마트 목록의 전체 Python 응답·revision 3건, 중복/고유 5,000곡, 권한 변경·토큰 폐기·소스 오류·신선도·선호 갱신·mtime 유지 크기 변경409 통과 |
| 부작용 | 제공자 네트워크 호출 0회, 원본 다운로드/캐시 잠금·lease 없음, 선호·원격 검증 행 불변 확인 |
| 공통 경로 회귀 | 기존 offline 준비/전송 PostgreSQL 21사례와 실제 Python FileResponse 164 fixture 비교 통과 |

실제 Linux amd64 실행은 **상위 PASS 8개·하위 포함 PASS 283개·skip 5개**다. 이는 검사 실행 개수이며 기능 개수가 아니다. 빈 폐기용 DB에 합성 자료와 TEMP 테이블을 만들었으며 운영 DB 행·실제 음악은 복사하거나 읽지 않았다. Python HTTP 서버 없이 Go HTTP 서비스를 실행했다. Python 기준 응답은 production endpoint를 fixture 경계에서 실행해 미리 수집한 자료다. 임시 DB·원격 폴더 정리와 운영 health를 확인했다. Windows 표적 검사·Linux 교차 빌드·관련 vet도 통과했다. [정제한 실행 기록](performance/Go-offline-manifest-candidate-2026-10-06.json).

## 남은 범위

상세 입력 오류/405·1MiB 초과 본문은 pilot의 기존 Python 검증 경로로 돌아간다. 일반·오프라인 가사는 이후 [별도 후보로 이식·검증](go-lyrics.ko.md)했다. 커버, 소스 등록/스캔과 운영 설정·owner 활성화, Linux 외 원본 파일 어댑터와 실제 제공자 호환 검증이 남았다. 정상 응답의 이식 검증을 Python 완전 제거로 표현하지 않는다.

이번 작업은 계약 이식이다. 같은 조건 HTTP·CPU·RSS·USS는 재측정하지 않았으며 운영 Go 교체·0.4.0 통합 릴리즈도 아직 완료하지 않았다.

[준비·다운로드](go-remote-offline.ko.md) · [전환 상태](go-server-migration.ko.md) · [참고 소스 비교](reference-review.ko.md).
