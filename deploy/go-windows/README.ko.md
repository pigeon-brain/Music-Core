# Windows Go 서버 후보

독립 Go 서버와 공통 Controller를 포함한 개발 후보 패키지다. 외부 PostgreSQL
UTF8 DB와 FFmpeg/ffprobe를 사용한다. 기존 Windows 앱의 SQLite/내장 Python
Core 데이터 이전과 설치본 교체는 별도 검증이 필요하다.

1. ZIP을 새 폴더에 풀고 SHA256SUMS와 MANIFEST.json으로 파일을 확인한다.
2. 별도 쓰기 가능한 상태 폴더를 만든다. config.env.example의 환경 변수에
   기존 Core 토큰과 선택한 DB를 지정한다. 실제 인증 값은 패키지 밖에 보관한다.
   MUSIC_ALLOWED_ROOTS에는 등록할 음악 폴더만 지정한다. ffprobe도 PATH에 둔다.
3. 새 시험 DB는 `pwsh -NoProfile -File .\run-core.ps1 -initialize-database`로
   초기화한다. 기존 운영 DB는 백업·schema·UTF8과 이전 절차를 확인한다.
4. `pwsh -NoProfile -File .\run-core.ps1 -listen 127.0.0.1:8781`로 시작한다.
   Controller 주소는 `http://127.0.0.1:8781/`다. 기본 listener는 loopback이다.
   종료할 때 Ctrl+C를 사용한다. 서비스/방화벽/자동 시작 설정은 포함하지 않는다.

캐시 DACL은 실행 계정과 SYSTEM으로 제한한다. 같은 계정으로 재시작한다.
다른 계정이 소유한 기존 캐시나 junction/hard link를 사용하는 캐시는 거부한다.
음악 원본은 읽기 전용으로 연다. 설치 폴더와 상태 폴더를 분리하며 상태·DB·토큰을
업데이트 파일로 덮어쓰지 않는다. DB 백업은 PostgreSQL pg_dump/pg_restore로
관리한다. cache는 다시 만들 수 있으며 원본 음악과 사용자 DB 백업을 대신하지 않는다.

동봉한 LICENSE와 licenses, BUILD.json의 고정 대응 소스 archive를 함께 보관한다.
FFmpeg/PostgreSQL 실행 파일은 포함하지 않는다.

기존 데스크톱 SQLite 이전 도구와 절차는 `tools/README.ko.md`에 포함한다.
확인된 이전 receipt가 있어야 기존 SQLite 프로필에서 Go child를 시작할 수 있다.
원본 SQLite/key를 자동 삭제하거나 사용자 앱을 자동 교체하지 않는다.
