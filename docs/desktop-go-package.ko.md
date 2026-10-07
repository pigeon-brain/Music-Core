# Go Core를 포함한 Windows 앱 후보

공통 Electron/React Controller와 기존 Windows taskbar/output/MusicBee 어댑터에
검증된 독립 Go Core를 묶는다. PostgreSQL과 FFmpeg/ffprobe는 외부 의존성이다.
사용자 설치본을 교체하거나 사용자 DB를 자동 이전한 것으로 간주하지 않는다.

## 빌드와 실행

기존 locked Desktop/Controller 의존성과 원래 Windows native build 도구를 사용한다.
MSVC taskbar adapter, .NET OutputProbe, MusicBee helper를 먼저 빌드한다.
검증된 Go 서버 패키지를 새 폴더에 풀고 프로젝트 루트에서
`node platforms/desktop/package.cjs win32 --go-core-dir=<해제한Go패키지> --out=<새출력폴더>`를
실행한다. 기존 Python `--with-local-core`/`--local-core-dir`과 함께 선택하지 않는다.
Go manifest의 경로·모든 파일 SHA·target·PE/ELF를 확인한 뒤 Go와 tools/license를
앱에 복사한다. Go 서버의 Controller를 중복 복사하지 않고 같은 앱 Controller를 쓴다.

패키지의 `core-runtime.json`이 Go를 명시하면 일반 앱 실행도 내장 Go를 선택한다.
기존 `MUSIC_DESKTOP_CORE_RUNTIME` 환경 변수는 명시적인 override다. marker 없는
기존 앱/개발 실행은 이전 Python 선택을 유지한다. 선택한 Go가 실패했다고 Python
Core로 몰래 fallback하지 않는다. `MUSIC_DESKTOP_DATABASE_URL`에 검증된 별도
UTF8 PostgreSQL을 지정하고 필요할 때 `MUSIC_DESKTOP_FFMPEG`를 지정한다.
DB 계정/토큰/연결 문자열을 앱/소스/로그에 넣지 않는다. remote Core/OpenSubsonic
연결만 사용하면 내장 로컬 DB를 시작하지 않는다. 기존 저장된 연결과 토큰을 쓴다.

기존 SQLite 프로필은 [검증된 이전 절차](desktop-sqlite-transfer.ko.md)를 먼저 따른다.
기존 key/SQLite/연결 목록을 설치 파일로 덮어쓰지 않는다. 실제 설치·연결·보존 검증
이후에만 기존 앱/불필요한 배포 복사본을 정리한다. 현재 후보는 source tree 이름으로
구분하며 기존 같은 버전의 공식 배포 파일을 덮어쓰지 않는다.

## Windows native gate

`.github/workflows/desktop-go-windows.yml`은 실제 Windows에서 잠금 의존성과
native 어댑터를 빌드하고 Go/Controller와 앱 대응 소스를 만든다. 새 disposable
UTF8 PostgreSQL과 41개 테이블/15개 행의 합성 SQLite·음악을 사용한다.
기존 native PG helper의 소유권/종료/임시 폴더 정리를 재사용한다.

합성 Windows DPAPI credential을 private QA profile에 만들고 실제 packaged
MusicCore.exe를 켠다. 기본 Go marker 선택, 정상 Controller 표시와 sandboxed
custom protocol, 곡/좋아요/별점 조회, WAV 전체 바이트와 Chromium audio decode/
재생 타임라인, 출력 helper, 정상 종료/재시작과 원본 SQLite/key/연결 byte 보존을
검사한다. 동일 Windows 계정의 DPAPI 재독해도 확인한다. 실제 사용자 인증 파일은
읽거나 복사하지 않는다. taskbar Node-API DLL을 실제 Electron에서 로드하지만
사용자 Explorer hover 화면이나 실제 DAC의 음질을 확인했다고 표현하지 않는다.

테스트용 CDP는 임시 runner의 loopback port에서만 사용하며 제품 코드에 디버거
endpoint나 QA handler를 넣지 않는다. 명시 QA profile은 절대 경로로 격리한다.
배포 candidate는 시험이 통과한 경우에만 만들고 전체 파일 manifest/ZIP SHA와
대응 source archive를 private GitHub Actions artifact로 게시한다.

psutil 7.2.2로 이 앱이 소유한 프로세스들의 RSS/USS/CPU를 읽는다. player와 Go Core를
구분하며 다른 프로그램이나 environment/credential을 읽지 않는다. RSS는 shared
page가 겹칠 수 있는 working set 합계이며 USS는 private resident page다.
합성 1곡·재생 뒤 idle snapshot이므로 사용자 8,858곡 환경의 RSS600MiB/USS150MiB
목표나 전후 성능 향상 달성으로 취급하지 않는다. 실기기/실제 앱 업데이트는 별도다.

현재 구현/선별 lint/패키지 무결성 검증을 진행 중이며 native gate의 최종 결과는
검사 완료 뒤 이 문서에 기록한다. 전체 Go 전환/0.4.0 출시는 완료 처리하지 않는다.
