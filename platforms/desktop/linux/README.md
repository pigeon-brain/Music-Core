# Music Core Linux 플레이어

Linux x86_64용 공통 데스크톱 플레이어입니다. 음악 Core 서버·Navidrome/OpenSubsonic 직접 연결, 로컬 음악 폴더의 독립 파일 재생, 다운로드·가사·별점·이퀄라이저·미니 플레이어를 사용합니다.

내장 로컬 Core는 Go 실행 파일을 사용합니다. **이 컴퓨터에서 시작**을 사용하려면 초기화된 PostgreSQL에 연결해야 합니다. 서버에 직접 연결하거나 **음악 폴더 직접 열기**를 사용하면 로컬 DB 준비 없이 재생할 수 있습니다.

## 실행과 앱 메뉴 등록

AppImage를 사용하려면 실행 권한을 준 뒤 일반 사용자로 엽니다.

```bash
chmod +x MusicCore-0.5.1-x64.AppImage
./MusicCore-0.5.1-x64.AppImage
```

FUSE를 사용할 수 없는 환경에서 AppImage를 열려면 다음 명령을 사용합니다. 런타임이 실행 중에 임시로 압축을 풀고 종료할 때 정리합니다.

```bash
APPIMAGE_EXTRACT_AND_RUN=1 ./MusicCore-0.5.1-x64.AppImage
```

앱 메뉴에서 실행하거나 매번 임시 압축을 푸는 작업을 피하려면 Linux 압축 파일을 사용자 소유의 고정 폴더에 풉니다. 폴더 전체를 유지합니다.

```bash
tar -xzf MusicCore-0.5.1-Linux-x64.tar.gz
cd MusicCore-linux-x64
./MusicCore
# 이 위치를 유지할 경우 앱 메뉴에 등록 (Python 3 필요)
sh install.sh
```

AppImage와 압축 파일은 같은 앱 ID로 등록됩니다. Chromium 샌드박스가 꺼진 상태에서는 실행을 중단합니다. 앱 메뉴 등록은 현재 압축 해제 위치를 참조합니다. 폴더를 이동했다면 새 폴더에서 `sh install.sh`를 다시 실행합니다. 앱을 제거하려면 등록된 `${XDG_DATA_HOME:-$HOME/.local/share}/applications/org.musiccore.desktop.desktop`과 압축을 푼 앱 폴더를 제거합니다. AppImage만 사용한 경우에는 그 파일을 제거합니다.

GTK 3·NSS·ALSA·GBM 등이 있는 Linux 데스크톱 환경이 필요합니다. X11·Wayland의 실행과 실제 오디오 지원은 배포판에 따라 확인해야 합니다. 연결 설정과 저장한 음악은 `${XDG_CONFIG_HOME:-$HOME/.config}/music-core-desktop`에 있습니다. 재설치 후에도 사용하려면 이 프로필과 로컬 Core용 PostgreSQL DB를 보관합니다.

Ubuntu 24.04에서 필요한 패키지가 빠져 있다면 다음을 설치합니다. Noto CJK 폰트는 한글·일본어가 네모로 표시되는 것을 방지합니다.

```bash
sudo apt install libgtk-3-0t64 libnss3 libasound2t64 libgbm1 fonts-noto-cjk pulseaudio-utils
```

## AppImage 업데이트 복구

서명된 업데이트를 설치하면 이전 AppImage를 같은 폴더에 복구용으로 보관합니다. 새 앱이 플레이어나 연결 화면을 열기 전에 종료되면 이전 파일을 원래 설치 경로에 복원하고 다시 실행합니다. 이전 연결 설정과 저장한 음악은 같은 프로필에서 열립니다.

앱이 응답하지 않거나 업데이트 중 전원이 끊겼다면 앱을 종료한 뒤 설치 파일과 같은 폴더의 `.musiccore-rollback-<새 버전>` 파일을 원래 AppImage 이름으로 되돌려 실행할 수 있습니다. 아래는 설치 파일 이름이 `MusicCore.AppImage`이고 새 버전이 0.5.1일 때의 예입니다.

```bash
mv -T -- './MusicCore.AppImage.musiccore-rollback-0.5.1' './MusicCore.AppImage'
./MusicCore.AppImage
```

## 연결과 기능

- 첫 실행에서 **소스 추가**, **이 컴퓨터에서 시작**, **음악 폴더 직접 열기**를 사용합니다.
- **음악 폴더 직접 열기**는 독립 파일 모드입니다. **이 컴퓨터에서 시작**을 사용하려면 앱을 실행하는 환경의 `MUSIC_DESKTOP_DATABASE_URL`에 초기화된 PostgreSQL 연결을 지정합니다. 기존 SQLite 라이브러리는 소스 저장소의 `docs/desktop-sqlite-transfer.ko.md` 절차로 이전합니다.
- 변환 재생에는 **별도 FFmpeg 실행 파일**이 PATH에 있어야 합니다. FFmpeg는 내장 Core 패키지에 포함하지 않습니다. FFmpeg가 없을 때는 지원되는 원본 파일을 **원본** 품질로 재생합니다.
- GNOME Keyring/libsecret 또는 KWallet이 사용 가능하면 로그인 정보를 암호화해 기억합니다. 보안 저장소가 없는 환경에서는 **로그인 정보 기억**을 해제해 이번 실행에서만 연결합니다.
- PipeWire의 `pw-dump`가 있으면 실제 앱의 출력 연결과 장치 형식을 조회합니다. PulseAudio만 있는 환경은 `pactl`로 연결을 조회합니다. 출력 조회가 실패해도 일반 음악 재생은 사용할 수 있으며 확인하지 못한 값은 미확인으로 표시합니다.
- Windows 작업표시줄 미리보기·MusicBee 직접 읽기·Windows 출력 도우미는 Linux에 포함되지 않습니다. 미니 창은 공통 플레이어의 **미니 재생기로** 버튼으로 사용합니다.
- 직접 ALSA·독점 출력·동기 다중 출력·Linux MPRIS 제어는 아직 구현하지 않았습니다.

## 소스 빌드

프로젝트 루트에서 실행합니다. Node.js와 npm이 필요합니다.

```bash
(cd controller && npm ci && npm run build)
(cd platforms/desktop && npm ci && npm run package:linux)
python3 scripts/package_linux_archive.py platforms/desktop/dist/MusicCore-linux-x64
```

결과는 `platforms/desktop/dist/MusicCore-linux-x64` 폴더와 같은 경로의 버전별 `.tar.gz`입니다. 이 기본 개발 명령은 로컬 Core 없이 플레이어를 빌드합니다. Go Core와 AppImage가 포함된 배포 빌드는 `.github/workflows/player-release-build.yml`의 Linux 작업을 따릅니다.
