# Linux Go 독립 서버 후보

이 묶음은 Linux amd64 서버 후보다. Python 서버나 Electron/GUI/GPT 프로세스를
실행하지 않는다. PostgreSQL과 FFmpeg는 기존 OS 도구를 사용하며 패키지에 넣지
않는다. Windows·데스크톱 내장 Core·운영 환경 전환은 별도 검증 대상이다.

1. 같은 게시 단위의 runtime archive, source archive, SHA256SUMS를 함께 보관한다.
   `sha256sum -c SHA256SUMS`로 확인하고 runtime archive를 새 폴더에 푼다.
2. 기존 관리 방식으로 MUSIC_DATABASE_URL·MUSIC_CORE_TOKEN을 공급한다.
   원래 토큰과 DB를 유지한다. 이 묶음은 로그인·공유·인증 설정을 바꾸지 않는다.
3. MUSIC_STATE_DIR에는 별도의 절대 경로를 지정하고 MUSIC_ALLOWED_ROOTS에
   허용한 음악 루트를 넣는다. config.env.example은 공개 예시이며 자동으로 읽지 않는다.
4. 신규 빈 DB는 `./run-core.sh -initialize-database`로 준비한다. 기존 DB는 먼저
   운영 백업/복구를 확인하고 `-database-plan`으로 revision을 확인한다.
   `-upgrade-database`는 원자적 유지보수이지만 실행 전 운영 중인 owner를 종료해야 한다.
   DB는 UTF8이어야 한다. 신규 생성 시 `createdb --template=template0 --encoding=UTF8
   --lc-collate=C --lc-ctype=C --owner=<서버 DB 계정> <DB 이름>`을 사용한다.
   기존 SQL_ASCII DB는 운영 백업·복구 검증 후 UTF8 DB로 복원하고 데이터를 대조한다.
   서버 시작과 초기화는 지원하지 않는 문자셋을 DB 변경 없이 거부한다.
5. `./run-core.sh -listen 127.0.0.1:8781`로 실행한다. Controller는 묶음의 controller/
   에서 제공한다. 기존 reverse proxy·서비스 설정은 이 스크립트가 설치하거나 변경하지 않는다.

이전/운영 적용은 서비스 계정·PG roles/ACL·파일 접근·실제 DB 크기·복구와 rollback,
동일 조건 성능을 확인한 후 진행한다. 라이브러리/원음 원본에 쓰지 않는다.
새 묶음의 경로와 별개로 state/DB를 유지하며 검증 전 이전 운영본을 삭제하지 않는다.

재빌드 자료는 companion source archive에 있다. MusicCore/server-go에서
Go1.27.1로 `CGO_ENABLED=0 GOOS=linux GOARCH=amd64 go build -mod=vendor -trimpath -buildvcs=false -o music-core-go .`
를 실행할 수 있다. 포함된 go-toolchain-source는 원본 Go 소스/라이선스이며 SDK 실행파일은
포함하지 않는다. Controller는 package-lock.json 기준으로 `npm ci && npm run build` 한다.
Node/build 도구는 별도 개발 의존성이다.

source archive의 third-party/go-taglib-1975cb12f59d86048b8d07d04f9d6b4c80623c31/
에는 원래 bridge와 고정 TagLib·필수 UTF-8 C++ 하위모듈 소스가 함께 있다.
WASI SDK·CMake·Binaryen을 준비하고 원래 `./build/build.sh /path/to/wasi-sdk`를
실행한 뒤 MusicCore/server-go/internal/metadatalib/taglib.wasm을 새 WASM으로
대체하고 Go를 다시 빌드한다. 수정한 라이브러리 재빌드·대체가 가능하다.
이 고정 소스는 WASI SDK27·Binaryen124·CMake3.31.6으로 실제 재빌드해 원본
520,717바이트와 SHA-256이 완전히 일치하는 것을 확인했다. 재빌드 모듈의 reader
경계 검사도 통과했다. 도구 체크섬과 재현 명령은 source archive의
MusicCore/server-go/internal/metadatalib/UPSTREAM.md를 따른다.
