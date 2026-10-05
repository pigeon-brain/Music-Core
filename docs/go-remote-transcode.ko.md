# Go 원격 음원 변환 후보

2026-10-06. 등록된 원격 소스의 음원을 Go 재생 owner에서 실제 FFmpeg로 변환하는 경로를 연결했다. 운영 서버와 기본 CLI는 아직 Python/pilot이며 버전은 0.3.107이다.

## 구현과 자원 경계

- 원격 원본과 같은 현재 소스·토큰·라이브러리 권한·revision·출력 임대 검사를 거친 뒤 변환한다. 완료 캐시가 있어도 이 검사를 건너뛰지 않는다. 변환 실패를 원본 전송으로 대체하지 않는다.
- 탐색이 필요하지 않은 입력은 인증된 원본 HTTP 응답을 FFmpeg stdin에 전달한다. 제공자 URL·비밀번호는 FFmpeg 인자에 넣지 않는다. 스트림 입력의 시작 위치는 디코딩 뒤 적용한다.
- M4A·MP4·APE는 탐색 가능한 임시 파일을 사용한다. 검증한 디렉터리 FD에서 독점 생성하고 최대 `min(변환 캐시 설정, 1GiB)`·180초·매 쓰기 때 잔여 공간 128MiB를 제한한다. 완료 후 Sync/rewind한 FD를 FFmpeg에 전달하며 성공·오류·취소 때 원본 임시 파일을 삭제한다. 영구 원본 캐시가 아니다.
- 로컬·원격 변환은 기존 작업/캐시 서비스를 공유한다. 같은 revision·출력 프로필·시작 위치의 요청은 한 producer에 연결된다. 마지막 reader 종료나 owner 종료 시 FFmpeg와 원격 입력을 취소하고 종료를 기다린다. 변환은 별도 600초 제한을 유지한다.
- 입력 MIME·길이·본문 검증 실패 시 완료 표시를 게시하지 않는다. 출력 용량·디스크 여유·경로/FD 검증·완료 GET/HEAD/Range 계약은 기존 로컬 변환과 같다.
- owner 종료 순서를 변환 취소 → 원격 요청 종료 대기로 수정했다. stdin 쓰기에 막힌 원격 feeder를 기다리며 종료가 멈추지 않도록 한다.

## 실제 검증

빈 폐기용 PostgreSQL을 마이그레이션하고 합성 메타데이터와 합성 음원만 사용했다. 운영 DB 복사와 실제 음악 파일 접근, Python HTTP 서버 실행은 하지 않았다. Linux amd64에서 **상위 검사 26개·하위 사례 포함 PASS 123개·skip 0개**를 통과했다. fixture 사례 수는 별도이며 이 숫자는 기능 개수가 아니다. 임시 DB와 원격 작업 폴더를 정리했고 운영 health는 정상이다.

| 검사 | 결과 |
|---|---|
| 실제 Python 명령·demuxer | 명령 219건·형식 판별 37건 일치 |
| 실제 입력 변환 | WAV·FLAC·MP3·OGG·AAC pipe, M4A tail-moov·faststart 임시 파일의 7가지 사례 통과 |
| 출력 무결성 | 실제 codec·sample rate·stereo·FLAC bit depth 및 디코딩한 PCM 샘플 수로 시작 위치/길이 확인 |
| 공유·완료 캐시 | reader 2개가 같은 작업 사용, 원본 다운로드/변환 각 1회, 완료 바이트 해시·Range 보존 |
| 실패 처리 | 잘못된 MIME·길이 불일치·입력 중단에 완료 표시 없음, 부분 출력 제거 |
| 취소·종료 | WAV/M4A 각각 마지막 reader·원격 runtime·재생 owner 종료 6사례에서 provider 종료와 임시 파일 정리 확인 |
| 임시 파일 | 크기·잔여 공간·취소·중도 실패, 기존 파일/심볼릭 링크/하드 링크 보존, FD rewind와 디렉터리 이름 변경 검사 통과 |
| 실제 재생 티켓 | 저장된 출력 정책에 따른 MP3 변환, 시작 위치·GET/Range/HEAD·재사용 및 캐시 이후 소스 비활성 거부 |
| 로컬 회귀 | 실제 PostgreSQL 재생 owner와 기존 FFmpeg·캐시·취소·안전 경로 검사 통과 |

FFmpeg가 FLAC을 `pipe:1`에 쓰면 STREAMINFO의 전체 샘플 수를 다시 기록할 수 없어 ffprobe의 header duration이 비어 있었다. 구현 오류로 단정하거나 검사를 없애지 않고 실제 출력 바이트를 PCM으로 디코딩해 길이를 검사했다. AAC/MP3의 제한된 프레임 padding만 허용하며 허용 오차는 요청한 125ms 시작 위치보다 작다.

Windows 명령 fixture/컴파일, Linux 교차 빌드와 `go vet`도 확인했다. 실제 네이티브 변환 검증은 Linux에 한정한다. 지원 demuxer 12종 모두를 실제 음원으로 시험한 것은 아니며 MP4·APE 등은 추가 호환 검증이 남아 있다. CGO 없는 교차 빌드이므로 race detector 검증으로 표현하지 않는다.

## 남은 범위

원격 오프라인 해시·전송 lease·atomic publish는 이후 [격리 Linux 검증](go-remote-offline.ko.md)을 완료했다. 오프라인 manifest·소스 등록/변경/스캔 API, 커버·가사와 제공자별 실제 호환·장기 전송, Linux 외 서버 어댑터 및 운영 owner 활성화는 남아 있다. 이번 단계는 변환 계약 검증이며 HTTP 속도·CPU·RSS·USS 재측정이나 전체 Go 전환 완료가 아니다.

[정제한 실행 기록](performance/Go-remote-transcode-candidate-2026-10-06.json) · [원격 원본/자격 증명](go-remote-original.ko.md) · [전체 전환 상태](go-server-migration.ko.md).
