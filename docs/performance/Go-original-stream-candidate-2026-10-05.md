# Go 원본 전송 후보 · 2026-10-05

미배포 후보. 운영 서버·데스크톱 내장 Core는 Python이다. Linux 원본 HTTP 전송을 검증했으며 플레이어 실재생·DAC 출력·8시간 재생 결과가 아니다.

## 같은 조건의 HTTP·애플리케이션 CPU

격리 PostgreSQL 복사본에 시험 라이브러리를 추가하고 임시 폴더에서 생성한 약 8MiB PCM WAV를 읽었다. 기존 음악 원본은 열거나 수정하지 않았다. 같은 호스트 loopback HTTP keep-alive, 작업별 예열 10회, ABBA 구현별 40요청이다.

| 작업 | Python 중앙값 / p95 | Go 중앙값 / p95 | 중앙값 감소 | Python / Go CPU ms/요청 |
|---|---:|---:|---:|---:|
| 원본 256KiB Range | 2.656 / 3.183ms | 0.833 / 1.118ms | 68.6% | 2.250 / 0.250 |
| 원본 HEAD | 1.910 / 2.476ms | 0.750 / 0.947ms | 60.7% | 1.500 / 0.250 |
| 재생 티켓 발급 | 2.009 / 3.080ms | 0.733 / 0.901ms | 63.5% | 1.500 / 0.500 |

CPU는 Linux 프로세스 user+system tick 증분을 요청 수로 나눈 값이며 분해능은 10ms다. PostgreSQL·클라이언트·오디오 엔진 CPU를 제외한다. 과거 SSH relay HTTP·NAS 파일 요청이나 Navidrome 표와 직접 개선율을 계산하지 않는다. 외부 서비스의 같은 조건 비교는 남아 있다.

## 메모리 포함 범위

| 혼합 요청 후 단일 관측 | USS MiB | RSS MiB |
|---|---:|---:|
| Python | 71.94 | 93.36 |
| Go | 16.75 | 16.75 |
| 이행 중 Python + Go | 88.68 | 110.11 |

PostgreSQL·클라이언트·플레이어·오디오 엔진 제외. 다른 조회 작업의 Go 21MiB와 연결해 메모리가 감소했다고 해석하지 않는다. 플레이어 RSS 600MiB·USS 150MiB 목표 달성 결과도 아니다.

## 구현과 확인

- Linux의 원본 스트림·티켓 발급/소비에서 읽기 전용 PostgreSQL 인증·권한·현재 출력 임대/프리로드 fence를 확인한다. DB 연결을 반환한 다음 파일을 전송한다. 티켓 HMAC과 만료 계약은 기존 Python과 상호 사용 가능하다.
- 루트 identity와 파일 크기·mtime을 확인한다. 디렉터리 핸들에서 각 경로를 `O_NOFOLLOW`로 열어 내부/외부 심볼릭 링크도 거부한다. 최종 검증한 읽기 전용 파일 핸들을 `http.ServeContent`에 넘겨 두 번째 경로 열기를 피한다. 버퍼는 파일 전체 크기에 비례해 보관하지 않는다.
- 실제 Starlette 1.7.0 FileResponse로 생성한 합성 fixture의 **164개 GET/HEAD 응답**, ETag 7개를 Windows와 Linux Go 검사에서 비교했다. 복수 Range는 무작위 boundary 문자열 대신 각 part의 헤더·바이트와 응답 길이를 확인한다.
- 잘못된 Range에서 파일용 ETag/Last-Modified/cache 헤더를 남기던 차이를 수정했다. JSON의 인코더 공백·마지막 개행은 데이터 계약에 포함하지 않는다. Go 티켓/JSON 오류에는 `no-store`를 명시하는 보호 차이가 있다.
- 실제 Linux HTTP **64개 계약**에서 원본 SHA-256·부분 바이트·HEAD·잘못된 Range·If-Range·양쪽 발급 티켓·만료·토큰 폐기·권한 철회·현재/프리로드 출력 fence·임대 만료·원본/루트/상태 변경·심볼릭 링크를 확인했다.
- 128MiB sparse 합성 전송 파일을 8번 요청 후 중도 취소하고 정상 HEAD를 확인했다. 이 파일은 취소 검사용이며 실제 음악 디코딩 시험으로 사용하지 않았다. Python 종료 후 Go 원본 256KiB Range와 정확한 바이트를 확인했다.
- Linux에서 읽기 전용 파일·FIFO 거부·루트 교체·링크·identity 검사를 실제 실행했다. Windows Go 검사·vet와 Linux amd64 빌드를 확인했다. 시험 프로세스·DB·원격 임시 폴더는 정리했다.

## 남은 범위

원격 미디어·트랜스코딩/DSP 프로필·커버·가사와 Windows/macOS 파일 접근은 아직 Python 경로다. ticket 누락 등 일부 API 검증 응답도 남는다. 전송 중 권한 철회의 즉시 중단, 장시간 저속 전송·다수 사용자·장애 복구·다중 OS·패키징은 전체 Go 전환에 계속 남아 있다. 원본 파일을 동시에 직접 덮어쓰는 경우의 snapshot 무결성은 이번 핸들 검증만으로 보장하지 않는다.

[정제 측정값](../measurements/2026-10-05/go-original-stream-candidate.json) · [전체 전환 범위](../go-server-migration.ko.md).
