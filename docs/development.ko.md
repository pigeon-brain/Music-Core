# 개발과 빌드

`server-go`는 Go Core, `controller`는 공통 React 화면입니다. `platforms/desktop`은 Electron, `platforms/android`는 Android 앱입니다. 재생·파일 접근과 운영체제 연동은 플랫폼 어댑터가 처리합니다.

Node 버전과 의존성은 워크플로와 잠금 파일, Go 버전은 `server-go/go.mod`를 따릅니다.

```bash
cd controller
npm ci
npm run build
npm test
npm run lint
```

Go Core와 데스크톱 패키지는 [Linux 빌드](../.github/workflows/player-release-build.yml)와 [Windows 빌드](../.github/workflows/desktop-go-windows.yml)의 명령을 사용합니다. Android는 공통 화면을 빌드한 뒤 Android SDK 36이 설정된 환경에서 `platforms/android`로 이동해 `./gradlew :app:assembleDebug`를 실행합니다. Windows에서는 `gradlew.bat`를 사용합니다.

## 공개 전 검사

운영 설명서, 설정, 토큰, 서명 키, 로컬 DB와 원본 측정 자료는 저장소 밖에 보관합니다. 문서와 화면 예시는 합성 데이터로 만듭니다.

전체 이력을 받은 복제본에서 검사 코드를 검토한 뒤 다음 명령으로 로컬 Git 훅을 설치합니다. 검사 코드가 바뀌면 변경 내용을 검토한 뒤 같은 명령으로 갱신합니다. 기존 사용자 훅이나 별도 훅 경로가 있으면 설치를 중단합니다.

```bash
python3 scripts/check-publication.py --install-hooks
```

커밋할 때는 스테이징된 파일과 메시지를 검사합니다. 푸시할 때는 전송할 참조 이름, 새 커밋의 변경 내용, 태그 설명과 최종 파일 목록을 검사합니다. 같은 규칙으로 확인한 커밋 ID만 Git 내부에 보관합니다. 검사 규칙이 바뀌면 다시 검사합니다.

- `--incremental HEAD`로 푸시 전 검사를 직접 실행할 수 있습니다. 이미 공개된 일부 과거 문서는 원본이 이력에만 남을 때만 예외로 처리합니다. 새 커밋에 복원하거나 브랜치나 태그의 최종 상태로 다시 올릴 수 없습니다.
- `--ref HEAD`는 배포할 현재 파일 전체를 확인합니다.
- `--history HEAD`는 과거 문서 예외나 캐시를 사용하지 않고 이력을 전수 검사합니다.
