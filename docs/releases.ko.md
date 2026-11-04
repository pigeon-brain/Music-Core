# 버전과 배포 파일 관리

## 0.4.6 · 저장곡 시작·재생 복구·저장소 진단

[0.4.6 다운로드](https://github.com/kimwoo666/Music-Core/releases/tag/v0.4.6). 소스 `86a573141002a5eb33f080c02ffd403b8677ea92`, 트리 `a4419505e1c5b870b88c7de3b12e31ceaca00bb2`. Windows 설치형·Linux AppImage·기존 서명 Android versionCode114·Go Core·대응 소스·서명된 업데이트 안내 13개를 게시하고 파일 크기·SHA-256·같은 Controller 39개를 확인했다.

운영 Go·공통 웹·설치형 업데이트 채널에 적용했다. 기존 DB·인증·음악·재생목록·청취 기록을 보존했고 원본 구간 전송·HTTPS·설치 파일 전체 HTTP 해시를 확인했다. 설치형 앱은 각 기기에서 새 업데이트를 설치해야 반영된다. 휴대폰 실기기·물리 오디오 출력은 이번 확인 범위에 포함하지 않는다. [재생 복구·저장소 진단](player-recovery-and-comparison.ko.md) · [저장곡 시작](desktop-offline-startup.ko.md).


## 0.4.5 · 공통 플레이어 배치

[0.4.5 다운로드](https://github.com/kimwoo666/Music-Core/releases/tag/v0.4.5). 소스 `fb5fc8a6f1ee7d9dd65b6cb623aafca151370855`, 트리 `f7d1adc0b10775ca7764398a970e30583965e2d2`. Windows 설치형·Linux AppImage·기존 서명 Android APK·Go Core·대응 소스·서명된 업데이트 안내를 게시하고 첨부13개의 크기·SHA256·태그를 재확인했다. 이전 게시 파일은 변경하지 않았다.

공통 UI의 32개 화면 조합과 메뉴24개·미니창3규격, 각 OS 패키징을 확인했다. 동일 Controller를 세 OS에 포함하며 Android 앱ID·인증서와 기존 설정·저장 음악을 유지한다. versionCode113/versionName0.4.5-dev. 운영 Go·Controller·비공개 업데이트 채널 적용과 로컬 운영 문서 사용법 갱신을 마쳤다. 사용자 기기의 앱 업데이트는 선택 사항이며 휴대폰 실기기 확인은 보류 상태다. [배치·검증 범위](player-layout-consistency.ko.md).


## 0.4.4 · 자동 추천의 연결 누락 처리

[0.4.4 다운로드](https://github.com/kimwoo666/Music-Core/releases/tag/v0.4.4). 소스 태그는 `259ef2bb133986e0ddf40b10a00776ef032b4394`, 트리는 `bc1292f007f3e22c8b482c76584ddcc4a8588b90`다. Windows 설치형·Linux AppImage·기존 서명 Android APK·Go Core·대응 소스·서명된 업데이트 안내를 게시한 뒤 첨부 13개의 크기·SHA256과 태그를 재확인했다. 기존 게시한 버전의 파일은 변경하지 않았다.

Android는 같은 앱 ID·기존 인증서로 versionCode112/versionName0.4.4-dev이며 APK SHA256은 `b7fb63cca5cbbb4a2b5bf6e8f1dc7cf379056eb7246adc8d166182b69a64c191`다. 세 OS의 공통 Controller 파일 전체가 일치한다. [Windows 빌드](https://github.com/kimwoo666/Music-Core/actions/runs/38041789739), [Linux·Android 빌드](https://github.com/kimwoo666/Music-Core/actions/runs/38041789733), 관련 PostgreSQL·실제 Controller 브라우저 검사를 통과했다.

운영 Go·Controller·비공개 업데이트 채널을 적용했고 오류가 났던 미연결 기준 곡에서도 메타데이터 추천을 확인했다. 이 확인은 추천 조회이며 사용자의 실제 큐를 수정하거나 실기기 청취로 세지 않는다. DB·인증·저장 음악을 보존하며 설치형 앱에는 사용자가 새 업데이트를 설치해야 반영된다. [동작·검증·범위](automatic-recommendation.ko.md).


## 0.4.3 · 곡 전환·저장 원본 이어 듣기

[0.4.3 다운로드](https://github.com/kimwoo666/Music-Core/releases/tag/v0.4.3). 소스 태그는 `7083437fa0f138dc3c884daa1e9b6234d4173651`, 트리는 `e6c45c9cf572da278e545b6bfc2c0e4de10217cf`다. 세 OS 설치 파일·portable·Go Core·대응 소스·서명된 업데이트 안내 13개를 게시한 뒤 크기·SHA256과 태그를 재확인했다.

Android의 기존 서명·앱 ID를 유지하며 versionCode111/versionName0.4.3-dev다. APK SHA256은 `c26cc1f35c372253fe8f2d74f86504625cf61cddf44337668a345aa2ab601d92`다. 세 OS의 공통 Controller 38개 파일이 일치한다. 최종 Windows 실제 Chromium 재생·설정 보존·설치/업데이트 검사, Linux 패키징·AppImage 교체 검사, Android release 빌드와 관련 32개 검사를 통과했다. 휴대폰 실기기·Bluetooth·장기 백그라운드 검증은 사용자 보류 상태로 유지한다.

운영 Go·Controller·비공개 업데이트 채널을 적용했다. DB 백업을 검증하고 인증·DB·카탈로그를 유지했으며 Controller 38개 HTTP 해시, 설치 파일 전체 SHA/Range, Tailscale HTTPS 서명 피드를 확인했다. 사용자 앱은 업데이트 설치를 선택해야 반영된다. [동작·범위](player-continuity.ko.md).

## 0.4.2 · 설치형 업데이트·ReplayGain

[0.4.2 다운로드](https://github.com/kimwoo666/Music-Core/releases/tag/v0.4.2). 소스 태그는 `463f0c87203ea3859bbf9022ced077487afbf3c0`, 트리는 `8252bad772b88f0204c64cdeb3c24b66fa442542`다. Windows NSIS 설치 파일·Linux AppImage와 기존 portable 파일, 두 OS Go Core·대응 소스·Android APK·서명된 업데이트 안내를 묶었다. 게시 후 첨부 13개의 크기·SHA256과 태그를 재확인했다. 이전 릴리스는 변경하지 않는다.

Android는 기존 서명과 앱 ID를 유지하며 versionCode110/versionName0.4.2-dev다. APK SHA256은 `7b088579ac30cf9be7d48c06d7e86c4112aa7953afbcd761eba2996588a92f2d`다. 세 OS의 Controller 38개 파일은 같다. 실제 Windows 설치·업데이트 후 설정/저장 음악 보존, Electron의 인증·서명·해시 검증 다운로드, Linux AppImage 빌드/원자 교체/실패 보존, Android 관련 서비스 검사와 빌드가 통과했다. 휴대폰 실기기·Linux 물리 오디오는 미완료로 유지한다.

운영 Go·웹·기존 인증을 사용하는 비공개 설치 파일 채널을 적용했다. DB 백업 후 내용·인증·카탈로그 개수를 유지하고 실제 Controller/설치 파일 전체 HTTP 해시·범위 요청·Tailscale HTTPS 서명 피드를 확인했다. 사용자 기기의 앱이 릴리스 게시로 자동 교체되지는 않는다. [설치 절차·검증 범위](player-installer-updates.ko.md).

## 0.4.1 · 플레이어 기본 동작 수정

[0.4.1 다운로드](https://github.com/kimwoo666/Music-Core/releases/tag/v0.4.1). 소스와 태그는 `0e19c42bb32af5eb7869d416b2539a2e11b76e12`로 고정했다. 일시적인 재생 실패·느린 곡 준비의 위치/연결 보존, 앨범 커버 복구, 모바일 가져오기·아이콘·이전 곡 설정 수정을 묶었다. Windows·Linux 플레이어, 각 OS Go Core, Android APK와 대응 소스를 포함한 첨부 10개의 서버 SHA256을 게시 후 다시 조회했다. 기존 0.4.0 태그·첨부 파일은 그대로다.

Android는 기존 0.4.0과 같은 서명·applicationId이고 versionCode109/versionName0.4.1-dev다. APK SHA256은 `d2ed8e7ebc1e685df5a8641065a459ab8192f1616a71562bac7a6f83e3ea2d6d`다. 서명 전후 앱 내용 보존과 세 OS의 공통 Controller 38개 파일 일치를 확인했다. Windows의 실제 패키지 재생·종료/재시작·설정 보존, Linux/Android 빌드와 영향받는 검사는 통과했다. 설치는 사용자 선택이며 휴대폰·Linux 물리 오디오 확인은 미완료로 유지한다.

운영 웹과 시작 시 업데이트 안내를 0.4.1로 적용했다. 운영 Go·DB·인증은 이번 Controller 배포의 변경 대상이 아니며 전체 제품 목표는 계속 진행 중이다. [재생 복구와 확인 범위](player-foundation-recovery.ko.md) · [커버·모바일 수정](cover-recovery-mobile-settings.ko.md).

## 0.4.0 · Go Core와 플레이어 묶음 배포

[0.4.0 다운로드](https://github.com/kimwoo666/Music-Core/releases/tag/v0.4.0). 제품 소스는 `6ddd860117283d2b528d8f83d279164b6c54eb12`로 고정했다. Windows·Linux 플레이어, 두 OS의 Go Core 독립 패키지, Android APK, 대응 소스, manifest와 SHA256SUMS를 함께 게시했다. 첨부10개 모두 GitHub 서버의 SHA256과 업로드 후 별도 조회가 일치했다.

Android는 기존0.3.107 APK와 전달받은 개발 키의 공개 인증서 SHA256이 일치한다. 서명된 APK SHA256은 `65e2d128b024ec6d10c8eb8711fef2aee3a6cd9d6205d5aeffd782285ae8a0f4`, versionCode108/versionName0.4.0-dev이며 applicationId도 기존과 같다. 서명 전후 앱 내용과 공통 Controller38개 파일을 확인했다. 서명 키·비밀번호는 VM의 소유자 전용 폴더에만 두고 GitHub와 APK에는 넣지 않았다.

운영 웹에는 검색·라디오·자동 추천·모바일 앨범 화면과 게시된 업데이트 안내를 적용했다. 기존 설치 앱은 사용자가 새 배포물을 설치해야 바뀐다. 휴대폰 실기기 검증과 Linux 물리 오디오는 이번 배포에서 새로 수행하지 않았다. [모바일 화면·업데이트·검증 범위](mobile-albums-and-updates.ko.md). 전체 제품 목표는 계속 진행 중이다.

## 0.3.107 · Android 다운로드

[Android APK 다운로드](https://github.com/kimwoo666/Music-Core/releases/download/v0.3.107/MusicCore-0.3.107-dev.apk) · [릴리스](https://github.com/kimwoo666/Music-Core/releases/tag/v0.3.107). 이번 GitHub 산출물은 APK·manifest·SHA256SUMS다. 같은 개발 서명과 versionCode107을 확인했으며 최신 공통 Controller37개 파일을 포함한다. 휴대폰 검증은 보류다. 비공개 저장소 접근 계정으로 로그인해야 다운로드할 수 있다. [변경·검증·플랫폼 범위](android-release-0.3.107.ko.md).

## 0.3.90 배포 기준

[0.3.90 다운로드](https://github.com/kimwoo666/Music-Core/releases/tag/v0.3.90). Core·Windows·Linux·Android와 `manifest.json`, `SHA256SUMS`를 함께 고정한다. 공통13개 Controller 파일은 모든 플랫폼·Windows/Linux frozen Core·APK에서 같은 SHA다. 기존 Unicode·Python native·Linux system 구성 요소의 라이선스와 고지를 포함한다.

Windows 실제 설치본의 연결2개·설정 보존, 서버90의 정상 stop·DB40표·안정된 큐·설정·서비스 보존을 확인했다. Linux는 native 로컬 Core를 포함하며 glibc2.38 이상이 필요하고 Ubuntu24.04/WSLg에서 실제 재생을 측정했다. WSLg 소프트웨어 GPU·임시 Pulse 출력과 물리 Linux GPU/DAC를 구분한다. Android90-dev는 집중2개 서비스 검사·빌드·서명까지 확인했으며 휴대폰 설치·USS/RSS·CPU는 보류다.

[실제 재생 수치와 목표 미달](performance.ko.md) · [서버 적용과 복구 보호](memory-server-deployment.ko.md) · [Core SQLite/PostgreSQL 계약과 frozen 검증](core-postgresql-import-audit.ko.md). 기존 migration revision·음악 원본·샌드박스·오디오 버퍼·품질을 유지했다. 전체 플랫폼 목표는 계속 진행 중이다.

## 0.3.89 배포 기준

[0.3.89 다운로드](https://github.com/kimwoo666/Music-Core/releases/tag/v0.3.89). Core·Windows·Linux·Android와 `manifest.json`, `SHA256SUMS`를 함께 고정한다. Windows 설치본의 연결2개·설정 보존과 실제 재생을 확인했다. Linux 패키지는 native 로컬 Core를 포함하고 glibc2.38 이상이 필요하다. Ubuntu24.04/WSLg에서 실제 원본 재생과 로컬 Core를 확인했으며 물리 DAC·다른 배포판은 미검증이다. Android89-dev는 빌드·서비스 회귀 검사까지 확인했고 휴대폰 검증은 보류다.

모든 플랫폼의 공통 Controller13개 파일 해시가 같고 Unicode 라이선스를 포함한다. 서버 소스 압축은 Git에 등록된 Core/마이그레이션/배포 파일과 생성된 Controller만 수집한다. 실제 서버 적용은 [배포 검증](memory-server-deployment.ko.md), 재생 수치와 목표 미달은 [성능 비교](performance.ko.md)에 따로 기록한다. 전체 플랫폼 목표는 진행 중이다.

## 코드 기준

- 저장소: `https://github.com/kimwoo666/Music-Core` — 비공개.
- `main`은 배포 기준 코드다. 개발은 `codex/<작업명>` 등의 별도 브랜치에서 진행하고 검토 후 합친다.
- 제품 버전은 루트 `VERSION`이다. 각 버전 태그는 Core·공통 화면·Windows·Linux·Android 코드를 함께 고정한다. Python/Controller 내부 패키지 버전과 제품 배포 버전은 구분한다.
- 변경 내용은 `CHANGELOG.md`에 기록한다. 변경 전 파일로 돌아갈 때는 이전 태그를 새 작업 폴더로 체크아웃한다. 사용자 음악·DB를 코드와 함께 되돌리지 않는다.
- 0.3.83부터 Git 이력이 시작된다. 그 이전의 측정 기록은 과거 코드 커밋이 존재한다는 뜻이 아니다.

## 새 버전

```sh
python scripts/set-version.py 0.3.84
git switch -c codex/example-change
```

기능을 수정하고 영향받는 검사와 플랫폼 빌드를 진행한다. Core 코드를 바꾸면 Windows에 포함된 로컬 Core도 다시 빌드한다. 공통 화면을 바꾸면 모든 패키지에 같은 Controller 빌드를 포함한다. 빌드는 [개발 환경](development.ko.md)에 따른다.

커밋 후 `git tag -a v0.3.84 -m "Music Core 0.3.84"`로 버전을 고정한다. 기본 브랜치와 태그를 올린 뒤 GitHub Release에 설치 파일과 SHA-256을 첨부한다. 재현 가능한 설치 산출물은 Git 본문에 넣지 않는다.

## 파일 구성

| 파일 | 용도 |
| --- | --- |
| `MusicCore-<버전>-core.tar.gz` | Python Core·마이그레이션·빌드된 웹 화면. Python 환경과 설정은 별도 구성한다. |
| `MusicCore-<버전>-windows-x64.zip` | Windows portable 앱과 포함 로컬 Core. 사용자 설정은 앱 데이터 폴더에 별도 저장한다. |
| `MusicCore-<버전>-linux-x64.tar.gz` | Linux portable 플레이어. 0.3.90 배포에는 native 로컬 Core를 포함한다. glibc와 필요한 시스템 라이브러리는 Linux 설명서를 따른다. |
| `MusicCore-<버전>-dev.apk` | Android 개발 서명 APK. Play Store 배포판과 구분한다. |
| `SHA256SUMS` | 첨부한 파일의 무결성 확인용 해시. |

GitHub의 태그별 Source code 다운로드에 전체 대응 소스가 포함된다. 설치 파일에는 해당 구성 요소의 라이선스·고지 파일을 유지한다. 현재 프로젝트의 기존 GPL-3.0-or-later 라이선스와 MusicBee bridge의 별도 MIT 라이선스를 유지한다.

## 로컬 운영 자료

`.env`, 연결 계정, DB·음악 원본·키, 개인 서버 운영 스크립트, 개인 계정 노트와 원시 측정 자료는 `.gitignore`로 제외한다. 공개용 예시는 가상의 주소와 경로를 쓴다. 원시 측정 자료는 로컬에 보관하고 저장소에는 개인 정보를 제거한 사본과 성능 수치를 남긴다.
