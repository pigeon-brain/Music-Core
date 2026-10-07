# Go Windows 파일 접근 후보

2026-10-07 UTC. Linux 운영 서버와 사용자 데이터는 변경하지 않고, Go의 Windows
원본 읽기·폴더 등록·정적 화면 파일 접근을 구현했다. Windows 내장 Core 완전 전환이나
설치본 업데이트 완료를 뜻하지 않는다.

## 이식한 범위

- `standaloneRegistrationRoot`: 읽기 전용 디렉터리 핸들과 기존 Python 호환 루트
  identity, 게시 전 root 재검증을 제공한다.
- `standaloneOpenDirectory`/`standaloneOpenStatic`: 드라이브 또는 UNC share 루트부터
  각 경로 구성요소를 열고, 정적 파일은 이미 열린 디렉터리 핸들을 기준으로 읽는다.
- `openOriginal`: 저장된 상대 경로·root identity·파일 크기·정확한 mtime을 확인한
  읽기 전용 파일을 반환한다. 원본을 읽기 전후의 루트 교체도 검사한다.
- Windows ADS, DOS 예약 이름, 경로 이탈·구분자, 마지막 점·공백, 잘못된 UTF8을
  거부한다. 파일·디렉터리 reparse point를 따라가지 않으며 디스크 핸들만 허용한다.

Go 1.27.1의 `src/os/root_windows.go`·`types_windows.go`와 고정
`golang.org/x/sys v0.48.0/windows`의 NtCreateFile 래퍼·테스트를 먼저 검토했다.
Go의 root는 루트 내부 링크를 해석하지만, Music Core의 등록된 원본 경로는 모든
reparse point를 거부한다. 공개 x/sys 래퍼를 사용하며 Go 내부 syscall 코드를
복사하지 않았다. `FILE_OPEN`, 읽기 권한, `OBJ_DONT_REPARSE`와 구성요소별 핸들을
사용한다. 전체 경로를 다시 여는 fallback을 추가하지 않았다.

기존 [CPython 3.14.4 파일 정보 변환](https://github.com/python/cpython/blob/v3.14.4/Python/fileutils.c)의
`_Py_attribute_data_to_stat`와 [Windows stat](https://github.com/python/cpython/blob/v3.14.4/Modules/posixmodule.c)을
검토했다. Python은 FileIdInfo의 64비트 volume serial과 128비트 little-endian 파일
ID를 사용한다. 이를 32/64비트 legacy 정보로 무조건 줄이지 않고 같은 decimal
`st_dev:st_ino`를 생성한다. FileIdInfo가 지원되지 않는 경우만 원래 legacy 방식으로
돌아간다. 식별할 수 없는 0 ID는 원본으로 인정하지 않는다.

## 현재 확인한 범위

- Linux VM에서 Windows amd64의 Go package와 시험 실행 파일을 cross-compile했다.
  Windows 대상 `go vet ./...`가 통과했다. Windows 실행을 대신하지 않는다.
- 실제 Linux 원본의 읽기 전용·경로/링크/FIFO·root 교체·Python identity fixture
  회귀 검사가 통과했다.
- 공통 Subsonic 시험의 Linux 전용 stat 준비를 같은 플랫폼 등록 어댑터로 바꿨다.
  새 합성 UTF8 PostgreSQL DB와 실제 FFmpeg/ffprobe·loopback HTTP에서
  `TestSubsonicPostgresHTTP`가 skip 없이 통과했다. 시험 DB는 정리한다.
- `.github/workflows/go-windows-files.yml`은 Windows 2025 runner에서 실제 Go 빌드·vet와
  `TestWindowsNativeFiles*`를 실행했고 모두 통과했다. Unicode 파일, 쓰기 거부,
  원본 버전/root 변경, ADS·예약 이름, 실제 junction, 핸들 고정과 설치된 Python의
  실제 stat identity를 검사했다. [CI 실행 37662121335](https://github.com/kimwoo666/Music-Core/actions/runs/37662121335)는
  소스 `984139fb66a660c3e5da49387c0813057b0993ce`, Go 1.27.1 windows/amd64에서
  skip 없이 통과했다. 실제 사용자 Windows 설치본이나 내장 Core 전체의 검증은 아니다.
  checkout/setup-go는 확인한 공식 버전의 commit에 고정하고 저장소 권한은 읽기로
  제한했다. 자격 증명을 저장하거나 운영 서버에 접속·설치하지 않는다.

## 남은 전환

Windows 스캔 순회·재조정, 격리 metadata worker의 핸들 IPC, 가사·커버·오프라인
캐시·FFmpeg 어댑터는 여전히 별도 이식 대상이다. 관련 `!linux` 거부 경계를
일괄 해제하지 않았다. 현재 캐시 초기화까지 Windows standalone을 통합 실행한
것으로 볼 수 없다.

데스크톱의 기존 SQLite DB/내장 Python Core 전환 전략, PostgreSQL 소유권과
동적 포트·허용 폴더·프로세스 수명, Windows/Android/Linux 설치·업데이트와 사용자
설정 보존 검증도 남아 있다. 이미 배포된 Windows 앱의 내장 Controller를 서버
웹 정적 파일만 갱신한 것으로 업데이트 완료 처리하지 않는다.
