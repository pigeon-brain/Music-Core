# 플레이어 설치·교체 업데이트

0.4.2를 [GitHub Release](https://github.com/kimwoo666/Music-Core/releases/tag/v0.4.2)로 게시하고 운영 Go·웹 Controller·비공개 설치 파일 채널에 적용했다. 소스는 `463f0c87203ea3859bbf9022ced077487afbf3c0`이며 첨부 13개의 업로드 후 크기·SHA256과 태그를 다시 확인했다. 기존 0.4.1 배포물은 변경하지 않는다. 사용자 기기에 설치된 앱은 사용자 선택으로 업데이트한다.

Windows는 NSIS 설치 파일로 한 번 설치한 뒤 앱의 다운로드→검증→적용 후 다시 시작으로 업데이트한다. 이전 portable 앱도 연결 설정을 지우지 않고 새 installer로 한 번 전환한다. Linux는 AppImage 자체 파일을 같은 위치에서 교체하며 복사 실패 시 기존 파일을 보존한다. 같은 디렉터리의 rollback은 새 버전의 설정 읽기와 연결 성공 후 정리한다. Android는 동일 applicationId·인증서와 높은 versionCode의 APK를 비공개 cache에 받고 시스템 설치 확인으로 기존 앱 위에 설치한다. 연결/계정/로컬 DB/오프라인 음악은 설치 정리 대상이 아니다. 사용자는 알림을 닫거나 업데이트를 미룰 수 있으며 다운로드만으로 앱이 종료되지 않는다.

배포 채널은 저장된 HTTPS Music Core 서버의 `/api/player-updates/`다. 읽기 요청에도 기존 인증을 적용한다. 운영자는 `MUSIC_PLAYER_UPDATES_DIR` 아래 `player-update.json`, `player-update.sig`, `files/<version>/<고정 파일명>`을 준비한다. API 호출로 파일 업로드·임의 URL 다운로드·서명 키 제공을 지원하지 않는다. 파일은 허용한 버전/플랫폼 이름·정규 파일·크기만 제공하며 symlink/경로 탈출을 거부한다. 범위 요청과 취소를 지원한다.

Desktop은 앱에 고정한 공개 Ed25519 키로 manifest의 실제 UTF8 바이트를 검증한 뒤 SHA512·SHA256과 크기가 일치하는 설치 파일만 실행한다. 개인 배포 키는 개발자 비공개 서명 폴더에만 보관한다. Android는 내려받은 APK의 해시·기존 앱 인증서·package/versionCode를 다시 확인한다. 서버/GitHub 인증을 사용자 앱에 내장하거나 다른 주소로 리디렉션하지 않는다.

구현: `platforms/desktop/player-updater.cjs`, `installer.cjs`, `appimage-install.cjs`, Android `PlayerUpdate.kt`, Go `player_updates.go`, 공통 `PlayerUpdates.tsx`. Windows CI는 실제 NSIS 최초 설치·update 옵션 교체와 설정/저장 음악 보존을 확인했다. Linux CI에서 AppImage를 만들고 합성 파일의 원자 교체·실패 보존을 검사했다. 실제 Electron 런타임에서 인증된 HTTPS 다운로드·서명·SHA512/SHA256과 잘못된 파일/리디렉션 거부를 확인했다. Android 빌드와 관련 서비스 검사는 통과했고 기존 0.4.1 APK와 인증서가 일치한다. 실제 휴대폰 업데이트 및 물리 오디오 검증은 별도 보류다. 모든 OS의 sample-accurate gapless 완료로 간주하지 않는다.

운영 적용은 기존 서비스 계정의 Unix socket으로 DB를 백업하고 두 systemd 실행 경로를 같은 새 Go로 바꿨다. DB 내용과 인증 설정은 변경하지 않았다. 기존 토큰·카탈로그 개수 유지, Controller 38개 파일의 실제 HTTP SHA, 설치 파일 3개의 전체 전송 SHA와 Range, 잘못된 토큰 401, 기존 Tailscale HTTPS의 호스트 인증서와 서명된 피드를 확인했다. 확인 후 이전의 전용 실행/Controller 폴더와 전송 staging을 정리했다. DB 백업은 복구 자료로 보존한다. 개인 주소·토큰·키는 이 문서에 넣지 않는다.

이 버전의 재생 개선은 알림·헤드셋 이전 버튼 기준 통일과 ReplayGain이다. 곡 경계 개선과 Core 연결 실패 시 저장 음악으로 자동 이어 듣기는 후속 작업이며 전체 플레이어 목표는 계속 진행한다.
