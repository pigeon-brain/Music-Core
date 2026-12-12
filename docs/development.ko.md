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

푸시 전에는 전송할 참조의 전체 이력을 `python3 scripts/check-publication.py --history <ref>`로 검사합니다. 설정·토큰·서명 키·로컬 DB·개인 환경의 화면 캡처는 저장소 밖에 보관합니다.
