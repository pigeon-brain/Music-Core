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
사용한다. 디렉터리 자체를 다시 열 때는 Go의 `OBJECT_ATTRIBUTES.init`과 같이
빈 상대 NT 이름을 사용한다. 전체 경로를 다시 여는 fallback을 추가하지 않았다.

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

## 스캔·metadata 통합 후보

파일 순서·취소·부모/이름 교체 검사를 Linux와 Windows의 공통 walker로 옮겼다.
Linux의 O_PATH/openat와 Windows의 핸들 상대 NtCreateFile은 OS 어댑터로 유지한다.
Windows는 링크 자체의 속성만 읽고 모든 reparse point를 건너뛴다. 재조정에서도
같은 경계와 전체 128비트 파일 identity를 사용한다. 반복 스캔은 별도 디렉터리
핸들로 읽기 위치를 초기화한다. 기존 아티스트·앨범 재조정 업무 로직은 유지한다.

Windows 격리 worker는 부모가 만든 자식에만 PROCESS_DUP_HANDLE 권한으로
읽기 전용 핸들을 전달한다. 원래 음악 경로나 토큰을 전달하거나 공개 포트를 열지
않는다. [Microsoft ReOpenFile](https://learn.microsoft.com/en-us/windows/win32/api/winbase/nf-winbase-reopenfile)로
이미 열린 같은 파일의 별도 읽기 핸들을 만들고, [DuplicateHandle](https://learn.microsoft.com/en-us/windows/win32/api/handleapi/nf-handleapi-duplicatehandle)로
자식에 전달한다. Go 1.27.1의 Windows ReaderAt와 DuplicateHandle의 파일 위치
공유를 먼저 검토했다. 경로 재개방 fallback 없이 부모의 읽기 위치를 보존한다.
FileAccessInformation으로 실제 읽기 권한을 확인하고 쓰기·삭제 권한 핸들은 거부한다.

Linux는 기존 Unix SOCK_SEQPACKET/SCM_RIGHTS 전달을 유지한다. 두 OS는 worker
직렬화·32회 처리 후 재시작·5초 유휴 회수·요청 10초/reader 8초 제한과 취소 시
kill/wait를 공유한다. Windows stdin/stdout는 요청 128바이트·응답 512바이트로
프레임을 제한한다. TagLib WASM은 같은 제한된 ReaderAt만 받고 파일 시스템을
mount하지 않는다. worker 프로세스 분리는 별도 Windows OS 보안 sandbox를 뜻하지 않는다.

Linux의 실제 Go CLI와 합성 WAV로 발견→메타데이터→정규화→해시→재조정을
확인했다. 반복 스캔, 원본 바이트·읽기 위치 유지, 이동/누락 경로, 32회 worker
교체·종료 회수를 통과했다. 기존 Linux walker의 링크·FIFO·교체·취소 회귀도
통과했다. CAP_MKNOD가 필요한 합성 device 시험 하나는 환경상 skip이다.
이번 공통화 후 새 UTF8 PostgreSQL DB와 실제 Linux standalone CLI의 loopback
HTTP에서도 등록→스캔 DB 저장→다국어 catalog→원본 바이트/Range 재생을 확인했다.
파일 이동 후 같은 asset ID와 좋아요/별점을 유지했고, invalid audio의 partial
스캔에서 missing 게시를 보류했다. 정상 스캔의 missing 처리와 원본 복귀·가용성/
좋아요 보존, CLI 종료까지 6개 통합 검사가 통과했다. 시험 DB·음악·캐시는 정리했다.
[Windows native CI 37668562852](https://github.com/kimwoo666/Music-Core/actions/runs/37668562852)는
소스 `245b2ea8c94fa8cd2e567f5103f3874664da6b28`, Go 1.27.1 windows/amd64에서
실제 빌드·vet·파일 경계와 합성 WAV 통합을 skip 없이 통과했다. 실제 worker의
읽기 위치 보존·반복 스캔·32회 교체·종료를 확인했다. writable 원본 핸들 거부와
응답 없이 막힌 실제 자식의 300ms 요청 취소·kill/wait도 통과했다. Junction을
건너뛰고 이름이 같은 파일 교체를 감지했다. 상위 폴더 교체는 이 Windows NTFS가
열린 하위 파일 때문에 먼저 거부했고, 시험은 원본/목적지가 변하지 않고 스캔이
중단되는 것을 확인했다. Windows DB 저장·전체 standalone 시작·실제 NAS/사용자
앱 설치 검증을 대신하지 않는다.

## 로컬 가사·커버·속성 후보

기존 Linux의 sidecar/embedded 가사, 폴더/embedded 커버, 사용자가 선택한 커버와
파일 속성 후보 조회를 Windows에서도 같은 업무 코드로 연결했다. 등록된 루트·
부모·원본은 읽기 전용 핸들로 열고 중간 디렉터리도 명시적으로 검사한다. sidecar의
LRC 우선/TXT fallback과 빈 LRC의 embedded fallback, 열두 폴더 커버 우선순위,
casefold 순서의 128개 후보 제한과 선택 후 쓰기 전 재검증을 유지한다.

OS별 경계만 나눴다. Linux는 기존 inode/ctime을 유지한다. Windows는 Python 호환
전체 파일 ID와 [FILE_BASIC_INFO ChangeTime](https://learn.microsoft.com/en-us/windows/win32/api/winbase/ns-winbase-file_basic_info)을
함께 읽어 크기·LastWriteTime이 같은 교체도 구분한다. 메타데이터 변경 시각을
데이터 수정시각으로 대체하지 않는다. Go의 os.SameFile에 전달할 때는 키용 wrapper를
벗기고 원래 fileStat을 사용하며, 전체 ID 검증은 그대로 유지한다. 기존 Go 1.27.1
핸들 상대 디렉터리 열기를 재사용하며 별도 경로 재개방이나 Python fallback은 없다.

Linux의 기존 커버 우선순위·embedded·링크·특수 파일·원본 교체·선택 재검증과
새 합성 WAV/PNG/LRC의 속성·같은 크기/mtime 커버 교체·128개 후보·가사 fallback
회귀를 통과했다(34개 사례, skip 없음). 새 UTF8 PostgreSQL DB의 실제 Go 가사·
속성 HTTP/계약과 권한 철회/소스 변경 재검증도 27개 사례를 skip 없이 통과했다.
시험 DB는 정리했다. 원본 음악과 기존 토큰, 운영 DB/캐시를 변경하지 않았다.

[Windows native CI 37672003107](https://github.com/kimwoo666/Music-Core/actions/runs/37672003107)는
소스 `b3275c4ae31aeb7e826278b3e60fc5a99ea24d04`, Go 1.27.1 windows/amd64에서
실제 빌드·vet와 로컬 가사·커버·속성 통합 3개를 skip 없이 통과했다. Unicode
sidecar, 커버 우선순위/선택, 같은 크기/mtime의 실제 파일 교체, 128개 후보,
빈 LRC fallback, stale offline 원본, 취소와 실제 junction 경계를 확인했다.
이전에 연결한 원본/스캔/metadata worker native 검사도 함께 통과했다. Windows의
전체 HTTP/권한·PostgreSQL 실행, 커버 변환/캐시나 사용자 설치본 검증은 아니다.

## Windows 캐시·FFmpeg 후보

캐시 생성·열기·원자 게시·삭제·목록·여유 공간·접근 시각을 Windows 핸들 어댑터로
연결했다. 각 구성요소를 NtCreateFile로 열며 reparse point·ADS·예약 이름과
hard link를 거부한다. 캐시 DACL은 현재 실행 계정과 SYSTEM으로 제한하고,
기존 캐시는 소유자가 현재 계정일 때만 변경한다. 상위 폴더와 음악 원본의 ACL은
변경하지 않는다. 원자 교체와 삭제는 이미 열린 핸들과 pinned 디렉터리를 사용하며
NTFS POSIX 의미로 기존 읽기 lease를 유지한다. 지원되지 않는 API만 같은 핸들의
legacy NT API로 재시도하고 경로 fallback을 하지 않는다.

[Go 1.27.1의 Windows rename/delete](https://github.com/golang/go/blob/go1.27.1/src/internal/syscall/windows/at_windows.go)와
고정 x/sys v0.48.0의 NtSetInformationFile 시험을 비교했다. 캐시 권한은 Go의
chmod mode 흉내 대신 Windows DACL로 적용한다. 여유 공간은
[NtQueryVolumeInformationFile](https://learn.microsoft.com/en-us/windows-hardware/drivers/ddi/ntifs/nf-ntifs-ntqueryvolumeinformationfile)의
FileFsFullSizeInformation으로 열린 디렉터리의 quota 기준 available bytes를 읽는다.
Windows에서는 Linux directory fsync와 같은 계약을 제공하지 않는다. 오프라인
게시 후에는 열린 쓰기 stage의 FlushFileBuffers를 확인하고, 전원 중단 후 missing
캐시는 다시 내려받을 대상으로 처리한다. Linux의 directory fsync는 유지한다.

FFmpeg/ffprobe 입력은 ReOpenFile로 같은 파일의 별도 읽기 전용 핸들을 만든다.
Go가 자식의 표준 입력으로 상속한 핸들을 `fd:`와 `-fd 0`으로 읽어 seek 가능한
파일로 유지한다. 원본 경로나 URL·인증을 FFmpeg에 전달하지 않는다. 원격
M4A/MP4/APE spool도 쓰기 핸들을 별도 읽기 핸들로 바꾼다. 기존 Linux argv와
파일/pipe whitelist는 유지한다. [FFmpeg n7.1.1의 file/fd 구현](https://github.com/FFmpeg/FFmpeg/blob/n7.1.1/libavformat/file.c)을
먼저 확인했으며 `fd:0`는 지원하지 않으므로 사용하지 않는다.

Windows CI 전용 FFmpeg는 [Gyan 7.1.1 essentials build](https://github.com/GyanD/codexffmpeg/releases/tag/7.1.1)를
고정한다. HTTPS release archive를 실제 수신해 확인한 SHA256은
`92216e5b6b9e4e4163875a9d474ba32f1f2af625151c0e02011bf4a7daf5a959`다.
이 값은 자체 수신 검증 값이며 publisher 서명 검증을 뜻하지 않는다. GPL 외부
시험 도구로만 사용하고 Music Core 설치 파일에 포함하지 않는다.

Linux의 실제 로컬/원격 변환·M4A 탐색·캐시 재사용·원자 게시 회귀가 통과했다.
Windows cross-compile와 vet도 통과했다. native CI에는 실제 커버 변환·디스크
교체·오프라인 재시작·FFmpeg 입력/bitrate·임시 PostgreSQL standalone 소유권과
Subsonic HTTP를 연결했다. [Windows native CI 37683512711](https://github.com/kimwoo666/Music-Core/actions/runs/37683512711)는
소스 `89022dc32c76c5ed225905a4c8a9ddfb3f887e0e`, tree
`60475ee430a6301fdca68b5c88dfa9c738ae4504`에서 빌드·vet와 94개 Go 시험을
실제로 통과했고 skip은 0개다. 커버의 실제 픽셀·방향·애니메이션 첫 프레임,
원격 M4A tail/faststart 탐색, 변환 공유·캐시 재사용, 원본 핸들 교체·읽기 위치,
MP3/M4A/Ogg bitrate와 커버/오프라인 캐시의 원자 교체·재시작을 확인했다.

## 독립 Windows 패키지 통합

기존 대응 소스·라이선스 패키징 recipe에 `--target windows`를 추가했다.
Go amd64 PE·공통 Controller·PowerShell launcher·83개 runtime 파일의
SHA256 manifest와 별도 대응 소스 archive를 만든다. 대응 소스에는 vendor,
Go toolchain source, 고정 TagLib/UTFcpp/bridge와 원래 license/build recipe가
들어간다. 실제 DB·상태·토큰·음악이나 미커밋 site 파일을 포함하지 않는다.
Linux 기본 recipe의 실제 빌드·83개 manifest 검증도 통과했다.

같은 native CI에서 Windows가 직접 만든 ZIP을 추출해 manifest를 검사하고,
동봉 launcher의 초기화와 실제 Go CLI·Controller를 실행했다. 새 합성 UTF8
PostgreSQL·WAV에서 다음 여섯 통합 항목을 통과했다: 패키지 무결성, launcher/
서버/화면 시작, 라이브러리 등록→격리 metadata worker→DB 저장→다국어 catalog,
원본 바이트/Range 재생, 파일 이동 후 같은 asset/좋아요/별점 유지, 프로세스
재시작 후 DB 소유권 회수와 좋아요 보존. 시험 DB와 파일은 정리했다.

이 통합에서 남아 있던 Linux 전용 `localScanEnabled` 조건을 발견해 Windows의
실제 스캔 제출 API까지 연결했다. 시험용 PostgreSQL은 관리자 권한을 내려놓으므로
현재 계정의 ACE가 없는 Python 임시 폴더를 읽지 못했다. 해당 시험 폴더에만 현재
계정의 inheritable 권한을 적용하고, daemon stdout pipe 대기와 명령별 시간 제한을
해결했다. 기존 OS 서비스나 사용자 인증 정책을 변경하지 않는다.

사용법은 [Windows 후보 설명서](../deploy/go-windows/README.ko.md)다. 기존 사용자
Windows 앱 설치·설정/SQLite 이전과 패키지 실행 검증은 구분한다. 이 결과는 개발
후보 검증이며 운영 DB 교체·사용자 Windows 앱 업데이트·0.4.0 출시 완료가 아니다.

## 남은 전환

데스크톱의 기존 SQLite DB 이전과 PostgreSQL 제공 방식, Windows/Android/Linux
설치·업데이트와 사용자 설정 보존 검증은 남아 있다. Go 동적 포트·폴더 등록·
자식 수명 후보의 새 검증 범위는 아래에 기록한다. 이미 배포된 Windows 앱의 내장 Controller를 서버
웹 정적 파일만 갱신한 것으로 업데이트 완료 처리하지 않는다.

## Go 데스크톱 실행 경계 후보

기존 Electron의 LocalCore 실행기에 명시적인 Go 모드를 연결했다. Go는
`--standalone --desktop`에서 PostgreSQL과 같은 Core/Controller를 사용한다.
listener는 지정된 다른 listen 값과 관계없이 `127.0.0.1:0`으로 고정하고,
DB·owner 초기화와 listener bind 뒤 stdout에 `{port}` 한 줄만 보낸다.
부모 앱의 stdin pipe가 닫히면 같은 취소/worker 회수/HTTP drain으로 종료한다.
Windows의 강제 terminate에 의존하지 않으며, 앱은 8초 뒤에도 살아 있는 자식만
강제 종료한다. 즉시 다시 시작할 때 이전 자식 종료를 먼저 기다린다.

`/api/desktop/allow-folder`는 이 모드에서만 활성화하고 trusted identity 주입 전
명시적인 owner bearer를 검사한다. 폴더는 기존 pinned 등록 어댑터로 검증한다.
허용 폴더 snapshot은 잠금으로 보호하며 재시작 때 저장된 라이브러리 roots를
복구한다. 일반 standalone 서버의 MUSIC_ALLOWED_ROOTS 제한은 유지한다.
앱의 네이티브 API proxy는 로컬 owner token을 사용하지만 이 폴더 허용 route는
encoded path까지 차단해 renderer가 폴더 선택을 대신하지 못한다.

기존 `local-core/core.key`가 있으면 그대로 사용한다. server/provider/browser
인증 설정을 desktop child에 상속하지 않는다. 기존 Python/SQLite 실행기를
기본으로 유지하며 Go 후보는 다음 명시 설정으로만 선택한다:
`MUSIC_DESKTOP_CORE_RUNTIME=go`, `MUSIC_DESKTOP_GO_BINARY`,
`MUSIC_DESKTOP_DATABASE_URL`(이미 초기화된 PostgreSQL), 필요할 때
`MUSIC_DESKTOP_FFMPEG`. 설정/계정 정보는 소스나 배포 파일에 넣지 않는다.
기존 `local-core/library.db`가 있으면 아래의 검증된 이전 receipt가 없는 Go 실행을
거부하며 DB와 key를 변경하지 않는다. 사용자의 실제 앱 설치/업데이트는 아직 남아 있다.

Linux의 실제 Go child+새 UTF8 PostgreSQL+합성 WAV에서 네이티브 proxy/폴더
권한, 등록→격리 메타데이터→DB→원본 재생→좋아요/별점, stdin EOF 정상 종료,
새 프로세스 DB owner 회수와 기존 key/폴더/좋아요 보존, 즉시 stop/start의 owner
직렬화를 통과했다. 폴더 grant의 concurrent 읽기/추가 race 검사와 기존 SQLite/
key 무변경 검사도 통과했다. 변경된 Desktop JS의 선별 lint를 실행했다. VM의
Node 22는 TypeScript 기능 없이 빌드되어 로컬 시험 loader에서 이미 설치된
TypeScript로 plugin만 변환했다. 검사 규칙·repository 설정은 바꾸지 않았다.
[Windows native CI 37687471409](https://github.com/kimwoo666/Music-Core/actions/runs/37687471409)는
소스 `efcf77147e1a435ffd1134153c6c940e7ed92100`, tree
`247d4eb41db38edd30739017830e020ed9e9f856`에서 빌드·vet·95개 Go 시험을
skip 없이 통과했다. Windows가 직접 만든 ZIP과 실제 Node 실행기로 위 네
데스크톱 통합 흐름도 모두 통과했다. 최초 Windows 시험의 raw 임시 경로 비교를
OS 정규화 경로 비교로 수정했으며 제품의 경로 검증을 완화하지 않았다.
Linux에서 별도로 만든 같은 소스 ZIP도 83개 manifest와 archive SHA를 검증했다.
이 로컬 ZIP 자체를 Windows에서 실행한 결과와 native CI가 직접 만든 ZIP의
실행 결과는 구분한다. 사용자 Electron 앱 설치나 PostgreSQL 번들은 아직 없다.


## SQLite 데이터 이전 후보

`6d554a921ec9ee2c78406ce4f1aae95cf64a25ef`에서 닫힌 SQLite의 private snapshot과
빈 UTF8 PostgreSQL로의 단일 transaction 이전을 연결했다. 원본 key/token을
재사용하고 원본 SQLite를 변경하지 않는다. importer의 count/typed fingerprint
재독해 receipt와 원본 SHA가 일치하면 기존 프로필의 Go child를 허용한다.
자세한 [절차·실패/복구 계약](desktop-sqlite-transfer.ko.md)을 따른다.

Linux 실제 PostgreSQL/race의 잘못된 key·늦은 SHA 오류·잘린/추가 행·다른 owner·
기존 행 보존·전체 이전 검사를 통과했다. 합성 원본 41개 테이블/15개 행으로
이전→Go 곡/좋아요/별점 조회→WAV 전체 바이트 재생→정상 종료/재시작,
SQLite/key 보존과 원본/WAL 변경 거부를 확인했다. 새 Windows ZIP의 86개
manifest와 대응 소스 SHA, 별도 경로의 동봉 exporter 실행도 확인했다.

실제 사용자 Windows 앱을 실행/교체하는 연결은 현재 VM에 확인되지 않았다.
GitHub Windows runner는 합성 시험 환경이며 사용자 설치본 접근이 아니다.
사용자 DB/설정/외부 PostgreSQL 제공 및 실제 앱 업데이트 검증은 미완료다.
운영 서버 DB 인코딩 승인 대기와 별개로 이 이전 코드를 마무리했으며,
전체 Go 전환/0.4.0 출시를 완료 처리하지 않는다.

위 SQLite 후보의 [실제 Windows CI 37694080763](https://github.com/kimwoo666/Music-Core/actions/runs/37694080763)가
성공했다. Windows가 만든 ZIP의 이전/재생/재시작/원본 변경 거부까지 확인했다.
[체크섬·정확한 범위](desktop-sqlite-transfer.ko.md#최종-windows-native-결과)에 기록했다.
