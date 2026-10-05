# Go 일반·오프라인 가사 후보

2026-10-06. `GET /api/assets/{id}/lyrics`와 정상 입력의 `GET /api/offline/assets/{id}/lyrics?revision=…`를 Go 후보에 연결했다. 운영 서버·기본 CLI·Windows 내장 Core는 아직 Python/pilot 0.3.107이다.

## 구현과 비용 제한

- Linux 로컬 파일은 현재 권한·라이브러리 상태·루트 identity를 확인하고 열린 FD로 읽는다. 부모 경로와 LRC/TXT의 symlink를 따라가지 않으며 일반 파일만 허용한다. 일반 가사는 현재 파일을 읽고, 오프라인은 저장된 원본 revision·크기·mtime도 확인한다.
- 같은 이름의 LRC, TXT 순서와 Python의 파일명 suffix·UTF-8 BOM/CP949/UTF-16 처리를 유지한다. 선택한 LRC가 비었거나 잘못된 인코딩이면 TXT가 아닌 내장 태그로 돌아간다. sidecar는 256KiB까지 읽는다.
- 내장 가사는 ID3v2 USLT/SYLT, FLAC/Vorbis, Ogg Vorbis/Opus, MP4/M4A `©lyr`, WAV/AIFF의 ID3, APEv2/WavPack을 선택해서 읽는다. 스캐너의 11개 음원 확장자를 합성 자료로 확인했다. SYLT의 밀리초 형식 우선, 다중 값·동률 순서·문자 제한을 보존한다.
- 커버·오디오 payload는 offset으로 건너뛴다. 읽기 누계 16MiB·개별 값 2MiB·읽기 작업 65,536회·취소 context를 적용한다. ID3 압축 해제에도 상한을 적용한다. 전체 태그/고화질 커버를 읽거나 가사·이미지 바이트 캐시를 추가하지 않았다.
- 중복 Vorbis 값은 조각으로 모아 한 번만 합친다. Ogg packet의 물리 구간은 이진 검색으로 시작 위치를 찾는다. 실제 HTTP·CPU·RSS·USS 개선율은 이번에 측정하지 않았다.
- 여러 가사 키가 있을 때 기존 Mutagen Vorbis `keys()`의 set 순회 때문에 프로세스마다 선택이 달라질 수 있었다. Python과 Go 양쪽을 casefold 키 순서로 고정했다. 파일 태그를 다시 쓰는 변경은 아니다. 기존 SYLT 우선순위는 유지한다.
- 원격은 등록된 OpenSubsonic `getLyricsBySongId`를 POST로 호출한다. 네트워크 요청 중 DB 연결을 보유하지 않고 완료 후 권한·토큰·소스 연결/generation·자산 revision을 다시 확인한다. 오프라인은 검증 원본 SHA도 재확인하며 오래된 정상 기록은 기존 계약대로 사용한다.
- 제공자 요청은 총 20초, 응답은 8MiB 제한이다. identity/gzip을 지원하며 리디렉션을 따라가지 않는다. 잘못된 응답은 내부 주소/자격 증명 없이 502로 반환한다.
- LRC/원격 문서의 Unicode, offset, 시간 숫자, 동률, 5,000줄·256Ki 문자 상한과 전체 JSON 바이트를 Python에 맞췄다. 오프라인 SHA-256·ETag는 같은 바이트에서 계산한다. 일반·오프라인 응답 모두 `private, no-store`다.

## 확인한 범위

| 검사 | 결과 |
|---|---|
| 실제 Python 파서·원격 정규화 129사례 | 정상 117개 전체 JSON·정렬 해시·HTTP 바이트/해시 일치, 기존 Python 오류 12개 명시 오류 확인 |
| 실제 Python sidecar | 인코딩/크기 경계 15개와 파일명 suffix 9개 일치 |
| 실제 Mutagen 1.48.1·FFmpeg 합성 음원 53개 | 51개 전체 문서/해시 일치: ID3v2.2/2.3/2.4·4가지 문자 인코딩·SYLT/USLT·중복/alias·압축/unsync, 11개 음원 확장자, 큰 커버 뒤 가사. 비표준 ID3v2.4 크기·APE/Lyrics3v2/ID3v1 조합 2개는 실제 Python 가사가 존재하며 native의 명시적 pilot 이관 확인 |
| 실제 Linux HTTP/PostgreSQL | 일반·오프라인 전체 응답/헤더, 원본 변경의 계약 차이, 토큰/권한 폐기, 원격 pending/해시 충돌, 소스 변경, DB 연결 반환, 취소·gzip·본문 상한 확인 |
| 비용·FD 경계 | 희소 32MiB 커버를 읽기 상한보다 크게 만들어 건너뛰기 확인. FD 위치/소유권 보존, 압축 해제 상한, 중복 값·Ogg 구간 경계 확인 |
| 공통 경로 회귀 | 기존 오프라인 저장·준비/전송 PostgreSQL 21사례 통과 |

최종 Linux 실행은 **상위 PASS 9개·하위 포함 PASS 247개·skip 0개**다. [정제한 기록](performance/Go-lyrics-candidate-2026-10-06.json)에 시험 이름·검증한 source/binary SHA를 남겼다. 실행 수는 기능 수가 아니다. 빈 폐기용 DB와 합성 음원만 사용했으며 운영 DB 행·실제 음악을 복사하지 않았다. Python HTTP 서버 없이 Go HTTP와 PostgreSQL을 확인했다. 기준 문서는 실제 Python/Mutagen을 fixture 생성에 사용했다. 임시 DB·폴더 정리와 운영 health, Windows 표적 검사·Linux 빌드·관련 vet도 확인했다.

큰 파서 fixture는 재생성 가능한 gzip으로 보관한다. 129사례 JSON 약 21.6MB를 80,093바이트로 줄였고 압축 해제에는 32MiB 상한을 둔다. 이 파일은 테스트 전용이며 서버 요청에서 읽지 않는다.

## 남은 범위

상세 입력 오류·HEAD/405는 기존 pilot 경로이며 Linux 외 로컬 FD 어댑터도 아직 Python이다. 지원하지 않는 실제 ID3 변형 등은 명시적으로 pilot으로 돌아간다. 손상 문서와 상한 초과는 정상 가사로 표시하지 않는다. 실제 제공자·운영 장기 사용, 원본/축소 커버 경로, 소스 스캔과 운영 owner 활성화·패키징은 남았다. 새로운 형식(TTML/SRT/YAML)을 추가하지 않았다.

이번 검증을 서버 완전 교체·0.4.0 배포나 플레이어 메모리 목표 달성으로 표현하지 않는다.

[전환 상태](go-server-migration.ko.md) · [오프라인 목록](go-offline-manifest.ko.md) · [소스 검토](reference-review.ko.md).
