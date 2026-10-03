# 독립 파일 플레이어의 앨범 페이지 메모리

2026-10-04 개발 변경. Windows·Linux가 함께 사용하는 `platforms/desktop/local-files.cjs` 경로다. 아래는 합성 카탈로그 검사이며 실제 음악 재생 중 앱 전체 측정이 아니다. Android의 로컬 저장소는 별도 어댑터다.

## 원인과 수정

기존 `getAlbumList2`와 앨범 검색은 전체 앨범 대표 곡의 JSON을 JavaScript로 읽고 해석한 뒤 요청한 페이지를 잘랐다. 반환하지 않는 곡의 작곡가 등 메타데이터까지 문자열·객체로 만들었다. 48개 요청도 앨범 수에 비례하는 임시 JavaScript 할당을 일으켰다.

기본·최신·랜덤·장르·검색 앨범은 SQL 정렬과 LIMIT/OFFSET을 적용한 뒤 선택한 대표 곡만 읽고 해석한다. 전체 개수는 `COUNT(DISTINCT album)`으로 구한다. 아티스트순은 기존 `localeCompare` 정렬을 유지하기 위해 전체 ID와 아티스트 이름만 읽어 정렬하고, 선택한 페이지의 메타데이터만 해석한다. 아티스트 목록도 이름·커버 ID·앨범 개수만 SQL에서 읽는다.

앨범 ID, 대표 곡의 `MIN(body)` 선택, 계정별 scope, 곡 수, 검색·장르 필터, 제목순·아티스트순·최신순 결과는 그대로 유지한다. 같은 날짜의 최신 앨범도 기존 제목순을 유지한다. 랜덤은 SQLite의 `random()`으로 순열을 만든다. 랜덤 페이지끼리의 고정 seed는 기존에도 제공하지 않았으며 추가했다고 표현하지 않는다. 앨범 상세의 전체 곡이나 아티스트 상세의 전체 앨범 응답은 유지한다. DB 스키마·음원 태그·원본을 변경하지 않는다.

고정 Navidrome 0.63.2 / GPL-3.0 / `be10f89c117925fabf10394b8d2962a370108b97`의 [album_repository.go](https://github.com/navidrome/navidrome/blob/be10f89c117925fabf10394b8d2962a370108b97/persistence/album_repository.go) `GetAll/selectAlbum`과 [sql_base_repository.go](https://github.com/navidrome/navidrome/blob/be10f89c117925fabf10394b8d2962a370108b97/persistence/sql_base_repository.go) `applyOptions`를 실제 읽었다. SQL Limit/Offset을 적용하고 조회 결과를 모델로 바꾸는 순서를 참고했다. 소스 파일은 메모리에서 읽었고 코드를 편입하지 않았다. Navidrome의 자체 정규화 테이블·collation·seed를 그대로 복제하지 않았다.

## 측정

독립 Node 프로세스, 합성 8,000곡·2,000앨범, 곡마다 약 2KiB 메타데이터. 각 새 프로세스에서 48개 페이지 요청 40회, 전·후 각각 2회 교차 실행했다. 음원 재생·Electron UI·Core는 포함하지 않는다. psutil로 약 25ms 간격 표본의 최고 USS/RSS를 구했으며 V8 heap은 요청 완료 시점의 최고값이다. 강제 GC나 working-set trim을 사용하지 않았다.

| 각 2회 최고값의 평균 | 변경 전 | 변경 후 |
|---|---:|---:|
| 프로세스 USS | 87.74MiB | 21.89MiB |
| 프로세스 RSS | 117.18MiB | 48.40MiB |
| 요청 종료 시 V8 heap | 38.47MiB | 7.21MiB |
| 요청당 시간 | 35.78ms | 34.03ms |

이 검사에서는 불필요한 전체 메타데이터 해석을 줄인 효과가 확인됐다. SQLite의 전체 그룹 계산·정렬 비용은 남는다. 시간 차이는 작으며 실행 편차가 있으므로 큰 속도 개선으로 주장하지 않는다. 한 곡만 등록한 실제 재생 측정에서 65.85MiB를 더 절감한다는 뜻이 아니다. Windows·Linux 전체 앱의 새로운 USS/RSS와 큰 실제 라이브러리 장시간 결과는 별도로 측정해야 한다.

## 기능 검사

600앨범·1,800곡·다른 계정·일본어/한국어/악센트 이름이 있는 fixture에서 실제 SQLite 요청을 검사했다. 변경 전 전체 목록과 페이지를 비교해 대표 곡·필드·순서·총 개수·장르·검색·아티스트순·날짜 동률·빈 scope·범위 밖 페이지·랜덤의 중복 없는 ID·상세 곡 보존을 확인했다. 48개 요청은 48개 JSON만, 아티스트순 51개 요청은 51개만 해석했다.

실제 설치본과 같은 Electron 44.5.1 Node 런타임에서 새 검사와 기존 로컬 파일/폴더/디스크 관련 총 5개 검사를 통과했다. 새 코드의 Linux 런타임 검사·패키징·설치·실제 재생은 별도 단계다.

[개인 정보 없는 표본](measurements/2026-10-04/local-album-paging-89.json)
